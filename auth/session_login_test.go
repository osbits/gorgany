package auth

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAParallelRequestDoesNotUndoALogin: a request that was on its way during a login was given an
// anonymous session, and its cookie took the place of the login's when its response came last.
func TestAParallelRequestDoesNotUndoALogin(t *testing.T) {
	for _, setup := range renewalSetups() {
		t.Run(setup.name, func(t *testing.T) {
			before := plantedSession(t, setup.server(0)).GetId()
			login, _ := requestCarrying(before)
			session, err := setup.server(0).Login(&stubUser{id: "u-1"}, contextWith(login))
			require.NoError(t, err)

			late, cookies := requestCarrying(before)
			assert.Nil(t, setup.server(1).CurrentSession(contextWith(late)), "the old identifier is worth nothing")
			got, err := setup.server(1).NewSessionWithoutUser(contextWith(late))
			assert.ErrorIs(t, err, ErrReplacedByLogin)
			assert.Nil(t, got)
			assert.Empty(t, cookies.set)

			next, _ := requestCarrying(session.GetId())
			assert.Equal(t, "u-1", setup.server(1).CurrentSession(contextWith(next)).GetUserId())

			for name, id := range map[string]string{"another visitor": "somebody-elses", "no cookie": ""} {
				other, cookies := requestCarrying(id)
				if id == "" {
					delete(cookies.present, SessionCookieName())
				}
				_, err = setup.server(1).NewSessionWithoutUser(contextWith(other))
				require.NoError(t, err, name)
				assert.Len(t, cookies.set, 1, name)
			}

			again, _ := requestCarrying(before)
			_, err = setup.server(1).Login(&stubUser{id: "u-1"}, contextWith(again))
			assert.NoError(t, err, "a browser that never saw the answer may log in again")
			_, err = setup.server(0).NewSessionWithoutUser(contextWith(again))
			assert.ErrorIs(t, err, ErrReplacedByLogin)
		})
	}
}

// failingUserSessions refuses to store a session of a user, as long as it is down.
type failingUserSessions struct {
	*MemorySession
	down bool
}

func (s *failingUserSessions) AddSession(session core.ISession) error {
	if s.down && session.GetUserId() != "" {
		return errors.New("store is down")
	}
	return s.MemorySession.AddSession(session)
}

// TestAFailedLoginLeavesNoMark: the visitor sees the login page again, and it needs a session.
func TestAFailedLoginLeavesNoMark(t *testing.T) {
	check := func(t *testing.T, strategy *StandardAuthStrategy, setDown func(bool)) {
		before := plantedSession(t, strategy).GetId()
		setDown(true)
		login, _ := requestCarrying(before)
		_, err := strategy.Login(&stubUser{id: "u-1"}, contextWith(login))
		require.Error(t, err)
		setDown(false)

		retry, _ := requestCarrying(before)
		_, err = strategy.NewSessionWithoutUser(contextWith(retry))
		require.NoError(t, err)

		_, err = strategy.Login(&stubUser{id: "u-1"}, contextWith(login))
		require.NoError(t, err)
		_, err = strategy.NewSessionWithoutUser(contextWith(retry))
		assert.ErrorIs(t, err, ErrReplacedByLogin, "the second try leaves one")
	}

	t.Run("memory", func(t *testing.T) {
		store := &failingUserSessions{MemorySession: NewMemorySession(time.Hour)}
		check(t, strategyFor(sessionBackend{storage: store, factory: NewMemorySessionFactory()}),
			func(down bool) { store.down = down })
	})
	t.Run("database", func(t *testing.T) {
		setup := renewalSetups()[1]
		check(t, setup.server(0), func(down bool) {
			setup.repo.refuse = nil
			if down {
				setup.repo.refuse = func(row *DbSessionEntity) bool { return row.UserID != "" }
			}
		})
	})
}

// TestALoginFormSentTwice: the login that comes second finds the session revoked and fails. It took
// back the mark of the one that succeeded.
func TestALoginFormSentTwice(t *testing.T) {
	for _, setup := range renewalSetups() {
		t.Run(setup.name, func(t *testing.T) {
			for range 200 {
				before := plantedSession(t, setup.server(0)).GetId()
				var errs [2]error
				var logins [2]func()
				for i := range logins {
					logins[i] = func() {
						message, _ := requestCarrying(before)
						_, errs[i] = setup.server(i).Login(&stubUser{id: "u-1"}, contextWith(message))
					}
				}
				atOnce(logins[:]...)
				require.True(t, errs[0] == nil || errs[1] == nil, "one of them is signed in")

				late, cookies := requestCarrying(before)
				_, err := setup.server(0).NewSessionWithoutUser(contextWith(late))
				require.ErrorIs(t, err, ErrReplacedByLogin)
				require.Empty(t, cookies.set)
			}
		})
	}
}

// TestALoginMarkIsNoSession: whoever knows the old identifier can compute the one of the mark. As a
// cookie it was a session, and each request with it kept the mark, and the browsers it applies to
// without a session, for longer.
func TestALoginMarkIsNoSession(t *testing.T) {
	for _, setup := range renewalSetups() {
		t.Run(setup.name, func(t *testing.T) {
			strategy := setup.server(0)
			before := plantedSession(t, strategy).GetId()
			login, _ := requestCarrying(before)
			_, err := strategy.Login(&stubUser{id: "u-1"}, contextWith(login))
			require.NoError(t, err)

			message, cookies := requestCarrying(loginMark(before))
			assert.Nil(t, strategy.CurrentSession(contextWith(message)))
			fresh, err := strategy.NewSessionWithoutUser(contextWith(message))
			require.NoError(t, err)
			assert.NotEqual(t, loginMark(before), fresh.GetId())
			assert.Len(t, cookiesNamed(cookies, SessionCookieName()), 1)

			mark := sessionById(t, strategy.sessionManager, loginMark(before))
			mark.SetExpiry(time.Now().Add(24 * time.Hour))
			mark.SetItem(loginMarkKey, fmt.Sprintf("%d %s", time.Now().Add(-time.Second).UnixMilli(), mark.GetId()))
			late, _ := requestCarrying(before)
			_, err = strategy.NewSessionWithoutUser(contextWith(late))
			assert.NoError(t, err, "a later expiry does not prolong it")

			visitor := plantedSession(t, strategy)
			visitor.SetItem(loginMarkKey, mark.GetItem(loginMarkKey))
			request, _ := requestCarrying(visitor.GetId())
			assert.NotNil(t, strategy.CurrentSession(contextWith(request)), "an attribute makes no mark")
		})
	}
}

// TestARenewedSessionKeepsWhatItHolds: a session moves to another identifier after half an hour
// without a request, and the visitor's basket was empty when they came back.
func TestARenewedSessionKeepsWhatItHolds(t *testing.T) {
	for _, setup := range renewalSetups() {
		t.Run(setup.name, func(t *testing.T) {
			id := setup.idleSession(t, "idle-with-basket")
			if setup.repo != nil {
				row, err := setup.repo.FindById(id)
				require.NoError(t, err)
				row.Attributes["basket"] = "3 pears"
				setup.repo.put(row)
			} else {
				held, err := setup.server(0).sessionManager.GetSessionById(id)
				require.NoError(t, err)
				held.SetItem("basket", "3 pears")
			}

			message, _ := requestCarrying(id)
			renewed := setup.server(0).CurrentSession(contextWith(message))
			require.NotEqual(t, id, renewed.GetId())
			later, _ := requestCarrying(renewed.GetId())
			stored := setup.server(1).CurrentSession(contextWith(later))
			assert.Equal(t, "3 pears", stored.GetItem("basket"))
			assert.Equal(t, "token-"+id, stored.GetItem(core.CSRFSessionKey))

			login, _ := requestCarrying(renewed.GetId())
			loggedIn, err := setup.server(0).Login(&stubUser{id: "u-2"}, contextWith(login))
			require.NoError(t, err)
			assert.Empty(t, loggedIn.GetItem("basket"), "a login starts empty: somebody else may have filled it")
		})
	}
}
