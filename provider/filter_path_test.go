package provider

import (
	gohttp "net/http"
	"net/http/httptest"
	"os"
	"path"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/auth"
	"github.com/osbits/gorgany/v2/http"
	"github.com/osbits/gorgany/v2/http/controller"
	"github.com/osbits/gorgany/v2/http/router"
	"github.com/osbits/gorgany/v2/service"
)

// refuseAll stands in for an authentication filter that lets nobody through.
type refuseAll struct{}

func (refuseAll) Handle(func(core.HttpMessage)) func(core.HttpMessage) {
	return func(message core.HttpMessage) { message.Response().Text("refused", gohttp.StatusUnauthorized) }
}

type servedController []string

func (c servedController) GetRoutes() []core.IRouteConfig {
	var routes []core.IRouteConfig
	for _, pattern := range c {
		routes = append(routes, &router.RouteConfig{Path: pattern, Name: pattern, Method: core.GET, Handler: func(m core.HttpMessage) {
			m.Response().Text("served", gohttp.StatusOK)
		}})
	}
	return routes
}

// TestAFilterCoversEverySpellingOfAPath: a filter compared its pattern with the path as sent,
// and the file controllers serve the path it cleans up to, so /public//invoices/7.txt walked
// past the authentication on /public/invoices/** and was answered with the file.
func TestAFilterCoversEverySpellingOfAPath(t *testing.T) {
	t.Chdir(t.TempDir())
	for name, content := range map[string]string{
		"resource/public/invoices/7.txt": "SECRET",
		"resource/public/assets/a.txt":   "asset",
		"dist/index.html":                "index",
		"dist/internal/r.js":             "SECRET",
	} {
		require.NoError(t, os.MkdirAll(path.Dir(name), 0o755))
		require.NoError(t, os.WriteFile(name, []byte(content), 0o644))
	}

	type getter func(path string) (int, string)
	serve := func(t *testing.T, app core.IController, pattern string, excludes ...string) getter {
		t.Helper()
		c := service.NewContainer()
		for _, bind := range []any{
			func() core.IEngineRenderer { return nil },
			func() core.IAuthContext { return &auth.AuthContext{} },
			func() core.ISessionStorage { return nil },
		} {
			require.NoError(t, c.SingletonLazy(bind))
		}
		p := NewRouteProvider()
		p.DisableCsrfController()
		p.AddMiddleware(http.NewMiddlewareConfigBuilder().WithMiddleware(refuseAll{}).
			WithPattern(pattern).WithExcludePatterns(excludes).AsFilter().Build())
		p.AddController(app)
		p.Register(c)
		p.Boot(c)
		var routes core.Router
		require.NoError(t, c.Resolve(&routes))

		return func(target string) (int, string) {
			req := httptest.NewRequest(gohttp.MethodGet, "http://example.com"+target, nil)
			recorder := httptest.NewRecorder()
			routes.ServeHTTP(recorder, req)
			return recorder.Code, recorder.Body.String()
		}
	}

	t.Run("public files", func(t *testing.T) {
		get := serve(t, controller.NewPublicController(), "/public/invoices/**")
		for _, target := range []string{
			"/public/invoices/7.txt", "/public//invoices/7.txt", "/public/./invoices/7.txt",
			"/public/x/../invoices/7.txt", "/public/x/%2e%2e/invoices/7.txt", "/public/x%2f..%2finvoices/7.txt",
			"/public/%69nvoices/7.txt", "/public/invoices//7.txt", "/public/invoices/7.txt/",
		} {
			code, body := get(target)
			assert.NotContains(t, body, "SECRET", target)
			assert.NotEqual(t, gohttp.StatusOK, code, target)
		}
		code, body := get("/public//assets/a.txt")
		assert.Equal(t, gohttp.StatusOK, code, "a doubled slash outside the pattern still serves")
		assert.Equal(t, "asset", body)
	})

	t.Run("one public file", func(t *testing.T) {
		get := serve(t, controller.NewPublicController(), "/public/invoices/7.txt")
		for _, target := range []string{"/public/invoices/7.txt", "/public/invoices/7.txt/", "/public//invoices/7.txt"} {
			_, body := get(target)
			assert.NotContains(t, body, "SECRET", target)
		}
	})

	t.Run("an exclude is not a way in", func(t *testing.T) {
		get := serve(t, controller.NewPublicController(), "/public/**", "/public/assets/**")
		for _, target := range []string{"/public/assets/../invoices/7.txt", "/public/assets/%2e%2e/invoices/7.txt"} {
			_, body := get(target)
			assert.NotContains(t, body, "SECRET", target)
		}
		code, _ := get("/public/assets/a.txt")
		assert.Equal(t, gohttp.StatusOK, code)
	})

	t.Run("spa", func(t *testing.T) {
		get := serve(t, controller.NewSpaController("dist"), "/internal/**")
		for _, target := range []string{"/internal/r.js", "//internal/r.js", "/x/../internal/r.js"} {
			_, body := get(target)
			assert.NotContains(t, body, "SECRET", target)
		}
	})

	// The other kind of middleware always covered the bare path.
	t.Run("a subtree pattern covers its root", func(t *testing.T) {
		get := serve(t, servedController{"/admin", "/admin/users", "/admin/login", "/admin/login/form", "/administrators"},
			"/admin/**", "/admin/login/**")
		for target, want := range map[string]int{
			"/admin":            gohttp.StatusUnauthorized,
			"/admin/":           gohttp.StatusUnauthorized,
			"/admin/users":      gohttp.StatusUnauthorized,
			"/admin/login/form": gohttp.StatusOK,
			"/administrators":   gohttp.StatusOK,
			// An exclude opens exactly what it opened before.
			"/admin/login": gohttp.StatusUnauthorized,
		} {
			code, _ := get(target)
			assert.Equal(t, want, code, target)
		}
	})

	t.Run("an exact exclude keeps its trailing slash", func(t *testing.T) {
		get := serve(t, servedController{"/login/"}, "/**", "/login/")
		code, _ := get("/login/")
		assert.Equal(t, gohttp.StatusOK, code)
	})
}
