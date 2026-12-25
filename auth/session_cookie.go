package auth

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/osbits/gorgany/v2/app/core"
	err2 "github.com/osbits/gorgany/v2/err"
)

// A browser keeps the cookie that arrives last. The answer to a request that was sent before a login
// and took longer brought back the cookie from before, and the visitor was signed out as soon as they
// had signed in. Whether that happens is only known when the response is sent, so this is when the
// cookies in this file are looked at once more.

// lateHeaders is a cookie manager that can still change the headers just before they are sent, as
// http.CookieManager can behind the framework's router.
type lateHeaders interface {
	BeforeHeaders(func(header http.Header))
}

// SendSessionCookie sets the cookie of a session that the store holds, and takes it back just before
// the response is sent if a login or a logout has ended the session by then.
//
// Not for the cookie of a login, which is there to replace all others.
func SendSessionCookie(ctx context.Context, storage core.ISessionStorage, cookie *http.Cookie) error {
	if _, ours := replacerOf(storage); !ours {
		return sendCookieUnless(ctx, cookie, watchLogins(ctx, storage))
	}
	return sendCookieUnless(ctx, cookie, func() (bool, error) { return isGone(storage, cookie.Value) })
}

// sendCookieUnless sets the cookie, and takes it back if ended reports true just before the response
// is sent. Without ended, or if it fails, the cookie is sent: the session was good when it was set.
func sendCookieUnless(ctx context.Context, cookie *http.Cookie, ended func() (bool, error)) error {
	messageContext, ok := ctx.Value(core.MessageContextKey).(core.IMessageContext)
	if !ok {
		return fmt.Errorf("ctx is not core.IMessageContext instance")
	}
	cookies := messageContext.GetCookieManager()
	cookies.SetCookie(cookie)

	late, ok := cookies.(lateHeaders)
	if !ok || ended == nil {
		return nil
	}
	late.BeforeHeaders(func(header http.Header) {
		isOver, err := ended()
		if err != nil {
			err2.HandleError(fmt.Errorf("could not check a session before its cookie is sent: %w", err))
		} else if isOver {
			takeBack(header, cookie)
		}
	})
	return nil
}

// isGone reports whether the store no longer has the session. Only for a storage of the framework:
// another one may take a moment until it finds what it was given.
func isGone(storage core.ISessionStorage, id string) (bool, error) {
	session, err := storage.GetSessionById(id)
	return err == nil && session == nil, err
}

// watchLogins returns a function that reports whether the browser has logged in, on the session this
// request presents, since watchLogins was called. It is nil if that cannot be told.
//
// It has to be called before the request looks at or ends that session, so that no login comes between.
// One the request sees now does not count. It may be the request's own, or one whose answer the browser
// never got. No times are compared: a mark is stored a moment after the time it names, and another
// server's clock may be different.
func watchLogins(ctx context.Context, storage core.ISessionStorage) func() (bool, error) {
	presented := presentedCookie(ctx)
	seen, err := loginMarkOf(storage, presented)
	if err != nil {
		err2.HandleError(fmt.Errorf("could not look for a login: %w", err))
		return nil
	}
	return loginsAfter(storage, presented, seen)
}

// loginsAfter is watchLogins with the mark that was seen.
func loginsAfter(storage core.ISessionStorage, presented string, seen int64) func() (bool, error) {
	if presented == "" {
		return nil // Nobody can log in on a session that no request presents.
	}
	return func() (bool, error) {
		now, err := loginMarkOf(storage, presented)
		return err == nil && now != seen && now != 0, err // 0 is a login that failed
	}
}

// takeBack removes cookie from the response, and with it the CSRF token of its session: a client keeps
// the token of the last answer too. A response that sets the cookie of another session has the token of
// that one.
func takeBack(header http.Header, cookie *http.Cookie) {
	line := cookie.String()
	left := slices.DeleteFunc(slices.Clone(header["Set-Cookie"]), func(other string) bool { return other == line })
	if len(left) == 0 {
		header.Del("Set-Cookie")
	} else {
		header["Set-Cookie"] = left
	}
	if !slices.ContainsFunc(left, func(other string) bool { return strings.HasPrefix(other, cookie.Name+"=") }) {
		header.Del(core.CSRFTokenHeader)
	}
}
