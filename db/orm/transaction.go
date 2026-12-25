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
// A transaction of the session fn gets is part of this one, and so is one of a session that wraps it
// and has the same Executor, or one that embeds it. There are no savepoints for these: the Transaction
// of such a session is not called.
//
// It relies on the Transaction of session to do the same. One that joins a transaction of the
// application's has to roll back what fn did when fn fails, and one that runs fn again, after a
// deadlock say, has to have rolled back the first attempt.
func Transaction(ctx context.Context, session dbCore.ISession, fn func(session dbCore.ISession) error) error {
	if openTransactionOf(session) != nil {
		return fn(session)
	}
	outer := transactionOf(session)
	var open *transaction
	stored, failed := false, false
	defer func() { // runs on a panic too, of fn or of what the session does after it
		if open != nil {
			open.end(stored)
		}
	}()
	err := session.Transaction(ctx, func(tx dbCore.IDBTransaction) error {
		if open != nil {
			open.end(false)
		}
		open = beginTransaction(tx, outer)
		err := fn(&transactionSession{ISession: session, tx: tx, open: open})
		failed = err != nil
		return err
	})
	stored = err == nil && !failed
	return err
}

// transactionSession is the session of one transaction.
type transactionSession struct {
	dbCore.ISession
	tx   dbCore.IDBTransaction
	open *transaction
}

func (s *transactionSession) Executor() dbCore.IQueryExecutor { return s.tx }

func (s *transactionSession) Query() dbCore.IQueryBuilder { return s.tx.Query() }

func (s *transactionSession) Transaction(_ context.Context, fn func(dbCore.IDBTransaction) error) error {
	return fn(s.tx)
}

// Close does nothing: the transaction ends with the function it was opened for.
func (s *transactionSession) Close() error { return nil }

// transaction is one run of Transaction, and what it takes to forget it.
type transaction struct {
	key        any // in openTransactions
	joined     any // the transaction it is a part of, as transactionOf returns it; nil if it began one
	outer      *transaction
	rolledBack atomic.Bool

	mu   sync.Mutex
	undo []func()
}

// openTransactions are the runs of Transaction that have not ended, by their IDBTransaction. The
// session of one may be wrapped by the application, and is recognised by this.
var openTransactions sync.Map

// beginTransaction notes that tx is open. It may be outer, which the application began, or that of
// another run of Transaction, if the session joined it.
func beginTransaction(tx dbCore.IDBTransaction, outer any) *transaction {
	t := &transaction{}
	if identical(tx, outer) {
		t.joined = outer
	}
	if !reflect.ValueOf(tx).Comparable() {
		return t
	}
	if around, ok := openTransactions.Load(tx); ok {
		t.outer = around.(*transaction)
		t.joined = t.outer.lasting()
	}
	t.key = tx
	openTransactions.Store(t.key, t)
	return t
}

// lasting returns the transaction whose end decides whether what is written in t lasts.
func (t *transaction) lasting() any {
	if t.joined != nil {
		return t.joined
	}
	return t
}

// onRollback has undo run when the transaction is rolled back, the last one first.
func (t *transaction) onRollback(undo ...func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.undo = append(t.undo, undo...)
}

// end takes back what was noted in t, unless it is stored, and lets go of what that takes. The
// entities refer to t from then on.
func (t *transaction) end(stored bool) {
	switch {
	case t.key == nil:
	case t.outer != nil:
		openTransactions.Store(t.key, t.outer)
	default:
		openTransactions.Delete(t.key)
	}
	t.key = nil
	t.rolledBack.Store(!stored)
	t.mu.Lock()
	undo := t.undo
	t.undo = nil
	t.mu.Unlock()
	if stored {
		if t.outer != nil {
			t.outer.onRollback(undo...)
		}
		return
	}
	for _, undo := range slices.Backward(undo) {
		undo()
	}
}

// openTransactionOf returns the run of Transaction that the statements of db are part of, or nil.
func openTransactionOf(db dbCore.ISession) *transaction {
	if db == nil {
		return nil
	}
	if session, ok := db.(*transactionSession); ok {
		return session.open
	}
	if tx := executingTransaction(db); tx != nil && reflect.ValueOf(tx).Comparable() {
		if open, ok := openTransactions.Load(tx); ok {
			return open.(*transaction)
		}
	}
	return nil
}

// transactionOf returns the transaction whose end decides whether what db writes lasts, or nil: a
// *transaction, or the IDBTransaction of one the application began, with a session of its own around
// it.
func transactionOf(db dbCore.ISession) any {
	if db == nil {
		return nil
	}
	if open := openTransactionOf(db); open != nil {
		return open.lasting()
	}
	if tx := executingTransaction(db); tx != nil {
		return tx
	}
	return nil
}

var executorType = reflect.TypeFor[dbCore.IQueryExecutor]()

// executingTransaction returns the IDBTransaction that runs the statements of db, or nil. An
// application may put an executor of its own around it, to log the statements say, by embedding it.
//
// A transaction around another one is not looked into: it may be a savepoint, with an end of its own.
func executingTransaction(db dbCore.ISession) dbCore.IDBTransaction {
	executor := db.Executor()
	for depth := 0; executor != nil && depth < 16; depth++ {
		if tx, ok := executor.(dbCore.IDBTransaction); ok {
			return tx
		}
		executor = embeddedExecutor(executor)
	}
	return nil
}

func embeddedExecutor(executor dbCore.IQueryExecutor) dbCore.IQueryExecutor {
	v := reflect.Indirect(reflect.ValueOf(executor))
	if v.Kind() != reflect.Struct {
		return nil
	}
	for i := range v.NumField() {
		if field := v.Type().Field(i); field.Anonymous && field.IsExported() && field.Type == executorType {
			embedded, _ := v.Field(i).Interface().(dbCore.IQueryExecutor)
			return embedded
		}
	}
	return nil
}

// onRollback has undo run if the statements of o run in a Transaction that is rolled back.
func (o *ORM[T]) onRollback(undo func()) {
	if open := openTransactionOf(o.db); open != nil {
		open.onRollback(undo)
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
