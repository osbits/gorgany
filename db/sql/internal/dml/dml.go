// Package dml holds what the Postgres and the MySQL dialect share in rendering a write: which
// clauses of a query a statement has no place for.
//
// A clause that is left out of a write without a word changes which rows it reaches. A DELETE
// that lost its Limit, or its JOIN, emptied the table.
package dml

import (
	"fmt"
	"strings"

	"github.com/osbits/gorgany/v2/db/sql/core"
)

type refusal struct {
	present bool
	clause  string
	hint    string
}

// Refuse returns an error for a clause of q that the UPDATE or DELETE of table cannot carry.
//
// It passes over what makes no difference to the rows: a SELECT list, and a FROM that names the
// same table once more. An order without a limit is the dialect's to render or leave out.
func Refuse(q *core.Query, dialect, statement, table string) error {
	const subquery = "filter the rows with an IN or EXISTS subquery instead"
	meaningless := fmt.Sprintf("%s has none; say which rows to write with a WHERE", withArticle(statement))
	return refuse(dialect, statement, []refusal{
		{len(q.Joins) > 0, "JOIN", subquery},
		{q.From != nil && !names(q.From, table), "FROM", subquery},
		{groups(q), "GROUP BY", meaningless},
		{having(q), "HAVING", meaningless},
		{len(q.Unions) > 0, "UNION", meaningless},
		{negative(q.Limit), "a negative Limit", "leave the limit out to write every row that matches"},
		{negative(q.Offset), "a negative Offset", "leave the offset out"},
	})
}

// RefuseInsert is Refuse for an INSERT, which has no rows of its own to choose from.
func RefuseInsert(q *core.Query, dialect string) error {
	const source = "an INSERT has no rows of its own to filter, group or page; " +
		"put the clause on the SELECT passed to FromSelect"
	return refuse(dialect, "INSERT", []refusal{
		{len(q.Joins) > 0, "JOIN", source},
		{q.From != nil && !names(q.From, q.Insert.Table), "FROM", source},
		{q.Where != nil && len(q.Where.Conditions) > 0, "WHERE", source},
		{groups(q), "GROUP BY", source},
		{having(q), "HAVING", source},
		{q.Limit != nil, "Limit", source},
		{q.Offset != nil, "Offset", source},
		{len(q.Unions) > 0, "UNION", source},
		{len(q.CTEs) > 0 && q.Insert.FromQuery == nil, "WITH", "the VALUES of an INSERT cannot name a CTE; use FromSelect"},
	})
}

// Source returns the SELECT of an INSERT … SELECT, together with the CTEs that were given to the
// INSERT itself. MySQL takes a WITH only there, and Postgres takes one there too.
func Source(q *core.Query) *core.Query {
	if len(q.CTEs) == 0 {
		return q.Insert.FromQuery
	}
	source := *q.Insert.FromQuery
	source.CTEs = append(append([]*core.CTEClause{}, q.CTEs...), source.CTEs...)
	return &source
}

// RefuseEmptyFilter returns an error when the conditions of a write all came out empty, such as
// a group of filters none of which was set. Without them the write reaches every row.
func RefuseEmptyFilter(q *core.Query, rendered, dialect, statement string) error {
	if rendered != "" || q.Where == nil || len(q.Where.Conditions) == 0 {
		return nil
	}
	return fmt.Errorf("%s: every condition of the %s is empty, which would %s every row of the table; "+
		"add no condition at all if that is what you want", dialect, statement, strings.ToLower(statement))
}

func refuse(dialect, statement string, refusals []refusal) error {
	for _, r := range refusals {
		if r.present {
			return core.Unsupported(dialect, r.clause+" on "+withArticle(statement), r.hint)
		}
	}
	return nil
}

func withArticle(statement string) string {
	if strings.ContainsRune("AEIOU", rune(statement[0])) {
		return "an " + statement
	}
	return "a " + statement
}

func names(from *core.FromClause, table string) bool {
	return !from.IsSubquery && from.Alias == "" && strings.TrimSpace(from.Table) == strings.TrimSpace(table)
}

func groups(q *core.Query) bool {
	g := q.GroupBy
	return g != nil && (len(g.Fields) > 0 || len(g.Rollup) > 0 || len(g.Cube) > 0 || len(g.Sets) > 0)
}

func having(q *core.Query) bool { return q.Having != nil && q.Having.Condition != nil }

func negative(n *int) bool { return n != nil && *n < 0 }
