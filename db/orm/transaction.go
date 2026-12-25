package orm

import (
	"context"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
)

// Transaction runs fn in a transaction of session. fn gets a session for New whose statements are all
// stored when it returns nil, and none of them when it returns an error or panics:
//
//	err := orm.Transaction(ctx, session, func(session dbCore.ISession) error {
//		return orm.New[*Order](session).WithContext(ctx).Save(order)
//	})
//
// After a rollback the same entities can be saved again. What the ORM set on them is taken back: keys
// and versions the server gave, foreign keys, times. What the caller or a hook set stays.
//
// A transaction of the session fn gets is part of this one, and so is one of a session that wraps it.
// There are no savepoints. If the session of the application runs fn again, after a deadlock say, the
// first attempt counts as rolled back.
func Transaction(ctx context.Context, session dbCore.ISession, fn func(session dbCore.ISession) error) error {
	outer := transactionOf(session)
	if _, ok := outer.(*transaction); ok {
		return fn(session)
	}
	var open *transaction
	committed := false
	defer func() { // runs on a panic too
		if open != nil {
			open.end(committed)
		}
	}()
	err := session.Transaction(ctx, func(tx dbCore.IDBTransaction) error {
		if open != nil {
			open.end(false)
			open = nil
		}
		within := &transactionSession{ISession: session, tx: tx}
		if current := transactionOf(within); identical(current, outer) || isOwn(current) {
			return fn(within) // the session joined one that is open, and that ends elsewhere
		}
		open = &transaction{}
		within.own = open
		open.begin(tx)
		return fn(within)
	})
	committed = err == nil
	return err
}

// transactionSession is the session of one transaction.
type transactionSession struct {
	dbCore.ISession
	tx  dbCore.IDBTransaction
	own *transaction // nil for one that Transaction did not open
}

func (s *transactionSession) Executor() dbCore.IQueryExecutor { return s.tx }

func (s *transactionSession) Query() dbCore.IQueryBuilder { return s.tx.Query() }

func (s *transactionSession) Transaction(_ context.Context, fn func(dbCore.IDBTransaction) error) error {
	return fn(s.tx)
}

// Close does nothing: the transaction ends with the function it was opened for.
func (s *transactionSession) Close() error { return nil }

// transaction is one that Transaction opened, and what it takes to forget it.
type transaction struct {
	key        any
	rolledBack atomic.Bool

	mu   sync.Mutex
	undo []func()
}

// openTransactions are those that Transaction opened and that have not ended, by their
// IDBTransaction. The session of one may be wrapped by the application, and is recognised by this.
var openTransactions sync.Map

func (t *transaction) begin(tx dbCore.IDBTransaction) {
	if reflect.ValueOf(tx).Comparable() {
		t.key = tx
		openTransactions.Store(t.key, t)
	}
}

// onRollback has undo run when the transaction is rolled back, the last one first.
func (t *transaction) onRollback(undo func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.undo = append(t.undo, undo)
}

// end takes back what the transaction noted, unless it was committed, and lets go of what that takes.
// The entities refer to t from then on.
func (t *transaction) end(committed bool) {
	if t.key != nil {
		openTransactions.Delete(t.key)
		t.key = nil
	}
	t.rolledBack.Store(!committed)
	t.mu.Lock()
	defer t.mu.Unlock()
	if !committed {
		for _, undo := range slices.Backward(t.undo) {
			undo()
		}
	}
	t.undo = nil
}

// transactionOf returns the transaction the statements of db run in, or nil: a *transaction, or the
// IDBTransaction of one the application began, with a session of its own around it.
func transactionOf(db dbCore.ISession) any {
	if db == nil {
		return nil
	}
	if session, ok := db.(*transactionSession); ok && session.own != nil {
		return session.own
	}
	tx, ok := db.Executor().(dbCore.IDBTransaction)
	if !ok || tx == nil {
		return nil
	}
	if reflect.ValueOf(tx).Comparable() {
		if own, ok := openTransactions.Load(tx); ok {
			return own
		}
	}
	return tx
}

func isOwn(tx any) bool {
	_, own := tx.(*transaction)
	return own
}

// onRollback has undo run if the statements of o run in a Transaction that is rolled back.
func (o *ORM[T]) onRollback(undo func()) {
	if tx, ok := transactionOf(o.db).(*transaction); ok {
		tx.onRollback(undo)
	}
}

// noted is where and when something about a row was noted.
type noted struct {
	source      dbCore.IDataSource
	transaction any
	wrote       bool // it was written then, and not only read
}

func noteFor(db dbCore.ISession) noted {
	if db == nil {
		return noted{}
	}
	return noted{source: db.DataSource(), transaction: transactionOf(db)}
}

// holdsFor reports whether it is still so for db. It is not in another database, and not after a
// transaction that was rolled back. How a transaction the application runs itself ended is not known,
// so what was written in it may not be there.
func (n noted) holdsFor(db dbCore.ISession) bool {
	if !n.sameSource(db) {
		return false
	}
	if own, ok := n.transaction.(*transaction); ok {
		return !own.rolledBack.Load()
	}
	return n.transaction == nil || !n.wrote || identical(n.transaction, transactionOf(db))
}

// ofUnknownEnd reports whether the statements of db run in a transaction the application ends itself.
func ofUnknownEnd(db dbCore.ISession) bool {
	tx := transactionOf(db)
	return tx != nil && !isOwn(tx)
}

func (n noted) sameSource(db dbCore.ISession) bool {
	if n.source == nil || db == nil {
		return true
	}
	source := db.DataSource()
	return source == nil || identical(n.source, source)
}

// identical is a == b for values that may have a type that cannot be compared.
func identical(a, b any) bool {
	if a == nil || b == nil {
		return a == b
	}
	return reflect.TypeOf(a) == reflect.TypeOf(b) && reflect.TypeOf(a).Comparable() && a == b
}
