package provider

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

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

// bulkApplication serves BulkController and a route "target" with the limiter, and counts who
// reached it. The requests of a batch go through a proxy that drops what Connection names.
type bulkApplication struct {
	routes core.Router

	mu      sync.Mutex
	reached map[string]int
}

func newBulkApplication(t *testing.T, proxies *grghttp.TrustedProxies, limiter *middleware.RateLimitMiddleware) *bulkApplication {
	t.Helper()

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

	app := &bulkApplication{reached: map[string]int{}}
	require.NoError(t, c.Resolve(&app.routes))
	app.routes.RegisterRoute(&router.RouteConfig{
		Path: "/target", Method: core.GET, Name: "target", Middlewares: []core.IMiddleware{limiter},
		Handler: func(message core.HttpMessage) {
			app.mu.Lock()
			defer app.mu.Unlock()
			app.reached[message.Request().IP()]++
		},
	})

	app.routes.RegisterRoute(&router.RouteConfig{
		Path: "/slow", Method: core.GET, Name: "slow",
		Handler: func(core.HttpMessage) { time.Sleep(bulkSlow) },
	})

	server := httptest.NewServer(app.routes)
	t.Cleanup(server.Close)
	address, err := url.Parse(server.URL)
	require.NoError(t, err)
	proxy := httptest.NewServer(httputil.NewSingleHostReverseProxy(address))
	t.Cleanup(proxy.Close)

	previousHost := viper.Get("app.server.host")
	viper.Set("app.server.host", proxy.URL)
	t.Cleanup(func() { viper.Set("app.server.host", previousHost) })
	return app
}

func (app *bulkApplication) counts() map[string]int {
	app.mu.Lock()
	defer app.mu.Unlock()
	return maps.Clone(app.reached)
}

func (app *bulkApplication) send(t *testing.T, method, path, body, peer string, headers ...string) {
	t.Helper()
	app.sendFrom(t, method, path, body, peer+":50000", headers...)
}

func (app *bulkApplication) sendFrom(t *testing.T, method, path, body, remoteAddr string, headers ...string) {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.RemoteAddr = remoteAddr
	request.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	recorder := httptest.NewRecorder()
	app.routes.ServeHTTP(recorder, request)
	if method == http.MethodPost {
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	}
}

const (
	bulkSlow  = 600 * time.Millisecond
	bulkPath  = "/api/bulk/parallel"
	bulkBatch = `{"requests":[{"name":"target","method":"GET","params":{},"body":""}]}`
	// bulkNested is a batch in a batch.
	bulkNested = `{"requests":[{"name":"api.bulk.parallel","method":"POST","params":{},"body":"{\"requests\":[{\"name\":\"target\",\"method\":\"GET\",\"params\":{},\"body\":\"\"}]}"}]}`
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
			app := newBulkApplication(t, proxies, middleware.NewRateLimitMiddleware(middleware.PerHour(3)))

			// One client: a request of its own and nine batches, and three may pass. It names another
			// address each time, in every header there is, and Connection to have the signed one dropped.
			app.send(t, http.MethodGet, "/target", "", "203.0.113.7")
			for _, connection := range []string{"keep-alive", relay.Header, "close, " + relay.Header} {
				for _, other := range []string{"192.0.2.1", "192.0.2.2", "192.0.2.3"} {
					app.send(t, http.MethodPost, bulkPath, bulkBatch, "203.0.113.7", "Connection", connection,
						grghttp.ForwardedForHeader, other, grghttp.RealIPHeader, other,
						relay.Header, other+" "+other+" 99999999999999 00")
				}
			}
			// Another one still has all of its own.
			for range 3 {
				app.send(t, http.MethodPost, bulkPath, bulkBatch, "198.51.100.9")
			}
			app.send(t, http.MethodPost, bulkPath, bulkNested, "198.51.100.10")

			require.Equal(t, map[string]int{"203.0.113.7": 3, "198.51.100.9": 3, "198.51.100.10": 1}, app.counts())
		})
	}
}

// A handler in front of the router may write an address without a port into RemoteAddr.
func TestTheClientOfABatchMayHaveNoPort(t *testing.T) {
	proxies := grghttp.MustTrustedProxies([]string{"127.0.0.1", "::1"}, grghttp.ForwardedForHeader)
	for remoteAddr, client := range map[string]string{
		"203.0.113.7":    "203.0.113.7",
		"203.0.113.7:":   "203.0.113.7",
		"2001:db8::7":    "2001:db8::7",
		"[2001:db8::7]":  "2001:db8::7",
		"[2001:db8::7]:": "2001:db8::7",
	} {
		app := newBulkApplication(t, proxies, middleware.NewRateLimitMiddleware(middleware.PerHour(3)))
		for _, other := range []string{"192.0.2.1", "192.0.2.2", "192.0.2.3", "192.0.2.4", "192.0.2.5"} {
			app.sendFrom(t, http.MethodPost, bulkPath, bulkBatch, remoteAddr, grghttp.ForwardedForHeader, other)
		}
		require.Equal(t, map[string]int{client: 3}, app.counts(), remoteAddr)
	}
}

// Whoever finds the signed header of another client may use it until it ends. A batch that has begun
// before must not get a new one after that.
func TestABatchDoesNotRenewTheHeaderItCameWith(t *testing.T) {
	app := newBulkApplication(t, nil, middleware.NewRateLimitMiddleware(middleware.PerHour(3)))
	found := relay.Sign("203.0.113.7", "203.0.113.7", time.Now().Add(bulkSlow/2))

	// The slow ones keep every worker busy until the header has ended.
	slow := strings.Repeat(`{"name":"slow","method":"GET","params":{},"body":""},`, 5)
	batch := strings.Replace(bulkBatch, `[`, `[`+slow, 1)
	app.send(t, http.MethodPost, bulkPath, batch, "198.51.100.9", relay.Header, found)

	require.Len(t, app.counts(), 1)
	require.NotContains(t, app.counts(), "203.0.113.7")
}

// A limiter may trust less than the framework does. In a batch it has to answer as it does for a
// request that is sent directly, or a client that such a limiter does not believe sends batches.
func TestALimiterKeepsItsOwnPolicyInABatch(t *testing.T) {
	framework := grghttp.MustTrustedProxies([]string{"10.0.0.0/8"}, grghttp.ForwardedForHeader)
	others := []string{"192.0.2.1", "192.0.2.2", "192.0.2.3", "192.0.2.4", "192.0.2.5"}

	for name, c := range map[string]struct {
		proxies *grghttp.TrustedProxies
		passes  int
	}{
		"the framework's":          {nil, len(others)},
		"one that trusts nobody":   {&grghttp.TrustedProxies{}, 3},
		"one that trusts others":   {grghttp.MustTrustedProxies([]string{"10.9.0.0/16"}, grghttp.ForwardedForHeader), 3},
		"one that reads X-Real-IP": {grghttp.MustTrustedProxies([]string{"10.0.0.0/8"}, grghttp.RealIPHeader), 3},
	} {
		for how, body := range map[string]string{"directly": "", "in a batch": bulkBatch, "in a batch in a batch": bulkNested} {
			t.Run(name+", "+how, func(t *testing.T) {
				limiter := middleware.NewRateLimitMiddleware(middleware.PerHour(3))
				limiter.Proxies = c.proxies
				app := newBulkApplication(t, framework, limiter)

				for _, other := range others {
					if body == "" {
						app.send(t, http.MethodGet, "/target", "", "10.0.0.5", grghttp.ForwardedForHeader, other)
						continue
					}
					app.send(t, http.MethodPost, bulkPath, body, "10.0.0.5", grghttp.ForwardedForHeader, other)
				}

				require.Len(t, app.counts(), c.passes)
			})
		}
	}
}
