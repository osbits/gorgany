package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"testing"

	"github.com/osbits/gorgany/v2/app/core"
	grghttp "github.com/osbits/gorgany/v2/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBehindARealAppendingProxy runs the limiter behind httputil.ReverseProxy, which appends
// the address it received the request from to X-Forwarded-For, as nginx's
// $proxy_add_x_forwarded_for and AWS ALB do. The client picks a new left-most entry
// for every request. Keyed on that entry, each request had a bucket of its own.
//
// Client and proxy both run on loopback here, so the proxy is told the client came from an
// outside address. Otherwise the client would be a trusted address too, and a client whose own
// address is trusted is rightly believed about whatever it sends.
func TestBehindARealAppendingProxy(t *testing.T) {
	mw := NewRateLimitMiddleware(PerMinute(3))
	// The proxy connects to the app from loopback.
	mw.Proxies = grghttp.MustTrustedProxies([]string{"127.0.0.1", "::1"}, grghttp.ForwardedForHeader)
	limited := mw.Handle(func(core.HttpMessage) {})

	var (
		mu   sync.Mutex
		seen []string
	)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("X-Forwarded-For"))
		mu.Unlock()

		recorded := &recordedResponse{}
		limited(&fakeMessage{
			req:      &fakeRequest{raw: r, pathParams: map[string]string{}},
			res:      &fakeResponse{recorded: recorded},
			ctx:      r.Context(),
			recorded: recorded,
		})
		if recorded.Written {
			w.WriteHeader(recorded.Status)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(app.Close)

	target, err := url.Parse(app.URL)
	require.NoError(t, err)
	reverseProxy := httputil.NewSingleHostReverseProxy(target)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "203.0.113.200:50112"
		reverseProxy.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)

	allowed := 0
	for i := 0; i < 8; i++ {
		request, err := http.NewRequest(http.MethodPost, proxy.URL+"/session/login", nil)
		require.NoError(t, err)
		request.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i))

		response, err := http.DefaultClient.Do(request)
		require.NoError(t, err)
		_ = response.Body.Close()

		if response.StatusCode == http.StatusNoContent {
			allowed++
		}
	}

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, seen)
	assert.Equal(t, "198.51.100.0, 203.0.113.200", seen[0], "the proxy appends to what the client sent")
	assert.Equal(t, 3, allowed, "rotating the left-most entry must not mint buckets")
}
