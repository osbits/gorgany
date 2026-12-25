//go:build livedb

package e2e

import (
	"context"
	"fmt"
	"sync"
	"testing"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// limitedRows creates limited_rows with n rows, id and position 1 to n, all in state 'new'.
func limitedRows(t *testing.T, g *gorm.DB, ddl string, n int) {
	t.Helper()
	drop := func() { assert.NoError(t, g.Exec("DROP TABLE IF EXISTS limited_rows").Error) }
	drop()
	t.Cleanup(drop)
	require.NoError(t, g.Exec(ddl).Error)
	for i := 1; i <= n; i++ {
		require.NoError(t, g.Exec("INSERT INTO limited_rows (id, position, state) VALUES (?, ?, 'new')", i, i).Error)
	}
}

const limitedRowsDDL = "CREATE TABLE limited_rows (id INT NOT NULL PRIMARY KEY, position INT NOT NULL, state VARCHAR(20) NOT NULL)"

func idsIn(t *testing.T, g *gorm.DB, state string) []int {
	t.Helper()
	ids := []int{}
	require.NoError(t, g.Raw("SELECT id FROM limited_rows WHERE state = ? ORDER BY id", state).Scan(&ids).Error)
	return ids
}

// TestALimitedWriteWritesThatManyRowsOnEveryEngine: Delete("t").Limit(2) deleted every row on
// Postgres and MySQL. SQL Server's TOP takes no ORDER BY, which its dialect refuses.
func TestALimitedWriteWritesThatManyRowsOnEveryEngine(t *testing.T) {
	for _, engine := range ormEngines(t) {
		t.Run(engine.name, func(t *testing.T) {
			g := gormOf(t, engine.ds)
			limitedRows(t, g, limitedRowsDDL, 6)
			session, err := engine.ds.NewSession()
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, session.Close()) })
			exec := func(b dbCore.IQueryBuilder) dbCore.QueryResult {
				return session.Executor().Exec(context.Background(), b)
			}

			taken := session.Query().Update("limited_rows").Set("state", "taken").Eq("state", "new").Limit(2)
			if engine.name != "sqlserver" {
				taken = taken.OrderBy("position", "DESC")
			}
			res := exec(taken)
			require.NoError(t, res.Error)
			assert.EqualValues(t, 2, res.RowsAffected)
			if engine.name != "sqlserver" {
				assert.Equal(t, []int{5, 6}, idsIn(t, g, "taken"), "the last two by position")
			}

			res = exec(session.Query().Delete("limited_rows").Limit(1))
			require.NoError(t, res.Error)
			assert.EqualValues(t, 1, res.RowsAffected)
			assert.Len(t, append(idsIn(t, g, "new"), idsIn(t, g, "taken")...), 5)

			chosen := session.Query().Select("id").From("limited_rows").Eq("state", "taken").Build()
			res = exec(session.Query().WithCTE("chosen", chosen).Update("limited_rows").Set("state", "done").
				InSubquery("id", session.Query().Select("id").From("chosen").Build()))
			require.NoError(t, res.Error, "a CTE on an UPDATE")
			assert.Empty(t, idsIn(t, g, "taken"))

			res = exec(session.Query().Delete("limited_rows").Where(&dbCore.CompositeCondition{Operator: "AND"}))
			require.Error(t, res.Error, "a filter that says nothing")
			assert.Len(t, append(idsIn(t, g, "new"), idsIn(t, g, "done")...), 5)
		})
	}
}

// TestALimitedWriteOnPostgresPartitionsAndWorkers: rows of two partitions share a ctid, and two
// workers that take one row each must not take the same.
func TestALimitedWriteOnPostgresPartitionsAndWorkers(t *testing.T) {
	for _, engine := range ormEngines(t) {
		if engine.name != "postgres" {
			continue
		}
		g := gormOf(t, engine.ds)
		limitedRows(t, g, `CREATE TABLE limited_rows (id INT NOT NULL, position INT NOT NULL, state VARCHAR(20) NOT NULL) PARTITION BY LIST (id);
			CREATE TABLE limited_rows_a PARTITION OF limited_rows FOR VALUES IN (1, 2, 3);
			CREATE TABLE limited_rows_b PARTITION OF limited_rows DEFAULT`, 6)
		session, err := engine.ds.NewSession()
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, session.Close()) })

		res := session.Executor().Exec(context.Background(), session.Query().Delete("limited_rows").OrderBy("id", "ASC").Limit(1))
		require.NoError(t, res.Error)
		assert.EqualValues(t, 1, res.RowsAffected)
		assert.Equal(t, []int{2, 3, 4, 5, 6}, idsIn(t, g, "new"))

		var wg sync.WaitGroup
		var mu sync.Mutex
		var took int64
		for worker := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s, err := engine.ds.NewSession()
				if !assert.NoError(t, err) {
					return
				}
				defer s.Close()
				res := s.Executor().Exec(context.Background(), s.Query().Update("limited_rows").
					Set("state", fmt.Sprintf("worker %d", worker)).Eq("state", "new").OrderBy("id", "ASC").Limit(1))
				assert.NoError(t, res.Error)
				mu.Lock()
				took += res.RowsAffected
				mu.Unlock()
			}()
		}
		wg.Wait()
		assert.EqualValues(t, 5, took, "a worker waits for the row it wants, and takes the next when it is gone")
		assert.Empty(t, idsIn(t, g, "new"))
	}
}
