package middleware

import (
	"context"
	"testing"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/stretchr/testify/assert"
)

type loadingMessage struct {
	*fakeMessage
	loaded bool
}

func (m *loadingMessage) Context() context.Context {
	m.loaded = true
	return m.fakeMessage.Context()
}

// TestCaseSensitiveMiddlewareLoadsTheSession, which Context puts on the message. On a route without the
// session middleware, `{{ csrf }}` finds it only there, and leaves the form without its token otherwise.
func TestCaseSensitiveMiddlewareLoadsTheSession(t *testing.T) {
	message := &loadingMessage{fakeMessage: newMessage("GET", "/Some/Form", nil)}
	CaseSensitiveMiddleware{}.Handle(func(m core.HttpMessage) {
		assert.Equal(t, "/some/form", m.Request().RawRequest().URL.Path)
		assert.True(t, message.loaded)
	})(message)
}
