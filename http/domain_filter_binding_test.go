package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbits/gorgany/v2/model"
)

type searchedRow struct {
	ID   uint
	Name string
	Age  int
}

type searchRows struct {
	Filters model.DomainFilters[searchedRow] `json:"filters" scheme:"filters"`
}

// TestAJSONBodyCannotFilterOnAnythingButAColumn: DomainFilters promises filters checked against
// the model, and the JSON binder filled the struct in without asking it.
func TestAJSONBodyCannotFilterOnAnythingButAColumn(t *testing.T) {
	parse := func(body string) (searchRows, error) {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"filters":[`+body+`]}`))
		req.Header.Set("Content-Type", "application/json")
		message, _ := newTestMessage(t, req)
		var dest searchRows
		err := (&JsonParser{message: message}).Parse(&dest)
		return dest, err
	}

	for body, want := range map[string]model.Filter{
		`{"field":"name","operator":"like","value":"a%"}`:            {Field: "name", Operator: "like", Value: "a%"},
		`{"filter":{"field":"name","operator":"=","value":"a"}}`:     {Field: "name", Operator: "=", Value: "a"},
		`{"Filter":{"Field":"age","Operator":"in","Value":[5,"6"]}}`: {Field: "age", Operator: "in", Value: []any{int64(5), int64(6)}},
		`{"field":"name","operator":"in","value":["a,b","c"]}`:       {Field: "name", Operator: "in", Value: []any{"a,b", "c"}},
		`{"field":"age","operator":">","value":12000000}`:            {Field: "age", Operator: ">", Value: int64(12000000)},
		`{"field":"name","operator":"=","value":null}`:               {Field: "name", Operator: "=", Value: nil},
	} {
		dest, err := parse(body)
		require.NoError(t, err, body)
		assert.Equal(t, []model.Filter{want}, dest.Filters.GetFilters(), body)
	}

	for _, body := range []string{
		`{"filter":{"field":"users.quote_literal","operator":"like","value":"%$2a$%"}}`,
		`{"field":"users.quote_literal","operator":"like","value":"%$2a$%"}`,
		`{"field":"nosuch","operator":"in","value":5}`,
		`{"field":"age","operator":"=","value":"x"}`,
		`{"field":"age","operator":"=","value":{"a":1}}`,
		`{}`,
	} {
		_, err := parse(body)
		assert.Error(t, err, body)
	}

	dest, err := parse(`null`)
	require.NoError(t, err)
	assert.Empty(t, dest.Filters.GetFilters())
}
