package db

import (
	"context"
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

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
)

// turnHandles are handles on a pool of one connection, over the recording driver.
var turnHandles = map[string]func(t *testing.T, r *recording) *gorm.DB{
	"postgres": func(t *testing.T, r *recording) *gorm.DB { return onePool(t, recordingGorm(t, r)) },
	"mysql": func(t *testing.T, r *recording) *gorm.DB {
		handle, err := gorm.Open(mysql.New(mysql.Config{Conn: sql.OpenDB(r), SkipInitializeWithVersion: true}),
			&gorm.Config{Logger: logger.Discard})
		require.NoError(t, err)
		return onePool(t, handle)
	},
}

func onePool(t *testing.T, handle *gorm.DB) *gorm.DB {
	t.Helper()
	pool, err := handle.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	return handle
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

func eachTurnEngine(t *testing.T, run func(t *testing.T, open func(t *testing.T, r *recording) *gorm.DB)) {
	pollFast(t)
	for name, open := range turnHandles {
		t.Run(name, func(t *testing.T) { run(t, open) })
	}
}

func contextOf(handle *gorm.DB) core.IDBContext {
	return &fakeDBContext{sources: map[string]dbCore.IDataSource{"default": &fakeDataSource{driver: handle}}}
}

var widgets = execMigration{name: "m1", sql: "CREATE TABLE widgets (id int)"}

// TestARunWaitsForItsTurnAndThenLooks: of two runs at the same time, both ran the migration.
func TestARunWaitsForItsTurnAndThenLooks(t *testing.T) {
	eachTurnEngine(t, func(t *testing.T, open func(t *testing.T, r *recording) *gorm.DB) {
		r := &recording{taken: 20, applied: map[string]bool{}}
		r.whileTaken = func() {
			assert.Empty(t, withoutReads(r.log), "nothing is changed before the turn")
			r.applied["m1"], r.applied["s1"] = r.taken == 0, r.taken == 0
		}
		handle, logged := open(t, r), captureCommandLog(t)

		withArgs(t, "db:migrate", "up")
		inTime(t, func() {
			MigrateCommand{dataContext: &stubDataContext{migrations: []core.IMigration{widgets}}, dbContext: contextOf(handle)}.
				Execute(context.Background())
		})
		assert.NotContains(t, strings.Join(r.log, "\n"), "CREATE TABLE widgets")
		assert.Contains(t, logged.text(), "Waiting for our turn")
		assert.Contains(t, logged.text(), "Still waiting for our turn")

		r.log, r.taken = nil, 1
		withArgs(t, "db:seed")
		inTime(t, func() {
			SeedCommand{dataContext: &stubDataContext{seeders: []core.ISeeder{twoModels("s1")}}, dbContext: contextOf(handle)}.
				Execute(context.Background())
		})
		assert.NotContains(t, strings.Join(withoutReads(r.log), "\n"), "INSERT")

		pool, err := handle.DB()
		require.NoError(t, err)
		assert.Equal(t, 1, pool.Stats().MaxOpenConnections, "as it was configured")
	})
}

// TestTheTurnHasAConnectionOfItsOwn, also when the pool has only one, and gives it back.
func TestTheTurnHasAConnectionOfItsOwn(t *testing.T) {
	eachTurnEngine(t, func(t *testing.T, open func(t *testing.T, r *recording) *gorm.DB) {
		r := &recording{}
		handle := open(t, r)
		inTime(t, func() {
			for range 3 {
				endTurn, err := takeTurn(handle)
				require.NoError(t, err)
				r.log = nil
				require.NoError(t, applyMigration(handle, widgets))
				assert.Len(t, r.log, 4, "the migration runs as if there were no lock: %v", r.log)
				endTurn()
				last := r.log[len(r.log)-1]
				assert.True(t, strings.Contains(last, "RELEASE_LOCK") || strings.Contains(last, "ROLLBACK"), last)
			}
		})
	})
}

// TestTheMigrationsKeepTheirConnection: what the application has set on it, a schema or a role, decides
// where they work.
func TestTheMigrationsKeepTheirConnection(t *testing.T) {
	eachTurnEngine(t, func(t *testing.T, open func(t *testing.T, r *recording) *gorm.DB) {
		r := &recording{}
		handle := open(t, r)
		require.NoError(t, handle.Exec("SET search_path TO tenant").Error)
		for range 3 {
			endTurn, err := takeTurn(handle)
			require.NoError(t, err)
			require.NoError(t, applyMigration(handle, widgets))
			endTurn()
		}
		tenant := "SET search_path TO tenant"
		assert.Equal(t, []string{tenant, tenant, tenant}, r.createdWith)
	})
}

// TestAllConnectionsOfThePoolAreKept: a migration may use a second one, past its transaction.
func TestAllConnectionsOfThePoolAreKept(t *testing.T) {
	eachTurnEngine(t, func(t *testing.T, open func(t *testing.T, r *recording) *gorm.DB) {
		handle := open(t, &recording{taken: 3})
		pool, err := handle.DB()
		require.NoError(t, err)
		pool.SetMaxOpenConns(2)
		pool.SetMaxIdleConns(2)
		connections := func() (first, second *sql.Conn) {
			first, err := pool.Conn(context.Background())
			require.NoError(t, err)
			second, err = pool.Conn(context.Background())
			require.NoError(t, err)
			return first, second
		}
		first, second := connections()
		for name, connection := range map[string]*sql.Conn{"a": first, "b": second} {
			_, err := connection.ExecContext(context.Background(), "SET search_path TO "+name)
			require.NoError(t, err)
		}
		require.NoError(t, second.Close())
		require.NoError(t, first.Close())

		inTime(t, func() {
			endTurn, err := takeTurn(handle)
			require.NoError(t, err)
			defer endTurn()
			first, second = connections()
			for want, connection := range map[string]*sql.Conn{"a": first, "b": second} {
				place, err := placeOf(connection, turnEngines[handle.Name()])
				require.NoError(t, err)
				assert.Equal(t, "shopSET search_path TO "+want, place, "in the same order")
				require.NoError(t, connection.Close())
			}
		})
	})
}

// TestARunWhoseConnectionsWereReplacedStops: the new ones do not have the schema of the application.
func TestARunWhoseConnectionsWereReplacedStops(t *testing.T) {
	eachTurnEngine(t, func(t *testing.T, open func(t *testing.T, r *recording) *gorm.DB) {
		handle := open(t, &recording{taken: 20})
		pool, err := handle.DB()
		require.NoError(t, err)
		pool.SetConnMaxLifetime(10 * time.Millisecond)
		require.NoError(t, handle.Exec("SET search_path TO tenant").Error)
		inTime(t, func() {
			_, err := takeTurn(handle)
			require.ErrorContains(t, err, `lead to "shop" now`)
		})
	})
}

func TestTheNoLockFlagReadsLikeAnyOther(t *testing.T) {
	for argument, want := range map[string]bool{
		"--no-lock": true, "-no-lock": true, "--no-lock=true": true, "--no-lock=1": true,
		"--no-lock=false": false, "--no-lock=0": false, "--no-lock=F": false, "--steps=1": false,
	} {
		withArgs(t, "db:migrate", "down", argument)
		assert.Equal(t, want, noLock(), argument)
	}
}

// TestNoLock: a migration may start db:seed itself, which would wait for that migration.
func TestNoLock(t *testing.T) {
	eachTurnEngine(t, func(t *testing.T, open func(t *testing.T, r *recording) *gorm.DB) {
		withArgs(t, "db:migrate", "up", "--no-lock")
		r := &recording{taken: 1 << 30}
		handle, logged := open(t, r), captureCommandLog(t)
		inTime(t, func() {
			MigrateCommand{dataContext: &stubDataContext{migrations: []core.IMigration{widgets}}, dbContext: contextOf(handle)}.
				Execute(context.Background())
		})
		assert.NotContains(t, strings.Join(r.log, "\n"), turnName)
		assert.Contains(t, strings.Join(r.log, "\n"), "tx: CREATE TABLE widgets")
		assert.Contains(t, logged.text(), "With --no-lock nothing keeps another")
	})
}

// TestADatabaseWithoutALockIsChangedAsBefore: a proxy or a compatible engine may not know the function,
// and a server may allow one connection only.
func TestADatabaseWithoutALockIsChangedAsBefore(t *testing.T) {
	eachTurnEngine(t, func(t *testing.T, open func(t *testing.T, r *recording) *gorm.DB) {
		for name, r := range map[string]*recording{
			"no function":          {failLock: true},
			"no second connection": {allowed: 1},
		} {
			t.Run(name, func(t *testing.T) {
				handle, logged := open(t, r), captureCommandLog(t)
				inTime(t, func() {
					endTurn, err := takeTurn(handle)
					require.NoError(t, err)
					defer endTurn()
					assert.NoError(t, applyMigration(handle, widgets))
				})
				assert.Contains(t, strings.Join(r.log, "\n"), "tx: CREATE TABLE widgets (id int)")
				assert.Contains(t, logged.text(), "The database gives no lock")
			})
		}
	})
}

// TestARunThatKnowsOfAnotherDoesNotGoOnWithoutTheLock: the other one may still be there.
func TestARunThatKnowsOfAnotherDoesNotGoOnWithoutTheLock(t *testing.T) {
	eachTurnEngine(t, func(t *testing.T, open func(t *testing.T, r *recording) *gorm.DB) {
		for name, fail := range map[string]func(r *recording){
			"the lock":                    func(r *recording) { r.failLock = true },
			"the connections of the pool": func(r *recording) { r.failQuery = "coalesce(" },
		} {
			t.Run(name, func(t *testing.T) {
				r := &recording{taken: 2}
				r.whileTaken = func() { fail(r) }
				inTime(t, func() {
					_, err := takeTurn(open(t, r))
					require.ErrorIs(t, err, errInjected)
					assert.Contains(t, err.Error(), "another db:migrate or db:seed was changing this database")
				})
			})
		}
	})
}

type panickingMigration struct{ execMigration }

func (panickingMigration) Up() core.MigrationClosure { return func(*gorm.DB) error { panic("broken") } }

func TestAMigrationThatPanicsEndsItsTurn(t *testing.T) {
	eachTurnEngine(t, func(t *testing.T, open func(t *testing.T, r *recording) *gorm.DB) {
		withArgs(t, "db:migrate", "up")
		r := &recording{}
		cmd := MigrateCommand{
			dataContext: &stubDataContext{migrations: []core.IMigration{panickingMigration{widgets}}},
			dbContext:   contextOf(open(t, r)),
		}
		inTime(t, func() { assert.PanicsWithValue(t, "broken", func() { cmd.Execute(context.Background()) }) })
		assert.Contains(t, r.log[len(r.log)-1], turnName)
	})
}

func TestAnEngineOfYourOwnHasNoLock(t *testing.T) {
	r := &recording{}
	handle := recordingGorm(t, r)
	handle.Dialector = renamedDialector{handle.Dialector}
	endTurn, err := takeTurn(handle)
	require.NoError(t, err)
	endTurn()
	assert.Empty(t, r.log)
}

type renamedDialector struct{ gorm.Dialector }

func (renamedDialector) Name() string { return "sqlite" }

func TestTheMySQLLockIsNamedAfterTheDatabase(t *testing.T) {
	assert.Equal(t, "gorgany.migrate.shop", mysqlLockName("shop"))
	long := mysqlLockName(strings.Repeat("a", 64))
	assert.Len(t, long, maxMySQLLockName)
	assert.NotEqual(t, long, mysqlLockName(strings.Repeat("a", 63)+"b"))
}
