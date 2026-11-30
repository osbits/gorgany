package builder_test

import (
	"testing"

	"github.com/osbits/gorgany/v2/db/sql/builder"
	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A RawCondition is one predicate whatever it holds. It used to render as written, so a raw
// predicate containing OR took the conditions joined with it as operands: AND binds tighter
// than OR, and a tenant filter added beside `owner_id = ? OR is_public = true` became
// `tenant_id = ? AND owner_id = ? OR is_public = true`, matching every public row of every
// tenant. This is the shape model.DBFilter's raw_sql takes next to the filters a request adds.
func TestRawConditionWithOrCannotEscapeTheFiltersBesideIt(t *testing.T) {
	ownedOrPublic := &dbCore.RawCondition{SQL: "owner_id = ? OR is_public = true", Args: []any{7}}

	for _, tc := range []struct {
		name    string
		builder func() *builder.Builder
		where   string
		group   string
	}{
		{
			name:    "postgres",
			builder: pg,
			where:   "WHERE tenant_id = ? AND (owner_id = ? OR is_public = true)",
			group:   "WHERE (tenant_id = ? AND (owner_id = ? OR is_public = true))",
		},
		{
			name:    "mysql",
			builder: mysqlB,
			where:   "WHERE tenant_id = ? AND (owner_id = ? OR is_public = true)",
			group:   "WHERE (tenant_id = ? AND (owner_id = ? OR is_public = true))",
		},
		{
			name:    "sqlserver",
			builder: sqlserverB,
			where:   "WHERE [tenant_id] = ? AND (owner_id = ? OR is_public = true)",
			group:   "WHERE ([tenant_id] = ? AND (owner_id = ? OR is_public = true))",
		},
	} {
		t.Run(tc.name+"/where", func(t *testing.T) {
			sql, args, err := tc.builder().Select("id").From("documents").
				Eq("tenant_id", 3).
				Where(ownedOrPublic).
				ToSQL()
			require.NoError(t, err)
			assert.Contains(t, sql, tc.where)
			assert.Equal(t, []any{3, 7}, args)
		})

		// A composite parenthesises itself but not its operands, so the raw predicate has to
		// be self-contained inside a group too.
		t.Run(tc.name+"/inside an AND group", func(t *testing.T) {
			sql, args, err := tc.builder().Select("id").From("documents").
				Where(&dbCore.CompositeCondition{Operator: "AND", Conditions: []dbCore.Condition{
					&dbCore.BinaryCondition{Left: "tenant_id", Operator: "=", Right: 3},
					ownedOrPublic,
				}}).
				ToSQL()
			require.NoError(t, err)
			assert.Contains(t, sql, tc.group)
			assert.Equal(t, []any{3, 7}, args)
		})
	}
}
