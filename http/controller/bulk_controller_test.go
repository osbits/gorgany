package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/internal/relay"
	"github.com/osbits/gorgany/v2/model"
	"github.com/osbits/gorgany/v2/model/command"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

type bulkTestRouter struct{ core.Router }

func (bulkTestRouter) UrlByName(name string, _ map[string]any) string { return "/" + name }

type bulkTestTransport func(*http.Request) (*http.Response, error)

func (f bulkTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func bulkTestSetup(t *testing.T, transport bulkTestTransport) {
	t.Helper()
	oldTransport := http.DefaultTransport
	oldHost := viper.Get("app.server.host")
	http.DefaultTransport = transport
	viper.Set("app.server.host", "http://bulk.test")
	t.Cleanup(func() {
		http.DefaultTransport = oldTransport
		viper.Set("app.server.host", oldHost)
	})
}

func bulkTestCommand(count int) command.BulkCommand {
	cmd := command.BulkCommand{}
	for i := 0; i < count; i++ {
		cmd.Requests = append(cmd.Requests, command.SpecificRequestCommand{
			Name: fmt.Sprintf("request-%d", i), Method: http.MethodGet,
		})
	}
	return cmd
}

func bulkTestResults(t *testing.T, msg *stubMessage, count int) map[string]*model.ApiReturnObject {
	t.Helper()
	require.Equal(t, http.StatusOK, msg.rec.status)
	outer, ok := msg.rec.body.(*model.ApiReturnObject)
	require.True(t, ok)
	results, ok := outer.Body.(map[string]*model.ApiReturnObject)
	require.True(t, ok)
	require.Len(t, results, count)
	return results
}

func TestBulkControllerCancellationDrainsWorkersAndQueuedRequests(t *testing.T) {
	started := make(chan struct{}, 10)
	release := make(chan struct{})
	var active, calls atomic.Int32
	bulkTestSetup(t, func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		active.Add(1)
		defer active.Add(-1)
		started <- struct{}{}
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-release:
			return nil, fmt.Errorf("test cleanup released transport")
		}
	})
	msg := newStubMessage()
	ctx, cancel := context.WithCancel(msg.req.raw.Context())
	msg.req.raw = msg.req.raw.WithContext(ctx)
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		close(release)
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("bulk request did not finish during cleanup")
		}
	})
	go func() {
		defer close(done)
		BulkController{Router: bulkTestRouter{}}.Parallel(msg, bulkTestCommand(10))
	}()
	for i := 0; i < 5; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("workers did not start")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("client cancellation did not release bulk request")
	}
	require.Zero(t, active.Load())
	require.EqualValues(t, 5, calls.Load(), "queued requests must not start network calls after cancellation")
	for _, result := range bulkTestResults(t, msg, 10) {
		require.Equal(t, core.InternalErrorHttpStatus, result.HttpStatus)
		require.NotEmpty(t, result.Errors)
	}
}

type bulkStalledBody struct {
	ctx     context.Context
	release <-chan struct{}
	closed  atomic.Bool
}

func (b *bulkStalledBody) Read([]byte) (int, error) {
	select {
	case <-b.ctx.Done():
		return 0, b.ctx.Err()
	case <-b.release:
		return 0, io.EOF
	}
}

func (b *bulkStalledBody) Close() error {
	b.closed.Store(true)
	return nil
}

func TestBulkControllerTimeoutIncludesResponseBody(t *testing.T) {
	release := make(chan struct{})
	body := &bulkStalledBody{release: release}
	bulkTestSetup(t, func(req *http.Request) (*http.Response, error) {
		body.ctx = req.Context()
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: body, Request: req}, nil
	})
	msg := newStubMessage()
	done := make(chan struct{})
	t.Cleanup(func() {
		close(release)
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("bulk request did not finish during cleanup")
		}
	})
	go func() {
		defer close(done)
		BulkController{Router: bulkTestRouter{}, Timeout: 20 * time.Millisecond}.Parallel(msg, bulkTestCommand(1))
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("batch timeout did not stop reading stalled response body")
	}
	require.True(t, body.closed.Load(), "response body must be closed before handler returns")
	require.ErrorIs(t, body.ctx.Err(), context.DeadlineExceeded)
	require.Equal(t, core.InternalErrorHttpStatus, bulkTestResults(t, msg, 1)["request-0"].HttpStatus)
}

func TestBulkControllerDefaultDeadlineAndSuccessfulResults(t *testing.T) {
	deadlines := make(chan time.Time, 2)
	bulkTestSetup(t, func(req *http.Request) (*http.Response, error) {
		deadline, _ := req.Context().Deadline()
		deadlines <- deadline
		// Each worker receives its own headers, independent of the parent and its peers.
		req.Header.Set("X-Worker", req.URL.Path)
		return &http.Response{
			StatusCode: 200, Header: make(http.Header), Request: req,
			Body: io.NopCloser(strings.NewReader(`{"ok":true}`)),
		}, nil
	})
	msg := newStubMessage()
	before := time.Now()
	BulkController{Router: bulkTestRouter{}}.Parallel(msg, bulkTestCommand(2))
	after := time.Now()
	for i := 0; i < 2; i++ {
		deadline := <-deadlines
		require.False(t, deadline.Before(before.Add(DefaultBulkTimeout)))
		require.False(t, deadline.After(after.Add(DefaultBulkTimeout)))
	}
	require.Empty(t, msg.req.raw.Header.Get("X-Worker"))
	for _, result := range bulkTestResults(t, msg, 2) {
		require.Equal(t, core.SuccessHttpStatus, result.HttpStatus)
		require.Equal(t, map[string]any{"ok": true}, result.Body)
	}
}

func TestBulkControllerTellsNoOtherHostTheClient(t *testing.T) {
	addresses := make(chan string, 3)
	bulkTestSetup(t, func(req *http.Request) (*http.Response, error) {
		client := "nobody"
		if batch, ok := relay.From(req.Header); ok {
			client = batch.Client.String()
		}
		addresses <- req.URL.Host + " " + client
		header := make(http.Header)
		switch req.URL.String() {
		case "http://bulk.test/request-0":
			header.Set("Location", "/same")
		case "http://bulk.test/same":
			header.Set("Location", "http://other.test/")
		default:
			return &http.Response{StatusCode: 200, Header: header, Body: http.NoBody, Request: req}, nil
		}
		return &http.Response{StatusCode: 302, Header: header, Body: http.NoBody, Request: req}, nil
	})
	BulkController{Router: bulkTestRouter{}}.Parallel(newStubMessage(), bulkTestCommand(1))

	require.Equal(t, "bulk.test 203.0.113.7", <-addresses)
	require.Equal(t, "bulk.test 203.0.113.7", <-addresses)
	require.Equal(t, "other.test nobody", <-addresses)
}

func TestBulkControllerStopsAfterTenRedirects(t *testing.T) {
	var calls atomic.Int32
	bulkTestSetup(t, func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"/again"}}, Body: http.NoBody, Request: req}, nil
	})
	msg := newStubMessage()
	BulkController{Router: bulkTestRouter{}}.Parallel(msg, bulkTestCommand(1))

	require.EqualValues(t, 10, calls.Load())
	require.NotEmpty(t, bulkTestResults(t, msg, 1)["request-0"].Errors)
}
