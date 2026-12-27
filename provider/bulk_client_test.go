package provider

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/auth"
	grghttp "github.com/osbits/gorgany/v2/http"
	"github.com/osbits/gorgany/v2/http/controller"
	"github.com/osbits/gorgany/v2/http/middleware"
	"github.com/osbits/gorgany/v2/http/router"
	"github.com/osbits/gorgany/v2/internal/relay"
	"github.com/osbits/gorgany/v2/service"
	"github.com/osbits/gorgany/v2/validator"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

// The requests of a batch go over HTTP to the application itself, so they all come from its own
// address. A limiter counted those of every client together, and one client could use up what all
// the others may send in a batch. With the loopback address among the trusted proxies a client
// that reached the application directly could even choose what it was counted as.
func TestTheRequestsOfABatchCountForItsClient(t *testing.T) {
	for name, proxies := range map[string]*grghttp.TrustedProxies{
		"no proxy":             nil,
		"a proxy on this host": grghttp.MustTrustedProxies([]string{"127.0.0.1", "::1"}, grghttp.ForwardedForHeader),
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			reached := map[string]int{}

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
			previousProxies := grghttp.SetDefaultTrustedProxies(proxies)
			t.Cleanup(func() { grghttp.SetDefaultTrustedProxies(previousProxies) })

			var routes core.Router
			require.NoError(t, c.Resolve(&routes))
			routes.RegisterRoute(&router.RouteConfig{
				Path: "/target", Method: core.GET, Name: "target",
				Middlewares: []core.IMiddleware{middleware.NewRateLimitMiddleware(middleware.PerHour(3))},
				Handler: func(message core.HttpMessage) {
					mu.Lock()
					defer mu.Unlock()
					reached[message.Request().IP()]++
				},
			})

			server := httptest.NewServer(routes)
			t.Cleanup(server.Close)
			previousHost := viper.Get("app.server.host")
			viper.Set("app.server.host", server.URL)
			t.Cleanup(func() { viper.Set("app.server.host", previousHost) })

			send := func(method, path, body, peer string, headers ...string) {
				request := httptest.NewRequest(method, path, strings.NewReader(body))
				request.RemoteAddr = peer + ":50000"
				request.Header.Set("Content-Type", "application/json")
				for i := 0; i < len(headers); i += 2 {
					request.Header.Set(headers[i], headers[i+1])
				}
				recorder := httptest.NewRecorder()
				routes.ServeHTTP(recorder, request)
				if method == http.MethodPost {
					require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
				}
			}
			batch := `{"requests":[{"name":"target","method":"GET","params":{},"body":""}]}`

			// One client: a request of its own and four batches make five, and three may pass. It
			// names another address each time, in every header there is.
			send(http.MethodGet, "/target", "", "203.0.113.7")
			for _, other := range []string{"192.0.2.1", "192.0.2.2", "192.0.2.3", "192.0.2.4"} {
				send(http.MethodPost, "/api/bulk/parallel", batch, "203.0.113.7",
					grghttp.ForwardedForHeader, other, grghttp.RealIPHeader, other, relay.Header, other+" 99999999999999 00")
			}
			// Another one still has all of its own.
			for range 3 {
				send(http.MethodPost, "/api/bulk/parallel", batch, "198.51.100.9")
			}
			// A batch in a batch is the client's too.
			send(http.MethodPost, "/api/bulk/parallel",
				`{"requests":[{"name":"api.bulk.parallel","method":"POST","params":{},"body":"{\"requests\":[{\"name\":\"target\",\"method\":\"GET\",\"params\":{},\"body\":\"\"}]}"}]}`,
				"198.51.100.10")

			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, map[string]int{"203.0.113.7": 3, "198.51.100.9": 3, "198.51.100.10": 1}, reached)
		})
	}
}
