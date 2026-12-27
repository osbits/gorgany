package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	grghttp "github.com/osbits/gorgany/v2/http"
	"github.com/osbits/gorgany/v2/http/router"
	"github.com/osbits/gorgany/v2/internal/relay"
	"github.com/osbits/gorgany/v2/model"
	"github.com/osbits/gorgany/v2/model/command"
	"github.com/osbits/gorgany/v2/service/dto"
	"github.com/spf13/viper"
)

type RequestClosure struct {
	Name    string
	Handler func() *model.ApiReturnObject
}

// BulkController - it used only for internal requests
type BulkController struct {
	Router core.Router `container:"inject"`
	// Timeout bounds the entire batch, including response bodies. Nonpositive values
	// use DefaultBulkTimeout. The incoming request can cancel the batch sooner.
	Timeout time.Duration
}

// DefaultBulkTimeout bounds a batch when BulkController.Timeout is not positive.
const DefaultBulkTimeout = 30 * time.Second

func (thiz BulkController) Parallel(message core.HttpMessage, cmd command.BulkCommand) {
	timeout := thiz.Timeout
	if timeout <= 0 {
		timeout = DefaultBulkTimeout
	}
	ctx, cancel := context.WithTimeout(message.Request().RawRequest().Context(), timeout)
	defer cancel()
	client := &http.Client{CheckRedirect: checkBulkRedirect}
	// The requests come from this server. Without the address of the client a rate limiter would
	// count those of every batch as the requests of one client.
	batch := message.Request().RawRequest()
	deadline, _ := ctx.Deadline()
	relayedUntil := relay.Until(batch.Header, deadline.Add(time.Minute)) // for one that waits on a busy server
	relayedFor := relay.Sign(
		grghttp.DefaultTrustedProxies().ClientIP(batch),
		(&grghttp.TrustedProxies{}).ClientIP(batch), // the peer
		relayedUntil,
	)
	requestClosures := make([]RequestClosure, 0)

	for _, request := range cmd.Requests {
		url := thiz.Router.UrlByName(request.Name, request.Params)
		if url == "" {
			message.Response().JSON(dto.ReturnObject(nil, core.BadRequestHttpStatus, fmt.Sprintf("Url [%s] not found", request.Name)), 200)
			return
		}
		requestClosures = append(requestClosures, RequestClosure{
			Name: request.Name,
			Handler: func() *model.ApiReturnObject {
				if err := ctx.Err(); err != nil {
					return dto.ReturnObject(nil, core.InternalErrorHttpStatus, err)
				}
				req, err := http.NewRequestWithContext(ctx, request.Method, fmt.Sprintf("%s%s", viper.GetString("app.server.host"), url), strings.NewReader(request.Body))
				if err != nil {
					return dto.ReturnObject(nil, core.InternalErrorHttpStatus, err)
				}

				req.Header = message.Request().Header().Clone()
				req.Header.Del(relay.Header)
				if relayedFor != "" {
					req.Header.Set(relay.Header, relayedFor)
				}
				// Connection names the headers that end at the next hop. It is the client's, and a
				// proxy on the way to the application would drop the signed one if it is named there.
				req.Header.Del("Connection")
				resp, err := client.Do(req)
				if err != nil {
					return dto.ReturnObject(nil, core.InternalErrorHttpStatus, err)
				}

				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				if err != nil {
					return dto.ReturnObject(nil, core.InternalErrorHttpStatus, err)
				}
				var anyMap any
				_ = json.Unmarshal(body, &anyMap) // stays nil for a body that is not JSON
				return dto.ReturnObject(anyMap, core.SuccessHttpStatus, nil)
			},
		})
	}

	wg := new(sync.WaitGroup)
	chRequests := make(chan RequestClosure)

	mu := sync.Mutex{}
	results := make(map[string]*model.ApiReturnObject)
	workers := 5

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for request := range chRequests {
				ro := request.Handler()
				mu.Lock()
				results[request.Name] = ro
				mu.Unlock()
			}
		}()
	}

	for _, requestClosure := range requestClosures {
		select {
		case chRequests <- requestClosure:
		case <-ctx.Done():
			// Preserve one result per request even when it never reaches a worker.
			mu.Lock()
			results[requestClosure.Name] = dto.ReturnObject(nil, core.InternalErrorHttpStatus, ctx.Err())
			mu.Unlock()
		}
	}

	close(chRequests)
	wg.Wait()

	message.Response().JSON(dto.ReturnObject(results, core.SuccessHttpStatus, nil), 200)
}

// checkBulkRedirect follows redirects as http.Client does by default, but tells no other host the
// address of the client.
func checkBulkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if req.URL.Host != via[0].URL.Host {
		req.Header.Del(relay.Header)
	}
	return nil
}

func (thiz BulkController) GetRoutes() []core.IRouteConfig {
	return []core.IRouteConfig{
		&router.RouteConfig{
			Path:        "/bulk/parallel",
			Method:      core.POST,
			Handler:     thiz.Parallel,
			Middlewares: nil,
			Namespace:   string(core.Api),
			Name:        "api.bulk.parallel",
		},
	}
}
