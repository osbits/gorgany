package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/osbits/gorgany/v2/app/core"
	grghttp "github.com/osbits/gorgany/v2/http"
	"github.com/osbits/gorgany/v2/http/middleware"
	"github.com/stretchr/testify/assert"
)

// The limiter keyed on the path, so a client that changed a path parameter the handler does
// not check had a new bucket for every request.
func TestALimitedRouteHasOneBucketWhateverItsParameters(t *testing.T) {
	ok := func(m core.HttpMessage) { m.Response().RawWriter().WriteHeader(http.StatusOK) }
	route := func(limiters ...core.IMiddleware) handlerRoute {
		return handlerRoute{pattern: "/{lang}/login", method: core.POST, name: "login", handler: ok, middlewares: limiters}
	}
	other := handlerRoute{pattern: "/{lang}/logout", method: core.POST, name: "logout", handler: ok}

	asFilter := func(r *ChiRouterAdapter, mw core.IMiddleware) {
		r.RegisterMiddleware(grghttp.NewMiddlewareConfigBuilder().WithMiddleware(mw).WithPattern("/**").AsFilter().Build())
	}

	for name, build := range map[string]func(*ChiRouterAdapter){
		"on the route": func(r *ChiRouterAdapter) {
			r.RegisterRoute(route(middleware.NewRateLimitMiddleware(middleware.PerMinute(2))))
			r.RegisterRoute(other)
		},
		"as a filter": func(r *ChiRouterAdapter) {
			asFilter(r, middleware.NewRateLimitMiddleware(middleware.PerMinute(2)))
			r.RegisterRoute(route())
			r.RegisterRoute(other)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newTestRouter(t)
			build(r)
			post := func(path string) int {
				recorder := httptest.NewRecorder()
				r.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, path, nil))
				return recorder.Code
			}

			assert.Equal(t, http.StatusOK, post("/en/login"))
			assert.Equal(t, http.StatusOK, post("/aa/login"))
			for _, path := range []string{"/ab/login", "/ac/login", "/a%2Fd/login", "/en/login"} {
				assert.Equal(t, http.StatusTooManyRequests, post(path), path)
			}
			assert.Equal(t, http.StatusOK, post("/en/logout"), "another route keeps its own budget")
		})
	}

	t.Run("paths that match nothing share a bucket", func(t *testing.T) {
		r := newTestRouter(t)
		asFilter(r, middleware.NewRateLimitMiddleware(middleware.PerMinute(2)))
		r.RegisterRoute(route())

		codes := []int{}
		for _, path := range []string{"/x", "/y", "/z"} {
			recorder := httptest.NewRecorder()
			r.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
			codes = append(codes, recorder.Code)
		}
		assert.Equal(t, []int{http.StatusNotFound, http.StatusNotFound, http.StatusTooManyRequests}, codes)
	})
}
