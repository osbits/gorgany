package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbits/gorgany/v2/db/orm"
)

// boundNote embeds the base entity as the guides show it, with no tag.
type boundNote struct {
	orm.BaseEntity
	ID    int64  `json:"id" scheme:"id"`
	Title string `json:"title" scheme:"title"`
}

// boundLegacyNote names the field, which is what the old code generator wrote.
type boundLegacyNote struct {
	Meta  orm.EntityMeta `gorm:"-"`
	Title string         `json:"title" scheme:"title"`
}

func (n *boundLegacyNote) GetMeta() *orm.EntityMeta     { return &n.Meta }
func (n *boundLegacyNote) SetMeta(meta *orm.EntityMeta) { n.Meta = *meta }

// TestARequestCannotSetEntityMeta: EntityMeta.TableName is written into the SQL as the table
// name and IsLoaded decides between INSERT and UPDATE, and neither carried a tag that kept a
// request away from it. A handler that took an entity as its argument let the client choose
// the statement.
func TestARequestCannotSetEntityMeta(t *testing.T) {
	const table = "users (title, role) VALUES (?, 'admin') RETURNING id --"

	bodies := map[string]string{
		"meta":       `{"title":"x","meta":{"tableName":"` + table + `","isLoaded":true}}`,
		"Meta":       `{"title":"x","Meta":{"TableName":"` + table + `","IsLoaded":true}}`,
		"BaseEntity": `{"title":"x","BaseEntity":{"Meta":{"TableName":"` + table + `","IsLoaded":true}}}`,
		"baseEntity": `{"title":"x","baseEntity":{"meta":{"tableName":"` + table + `","isLoaded":true}}}`,
	}
	assertUntouched := func(t *testing.T, title string, meta *orm.EntityMeta) {
		t.Helper()
		assert.Equal(t, "x", title, "the entity's own field is still bound")
		assert.Empty(t, meta.TableName)
		assert.False(t, meta.IsLoaded)
	}

	for name, body := range bodies {
		t.Run("json/"+name, func(t *testing.T) {
			parse := func(dest any) {
				req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				message, _ := newTestMessage(t, req)
				require.NoError(t, (&JsonParser{message: message}).Parse(dest))
			}
			var note boundNote
			parse(&note)
			assertUntouched(t, note.Title, note.GetMeta())
			var legacy boundLegacyNote
			parse(&legacy)
			assertUntouched(t, legacy.Title, legacy.GetMeta())
		})

		t.Run("encoding-json/"+name, func(t *testing.T) {
			var note boundNote
			require.NoError(t, json.Unmarshal([]byte(body), &note))
			assertUntouched(t, note.Title, note.GetMeta())
			var legacy boundLegacyNote
			require.NoError(t, json.Unmarshal([]byte(body), &legacy))
			assertUntouched(t, legacy.Title, legacy.GetMeta())
		})
	}

	for _, key := range []string{"meta[tableName]", "Meta[TableName]", "meta.tableName"} {
		query := url.Values{"title": {"x"}, key: {table}}
		t.Run("query/"+key, func(t *testing.T) {
			parse := func(dest any) {
				message, _ := newTestMessage(t, httptest.NewRequest(http.MethodGet, "/?"+query.Encode(), nil))
				require.NoError(t, (&QueryParser{message: message}).Parse(dest))
			}
			var note boundNote
			parse(&note)
			assertUntouched(t, note.Title, note.GetMeta())
			var legacy boundLegacyNote
			parse(&legacy)
			assertUntouched(t, legacy.Title, legacy.GetMeta())
		})
	}
}

// TestEntityMetaStaysOutOfJSON: marshalling an entity wrote its bookkeeping out with it, the
// last statement and its arguments included.
func TestEntityMetaStaysOutOfJSON(t *testing.T) {
	note := boundNote{ID: 1, Title: "x"}
	note.GetMeta().LastQuery = "SELECT * FROM notes WHERE owner = ?"
	note.GetMeta().LastArgs = []any{"secret"}
	body, err := json.Marshal(&note)
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":1,"title":"x"}`, string(body))

	legacy := boundLegacyNote{Title: "x", Meta: *note.GetMeta()}
	body, err = json.Marshal(&legacy)
	require.NoError(t, err)
	assert.JSONEq(t, `{"Meta":{},"title":"x"}`, string(body))
}
