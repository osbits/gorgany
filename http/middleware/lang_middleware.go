package middleware

import (
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/osbits/gorgany/v2/app/core"
	"github.com/spf13/viper"
)

// LangMiddleware redirects a path that begins with the default language, i18n.lang.default, to the
// same path without it: /en/about to /about. For routes that begin with a {lang} parameter; any other
// is served as it is.
type LangMiddleware struct {
}

func (thiz LangMiddleware) Handle(next func(core.HttpMessage)) func(core.HttpMessage) {
	return func(message core.HttpMessage) {
		lang := chi.URLParam(message.Request().RawRequest(), "lang")
		// A route without the parameter has the language "", which is also what the default is when
		// none is configured. There is nothing to take away then, and the redirect led to itself.
		if lang != "" && lang == viper.GetString("i18n.lang.default") {
			requested := message.Request().RawRequest().URL
			path, begins := strings.CutPrefix(requested.Path, "/"+lang)
			if begins && (path == "" || path[0] == '/') {
				message.Response().Redirect(localTarget(path, requested.RawQuery), 302)
				return
			}
		}
		next(message)
	}
}

// localTarget makes a request path safe to redirect to, with the query that came with it: a path on
// this host, escaped.
//
// What follows the language prefix is the client's choice. "//evil.example" is another host to
// a browser, and so is "/\evil.example", because browsers read a backslash as a slash. A tab
// or newline between two slashes is dropped by the browser with the same result, which is what
// the escaping is for.
func localTarget(path, query string) string {
	target := url.URL{Path: "/" + strings.TrimLeft(path, "/\\"), RawQuery: query}
	return target.RequestURI()
}
