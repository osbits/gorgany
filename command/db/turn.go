package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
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

	// turnKeep is how often the connection that holds the lock is used, so that no timeout for idle
	// connections or transactions ends it.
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

// turnLockOf returns the lock of the engine that connection leads to, or nil for an engine that gorgany
// does not ship.
func turnLockOf(engine string, connection *sql.Conn) (*turnLock, error) {
	switch engine {
	case "postgres":
		// A lock of the transaction and not of the session, which PgBouncer would lose: it may send each
		// statement outside a transaction to another session.
		//
		// The transaction must not keep a snapshot. CREATE INDEX CONCURRENTLY waits for every older one,
		// and would wait for the run that it is part of. Under READ COMMITTED a snapshot ends with its
		// statement, but only once the next one has replaced the portal, which SHOW does without a
		// snapshot of its own.
		return &turnLock{
			holder: fmt.Sprintf("the advisory lock with the classid %d", turnClass),
			open:   "BEGIN ISOLATION LEVEL READ COMMITTED" + turnComment,
			ask: fmt.Sprintf("SELECT CASE WHEN pg_try_advisory_xact_lock(%d, hashtext(coalesce(current_schema(), ''))) "+
				"THEN 1 ELSE 0 END", turnClass) + turnComment,
			settle: "SHOW transaction_isolation" + turnComment,
			free:   "ROLLBACK" + turnComment,
		}, nil

	case sqlServerDialect:
		return &turnLock{
			holder: fmt.Sprintf("the application lock %q", turnName),
			ask: "DECLARE @result int; EXEC @result = sp_getapplock @Resource = '" + turnName + "', " +
				"@LockMode = 'Exclusive', @LockOwner = 'Session', @LockTimeout = 0; " +
				"SELECT CASE WHEN @result >= 0 THEN 1 WHEN @result = -1 THEN 0 END",
			free: "EXEC sp_releaseapplock @Resource = '" + turnName + "', @LockOwner = 'Session'",
		}, nil

	case "mysql":
		var database sql.NullString
		ctx, cancel := context.WithTimeout(context.Background(), turnAnswer)
		defer cancel()
		if err := connection.QueryRowContext(ctx, "SELECT DATABASE()"+turnComment).Scan(&database); err != nil {
			return nil, err
		}
		name := mysqlLockName(database.String)
		return &turnLock{
			holder: fmt.Sprintf("the lock %q", name),
			ask:    "SELECT GET_LOCK(?, 0)" + turnComment,
			free:   "DO RELEASE_LOCK(?)" + turnComment,
			args:   []any{name},
		}, nil
	}
	return nil, nil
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
// So nothing changes for the migrations: they run as if there were no lock, whatever they do with
// their transaction, their connection or the pool. The lock ends with the process at the latest.
//
// A database that gives no lock, or no second connection, is changed without one, as it was before
// there was one. So is one of an engine that gorgany does not ship. But once the lock was refused, another
// run is known to be there, and an error is returned instead.
func takeTurn(gormInstance *gorm.DB) (func(), error) {
	nothing := func() {}
	engine := gormInstance.Name()
	if engine != "postgres" && engine != "mysql" && engine != sqlServerDialect {
		return nothing, nil
	}
	withoutLock := func(cause error) (func(), error) {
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
	connection, err := pool.Conn(context.Background()) // which takes as long as it does for a migration
	if err != nil {
		restoreLimit(pool, limit)
		return withoutLock(err)
	}
	giveUp := func() {
		// Not back to the pool: nobody knows what is still open on it.
		_ = connection.Raw(func(any) error { return driver.ErrBadConn })
		_ = connection.Close()
		restoreLimit(pool, limit)
	}

	lock, err := turnLockOf(engine, connection)
	if err != nil {
		giveUp()
		return withoutLock(err)
	}

	started := time.Now()
	reminded := started
	for waiting := false; ; waiting = true {
		granted, err := lock.take(connection)
		if err != nil {
			giveUp()
			if waiting {
				return nil, fmt.Errorf("another db:migrate or db:seed was changing this database, and "+
					"asking whether it still does failed: %w", err)
			}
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
		time.Sleep(turnPoll)
	}

	// The migrations need a connection too, and the server or a proxy may allow only one.
	ctx, cancel := context.WithTimeout(context.Background(), turnAnswer)
	defer cancel()
	if err := pool.PingContext(ctx); err != nil {
		giveUp()
		return withoutLock(fmt.Errorf("it needs a second connection: %w", err))
	}

	letGo := keepConnection(connection)
	return func() {
		letGo()
		if err := lock.release(connection); err != nil {
			giveUp()
			return
		}
		_ = connection.Close()
		restoreLimit(pool, limit)
	}, nil
}

func restoreLimit(pool *sql.DB, limit int) {
	if limit > 0 {
		pool.SetMaxOpenConns(limit)
	}
}

// keepConnection uses connection from time to time, until the returned function is called.
func keepConnection(connection *sql.Conn) (stop func()) {
	done := make(chan struct{})
	var finished sync.WaitGroup
	finished.Go(func() {
		ticker := time.NewTicker(turnKeep)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
			}
			ctx, cancel := context.WithTimeout(context.Background(), turnAnswer)
			err := connection.PingContext(ctx)
			cancel()
			if err != nil {
				log.Log().Warnf("The connection that held the lock is lost, so nothing keeps another db:migrate "+
					"or db:seed from changing the database at the same time any more: %v", err)
				return
			}
		}
	})
	return func() {
		close(done)
		finished.Wait()
	}
}
