package db

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// turnEngines are handles on a pool of one connection, over the recording driver.
var turnEngines = map[string]func(t *testing.T, r *recording) *gorm.DB{
	"postgres": func(t *testing.T, r *recording) *gorm.DB {
		handle := recordingGorm(t, r)
		oneConnection(t, handle)
		return handle
	},
	"mysql": func(t *testing.T, r *recording) *gorm.DB {
		handle, err := gorm.Open(mysql.New(mysql.Config{Conn: sql.OpenDB(r), SkipInitializeWithVersion: true}),
			&gorm.Config{Logger: logger.Discard})
		require.NoError(t, err)
		oneConnection(t, handle)
		return handle
	},
}

func oneConnection(t *testing.T, handle *gorm.DB) {
	t.Helper()
	pool, err := handle.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
}

func pollFast(t *testing.T) {
	t.Helper()
	poll, remind := turnPoll, turnRemind
	turnPoll, turnRemind = time.Millisecond, 3*time.Millisecond
	t.Cleanup(func() { turnPoll, turnRemind = poll, remind })
}

// inTime fails the test if run hangs, on a connection that this run holds itself for example.
func inTime(t *testing.T, run func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		run()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("it hangs")
	}
}

var widgets = execMigration{name: "m1", sql: "CREATE TABLE widgets (id int)"}

// TestAMigrationWaitsForItsTurnAndLooksAgain: of two runs at the same time, both ran the migration.
func TestAMigrationWaitsForItsTurnAndLooksAgain(t *testing.T) {
	pollFast(t)
	for name, open := range turnEngines {
		t.Run(name, func(t *testing.T) {
			t.Run("the other run applies it", func(t *testing.T) {
				r := &recording{taken: 2, applied: map[string]bool{}}
				r.whileHeld = func() { r.applied["m1"] = r.taken == 0 }
				logged := captureCommandLog(t)
				inTime(t, func() { assert.NoError(t, applyMigration(open(t, r), widgets)) })
				assert.NotContains(t, strings.Join(r.log, "\n"), "CREATE TABLE widgets")
				assert.Contains(t, strings.Join(logged.lines(), "\n"), "Waiting for our turn")
				assert.Contains(t, strings.Join(logged.lines(), "\n"), "Migration m1 was applied by another run")
			})
			t.Run("the other run fails", func(t *testing.T) {
				r := &recording{taken: 20}
				logged := captureCommandLog(t)
				inTime(t, func() { assert.NoError(t, applyMigration(open(t, r), widgets)) })
				assert.Equal(t, 1, strings.Count(strings.Join(r.log, "\n"), "CREATE TABLE widgets"))
				assert.Contains(t, strings.Join(logged.lines(), "\n"), "Still waiting")
			})
			t.Run("a seeder", func(t *testing.T) {
				r := &recording{taken: 1, applied: map[string]bool{}}
				r.whileHeld = func() { r.applied["s1"] = true }
				inTime(t, func() { assert.NoError(t, applySeeder(open(t, r), twoModels("s1"))) })
				assert.NotContains(t, strings.Join(r.log, "\n"), "INSERT")
			})
		})
	}
}

// TestADatabaseWithoutALockIsMigratedAsBefore: a proxy or a compatible engine may not know the function.
func TestADatabaseWithoutALockIsMigratedAsBefore(t *testing.T) {
	for name, open := range turnEngines {
		t.Run(name, func(t *testing.T) {
			r := &recording{failQuery: "_LOCK("}
			if name == "postgres" {
				r.failQuery = "pg_try_advisory_xact_lock"
			}
			logged := captureCommandLog(t)
			inTime(t, func() { assert.NoError(t, applyMigration(open(t, r), widgets)) })
			writes := withoutReads(r.log)
			require.GreaterOrEqual(t, len(writes), 4)
			assert.Equal(t, "tx: CREATE TABLE widgets (id int)", writes[len(writes)-3])
			assert.Equal(t, "COMMIT", writes[len(writes)-1])
			assert.Contains(t, strings.Join(logged.lines(), "\n"), "The database gives no lock")
		})
	}
}

type panickingMigration struct{ execMigration }

func (panickingMigration) Up() core.MigrationClosure { return func(*gorm.DB) error { panic("broken") } }

// TestAMigrationThatPanicsEndsItsTurn: a connection is not given back while a transaction is open on it,
// so the panic never came out.
func TestAMigrationThatPanicsEndsItsTurn(t *testing.T) {
	for name, open := range turnEngines {
		t.Run(name, func(t *testing.T) {
			r := &recording{}
			inTime(t, func() {
				assert.PanicsWithValue(t, "broken", func() { _ = applyMigration(open(t, r), panickingMigration{widgets}) })
			})
			assert.Contains(t, r.log, "ROLLBACK")
			if name == "mysql" {
				assert.Contains(t, r.log[len(r.log)-1], "RELEASE_LOCK")
			}
		})
	}
}

// TestTheMySQLLockIsHeldPastTheCommit, and on the connection of the transaction: until the row that
// records the migration is there for the next run to see.
func TestTheMySQLLockIsHeldPastTheCommit(t *testing.T) {
	r := &recording{}
	require.NoError(t, applyMigration(turnEngines["mysql"](t, r), widgets))
	joined := strings.Join(r.log, "\n")
	assert.Less(t, strings.Index(joined, "GET_LOCK"), strings.Index(joined, "BEGIN"))
	assert.Less(t, strings.Index(joined, "COMMIT"), strings.Index(joined, "RELEASE_LOCK"))
}

func TestTheMySQLLockIsNamedAfterTheDatabase(t *testing.T) {
	assert.Equal(t, "gorgany.migrate.shop", mysqlLockName("shop"))
	long := mysqlLockName(strings.Repeat("a", 64))
	assert.Len(t, long, maxMySQLLockName)
	assert.NotEqual(t, long, mysqlLockName(strings.Repeat("a", 63)+"b"))
}
