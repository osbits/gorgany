package db

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/osbits/gorgany/v2/log"
	"gorm.io/gorm"
)

// Two deploys that ran db:migrate at the same time both found a migration missing and both ran it.
// The unique name in the `migrations` table was checked only when the second one recorded it. That
// rolls everything back on Postgres and SQL Server, but MySQL had committed what came before the
// migration's last DDL statement: amounts turned into cents were turned into cents twice.
//
// So every change of db:migrate and db:seed takes turns: see inTurn.

const (
	turnName = "gorgany.migrate"
	// turnKey takes the place of turnName on Postgres, which knows its advisory locks by number.
	turnKey int64 = 0x676f7267616e79 // "gorgany"

	// maxMySQLLockName is the longest name MySQL accepts.
	maxMySQLLockName = 64
)

// The lock is asked for again and again rather than waited for: a wait inside the database ends with
// the lock, statement or read timeout the connection is configured with.
var (
	turnPoll   = time.Second
	turnRemind = time.Minute
)

// errNotOurTurn is returned by an attempt while another run holds the lock.
var errNotOurTurn = errors.New("another db:migrate or db:seed is changing this database")

// noTurnError says that the database gives no lock at all.
type noTurnError struct{ cause error }

func (e *noTurnError) Error() string { return e.cause.Error() }
func (e *noTurnError) Unwrap() error { return e.cause }

// attempt runs change in a transaction, or returns errNotOurTurn or a noTurnError without having run it.
type attempt func(pool *gorm.DB, subject string, change func(tx *gorm.DB) error) error

// inTurn runs change in a transaction, while no other db:migrate or db:seed runs one on the same
// database. It waits as long as another one does. What the caller read before may be out of date by
// then, so change has to look again.
//
// The lock is one of the connection that change runs on. So it needs no second connection, which a
// pool of one does not have, and it ends with the process that holds it. On Postgres and SQL Server it
// belongs to the transaction, so it also works behind PgBouncer. On MySQL a transaction ends with
// every DDL statement, and the lock belongs to the connection.
//
// A database that gives no lock, such as one behind a proxy that refuses the function, is changed
// without it, as it was before there was one. So is one of an engine gorgany does not ship.
func inTurn(pool *gorm.DB, subject string, change func(tx *gorm.DB) error) error {
	try := attempt(inTransaction)
	switch pool.Name() {
	case "postgres":
		try = lockedInTransaction(fmt.Sprintf("advisory lock %d", turnKey), askPostgres)
	case sqlServerDialect:
		try = lockedInTransaction(fmt.Sprintf("the application lock %q", turnName), askSQLServer)
	case "mysql":
		try = lockedOnConnection
	}

	started := time.Now()
	reminded := started
	for waited := false; ; waited = true {
		err := try(pool, subject, change)

		var none *noTurnError
		switch {
		case errors.As(err, &none):
			log.Log().Warnf("The database gives no lock (%v), so nothing keeps another db:migrate or "+
				"db:seed from running %s at the same time", none.cause, subject)
			return inTransaction(pool, subject, change)
		case !errors.Is(err, errNotOurTurn):
			return err
		case !waited:
			log.Log().Infof("Waiting for our turn: %v", err)
		case time.Since(reminded) >= turnRemind:
			reminded = time.Now()
			log.Log().Infof("Still waiting, for %s now: %v", time.Since(started).Round(time.Second), err)
		}
		time.Sleep(turnPoll)
	}
}

// inTransaction runs change in a transaction, which it commits unless change fails. subject is what
// the errors name.
func inTransaction(pool *gorm.DB, subject string, change func(tx *gorm.DB) error) error {
	tx := pool.Begin()
	if tx.Error != nil {
		return fmt.Errorf("cannot begin a transaction for %s: %w", subject, tx.Error)
	}

	finished := false
	defer func() {
		// Also when change panics: the connection of a transaction that is still open cannot be
		// given back, and lockedOnConnection would wait for it for ever.
		if !finished {
			tx.Rollback()
		}
	}()
	if err := change(tx); err != nil {
		return err
	}

	finished = true
	if err := tx.Commit().Error; err != nil {
		return fmt.Errorf("cannot commit %s: %w", subject, err)
	}
	return nil
}

// lockedInTransaction is inTransaction with a lock that ends with the transaction. An attempt that
// does not get it ends its transaction too: under REPEATABLE READ the next look at the `migrations`
// table would not see what the other run has recorded meanwhile.
func lockedInTransaction(lock string, ask func(tx *gorm.DB) (bool, error)) attempt {
	return func(pool *gorm.DB, subject string, change func(tx *gorm.DB) error) error {
		return inTransaction(pool, subject, func(tx *gorm.DB) error {
			if granted, err := ask(tx); err != nil {
				return &noTurnError{cause: err}
			} else if !granted {
				return fmt.Errorf("%w, and holds %s", errNotOurTurn, lock)
			}
			return change(tx)
		})
	}
}

func askPostgres(tx *gorm.DB) (granted bool, err error) {
	err = tx.Raw("SELECT pg_try_advisory_xact_lock(?)", turnKey).Row().Scan(&granted)
	return granted, err
}

func askSQLServer(tx *gorm.DB) (bool, error) {
	var result int
	if err := tx.Raw("DECLARE @result int; EXEC @result = sp_getapplock @Resource = ?, "+
		"@LockMode = 'Exclusive', @LockOwner = 'Transaction', @LockTimeout = 0; SELECT @result", turnName).
		Row().Scan(&result); err != nil {
		return false, err
	}
	if result < -1 {
		return false, fmt.Errorf("sp_getapplock returned %d", result)
	}
	return result >= 0, nil // -1: somebody else has it
}

// lockedOnConnection is inTransaction on a connection that holds a MySQL lock.
func lockedOnConnection(pool *gorm.DB, subject string, change func(tx *gorm.DB) error) error {
	connected := false
	err := pool.Connection(func(connection *gorm.DB) error {
		connected = true
		connection = connection.Session(&gorm.Session{NewDB: true}) // on the same connection

		name, granted, err := askMySQL(connection)
		if err != nil {
			return &noTurnError{cause: err}
		} else if !granted {
			return fmt.Errorf("%w, and holds the lock %q", errNotOurTurn, name)
		}
		// If this fails the connection is lost, and the lock with it.
		defer func() { _ = connection.Exec("DO RELEASE_LOCK(?)", name).Error }()

		return inTransaction(connection, subject, change)
	})
	if err != nil && !connected {
		return fmt.Errorf("cannot begin a transaction for %s: %w", subject, err)
	}
	return err
}

func askMySQL(connection *gorm.DB) (name string, granted bool, err error) {
	var database sql.NullString
	if err := connection.Raw("SELECT DATABASE()").Row().Scan(&database); err != nil {
		return "", false, err
	}
	name = mysqlLockName(database.String)

	var result sql.NullInt64
	if err := connection.Raw("SELECT GET_LOCK(?, 0)", name).Row().Scan(&result); err != nil {
		return "", false, err
	}
	if !result.Valid {
		return "", false, errors.New("GET_LOCK returned NULL")
	}
	return name, result.Int64 == 1, nil
}

// mysqlLockName names the lock of one database. MySQL shares its locks among all databases of a server.
func mysqlLockName(database string) string {
	name := turnName + "." + database
	if len(name) > maxMySQLLockName {
		name = fmt.Sprintf("%s.%x", turnName, sha256.Sum256([]byte(database)))[:maxMySQLLockName]
	}
	return name
}
