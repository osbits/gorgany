package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A plain embedded struct's fields are promoted into the outer DTO, so the outer DTO's
// AllowedFields governs them. They used to be built with an implicit ["*"], so a public
// DTO that embedded its entity shipped every column of it.

type AllowlistAudit struct {
	CreatedBy string `json:"created_by"`
	TenantID  int    `json:"tenant_id"`
}

type AllowlistUser struct {
	ID           int    `json:"id"`
	Email        string `json:"email"`
	PasswordHash string `json:"password_hash"`
	Role         string `json:"role"`
	AllowlistAudit
}

func sampleAllowlistUser() AllowlistUser {
	return AllowlistUser{
		ID: 1, Email: "a@x", PasswordHash: "$2a$10$hash", Role: "admin",
		AllowlistAudit: AllowlistAudit{CreatedBy: "root", TenantID: 9},
	}
}

type publicUserDto struct {
	AllowlistUser
	Nickname string `json:"nickname"`
}

func (publicUserDto) AllowedProtectedFields() []string { return nil }
func (publicUserDto) AllowedFields() []string          { return []string{"ID", "Nickname"} }

func TestAllowedFieldsFiltersPromotedFields(t *testing.T) {
	body := marshalBody(t, publicUserDto{AllowlistUser: sampleAllowlistUser(), Nickname: "ann"})

	assert.Equal(t, map[string]any{"id": float64(1), "nickname": "ann"}, body,
		"only the fields AllowedFields names may leave, promoted or not")
}

type publicUserPtrDto struct {
	*AllowlistUser
	Nickname string `json:"nickname"`
}

func (publicUserPtrDto) AllowedProtectedFields() []string { return nil }
func (publicUserPtrDto) AllowedFields() []string          { return []string{"Nickname", "CreatedBy"} }

func TestAllowedFieldsFiltersFieldsPromotedThroughAPointerAndTwoLevels(t *testing.T) {
	user := sampleAllowlistUser()
	body := marshalBody(t, publicUserPtrDto{AllowlistUser: &user, Nickname: "ann"})

	assert.Equal(t, map[string]any{"nickname": "ann", "created_by": "root"}, body)
}

type userEmbedNamedDto struct {
	AllowlistUser
	Nickname string `json:"nickname"`
}

func (userEmbedNamedDto) AllowedProtectedFields() []string { return nil }
func (userEmbedNamedDto) AllowedFields() []string {
	return []string{"allowlistuser", "Nickname"}
}

// Naming the embed itself admits all of its fields — the meaning it had when an allowed
// embed was emitted whole, before embeds were inlined.
func TestNamingTheEmbedAdmitsItsFields(t *testing.T) {
	body := marshalBody(t, userEmbedNamedDto{AllowlistUser: sampleAllowlistUser(), Nickname: "ann"})

	for _, key := range []string{"id", "email", "password_hash", "role", "created_by", "tenant_id", "nickname"} {
		assert.Contains(t, body, key)
	}
}

type unrestrictedUserDto struct {
	AllowlistUser
	Nickname string `json:"nickname"`
}

// Without AllowedFields nothing changes: every promoted field is inlined, as encoding/json
// does.
func TestUnrestrictedDtoStillInlinesEverything(t *testing.T) {
	payload := unrestrictedUserDto{AllowlistUser: sampleAllowlistUser(), Nickname: "ann"}

	assert.Equal(t, referenceJSON(t, payload), marshalBody(t, payload))
}
