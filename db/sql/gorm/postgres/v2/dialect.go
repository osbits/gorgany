package v2

import (
	"fmt"
	"regexp"
	"strings"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"github.com/osbits/gorgany/v2/db/sql/internal/dml"
)

// DialectName is the registry key and error-message name for this dialect.
const DialectName = "postgres"

// PostgresDialect implements the SQLDialect interface for PostgreSQL
type PostgresDialect struct {
	// ReadOnly makes FormatQuery refuse every write, before it renders anything, with an
	// error that wraps core.ErrReadOnly and names the statement: an INSERT, including
	// INSERT … SELECT and an upsert (ON CONFLICT), an UPDATE and a DELETE. A write nested in a
	// read — a data-modifying CTE, say — is refused too, since a CTE, a UNION arm and a derived
	// table render through FormatQuery as well. Reads render exactly as they do without it.
	//
	// The datasource sets it from databases.<name>.read_only, so every builder a read-only
	// session or transaction hands out refuses a write where it is built, and says which
	// setting refused it. The guard on the connection (db/sql/gorm/guard) would refuse the SQL
	// too, but only once it is sent, and it cannot tell a builder's INSERT from anyone else's.
	ReadOnly bool
}

var _ dbCore.SQLDialect = (*PostgresDialect)(nil)

// Name identifies the dialect.
func (d *PostgresDialect) Name() string { return DialectName }

// FormatSelect formats the SELECT clause
func (d *PostgresDialect) FormatSelect(fields []string, distinct bool, distinctOn []string) (string, []interface{}, error) {
	var parts []string
	switch {
	case len(distinctOn) > 0:
		parts = append(parts, fmt.Sprintf("SELECT DISTINCT ON (%s)", strings.Join(distinctOn, ", ")))
		if len(fields) == 0 { // DistinctOn is all that made the clause
			fields = []string{"*"}
		}
	case distinct:
		parts = append(parts, "SELECT DISTINCT")
	default:
		parts = append(parts, "SELECT")
	}
	parts = append(parts, strings.Join(fields, ", "))
	return strings.Join(parts, " "), nil, nil
}

// FormatFrom formats the FROM clause
func (d *PostgresDialect) FormatFrom(table string, alias string) (string, []interface{}, error) {
	if alias != "" {
		return fmt.Sprintf("FROM %s AS %s", table, alias), nil, nil
	}
	return fmt.Sprintf("FROM %s", table), nil, nil
}

// formatFromClause renders a FROM clause, including the subquery form that
// FormatFrom's (table, alias) signature cannot express.
func (d *PostgresDialect) formatFromClause(from *dbCore.FromClause) (string, []interface{}, error) {
	if from == nil {
		return "", nil, nil
	}

	if from.IsSubquery {
		if from.Subquery == nil {
			return "", nil, fmt.Errorf("postgres: FROM is marked as a subquery but carries no query")
		}
		sql, args, err := d.FormatSubquery(from.Subquery, from.Alias)
		if err != nil {
			return "", nil, err
		}
		return "FROM " + sql, args, nil
	}

	return d.FormatFrom(from.Table, from.Alias)
}

// FormatJoin formats a JOIN clause
func (d *PostgresDialect) FormatJoin(join *dbCore.JoinClause) (string, []interface{}, error) {
	var parts []string
	parts = append(parts, join.Type, "JOIN")

	if join.IsSubquery {
		sql, args, err := d.FormatSubquery(join.Subquery, join.Alias)
		if err != nil {
			return "", nil, err
		}
		parts = append(parts, sql)
		if join.Condition != nil {
			conditionSQL, conditionArgs := join.Condition.ToSQL()
			parts = append(parts, "ON", conditionSQL)
			args = append(args, conditionArgs...)
		}
		return strings.Join(parts, " "), args, nil
	}

	parts = append(parts, join.Table)
	if join.Alias != "" {
		parts = append(parts, "AS", join.Alias)
	}
	if join.Condition != nil {
		conditionSQL, args := join.Condition.ToSQL()
		parts = append(parts, "ON", conditionSQL)
		return strings.Join(parts, " "), args, nil
	}
	return strings.Join(parts, " "), nil, nil
}

// FormatWhere formats the WHERE clause
func (d *PostgresDialect) FormatWhere(where *dbCore.WhereClause) (string, []interface{}, error) {
	if where == nil || len(where.Conditions) == 0 {
		return "", nil, nil
	}

	allArgs := make([]any, 0)
	var conditions []string
	for _, condition := range where.Conditions {
		// Refuse before rendering. A condition whose identifier slot holds something that is
		// not an identifier renders as a bound value — a comparison against the *text* of a
		// predicate rather than the predicate — which is safe but silently wrong. On this path
		// the caller can be told, so it is.
		if err := dbCore.ValidateCondition(condition); err != nil {
			return "", nil, fmt.Errorf("cannot render WHERE: %w", err)
		}

		sql, args := condition.ToSQL()
		if sql == "" {
			continue
		}

		conditions = append(conditions, sql)

		if len(args) > 0 {
			allArgs = append(allArgs, args...)
		}
	}

	if len(conditions) == 0 {
		return "", nil, nil
	}

	return fmt.Sprintf("WHERE %s", strings.Join(conditions, fmt.Sprintf(" %s ", where.Operator))), allArgs, nil
}

// simpleIdentifier matches a bare column or a dotted table.column reference,
// e.g. "created_at" or "members.created_at".
var simpleIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]*(\.[A-Za-z_][A-Za-z0-9_$]*)*$`)

// QuoteIdentifier renders a simple or dotted identifier as a quoted Postgres
// identifier ("tbl"."col"), doubling any embedded quote.
func (d *PostgresDialect) QuoteIdentifier(field string) string {
	parts := strings.Split(field, ".")
	for i, p := range parts {
		parts[i] = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
	}
	return strings.Join(parts, ".")
}

// quoteIdentifier is retained as a package-level helper for callers inside this
// package; it delegates to PostgresDialect.QuoteIdentifier.
func quoteIdentifier(field string) string {
	return (&PostgresDialect{}).QuoteIdentifier(field)
}

// normalizeOrderDirection whitelists the sort direction to ASC or DESC, defaulting
// to ASC for anything unrecognized so a caller cannot inject via the direction slot.
func normalizeOrderDirection(direction string) string {
	if strings.EqualFold(strings.TrimSpace(direction), "desc") {
		return "DESC"
	}
	return "ASC"
}

// orderByField renders one ORDER BY entry, returning any bound args.
//
// The direction is always whitelisted to ASC/DESC. The field is handled per the
// hybrid hardening the framework uses everywhere else (see FormatHaving, which
// binds values as placeholders):
//   - Raw expressions from trusted callers are emitted verbatim.
//   - A simple/dotted identifier is emitted as a quoted identifier ("tbl"."col").
//   - Anything else is treated as untrusted data and BOUND as a placeholder
//     (ORDER BY ? ...) rather than interpolated, so a sub-select / boolean- or
//     time-based payload cannot break out of the ORDER BY position. (Binding a
//     non-identifier degrades to a constant sort key, i.e. a harmless no-op sort —
//     the point is that it can never be executed as SQL.)
func (d *PostgresDialect) orderByField(f dbCore.OrderByField) (string, []interface{}) {
	direction := normalizeOrderDirection(f.Direction)

	if f.Raw {
		return fmt.Sprintf("%s %s", f.Field, direction), nil
	}
	if simpleIdentifier.MatchString(f.Field) {
		return fmt.Sprintf("%s %s", d.QuoteIdentifier(f.Field), direction), nil
	}
	return fmt.Sprintf("? %s", direction), []interface{}{f.Field}
}

// FormatOrderBy formats the ORDER BY clause for a single field. It is the
// interface entry point; it delegates to orderByField and applies the same
// hardening (untrusted, non-identifier fields are bound, not interpolated).
func (d *PostgresDialect) FormatOrderBy(field string, direction string) (string, []interface{}, error) {
	sql, args := d.orderByField(dbCore.OrderByField{Field: field, Direction: direction})
	return "ORDER BY " + sql, args, nil
}

// FormatGroupBy formats the GROUP BY clause, including the grouping-set
// modifiers Postgres spells as prefix functions: ROLLUP (a, b), CUBE (a, b) and
// GROUPING SETS ((a), (a, b)).
//
// Before v2 this took only the field list, so a query built with Rollup(),
// Cube() or GroupingSets() and no plain GroupBy() fields emitted a bare
// "GROUP BY " — invalid SQL that the server rejected.
func (d *PostgresDialect) FormatGroupBy(groupBy *dbCore.GroupByClause) (string, []interface{}, error) {
	if groupBy == nil {
		return "", nil, nil
	}

	terms := make([]string, 0, 4)
	if len(groupBy.Fields) > 0 {
		terms = append(terms, strings.Join(groupBy.Fields, ", "))
	}
	if len(groupBy.Rollup) > 0 {
		terms = append(terms, fmt.Sprintf("ROLLUP (%s)", strings.Join(groupBy.Rollup, ", ")))
	}
	if len(groupBy.Cube) > 0 {
		terms = append(terms, fmt.Sprintf("CUBE (%s)", strings.Join(groupBy.Cube, ", ")))
	}
	if len(groupBy.Sets) > 0 {
		sets := make([]string, len(groupBy.Sets))
		for i, set := range groupBy.Sets {
			sets[i] = "(" + strings.Join(set, ", ") + ")"
		}
		terms = append(terms, fmt.Sprintf("GROUPING SETS (%s)", strings.Join(sets, ", ")))
	}

	if len(terms) == 0 {
		return "", nil, nil
	}

	return "GROUP BY " + strings.Join(terms, ", "), nil, nil
}

// FormatHaving formats the HAVING clause
func (d *PostgresDialect) FormatHaving(condition *dbCore.HavingClause) (string, []interface{}, error) {
	if condition == nil {
		return "", nil, nil
	}
	if err := dbCore.ValidateCondition(condition.Condition); err != nil {
		return "", nil, fmt.Errorf("cannot render HAVING: %w", err)
	}
	sql, args := condition.Condition.ToSQL()
	return fmt.Sprintf("HAVING %s", sql), args, nil
}

// FormatLimit formats the LIMIT clause
func (d *PostgresDialect) FormatLimit(limit int) (string, []interface{}, error) {
	return fmt.Sprintf("LIMIT %d", limit), nil, nil
}

// FormatOffset formats the OFFSET clause
func (d *PostgresDialect) FormatOffset(offset int) (string, []interface{}, error) {
	return fmt.Sprintf("OFFSET %d", offset), nil, nil
}

// FormatCTE formats a Common Table Expression
func (d *PostgresDialect) FormatCTE(name string, query *dbCore.Query) (string, []interface{}, error) {
	sql, args, err := d.FormatQuery(query)
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("%s AS (%s)", name, sql), args, nil
}

// FormatUnion formats a UNION clause
func (d *PostgresDialect) FormatUnion(query *dbCore.Query, all bool) (string, []interface{}, error) {
	sql, args, err := d.FormatQuery(query)
	if err != nil {
		return "", nil, err
	}
	if all {
		return fmt.Sprintf("UNION ALL %s", sql), args, nil
	}
	return fmt.Sprintf("UNION %s", sql), args, nil
}

// FormatWindow formats a window function definition
func (d *PostgresDialect) FormatWindow(name string, definition *dbCore.WindowDefinition) (string, []interface{}, error) {
	s, _ := definition.ToSQL()
	return fmt.Sprintf("%s AS (%s)", name, s), nil, nil
}

// FormatSubquery formats a subquery
func (d *PostgresDialect) FormatSubquery(query *dbCore.Query, alias string) (string, []interface{}, error) {
	sql, args, err := d.FormatQuery(query)
	if err != nil {
		return "", nil, err
	}
	if alias != "" {
		return fmt.Sprintf("(%s) AS %s", sql, alias), args, nil
	}
	return fmt.Sprintf("(%s)", sql), args, nil
}

// FormatDistinctOn formats a DISTINCT ON clause
func (d *PostgresDialect) FormatDistinctOn(fields []string) (string, []interface{}, error) {
	return fmt.Sprintf("DISTINCT ON (%s)", strings.Join(fields, ", ")), nil, nil
}

// FormatReturning formats a RETURNING clause
func (d *PostgresDialect) FormatReturning(fields []string) (string, []interface{}, error) {
	return fmt.Sprintf("RETURNING %s", strings.Join(fields, ", ")), nil, nil
}

// FormatQuery converts a query to SQL and returns both the SQL string and arguments
func (d *PostgresDialect) FormatQuery(q *dbCore.Query) (string, []interface{}, error) {
	if err := d.refuseWrite(q); err != nil {
		return "", nil, err
	}
	// Handle INSERT queries
	if q.Insert != nil {
		return d.formatInsert(q)
	}
	// Handle UPDATE queries
	if q.Update != nil {
		return d.formatUpdate(q)
	}
	// Handle DELETE queries
	if q.Delete != nil {
		return d.formatDelete(q)
	}
	// Handle SELECT queries
	return d.formatSelect(q)
}

// refuseWrite refuses q when the dialect is ReadOnly and q is a write, naming the statement
// as FormatQuery would dispatch it. It runs before anything is rendered, so a refused write
// has no SQL to leak and no second error to report instead.
func (d *PostgresDialect) refuseWrite(q *dbCore.Query) error {
	if !d.ReadOnly || q == nil {
		return nil
	}
	var statement string
	switch {
	case q.Insert != nil && q.Insert.OnConflict != nil:
		statement = "INSERT ... ON CONFLICT"
	case q.Insert != nil:
		statement = "INSERT"
	case q.Update != nil:
		statement = "UPDATE"
	case q.Delete != nil:
		statement = "DELETE"
	default:
		return nil
	}
	return fmt.Errorf("%w: %s refuses %s on a read_only datasource", dbCore.ErrReadOnly, DialectName, statement)
}

// formatInsert generates SQL for INSERT queries
func (d *PostgresDialect) formatInsert(q *dbCore.Query) (string, []interface{}, error) {
	if err := dml.RefuseInsert(q, DialectName); err != nil {
		return "", nil, err
	}

	var sqlBuilder strings.Builder
	var args []interface{}

	sqlBuilder.WriteString("INSERT INTO ")
	sqlBuilder.WriteString(q.Insert.Table)

	// Add columns
	if len(q.Insert.Columns) > 0 {
		sqlBuilder.WriteString(" (")
		sqlBuilder.WriteString(strings.Join(q.Insert.Columns, ", "))
		sqlBuilder.WriteString(")")
	}

	// Add values or select
	if q.Insert.FromQuery != nil {
		// INSERT ... SELECT ...
		selectSQL, selectArgs, err := d.formatSelect(dml.Source(q))
		if err != nil {
			return "", nil, err
		}
		sqlBuilder.WriteString(" ")
		sqlBuilder.WriteString(selectSQL)
		args = append(args, selectArgs...)
	} else if len(q.Insert.Values) == 1 && len(q.Insert.Values[0]) == 0 && len(q.Insert.Columns) == 0 {
		// One row that leaves every column to the server. Postgres has no VALUES ().
		sqlBuilder.WriteString(" DEFAULT VALUES")
	} else if len(q.Insert.Values) > 0 {
		// INSERT ... VALUES ...
		sqlBuilder.WriteString(" VALUES ")

		valueSets := make([]string, len(q.Insert.Values))
		for i, valueSet := range q.Insert.Values {
			placeholders := make([]string, len(valueSet))
			for j, value := range valueSet {
				placeholders[j] = "?"
				args = append(args, value)
			}
			valueSets[i] = "(" + strings.Join(placeholders, ", ") + ")"
		}

		sqlBuilder.WriteString(strings.Join(valueSets, ", "))
	}

	// Add ON CONFLICT clause if specified
	if q.Insert.OnConflict != nil {
		sqlBuilder.WriteString(" ON CONFLICT")

		if len(q.Insert.OnConflict.Columns) > 0 {
			sqlBuilder.WriteString(" (")
			sqlBuilder.WriteString(strings.Join(q.Insert.OnConflict.Columns, ", "))
			sqlBuilder.WriteString(")")
		}

		if q.Insert.OnConflict.Action == "DO NOTHING" {
			sqlBuilder.WriteString(" DO NOTHING")
		} else if q.Insert.OnConflict.Action == "DO UPDATE" {
			sqlBuilder.WriteString(" DO UPDATE SET ")

			updates := make([]string, 0, len(q.Insert.OnConflict.SetValues))
			for _, field := range dbCore.SortedKeys(q.Insert.OnConflict.SetValues) {
				updates = append(updates, field+" = "+"?")
				args = append(args, q.Insert.OnConflict.SetValues[field])
			}

			sqlBuilder.WriteString(strings.Join(updates, ", "))
		}
	}

	// Add RETURNING clause if specified
	if len(q.Returning) > 0 {
		returningSQL, returningArgs, err := d.FormatReturning(q.Returning)
		if err != nil {
			return "", nil, err
		}
		sqlBuilder.WriteString(" ")
		sqlBuilder.WriteString(returningSQL)
		args = append(args, returningArgs...)
	}

	return sqlBuilder.String(), args, nil
}

// formatUpdate renders an UPDATE:
//
//	[WITH …] UPDATE <t> SET <col> = ?, … [WHERE …] [RETURNING …]
func (d *PostgresDialect) formatUpdate(q *dbCore.Query) (string, []interface{}, error) {
	updates := make([]string, 0, len(q.Update.Values))
	args := make([]interface{}, 0, len(q.Update.Values))
	for _, field := range dbCore.SortedKeys(q.Update.Values) {
		updates = append(updates, field+" = "+"?")
		args = append(args, q.Update.Values[field])
	}
	return d.formatWrite(q, "UPDATE", q.Update.Table,
		"UPDATE "+q.Update.Table+" SET "+strings.Join(updates, ", "), args)
}

// formatDelete renders a DELETE:
//
//	[WITH …] DELETE FROM <t> [WHERE …] [RETURNING …]
func (d *PostgresDialect) formatDelete(q *dbCore.Query) (string, []interface{}, error) {
	return d.formatWrite(q, "DELETE", q.Delete.Table, "DELETE FROM "+q.Delete.Table, nil)
}

// formatWrite puts the clauses of q around head, an UPDATE or a DELETE of table. One it cannot
// render is refused: see package dml.
//
// An order without a limit is left out. It has no say in which rows are written, and Postgres
// has no place for it.
func (d *PostgresDialect) formatWrite(
	q *dbCore.Query, statement, table, head string, headArgs []interface{}) (string, []interface{}, error) {

	if err := dml.Refuse(q, DialectName, statement, table); err != nil {
		return "", nil, err
	}
	with, args, err := d.formatWith(q.CTEs)
	if err != nil {
		return "", nil, err
	}
	where, whereArgs, err := d.FormatWhere(q.Where)
	if err != nil {
		return "", nil, err
	}
	if err := dml.RefuseEmptyFilter(q, where, DialectName, statement); err != nil {
		return "", nil, err
	}
	if q.Limit != nil || q.Offset != nil {
		picked, pickedArgs, err := d.pickRows(q, table)
		if err != nil {
			return "", nil, err
		}
		if with == "" {
			with = "WITH " + picked
		} else {
			with += ", " + picked
		}
		args = append(args, pickedArgs...)
		where, whereArgs = "WHERE (tableoid, ctid) IN (SELECT tableoid, ctid FROM "+pickedRows+")", nil
	}

	var parts []string
	if with != "" {
		parts = append(parts, with)
	}
	parts = append(parts, head)
	args = append(args, headArgs...)
	if where != "" {
		parts = append(parts, where)
		args = append(args, whereArgs...)
	}
	if len(q.Returning) > 0 {
		returning, returningArgs, err := d.FormatReturning(q.Returning)
		if err != nil {
			return "", nil, err
		}
		parts = append(parts, returning)
		args = append(args, returningArgs...)
	}
	return strings.Join(parts, " "), args, nil
}

// pickedRows names the rows that an UPDATE or a DELETE with a Limit writes.
const pickedRows = "gorgany_picked_rows"

// pickRows renders the CTE of an UPDATE or a DELETE with a Limit or an Offset, which Postgres does not
// take there. It finds the rows with a SELECT that does.
//
// ctid is where a row lies in its table, and tableoid is that table: a partitioned one has rows
// with the same ctid in several partitions.
//
// The SELECT locks the rows, so it waits for a transaction that is writing to one of them. One that
// does not match any more after that is passed over for the next. Without the lock two workers found
// the same rows, and the second was told that there was nothing left to do. One that still matches
// has moved, and is left alone rather than written against its new values.
//
// It has to be a CTE, which Postgres runs once. A subquery in the WHERE it may run for every row of
// the table, and one that locks passes over what the statement has written already: each run found
// the next rows, and the statement wrote them all.
func (d *PostgresDialect) pickRows(q *dbCore.Query, table string) (string, []interface{}, error) {
	rows, args, err := d.formatSelect(&dbCore.Query{
		Select:  &dbCore.SelectClause{Fields: []string{"tableoid", "ctid"}},
		From:    &dbCore.FromClause{Table: table},
		Where:   q.Where,
		OrderBy: q.OrderBy,
		Limit:   q.Limit,
		Offset:  q.Offset,
	})
	if err != nil {
		return "", nil, err
	}
	return pickedRows + " AS (" + rows + " FOR UPDATE)", args, nil
}

// formatWith renders the WITH clause, or "" when there are no CTEs.
func (d *PostgresDialect) formatWith(ctes []*dbCore.CTEClause) (string, []interface{}, error) {
	if len(ctes) == 0 {
		return "", nil, nil
	}
	var args []interface{}
	parts := make([]string, len(ctes))
	for i, cte := range ctes {
		sql, cteArgs, err := d.FormatCTE(cte.Name, cte.Query)
		if err != nil {
			return "", nil, err
		}
		parts[i] = sql
		args = append(args, cteArgs...)
	}
	return "WITH " + strings.Join(parts, ", "), args, nil
}

// formatSelect formats a complete SELECT query
func (d *PostgresDialect) formatSelect(query *dbCore.Query) (string, []interface{}, error) {
	var parts []string
	var allArgs []interface{}

	for _, window := range query.Windows {
		if window == nil {
			continue
		}
		if err := window.Definition.Validate(); err != nil {
			return "", nil, fmt.Errorf("%s: cannot render window %q: %w", DialectName, window.Name, err)
		}
	}

	with, withArgs, err := d.formatWith(query.CTEs)
	if err != nil {
		return "", nil, err
	}
	if with != "" {
		parts = append(parts, with)
		allArgs = append(allArgs, withArgs...)
	}

	// Add SELECT clause
	if query.Select != nil {
		selectSQL, selectArgs, err := d.FormatSelect(
			query.Select.Fields,
			query.Select.Distinct,
			query.Select.DistinctOn,
		)
		if err != nil {
			return "", nil, err
		}
		parts = append(parts, selectSQL)
		allArgs = append(allArgs, selectArgs...)
	} else {
		parts = append(parts, "SELECT *")
	}

	// Add FROM clause.
	//
	// The subquery branch was missing before v2: formatSelect passed only
	// From.Table and From.Alias to FormatFrom and never looked at
	// From.IsSubquery, so a query built with Builder.Subquery() rendered
	// "FROM  AS alias" — the subquery silently dropped, leaving invalid SQL.
	if query.From != nil {
		fromSQL, fromArgs, err := d.formatFromClause(query.From)
		if err != nil {
			return "", nil, err
		}
		parts = append(parts, fromSQL)
		allArgs = append(allArgs, fromArgs...)
	}

	// Add JOINs
	for _, join := range query.Joins {
		joinSQL, joinArgs, err := d.FormatJoin(join)
		if err != nil {
			return "", nil, err
		}
		parts = append(parts, joinSQL)
		allArgs = append(allArgs, joinArgs...)
	}

	// Add WHERE clause
	if query.Where != nil {
		whereSQL, whereArgs, err := d.FormatWhere(query.Where)
		if err != nil {
			return "", nil, err
		}
		if whereSQL != "" {
			parts = append(parts, whereSQL)
			allArgs = append(allArgs, whereArgs...)
		}
	}

	// Add GROUP BY clause
	if query.GroupBy != nil {
		groupBySQL, groupByArgs, err := d.FormatGroupBy(query.GroupBy)
		if err != nil {
			return "", nil, err
		}
		if groupBySQL != "" {
			parts = append(parts, groupBySQL)
			allArgs = append(allArgs, groupByArgs...)
		}
	}

	// Add HAVING clause
	if query.Having != nil {
		havingSQL, havingArgs, err := d.FormatHaving(query.Having)
		if err != nil {
			return "", nil, err
		}
		if havingSQL != "" {
			parts = append(parts, havingSQL)
			allArgs = append(allArgs, havingArgs...)
		}
	}

	// Add ORDER BY clause. Each field is hardened (quoted identifier, bound
	// non-identifier, or trusted raw) and the entries are comma-joined into a
	// single ORDER BY.
	if query.OrderBy != nil && len(query.OrderBy.Fields) > 0 {
		orderParts := make([]string, 0, len(query.OrderBy.Fields))
		for _, field := range query.OrderBy.Fields {
			fieldSQL, fieldArgs := d.orderByField(field)
			orderParts = append(orderParts, fieldSQL)
			allArgs = append(allArgs, fieldArgs...)
		}
		parts = append(parts, "ORDER BY "+strings.Join(orderParts, ", "))
	}

	// Add LIMIT clause
	if query.Limit != nil {
		limitSQL, limitArgs, err := d.FormatLimit(*query.Limit)
		if err != nil {
			return "", nil, err
		}
		parts = append(parts, limitSQL)
		allArgs = append(allArgs, limitArgs...)
	}

	// Add OFFSET clause
	if query.Offset != nil {
		offsetSQL, offsetArgs, err := d.FormatOffset(*query.Offset)
		if err != nil {
			return "", nil, err
		}
		parts = append(parts, offsetSQL)
		allArgs = append(allArgs, offsetArgs...)
	}

	// Add UNION clauses
	for _, union := range query.Unions {
		unionSQL, unionArgs, err := d.FormatUnion(union.Query, union.All)
		if err != nil {
			return "", nil, err
		}
		parts = append(parts, unionSQL)
		allArgs = append(allArgs, unionArgs...)
	}

	// Add RETURNING clause
	if len(query.Returning) > 0 {
		returningSQL, returningArgs, err := d.FormatReturning(query.Returning)
		if err != nil {
			return "", nil, err
		}
		parts = append(parts, returningSQL)
		allArgs = append(allArgs, returningArgs...)
	}

	return strings.Join(parts, " "), allArgs, nil
}
