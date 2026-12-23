package model

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type readableFieldsAccess struct {
	AccessControl
	fields []string
}

func (a readableFieldsAccess) GetReadableFields(context.Context, any) []string { return a.fields }

type filteredUser struct {
	core.Authenticable `json:"-"`
	Username           string
	PasswordHash       string
}

type limitedArticle struct {
	Title  string `json:"title"`
	Draft  string `json:"draft"`
	Secret string `json:"secret"`
}

func (limitedArticle) AllowedFields() []string          { return []string{"Title", "Draft"} }
func (limitedArticle) AllowedProtectedFields() []string { return nil }

// A pointer receiver, whose list is per-instance state.
type statefulArticle struct {
	Title   string `json:"title"`
	Secret  string `json:"secret"`
	allowed []string
}

func (a *statefulArticle) AllowedFields() []string          { return a.allowed }
func (a *statefulArticle) AllowedProtectedFields() []string { return nil }

type plainArticle struct {
	Title  string `json:"title"`
	Secret string `json:"secret"`
}

func TestAFilteredDtoShipsTheDtoAndNeverTheEntity(t *testing.T) {
	user := &filteredUser{Username: "alice", PasswordHash: "hash-of-alice"}
	ctx := context.Background()
	article := limitedArticle{Title: "t", Draft: "d", Secret: "s"}
	// Lower case, as RoleBasedAccessControl returns them. Secret is readable by role but not
	// allowed by the DTO; Draft is the reverse.
	access := readableFieldsAccess{fields: []string{"title", "secret"}}
	want := `{"title":"t","draft":"","secret":""}`

	marshaller := NewFieldFilteringMarshaller(article, access, ctx, user)
	for name, value := range map[string]any{
		"dto":                 NewFieldFilteredDto(article, access, ctx, user),
		"dto pointer":         NewFieldFilteredDto(&article, access, ctx, user),
		"marshaller":          marshaller,
		"marshaller by value": *marshaller,
	} {
		t.Run(name, func(t *testing.T) {
			out, err := json.Marshal(value)
			require.NoError(t, err)
			assert.JSONEq(t, want, string(out))
		})
	}

	t.Run("collection and pagination", func(t *testing.T) {
		out, err := json.Marshal(NewFieldFilteredCollection([]interface{}{article}, access, ctx, user))
		require.NoError(t, err)
		assert.JSONEq(t, "["+want+"]", string(out))

		out, err = json.Marshal(NewFieldFilteredPagination([]interface{}{article}, 1, 1, 10, access, ctx, user))
		require.NoError(t, err)
		assert.NotContains(t, string(out), "alice")
		assert.Contains(t, string(out), `"title":"t"`)
	})

	t.Run("per-instance allowlist", func(t *testing.T) {
		dto := &statefulArticle{Title: "t", Secret: "s", allowed: []string{"title"}}
		out, err := json.Marshal(NewFieldFilteredDto(dto, access, ctx, user))
		require.NoError(t, err)
		assert.JSONEq(t, `{"title":"t","secret":""}`, string(out))
		assert.Equal(t, "s", dto.Secret, "the original is not modified")
	})

	t.Run("no access control", func(t *testing.T) {
		out, err := json.Marshal(NewFieldFilteringMarshaller(article, nil, ctx, user))
		require.NoError(t, err)
		assert.JSONEq(t, `{"title":"t","draft":"d","secret":""}`, string(out))
	})

	t.Run("nothing readable", func(t *testing.T) {
		out, err := json.Marshal(NewFieldFilteredDto(article, readableFieldsAccess{}, ctx, user))
		require.NoError(t, err)
		assert.JSONEq(t, `{"title":"","draft":"","secret":""}`, string(out))
	})

	t.Run("a DTO without an allowlist", func(t *testing.T) {
		out, err := json.Marshal(NewFieldFilteredDto(plainArticle{Title: "t", Secret: "s"},
			readableFieldsAccess{fields: []string{"title"}}, ctx, user))
		require.NoError(t, err)
		assert.JSONEq(t, `{"title":"t","secret":""}`, string(out))
	})
}
