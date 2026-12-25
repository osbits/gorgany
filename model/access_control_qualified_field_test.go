package model

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

type contactRow struct {
	ID    uint
	Email string
}

func (contactRow) TableName() string { return "users" }

// TestARuleOnOneTableDoesNotGrantAnothers: v2.8.0 compared field names without their table, so
// a rule that let everybody filter by company.email also let them filter by users.email, past
// the domain rule and past an explicit refusal.
func TestARuleOnOneTableDoesNotGrantAnothers(t *testing.T) {
	ctx := context.Background()
	operations := []string{"read", "filter", "sort"}
	all := func(rule OperationConfig) map[string]OperationConfig {
		set := map[string]OperationConfig{}
		for _, operation := range operations {
			set[operation] = rule
		}
		return set
	}
	allow, refuse := all(OperationConfig{Allowed: true}), all(OperationConfig{})
	adminOnly := all(OperationConfig{Allowed: true, RequiredRoles: []string{"admin"}})

	for _, tc := range []struct {
		name   string
		domain map[string]OperationConfig
		rules  map[string]map[string]OperationConfig
		field  string
		want   bool
		// onRow is the answer when the entity, and so the table, is known.
		onRow bool
	}{
		{"another table's grant, qualified", adminOnly, map[string]map[string]OperationConfig{"company.email": allow}, "users.email", false, false},
		{"another table's grant, bare", adminOnly, map[string]map[string]OperationConfig{"company.email": allow}, "email", false, false},
		{"another table's grant over a refusal", adminOnly, map[string]map[string]OperationConfig{"company.email": allow, "users.email": refuse}, "email", false, false},
		{"another table's grant over a refusal, open domain", allow, map[string]map[string]OperationConfig{"company.email": allow, "users.email": refuse}, "email", false, false},
		{"a bare grant does not reach a qualified name", adminOnly, map[string]map[string]OperationConfig{"email": allow}, "company.email", false, true},
		{"a bare grant holds for the bare name", adminOnly, map[string]map[string]OperationConfig{"email": allow}, "Email", true, true},
		{"a qualified grant holds for that name", adminOnly, map[string]map[string]OperationConfig{"Users.Email": allow}, `"users"."email"`, true, true},
		{"the entity's own rule beats another table's refusal", allow, map[string]map[string]OperationConfig{"company.email": refuse, "users.email": allow}, "email", false, true},
		// An alias is a table name the configuration has never heard of.
		{"a refusal holds under an alias", allow, map[string]map[string]OperationConfig{"users.email": refuse}, "u.email", false, false},
		{"a refusal holds for the bare name", allow, map[string]map[string]OperationConfig{"users.email": refuse}, "email", false, false},
		{"a bare refusal holds for a qualified name", allow, map[string]map[string]OperationConfig{"email": refuse}, "users.email", false, false},
		{"everything allows", allow, map[string]map[string]OperationConfig{"company.email": allow}, "users.email", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := NewAccessControlConfig()
			config.AllowGuestAccess = true
			config.DomainOperations = tc.domain
			for key, rule := range tc.rules {
				config.FieldAccess[key] = FieldAccessConfig{Operations: rule}
			}
			rbac := NewRoleBasedAccessControl(config, nil)

			for _, operation := range operations {
				assert.Equal(t, tc.want, rbac.ValidateFieldAccess(ctx, tc.field, operation) == nil, operation)
			}
			assert.Equal(t, tc.want, rbac.ValidateFilterAccess(ctx, tc.field, "=") == nil, "ValidateFilterAccess")
			assert.Equal(t, tc.want, rbac.ValidateSortAccess(ctx, tc.field) == nil, "ValidateSortAccess")
			assert.Equal(t, tc.want, rbac.CanReadField(ctx, tc.field, contactRow{}), "CanReadField")

			_, err := NewFilterWithAccess("email", "=", "a@example.com", contactRow{}, rbac, ctx)
			assert.Equal(t, tc.onRow, err == nil, "NewFilterWithAccess: %v", err)
		})
	}
}
