package model

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type accountRow struct {
	ID           uint
	Nickname     string
	PasswordHash string
	NationalID   string `gorm:"column:nid"`
}

// A field has a Go name and a column, and a request may use either. A rule written for one
// was missed under the other, and the field fell back to domain-level access.
func TestAFieldRuleHoldsForEverySpellingOfTheField(t *testing.T) {
	ctx := context.Background()
	open := map[string]OperationConfig{"read": {Allowed: true}, "filter": {Allowed: true}, "sort": {Allowed: true}}

	for _, key := range []string{"PasswordHash", "password_hash", "passwordhash"} {
		t.Run(key, func(t *testing.T) {
			config := NewAccessControlConfig()
			config.AllowGuestAccess = true
			config.DomainOperations = open
			config.FieldAccess[key] = FieldAccessConfig{Operations: map[string]OperationConfig{}}
			rbac := NewRoleBasedAccessControl(config, nil)

			for _, field := range []string{"PasswordHash", "password_hash", "PASSWORD_HASH", "users.password_hash", `"password_hash"`} {
				assert.Error(t, rbac.ValidateFieldAccess(ctx, field, "read"), field)
				assert.Error(t, rbac.ValidateSortAccess(ctx, field), field)

				_, err := NewPaginationParamsWithAccess(1, 10, nil,
					[]Filter{{Field: field, Operator: "like", Value: "$2a$%"}}, rbac, ctx)
				assert.Error(t, err, field)
				_, err = NewFilterWithAccess(field, "like", "$2a$%", accountRow{}, rbac, ctx)
				assert.Error(t, err, field)
			}

			_, err := NewFilterWithAccess("nickname", "=", "a", accountRow{}, rbac, ctx)
			assert.NoError(t, err, "a field with no rule still uses the domain rule")
		})
	}

	// No spelling rule connects NationalID and nid; only the schema does.
	for _, key := range []string{"NationalID", "nid"} {
		t.Run("column tag, rule on "+key, func(t *testing.T) {
			config := NewAccessControlConfig()
			config.AllowGuestAccess = true
			config.DomainOperations = open
			config.AddFieldAccess(key, map[string]OperationConfig{"filter": {Allowed: false}})
			rbac := NewRoleBasedAccessControl(config, nil)
			for _, field := range []string{"NationalID", "nid"} {
				_, err := NewFilterWithAccess(field, "=", "1", accountRow{}, rbac, ctx)
				assert.Error(t, err, field)
			}

			// An allowing rule is found the same way when the domain allows nothing.
			config.DomainOperations = nil
			config.AddFieldAccess(key, map[string]OperationConfig{"filter": {Allowed: true}})
			for _, field := range []string{"NationalID", "nid"} {
				_, err := NewFilterWithAccess(field, "=", "1", accountRow{}, rbac, ctx)
				assert.NoError(t, err, field)
			}
		})
	}
}

// Roles that had nothing in common read as no roles required, which gave the field to everyone.
func TestInheritedPermissionsNeedTheFieldsRole(t *testing.T) {
	fields := func(domainRoles []string, userRoles ...string) []string {
		config := NewAccessControlConfig()
		config.DomainOperations["read"] = OperationConfig{Allowed: true, RequiredRoles: domainRoles}
		config.AddFieldAccess("salary", map[string]OperationConfig{"read": {Allowed: true, RequiredRoles: []string{"admin"}}})
		config.AddFieldAccess("name", map[string]OperationConfig{"read": {Allowed: true}})
		config.AllowGuestAccess = true
		rbac := NewRoleBasedAccessControl(config, nil)
		return rbac.inheritedFieldPermissions(&UserContextCache{user: &filteredUser{}, roles: userRoles, state: identityAuthenticated}, "read")
	}

	require.ElementsMatch(t, []string{"name"}, fields(nil, "user"))
	require.ElementsMatch(t, []string{"name", "salary"}, fields(nil, "admin"), "no domain roles: the field's own decide")
	require.Empty(t, fields([]string{"editor"}, "user"))
	require.ElementsMatch(t, []string{"name"}, fields([]string{"editor"}, "editor"))
	require.ElementsMatch(t, []string{"name", "salary"}, fields([]string{"editor", "admin"}, "admin"))
}
