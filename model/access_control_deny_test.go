package model

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestDenyWinsOverAllowed: OperationConfig documents Deny as overriding Allowed, and only
// CanAccessEntity and the owner rules looked at it.
func TestDenyWinsOverAllowed(t *testing.T) {
	ctx := context.Background()
	deny := OperationConfig{Allowed: true, Deny: true}

	config := NewAccessControlConfig()
	config.AllowGuestAccess = true
	for _, operation := range []string{"read", "filter", "sort"} {
		config.AddDomainOperation(operation, deny)
	}
	config.AddFieldAccess("salary", map[string]OperationConfig{"read": deny, "filter": deny, "sort": deny})
	rbac := NewRoleBasedAccessControl(config, nil)

	assert.False(t, rbac.CanAccessEntity(ctx, nil, "read"))
	assert.False(t, rbac.CanAccessEntityType(ctx, "read"))
	assert.Empty(t, rbac.GetReadableFields(ctx, nil))
	assert.Empty(t, rbac.GetReadableFieldsForCollection(ctx, nil))
	assert.Empty(t, rbac.GetInheritedFieldPermissions(ctx, "read"))
	for _, field := range []string{"salary", "other"} {
		assert.False(t, rbac.CanReadField(ctx, field, nil), field)
		assert.Error(t, rbac.ValidateFieldAccess(ctx, field, "read"), field)
		assert.Error(t, rbac.ValidateFilterAccess(ctx, field, "="), field)
		assert.Error(t, rbac.ValidateSortAccess(ctx, field), field)
	}
}
