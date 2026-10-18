package auth

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Hold the first successful save after its database write but before the
// mediator acknowledges its snapshot. Other replicas use the underlying repo.
type snapshotAckRepository struct {
	*fakeSessionRepo
	firstSaved chan struct{}
	release    chan struct{}
	saves      atomic.Int64
}

func (r *snapshotAckRepository) Save(session *DbSessionEntity) error {
	first := r.saves.Add(1) == 1
	if err := r.fakeSessionRepo.Save(session); err != nil {
		return err
	}
	if first {
		close(r.firstSaved)
		<-r.release
	}
	return nil
}

func snapshotAckFixture(t *testing.T) (*snapshotAckRepository, *DbSessionEntityWithMediator, *DbSessionEntityWithMediator, func()) {
	t.Helper()
	base := newFakeSessionRepo()
	row := liveRow("sid", "user-1")
	row.Attributes = AttributesMap{"mfa_verified": "yes", "obsolete": "old"}
	base.put(row)
	repo := &snapshotAckRepository{
		fakeSessionRepo: base,
		firstSaved:      make(chan struct{}),
		release:         make(chan struct{}),
	}
	var once sync.Once
	release := func() { once.Do(func() { close(repo.release) }) }
	t.Cleanup(release)
	local := sessionOn(t, NewDbSessionMediator(repo), "sid")
	remote := sessionOn(t, NewDbSessionMediator(base), "sid")
	return repo, local, remote, release
}

func startSnapshotAckWrite(t *testing.T, write func()) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		write()
	}()
	return done
}

func awaitSnapshotAckWrite(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("session write did not reach the expected checkpoint")
	}
}

func TestConcurrentHeartbeatPreservesRemoteSecurityRemoval(t *testing.T) {
	for _, removal := range []string{"identity", "attribute"} {
		t.Run(removal, func(t *testing.T) {
			repo, local, remote, release := snapshotAckFixture(t)
			first := startSnapshotAckWrite(t, func() { local.SetLastActivity(time.Now()) })
			awaitSnapshotAckWrite(t, repo.firstSaved)

			later := time.Now().Add(time.Second)
			second := startSnapshotAckWrite(t, func() { local.SetLastActivity(later) })
			require.Eventually(t, func() bool { return local.GetLastActivity().Equal(later) },
				5*time.Second, time.Millisecond, "the queued setter must mutate before the first save returns")

			if removal == "identity" {
				remote.SetUserId("")
			} else {
				remote.ClearItem("mfa_verified")
			}
			require.NoError(t, remote.PendingWriteError())
			release()
			awaitSnapshotAckWrite(t, first)
			awaitSnapshotAckWrite(t, second)
			require.NoError(t, local.PendingWriteError())

			row := storedRow(t, repo.fakeSessionRepo, "sid")
			require.Equal(t, later, row.LastActivity, "the older snapshot must not acknowledge the newer heartbeat")
			if removal == "identity" {
				require.Empty(t, row.UserID, "a heartbeat must not restore a remotely removed identity")
			} else {
				require.Empty(t, row.Attributes["mfa_verified"], "a heartbeat must not restore a cleared security flag")
			}
		})
	}
}

func TestSnapshotAcknowledgesOnlyItsOwnAttributeOperations(t *testing.T) {
	for _, mutation := range []string{"set", "clear", "clear_all"} {
		t.Run(mutation, func(t *testing.T) {
			repo, local, remote, release := snapshotAckFixture(t)
			first := startSnapshotAckWrite(t, func() { local.SetItem("mfa_verified", "yes") })
			awaitSnapshotAckWrite(t, repo.firstSaved)
			second := startSnapshotAckWrite(t, func() {
				switch mutation {
				case "set":
					local.SetItem("cart", "new")
				case "clear":
					local.ClearItem("obsolete")
				case "clear_all":
					local.ClearItems()
				}
			})
			require.Eventually(t, func() bool {
				if mutation == "set" {
					return local.GetItem("cart") == "new"
				}
				return local.GetItem("obsolete") == ""
			}, 5*time.Second, time.Millisecond, "the newer attribute operation must be queued")

			remote.ClearItem("mfa_verified")
			remote.SetItem("remote_only", "keep")
			require.NoError(t, remote.PendingWriteError())
			release()
			awaitSnapshotAckWrite(t, first)
			awaitSnapshotAckWrite(t, second)
			require.NoError(t, local.PendingWriteError())

			row := storedRow(t, repo.fakeSessionRepo, "sid")
			require.Empty(t, row.Attributes["mfa_verified"], "the acknowledged set must not be replayed after the remote clear")
			switch mutation {
			case "set":
				require.Equal(t, "new", row.Attributes["cart"])
				require.Equal(t, "keep", row.Attributes["remote_only"])
			case "clear":
				require.Empty(t, row.Attributes["obsolete"])
				require.Equal(t, "keep", row.Attributes["remote_only"])
			case "clear_all":
				require.Empty(t, row.Attributes, "a newer clear-all must survive even though it replaces the operation log")
			}
		})
	}
}

func TestLoadedSessionWithoutChangesDoesNotWriteStaleState(t *testing.T) {
	pair := newReplicaPair(t, "sid", "user-1")
	local := sessionOn(t, pair.b, "sid")
	remote := sessionOn(t, pair.a, "sid")
	remote.SetUserId("")
	remote.SetItem("remote_only", "keep")
	require.NoError(t, remote.PendingWriteError())

	var writes atomic.Int64
	pair.repo.beforeSave = func(string) { writes.Add(1) }
	require.NoError(t, pair.b.UpdateSession(local.DbSessionEntity))
	require.Zero(t, writes.Load(), "a clean loaded entity must not issue an unguarded full-row update")
	row := storedRow(t, pair.repo, "sid")
	require.Empty(t, row.UserID)
	require.Equal(t, "keep", row.Attributes["remote_only"])
}

func TestCreateSnapshotKeepsNewerMutationsPending(t *testing.T) {
	session := newCacheSession("new", "user-1")
	snapshot := session.Snapshot()
	session.SetUserId("user-2")
	session.SetItem("cart", "new")
	snapshot.Meta.IsLoaded = true
	session.AdoptPersistedMeta(snapshot)

	// A create's empty dirty set acknowledges the captured row, not mutations
	// made after capture. Verify those changes survive a later authoritative read.
	session.AdoptPersistedState(liveRow("new", "user-1"))
	require.Equal(t, "user-2", session.GetUserId())
	require.Equal(t, "new", session.GetItem("cart"))
	require.True(t, session.hasPendingWrite())
}
