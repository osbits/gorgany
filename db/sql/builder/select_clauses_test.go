package builder_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbits/gorgany/v2/db/sql/builder"
	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	postgresv2 "github.com/osbits/gorgany/v2/db/sql/gorm/postgres/v2"
)

// TestDistinctOnIsDistinct: DistinctOn made no difference unless something else asked for a plain
// DISTINCT too, which nothing in the builder does.
func TestDistinctOnIsDistinct(t *testing.T) {
	pg := &postgresv2.PostgresDialect{}
	latest := func() dbCore.IQueryBuilder {
		return builder.New(pg).From("prices").DistinctOn("item_id").OrderBy("item_id", "ASC")
	}
	for want, b := range map[string]dbCore.IQueryBuilder{
		`SELECT DISTINCT ON (item_id) id FROM prices ORDER BY "item_id" ASC`: latest().Select("id"),
		`SELECT DISTINCT ON (item_id) * FROM prices ORDER BY "item_id" ASC`:  latest(),
		`SELECT id FROM items WHERE id IN (SELECT DISTINCT ON (item_id) id FROM prices ORDER BY item_id ASC)`: builder.New(pg).
			Select("id").From("items").InSubquery("id", latest().Select("id").Build()),
	} {
		sql, _, err := b.ToSQL()
		require.NoError(t, err)
		assert.Equal(t, want, sql)
	}
	_, _, err := builder.New(writeDialects()["mysql"]).Select("id").From("t").DistinctOn("a").ToSQL()
	assert.True(t, dbCore.IsUnsupported(err))
}

// TestASubqueryInAConditionKeepsItsClauses: the alias of a table and every grouping but a plain
// list were left out, so the condition compared with other rows than it named.
func TestASubqueryInAConditionKeepsItsClauses(t *testing.T) {
	on := &dbCore.RawCondition{SQL: "p.user_id = o.user_id"}
	for want, query := range map[string]*dbCore.Query{
		"SELECT o.id FROM orders AS o INNER JOIN paid AS p ON (p.user_id = o.user_id)": {
			Select: &dbCore.SelectClause{Fields: []string{"o.id"}},
			From:   &dbCore.FromClause{Table: "orders", Alias: "o"},
			Joins:  []*dbCore.JoinClause{{Type: "INNER", Table: "paid", Alias: "p", Condition: on}}},
		"SELECT * FROM orders": {
			From: &dbCore.FromClause{Table: "orders"}, OrderBy: &dbCore.OrderByClause{}, GroupBy: &dbCore.GroupByClause{}},
		"SELECT a FROM t GROUP BY a, ROLLUP (b, c), CUBE (d), GROUPING SETS ((e), ())": {
			Select: &dbCore.SelectClause{Fields: []string{"a"}}, From: &dbCore.FromClause{Table: "t"},
			GroupBy: &dbCore.GroupByClause{Fields: []string{"a"}, Rollup: []string{"b", "c"}, Cube: []string{"d"}, Sets: [][]string{{"e"}, {}}}},
	} {
		sql, _, err := builder.New(&postgresv2.PostgresDialect{}).Select("id").From("x").InSubquery("id", query).ToSQL()
		require.NoError(t, err)
		assert.Equal(t, "SELECT id FROM x WHERE id IN ("+want+")", sql)
	}
}

// TestAWindowOrdersByAColumnOnly: the ORDER BY of a window went into the statement as it stood, so
// a sort field from a request could be any SQL.
func TestAWindowOrdersByAColumnOnly(t *testing.T) {
	over := func(dialect dbCore.SQLDialect, field dbCore.OrderByField) dbCore.IQueryBuilder {
		b := builder.New(dialect).Window("SUM(total)", &dbCore.WindowDefinition{
			PartitionBy: []string{"user_id"}, OrderBy: []dbCore.OrderByField{field},
			Frame: &dbCore.WindowFrame{Type: "ROWS", Start: &dbCore.FrameBound{Type: "PRECEDING", Value: 2}, End: &dbCore.FrameBound{Type: "CURRENT ROW"}}})
		return b.Select(b.(*builder.Builder).Over("SUM(total)")).From("orders")
	}
	const attack = `id) FROM orders; DROP TABLE orders; -- "?`
	for name, dialect := range writeDialects() {
		for _, field := range []dbCore.OrderByField{{Field: attack}, {Field: "lower(name)"}} {
			sql, _, err := over(dialect, field).ToSQL()
			assert.ErrorContains(t, err, "Raw", name)
			assert.Empty(t, sql)
		}
		for want, field := range map[string]dbCore.OrderByField{
			"o.created_at DESC": {Field: "o.created_at", Direction: "DESC"},
			"lower(name)":       {Field: "lower(name)", Raw: true},
			"id ASC":            {Field: "id", Direction: "desc) --"},
		} {
			sql, _, err := over(dialect, field).ToSQL()
			require.NoError(t, err)
			assert.Equal(t, "SELECT SUM(total) OVER (PARTITION BY user_id ORDER BY "+want+
				" ROWS BETWEEN 2 PRECEDING AND CURRENT ROW) FROM orders", sql)
		}
	}

	median := &dbCore.AggregateFunction{Name: "PERCENTILE_CONT", Arguments: []string{"0.5"},
		WithinGroup: &dbCore.OrderByClause{Fields: []dbCore.OrderByField{{Field: attack}}}}
	assert.Equal(t, `PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY "not a column: id) FROM orders_ DROP TABLE orders_ -- __")`, median.String())
}
