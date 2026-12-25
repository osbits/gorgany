package auth

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	err2 "github.com/osbits/gorgany/v2/err"
)

// lateHeaders is a cookie manager that can still change the headers just before they are sent, as
// http.CookieManager can behind the framework's router.
type lateHeaders interface {
	BeforeHeaders(func(header http.Header))
}

// lateCheckLimit is how long a response waits for the store to say whether its session goes on.
//
// The handler may hold the last database connection, or a lock on the row, while it writes the
// response. The lookup would wait for the handler then, and the handler for the lookup.
const lateCheckLimit = 500 * time.Millisecond

// sendCookieUnless sets the cookie of a session, and takes it back if ended reports true just before
// the response is sent.
//
// A browser keeps the cookie that arrives last. The answer to a request that was sent before a login
// and took longer brought back the session from before, and the visitor was signed out as soon as they
// had signed in. Whether that happens is only known when the response is sent.
//
// Only for a session the framework replaced on its own account. An application that calls RotateSession
// has its reasons, and may do so after a login in the same request. If ended cannot tell, the cookie is
// sent: the session was good when it was set.
func sendCookieUnless(ctx context.Context, cookie *http.Cookie, ended func() (bool, error)) error {
	messageContext, ok := ctx.Value(core.MessageContextKey).(core.IMessageContext)
	if !ok {
		return fmt.Errorf("Ctx is not core.IMessageContext instance")
	}
	cookies := messageContext.GetCookieManager()
	cookies.SetCookie(cookie)

	if late, ok := cookies.(lateHeaders); ok {
		late.BeforeHeaders(func(header http.Header) {
			if isSetAgain(header, cookie) {
				return // The last one is checked for all, so that the response waits only once.
			}
			isOver, err := inTime(ended)
			if err != nil {
				err2.HandleError(fmt.Errorf("could not check a session before its cookie is sent: %w", err))
			} else if isOver {
				takeBack(header, cookie)
			}
		})
	}
	return nil
}

// isSetAgain reports whether the response sets the same cookie more than once, and removes the first of
// them if so. That happens when a handler asks for a renewed session several times.
func isSetAgain(header http.Header, cookie *http.Cookie) bool {
	line, lines := cookie.String(), header["Set-Cookie"]
	first := slices.Index(lines, line)
	if first < 0 || !slices.Contains(lines[first+1:], line) {
		return false
	}
	header["Set-Cookie"] = slices.Delete(slices.Clone(lines), first, first+1)
	return true
}

// inTime returns what ended does, or an error after lateCheckLimit.
func inTime(ended func() (bool, error)) (bool, error) {
	type answer struct {
		ended bool
		err   error
	}
	answered := make(chan answer, 1)
	go func() {
		defer func() {
			if reason := recover(); reason != nil { // no middleware recovers it here
				answered <- answer{err: fmt.Errorf("panic: %v", reason)}
			}
		}()
		isOver, err := ended()
		answered <- answer{isOver, err}
	}()

	limit := time.NewTimer(lateCheckLimit)
	defer limit.Stop()
	select {
	case got := <-answered:
		return got.ended, got.err
	case <-limit.C:
		return false, fmt.Errorf("the session store did not answer within %s", lateCheckLimit)
	}
}

// isGone reports whether the store no longer has the session. Only for a storage of the framework:
// another one may take a moment until it finds what it was given.
func (thiz *StandardAuthStrategy) isGone(id string) func() (bool, error) {
	return func() (bool, error) {
		session, err := thiz.sessionManager.GetSessionById(id)
		return err == nil && session == nil, err
	}
}

// hasLoggedInAfter reports whether the browser has logged in on the identifier it presented since the
// request saw the given login mark, or none. A mark that was there counts for nothing: it is that of a
// login whose answer the browser never got. No times are compared, because a mark is stored a moment
// after the time it names, and another server's clock may be different.
func (thiz *StandardAuthStrategy) hasLoggedInAfter(presented string, seen int64) func() (bool, error) {
	return func() (bool, error) {
		now, err := loginMarkOf(thiz.sessionManager, presented)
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
