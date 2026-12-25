package builder_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbits/gorgany/v2/db/sql/builder"
	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	mysqlv2 "github.com/osbits/gorgany/v2/db/sql/gorm/mysql/v2"
	postgresv2 "github.com/osbits/gorgany/v2/db/sql/gorm/postgres/v2"
)

func writeDialects() map[string]dbCore.SQLDialect {
	return map[string]dbCore.SQLDialect{"postgres": &postgresv2.PostgresDialect{}, "mysql": &mysqlv2.MySQLDialect{}}
}

func olderThan(day string) dbCore.Condition {
	return &dbCore.BinaryCondition{Left: "expires_at", Operator: "<", Right: day}
}

// TestAWriteKeepsToItsLimit: Delete("sessions").Limit(100) deleted the whole table.
func TestAWriteKeepsToItsLimit(t *testing.T) {
	paid := builder.New(&postgresv2.PostgresDialect{}).Select("user_id").From("orders").Eq("status", "paid").Build()
	for name, test := range map[string]struct {
		build    func(b *builder.Builder) dbCore.IQueryBuilder
		postgres string
		mysql    string
		args     []any // in the order of MySQL; Postgres reads those of the rows it picks first
	}{
		"delete": {
			func(b *builder.Builder) dbCore.IQueryBuilder { return b.Delete("sessions").Limit(100) },
			`WITH gorgany_picked_rows AS (SELECT tableoid, ctid FROM sessions LIMIT 100 FOR UPDATE) DELETE FROM sessions WHERE (tableoid, ctid) IN (SELECT tableoid, ctid FROM gorgany_picked_rows)`,
			"DELETE FROM sessions LIMIT 100", nil},
		"the oldest": {
			func(b *builder.Builder) dbCore.IQueryBuilder {
				return b.Delete("sessions").Where(olderThan("2024")).OrderBy("expires_at", "ASC").OrderByRaw("id + 1", "DESC").Limit(0)
			},
			`WITH gorgany_picked_rows AS (SELECT tableoid, ctid FROM sessions WHERE expires_at < ? ORDER BY "expires_at" ASC, id + 1 DESC LIMIT 0 FOR UPDATE) DELETE FROM sessions WHERE (tableoid, ctid) IN (SELECT tableoid, ctid FROM gorgany_picked_rows)`,
			"DELETE FROM sessions WHERE expires_at < ? ORDER BY `expires_at` ASC, id + 1 DESC LIMIT 0", []any{"2024"}},
		"an update": {
			func(b *builder.Builder) dbCore.IQueryBuilder {
				return b.Update("jobs").Set("state", "taken").Eq("state", "new").OrderBy("nope; --", "ASC").Limit(1)
			},
			`WITH gorgany_picked_rows AS (SELECT tableoid, ctid FROM jobs WHERE state = ? ORDER BY ? ASC LIMIT 1 FOR UPDATE) UPDATE jobs SET state = ? WHERE (tableoid, ctid) IN (SELECT tableoid, ctid FROM gorgany_picked_rows)`,
			"UPDATE jobs SET state = ? WHERE state = ? ORDER BY ? ASC LIMIT 1", []any{"taken", "new", "nope; --"}},
		"an order without a limit": { // changes nothing about which rows are written
			func(b *builder.Builder) dbCore.IQueryBuilder { return b.Delete("sessions").OrderBy("id", "ASC") },
			`DELETE FROM sessions`, "DELETE FROM sessions ORDER BY `id` ASC", nil},
		"with": {
			func(b *builder.Builder) dbCore.IQueryBuilder {
				return b.WithCTE("p", paid).Delete("users").
					InSubquery("id", builder.New(b.Dialect()).Select("user_id").From("p").Build()).Eq("active", false)
			},
			`WITH p AS (SELECT user_id FROM orders WHERE status = ?) DELETE FROM users WHERE id IN (SELECT user_id FROM p) AND active = ?`,
			"WITH p AS (SELECT user_id FROM orders WHERE status = ?) DELETE FROM users WHERE id IN (SELECT user_id FROM p) AND active = ?",
			[]any{"paid", false}},
		"the table named twice": {
			func(b *builder.Builder) dbCore.IQueryBuilder {
				return b.Select("*").From("users").Eq("id", 1).Delete("users")
			},
			`DELETE FROM users WHERE id = ?`, "DELETE FROM users WHERE id = ?", []any{1}},
		"one empty group of two": {
			func(b *builder.Builder) dbCore.IQueryBuilder {
				return b.Delete("users").Where(&dbCore.CompositeCondition{Operator: "AND"}).Eq("id", 1)
			},
			`DELETE FROM users WHERE id = ?`, "DELETE FROM users WHERE id = ?", []any{1}},
	} {
		for engine, dialect := range writeDialects() {
			want := map[string]string{"postgres": test.postgres, "mysql": test.mysql}[engine]
			sql, args, err := test.build(builder.New(dialect)).ToSQL()
			require.NoError(t, err, "%s on %s", name, engine)
			assert.Equal(t, want, sql, "%s on %s", name, engine)
			if name == "an update" && engine == "postgres" {
				assert.Equal(t, []any{"new", "nope; --", "taken"}, args)
				continue
			}
			assert.Equal(t, test.args, args, "%s on %s", name, engine)
		}
	}

	sql, _, err := builder.New(&postgresv2.PostgresDialect{}).Delete("jobs").OrderBy("id", "DESC").Limit(2).Offset(3).Returning("id").ToSQL()
	require.NoError(t, err)
	assert.Equal(t, `WITH gorgany_picked_rows AS (SELECT tableoid, ctid FROM jobs ORDER BY "id" DESC LIMIT 2 OFFSET 3 FOR UPDATE) DELETE FROM jobs WHERE (tableoid, ctid) IN (SELECT tableoid, ctid FROM gorgany_picked_rows) RETURNING id`, sql)

	b := builder.New(&postgresv2.PostgresDialect{})
	sql, args, err := b.WithCTE("p", paid).Update("users").Set("active", false).
		InSubquery("id", builder.New(b.Dialect()).Select("user_id").From("p").Build()).Limit(1).ToSQL()
	require.NoError(t, err)
	assert.Equal(t, `WITH p AS (SELECT user_id FROM orders WHERE status = ?), `+
		`gorgany_picked_rows AS (SELECT tableoid, ctid FROM users WHERE id IN (SELECT user_id FROM p) LIMIT 1 FOR UPDATE) `+
		`UPDATE users SET active = ? WHERE (tableoid, ctid) IN (SELECT tableoid, ctid FROM gorgany_picked_rows)`, sql)
	assert.Equal(t, []any{"paid", false}, args)
}

// TestAWriteRefusesWhatItWouldDrop: each of these was left out without a word, and the statement
// wrote more rows than it was asked to.
func TestAWriteRefusesWhatItWouldDrop(t *testing.T) {
	on := &dbCore.RawCondition{SQL: "orders.user_id = users.id"}
	empty := &dbCore.CompositeCondition{Operator: "OR"}
	narrowed := map[string]func(b dbCore.IQueryBuilder) dbCore.IQueryBuilder{
		"JOIN":      func(b dbCore.IQueryBuilder) dbCore.IQueryBuilder { return b.InnerJoin("orders", on) },
		"FROM":      func(b dbCore.IQueryBuilder) dbCore.IQueryBuilder { return b.From("orders") },
		"GROUP BY":  func(b dbCore.IQueryBuilder) dbCore.IQueryBuilder { return b.GroupBy("id") },
		"HAVING":    func(b dbCore.IQueryBuilder) dbCore.IQueryBuilder { return b.Having(on) },
		"negative":  func(b dbCore.IQueryBuilder) dbCore.IQueryBuilder { return b.Limit(-1) },
		"every row": func(b dbCore.IQueryBuilder) dbCore.IQueryBuilder { return b.Where(empty) },
		"every row of": func(b dbCore.IQueryBuilder) dbCore.IQueryBuilder {
			return b.Where(&dbCore.CompositeCondition{Operator: "AND", Conditions: []dbCore.Condition{empty}})
		},
		"lower(email)": func(b dbCore.IQueryBuilder) dbCore.IQueryBuilder { return b.Neq("lower(email)", "a@b.c") },
		"UNION":        func(b dbCore.IQueryBuilder) dbCore.IQueryBuilder { return b.Union(&dbCore.Query{}) },
	}
	for engine, dialect := range writeDialects() {
		for word, narrow := range narrowed {
			for statement, build := range map[string]func() dbCore.IQueryBuilder{
				"DELETE": func() dbCore.IQueryBuilder { return builder.New(dialect).Delete("users") },
				"UPDATE": func() dbCore.IQueryBuilder { return builder.New(dialect).Update("users").Set("a", 1) },
			} {
				sql, args, err := narrow(build()).ToSQL()
				require.Error(t, err, "%s with %s on %s: %s", statement, word, engine, sql)
				assert.Contains(t, err.Error(), word, "%s on %s", statement, engine)
				assert.Empty(t, sql)
				assert.Empty(t, args)
			}
		}
		for word, narrow := range map[string]func(b dbCore.IQueryBuilder) dbCore.IQueryBuilder{
			"WHERE": func(b dbCore.IQueryBuilder) dbCore.IQueryBuilder { return b.Eq("id", 1) },
			"Limit": func(b dbCore.IQueryBuilder) dbCore.IQueryBuilder { return b.Limit(1) },
			"JOIN":  narrowed["JOIN"],
		} {
			_, _, err := narrow(builder.New(dialect).Insert("users").Columns("a").Values(1)).ToSQL()
			require.Error(t, err, "INSERT with %s on %s", word, engine)
			assert.Contains(t, err.Error(), word)
		}
	}
	_, _, err := builder.New(&mysqlv2.MySQLDialect{}).Delete("users").Limit(1).Offset(5).ToSQL()
	assert.ErrorContains(t, err, "Offset", "MySQL has none on a write")
}

// TestAnEmptyFilterSelectsEverything: a search without filters builds an empty group, and the
// statement ended in a bare WHERE.
func TestAnEmptyFilterSelectsEverything(t *testing.T) {
	for engine, dialect := range writeDialects() {
		sql, args, err := builder.New(dialect).Select("id").From("users").Where(&dbCore.CompositeCondition{Operator: "AND"}).Limit(5).ToSQL()
		require.NoError(t, err)
		assert.Equal(t, "SELECT id FROM users LIMIT 5", sql, engine)
		assert.Empty(t, args)
	}
}
