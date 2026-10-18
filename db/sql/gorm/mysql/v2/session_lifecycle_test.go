package v2

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"runtime"
	"runtime/pprof"
	"strings"
	"testing"
	"time"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func transactionSession(t *testing.T) (dbCore.ISession, *sql.DB, *connRecorder) {
	t.Helper()
	recorder := &connRecorder{}
	pool := sql.OpenDB(recorder)
	t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	handle, err := gorm.Open(mysql.New(mysql.Config{Conn: pool, SkipInitializeWithVersion: true}), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	ds := &gormMySQLDataSource{db: handle}
	session, err := ds.NewSession()
	require.NoError(t, err)
	return session, pool, recorder
}

func waitingTransactions() int {
	var stacks bytes.Buffer
	_ = pprof.Lookup("goroutine").WriteTo(&stacks, 2)
	return strings.Count(stacks.String(), "database/sql.(*Tx).awaitDone")
}

// Recovering an application panic must not retain a transaction's connection or its
// database/sql watcher. Goexit (including testing.FailNow) must run the same cleanup.
func TestTransactionReleasesResourcesAfterPanicOrGoexit(t *testing.T) {
	for _, exit := range []string{"panic", "goexit"} {
		t.Run(exit, func(t *testing.T) {
			session, pool, recorder := transactionSession(t)
			before := waitingTransactions()
			const attempts = 8
			for range attempts {
				done := make(chan struct{})
				returned := make(chan struct{}, 1)
				go func() {
					defer close(done)
					defer func() {
						if exit == "panic" {
							assert.Equal(t, "request panic", recover())
						}
					}()
					_ = session.Transaction(context.Background(), func(tx dbCore.IDBTransaction) error {
						// Also release resources if this regression test fails against the old implementation.
						t.Cleanup(func() { tx.(*transactionImpl).Executor.db.Rollback() })
						if exit == "panic" {
							panic("request panic")
						}
						runtime.Goexit()
						return nil
					})
					returned <- struct{}{}
				}()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("transaction did not unwind")
				}
				require.Empty(t, returned, "the callback must not resume after panic or Goexit")
				require.Zero(t, pool.Stats().InUse, "the abandoned transaction must return its connection")
			}
			log := recorder.statements()
			require.Len(t, log, attempts*2)
			for i := 0; i < len(log); i += 2 {
				assert.Equal(t, "conn1 BEGIN", log[i])
				assert.Equal(t, "conn1 ROLLBACK", log[i+1])
			}
			require.Eventually(t, func() bool { return waitingTransactions() <= before }, time.Second, time.Millisecond,
				"transaction watcher goroutines must exit after rollback")
		})
	}
}

type transactionContextKey struct{}

func TestTransactionCancellationReleasesConnection(t *testing.T) {
	session, pool, recorder := transactionSession(t)
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), transactionContextKey{}, "request"))
	defer cancel()
	failure := errors.New("callback stopped")
	err := session.Transaction(ctx, func(tx dbCore.IDBTransaction) error {
		handle := tx.(*transactionImpl).Executor.db
		t.Cleanup(func() { handle.Rollback() })
		assert.Equal(t, "request", handle.Statement.Context.Value(transactionContextKey{}))
		cancel()
		// Cancellation must release the connection even before the callback has returned.
		require.Eventually(t, func() bool { return pool.Stats().InUse == 0 }, time.Second, time.Millisecond)
		return failure
	})
	require.Same(t, failure, err, "the callback's error must be preserved")
	require.Equal(t, []string{"conn1 BEGIN", "conn1 ROLLBACK"}, recorder.statements())
	called := false
	err = session.Transaction(ctx, func(dbCore.IDBTransaction) error { called = true; return nil })
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, called, "a cancelled request must not open another transaction")
}

// A session-wide lock used to prevent even a cancelled transaction from returning while
// another callback ran. Each transaction derives its own GORM handle and needs no such lock.
func TestCancelledTransactionDoesNotWaitForAnotherCallback(t *testing.T) {
	session, _, _ := transactionSession(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- session.Transaction(context.Background(), func(dbCore.IDBTransaction) error {
			close(entered)
			<-release
			return nil
		})
	}()
	t.Cleanup(func() {
		close(release)
		select {
		case err := <-firstDone:
			assert.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Error("first transaction did not finish")
		}
	})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first transaction did not start")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	secondDone := make(chan error, 1)
	go func() {
		secondDone <- session.Transaction(ctx, func(dbCore.IDBTransaction) error {
			return errors.New("cancelled callback unexpectedly ran")
		})
	}()
	select {
	case err := <-secondDone:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("cancelled transaction waited for another callback")
	}
}
