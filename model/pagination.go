package model

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	sqlbuilder "github.com/osbits/gorgany/v2/db/sql/builder"
	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	err2 "github.com/osbits/gorgany/v2/err"
	"github.com/osbits/gorgany/v2/log"
	"github.com/osbits/gorgany/v2/service/cache"
	"gorm.io/gorm/schema"
)

// DomainFilters is used to domain`s filter, it`s validated according fields in domain
type DomainFilters[T any] []*DomainFilter[T]

// GetFilters returns the filters. A null in a request leaves a nil entry in the list, which is
// skipped. An entry that no filter was bound to comes back empty, and an empty filter matches
// no row: see Filter.ApplyToQueryBuilder.
//
// The filters a request sends were checked against the domain when they were bound. One the
// application adds is its own, and may name the column of a joined table.
func (thiz DomainFilters[T]) GetFilters() []Filter {
	filters := make([]Filter, 0)
	for _, filter := range thiz {
		switch {
		case filter == nil:
		case filter.Filter == nil:
			filters = append(filters, Filter{})
		default:
			filters = append(filters, *filter.Filter)
		}
	}
	return filters
}

type DomainFilter[T any] struct {
	Filter *Filter
}

func (thiz *DomainFilter[T]) ValueOfMap(params map[string]string) error {
	var domain T
	filter, err := NewFilter(params["field"], params["operator"], params["value"], domain)
	if err != nil {
		return err
	}

	thiz.Filter = filter
	return nil
}

// BindRequestObject builds the filter from an object in a request body, checked as ValueOfMap
// checks one from a form. It takes {"field", "operator", "value"} and, as the binder did when
// it filled in the struct itself, the same inside {"filter": {...}}.
func (thiz *DomainFilter[T]) BindRequestObject(object map[string]any) error {
	get := func(name string) any {
		for key, value := range object {
			if strings.EqualFold(key, name) {
				return value
			}
		}
		return nil
	}
	if nested, ok := get("filter").(map[string]any); ok {
		object = nested
	}
	field, _ := get("field").(string)
	operator, _ := get("operator").(string)

	var domain T
	filter, err := newFilter(field, operator, get("value"), domain)
	if err != nil {
		return err
	}
	thiz.Filter = filter
	return nil
}

// UnmarshalJSON checks the field of a filter that is decoded with encoding/json. One on anything
// but a column of the domain is left without an operator, and matches no row.
func (thiz *DomainFilter[T]) UnmarshalJSON(data []byte) error {
	var decoded struct{ Filter *Filter }
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	thiz.Filter = decoded.Filter
	if thiz.Filter != nil {
		var domain T
		if sc := cache.GetDomainSchemeCache().ParseDomain(domain); sc == nil || sc.LookUpField(thiz.Filter.Field) == nil {
			thiz.Filter = &Filter{Field: thiz.Filter.Field}
		}
	}
	return nil
}

func (thiz *DomainFilter[T]) GetValue() any {
	return thiz.Filter.GetValue()
}

// FilterAccessConfig defines access control for filters
type FilterAccessConfig struct {
	AllowedFields    []string `json:"allowed_fields,omitempty"`
	AllowedOperators []string `json:"allowed_operators,omitempty"`
	MaxFilters       int      `json:"max_filters,omitempty"`
	Roles            []string `json:"roles,omitempty"`
	ForGuest         bool     `json:"for_guest,omitempty"`
}

// NewFilterAccessConfig creates a new filter access configuration
func NewFilterAccessConfig() *FilterAccessConfig {
	return &FilterAccessConfig{
		AllowedFields:    []string{},
		AllowedOperators: []string{"=", "!=", "like", "not like", "in", "not in", ">", ">=", "<", "<="},
		MaxFilters:       10,
		Roles:            []string{},
		ForGuest:         false,
	}
}

// IsFieldAllowed checks if a field is allowed for filtering
func (fac *FilterAccessConfig) IsFieldAllowed(field string) bool {
	if len(fac.AllowedFields) == 0 {
		return true // If no fields specified, all fields are allowed
	}

	for _, allowedField := range fac.AllowedFields {
		if allowedField == field {
			return true
		}
	}
	return false
}

// IsOperatorAllowed checks if an operator is allowed for filtering
func (fac *FilterAccessConfig) IsOperatorAllowed(operator string) bool {
	if len(fac.AllowedOperators) == 0 {
		return true // If no operators specified, all operators are allowed
	}

	for _, allowedOperator := range fac.AllowedOperators {
		if allowedOperator == operator {
			return true
		}
	}
	return false
}

// IsFilterCountAllowed checks if the number of filters is within limits
func (fac *FilterAccessConfig) IsFilterCountAllowed(count int) bool {
	return count <= fac.MaxFilters
}

// Filter is one condition on a query.
//
// Its field is written into the SQL as a name. One that comes from a client has to be checked
// against the model first, by NewFilter, NewFilterWithAccess or DomainFilters: PostgreSQL reads
// a qualified name that is no column as a function of the whole row, so a filter a request may
// name freely can search columns it never mentions.
type Filter struct {
	Field    string
	Operator string
	Value    any
}

// Query should look like this sort[0][field]=Email&sort[0][order]=desc&sort[1][field]=Id&sort[1][order]=asc
//
// A list for in and not in is separated by commas, and each value is parsed for the column.
func NewFilter(field string, operator string, value string, domain any) (*Filter, error) {
	return newFilter(field, operator, value, domain)
}

func newFilter(field string, operator string, value any, domain any) (*Filter, error) {
	if field == "" {
		return nil, fmt.Errorf("Filter: Field is required")
	}

	operator = strings.ToLower(strings.Join(strings.Fields(operator), " "))
	switch operator {
	case "=", "!=", "like", "not like", "in", "not in", ">", ">=", "<", "<=":
	case "", "==", "eq":
		operator = "="
	default:
		// Read as = before, so a filter with <> found the opposite of what it asked for.
		return nil, err2.ValidationError{
			Field: "filter." + field,
			Err:   fmt.Sprintf("Unknown operator %q, use one of =, !=, >, >=, <, <=, like, not like, in, not in", operator),
		}
	}

	sc := cache.GetDomainSchemeCache().ParseDomain(domain)
	if sc == nil {
		return nil, fmt.Errorf("Filter: Field %s cannot be checked, %T is not a model", field, domain)
	}

	f := sc.LookUpField(field)
	if f == nil {
		return nil, fmt.Errorf("Filter: Field %s does not exist", field)
	}

	filter := &Filter{Field: field, Operator: operator}
	if operator != "in" && operator != "not in" {
		parsed, err := parseFilterValue(f, field, value)
		if err != nil {
			return nil, err
		}
		filter.Value = parsed
		return filter, nil
	}

	var items []any
	switch list := value.(type) {
	case nil:
		return nil, fmt.Errorf("Filter: Field(%s) needs a list of values", field)
	case []any:
		items = list
	case string:
		for _, item := range strings.Split(list, ",") {
			items = append(items, item)
		}
	default:
		items = []any{value}
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("Filter: Field(%s) needs a list of values", field)
	}

	parsed := make([]any, len(items))
	for i, item := range items {
		if text, ok := item.(string); ok && isTypedFilterColumn(f) {
			item = strings.TrimSpace(text)
		}
		var err error
		if parsed[i], err = parseFilterValue(f, field, item); err != nil {
			return nil, err
		}
	}
	filter.Value = parsed
	if _, ok := value.(string); ok && !isTypedFilterColumn(f) {
		// The text itself, which GetValue splits, as it always was for a column of text.
		filter.Value = value
	}
	return filter, nil
}

// isTypedFilterColumn reports whether parseFilterValue turns the text of a value into another type.
func isTypedFilterColumn(f *schema.Field) bool {
	switch f.DataType {
	case schema.Time, schema.Int, schema.Bool, schema.Float, schema.Uint:
		return true
	}
	return false
}

// parseFilterValue parses one value for the column f. A nil stays nil: it is a JSON null.
func parseFilterValue(f *schema.Field, field string, raw any) (any, error) {
	var value string
	switch typed := raw.(type) {
	case nil:
		return nil, nil
	case string:
		value = typed
	case float64:
		value = strconv.FormatFloat(typed, 'f', -1, 64)
	case map[string]any, []any:
		return nil, fmt.Errorf("Filter: Field(%s) needs a single value, not a list or an object", field)
	default:
		value = fmt.Sprint(typed)
	}

	switch f.DataType {
	case schema.Time:
		for _, layout := range []string{core.GlobalDateFormat, core.GlobalDateTimeFormat, time.RFC3339Nano} {
			if v, err := time.Parse(layout, value); err == nil {
				return v, nil
			}
		}
		return nil, fmt.Errorf("Filter: Field(%s) is date format, but value not in %s or %s formats", field, core.GlobalDateFormat, core.GlobalDateTimeFormat)
	case schema.Int:
		v, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return nil, err2.ValidationError{
				Field: "filter." + field,
				Err:   fmt.Sprintf("Field is integer, but value(%s) is not integer", value),
			}
		}
		return v, nil
	case schema.Bool:
		v, err := strconv.ParseBool(value)
		if err != nil {
			return nil, fmt.Errorf("Filter: Field(%s) is bool, but value(%s) is not bool", field, value)
		}
		return v, nil
	case schema.Float:
		v, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("Filter: Field(%s) is float, but value(%s) is not float", field, value)
		}
		return v, nil
	case schema.Uint:
		v, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("Filter: Field(%s) is uint, but value(%s) is not uint", field, value)
		}
		return v, nil
	}
	return value, nil
}

// NewFilterWithAccess creates a new filter with access control validation
func NewFilterWithAccess(field string, operator string, value string, domain any, accessControl AccessControl, ctx context.Context) (*Filter, error) {
	// Validate access control
	if accessControl != nil {
		for _, name := range filterRuleNames(field, domain, accessControl) {
			if err := accessControl.ValidateFilterAccess(ctx, name, operator); err != nil {
				return nil, fmt.Errorf("Filter: %w", err)
			}
		}
	}

	return NewFilter(field, operator, value, domain)
}

// filterRuleNames returns the names to check a filter's field under: each of its names that has
// a rule, or the requested one when none has. NewFilter accepts the Go name and the column, so
// a rule on PasswordHash has to hold for a request that filters on its column, and the domain
// says which table the column is in, so a rule on users.email is found for a bare email and one
// on company.email is not mistaken for it.
func filterRuleNames(field string, domain any, accessControl AccessControl) []string {
	rules, ok := accessControl.(interface {
		ruledNames(names ...string) []string
	})
	if !ok {
		return []string{field}
	}

	names := []string{field}
	if sc := cache.GetDomainSchemeCache().ParseDomain(domain); sc != nil {
		if f := sc.LookUpField(field); f != nil {
			names = []string{f.Name, f.DBName, sc.Table + "." + f.Name, sc.Table + "." + f.DBName}
		}
	}
	if ruled := rules.ruledNames(names...); len(ruled) > 0 {
		return ruled
	}
	return []string{field}
}

// GetValue returns the value, split into a list when it is the comma-separated text of an in or
// not in.
func (thiz Filter) GetValue() any {
	if values, ok := thiz.Value.(string); ok && thiz.isList() {
		return strings.Split(values, ",")
	}
	return thiz.Value
}

func (thiz Filter) isList() bool {
	return strings.EqualFold(thiz.Operator, "in") || strings.EqualFold(thiz.Operator, "not in")
}

// listValues returns the values of an in or not in: any slice, or a single value.
func (thiz Filter) listValues() ([]any, error) {
	value := thiz.GetValue()
	if value == nil {
		return nil, fmt.Errorf("needs a list of values and has none")
	}
	// A []byte and a [16]byte UUID are one value.
	if t := reflect.TypeOf(value); (t.Kind() == reflect.Slice || t.Kind() == reflect.Array) && t.Elem().Kind() != reflect.Uint8 {
		return filterValueSlice(value)
	}
	return []any{value}, nil
}

// ApplyToQueryBuilder applies the filter to a query builder.
//
// A filter that cannot be applied, with an unknown operator or no values for a list, makes the
// query match nothing. It used to be left out, and the query then matched everything.
func (thiz Filter) ApplyToQueryBuilder(builder dbCore.IQueryBuilder) dbCore.IQueryBuilder {
	switch strings.ToLower(thiz.Operator) {
	case "=":
		return builder.Eq(thiz.Field, thiz.Value)
	case "!=":
		return builder.Neq(thiz.Field, thiz.Value)
	case ">":
		return builder.Gt(thiz.Field, thiz.Value)
	case ">=":
		return builder.Gte(thiz.Field, thiz.Value)
	case "<":
		return builder.Lt(thiz.Field, thiz.Value)
	case "<=":
		return builder.Lte(thiz.Field, thiz.Value)
	case "like":
		return builder.Like(thiz.Field, thiz.Value)
	case "not like":
		return builder.NotLike(thiz.Field, thiz.Value)
	case "in", "not in":
		values, err := thiz.listValues()
		if err != nil {
			return thiz.matchNothing(builder, err.Error())
		}
		if strings.EqualFold(thiz.Operator, "in") {
			return builder.In(thiz.Field, values...)
		}
		return builder.NotIn(thiz.Field, values...)
	default:
		return thiz.matchNothing(builder, "the operator is not one a filter can use, or the field is not a column of the model")
	}
}

func (thiz Filter) matchNothing(builder dbCore.IQueryBuilder, reason string) dbCore.IQueryBuilder {
	log.Log().Errorf("filter on %q with operator %q cannot be applied, so the query matches nothing: %s",
		thiz.Field, thiz.Operator, reason)
	return builder.Where(&dbCore.RawCondition{SQL: noAccessDBFilter().RawSQL})
}

type SortParam struct {
	Field string
	Order string
}

func (thiz SortParam) GetField() string {
	return thiz.Field
}

func (thiz SortParam) GetOrder() string {
	return thiz.Order
}

// NewSortParamWithAccess creates a sort on a field of the model domain, named by its Go name or its
// column, that accessControl lets the caller of ctx sort by. It is to a sort what
// NewFilterWithAccess is to a filter: NewSortParam knows no model, and takes any name. PostgreSQL
// reads the name of a table as the whole row.
func NewSortParamWithAccess(field string, order string, domain any, accessControl AccessControl, ctx context.Context) (SortParam, error) {
	sc := cache.GetDomainSchemeCache().ParseDomain(domain)
	if sc == nil {
		return SortParam{}, fmt.Errorf("SortParam: Field %s cannot be checked, %T is not a model", field, domain)
	}
	f := sc.LookUpField(field)
	if f == nil || f.DBName == "" {
		return SortParam{}, fmt.Errorf("SortParam: Field %s does not exist", field)
	}
	if accessControl != nil {
		for _, name := range filterRuleNames(field, domain, accessControl) {
			if err := accessControl.ValidateSortAccess(ctx, name); err != nil {
				return SortParam{}, fmt.Errorf("SortParam: %w", err)
			}
		}
	}
	return NewSortParam(f.DBName, order)
}

// NewSortParam creates a sort on a field, whose name is not checked against a model: see
// NewSortParamWithAccess.
//
// Query should look like this sort[0][field]=Email&sort[0][order]=desc&sort[1][field]=Id&sort[1][order]=asc
func NewSortParam(field string, order string) (SortParam, error) {
	if field == "" {
		return SortParam{}, fmt.Errorf("SortParam: Field is required")
	}

	if order == "" || (order != "desc" && order != "asc") {
		order = "asc"
	}

	return SortParam{
		Field: field,
		Order: order,
	}, nil
}

func NewPaginationParams(page int, pageSize int, sortParams []SortParam, filters []Filter) *PaginationParams {
	if pageSize == 0 {
		pageSize = 50 //todo
	}

	return &PaginationParams{
		Page:     page,
		PageSize: pageSize,
		Sort:     sortParams,
		Filters:  filters,
	}
}

// NewPaginationParamsWithAccess creates pagination parameters with access control.
//
// It is not given the model, so it cannot tell a column from another name. A qualified name
// that no field rule mentions is therefore refused: PostgreSQL reads users.quote_literal as a
// function of the whole row, which no rule on a column covers. Name a joined column in a field
// rule to allow it, and build filters with NewFilterWithAccess or DomainFilters, and sorts with
// NewSortParamWithAccess, to have the field checked against the model.
func NewPaginationParamsWithAccess(page int, pageSize int, sort []SortParam, filters []Filter, accessControl AccessControl, ctx context.Context) (*PaginationParams, error) {
	// Validate access control for all filters
	if accessControl != nil {
		// The configured caps are checked *before* iterating, not after and not at all.
		// MaxFilters and MaxSorts were configuration nothing read — an application could set
		// them, see them in its config, and still have every request it received build as
		// many predicates as the query string asked for.
		if limiter, ok := accessControl.(ComplexityLimiter); ok {
			if err := limiter.CheckComplexity(len(filters), len(sort)); err != nil {
				return nil, fmt.Errorf("PaginationParams: %w", err)
			}
		}

		for _, filter := range filters {
			if err := refuseUnknownQualifiedName(accessControl, filter.Field); err != nil {
				return nil, fmt.Errorf("PaginationParams: %w", err)
			}
			if err := accessControl.ValidateFilterAccess(ctx, filter.Field, filter.Operator); err != nil {
				return nil, fmt.Errorf("PaginationParams: %w", err)
			}
		}

		// Validate access control for all sort parameters
		for _, sortParam := range sort {
			if err := refuseUnknownQualifiedName(accessControl, sortParam.Field); err != nil {
				return nil, fmt.Errorf("PaginationParams: %w", err)
			}
			if err := accessControl.ValidateSortAccess(ctx, sortParam.Field); err != nil {
				return nil, fmt.Errorf("PaginationParams: %w", err)
			}
		}
	}

	return NewPaginationParams(page, pageSize, sort, filters), nil
}

func refuseUnknownQualifiedName(accessControl AccessControl, field string) error {
	rules, ok := accessControl.(interface{ mentionsField(field string) bool })
	if !ok || !strings.Contains(field, ".") || rules.mentionsField(field) {
		return nil
	}
	return fmt.Errorf("field %q is qualified and no field rule mentions it", field)
}

// ComplexityLimiter is implemented by an access control that bounds how many filters and sorts
// one request may ask for.
//
// Optional rather than part of AccessControl, which applications implement: an implementation
// that does not bound complexity keeps compiling and is simply not asked.
type ComplexityLimiter interface {
	// CheckComplexity refuses a request asking for more filters or sorts than the
	// configuration permits.
	CheckComplexity(filters int, sorts int) error
}

type PaginationParams struct {
	Page     int
	PageSize int
	Sort     []SortParam
	Filters  []Filter
}

func (thiz PaginationParams) Offset() int {
	if thiz.Page == 0 {
		thiz.Page = 1
	}
	return (thiz.Page - 1) * thiz.PageSize
}

// ApplyFiltersToQueryBuilder applies all filters to a query builder
func (thiz PaginationParams) ApplyFiltersToQueryBuilder(builder dbCore.IQueryBuilder) dbCore.IQueryBuilder {
	for _, filter := range thiz.Filters {
		builder = filter.ApplyToQueryBuilder(builder)
	}
	return builder
}

// ApplySortToQueryBuilder applies all sort parameters to a query builder
func (thiz PaginationParams) ApplySortToQueryBuilder(builder dbCore.IQueryBuilder) dbCore.IQueryBuilder {
	for _, sort := range thiz.Sort {
		builder = builder.OrderBy(sort.Field, sort.Order)
	}
	return builder
}

// ApplyPaginationToQueryBuilder applies pagination to a query builder
func (thiz PaginationParams) ApplyPaginationToQueryBuilder(builder dbCore.IQueryBuilder) dbCore.IQueryBuilder {
	if thiz.PageSize > 0 {
		builder = builder.Limit(thiz.PageSize)
	}
	if thiz.Page > 0 {
		builder = builder.Offset(thiz.Offset())
	}
	return builder
}

// ApplyAllToQueryBuilder applies all pagination parameters to a query builder
func (thiz PaginationParams) ApplyAllToQueryBuilder(builder dbCore.IQueryBuilder) dbCore.IQueryBuilder {
	builder = thiz.ApplyFiltersToQueryBuilder(builder)
	builder = thiz.ApplySortToQueryBuilder(builder)
	builder = thiz.ApplyPaginationToQueryBuilder(builder)
	return builder
}

// ApplyDBFiltersToQueryBuilder applies database-level RBAC filters to a query builder.
//
// It returns an error now, and the signature change is the point rather than a side effect.
// These filters are *restrictions*: a filter that fails to apply does not deny, it stops
// denying, so silently dropping one widens the query to exactly the rows the policy meant to
// keep out. The old code did that in three places — an operator it did not recognise, an `in`
// whose value was not []interface{} (which is what a []string from YAML is), and a subquery
// operator outside the four it handles — each ending in `return builder` with the filter gone
// and nobody told.
//
// A caller must treat the error as "do not run this query". Nothing inside the framework calls
// this; applications wire it up themselves, and its whole job is to be a security boundary,
// which is what makes the break worth taking. It follows the precedent set when
// IQueryBuilder.ToSQL started returning an error.
func ApplyDBFiltersToQueryBuilder(builder dbCore.IQueryBuilder, dbFilters []DBFilter) (dbCore.IQueryBuilder, error) {
	if len(dbFilters) == 0 {
		return builder, nil
	}

	// Re-validated here as well as in GenerateDBFilters, because an application can build a
	// []DBFilter by hand and hand it straight to this function.
	for _, filter := range dbFilters {
		if err := filter.Validate(nil); err != nil {
			return nil, fmt.Errorf("refusing to apply an authorization filter: %w", err)
		}
	}

	// Group filters by logic (AND/OR)
	var andFilters []DBFilter
	var orFilters []DBFilter

	for _, filter := range dbFilters {
		if filter.Logic == "OR" {
			orFilters = append(orFilters, filter)
		} else {
			andFilters = append(andFilters, filter)
		}
	}

	// Apply AND filters first
	for _, filter := range andFilters {
		applied, err := applyDBFilterToQueryBuilder(builder, filter)
		if err != nil {
			return nil, err
		}
		builder = applied
	}

	// Apply OR filters as a group
	if len(orFilters) > 0 {
		var orConditions []dbCore.Condition
		for _, filter := range orFilters {
			// Create a temporary builder to build the condition
			tempBuilder := sqlbuilder.NewLike(builder)
			applied, err := applyDBFilterToQueryBuilder(tempBuilder, filter)
			if err != nil {
				return nil, err
			}
			// Extract the condition from the builder
			query := applied.(*sqlbuilder.Builder).Build()
			if query.Where != nil && len(query.Where.Conditions) > 0 {
				// Add all conditions from the temporary builder
				orConditions = append(orConditions, query.Where.Conditions...)
			}
		}
		if len(orConditions) > 0 {
			builder = builder.Where(&dbCore.CompositeCondition{
				Operator:   "OR",
				Conditions: orConditions,
			})
		}
	}

	return builder, nil
}

// applyDBFilterToQueryBuilder applies a single DB filter to a query builder
func applyDBFilterToQueryBuilder(
	builder dbCore.IQueryBuilder, filter DBFilter) (dbCore.IQueryBuilder, error) {

	// Handle subqueries
	if filter.Subquery != nil {
		return applySubqueryToQueryBuilder(builder, filter)
	}

	// Handle joins
	if filter.Join != nil {
		builder = applyJoinToQueryBuilder(builder, *filter.Join)
	}

	// A predicate the configuration author vouched for, with its parameters bound.
	if filter.RawSQL != "" {
		return builder.Where(&dbCore.RawCondition{SQL: filter.RawSQL, Args: filter.RawArgs}), nil
	}

	// Apply the filter condition
	switch strings.ToLower(filter.Operator) {
	case "=":
		return builder.Eq(filter.Field, filter.Value), nil
	case "!=":
		return builder.Neq(filter.Field, filter.Value), nil
	case ">":
		return builder.Gt(filter.Field, filter.Value), nil
	case ">=":
		return builder.Gte(filter.Field, filter.Value), nil
	case "<":
		return builder.Lt(filter.Field, filter.Value), nil
	case "<=":
		return builder.Lte(filter.Field, filter.Value), nil
	case "like":
		return builder.Like(filter.Field, filter.Value), nil
	case "not like":
		return builder.NotLike(filter.Field, filter.Value), nil
	case "in", "not in":
		// Any slice, not only []interface{}. A list written in YAML or JSON arrives as
		// []string or []any depending on how it was decoded, and the []interface{} type
		// assertion silently dropped everything else — turning "you may see these five rows"
		// into no restriction at all.
		values, err := filterValueSlice(filter.Value)
		if err != nil {
			return nil, fmt.Errorf("filter on %q with operator %q: %w",
				filter.Field, filter.Operator, err)
		}
		if strings.EqualFold(filter.Operator, "in") {
			return builder.In(filter.Field, values...), nil
		}
		return builder.NotIn(filter.Field, values...), nil
	default:
		return nil, fmt.Errorf(
			"filter on %q uses operator %q, which this builder cannot emit; the filter would "+
				"otherwise be dropped and the query left unrestricted",
			filter.Field, filter.Operator)
	}
}

// filterValueSlice normalises an IN/NOT IN value into a bindable slice.
func filterValueSlice(value any) ([]any, error) {
	if value == nil {
		return nil, fmt.Errorf("needs a list of values and has none")
	}
	if values, ok := value.([]any); ok {
		if len(values) == 0 {
			return nil, fmt.Errorf("needs a non-empty list of values")
		}
		return values, nil
	}

	reflected := reflect.ValueOf(value)
	if reflected.Kind() != reflect.Slice && reflected.Kind() != reflect.Array {
		return nil, fmt.Errorf("needs a list of values, got %T", value)
	}
	if reflected.Len() == 0 {
		return nil, fmt.Errorf("needs a non-empty list of values")
	}

	values := make([]any, reflected.Len())
	for i := range values {
		values[i] = reflected.Index(i).Interface()
	}
	return values, nil
}

// applySubqueryToQueryBuilder applies a subquery filter to a query builder
func applySubqueryToQueryBuilder(
	builder dbCore.IQueryBuilder, filter DBFilter) (dbCore.IQueryBuilder, error) {

	subquery := filter.Subquery

	// Build subquery
	subqueryBuilder := sqlbuilder.NewLike(builder)
	subqueryBuilder = subqueryBuilder.Select(subquery.Select).From(subquery.Table).(*sqlbuilder.Builder)

	// Apply joins to subquery
	for _, join := range subquery.Join {
		subqueryBuilder = applyJoinToQueryBuilder(subqueryBuilder, join).(*sqlbuilder.Builder)
	}

	// Apply where conditions to subquery
	for _, whereFilter := range subquery.Where {
		applied, err := applyDBFilterToQueryBuilder(subqueryBuilder, whereFilter)
		if err != nil {
			return nil, fmt.Errorf("inside the subquery on %s: %w", subquery.Table, err)
		}
		subqueryBuilder = applied.(*sqlbuilder.Builder)
	}

	// Build the subquery to get the Query object
	subqueryQuery := subqueryBuilder.Build()

	// Apply subquery to main query
	switch strings.ToUpper(subquery.Operator) {
	case "IN":
		return builder.InSubquery(filter.Field, subqueryQuery), nil
	case "NOT IN":
		return builder.NotInSubquery(filter.Field, subqueryQuery), nil
	case "EXISTS", "NOT EXISTS":
		sql, args, err := subqueryBuilder.ToSQL()
		if err != nil {
			return nil, fmt.Errorf("cannot render the %s subquery on %s: %w",
				subquery.Operator, subquery.Table, err)
		}
		return builder.Where(&dbCore.RawCondition{
			SQL:  fmt.Sprintf("%s (%s)", strings.ToUpper(subquery.Operator), sql),
			Args: args,
		}), nil
	default:
		return nil, fmt.Errorf(
			"subquery on %s uses operator %q, which this builder cannot emit",
			subquery.Table, subquery.Operator)
	}
}

// applyJoinToQueryBuilder applies a join to a query builder.
//
// Both keys are dbCore.Identifier, and that is a bug fix rather than tidying. The right side of
// a BinaryCondition is a *value* position, so a bare string there is bound — which meant every
// DBJoin-based RBAC filter emitted `INNER JOIN teams ON team_members.team_id = ?` with the
// argument "teams.id", joining on a string constant instead of the column. The join matched
// nothing, so the filter that depended on it restricted the query to nothing or, joined with
// OR, to everything.
func applyJoinToQueryBuilder(builder dbCore.IQueryBuilder, join DBJoin) dbCore.IQueryBuilder {
	condition := &dbCore.BinaryCondition{
		Left:     dbCore.Identifier(join.LeftKey),
		Operator: "=",
		Right:    dbCore.Identifier(join.RightKey),
	}

	switch strings.ToUpper(join.Type) {
	case "INNER":
		return builder.InnerJoin(join.Table, condition)
	case "LEFT":
		return builder.LeftJoin(join.Table, condition)
	case "RIGHT":
		return builder.RightJoin(join.Table, condition)
	case "FULL":
		return builder.FullJoin(join.Table, condition)
	default:
		// Unreachable through GenerateDBFilters, which validates the type; reachable from a
		// hand-built filter, where refusing the join is safer than emitting the query without
		// it and letting the predicate that depended on it match the wrong rows.
		return builder
	}
}

func NewPaginatedCollection[T any](collection []T, total int, offset int, perPage int) *PaginatedCollection[T] {
	return &PaginatedCollection[T]{
		Collection: collection,
		Total:      total,
		Offset:     offset,
		PerPage:    perPage,
	}
}

type PaginatedCollection[T any] struct {
	Collection []T
	Total      int
	Offset     int
	PerPage    int
}
