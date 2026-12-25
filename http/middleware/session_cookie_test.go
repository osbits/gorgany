package middleware

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cookieMessageContext struct {
	core.IMessageContext
	cookies *recordingCookies
}

func (c *cookieMessageContext) GetCookieManager() core.ICookieManager { return c.cookies }
func (c *cookieMessageContext) GetRequest() *http.Request {
	return &http.Request{Method: http.MethodGet}
}

type recordingCookies struct {
	sent map[string]string
	set  []*http.Cookie
}

func (c *recordingCookies) SetCookie(cookie *http.Cookie) { c.set = append(c.set, cookie) }
func (c *recordingCookies) GetCookies() []*http.Cookie    { return nil }
func (c *recordingCookies) GetCookie(key string) *http.Cookie {
	value, ok := c.sent[key]
	if !ok {
		return nil
	}
	return &http.Cookie{Name: key, Value: value}
}

// agedSession is a session created and last used the given times ago.
type agedSession struct {
	*writableSession
	created time.Time
}

func (s *agedSession) GetCreatedAt() time.Time    { return s.created }
func (s *agedSession) GetLastActivity() time.Time { return s.lastActivity }

// TestTheSessionCookieOutlivesOneLifetime: every request extends the session in the store, but
// the browser counts Max-Age from the response that set the cookie. A user at work was logged
// out one lifetime after the login. The fake storage's lifetime is an hour.
func TestTheSessionCookieOutlivesOneLifetime(t *testing.T) {
	for name, test := range map[string]struct {
		created, active time.Duration
		cookie          string
		want            int
	}{
		"a tenth of the lifetime has passed": {20 * time.Minute, 10 * time.Minute, "session-1", 1},
		"the request before was just now":    {20*time.Minute + 30*time.Second, time.Second, "session-1", 0},
		"long after the first lifetime":      {5 * time.Hour, 10 * time.Minute, "session-1", 1},
		"a session that is not in a cookie":  {20 * time.Minute, 10 * time.Minute, "", 0},
		"a cookie for another session":       {20 * time.Minute, 10 * time.Minute, "session-0", 0},
		// A slow response would bring the cookie back after the login that replaced it.
		"nobody is signed in": {20 * time.Minute, 10 * time.Minute, "session-1", 0},
	} {
		t.Run(name, func(t *testing.T) {
			now := time.Now()
			session := &agedSession{writableSession: newWritableSession(), created: now.Add(-test.created)}
			session.lastActivity = now.Add(-test.active)
			if name != "nobody is signed in" {
				session.SetUserId("u-1")
			}
			middleware, _ := sessionMiddlewareWith(session)

			cookies := &recordingCookies{sent: map[string]string{}}
			if test.cookie != "" {
				cookies.sent[auth.SessionCookieName()] = test.cookie
			}
			message := newMessage(http.MethodGet, "/dashboard", nil)
			message.ctx = context.WithValue(message.ctx, core.MessageContextKey, &cookieMessageContext{cookies: cookies})

			middleware.Handle(func(core.HttpMessage) {})(message)

			require.Len(t, cookies.set, test.want)
			if test.want == 1 {
				assert.Equal(t, "session-1", cookies.set[0].Value)
				assert.Equal(t, 3600, cookies.set[0].MaxAge)
				assert.True(t, cookies.set[0].HttpOnly)
			}
		})
	}
}

// TestAUserWhoKeepsWorkingKeepsTheCookie walks through three lifetimes, a request every five
// minutes, and drops the cookie when a browser would.
func TestAUserWhoKeepsWorkingKeepsTheCookie(t *testing.T) {
	middleware, _ := sessionMiddlewareWith(nil)
	start := time.Now()
	session := &agedSession{writableSession: newWritableSession(), created: start}
	session.lastActivity = start
	session.SetUserId("u-1")
	expires := start.Add(time.Hour)

	for at := 5 * time.Minute; at < 3*time.Hour; at += 5 * time.Minute {
		now := start.Add(at)
		require.True(t, now.Before(expires), "the browser dropped the cookie after %s", at)

		cookies := &recordingCookies{sent: map[string]string{auth.SessionCookieName(): "session-1"}}
		message := newMessage(http.MethodGet, "/", nil)
		message.ctx = context.WithValue(message.ctx, core.MessageContextKey, &cookieMessageContext{cookies: cookies})
		middleware.resendCookie(message, session, now)
		if len(cookies.set) > 0 {
			expires = now.Add(time.Hour)
		}
		session.lastActivity = now
	}
}

type loggedInElsewhere struct{ *fakeAuthStrategy }

func (loggedInElsewhere) NewSessionWithoutUser(context.Context) (core.ISession, error) {
	return nil, auth.ErrReplacedByLogin
}

type fixedAuthContext struct {
	core.IAuthContext
	strategy core.IAuthStrategy
}

func (c fixedAuthContext) ResolveAuthStrategyByContext(context.Context) core.IAuthStrategy {
	return c.strategy
}

// TestARequestDuringALoginIsServed: it has no session, and gets none.
func TestARequestDuringALoginIsServed(t *testing.T) {
	middleware, strategy := sessionMiddlewareWith(nil)
	middleware.AuthContext = fixedAuthContext{strategy: loggedInElsewhere{strategy}}
	message := newMessage(http.MethodGet, "/", nil)
	served := false
	middleware.Handle(func(core.HttpMessage) { served = true })(message)
	assert.True(t, served)
	assert.Empty(t, message.recorded.Headers.Get(core.CSRFTokenHeader))
}
