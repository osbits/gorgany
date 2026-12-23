package middleware

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/osbits/gorgany/v2/app/core"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type langMessage struct {
	core.HttpMessage
	w http.ResponseWriter
	r *http.Request
}

type langResponse struct {
	core.IResponseScope
	m *langMessage
}

func (m *langMessage) Request() core.IRequestScope   { return &fakeRequest{raw: m.r} }
func (m *langMessage) Response() core.IResponseScope { return &langResponse{m: m} }
func (r *langResponse) Redirect(u string, code int)  { http.Redirect(r.m.w, r.m.r, u, code) }

func TestLangMiddlewareRedirectsOnlyWithinTheHost(t *testing.T) {
	previous := viper.Get("i18n.lang.default")
	viper.Set("i18n.lang.default", "en")
	t.Cleanup(func() { viper.Set("i18n.lang.default", previous) })

	router := chi.NewRouter()
	handler := func(w http.ResponseWriter, r *http.Request) {
		LangMiddleware{}.Handle(func(core.HttpMessage) { w.WriteHeader(http.StatusOK) })(&langMessage{w: w, r: r})
	}
	router.Get("/{lang}", handler)
	router.Get("/{lang}/*", handler)

	for path, want := range map[string]string{
		"/en":                          "/",
		"/en/about":                    "/about",
		"/en/a/b/":                     "/a/b/",
		"/en//evil.example":            "/evil.example",
		"/en///evil.example":           "/evil.example",
		"/en/%2Fevil.example":          "/evil.example",
		"/en/%5Cevil.example":          "/evil.example",
		"/en/%5C%2F%5Cevil.example":    "/evil.example",
		"/en/%09/evil.example":         "/%09/evil.example",
		"/en/https:%2F%2Fevil.example": "",
	} {
		t.Run(path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "http://app.local"+path, nil))

			require.Equal(t, http.StatusFound, recorder.Code)
			location := recorder.Header().Get("Location")
			if want != "" {
				assert.Equal(t, want, location)
			}

			parsed, err := url.Parse(location)
			require.NoError(t, err)
			assert.Empty(t, parsed.Host)
			assert.Empty(t, parsed.Scheme)
			assert.True(t, strings.HasPrefix(location, "/") && !strings.HasPrefix(location, "//"))
		})
	}

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "http://app.local/de/about", nil))
	assert.Equal(t, http.StatusOK, recorder.Code, "another language is served, not redirected")
}
