package auth

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/db/orm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// renewalSetup is one session store behind one or more application servers.
type renewalSetup struct {
	name    string
	servers []*StandardAuthStrategy
	repo    *fakeSessionRepo // nil for the memory store
}

func (s renewalSetup) server(i int) *StandardAuthStrategy { return s.servers[i%len(s.servers)] }

// idleSession stores a session of user u-1 that is due for renewal, and returns its identifier.
func (s renewalSetup) idleSession(t *testing.T, id string) string {
	t.Helper()
	idle := time.Now().Add(-40 * time.Minute)
	if s.repo != nil {
		row := liveRow(id, "u-1")
		row.LastActivity = idle
		row.Attributes = AttributesMap{core.CSRFSessionKey: "token-" + id}
		s.repo.put(row)
		return id
	}
	session := NewSession(id, time.Now().Add(time.Hour))
	session.SetUserId("u-1")
	session.SetLastActivity(idle)
	session.SetItem(core.CSRFSessionKey, "token-"+id)
	require.NoError(t, s.servers[0].sessionManager.AddSession(session))
	return id
}

func renewalSetups() []renewalSetup {
	server := func(storage core.ISessionStorage, factory ISessionFactory) *StandardAuthStrategy {
		return strategyFor(sessionBackend{storage: storage, factory: factory})
	}
	onDatabase := func(repo *fakeSessionRepo) *StandardAuthStrategy {
		storage := newDbStorage(repo)
		factory := NewDbSessionFactory()
		factory.SetMediator(storage.mediator)
		return server(storage, factory)
	}
	one, two := newFakeSessionRepo(), newFakeSessionRepo()
	return []renewalSetup{
		{name: "memory", servers: []*StandardAuthStrategy{server(NewMemorySession(time.Hour), NewMemorySessionFactory())}},
		{name: "database", servers: []*StandardAuthStrategy{onDatabase(one)}, repo: one},
		{name: "two servers", servers: []*StandardAuthStrategy{onDatabase(two), onDatabase(two)}, repo: two},
	}
}

// atOnce runs the functions as simultaneously as goroutines get.
func atOnce(functions ...func()) {
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, function := range functions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			function()
		}()
	}
	close(start)
	wg.Wait()
}

// TestParallelRequestsSurviveARenewal: a page sends several requests at once. The first one
// renewed the session and deleted the identifier the others carried, so they were given an
// anonymous session whose cookie replaced the new one, and the user was logged out.
func TestParallelRequestsSurviveARenewal(t *testing.T) {
	for _, setup := range renewalSetups() {
		t.Run(setup.name, func(t *testing.T) {
			for round := 0; round < 50; round++ {
				id := setup.idleSession(t, "old-"+time.Now().Format("150405.000000000"))

				const requests = 6
				cookies := make([]*stubCookieManager, requests)
				sessions := make([]core.ISession, requests)
				request := make([]func(), requests)
				for i := range request {
					request[i] = func() {
						var message *stubMessageContext
						message, cookies[i] = requestCarrying(id)
						sessions[i] = setup.server(i).CurrentSession(contextWith(message))
					}
				}
				atOnce(request...)

				renewed := ""
				for i, session := range sessions {
					require.NotNil(t, session, "request %d lost its session", i)
					require.Equal(t, "u-1", session.GetUserId())
					require.Equal(t, "token-"+id, session.GetItem(core.CSRFSessionKey))
					require.NotEqual(t, id, session.GetId())
					if renewed == "" {
						renewed = session.GetId()
					}
					require.Equal(t, renewed, session.GetId(), "every request ends up on one session")

					sent := cookiesNamed(cookies[i], SessionCookieName())
					require.Len(t, sent, 1)
					require.Equal(t, renewed, sent[0].Value)
					require.Equal(t, 3600, sent[0].MaxAge)
				}

				// A request that was already on its way arrives later, on any server.
				late, lateCookies := requestCarrying(id)
				session := setup.server(round + 1).CurrentSession(contextWith(late))
				require.NotNil(t, session)
				require.Equal(t, renewed, session.GetId())
				require.Len(t, cookiesNamed(lateCookies, SessionCookieName()), 1)
			}
			if setup.repo != nil {
				authenticated := 0
				for _, row := range setup.repo.rows {
					if row.UserID != "" {
						authenticated++
					}
				}
				assert.Equal(t, 50, authenticated, "the sessions of the requests that were too late are deleted")
			}
		})
	}
}

// TestALogoutEndsASessionThatIsBeingRenewed: a logout that arrived during a renewal deleted the
// old identifier, and the session it had just been moved to stayed alive.
func TestALogoutEndsASessionThatIsBeingRenewed(t *testing.T) {
	for _, setup := range renewalSetups() {
		t.Run(setup.name, func(t *testing.T) {
			for round := 0; round < 200; round++ {
				id := setup.idleSession(t, "old-"+time.Now().Format("150405.000000000"))
				renewing, renewingCookies := requestCarrying(id)
				leaving, _ := requestCarrying(id)

				var renewed core.ISession
				atOnce(
					func() { renewed = setup.server(0).CurrentSession(contextWith(renewing)) },
					func() { assert.NoError(t, setup.server(1).Logout(contextWith(leaving))) },
				)

				identifiers := []string{id}
				if renewed != nil {
					identifiers = append(identifiers, renewed.GetId())
				}
				for _, cookie := range cookiesNamed(renewingCookies, SessionCookieName()) {
					identifiers = append(identifiers, cookie.Value)
				}
				for _, identifier := range identifiers {
					for i := range setup.servers {
						session := sessionById(t, setup.server(i).sessionManager, identifier)
						require.Nil(t, session, "round %d: %s is alive after the logout", round, identifier)
					}
				}
			}
			if setup.repo != nil {
				for id, row := range setup.repo.rows {
					assert.Empty(t, row.UserID, "%s still belongs to the user", id)
				}
			}
		})
	}
}

// TestTheRenewedIdentifierLeadsOnForAMinute, and not to whoever holds the cookie afterwards.
func TestTheRenewedIdentifierLeadsOnForAMinute(t *testing.T) {
	for _, setup := range renewalSetups() {
		t.Run(setup.name, func(t *testing.T) {
			storage := setup.server(0).sessionManager
			old := sessionById(t, storage, setup.idleSession(t, "old"))
			next := sessionById(t, storage, setup.idleSession(t, "next"))

			replacer, ok := setup.server(0).replacer()
			require.True(t, ok)
			replaced, err := replacer.replaceSession(old, versionOf(old), next, time.Now().Add(-time.Second))
			require.NoError(t, err)
			require.True(t, replaced)

			assert.Nil(t, sessionById(t, setup.server(1).sessionManager, "old"))
			assert.NotNil(t, sessionById(t, setup.server(1).sessionManager, "next"))

			replaced, err = replacer.replaceSession(old, versionOf(old), next, time.Now().Add(time.Minute))
			require.NoError(t, err)
			assert.False(t, replaced, "a session is replaced once")
		})
	}
}

// TestALoginLeavesNoWayFromTheOldIdentifier: whoever chose the identifier a user logged in on
// must not be led to the session of the user, not for a minute either.
func TestALoginLeavesNoWayFromTheOldIdentifier(t *testing.T) {
	for _, setup := range renewalSetups() {
		t.Run(setup.name, func(t *testing.T) {
			for _, id := range []string{
				plantedSession(t, setup.server(0)).GetId(),
				setup.idleSession(t, "idle"), // renewed on the way to being replaced
			} {
				request, _ := requestCarrying(id)
				session, err := setup.server(0).Login(&stubUser{id: "u-2"}, contextWith(request))
				require.NoError(t, err)
				require.Equal(t, "u-2", session.GetUserId())
				for i := range setup.servers {
					assert.Nil(t, sessionById(t, setup.server(i).sessionManager, id))
				}
			}
		})
	}
}

// TestAStaleWriterDoesNotReviveARenewedSession: a request on another server still holds the old
// session when it is renewed, and writes to it.
func TestAStaleWriterDoesNotReviveARenewedSession(t *testing.T) {
	setup := renewalSetups()[2]
	id := setup.idleSession(t, "old")
	stale := sessionById(t, setup.server(1).sessionManager, id)

	request, _ := requestCarrying(id)
	renewed := setup.server(0).CurrentSession(contextWith(request))
	require.NotNil(t, renewed)

	stale.SetExpiry(time.Now().Add(24 * time.Hour))
	stale.SetUserId("u-1")
	require.NoError(t, setup.server(1).sessionManager.AddSession(stale), "the new session has it all")
	stale.SetUserId("u-2")
	require.ErrorIs(t, setup.server(1).sessionManager.AddSession(stale), orm.ErrRowGone)
	assert.Equal(t, "u-1", storedRow(t, setup.repo, renewed.GetId()).GetUserId())

	row := storedRow(t, setup.repo, id)
	assert.Empty(t, row.UserID)
	successor, until := row.succession()
	assert.Equal(t, renewed.GetId(), successor)
	assert.WithinDuration(t, time.Now().Add(time.Minute), until, 5*time.Second, "a later expiry does not prolong it")
}

// TestARevocationThatCannotSeeTheRowIsOwed: the row may lead to another session, so deleting it
// unread could leave that one alive for good.
func TestARevocationThatCannotSeeTheRowIsOwed(t *testing.T) {
	repo := &unreadableRepo{fakeSessionRepo: newFakeSessionRepo()}
	storage := newDbStorage(repo)
	repo.put(liveRow("s", "u-1"))

	repo.err = errors.New("connection lost")
	_, err := storage.RevokeSession("s")
	require.ErrorIs(t, err, repo.err)
	assert.True(t, repo.has("s"))
	assert.True(t, storage.RevocationPending("s"))

	repo.err = nil
	withoutRetryBackoff(t)
	assert.Nil(t, sessionById(t, storage, "s"))
	assert.False(t, repo.has("s"))
}

type unreadableRepo struct {
	*fakeSessionRepo
	err error
}

func (r *unreadableRepo) FindById(id string) (*DbSessionEntity, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.fakeSessionRepo.FindById(id)
}

// TestAFailedRenewalKeepsTheOldSessionAndNoOther: the new session is stored first, so it has to go
// when the old one cannot be replaced. The request goes on with the old one: without a session it
// would be given an anonymous one, and its cookie would log the user out over one failed write.
func TestAFailedRenewalKeepsTheOldSessionAndNoOther(t *testing.T) {
	setup := renewalSetups()[1]
	id := setup.idleSession(t, "old")
	setup.repo.beforeSave = func(saved string) {
		setup.repo.saveErr = nil
		if saved == id {
			setup.repo.saveErr = errors.New("connection lost")
		}
	}

	request, cookies := requestCarrying(id)
	current := setup.server(0).CurrentSession(contextWith(request))
	require.NotNil(t, current)
	assert.Equal(t, id, current.GetId())
	assert.Equal(t, "u-1", current.GetUserId())
	assert.Empty(t, cookiesNamed(cookies, SessionCookieName()))
	assert.Len(t, setup.repo.rows, 1, "only the old session is left")
	assert.True(t, setup.repo.has(id))

	setup.repo.beforeSave, setup.repo.saveErr = nil, nil
	request, _ = requestCarrying(id)
	assert.NotEqual(t, id, setup.server(0).CurrentSession(contextWith(request)).GetId(), "and the next request renews it")
}

// ownRepository is an application's, which embeds the framework's and keeps its rows elsewhere.
type ownRepository struct {
	*DbSessionRepository
	rows    map[string]*DbSessionEntity
	deleted []string
}

func (r *ownRepository) FindById(id string) (*DbSessionEntity, error) { return r.rows[id], nil }
func (r *ownRepository) DeleteById(id string) (bool, error) {
	r.deleted = append(r.deleted, id)
	_, ok := r.rows[id]
	delete(r.rows, id)
	return ok, nil
}

// TestARepositoryThatEmbedsOursIsAskedToDelete: the method that deletes one version of a row is
// promoted from the embedded repository, and was called instead of the application's DeleteById.
func TestARepositoryThatEmbedsOursIsAskedToDelete(t *testing.T) {
	for name, embedded := range map[string]*DbSessionRepository{"wired": {}, "not wired": nil} {
		repo := &ownRepository{DbSessionRepository: embedded, rows: map[string]*DbSessionEntity{"s": liveRow("s", "u-1")}}
		storage := NewDbSessionStorageWithRepository(time.Hour, repo)
		revoked, err := storage.RevokeSession("s")
		require.NoError(t, err, name)
		assert.True(t, revoked, name)
		assert.Equal(t, []string{"s"}, repo.deleted, name)
	}
	_, ours := versionedDelete(NewDbSessionRepository())
	assert.True(t, ours, "our own still deletes only the version it has read")
}

// TestARenewalDoesNotCarryAUserTheSessionLost: the user id is read before the new session is
// stored, and the old session may change hands in between.
func TestARenewalDoesNotCarryAUserTheSessionLost(t *testing.T) {
	for _, setup := range renewalSetups() {
		t.Run(setup.name, func(t *testing.T) {
			storage := setup.server(0).sessionManager
			old := sessionById(t, storage, setup.idleSession(t, "old"))
			next := sessionById(t, storage, setup.idleSession(t, "next"))
			old.SetUserId("")

			replacer, _ := setup.server(0).replacer()
			replaced, err := replacer.replaceSession(old, versionOf(old), next, time.Now().Add(time.Minute))
			require.NoError(t, err)
			assert.False(t, replaced)
			assert.Equal(t, "old", sessionById(t, storage, "old").GetId())
		})
	}
}

// TestAStorageWithItsOwnRevocationIsAskedForIt: it embeds one of ours, and with it the way to
// replace a session past RevokeSession.
func TestAStorageWithItsOwnRevocationIsAskedForIt(t *testing.T) {
	storage := &recordingRevocations{MemorySession: NewMemorySession(time.Hour)}
	strategy := strategyFor(sessionBackend{storage: storage, factory: NewMemorySessionFactory()})
	id := renewalSetup{servers: []*StandardAuthStrategy{strategy}}.idleSession(t, "old")

	request, _ := requestCarrying(id)
	require.NotNil(t, strategy.CurrentSession(contextWith(request)))
	assert.Equal(t, []string{id}, storage.revoked)
}

type recordingRevocations struct {
	*MemorySession
	revoked []string
}

func (r *recordingRevocations) RevokeSession(id string) (bool, error) {
	r.revoked = append(r.revoked, id)
	return r.MemorySession.RevokeSession(id)
}

// TestALogoutSeesARenewalOnAnotherServer holds the logout between reading the row and deleting
// it, and renews the session on the other server meanwhile.
func TestALogoutSeesARenewalOnAnotherServer(t *testing.T) {
	setup := renewalSetups()[2]
	id := setup.idleSession(t, "old")

	var once sync.Once
	var renewed core.ISession
	setup.repo.beforeDelete = func(string) {
		once.Do(func() {
			request, _ := requestCarrying(id)
			renewed = setup.server(0).CurrentSession(contextWith(request))
		})
	}

	request, _ := requestCarrying(id)
	require.NoError(t, setup.server(1).Logout(contextWith(request)))

	require.NotNil(t, renewed, "the renewal ran inside the logout")
	assert.Nil(t, sessionById(t, setup.server(0).sessionManager, renewed.GetId()))
	assert.Empty(t, setup.repo.rows)
}

// TestAChangeDuringARenewalIsKept: a request that was under way holds the session that was renewed.
// The flag it cleared was copied to the new one before, and nothing cleared it there.
func TestAChangeDuringARenewalIsKept(t *testing.T) {
	for _, setup := range renewalSetups() {
		t.Run(setup.name, func(t *testing.T) {
			prepare := func(id string) core.ISession {
				setup.idleSession(t, id)
				if setup.repo != nil {
					row := storedRow(t, setup.repo, id)
					row.Attributes["impersonator"] = "admin"
					setup.repo.put(row)
				} else {
					sessionById(t, setup.server(0).sessionManager, id).SetItem("impersonator", "admin")
				}
				return sessionById(t, setup.server(1).sessionManager, id)
			}
			change := func(held core.ISession) {
				held.ClearItem("impersonator")
				held.SetItem("basket", "pears")
			}
			check := func(id, when string) {
				later, _ := requestCarrying(id)
				session := setup.server(0).CurrentSession(contextWith(later))
				require.NotNil(t, session, when)
				assert.Equal(t, "u-1", session.GetUserId(), when)
				assert.Empty(t, session.GetItem("impersonator"), when)
				assert.Equal(t, "pears", session.GetItem("basket"), when)
				assert.Equal(t, "token-"+id, session.GetItem(core.CSRFSessionKey), when)
			}

			held := prepare("changed-afterwards")
			request, _ := requestCarrying("changed-afterwards")
			renewed := setup.server(0).CurrentSession(contextWith(request))
			require.NotEqual(t, "changed-afterwards", renewed.GetId())
			change(held)
			check("changed-afterwards", "after the renewal")
			if status, ok := held.(core.ISessionWriteStatus); ok {
				assert.NoError(t, status.PendingWriteError())
			}

			for round := range 50 {
				id := fmt.Sprintf("changed-meanwhile-%d", round)
				held := prepare(id)
				request, _ := requestCarrying(id)
				atOnce(
					func() { setup.server(0).CurrentSession(contextWith(request)) },
					func() { change(held) })
				check(id, "during the renewal")
			}

			if setup.repo != nil {
				held := prepare("changed-while-stored")
				once := sync.Once{}
				setup.repo.beforeSave = func(id string) {
					if id != "changed-while-stored" {
						once.Do(func() { change(held) })
					}
				}
				request, _ := requestCarrying("changed-while-stored")
				setup.server(0).CurrentSession(contextWith(request))
				setup.repo.beforeSave = nil
				check("changed-while-stored", "while the new one is stored")
			}
		})
	}
}

// embeddingSession is a session of an application.
type embeddingSession struct{ *Session }

type embeddingFactory struct{ ISessionFactory }

func (f embeddingFactory) CreateSession(id string, until time.Time) core.ISession {
	return embeddingSession{f.ISessionFactory.CreateSession(id, until).(*Session)}
}

func TestASessionOfTheApplicationsOwnKeepsItsAttributes(t *testing.T) {
	strategy := strategyFor(sessionBackend{storage: NewMemorySession(time.Hour), factory: embeddingFactory{NewMemorySessionFactory()}})
	old := strategy.sessionFactory.CreateSession("own", time.Now().Add(time.Hour))
	old.SetUserId("u-1")
	old.SetItem("basket", "pears")
	old.SetLastActivity(time.Now().Add(-40 * time.Minute))
	require.NoError(t, strategy.sessionManager.AddSession(old))
	request, _ := requestCarrying("own")
	renewed := strategy.CurrentSession(contextWith(request))
	require.NotNil(t, renewed)
	assert.NotEqual(t, "own", renewed.GetId())
	assert.Equal(t, "pears", renewed.GetItem("basket"))
}

// versionOf returns the row version of a session, or 0 for one in memory.
func versionOf(session core.ISession) int64 {
	if stored, ok := session.(interface{ GetVersion() int64 }); ok {
		return stored.GetVersion()
	}
	return 0
}
