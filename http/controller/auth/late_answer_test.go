package auth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	gorganyauth "github.com/osbits/gorgany/v2/auth"
	grghttp "github.com/osbits/gorgany/v2/http"
	"github.com/osbits/gorgany/v2/http/router"
	"github.com/osbits/gorgany/v2/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A browser keeps the cookie that arrives last. These tests send its requests to a real server,
// and have one of them answered after the login that was sent later.

type ownStorage struct{ *gorganyauth.MemorySession }

// rotatingStrategy is one of the application's own, which rotates a session itself.
type rotatingStrategy struct {
	*gorganyauth.StandardAuthStrategy
	storage core.ISessionStorage
}

func (s *rotatingStrategy) CurrentSession(ctx context.Context) core.ISession {
	session, err := s.storage.GetSessionById(s.ResolveSessionId(ctx))
	if err != nil || session == nil {
		return nil
	}
	if s.ShouldRotateSession(session) {
		if session, err = s.RotateSession(ctx, session); err != nil {
			return nil
		}
	}
	return session
}

// siteSetup is an application. An own storage or strategy ends the old identifier of a session at once
// when it renews it, where the framework's storages let it lead to the new one for a minute.
type siteSetup struct {
	name        string
	backend     e2eBackend
	ownStrategy bool
	// renews reports whether the framework renews a session so that the old identifier leads on. Only
	// then does a late answer that renewed one give way to a login.
	renews bool
}

func siteSetups() []siteSetup {
	backends := e2eBackends()
	own := e2eBackend{name: "own storage", wire: func(t *testing.T, container *service.Container) core.ISessionStorage {
		storage := &ownStorage{MemorySession: gorganyauth.NewMemorySession(time.Hour)}
		require.NoError(t, container.Singleton(func() core.ISessionStorage { return storage }))
		require.NoError(t, container.Singleton(
			func() gorganyauth.ISessionFactory { return gorganyauth.NewMemorySessionFactory() }))
		return storage
	}}
	return []siteSetup{
		{name: "memory", backend: backends[0], renews: true},
		{name: "database", backend: backends[1], renews: true},
		{name: "own storage", backend: own},
		{name: "own strategy", backend: backends[1], ownStrategy: true},
	}
}

type site struct {
	*loginPipeline
	url string
	// arrived has a channel of its own for each slow request, which is answered when that is closed. With
	// one for all of them, a test that lets the first go could wake the second, and wait forever.
	arrived chan chan struct{}
}

func newSite(t *testing.T, setup siteSetup) *site {
	t.Helper()
	pipeline := twoPartyPipeline(t, setup.backend)
	if setup.ownStrategy {
		pipeline.middleware.AuthContext.RegisterAuthStrategy(core.DefaultKeyInRegistrar,
			&rotatingStrategy{StandardAuthStrategy: pipeline.strategy, storage: pipeline.storage})
	}
	s := &site{loginPipeline: pipeline, arrived: make(chan chan struct{})}

	web := &grghttp.WebContext{}
	web.SetNewMessage(func(w http.ResponseWriter, r *http.Request) (core.HttpMessage, error) {
		message := &grghttp.Message{}
		return message, pipeline.container.Make(message, map[string]any{"writer": w, "request": r})
	})
	web.SetNewInputResolver(func(h core.HandlerFunc, m core.HttpMessage) (any, error) {
		return &grghttp.InputResolver{ReflectedHandler: reflect.ValueOf(h), Message: m}, nil
	})
	require.NoError(t, pipeline.container.Singleton(func() core.IWebContext { return web }))
	routes := &router.ChiRouterAdapter{}
	require.NoError(t, pipeline.container.Make(routes))
	routes.RegisterMiddleware(grghttp.NewMiddlewareConfigBuilder().
		WithPattern("/**").WithMiddleware(pipeline.middleware).AsFilter().Build())

	on := func(method core.Method, pattern string, handler core.HandlerFunc) {
		routes.RegisterRoute(&siteRoute{method: method, pattern: pattern, handler: handler})
	}
	on(http.MethodPost, "/login", pipeline.controller.Login)
	on(http.MethodPost, "/login/rotate", func(message core.HttpMessage) {
		strategy := pipeline.middleware.AuthContext.ResolveAuthStrategyByContext(message.Context())
		session, err := strategy.Login(&stubUser{id: "victim-42"}, message.Context())
		if !assert.NoError(t, err) {
			return
		}
		grghttp.PublishSession(message, session)
		session, err = pipeline.strategy.RotateSession(message.Context(), session)
		if assert.NoError(t, err) {
			grghttp.PublishSession(message, session)
		}
	})
	on(http.MethodPost, "/logout", func(message core.HttpMessage) {
		assert.NoError(t, pipeline.strategy.Logout(message.Context()))
	})
	on(http.MethodGet, "/me", func(message core.HttpMessage) {
		session := message.Session().Get()
		if session == nil {
			message.Response().Text("no session", http.StatusOK)
			return
		}
		message.Response().Text(session.GetUserId()+"|"+session.GetItem("basket"), http.StatusOK)
	})
	slow := func(answer func(core.HttpMessage)) core.HandlerFunc {
		return func(message core.HttpMessage) {
			release := make(chan struct{})
			s.arrived <- release
			<-release
			answer(message)
		}
	}
	on(http.MethodGet, "/slow/text", slow(func(m core.HttpMessage) { m.Response().Text("slow", http.StatusOK) }))
	on(http.MethodGet, "/slow/nothing", slow(func(core.HttpMessage) {}))
	on(http.MethodGet, "/slow/flush", slow(func(m core.HttpMessage) { m.Response().RawWriter().(http.Flusher).Flush() }))
	on(http.MethodGet, "/slow/file", slow(func(m core.HttpMessage) {
		http.ServeContent(m.Response().RawWriter(), m.Request().RawRequest(), "a.txt", time.Time{}, strings.NewReader("a file"))
	}))
	on(http.MethodGet, "/slow/copy", slow(func(m core.HttpMessage) {
		_, err := io.Copy(m.Response().RawWriter(), io.LimitReader(strings.NewReader("a stream"), 8))
		assert.NoError(t, err)
	}))
	on(http.MethodGet, "/slow/string", slow(func(m core.HttpMessage) {
		_, err := io.WriteString(m.Response().RawWriter(), "a string")
		assert.NoError(t, err)
	}))

	server := httptest.NewServer(routes)
	t.Cleanup(server.Close)
	s.url = server.URL
	return s
}

type siteRoute struct {
	core.IRouteConfig
	method  core.Method
	pattern string
	handler core.HandlerFunc
}

func (r *siteRoute) Pattern() string                    { return r.pattern }
func (r *siteRoute) GetPath() string                    { return r.pattern }
func (r *siteRoute) GetMethod() core.Method             { return r.method }
func (r *siteRoute) GetHandler() core.HandlerFunc       { return r.handler }
func (r *siteRoute) GetName() string                    { return r.pattern }
func (r *siteRoute) GetNamespace() string               { return "" }
func (r *siteRoute) GetMiddlewares() []core.IMiddleware { return nil }

// tab is a browser: a request carries the cookie of the moment it is sent, and the cookie and the CSRF
// token of an answer are kept in the order in which the answers arrive.
type tab struct {
	t      *testing.T
	site   *site
	cookie string
	token  string
}

func (b *tab) request(method, path, body string) *http.Request {
	request, err := http.NewRequest(method, b.site.url+path, strings.NewReader(body))
	require.NoError(b.t, err)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if b.cookie != "" {
		request.AddCookie(&http.Cookie{Name: gorganyauth.SessionCookieName(), Value: b.cookie})
	}
	return request
}

func answerTo(t *testing.T, request *http.Request) *http.Response {
	response, err := http.DefaultTransport.RoundTrip(request)
	if assert.NoError(t, err) {
		body, err := io.ReadAll(response.Body)
		assert.NoError(t, err)
		response.Body = io.NopCloser(strings.NewReader(string(body)))
	}
	return response
}

func (b *tab) receive(response *http.Response) string {
	for _, cookie := range response.Cookies() {
		if cookie.Name == gorganyauth.SessionCookieName() {
			b.cookie = cookie.Value
		}
	}
	if token := response.Header.Get(core.CSRFTokenHeader); token != "" {
		b.token = token
	}
	body, err := io.ReadAll(response.Body)
	require.NoError(b.t, err)
	return string(body)
}

func (b *tab) load(path string) string {
	return b.receive(answerTo(b.t, b.request(http.MethodGet, path, "")))
}

func (b *tab) login(username string) {
	b.receive(answerTo(b.t, b.request(http.MethodPost, "/login", "username="+username+"&password=correct-horse")))
}

// loadSlowly sends a request that is answered when the function it returns is called.
func (b *tab) loadSlowly(path string) (arrive func()) {
	request, answer := b.request(http.MethodGet, path, ""), make(chan *http.Response, 1)
	go func() { answer <- answerTo(b.t, request) }()
	release := <-b.site.arrived
	return func() {
		close(release)
		b.receive(<-answer)
	}
}

// comesBack returns a browser that has a session with a basket, last used longer ago than a session
// may be idle.
func (s *site) comesBack(t *testing.T) *tab {
	browser := &tab{t: t, site: s}
	browser.load("/me")
	session, err := s.storage.GetSessionById(browser.cookie)
	require.NoError(t, err)
	session.SetItem("basket", "3 pears")
	require.NoError(t, s.storage.AddSession(session))
	idleBeyondTheActivityTimeout(t, s.loginPipeline, browser.cookie)
	return browser
}

func (b *tab) isSignedInAs(user string) {
	b.t.Helper()
	assert.Equal(b.t, user, strings.Split(b.load("/me"), "|")[0], "the login lasts")
}

// TestAnAnswerThatIsSlowerThanTheLoginDoesNotUndoIt: a visitor comes back after a break, the page sends
// a request, and they sign in before it is answered. That request had renewed the anonymous session. Its
// cookie took the place of the login's, and they were signed out as soon as they had signed in.
func TestAnAnswerThatIsSlowerThanTheLoginDoesNotUndoIt(t *testing.T) {
	for _, setup := range siteSetups() {
		t.Run(setup.name, func(t *testing.T) {
			s := newSite(t, setup)
			paths := []string{"/slow/text"}
			if setup.name == "memory" {
				paths = append(paths, "/slow/nothing", "/slow/flush", "/slow/file", "/slow/copy", "/slow/string")
			}
			if !setup.renews {
				paths = nil
			}
			for _, path := range paths {
				t.Run(strings.TrimPrefix(path, "/slow/"), func(t *testing.T) {
					browser := s.comesBack(t)
					arrive := browser.loadSlowly(path)
					browser.login("victim@example.com")
					signedIn, token := browser.cookie, browser.token
					require.NotEmpty(t, token)

					arrive()
					assert.Equal(t, signedIn, browser.cookie)
					assert.Equal(t, token, browser.token, "a client keeps the token of the last answer")
					browser.isSignedInAs("victim-42")
				})
			}

			t.Run("a session the store has forgotten", func(t *testing.T) {
				browser := &tab{t: t, site: s, cookie: "forgotten-" + setup.name[:3]}
				arrive := browser.loadSlowly("/slow/text")
				browser.login("victim@example.com")
				arrive()
				browser.isSignedInAs("victim-42")
			})

			if !setup.renews {
				return
			}

			t.Run("a login that takes the place of another", func(t *testing.T) {
				browser := &tab{t: t, site: s}
				browser.load("/me")
				browser.login("attacker@example.com")
				idleBeyondTheActivityTimeout(t, s.loginPipeline, browser.cookie)
				arrive := browser.loadSlowly("/slow/text")
				browser.login("victim@example.com")
				arrive()
				browser.isSignedInAs("victim-42")
			})

			t.Run("another request brought the cookie first", func(t *testing.T) {
				browser := s.comesBack(t)
				first := browser.loadSlowly("/slow/text")
				second := browser.loadSlowly("/slow/text")
				browser.load("/me")
				browser.login("victim@example.com")
				first()
				second()
				browser.isSignedInAs("victim-42")
			})
		})
	}
}

// TestALateAnswerBringsTheCookieOfASessionThatGoesOn: only a login or a logout takes it back.
func TestALateAnswerBringsTheCookieOfASessionThatGoesOn(t *testing.T) {
	for _, setup := range siteSetups() {
		t.Run(setup.name, func(t *testing.T) {
			s := newSite(t, setup)
			basket := "|3 pears"
			if !setup.renews {
				basket = "|" // RotateSession carries nothing over
			}

			browser := s.comesBack(t)
			before := browser.cookie
			browser.loadSlowly("/slow/text")()
			assert.NotEqual(t, before, browser.cookie, "the session is renewed")
			after := browser.cookie
			assert.Equal(t, basket, browser.load("/me"))
			assert.Equal(t, after, browser.cookie)

			browser = &tab{t: t, site: s, cookie: "forgotten"}
			browser.loadSlowly("/slow/text")()
			assert.NotEqual(t, "forgotten", browser.cookie)
			after = browser.cookie
			browser.load("/me")
			assert.Equal(t, after, browser.cookie)

			browser = s.comesBack(t)
			arrive := browser.loadSlowly("/slow/text")
			browser.receive(answerTo(t, browser.request(http.MethodPost, "/login", "username=victim@example.com&password=wrong")))
			arrive()
			after = browser.cookie
			browser.load("/me")
			assert.Equal(t, after, browser.cookie, "a login that is refused changes nothing")
		})
	}
}

// TestALoginMayRotateItsOwnSession: the login that ends the presented session is the request's own, and
// the cookie of the session that follows is not from before it.
func TestALoginMayRotateItsOwnSession(t *testing.T) {
	for _, setup := range siteSetups() {
		t.Run(setup.name, func(t *testing.T) {
			s := newSite(t, setup)
			fresh := &tab{t: t, site: s}
			fresh.load("/me")
			sent := &tab{t: t, site: s}
			sent.load("/me")
			t.Run("a form sent twice", func(t *testing.T) {
				first := answerTo(t, sent.request(http.MethodPost, "/login/rotate", ""))
				sent.receive(answerTo(t, sent.request(http.MethodPost, "/login/rotate", "")))
				sent.receive(first)
				sent.isSignedInAs("victim-42")
			})
			for name, browser := range map[string]*tab{
				"an active session": fresh, "one that is due": s.comesBack(t),
				"none": {t: t, site: s}, "a forgotten one": {t: t, site: s, cookie: "forgotten"}} {
				t.Run(name, func(t *testing.T) {
					browser.receive(answerTo(t, browser.request(http.MethodPost, "/login/rotate", "")))
					token := browser.token
					browser.isSignedInAs("victim-42")
					assert.Equal(t, token, browser.token)
				})
			}
		})
	}
}

// elsewhere is a strategy that keeps its sessions in a store of its own, and leaves the framework's
// registered.
type elsewhere struct {
	*gorganyauth.StandardAuthStrategy
	sessions *gorganyauth.MemorySession
}

func (s *elsewhere) CurrentSession(ctx context.Context) core.ISession {
	session, err := s.sessions.GetSessionById(s.ResolveSessionId(ctx))
	if err != nil || session == nil {
		return nil
	}
	return session
}

// TestTheCookieOfASessionKeptElsewhereIsSentAgain: the registered storage does not know it, which does
// not mean that it is over.
func TestTheCookieOfASessionKeptElsewhereIsSentAgain(t *testing.T) {
	s := newSite(t, siteSetups()[1])
	own := &elsewhere{s.strategy, gorganyauth.NewMemorySession(time.Hour)}
	s.middleware.AuthContext.RegisterAuthStrategy(core.DefaultKeyInRegistrar, own)
	session := gorganyauth.NewSession("kept-elsewhere", time.Now().Add(time.Hour))
	session.SetUserId("victim-42")
	session.SetLastActivity(session.GetCreatedAt().Add(-20 * time.Minute))
	require.NoError(t, own.sessions.AddSession(session))

	browser := &tab{t: t, site: s, cookie: "kept-elsewhere"}
	answer := answerTo(t, browser.request(http.MethodGet, "/me", ""))
	require.Len(t, answer.Cookies(), 1)
	assert.Equal(t, "kept-elsewhere", answer.Cookies()[0].Value)
	assert.NotEmpty(t, answer.Header.Get(core.CSRFTokenHeader))
}

// TestALateAnswerAfterALogout brings back neither the session nor its cookie.
func TestALateAnswerAfterALogout(t *testing.T) {
	for _, setup := range siteSetups()[:2] {
		t.Run(setup.name, func(t *testing.T) {
			s := newSite(t, setup)
			browser := &tab{t: t, site: s}
			browser.load("/me")
			browser.login("victim@example.com")
			idleBeyondTheActivityTimeout(t, s.loginPipeline, browser.cookie)
			arrive := browser.loadSlowly("/slow/text")
			browser.receive(answerTo(t, browser.request(http.MethodPost, "/logout", "")))
			assert.Empty(t, browser.cookie)
			arrive()
			assert.Empty(t, browser.cookie)
		})
	}
}
