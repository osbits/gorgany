package auth

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lateCookies is a cookie manager over the headers of one response, which send finishes.
type lateCookies struct {
	*stubCookieManager
	header http.Header
	before []func(http.Header)
}

func (c *lateCookies) SetCookie(cookie *http.Cookie) {
	c.header.Add("Set-Cookie", cookie.String())
}

func (c *lateCookies) BeforeHeaders(f func(http.Header)) { c.before = append(c.before, f) }

func (c *lateCookies) send() []string {
	for _, f := range c.before {
		f(c.header)
	}
	return c.header["Set-Cookie"]
}

type lateMessageContext struct {
	*stubMessageContext
	cookies *lateCookies
}

func (c *lateMessageContext) GetCookieManager() core.ICookieManager { return c.cookies }

func answering(id string) (*lateMessageContext, *lateCookies) {
	message, stub := requestCarrying(id)
	cookies := &lateCookies{stubCookieManager: stub, header: http.Header{}}
	return &lateMessageContext{stubMessageContext: message, cookies: cookies}, cookies
}

// TestTheCookieOfASessionALoginEndedIsTakenBack, with the login on another server.
func TestTheCookieOfASessionALoginEndedIsTakenBack(t *testing.T) {
	for _, setup := range renewalSetups() {
		t.Run(setup.name, func(t *testing.T) {
			renewing, renewed := answering(setup.idleSession(t, "idle-1"))
			require.NotNil(t, setup.server(0).CurrentSession(contextWith(renewing)))
			led, sentToo := answering("idle-1")
			require.NotNil(t, setup.server(0).CurrentSession(contextWith(led)), "the old identifier leads on")
			require.Len(t, sentToo.header["Set-Cookie"], 1)
			unknown, started := answering("unknown-1")
			_, err := setup.server(0).NewSessionWithoutUser(contextWith(unknown))
			require.NoError(t, err)

			for _, id := range []string{"idle-1", "unknown-1"} {
				login, _ := requestCarrying(id)
				_, err := setup.server(1).Login(&stubUser{id: "u-2"}, contextWith(login))
				require.NoError(t, err)
			}
			for name, late := range map[string]*lateCookies{
				"renewed": renewed, "led to the renewed one": sentToo, "started": started} {
				late.header.Set(core.CSRFTokenHeader, "token")
				assert.Empty(t, late.send(), name)
				assert.Empty(t, late.header, name)
			}
		})
	}
}

// TestALoginFromBeforeTakesNoCookieBack: its answer may never have reached the browser, which is given
// a session again when the time of the mark is over.
func TestALoginFromBeforeTakesNoCookieBack(t *testing.T) {
	for _, setup := range renewalSetups() {
		t.Run(setup.name, func(t *testing.T) {
			strategy := setup.server(0)
			require.NoError(t, strategy.setLoginMark("before-1", time.Now().Add(-time.Second)))
			message, late := answering("before-1")
			_, err := strategy.NewSessionWithoutUser(contextWith(message))
			require.NoError(t, err)
			assert.Len(t, late.send(), 1)

			// Another one, which fails after all.
			message, late = answering("before-2")
			_, err = strategy.NewSessionWithoutUser(contextWith(message))
			require.NoError(t, err)
			strategy.markLogin("before-2")()
			assert.Len(t, late.send(), 1)
		})
	}
}

// TestACookieIsSentIfTheStoreCannotSayMore, and only its own line is ever taken back.
func TestACookieIsSentIfTheStoreCannotSayMore(t *testing.T) {
	setup := renewalSetups()[1]
	message, late := answering(setup.idleSession(t, "idle-1"))
	session := setup.server(0).CurrentSession(contextWith(message))
	require.NotNil(t, session)
	repo := setup.server(0).sessionManager.(*DbSessionStorage).mediator
	working := repo.sessionRepo
	repo.sessionRepo = &unreadableRepo{fakeSessionRepo: setup.repo, err: errors.New("store is down")}
	assert.Len(t, late.send(), 1)

	repo.sessionRepo = working
	_, err := setup.server(0).revoke(session.GetId())
	require.NoError(t, err)
	late.header.Add("Set-Cookie", "theme=dark")
	late.header.Add("Set-Cookie", SessionCookieName()+"=of-a-login")
	late.header.Set(core.CSRFTokenHeader, "of-the-login")
	assert.Equal(t, []string{"theme=dark", SessionCookieName() + "=of-a-login"}, late.send())
	assert.Equal(t, "of-the-login", late.header.Get(core.CSRFTokenHeader))
}

// blockedRepo answers nothing until it is released, like a database whose last connection the handler
// holds.
type blockedRepo struct {
	*fakeSessionRepo
	released chan struct{}
	asked    atomic.Int32
}

func (r *blockedRepo) FindById(id string) (*DbSessionEntity, error) {
	r.asked.Add(1)
	<-r.released
	return r.fakeSessionRepo.FindById(id)
}

// TestAResponseDoesNotWaitForTheStore longer than for a moment. The handler may be what the store waits
// for, and both waited for ever.
func TestAResponseDoesNotWaitForTheStore(t *testing.T) {
	for name, id := range map[string]string{"a renewed session": "idle-1", "an unknown one": "unknown-1"} {
		t.Run(name, func(t *testing.T) {
			setup := renewalSetups()[1]
			setup.idleSession(t, "idle-1")
			message, late := answering(id)
			strategy := setup.server(0)
			if strategy.CurrentSession(contextWith(message)) == nil {
				_, err := strategy.NewSessionWithoutUser(contextWith(message))
				require.NoError(t, err)
			}
			blocked := &blockedRepo{fakeSessionRepo: setup.repo, released: make(chan struct{})}
			strategy.sessionManager.(*DbSessionStorage).mediator.sessionRepo = blocked

			start := time.Now()
			assert.Len(t, late.send(), 1)
			assert.Less(t, time.Since(start), 10*lateCheckLimit)
			close(blocked.released)
		})
	}
}

// TestAResponseChecksACookieOnce, however often the handler has asked for the session.
func TestAResponseChecksACookieOnce(t *testing.T) {
	setup := renewalSetups()[1]
	message, late := answering(setup.idleSession(t, "idle-1"))
	late.header.Add("Set-Cookie", "theme=dark")
	strategy := setup.server(0)
	for range 5 {
		require.NotNil(t, strategy.CurrentSession(contextWith(message)))
	}
	require.Greater(t, len(late.header["Set-Cookie"]), 2)
	open := make(chan struct{})
	close(open)
	counting := &blockedRepo{fakeSessionRepo: setup.repo, released: open}
	strategy.sessionManager.(*DbSessionStorage).mediator.sessionRepo = counting

	cookies := late.send()
	require.Len(t, cookies, 2, "the application's own and one for the session")
	assert.Equal(t, "theme=dark", cookies[0])
	assert.EqualValues(t, 1, counting.asked.Load())
}

type panickingStorage struct{ core.ISessionStorage }

func (panickingStorage) GetSessionById(string) (core.ISession, error) { panic("broken") }

// TestAStoreThatPanicsDoesNotEndTheProcess: the check runs where no middleware recovers it.
func TestAStoreThatPanicsDoesNotEndTheProcess(t *testing.T) {
	setup := renewalSetups()[0]
	message, late := answering(setup.idleSession(t, "idle-1"))
	require.NotNil(t, setup.server(0).CurrentSession(contextWith(message)))
	setup.server(0).sessionManager = panickingStorage{}
	assert.Len(t, late.send(), 1)
}
