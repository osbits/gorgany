package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbits/gorgany/v2/app/core"
	sqlbuilder "github.com/osbits/gorgany/v2/db/sql/builder"
	postgres "github.com/osbits/gorgany/v2/db/sql/gorm/postgres/v2"
)

type filteredRow struct {
	ID       uint
	Name     string
	Age      int
	Score    float64
	Active   bool
	TenantID int
}

func filterSQL(t *testing.T, filters ...Filter) (string, []any) {
	t.Helper()
	query := sqlbuilder.New(&postgres.PostgresDialect{}).Select("*").From("rows")
	sql, args, err := NewPaginationParams(1, 10, nil, filters).ApplyFiltersToQueryBuilder(query).ToSQL()
	require.NoError(t, err)
	return sql, args
}

// TestAFilterNeverVanishes: a filter whose value or operator could not be used was left out of
// the query, and the query then returned every row. Filter{"tenant_id", "in", []int{1, 2}} was
// one of them.
func TestAFilterNeverVanishes(t *testing.T) {
	for name, test := range map[string]struct {
		filter Filter
		sql    string
		args   []any
	}{
		"string list":        {Filter{"name", "in", "a,b"}, "name IN (?, ?)", []any{"a", "b"}},
		"[]int":              {Filter{"tenant_id", "in", []int{1, 2}}, "tenant_id IN (?, ?)", []any{1, 2}},
		"[]string, not in":   {Filter{"name", "not in", []string{"a,b"}}, "name NOT IN (?)", []any{"a,b"}},
		"[]any":              {Filter{"tenant_id", "in", []any{1}}, "tenant_id IN (?)", []any{1}},
		"one value":          {Filter{"tenant_id", "not in", int64(7)}, "tenant_id NOT IN (?)", []any{int64(7)}},
		"operator's case":    {Filter{"tenant_id", "IN", []int{1}}, "tenant_id IN (?)", []any{1}},
		"empty list":         {Filter{"tenant_id", "in", []int{}}, "(1 = 0)", nil},
		"empty list, not in": {Filter{"tenant_id", "not in", []int{}}, "(1 = 0)", nil},
		"nil":                {Filter{"tenant_id", "in", nil}, "(1 = 0)", nil},
		"unknown operator":   {Filter{"tenant_id", "between", 1}, "(1 = 0)", nil},
		"no operator":        {Filter{"tenant_id", "", 1}, "(1 = 0)", nil},
	} {
		t.Run(name, func(t *testing.T) {
			sql, args := filterSQL(t, test.filter)
			assert.Equal(t, "SELECT * FROM rows WHERE "+test.sql, sql)
			assert.ElementsMatch(t, test.args, args)
		})
	}
}

// TestAListFilterIsParsedForItsColumn: "5,6" was refused for an integer column, and "5" became
// a value that dropped the filter.
func TestAListFilterIsParsedForItsColumn(t *testing.T) {
	for name, test := range map[string]struct {
		field, value string
		args         []any
	}{
		"int":     {"age", "5,6", []any{int64(5), int64(6)}},
		"one int": {"age", "5", []any{int64(5)}},
		"spaces":  {"age", "5, 6", []any{int64(5), int64(6)}},
		"uint":    {"id", "1,2", []any{uint64(1), uint64(2)}},
		"float":   {"score", "1.5,2", []any{1.5, 2.0}},
		"bool":    {"active", "true", []any{true}},
		"string":  {"name", "a,b", []any{"a", "b"}},
	} {
		t.Run(name, func(t *testing.T) {
			filter, err := NewFilter(test.field, "in", test.value, filteredRow{})
			require.NoError(t, err)
			_, args := filterSQL(t, *filter)
			assert.Equal(t, test.args, args)
		})
	}

	for _, value := range []string{"", "5,", "5,x"} {
		_, err := NewFilter("age", "in", value, filteredRow{})
		assert.Error(t, err, value)
	}
	_, err := NewFilter("name", "=", "x", "not a struct")
	assert.Error(t, err, "a filter that cannot be checked against a model is not nil without an error")
}

// TestDomainFiltersFromJSONAreChecked: only the form decoder checked the field. PostgreSQL reads
// users.quote_literal as a function of the whole row, so LIKE on it finds the value of any
// column, the password hash included.
func TestDomainFiltersFromJSONAreChecked(t *testing.T) {
	var filters DomainFilters[filteredRow]
	require.NoError(t, json.Unmarshal([]byte(`[null,
		{"Filter":{"Field":"name","Operator":"=","Value":"a"}},
		{"Filter":{"Field":"users.quote_literal","Operator":"like","Value":"%$2a$%"}}]`), &filters))
	sql, args := filterSQL(t, filters.GetFilters()...)
	assert.Equal(t, "SELECT * FROM rows WHERE name = ? AND (1 = 0)", sql)
	assert.Equal(t, []any{"a"}, args)

	sql, _ = filterSQL(t, DomainFilters[filteredRow]{{}}.GetFilters()...)
	assert.Equal(t, "SELECT * FROM rows WHERE (1 = 0)", sql, "an entry nothing was bound to")
}

// TestDomainFiltersBuiltInCodeAreTrusted: an application may filter on a joined column.
func TestDomainFiltersBuiltInCodeAreTrusted(t *testing.T) {
	filters := DomainFilters[filteredRow]{{Filter: &Filter{Field: "company.name", Operator: "=", Value: "a"}}}
	sql, args := filterSQL(t, filters.GetFilters()...)
	assert.Equal(t, "SELECT * FROM rows WHERE company.name = ?", sql)
	assert.Equal(t, []any{"a"}, args)
}

// TestNewFilterReadsAnOperatorInAnyCase: NOT LIKE became =, the opposite of what was asked.
func TestNewFilterReadsAnOperatorInAnyCase(t *testing.T) {
	for operator, want := range map[string]string{"NOT LIKE": "not like", "Not  In": "not in", " LIKE ": "like", "In": "in"} {
		filter, err := NewFilter("name", operator, "a", filteredRow{})
		require.NoError(t, err)
		assert.Equal(t, want, filter.Operator)
	}
}

// TestPaginationRefusesAQualifiedNameNoRuleMentions is the same hole in the other entry point,
// which has no model to look the field up in.
func TestPaginationRefusesAQualifiedNameNoRuleMentions(t *testing.T) {
	config := NewAccessControlConfig()
	config.AllowGuestAccess = true
	config.AddDomainOperation("filter", OperationConfig{Allowed: true})
	config.AddDomainOperation("sort", OperationConfig{Allowed: true})
	config.AddFieldAccess("company.name", map[string]OperationConfig{"filter": {Allowed: true}, "sort": {Allowed: true}})
	rbac := NewRoleBasedAccessControl(config, nil)

	for field, allowed := range map[string]bool{
		"nickname": true, "company.name": true, "users.quote_literal": false,
	} {
		_, err := NewPaginationParamsWithAccess(1, 10, nil, []Filter{{Field: field, Operator: "=", Value: "x"}}, rbac, context.Background())
		assert.Equal(t, allowed, err == nil, "filter %s: %v", field, err)
		_, err = NewPaginationParamsWithAccess(1, 10, []SortParam{{Field: field}}, nil, rbac, context.Background())
		assert.Equal(t, allowed, err == nil, "sort %s: %v", field, err)
	}
}

func rowFilterSQL(t *testing.T, user core.Authenticable, db *DBRBACConfig) (string, []any, error) {
	t.Helper()
	db.EnableDBLevelRBAC = true
	config := NewAccessControlConfig()
	config.AddDomainOperation("read", OperationConfig{Allowed: true})
	config.DBRBAC = db
	filters, err := rbacFor(config, user, nil).GenerateDBFilters(context.Background(), "read")
	if err != nil {
		return "", nil, err
	}
	query, err := ApplyDBFiltersToQueryBuilder(sqlbuilder.New(&postgres.PostgresDialect{}).Select("*").From("docs"), filters)
	if err != nil {
		return "", nil, err
	}
	return query.ToSQL()
}

// TestAPlaceholderIsExpandedWhereverAValueIs: it was only expanded in a filter's own value.
// Inside a subquery or a list the text {{user_id}} was compared as it stands, so a NOT IN that
// hid a user's blocked rows hid none of them.
type namedID string

func TestAPlaceholderIsExpandedWhereverAValueIs(t *testing.T) {
	user := &DBTestUser{ID: "7", Roles: []string{"user"}}
	custom := func(filter DBFilter) *DBRBACConfig {
		return &DBRBACConfig{CustomFilters: map[string][]DBFilter{"user": {filter}}}
	}
	hidden := func(value any) DBFilter {
		return DBFilter{Field: "id", Subquery: &DBSubquery{Table: "hidden", Select: "doc_id", Operator: "NOT IN",
			Where: []DBFilter{{Field: "user_id", Operator: "=", Value: value}}}}
	}

	placeholder := "{{user_id}}"
	nested := hidden("{{user_id}}")
	twice := DBFilter{Field: "team_id", Subquery: &DBSubquery{Table: "teams", Select: "id", Operator: "IN", Where: []DBFilter{nested}}}
	for name, filter := range map[string]DBFilter{
		"subquery":           nested,
		"subquery, twice":    twice,
		"[]string":           {Field: "owner_id", Operator: "not in", Value: []string{"{{user_id}}"}},
		"[]any":              {Field: "owner_id", Operator: "in", Value: []any{"{{user_id}}"}},
		"array":              {Field: "owner_id", Operator: "not in", Value: [1]string{"{{user_id}}"}},
		"named string":       {Field: "owner_id", Operator: "!=", Value: namedID("{{user_id}}")},
		"named, in a list":   {Field: "owner_id", Operator: "not in", Value: []any{namedID("{{user_id}}")}},
		"pointer":            {Field: "owner_id", Operator: "!=", Value: &placeholder},
		"raw args":           {RawSQL: "owner_id = ?", RawArgs: []any{"{{user_id}}"}},
		"raw args in a list": {RawSQL: "owner_id = ?", RawArgs: []any{[]string{"{{user_id}}"}}},
	} {
		t.Run(name, func(t *testing.T) {
			_, args, err := rowFilterSQL(t, user, custom(filter))
			require.NoError(t, err)
			raw, _ := json.Marshal(args)
			assert.Contains(t, string(raw), `"7"`)
			assert.NotContains(t, string(raw), "{{")
		})
	}
	assert.Equal(t, "{{user_id}}", nested.Subquery.Where[0].Value, "the configuration is shared, and stays as it is")

	for name, filter := range map[string]DBFilter{
		"subquery": hidden("{{user_shoe_size}}"),
		"list":     {Field: "owner_id", Operator: "not in", Value: []string{"{{user_shoe_size}}"}},
		"json":     {Field: "owner_id", Operator: "!=", Value: json.RawMessage(`"{{user_id}}"`)},
		"struct":   {Field: "owner_id", Operator: "!=", Value: sql.NullString{String: "{{user_id}}", Valid: true}},
	} {
		_, _, err := rowFilterSQL(t, user, custom(filter))
		assert.Error(t, err, "%s: a placeholder that cannot be expanded is refused", name)
	}

	passThrough := custom(DBFilter{Processor: "same"})
	passThrough.CustomFilterProcessors = map[string]CustomFilterProcessor{
		"same": func(context.Context, core.Authenticable, DBFilter) ([]DBFilter, error) {
			return []DBFilter{nested}, nil
		},
	}
	_, args, err := rowFilterSQL(t, user, passThrough)
	require.NoError(t, err)
	assert.Equal(t, []any{"7"}, args, "a filter a processor hands back")
}

// TestAProcessorWithNoFiltersGrantsNothing: a manager of no team got every team's rows, because
// a role exempt from ownership with no filters left was taken to have full access.
func TestAProcessorWithNoFiltersGrantsNothing(t *testing.T) {
	manager := &DBTestUser{ID: "7", Roles: []string{"manager"}}
	config := func(custom map[string][]DBFilter) *DBRBACConfig {
		return &DBRBACConfig{
			OwnershipField: "owner_id", SkipOwnershipForRoles: []string{"manager"}, CustomFilters: custom,
			CustomFilterProcessors: map[string]CustomFilterProcessor{
				"team": func(context.Context, core.Authenticable, DBFilter) ([]DBFilter, error) { return nil, nil },
			},
		}
	}

	sql, _, err := rowFilterSQL(t, manager, config(map[string][]DBFilter{"manager": {{Processor: "team"}}}))
	require.NoError(t, err)
	assert.Contains(t, sql, "1 = 0")

	sql, _, err = rowFilterSQL(t, manager, config(nil))
	require.NoError(t, err)
	assert.Contains(t, sql, "1 = 1", "a role with no filters configured is still exempt")

	admin := &DBTestUser{ID: "1", Roles: []string{"admin", "manager"}}
	both := config(map[string][]DBFilter{"manager": {{Processor: "team"}}})
	both.SkipOwnershipForRoles = []string{"admin"}
	sql, _, err = rowFilterSQL(t, admin, both)
	require.NoError(t, err)
	assert.Contains(t, sql, "1 = 1", "a second role takes nothing away from an administrator")
}

type ownedPhone struct {
	Id    string
	Phone string
}

func (d ownedPhone) GetOwnerId() string { return d.Id }

// selfOwned is a user model that says who owns it, as a profile's does.
type selfOwned struct{ *DBTestUser }

func (u selfOwned) GetOwnerId() string { return u.GetId() }

// TestAnOwnerRuleIsDecidedForEachItem: a list asked whether the caller owns the caller, and so
// showed the fields only an owner may read on every row.
func TestAnOwnerRuleIsDecidedForEachItem(t *testing.T) {
	ctx := context.Background()
	user := selfOwned{&DBTestUser{ID: "7", Roles: []string{"user"}}}
	config := NewAccessControlConfig()
	config.OwnershipField = "id"
	config.AddDomainOperation("read", OperationConfig{Allowed: true})
	config.AddFieldAccess("id", map[string]OperationConfig{"read": {Allowed: true}})
	config.AddFieldAccess("phone", map[string]OperationConfig{"read": {Allowed: true}, "owner": {Allowed: true}})
	rbac := rbacFor(config, user, nil)
	builder := NewFieldFilteringBuilder(rbac, ctx, user)

	items := []any{ownedPhone{"7", "mine"}, &ownedPhone{"8", "SECRET"}, struct{ Id, Phone string }{"9", "SECRET"}}
	const want = `[{"Id":"7","Phone":"mine"},{"Id":"8","Phone":""},{"Id":"9","Phone":""}]`

	raw, err := json.Marshal(builder.FilterCollection(items))
	require.NoError(t, err)
	assert.JSONEq(t, want, string(raw))
	raw, err = json.Marshal(builder.FilterPagination(items, 3, 1, 10))
	require.NoError(t, err)
	assert.Contains(t, string(raw), want)

	raw, err = json.Marshal(builder.FilterDto(ownedPhone{"7", "mine"}))
	require.NoError(t, err)
	assert.Contains(t, string(raw), "mine", "one DTO is still decided by the entity passed with it")

	assert.Equal(t, []string{"id"}, rbac.GetReadableFieldsForCollection(ctx, user),
		"one list for every row cannot name a field that depends on the row")
	assert.Equal(t, []string{"id"}, rbac.GetInheritedFieldPermissions(ctx, "read"))
}

// TestASortIsCheckedAgainstTheModel: NewSortParam takes any name, and PostgreSQL reads the name of
// the table as the whole row.
func TestASortIsCheckedAgainstTheModel(t *testing.T) {
	config := NewAccessControlConfig()
	config.AllowGuestAccess = true
	config.AddDomainOperation("sort", OperationConfig{Allowed: true})
	config.AddFieldAccess("Score", map[string]OperationConfig{"sort": {Deny: true}})
	rbac := NewRoleBasedAccessControl(config, nil)

	for name, column := range map[string]string{"TenantID": "tenant_id", "tenant_id": "tenant_id", "Name": "name"} {
		sort, err := NewSortParamWithAccess(name, "desc", &filteredRow{}, rbac, context.Background())
		require.NoError(t, err, name)
		assert.Equal(t, SortParam{Field: column, Order: "desc"}, sort)
	}
	for _, name := range []string{"", "filtered_rows", "nope", "company.name", "Score", "score"} {
		_, err := NewSortParamWithAccess(name, "asc", &filteredRow{}, rbac, context.Background())
		assert.Error(t, err, name)
	}
	_, err := NewSortParamWithAccess("name", "asc", 5, nil, context.Background())
	assert.Error(t, err, "not a model")

	_, err = NewFilter("score", ">", "NaN", &filteredRow{})
	assert.Error(t, err)
}
