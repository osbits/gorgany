package core

import (
	"fmt"
	"regexp"
	"strings"
)

// Query represents a complete SQL query with all its components
type Query struct {
	Select    *SelectClause
	From      *FromClause
	Where     *WhereClause
	Joins     []*JoinClause
	OrderBy   *OrderByClause
	GroupBy   *GroupByClause
	Having    *HavingClause
	Limit     *int
	Offset    *int
	CTEs      []*CTEClause
	Unions    []*UnionClause
	Windows   []*WindowClause
	Returning []string // For INSERT/UPDATE/DELETE operations
	Insert    *InsertClause
	Update    *UpdateClause
	Delete    *DeleteClause
}

// SelectClause represents the SELECT part of a query
type SelectClause struct {
	Fields     []string
	Distinct   bool
	DistinctOn []string
}

// FromClause represents the FROM part of a query
type FromClause struct {
	Table      string
	Alias      string
	Subquery   *Query
	IsSubquery bool
}

// InsertClause represents an INSERT operation
type InsertClause struct {
	Table      string
	Columns    []string
	Values     [][]interface{}
	FromQuery  *Query // For INSERT ... SELECT ...
	OnConflict *OnConflictClause
}

// UpdateClause represents an UPDATE operation
type UpdateClause struct {
	Table  string
	Values map[string]interface{}
}

// DeleteClause represents a DELETE operation
type DeleteClause struct {
	Table string
}

// OnConflictClause represents an ON CONFLICT clause for PostgreSQL
type OnConflictClause struct {
	Columns   []string
	Action    string // "DO NOTHING" or "DO UPDATE"
	SetValues map[string]interface{}
}

// WhereClause represents the WHERE part of a query
type WhereClause struct {
	Operator   string
	Conditions []Condition
}

// ToSQL returns the SQL representation of the WHERE clause
func (w *WhereClause) ToSQL() (string, []interface{}) {
	if len(w.Conditions) == 0 {
		return "", nil
	}

	var args []interface{}
	conditions := make([]string, len(w.Conditions))

	for i, condition := range w.Conditions {
		sql, conditionArgs := condition.ToSQL()
		conditions[i] = sql
		args = append(args, conditionArgs...)
	}

	return strings.Join(conditions, fmt.Sprintf(" %s ", w.Operator)), args
}

// JoinClause represents a JOIN in a query
type JoinClause struct {
	Type       string
	Table      string
	Alias      string
	Condition  Condition
	Subquery   *Query
	IsSubquery bool
	IsLateral  bool
}

// OrderByClause represents the ORDER BY part of a query
type OrderByClause struct {
	Fields []OrderByField
}

// OrderByField represents a field in an ORDER BY clause.
//
// Field carries a column name (bare "col" or dotted "table.col"). By default the
// dialect treats Field as untrusted data: a simple identifier is emitted as a
// quoted identifier, and anything else is bound as a placeholder rather than
// interpolated, so a request-supplied value cannot inject through the ORDER BY
// position. Set Raw when the caller is trusted and Field is a deliberate SQL
// expression (e.g. "first_name || ' ' || last_name") that must be emitted verbatim.
//
// Inside a window or an aggregate (WindowDefinition, AggregateFunction) nothing can be bound,
// since both are text for the select list. A Field there that is neither an identifier nor Raw is
// refused by the dialect, for a window, and otherwise written as the name of a column that does
// not exist.
type OrderByField struct {
	Field     string
	Direction string
	// Raw marks Field as a trusted SQL expression to emit verbatim (not quoted,
	// not parameterized). Never set this from request-derived input.
	Raw bool
}

// GroupByClause represents the GROUP BY part of a query
type GroupByClause struct {
	Fields []string
	Sets   [][]string
	Rollup []string
	Cube   []string
}

// HavingClause represents the HAVING part of a query
type HavingClause struct {
	Condition Condition
}

// ToSQL returns the SQL representation of the HAVING clause
func (h *HavingClause) ToSQL() (string, []interface{}) {
	if h.Condition == nil {
		return "", nil
	}
	return h.Condition.ToSQL()
}

// CTEClause represents a Common Table Expression
type CTEClause struct {
	Name  string
	Query *Query
}

// UnionClause represents a UNION operation
type UnionClause struct {
	Query *Query
	All   bool
}

// WindowClause represents a window function definition
type WindowClause struct {
	Name       string
	Definition *WindowDefinition
}

// WindowDefinition represents a window function definition
type WindowDefinition struct {
	PartitionBy []string
	OrderBy     []OrderByField
	Frame       *WindowFrame
}

// ToSQL returns the SQL of the window definition, which is String's. There are never arguments:
// a window is text for the select list, where nothing can be bound.
func (w *WindowDefinition) ToSQL() (string, []interface{}) {
	return w.String(), nil
}

// Validate refuses an ORDER BY field that is neither an identifier nor marked Raw. The dialects
// ask it of every window a query defines.
func (w *WindowDefinition) Validate() error {
	if w == nil {
		return nil
	}
	for _, field := range w.OrderBy {
		if !field.Raw && !IsSimpleIdentifier(field.Field) {
			return fmt.Errorf("the ORDER BY of a window has %q, which is not a column reference; "+
				"set Raw on the field if it is an SQL expression of your own", field.Field)
		}
	}
	return nil
}

// WindowFrame represents a window frame specification
type WindowFrame struct {
	Type      string // ROWS, RANGE, or GROUPS
	Start     *FrameBound
	End       *FrameBound
	Exclusion string // EXCLUDE CURRENT ROW, EXCLUDE GROUP, EXCLUDE TIES, or EXCLUDE NO OTHERS
}

// ToSQL returns the SQL of the window frame, which is String's, and no arguments.
func (f *WindowFrame) ToSQL() (string, []interface{}) {
	return f.String(), nil
}

// FrameBound represents a window frame boundary
type FrameBound struct {
	Type string // UNBOUNDED PRECEDING, PRECEDING, CURRENT ROW, FOLLOWING, or UNBOUNDED FOLLOWING
	// Value is the offset of PRECEDING and FOLLOWING: a number, or an SQL expression such as
	// INTERVAL '1 day'. It is written as it stands, so it must never come from a request.
	Value interface{}
}

// ToSQL returns the SQL of the frame boundary, which is String's, and no arguments.
func (b *FrameBound) ToSQL() (string, []interface{}) {
	return b.String(), nil
}

// Condition represents a SQL condition
type Condition interface {
	ToSQL() (string, []interface{})
}

// AggregateFunction represents a SQL aggregate function
type AggregateFunction struct {
	Name        string
	Arguments   []string
	Filter      Condition
	WithinGroup *OrderByClause
	IsDistinct  bool
}

// String returns the SQL of the aggregate function, for the select list.
//
// The arguments of Filter cannot come along: a query that uses one has to bind them itself, or
// to write a RawCondition without any.
func (af *AggregateFunction) String() string {
	arguments := strings.Join(af.Arguments, ", ")
	if af.IsDistinct {
		arguments = strings.TrimSpace("DISTINCT " + arguments)
	}
	parts := []string{af.Name + "(" + arguments + ")"}

	if af.WithinGroup != nil && len(af.WithinGroup.Fields) > 0 {
		parts = append(parts, "WITHIN GROUP (ORDER BY "+af.WithinGroup.String()+")")
	}

	if af.Filter != nil {
		sql, _ := af.Filter.ToSQL()
		parts = append(parts, "FILTER (WHERE "+sql+")")
	}

	return strings.Join(parts, " ")
}

// String returns the SQL representation of the window definition
func (wd *WindowDefinition) String() string {
	var parts []string

	if len(wd.PartitionBy) > 0 {
		parts = append(parts, fmt.Sprintf("PARTITION BY %s", strings.Join(wd.PartitionBy, ", ")))
	}

	if len(wd.OrderBy) > 0 {
		parts = append(parts, "ORDER BY "+inlineOrder(wd.OrderBy))
	}

	if wd.Frame != nil {
		parts = append(parts, wd.Frame.String())
	}

	return strings.Join(parts, " ")
}

// String returns the SQL representation of the window frame
func (wf *WindowFrame) String() string {
	var parts []string
	parts = append(parts, wf.Type)

	switch {
	case wf.Start != nil && wf.End != nil:
		parts = append(parts, "BETWEEN "+wf.Start.String()+" AND "+wf.End.String())
	case wf.Start != nil:
		parts = append(parts, wf.Start.String())
	case wf.End != nil:
		parts = append(parts, wf.End.String())
	}

	if wf.Exclusion != "" {
		parts = append(parts, wf.Exclusion)
	}

	return strings.Join(parts, " ")
}

// String returns the SQL representation of the frame bound
func (fb *FrameBound) String() string {
	if fb.Value == nil {
		return fb.Type
	}
	return fmt.Sprintf("%v %s", fb.Value, fb.Type)
}

// String returns the fields of the ORDER BY for a place where nothing can be bound.
func (ob *OrderByClause) String() string { return inlineOrder(ob.Fields) }

// inlineOrder renders ORDER BY fields into text for the select list.
//
// A field that is neither an identifier nor Raw cannot be bound there, as it is elsewhere, and
// cannot be refused either, since String has no error to return. It becomes the name of a column
// that does not exist, so the statement fails with the field in its message.
func inlineOrder(fields []OrderByField) string {
	parts := make([]string, len(fields))
	for i, field := range fields {
		parts[i] = field.Field
		if !field.Raw && !IsSimpleIdentifier(field.Field) {
			parts[i] = `"not a column: ` + notInlineSafe.ReplaceAllString(field.Field, "_") + `"`
		}
		if direction := subqueryOrderDirection(field.Direction); direction != "" {
			parts[i] += " " + direction
		}
	}
	return strings.Join(parts, ", ")
}

// notInlineSafe matches what could end the quoted name, which MySQL reads as a string, or be
// taken for a placeholder.
var notInlineSafe = regexp.MustCompile(`[^A-Za-z0-9_ .,()+*/|<>=-]`)
