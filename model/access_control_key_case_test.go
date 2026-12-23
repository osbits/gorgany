package model

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A rule whose key was not written in lower case used to be missed, and the field fell back to
// domain-level access: here, readable by everyone.
func TestAFieldRuleAppliesWhateverTheCaseOfItsKey(t *testing.T) {
	for _, key := range []string{"email", "Email", "EMAIL"} {
		t.Run(key, func(t *testing.T) {
			config := NewAccessControlConfig()
			require.NoError(t, json.Unmarshal([]byte(`{
				"field_access": {"`+key+`": {"operations": {"read": {"allowed": false}, "filter": {"allowed": false}, "sort": {"allowed": false}}}},
				"domain_operations": {"read": {"allowed": true}, "filter": {"allowed": true}, "sort": {"allowed": true}}
			}`), config))
			config.AllowGuestAccess = true
			rbac := NewRoleBasedAccessControl(config, nil)
			ctx := context.Background()

			require.NoError(t, rbac.ValidateFieldAccess(ctx, "name", "read"), "a field with no rule uses the domain rule")
			for _, field := range []string{"email", "Email"} {
				for _, operation := range []string{"read", "filter", "sort"} {
					assert.Error(t, rbac.ValidateFieldAccess(ctx, field, operation), "%s %s", operation, field)
				}
			}
			assert.Empty(t, rbac.GetReadableFields(ctx, struct{}{}))
			assert.Empty(t, rbac.GetReadableFieldsForCollection(ctx, struct{}{}))
		})
	}
}

func TestTheLowerCaseSpellingOfAFieldRuleWins(t *testing.T) {
	denied := FieldAccessConfig{Operations: map[string]OperationConfig{"read": {}}}
	allowed := FieldAccessConfig{Operations: map[string]OperationConfig{"read": {Allowed: true}}}

	for i := 0; i < 50; i++ {
		config := &AccessControlConfig{FieldAccess: map[string]FieldAccessConfig{"email": denied, "Email": allowed}}
		rule, ok := config.fieldAccess("EMAIL")
		require.True(t, ok)
		require.Equal(t, denied, rule)

		config = &AccessControlConfig{FieldAccess: map[string]FieldAccessConfig{"Email": denied, "eMail": allowed}}
		rule, ok = config.fieldAccess("email")
		require.True(t, ok)
		require.Equal(t, denied, rule, "first in byte order, not in map order")
	}
}
