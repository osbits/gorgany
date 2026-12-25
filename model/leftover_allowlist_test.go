package model

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	dbfield "github.com/osbits/gorgany/v2/db/field"
	err2 "github.com/osbits/gorgany/v2/err"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type nullOrders struct {
	Order   dbfield.NullField[orderWithStatus]  `json:"order"`
	Pointer dbfield.NullField[*limitedArticle]  `json:"pointer"`
	Missing dbfield.NullField[orderWithStatus]  `json:"missing"`
	Plain   dbfield.NullField[[]map[string]int] `json:"plain"`
}

// TestADtoInANullFieldKeepsToItsList: NullField marshals itself, which ended the search for DTOs
// there, so the fields a DTO hides were written.
func TestADtoInANullFieldKeepsToItsList(t *testing.T) {
	order := orderWithStatus{"1", "paid", "private"}
	article := &limitedArticle{Title: "t", Draft: "d", Secret: "s"}
	plain := []map[string]int{{"a": 1}}
	orders := nullOrders{Order: dbfield.NewNullField(&order), Pointer: dbfield.NewNullField(&article), Plain: dbfield.NewNullField(&plain)}
	const want = `{"order":{"id":"1","note":""},"pointer":{"title":"t","draft":"d","secret":""},"missing":null,"plain":[{"a":1}]}`

	assert.JSONEq(t, want, bodyWritten(t, orders))
	assert.JSONEq(t, `{"items":`+want+`}`, bodyWritten(t, anyField{orders}))
	assert.JSONEq(t, `{"id":"1","note":""}`, bodyWritten(t, orders.Order), "as the body itself")
	assert.Equal(t, "s", article.Secret, "the application's value is untouched")
}

// TestAFieldTheCallerMayNotReadIsLeftOutWhenItsZeroValueCannotBeWritten: a status hidden by the
// access control failed the whole response.
func TestAFieldTheCallerMayNotReadIsLeftOutWhenItsZeroValueCannotBeWritten(t *testing.T) {
	type Tracking struct {
		State strictStatus `json:"state"`
		Code  string       `json:"code"`
	}
	type parcel struct {
		Tracking
		ID     string          `json:"id"`
		Status strictStatus    `json:"status"`
		Note   string          `json:"note"`
		Order  orderWithStatus `json:"order"`
	}
	sent := parcel{Tracking{"moving", "c"}, "1", "paid", "private", orderWithStatus{"2", "paid", "private"}}

	for want, readable := range map[string][]string{
		`{"code":"","id":"1","note":"","order":{"id":"2","note":""}}`:                                  {"id", "order"},
		`{"state":"moving","code":"c","id":"","status":"paid","note":"","order":{"id":"2","note":""}}`: {"tracking", "status", "order"},
		`{"code":"","id":"","note":""}`:                                                                nil,
	} {
		raw, err := json.Marshal(NewFieldFilteredDto(&sent, readableFieldsAccess{fields: readable}, context.Background(), nil))
		require.NoError(t, err)
		assert.JSONEq(t, want, string(raw))
	}
}

// TestNewFilterRefusesAnUnknownOperator: it was read as =, so <> found the opposite.
func TestNewFilterRefusesAnUnknownOperator(t *testing.T) {
	for _, operator := range []string{"<>", "ilike", "between", "= 1 or 1"} {
		_, err := NewFilter("name", operator, "a", filteredRow{})
		var invalid err2.ValidationError
		require.True(t, errors.As(err, &invalid), operator)
		assert.Equal(t, "filter.name", invalid.Field)
	}
	for _, operator := range []string{"", "=", "==", "eq", "EQ"} {
		filter, err := NewFilter("name", operator, "a", filteredRow{})
		require.NoError(t, err, operator)
		assert.Equal(t, "=", filter.Operator)
	}
}
