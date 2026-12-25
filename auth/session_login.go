package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	err2 "github.com/osbits/gorgany/v2/err"
)

// loginGrace is how long after a login a request that still carries the cookie from before it is
// given no session of its own.
//
// A login deletes the identifier the browser had. A request the browser sent at the same moment
// still carries it, and used to be given an anonymous session, whose cookie took the place of the
// login's when its response came last. The time covers requests on their way. It is short because a
// browser that never saw the answer to its login has no session until it is over.
const loginGrace = 10 * time.Second

// ErrReplacedByLogin reports that the session a request presents gave way to a login a moment ago,
// so that a cookie for another one would undo the login. The browser has the cookie of the login,
// or is about to get it.
var ErrReplacedByLogin = errors.New("the presented session was just replaced by a login")

// loginMark is the identifier under which the store remembers that id gave way to a login. It is an
// anonymous session that ends after loginGrace, so any storage can keep it, for every server.
func loginMark(id string) string {
	sum := sha256.Sum256([]byte("gorgany.session.login:" + id))
	return hex.EncodeToString(sum[:])
}

// markLogin remembers that the sessions named by ids give way to a login. The function it returns
// takes that back, for a login that fails after all.
//
// The login does not depend on it, so an error is only reported. Without a working store the login
// fails anyway.
func (thiz *StandardAuthStrategy) markLogin(ids ...string) (takeBack func()) {
	var marks []core.ISession
	for i, id := range ids {
		if !validSessionId(id) || i > 0 && id == ids[0] {
			continue
		}
		until := time.Now().Add(loginGrace)
		mark, err := thiz.sessionManager.GetSessionById(loginMark(id))
		if err == nil {
			if mark == nil {
				mark = thiz.sessionFactory.CreateSession(loginMark(id), until)
			} else {
				mark.SetExpiry(until) // of an earlier login
			}
			err = thiz.sessionManager.AddSession(mark)
		}
		if err != nil {
			err2.HandleError(fmt.Errorf("could not remember a login: %w", err))
			continue
		}
		marks = append(marks, mark)
	}
	return func() {
		for _, mark := range marks {
			// Ended and not deleted: a store does not take a deleted identifier again.
			mark.SetExpiry(time.Now().Add(-time.Second))
			if err := thiz.sessionManager.AddSession(mark); err != nil {
				err2.HandleError(fmt.Errorf("could not take back the note of a login: %w", err))
			}
		}
	}
}

// replacedByLogin reports whether id gave way to a login a moment ago.
func (thiz *StandardAuthStrategy) replacedByLogin(id string) (bool, error) {
	if !validSessionId(id) {
		return false, nil
	}
	mark, err := thiz.sessionManager.GetSessionById(loginMark(id))
	return err == nil && mark != nil && !mark.IsExpired(), err
}

// presentedCookie returns the identifier in the session cookie of the request, which is what the
// browser's other requests carry too.
func presentedCookie(ctx context.Context) string {
	messageContext, ok := ctx.Value(core.MessageContextKey).(core.IMessageContext)
	if !ok || messageContext.GetCookieManager() == nil {
		return ""
	}
	cookie := messageContext.GetCookieManager().GetCookie(SessionCookieName())
	if cookie == nil {
		return ""
	}
	return cookie.Value
}
