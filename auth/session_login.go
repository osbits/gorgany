package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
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

// loginMarkKey is the attribute of a login mark that says until when it counts, in Unix
// milliseconds, and whose it is, since any session can have an attribute. The expiry of the stored session does not: a request that presents the identifier of
// the mark, which anybody who knows the old one can compute, would move it forward.
const loginMarkKey = "gorgany.session.login"

// loginMarkKept is how long the store keeps a mark. It outlasts loginGrace, so that a login that
// failed can be tried again on the same cookie: a store deletes an expired session when it is asked
// for it, and does not take its identifier a second time.
const loginMarkKept = 10 * time.Minute

// loginMark is the identifier under which the store remembers that id gave way to a login. It is a
// session without a user that nobody can use, so any storage can keep it, for every server.
func loginMark(id string) string {
	sum := sha256.Sum256([]byte("gorgany.session.login:" + id))
	return hex.EncodeToString(sum[:])
}

// isLoginMark reports whether session is such a note and not a session of a visitor.
func isLoginMark(session core.ISession) bool {
	_, isMark := loginMarkUntil(session)
	return isMark
}

// loginMarkUntil returns until when the mark session counts, in Unix milliseconds.
func loginMarkUntil(session core.ISession) (int64, bool) {
	text, id, _ := strings.Cut(session.GetItem(loginMarkKey), " ")
	until, err := strconv.ParseInt(text, 10, 64)
	return until, err == nil && id == session.GetId()
}

// markLogin remembers that the sessions named by ids give way to a login. The function it returns
// takes that back, for a login that fails after all.
//
// The login does not depend on it, so an error is only reported. Without a working store the login
// fails anyway.
func (thiz *StandardAuthStrategy) markLogin(ids ...string) (takeBack func()) {
	var marked []string
	for i, id := range ids {
		if !validSessionId(id) || i > 0 && id == ids[0] {
			continue
		}
		err := thiz.setLoginMark(id, time.Now().Add(loginGrace))
		if err != nil {
			// A second login on the same cookie may have been first. Its mark is not ours to end.
			if replaced, checkErr := thiz.replacedByLogin(id); checkErr != nil || !replaced {
				err2.HandleError(fmt.Errorf("could not remember a login: %w", err))
			}
			continue
		}
		marked = append(marked, id)
	}
	return func() {
		for _, id := range marked {
			if err := thiz.setLoginMark(id, time.Unix(0, 0)); err != nil {
				err2.HandleError(fmt.Errorf("could not take back the note of a login: %w", err))
			}
		}
	}
}

// setLoginMark stores the mark of id, which counts until the given time.
func (thiz *StandardAuthStrategy) setLoginMark(id string, until time.Time) error {
	kept := time.Now().Add(loginMarkKept)
	mark, err := thiz.sessionManager.GetSessionById(loginMark(id))
	if err != nil {
		return err
	}
	if mark == nil {
		mark = thiz.sessionFactory.CreateSession(loginMark(id), kept)
	} else {
		mark.SetExpiry(kept)
	}
	setItems(mark, AttributesMap{loginMarkKey: fmt.Sprintf("%d %s", until.UnixMilli(), mark.GetId())})
	return thiz.sessionManager.AddSession(mark)
}

// replacedByLogin reports whether id gave way to a login a moment ago.
func (thiz *StandardAuthStrategy) replacedByLogin(id string) (bool, error) {
	until, err := loginMarkOf(thiz.sessionManager, id)
	return counts(until), err
}

// counts reports whether a mark that counts until the given time, in Unix milliseconds, still does.
func counts(until int64) bool { return time.Now().UnixMilli() < until }

// loginMarkOf returns until when the mark of id counts, in Unix milliseconds, or 0 if it has none.
func loginMarkOf(storage core.ISessionStorage, id string) (int64, error) {
	if !validSessionId(id) {
		return 0, nil
	}
	mark, err := storage.GetSessionById(loginMark(id))
	if err != nil || mark == nil {
		return 0, err
	}
	until, isMark := loginMarkUntil(mark)
	if !isMark {
		return 0, nil
	}
	return until, nil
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
