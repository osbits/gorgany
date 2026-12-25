package middleware

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/osbits/gorgany/v2/auth"

	"github.com/osbits/gorgany/v2/app/core"
	err2 "github.com/osbits/gorgany/v2/err"
	grghttp "github.com/osbits/gorgany/v2/http"
	"github.com/osbits/gorgany/v2/model"
)

// SessionKey is the context key for storing the session
const SessionKey = "session"

// SessionMiddleware provides session management functionality
type SessionMiddleware struct {
	// AuthContext is used to access the authentication strategy
	AuthContext core.IAuthContext `container:"inject"`
	// SessionStorage is used to store and retrieve sessions
	SessionStorage core.ISessionStorage `container:"inject"`

	csrfService *auth.CsrfService `container:"inject"`
}

// NewSessionMiddleware creates a new session middleware
func NewSessionMiddleware() *SessionMiddleware {
	return &SessionMiddleware{}
}

// Handle implements the middleware handler
func (thiz SessionMiddleware) Handle(next func(core.HttpMessage)) func(core.HttpMessage) {
	return func(message core.HttpMessage) {
		ctx := message.Context()

		// Skip session creation for OPTIONS requests
		if msgCtx, ok := ctx.Value(core.MessageContextKey).(core.IMessageContext); ok {
			if msgCtx.GetRequest().Method == http.MethodOptions {
				next(message)
				return
			}
		}

		// Get the authentication strategy
		strat := thiz.AuthContext.ResolveAuthStrategyByContext(ctx)
		if strat == nil {
			next(message)
			return
		}

		// Get the current session
		session := strat.CurrentSession(ctx)
		now := time.Now()

		// If we have a valid session, update it
		if session != nil && !session.IsExpired() {
			// CurrentSession does not always hand back the session the request arrived on:
			// once a session is idle past the activity timeout or older than the rotation
			// interval it rotates it, and the rotation deletes the identifier that was
			// resolved. That resolution already happened — message.Context() above went
			// through the session scope to build the context — so both of the request's
			// caches name the deleted identifier while this branch works on the live one.
			// Left uncorrected, every handler after this asks about a session the store no
			// longer has: the request that rotates is anonymous, so a returning visitor is
			// bounced through the login page once per idle period, and a handler that
			// resolves the session again gets nothing and starts a third one, orphaning the
			// live row. Publishing costs nothing when no rotation happened — the scope
			// already holds this session.
			grghttp.PublishSession(message, session)
			thiz.resendCookie(message, session, now)

			session.SetExpiry(now.Add(time.Duration(thiz.SessionStorage.GetSessionLifetime().Seconds()) * time.Second))
			thiz.markFlashUsed(session)
			session.SetLastActivity(time.Now())

			// These setters are void, so a database-backed session's write-through can fail
			// with nowhere to say so, and this branch has no error-bearing call after it —
			// which is what made the heartbeat one of the two paths where a lost write was
			// invisible to everyone but the log. It is reported and the request continues,
			// for the same reason the expired-session branch below does: refusing here would
			// turn an unreachable store into an outage on every page, and the heartbeat hands
			// the client nothing to be wrong about. The one thing it does hand over — the CSRF
			// token — is covered a layer down, in CsrfService.
			if err := core.PendingWriteError(session); err != nil {
				err2.HandleError(err)
			}

			// Publish the token on this response too. This branch used to return
			// without it, so X-CSRF-Token appeared on exactly one response per
			// session — the one that created it. A client that missed that response
			// (a reload, a second tab, a session that already existed) had no way to
			// obtain a token, and after v2 hardened CSRFMiddleware every mutating
			// request it made was reliably rejected.
			thiz.publishCsrfToken(message, session)

			// Update the message context with the session
			// We can't directly update the message context, but the session will be available via the context

			next(message)
			return
		}

		// If we have an expired session, delete it. A failure here is reported and the
		// request carries on with a new session: the expired one is not being trusted
		// either way, and refusing the request would turn an unreachable store into an
		// outage on every page.
		if session != nil && session.IsExpired() {
			if e := thiz.SessionStorage.DeleteSession(session); e != nil {
				err2.HandleError(e)
			}
		}

		// Create a new session
		newSess, err := strat.NewSessionWithoutUser(ctx)
		if errors.Is(err, auth.ErrReplacedByLogin) {
			// Nothing is wrong: the browser logged in while this request was on its way. It is
			// answered as an anonymous one, without a cookie.
			next(message)
			return
		}
		if err != nil {
			err2.HandleError(err)
			next(message)
			return
		}

		if newSess == nil {
			next(message)
			return
		}

		// Published rather than just set on the scope: the strategy resolves the session id
		// from the message context before it looks at the cookie, and a request that arrived
		// without a cookie has nothing there to fall back to. It used to work only because
		// message.Context() happens to be called again a few lines below, which is not a
		// property anybody should have to notice before reordering this.
		grghttp.PublishSession(message, newSess)

		csrfToken, e := thiz.csrfService.GenerateCSRFToken(message.Context(), newSess)
		if e != nil {
			err2.HandleError(e)
			next(message)
			return
		}

		// Persisting before publishing the token: the token lives in the session, so
		// handing it to the client while the session it is bound to was never stored
		// would guarantee that the next mutating request is rejected. NewSessionWithoutUser
		// has already stored the session, so this is the upsert that carries the token.
		if e := thiz.SessionStorage.AddSession(newSess); e != nil {
			err2.HandleError(e)
			next(message)
			return
		}

		message.Response().Header().Set(core.CSRFTokenHeader, csrfToken)

		// Update the message context with the session
		// We can't directly update the message context, but the session will be available via the context

		next(message)
	}
}

// resendCookie sends the session cookie again, about ten times in a session lifetime.
//
// The browser drops the cookie when its Max-Age is over, which was counted from the response
// that created the session. The session itself lives on with every request, so a user was logged
// out one lifetime after the login, in the middle of their work.
//
// Only a user's. An anonymous session gives way to another one at the login, and a response that
// was on its way since before would bring the old cookie back and undo it.
func (thiz SessionMiddleware) resendCookie(message core.HttpMessage, session core.ISession, now time.Time) {
	messageContext, ok := message.Context().Value(core.MessageContextKey).(core.IMessageContext)
	if !ok || messageContext.GetCookieManager() == nil || session.GetUserId() == "" {
		return
	}
	// Only the cookie the client sent. Another strategy may name its sessions some other way,
	// and the cookie of a session that has just been renewed is on its way already.
	cookies := messageContext.GetCookieManager()
	if sent := cookies.GetCookie(auth.SessionCookieName()); sent == nil || sent.Value != session.GetId() {
		return
	}

	// Due when a tenth of the lifetime has ended since the last request.
	lifetime := thiz.SessionStorage.GetSessionLifetime()
	part := lifetime / 10
	created := session.GetCreatedAt()
	if part <= 0 || now.Sub(created)/part <= session.GetLastActivity().Sub(created)/part {
		return
	}
	if err := auth.SendSessionCookie(message.Context(), thiz.SessionStorage, auth.NewSessionCookie(
		session.GetId(), int(lifetime.Seconds()), http.SameSiteLaxMode)); err != nil {
		err2.HandleError(err)
	}
}

// publishCsrfToken puts the session's current CSRF token on the response, minting one
// if the session has none yet.
//
// It reuses the existing token rather than rotating on every request: rotating would
// invalidate the token any in-flight request from another tab is already carrying.
// A failure here is logged and ignored — the response itself is still valid, the
// client simply has to fetch the token from the endpoint instead.
func (thiz SessionMiddleware) publishCsrfToken(message core.HttpMessage, session core.ISession) {
	if thiz.csrfService == nil {
		return
	}

	token, e := thiz.csrfService.GetCSRFToken(message.Context(), session)
	if e != nil {
		err2.HandleError(e)
		return
	}

	message.Response().Header().Set(core.CSRFTokenHeader, token)
}

// markFlashUsed marks flash data as used
func (thiz *SessionMiddleware) markFlashUsed(session core.ISession) {
	raw := session.GetItem(core.OneTimeSessionAttributeKey)
	if raw == "" {
		return
	}

	otp := model.OneTimeParams{}
	if err := json.Unmarshal([]byte(raw), &otp); err != nil {
		err2.HandleError(err)
		return
	}

	otp.Start = false
	buf, err := json.Marshal(otp)
	if err != nil {
		err2.HandleError(err)
		return
	}

	session.SetItem(core.OneTimeSessionAttributeKey, string(buf))
}
