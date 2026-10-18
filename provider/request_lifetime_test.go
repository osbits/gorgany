package provider

import (
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
	"weak"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/auth"
	"github.com/osbits/gorgany/v2/http"
	"github.com/osbits/gorgany/v2/http/router"
	"github.com/osbits/gorgany/v2/service"
	"github.com/stretchr/testify/require"
)

type requestLifetimeController struct {
	messages []weak.Pointer[http.Message]
}

func (c *requestLifetimeController) GetRoutes() []core.IRouteConfig {
	return []core.IRouteConfig{&router.RouteConfig{
		Path: "/lifetime", Method: core.GET, Handler: func(message core.HttpMessage) {
			c.messages = append(c.messages, weak.Make(message.(*http.Message)))
			message.Response().Bytes(make([]byte, 32*1024), 200)
		},
	}}
}

// RouteProvider creates a Message through Container.Make for every request. The
// container's Init registry previously retained that message, its request, and its
// response writer after the router's deferred Message.Close had completed.
func TestCompletedRequestsAreCollectible(t *testing.T) {
	c := service.NewContainer()
	for _, bind := range []interface{}{
		func() core.IEngineRenderer { return nil },
		func() core.IAuthContext { return &auth.AuthContext{} },
		func() core.ISessionStorage { return nil },
	} {
		require.NoError(t, c.SingletonLazy(bind))
	}
	controller := &requestLifetimeController{}
	p := NewRouteProvider()
	p.DisableCsrfController()
	p.DisableRecoveryMiddleware()
	p.DisableSecurityHeadersMiddleware()
	p.AddController(controller)
	p.Register(c)
	p.Boot(c)
	var routes core.Router
	require.NoError(t, c.Resolve(&routes))

	func() {
		for range 256 {
			request := httptest.NewRequest("GET", "/lifetime", nil)
			request.Header.Set("X-Payload", strings.Repeat("x", 32*1024))
			recorder := httptest.NewRecorder()
			routes.ServeHTTP(recorder, request)
			require.Equal(t, 200, recorder.Code)
		}
	}()
	require.Len(t, controller.messages, 256)
	deadline := time.Now().Add(5 * time.Second)
	for {
		runtime.GC()
		retained := 0
		for _, message := range controller.messages {
			if message.Value() != nil {
				retained++
			}
		}
		if retained == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d completed request messages remain reachable", retained)
		}
		time.Sleep(10 * time.Millisecond)
	}
	runtime.KeepAlive(c)
	runtime.KeepAlive(routes)
}
