package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"sync"
	"time"

	"github.com/osbits/gorgany/v2/log"
	"gorm.io/gorm"
)

// Two deploys that ran db:migrate at the same time both found a migration missing and both ran it.
// The unique name in the `migrations` table was checked only when the second one recorded it. That
// rolls everything back on Postgres and SQL Server, but MySQL had committed what came before the
// migration's last DDL statement: amounts turned into cents were turned into cents twice.
//
// So db:migrate and db:seed take turns on a database: see takeTurn.

const (
	turnName = "gorgany.migrate"

	// turnComment marks the statements of the lock, for whoever looks for its connection in the database.
	turnComment = " /* " + turnName + " */"

	// turnClass is the first half of the number of the advisory lock on Postgres, and says whose it is.
	// The other half is made from the schema.
	turnClass int32 = 0x67726779 // "grgy"

	// maxMySQLLockName is the longest name MySQL accepts.
	maxMySQLLockName = 64
)

var (
	// The lock is asked for again and again rather than waited for: a wait inside the database ends
	// with the lock, statement or read timeout the connection is configured with.
	turnPoll   = 250 * time.Millisecond
	turnRemind = time.Minute

	// turnKeep is how often the connection that holds the lock is used, so that a timeout for idle
	// connections does not end it.
	turnKeep = 5 * time.Second

	// turnAnswer is how long the database may take for what the lock needs.
	turnAnswer = 10 * time.Second
)

// turnLock is a lock of one engine. The statements run on one connection.
type turnLock struct {
	holder string // the lock as its engine knows it, for the log
	open   string // begins what the lock belongs to; empty if that is the connection
	ask    string // selects 1 if the lock is granted, and 0 if another connection has it
	settle string // follows ask; empty if nothing has to
	free   string
	args   []any // of ask and free
}

// turnEngine is how one engine locks.
type turnEngine struct {
	// place selects what a run works on, asked on a connection of the migrations.
	place string
	// lock returns the lock for that place. It is given the connection that is to hold it.
	lock func(place string, connection *sql.Conn) *turnLock
	// waitsAlone says that a run that waits must have no other connection to the database.
	waitsAlone bool
}

var turnEngines = map[string]turnEngine{
	"postgres": {
		place: "SELECT coalesce(current_schema(), '')",
		// A lock of the transaction and not of the session, which PgBouncer would lose: it may send each
		// statement outside a transaction to another session.
		//
		// The transaction must not keep a snapshot. CREATE INDEX CONCURRENTLY waits for every older one,
		// and would wait for the run that it is part of. Under READ COMMITTED a snapshot ends with its
		// statement, but only once the next one has replaced the portal. SET does, and has none itself.
		lock: func(schema string, _ *sql.Conn) *turnLock {
			hash := fnv.New32a()
			_, _ = hash.Write([]byte(schema))
			return &turnLock{
				holder: fmt.Sprintf("the advisory lock with the classid %d", turnClass),
				open:   "BEGIN ISOLATION LEVEL READ COMMITTED" + turnComment,
				ask: fmt.Sprintf("SELECT CASE WHEN pg_try_advisory_xact_lock(%d, %d) THEN 1 ELSE 0 END",
					turnClass, int32(hash.Sum32())) + turnComment,
				settle: "SET LOCAL idle_in_transaction_session_timeout = 0" + turnComment,
				free:   "ROLLBACK" + turnComment,
			}
		},
	},
	"mysql": {
		place: "SELECT coalesce(DATABASE(), '')",
		lock: func(database string, _ *sql.Conn) *turnLock {
			name := mysqlLockName(database)
			return &turnLock{
				holder: fmt.Sprintf("the lock %q", name),
				ask:    "SELECT GET_LOCK(?, 0)" + turnComment,
				free:   "DO RELEASE_LOCK(?)" + turnComment,
				args:   []any{name},
			}
		},
	},
	sqlServerDialect: {
		place: "SELECT DB_NAME()",
		// Held in tempdb: a connection to the database itself is in the way of an ALTER DATABASE that needs
		// the database alone. Azure SQL does not let a connection change its database, and has the lock in
		// that database. The pool's connections have nothing to lose: the driver resets them each time.
		waitsAlone: true,
		lock: func(database string, connection *sql.Conn) *turnLock {
			where := "in tempdb"
			ctx, cancel := context.WithTimeout(context.Background(), turnAnswer)
			defer cancel()
			if _, err := connection.ExecContext(ctx, "USE tempdb"); err != nil {
				where = "in the database"
			}
			name := turnName + "." + database
			return &turnLock{
				holder: fmt.Sprintf("the application lock %q %s", name, where),
				ask: "DECLARE @result int; EXEC @result = sp_getapplock @Resource = @p1, " +
					"@LockMode = 'Exclusive', @LockOwner = 'Session', @LockTimeout = 0; " +
					"SELECT CASE WHEN @result >= 0 THEN 1 WHEN @result = -1 THEN 0 END",
				free: "EXEC sp_releaseapplock @Resource = @p1, @LockOwner = 'Session'",
				args: []any{name},
			}
		},
	},
}

// mysqlLockName names the lock of one database. MySQL shares its locks among all databases of a server.
func mysqlLockName(database string) string {
	name := turnName + "." + database
	if len(name) > maxMySQLLockName {
		name = fmt.Sprintf("%s.%x", turnName, sha256.Sum256([]byte(database)))[:maxMySQLLockName]
	}
	return name
}

// take asks for the lock once.
func (l *turnLock) take(connection *sql.Conn) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), turnAnswer)
	defer cancel()

	if l.open != "" {
		if _, err := connection.ExecContext(ctx, l.open); err != nil {
			return false, err
		}
	}
	var granted sql.NullInt64
	if err := connection.QueryRowContext(ctx, l.ask, l.args...).Scan(&granted); err != nil {
		return false, err
	}
	if !granted.Valid {
		return false, errors.New("the function for it failed")
	}
	if granted.Int64 != 1 {
		if l.open != "" { // or what waits here would be in the way of what it waits for
			return false, l.release(connection)
		}
		return false, nil
	}
	if l.settle != "" {
		if _, err := connection.ExecContext(ctx, l.settle); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (l *turnLock) release(connection *sql.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), turnAnswer)
	defer cancel()
	_, err := connection.ExecContext(ctx, l.free, l.args...)
	return err
}

// takeTurn waits until no other db:migrate or db:seed runs on the database, and returns the function
// that lets the next one in. What the caller read before may be out of date by then.
//
// The lock has a connection of its own, for which the pool may open one more than it is configured for.
// The migrations keep the connection that the pool has now, with everything the application has set on it,
// and may do what they want with their transaction and the pool. The lock ends with the process at the latest.
//
// A database that gives no lock, or no second connection, is changed without one, as it was before
// there was one. So is one of an engine that gorgany does not ship. But once the lock was refused, another
// run is known to be there, and an error is returned instead.
func takeTurn(gormInstance *gorm.DB) (func(), error) {
	nothing := func() {}
	engine, ok := turnEngines[gormInstance.Name()]
	if !ok {
		return nothing, nil
	}
	if noLock() {
		log.Log().Warnf("With --%s nothing keeps another db:migrate or db:seed from changing the database at "+
			"the same time", NoLockFlag)
		return nothing, nil
	}
	waiting := false
	withoutLock := func(cause error) (func(), error) {
		if waiting { // the other run may still be there, or a third one by now
			return nil, fmt.Errorf("another db:migrate or db:seed was changing this database, and "+
				"asking whether it still does failed: %w", cause)
		}
		log.Log().Warnf("The database gives no lock, so nothing keeps another db:migrate or db:seed from "+
			"changing it at the same time: %v", cause)
		return nothing, nil
	}

	pool, err := gormInstance.DB()
	if err != nil {
		return withoutLock(err)
	}
	limit := pool.Stats().MaxOpenConnections
	if limit > 0 {
		pool.SetMaxOpenConns(limit + 1)
	}
	restoreLimit := func() {
		if limit > 0 {
			pool.SetMaxOpenConns(limit)
		}
	}
	theirs, connection, err := checkOut(pool)
	if err != nil {
		restoreLimit()
		return withoutLock(err)
	}
	giveBack := func() {
		theirs.giveBack()
		_ = connection.Raw(discard) // it has nothing of what the application may have set on the others
		_ = connection.Close()
		restoreLimit()
	}
	place, err := placeOf(theirs[0], engine)
	if err != nil {
		giveBack()
		return withoutLock(err)
	}

	lock := engine.lock(place, connection)
	started := time.Now()
	reminded := started
	for ; ; waiting = true {
		granted, err := lock.take(connection)
		if err != nil {
			giveBack()
			return withoutLock(err)
		}
		if granted {
			break
		}

		if !waiting {
			log.Log().Infof("Waiting for our turn: another db:migrate or db:seed is changing this database, "+
				"and holds %s", lock.holder)
		} else if time.Since(reminded) >= turnRemind {
			reminded = time.Now()
			log.Log().Infof("Still waiting for our turn, for %s now: another db:migrate or db:seed holds %s",
				time.Since(started).Round(time.Second), lock.holder)
		}
		if engine.waitsAlone {
			theirs.end()
		}
		theirs.use()
		time.Sleep(turnPoll)
	}
	theirs.giveBack()

	// On a connection of the pool again. A pooler in front of the database may have taken both connections,
	// and have only one for them. And the pool may have replaced one that has reached its age.
	now, err := placeOf(pool, engine)
	if err != nil {
		giveBack()
		return withoutLock(fmt.Errorf("the lock needs a connection of its own: %w", err))
	}
	if now != place {
		giveBack()
		return nil, fmt.Errorf("the connections of the pool led to %q before this run waited for its turn, and "+
			"lead to %q now: set the schema or the database in the configuration of the datasource", place, now)
	}

	letGo := keepConnection(connection)
	return func() {
		letGo()
		_ = lock.release(connection) // so that the next run need not wait for the connection to end
		giveBack()
	}, nil
}

// connections are those the migrations will get, the one that is next first. An application may have set a
// schema or a role on them, and a new one would not have it.
type connections []*sql.Conn

// checkOut takes all connections out of the pool that wait in it, or a new one if there is none, and one
// more for the lock.
func checkOut(pool *sql.DB) (theirs connections, another *sql.Conn, err error) {
	for range max(pool.Stats().Idle, 1) {
		connection, err := pool.Conn(context.Background()) // which takes as long as it does for a migration
		if err != nil {
			theirs.giveBack()
			return nil, nil, err
		}
		theirs = append(theirs, connection)
	}

	ctx, cancel := context.WithTimeout(context.Background(), turnAnswer)
	defer cancel()
	another, err = pool.Conn(ctx)
	if err != nil {
		theirs.giveBack()
		return nil, nil, fmt.Errorf("the lock needs a connection of its own: %w", err)
	}
	return theirs, another, nil
}

// giveBack returns the connections to the pool, which hands out the last one first. It does nothing for
// those that are back or have ended.
func (c connections) giveBack() {
	for _, connection := range slices.Backward(c) {
		_ = connection.Close()
	}
}

func (c connections) end() {
	for _, connection := range c {
		_ = connection.Raw(discard)
	}
	c.giveBack()
}

// use keeps the connections from being closed for being idle. One that has ended is replaced by the pool.
func (c connections) use() {
	ctx, cancel := context.WithTimeout(context.Background(), turnAnswer)
	defer cancel()
	for _, connection := range c {
		_ = connection.PingContext(ctx)
	}
}

// discard is for sql.Conn.Raw, and ends the connection.
func discard(any) error { return driver.ErrBadConn }

func placeOf(connection interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, engine turnEngine) (place string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), turnAnswer)
	defer cancel()
	err = connection.QueryRowContext(ctx, engine.place+turnComment).Scan(&place)
	return place, err
}

// keepConnection uses connection from time to time, until the returned function is called.
func keepConnection(connection *sql.Conn) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var finished sync.WaitGroup
	finished.Go(func() {
		ticker := time.NewTicker(turnKeep)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			// No time limit: the driver would end the connection, which may only be slow.
			if err := connection.PingContext(ctx); err != nil && ctx.Err() == nil {
				log.Log().Warnf("The connection that held the lock is lost, so nothing keeps another db:migrate "+
					"or db:seed from changing the database at the same time any more: %v", err)
				return
			}
		}
	})
	return func() {
		cancel()
		finished.Wait()
	}
}
