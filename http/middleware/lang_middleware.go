package middleware

import (
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/osbits/gorgany/v2/app/core"
	"github.com/spf13/viper"
)

type LangMiddleware struct {
}

func (thiz LangMiddleware) Handle(next func(core.HttpMessage)) func(core.HttpMessage) {
	return func(message core.HttpMessage) {
		lang := chi.URLParam(message.Request().RawRequest(), "lang")
		if lang == viper.GetString("i18n.lang.default") {
			defaultLangLen := len(lang) + 1
			path := message.Request().RawRequest().URL.Path[defaultLangLen:]
			message.Response().Redirect(localPath(path), 302)
			return
		}
		next(message)
	}
}

// localPath makes a request path safe to redirect to: a path on this host, escaped.
//
// What follows the language prefix is the client's choice. "//evil.example" is another host to
// a browser, and so is "/\evil.example", because browsers read a backslash as a slash. A tab
// or newline between two slashes is dropped by the browser with the same result, which is what
// the escaping is for.
func localPath(path string) string {
	target := url.URL{Path: "/" + strings.TrimLeft(path, "/\\")}
	return target.EscapedPath()
}
