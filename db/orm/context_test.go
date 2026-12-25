package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	postgresv2 "github.com/osbits/gorgany/v2/db/sql/gorm/postgres/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type ormContextKey struct{}

// blockingORMDriver simulates a database waiting for a lock. It goes through
// database/sql and the real Postgres executor, so the test also checks that
// cancellation returns the connection to the pool.
type blockingORMDriver struct {
	entered     chan context.Context
	release     chan struct{}
	allowWrites bool
	writes      atomic.Int64
}

func (d *blockingORMDriver) Driver() driver.Driver { return d }
func (d *blockingORMDriver) Open(string) (driver.Conn, error) {
	return d.Connect(context.Background())
}
func (d *blockingORMDriver) Connect(context.Context) (driver.Conn, error) {
	return &blockingORMConn{driver: d}, nil
}

type blockingORMConn struct{ driver *blockingORMDriver }

func (*blockingORMConn) Close() error { return nil }
func (*blockingORMConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepare")
}
func (*blockingORMConn) Begin() (driver.Tx, error) {
	return nil, errors.New("unexpected transaction")
}
func (c *blockingORMConn) wait(ctx context.Context) error {
	c.driver.entered <- ctx
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.driver.release:
		return errors.New("test released blocked query")
	}
}
func (c *blockingORMConn) ExecContext(ctx context.Context, _ string, _ []driver.NamedValue) (driver.Result, error) {
	if c.driver.allowWrites {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.driver.writes.Add(1)
		return ormInsertResult{}, nil
	}
	return nil, c.wait(ctx)
}
func (c *blockingORMConn) QueryContext(ctx context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
	return nil, c.wait(ctx)
}

type ormInsertResult struct{}

func (ormInsertResult) LastInsertId() (int64, error) { return 1, nil }
func (ormInsertResult) RowsAffected() (int64, error) { return 1, nil }

type contextExecutorSession struct {
	*MockSession
	executor dbCore.IQueryExecutor
}

func (s *contextExecutorSession) Executor() dbCore.IQueryExecutor { return s.executor }

func blockedORMSession(t *testing.T, allowWrites bool) (*contextExecutorSession, *sql.DB, *blockingORMDriver) {
	t.Helper()
	d := &blockingORMDriver{entered: make(chan context.Context, 1), release: make(chan struct{}), allowWrites: allowWrites}
	pool := sql.OpenDB(d)
	t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	handle, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	return &contextExecutorSession{MockSession: NewMockDataSource().session, executor: postgresv2.NewExecutor(handle)}, pool, d
}

func requireORMCancellation(t *testing.T, pool *sql.DB, d *blockingORMDriver, run func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ormContextKey{}, "request"))
	defer cancel()
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		done <- run(ctx)
	}()
	t.Cleanup(func() {
		close(d.release)
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Error("ORM operation did not stop after releasing the fake driver")
		}
	})
	select {
	case received := <-d.entered:
		assert.Equal(t, "request", received.Value(ormContextKey{}))
	case err := <-done:
		t.Fatalf("ORM operation returned before reaching the driver: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("ORM operation did not reach the driver")
	}
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("ORM operation ignored cancellation")
	}
	require.Zero(t, pool.Stats().InUse, "the canceled operation must release its connection")
}

func TestORMContextCancelsBlockedDatabaseOperations(t *testing.T) {
	cases := []struct {
		name string
		run  func(*ORM[*TestEntity]) error
	}{
		{"Find", func(o *ORM[*TestEntity]) error { _, err := o.Find(1); return err }},
		{"All", func(o *ORM[*TestEntity]) error { _, err := o.All(); return err }},
		{"RawQuery", func(o *ORM[*TestEntity]) error { _, err := o.RawQuery("SELECT id FROM test_entities"); return err }},
		{"RawQueryAll", func(o *ORM[*TestEntity]) error { _, err := o.RawQueryAll("SELECT id FROM test_entities"); return err }},
		{"Count", func(o *ORM[*TestEntity]) error { _, err := o.Count(); return err }},
		{"AllByQuery", func(o *ORM[*TestEntity]) error { _, err := o.AllByQuery(o.newBuilder()); return err }},
		{"FirstByQuery", func(o *ORM[*TestEntity]) error { _, err := o.FirstByQuery(o.newBuilder()); return err }},
		{"CountByQuery", func(o *ORM[*TestEntity]) error { _, err := o.CountByQuery(o.newBuilder()); return err }},
		{"Refresh", func(o *ORM[*TestEntity]) error { return o.Refresh(&TestEntity{ID: 1}) }},
		{"Create", func(o *ORM[*TestEntity]) error { return o.Create(&TestEntity{Name: "Ada"}) }},
		{"Update", func(o *ORM[*TestEntity]) error { return o.Update(&TestEntity{ID: 1, Name: "Ada"}) }},
		{"UpdateExisting", func(o *ORM[*TestEntity]) error { return o.UpdateExisting(&TestEntity{ID: 1, Name: "Ada"}) }},
		{"Delete", func(o *ORM[*TestEntity]) error { return o.Delete(&TestEntity{ID: 1}) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session, pool, d := blockedORMSession(t, false)
			requireORMCancellation(t, pool, d, func(ctx context.Context) error {
				return tc.run(New[*TestEntity](session).WithContext(ctx))
			})
		})
	}
}

func TestORMContextCancelsInsertWithoutReturning(t *testing.T) {
	session, pool, d := blockedORMSession(t, false)
	session.queryFn = triggerBlockedBuilder
	requireORMCancellation(t, pool, d, func(ctx context.Context) error {
		return New[*auditedEntity](session).WithContext(ctx).Create(&auditedEntity{Name: "Ada"})
	})
}

// A successful write must not cause its follow-up read to lose the request context.
// Trigger tables use this path on engines that cannot return generated columns.
func TestORMContextCancelsGeneratedColumnReadback(t *testing.T) {
	for _, operation := range []string{"create", "update"} {
		t.Run(operation, func(t *testing.T) {
			session, pool, d := blockedORMSession(t, true)
			session.queryFn = triggerBlockedBuilder
			requireORMCancellation(t, pool, d, func(ctx context.Context) error {
				o := New[*auditedEntity](session).WithContext(ctx)
				if operation == "create" {
					return o.Create(&auditedEntity{Name: "Ada"})
				}
				return o.Update(&auditedEntity{ID: 1, Name: "Ada"})
			})
			require.EqualValues(t, 1, d.writes.Load())
		})
	}
}

func TestORMWithContextKeepsRequestsAndDefaultIndependent(t *testing.T) {
	ds := NewMockDataSource()
	ds.session.executor.countRawFunc = func(ctx context.Context, _ string, _ ...interface{}) (int64, error) {
		value, _ := ctx.Value(ormContextKey{}).(int64)
		return value, ctx.Err()
	}
	base := New[*TestEntity](ds.session)
	canceledContext, cancel := context.WithCancel(context.WithValue(context.Background(), ormContextKey{}, int64(1)))
	canceled := base.WithContext(canceledContext)
	active := base.WithContext(context.WithValue(context.Background(), ormContextKey{}, int64(2)))
	cancel()

	_, err := canceled.Count()
	require.ErrorIs(t, err, context.Canceled)
	count, err := active.Count()
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
	count, err = base.Count()
	require.NoError(t, err)
	require.Zero(t, count)
	count, err = active.WithContext(nil).Count() //nolint:staticcheck // an application may do it
	require.NoError(t, err)
	require.Zero(t, count)

	// Deriving request handles concurrently must also leave the base untouched.
	done := make(chan struct{}, 16)
	for i := int64(1); i <= 16; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			ctx := context.WithValue(context.Background(), ormContextKey{}, i)
			count, err := base.WithContext(ctx).Count()
			assert.NoError(t, err)
			assert.Equal(t, i, count)
		}()
	}
	for range 16 {
		<-done
	}
	count, err = base.Count()
	require.NoError(t, err)
	require.Zero(t, count)
}

type contextParent struct {
	BaseEntity
	ID       int64 `gorm:"primaryKey"`
	Name     string
	Children []*contextChild `gorm:"foreignKey:ParentID"`
}

type contextChild struct {
	BaseEntity
	ID       int64 `gorm:"primaryKey"`
	ParentID int64
	Name     string
	Pets     []*contextPet `gorm:"foreignKey:ChildID"`
}

type contextPet struct {
	BaseEntity
	ID      int64 `gorm:"primaryKey"`
	ChildID int64
}

func TestORMContextReachesNestedRelationsAndCascades(t *testing.T) {
	for _, operation := range []string{"nested load", "cascade", "preload"} {
		t.Run(operation, func(t *testing.T) {
			ds := NewMockDataSource()
			ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ormContextKey{}, operation))
			defer cancel()
			calls := 0
			first := func(actual context.Context) {
				calls++
				assert.Equal(t, operation, actual.Value(ormContextKey{}))
				assert.Equal(t, ctx, actual)
				if calls == 1 {
					cancel()
				}
			}
			ds.session.executor.queryOneFunc = func(actual context.Context, _ dbCore.IQueryBuilder, dest interface{}) dbCore.QueryResult {
				first(actual)
				if calls > 1 {
					return dbCore.QueryResult{Error: actual.Err()}
				}
				switch operation {
				case "nested load":
					*dest.(*[]*contextChild) = []*contextChild{{ID: 2, ParentID: 1}}
				case "cascade":
					*dest.(*map[string]interface{}) = map[string]interface{}{"id": int64(1)}
				default:
					t.Fatal("preload should first load the parent rows")
				}
				return dbCore.QueryResult{RowsAffected: 1, Found: true}
			}
			ds.session.executor.queryRawFunc = func(actual context.Context, dest interface{}, _ string, _ ...interface{}) dbCore.QueryResult {
				first(actual)
				// The existing preloader expects a Go field name in PrimaryKey.
				// Keep that separate metadata issue out of this cancellation regression.
				parent := &contextParent{ID: 1}
				parent.SetMeta(&EntityMeta{PrimaryKey: "ID"})
				*dest.(*[]*contextParent) = []*contextParent{parent}
				return dbCore.QueryResult{RowsAffected: 1, Found: true}
			}
			o := New[*contextParent](ds.session).WithContext(ctx)
			var err error
			switch operation {
			case "nested load":
				parent := &contextParent{ID: 1}
				parent.SetMeta(&EntityMeta{})
				err = o.LoadRelation(parent, "Children.Pets")
			case "cascade":
				err = o.Create(&contextParent{Name: "parent", Children: []*contextChild{{Name: "child"}}})
			case "preload":
				_, err = o.Preload().With("Children").All()
			}
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, 2, calls, "the operation must stop at its first canceled database call")
		})
	}
}

type queryExecutor = dbCore.IQueryExecutor

// loggingUnderAnAlias embeds the interface by a name of its own, which makes the field unexported.
type loggingUnderAnAlias struct{ queryExecutor }

type loggedUnderAnAlias struct{ dbCore.ISession }

func (s loggedUnderAnAlias) Executor() dbCore.IQueryExecutor {
	return loggingUnderAnAlias{s.ISession.Executor()}
}

// TestAnExecutorThatCannotBeLookedInto is one like any other. Looking for a transaction in it panicked.
func TestAnExecutorThatCannotBeLookedInto(t *testing.T) {
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
	session := loggedUnderAnAlias{mockDS.session}
	require.NoError(t, New[*savedAuthor](session).Save(&savedAuthor{Name: "a"}))
	assert.Len(t, *sent, 1)
}
