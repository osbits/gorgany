package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/auth"
	"github.com/osbits/gorgany/v2/http/controller"
	"github.com/osbits/gorgany/v2/http/router"
	"github.com/osbits/gorgany/v2/model/command"
	"github.com/osbits/gorgany/v2/service"
	"github.com/osbits/gorgany/v2/validator"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

type bulkValidationTransport struct{ calls atomic.Int32 }

func (tr *bulkValidationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.calls.Add(1)
	return &http.Response{
		StatusCode: http.StatusOK, Header: make(http.Header), Request: req,
		Body: io.NopCloser(strings.NewReader(`{"ok":true}`)),
	}, nil
}

// Exercise JSON parsing and validation through the real route provider. Calling
// Parallel directly bypasses validation and missed the panic on every nonempty batch.
func TestBulkRequestsValidateBeforeDispatch(t *testing.T) {
	transport := &bulkValidationTransport{}
	previousTransport, previousHost := http.DefaultTransport, viper.Get("app.server.host")
	http.DefaultTransport = transport
	viper.Set("app.server.host", "http://bulk.test")
	t.Cleanup(func() {
		http.DefaultTransport = previousTransport
		viper.Set("app.server.host", previousHost)
	})

	c := service.NewContainer()
	for _, bind := range []any{
		func() core.IEngineRenderer { return nil },
		func() core.IAuthContext { return &auth.AuthContext{} },
		func() core.ISessionStorage { return nil },
		func() core.IValidator { return validator.New() },
	} {
		require.NoError(t, c.SingletonLazy(bind))
	}
	p := NewRouteProvider()
	p.DisableCsrfController()
	p.AddController(&controller.BulkController{})
	p.Register(c)
	p.Boot(c)
	var routes core.Router
	require.NoError(t, c.Resolve(&routes))
	for i := range 11 {
		routes.RegisterRoute(&router.RouteConfig{
			Path: fmt.Sprintf("/target/%d", i), Method: core.GET, Name: fmt.Sprintf("target-%d", i),
			Handler: func(core.HttpMessage) {},
		})
	}

	batch := func(count int) command.BulkCommand {
		cmd := command.BulkCommand{Requests: make([]command.SpecificRequestCommand, count)}
		for i := range cmd.Requests {
			cmd.Requests[i] = command.SpecificRequestCommand{
				Name: fmt.Sprintf("target-%d", i), Method: "GET", Params: map[string]any{},
			}
		}
		return cmd
	}
	missingName, invalidMethod := batch(1), batch(1)
	missingName.Requests[0].Name = ""
	invalidMethod.Requests[0].Method = "INVALID"
	for _, tc := range []struct {
		name   string
		cmd    command.BulkCommand
		status int
		calls  int
	}{
		{"missing", command.BulkCommand{}, http.StatusUnprocessableEntity, 0},
		{"empty", batch(0), http.StatusUnprocessableEntity, 0},
		{"one", batch(1), http.StatusOK, 1},
		{"ten", batch(10), http.StatusOK, 10},
		{"too many", batch(11), http.StatusUnprocessableEntity, 0},
		{"missing name", missingName, http.StatusUnprocessableEntity, 0},
		{"invalid method", invalidMethod, http.StatusUnprocessableEntity, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(tc.cmd)
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/api/bulk/parallel", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			before := transport.calls.Load()
			routes.ServeHTTP(rec, req)
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			require.EqualValues(t, tc.calls, transport.calls.Load()-before)
			var result struct {
				Body   map[string]any `json:"body"`
				Errors []any          `json:"errors"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
			if tc.calls > 0 {
				require.Len(t, result.Body, tc.calls)
			} else {
				require.NotEmpty(t, result.Errors)
			}
		})
	}
}
