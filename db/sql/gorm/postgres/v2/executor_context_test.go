package v2

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// blockedQueryDriver represents a server waiting on a lock. A request deadline should
// cancel that wait; release lets even a failed regression test clean up its goroutine.
type blockedQueryDriver struct {
	base    connRecorder
	entered chan context.Context
	release chan struct{}
}

func (d *blockedQueryDriver) Driver() driver.Driver { return &d.base }
func (d *blockedQueryDriver) Connect(context.Context) (driver.Conn, error) {
	return &blockedQueryConn{taggedConn: &taggedConn{r: &d.base, id: 1}, owner: d}, nil
}

type blockedQueryConn struct {
	*taggedConn
	owner *blockedQueryDriver
}

func (c *blockedQueryConn) wait(ctx context.Context) error {
	c.owner.entered <- ctx
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.owner.release:
		return nil
	}
}

func (c *blockedQueryConn) ExecContext(ctx context.Context, _ string, _ []driver.NamedValue) (driver.Result, error) {
	return driver.RowsAffected(0), c.wait(ctx)
}

func (c *blockedQueryConn) QueryContext(ctx context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
	return emptyRows{}, c.wait(ctx)
}

func TestExecutorCancellationReleasesBlockedQueries(t *testing.T) {
	cases := []struct {
		name string
		run  func(context.Context, *Executor) error
	}{
		{"Exec", func(ctx context.Context, e *Executor) error {
			return e.Exec(ctx, NewBuilder().Update("widgets").Set("id", 1)).Error
		}},
		{"Find", func(ctx context.Context, e *Executor) error {
			var rows []struct{ ID int }
			return e.Find(ctx, NewBuilder().Select("id").From("widgets"), &rows).Error
		}},
		{"Count", func(ctx context.Context, e *Executor) error {
			_, err := e.Count(ctx, NewBuilder().Select("COUNT(*)").From("widgets"))
			return err
		}},
		{"ExecRaw", func(ctx context.Context, e *Executor) error {
			return e.ExecRaw(ctx, "UPDATE widgets SET id = 1").Error
		}},
		{"FindRaw", func(ctx context.Context, e *Executor) error {
			var rows []struct{ ID int }
			return e.FindRaw(ctx, &rows, "SELECT id FROM widgets").Error
		}},
		{"CountRaw", func(ctx context.Context, e *Executor) error {
			_, err := e.CountRaw(ctx, "SELECT COUNT(*) FROM widgets")
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := &blockedQueryDriver{entered: make(chan context.Context, 1), release: make(chan struct{})}
			pool := sql.OpenDB(d)
			t.Cleanup(func() { assert.NoError(t, pool.Close()) })
			t.Cleanup(func() { close(d.release) })
			handle, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Discard})
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(context.WithValue(context.Background(), transactionContextKey{}, "request"))
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- tc.run(ctx, NewExecutor(handle)) }()
			select {
			case actual := <-d.entered:
				assert.Equal(t, "request", actual.Value(transactionContextKey{}))
			case err := <-done:
				t.Fatalf("query returned before reaching driver: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("query did not reach driver")
			}
			cancel()
			select {
			case err := <-done:
				require.ErrorIs(t, err, context.Canceled)
			case <-time.After(time.Second):
				t.Fatal("query ignored request cancellation")
			}
			require.Zero(t, pool.Stats().InUse, "cancelled query must return its connection")
		})
	}
}
