package middleware

import (
	"strings"

	"github.com/osbits/gorgany/v2/app/core"
)

type CaseSensitiveMiddleware struct {
}

func (thiz CaseSensitiveMiddleware) Handle(next func(core.HttpMessage)) func(core.HttpMessage) {
	return func(message core.HttpMessage) {
		// Context puts the session on the message, where a view looks for the token of its form.
		_ = message.Context()

		r := message.Request().RawRequest()

		// Modify the URL path directly on the request
		r.URL.Path = strings.ToLower(r.URL.Path)

		next(message)
	}
}
