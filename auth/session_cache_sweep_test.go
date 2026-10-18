package auth

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cacheSweepRepository struct {
	*fakeSessionRepo
	beforeFind         func(string)
	deleteExpiredCalls atomic.Int64
}

func (r *cacheSweepRepository) FindById(id string) (*DbSessionEntity, error) {
	if r.beforeFind != nil {
		r.beforeFind(id)
	}
	return r.fakeSessionRepo.FindById(id)
}

func (r *cacheSweepRepository) DeleteExpired() error {
	r.deleteExpiredCalls.Add(1)
	return r.fakeSessionRepo.DeleteExpired()
}

func newCacheSession(id, userID string) *DbSessionEntity {
	session := liveRow(id, userID)
	session.Meta.IsLoaded = false
	return session
}

func makeCacheSweepDue(m *DbSessionMediator) {
	m.mu.Lock()
	m.lastCacheSweep = time.Time{}
	m.mu.Unlock()
}

func TestDbSessionCacheExpiresWhenDatabaseGCRunsExternally(t *testing.T) {
	repo := &cacheSweepRepository{fakeSessionRepo: newFakeSessionRepo()}
	web := NewDbSessionMediator(repo)
	cron := NewDbSessionMediator(repo)
	active, err := web.CreateSession(newCacheSession("active", "user"))
	require.NoError(t, err)

	for batch := 0; batch < 3; batch++ {
		for i := 0; i < 100; i++ {
			entity, err := web.CreateSession(newCacheSession(fmt.Sprintf("abandoned-%d-%d", batch, i), ""))
			require.NoError(t, err)
			// Advance the cached and persisted state past expiry without sleeping.
			entity.SetExpiry(time.Now().Add(-time.Hour))
			repo.put(entity)
		}
		require.NoError(t, cron.ClearExpired())
		require.Len(t, repo.rows, 1, "the external sweep leaves only the active database row")

		makeCacheSweepDue(web)
		resolved, err := web.GetSession("active")
		require.NoError(t, err)
		assert.Same(t, active, resolved, "live sessions retain their shared identity")
		assert.Len(t, web.cache, 1, "abandoned sessions must not accumulate in the web process")
	}
	assert.EqualValues(t, 3, repo.deleteExpiredCalls.Load(), "local cache cleanup must not sweep the database")
}

func TestDbSessionCacheSweepsOnEveryGrowthPath(t *testing.T) {
	for _, operation := range []string{"create", "lookup", "update"} {
		t.Run(operation, func(t *testing.T) {
			repo := newFakeSessionRepo()
			mediator := NewDbSessionMediator(repo)
			stale, err := mediator.CreateSession(newCacheSession("stale", ""))
			require.NoError(t, err)
			stale.SetExpiry(time.Now().Add(-time.Hour))
			repo.put(stale)
			makeCacheSweepDue(mediator)

			active := newCacheSession("active", "user")
			switch operation {
			case "create":
				_, err = mediator.CreateSession(active)
			case "lookup":
				repo.put(active)
				active, err = mediator.GetSession("active")
			case "update":
				repo.put(active)
				active, err = repo.FindById("active")
				require.NoError(t, err)
				active.SetUserId("updated-user")
				err = mediator.UpdateSession(active)
			}
			require.NoError(t, err)
			assert.Len(t, mediator.cache, 1)
			assert.Same(t, active, mediator.cache["active"])
			assert.True(t, repo.has("stale"), "cache eviction leaves database maintenance to its owner")
		})
	}
}

func TestDbSessionCacheSweepIsRateLimited(t *testing.T) {
	repo := newFakeSessionRepo()
	mediator := NewDbSessionMediator(repo)
	_, err := mediator.CreateSession(newCacheSession("active", ""))
	require.NoError(t, err)

	stale := newCacheSession("stale", "")
	stale.SetExpiry(time.Now().Add(-time.Hour))
	_, err = mediator.CreateSession(stale)
	require.NoError(t, err)
	_, err = mediator.GetSession("active")
	require.NoError(t, err)
	assert.Len(t, mediator.cache, 2, "requests within one interval do not repeatedly scan the cache")

	// An explicit sweep must still run even immediately after an opportunistic one.
	require.NoError(t, mediator.ClearExpired())
	assert.Len(t, mediator.cache, 1)
}

func TestDbSessionCacheSweepPreservesAnInFlightRefresh(t *testing.T) {
	repo := &cacheSweepRepository{fakeSessionRepo: newFakeSessionRepo()}
	mediator := NewDbSessionMediator(repo)
	cached, err := mediator.CreateSession(newCacheSession("refresh", "old-user"))
	require.NoError(t, err)
	_, err = mediator.CreateSession(newCacheSession("trigger", ""))
	require.NoError(t, err)

	cached.SetExpiry(time.Now().Add(-time.Hour))
	// Clear the local dirty marker: this is an expired local copy of a session
	// whose expiry and identity have since changed on another replica.
	cached.AdoptPersistedMeta(cached.Snapshot())
	repo.put(newCacheSession("refresh", "new-user"))

	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	repo.beforeFind = func(id string) {
		if id == "refresh" {
			close(started)
			<-release
		}
	}
	var refreshed *DbSessionEntity
	var refreshErr error
	done := make(chan struct{})
	t.Cleanup(func() {
		unblock()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("session refresh did not stop during cleanup")
		}
	})
	go func() {
		defer close(done)
		refreshed, refreshErr = mediator.GetSession("refresh")
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("session refresh did not reach the repository")
	}

	makeCacheSweepDue(mediator)
	_, err = mediator.GetSession("trigger")
	require.NoError(t, err)
	mediator.mu.RLock()
	retained := mediator.cache["refresh"]
	mediator.mu.RUnlock()
	assert.Same(t, cached, retained, "an in-flight read must retain its canonical entity")

	unblock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("session refresh did not complete after release")
	}
	require.NoError(t, refreshErr)
	assert.Same(t, cached, refreshed)
	assert.False(t, refreshed.IsExpired())
	assert.Equal(t, "new-user", refreshed.GetUserId(), "the database remains authoritative")
}

func TestDbSessionCacheSweepIsRaceFree(t *testing.T) {
	repo := newFakeSessionRepo()
	mediator := NewDbSessionMediator(repo)
	active, err := mediator.CreateSession(newCacheSession("active", "user"))
	require.NoError(t, err)

	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			makeCacheSweepDue(mediator)
			stale := newCacheSession(fmt.Sprintf("stale-%d", i), "")
			stale.SetExpiry(time.Now().Add(-time.Hour))
			_, err := mediator.CreateSession(stale)
			assert.NoError(t, err)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			active.SetExpiry(time.Now().Add(time.Hour))
			assert.NoError(t, mediator.UpdateSession(active))
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			resolved, err := mediator.GetSession("active")
			assert.NoError(t, err)
			assert.Same(t, active, resolved)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			assert.NoError(t, mediator.ClearExpired())
		}
	}()
	wg.Wait()

	makeCacheSweepDue(mediator)
	_, err = mediator.GetSession("active")
	require.NoError(t, err)
	assert.Len(t, mediator.cache, 1)
	assert.Empty(t, mediator.ids.locks, "sweeping must not retain per-session locks")
}
