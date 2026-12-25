package builder_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbits/gorgany/v2/db/sql/builder"
	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	mysqlv2 "github.com/osbits/gorgany/v2/db/sql/gorm/mysql/v2"
	pgv2 "github.com/osbits/gorgany/v2/db/sql/gorm/postgres/v2"
)

func subqueryDialects() map[string]dbCore.SQLDialect {
	return map[string]dbCore.SQLDialect{
		"postgres": &pgv2.PostgresDialect{},
		"mysql":    &mysqlv2.MySQLDialect{},
	}
}

// TestSubqueryOrderByCannotInject: OrderBy promises that request input cannot inject. The
// promise held for the outer query and not for a query used inside a condition, whose ORDER BY
// was written out verbatim, so a page of ids sorted by a client's field name could close the
// subquery and widen the outer WHERE to every tenant.
func TestSubqueryOrderByCannotInject(t *testing.T) {
	const payload = "id) OR 1=1 --"

	for name, dialect := range subqueryDialects() {
		t.Run(name, func(t *testing.T) {
			page := func(field, direction string) *dbCore.Query {
				return builder.New(dialect).Select("id").From("docs").
					Eq("tenant_id", 1).OrderBy(field, direction).Limit(10).Build()
			}
			outer := func(q *dbCore.Query) dbCore.IQueryBuilder {
				return builder.New(dialect).Select("id").From("docs").InSubquery("id", q)
			}

			t.Run("field", func(t *testing.T) {
				sql, args, err := outer(page(payload, "asc")).ToSQL()
				require.NoError(t, err)
				assert.Equal(t, "SELECT id FROM docs WHERE id IN (SELECT id FROM docs "+
					"WHERE tenant_id = ? ORDER BY ? asc LIMIT 10)", sql)
				assert.Equal(t, []any{1, payload}, args)
			})

			t.Run("direction", func(t *testing.T) {
				sql, args, err := outer(page("id", "asc) OR (1=1")).ToSQL()
				require.NoError(t, err)
				assert.Equal(t, "SELECT id FROM docs WHERE id IN (SELECT id FROM docs "+
					"WHERE tenant_id = ? ORDER BY id ASC LIMIT 10)", sql)
				assert.Equal(t, []any{1}, args)
			})

			t.Run("in every condition that takes a subquery", func(t *testing.T) {
				b := func() dbCore.IQueryBuilder {
					return builder.New(dialect).Select("id").From("docs")
				}
				for shape, q := range map[string]dbCore.IQueryBuilder{
					"not in":         b().NotInSubquery("id", page(payload, "asc")),
					"exists":         b().Exists(page(payload, "asc")),
					"right operand":  b().Where(&dbCore.BinaryCondition{Left: "id", Operator: "=", Right: page(payload, "asc")}),
					"left operand":   b().Where(&dbCore.BinaryCondition{Left: page(payload, "asc"), Operator: "=", Right: 1}),
					"unary operand":  b().Where(&dbCore.UnaryCondition{Operator: "EXISTS", Operand: page(payload, "asc")}),
					"two levels in":  outer(builder.New(dialect).Select("id").From("t").InSubquery("id", page(payload, "asc")).Build()),
					"derived in one": outer(builder.New(dialect).Select("id").Subquery(page(payload, "asc"), "p").Build()),
				} {
					sql, args, err := q.ToSQL()
					require.NoError(t, err, shape)
					assert.NotContains(t, sql, "OR 1=1", shape)
					assert.Contains(t, args, any(payload), shape)
				}
			})

			t.Run("a trusted expression still renders", func(t *testing.T) {
				q := builder.New(dialect).Select("id").From("docs").OrderByRaw("lower(title)", "desc").Build()
				sql, args, err := outer(q).ToSQL()
				require.NoError(t, err)
				assert.Equal(t, "SELECT id FROM docs WHERE id IN (SELECT id FROM docs ORDER BY lower(title) desc)", sql)
				assert.Empty(t, args)
			})
		})
	}
}

// TestSubqueryKeepsUnionsAndCTEs: a condition's subquery lost its UNION arms and its WITH
// clause without a word, so NOT IN (banned UNION suspended) let suspended users through.
func TestSubqueryKeepsUnionsAndCTEs(t *testing.T) {
	for name, dialect := range subqueryDialects() {
		t.Run(name, func(t *testing.T) {
			from := func(table string, id int) dbCore.IQueryBuilder {
				return builder.New(dialect).Select("user_id").From(table).Eq("org_id", id)
			}

			blocked := from("banned", 2).Union(from("suspended", 3).Build()).Build()
			sql, args, err := builder.New(dialect).Select("id").From("users").
				Eq("org_id", 1).NotInSubquery("id", blocked).ToSQL()
			require.NoError(t, err)
			assert.Equal(t, "SELECT id FROM users WHERE org_id = ? AND id NOT IN "+
				"(SELECT user_id FROM banned WHERE org_id = ? UNION SELECT user_id FROM suspended WHERE org_id = ?)", sql)
			assert.Equal(t, []any{1, 2, 3}, args)

			withCTE := builder.New(dialect).WithCTE("b", from("banned", 2).Build()).
				Select("user_id").From("b").Eq("active", true).Build()
			sql, args, err = builder.New(dialect).Select("id").From("users").
				NotInSubquery("id", withCTE).ToSQL()
			require.NoError(t, err)
			assert.Equal(t, "SELECT id FROM users WHERE id NOT IN "+
				"(WITH b AS (SELECT user_id FROM banned WHERE org_id = ?) SELECT user_id FROM b WHERE active = ?)", sql)
			assert.Equal(t, []any{2, true}, args)
		})
	}
}
