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
// A transaction of the session fn gets is part of this one. There are no savepoints.
func Transaction(ctx context.Context, session dbCore.ISession, fn func(session dbCore.ISession) error) error {
	if open, ok := session.(*transaction); ok {
		return fn(open)
	}
	var open *transaction
	committed := false
	defer func() { // runs on a panic too
		if open != nil && !committed {
			open.forget()
		}
	}()
	err := session.Transaction(ctx, func(tx dbCore.IDBTransaction) error {
		open = &transaction{ISession: session, tx: tx}
		return fn(open)
	})
	if committed = err == nil; committed && open != nil {
		open.keep()
	}
	return err
}

// transaction is the session of one transaction.
type transaction struct {
	dbCore.ISession
	tx         dbCore.IDBTransaction
	rolledBack atomic.Bool

	mu   sync.Mutex
	undo []func()
}

func (t *transaction) Executor() dbCore.IQueryExecutor { return t.tx }

func (t *transaction) Query() dbCore.IQueryBuilder { return t.tx.Query() }

func (t *transaction) Transaction(_ context.Context, fn func(dbCore.IDBTransaction) error) error {
	return fn(t.tx)
}

// Close does nothing: the transaction ends with the function it was opened for.
func (t *transaction) Close() error { return nil }

// onRollback has undo run when the transaction is rolled back, the last one first.
func (t *transaction) onRollback(undo func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.undo = append(t.undo, undo)
}

func (t *transaction) forget() {
	t.rolledBack.Store(true)
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, undo := range slices.Backward(t.undo) {
		undo()
	}
	t.undo = nil
}

// keep lets go of what a rollback would have needed. The entities refer to t from then on.
func (t *transaction) keep() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.undo = nil
}

// transactionOf returns the transaction the statements of db run in, or nil. An application may have
// a session of its own for one, whose executor is the IDBTransaction.
func transactionOf(db dbCore.ISession) any {
	if db == nil {
		return nil
	}
	if own, ok := db.(*transaction); ok {
		return own
	}
	if tx, ok := db.Executor().(dbCore.IDBTransaction); ok {
		return tx
	}
	return nil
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
	_, own := tx.(*transaction)
	return tx != nil && !own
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
