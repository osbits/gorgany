package model

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbits/gorgany/v2/app/core"
)

func bodyWritten(t *testing.T, body any) string {
	t.Helper()
	raw, err := json.Marshal(&ApiReturnObject{HttpStatus: core.SuccessHttpStatus, Body: body})
	require.NoError(t, err)
	var written struct {
		Body json.RawMessage `json:"body"`
	}
	require.NoError(t, json.Unmarshal(raw, &written))
	return string(written.Body)
}

type EmbeddedAuthor struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Secret string `json:"secret"`
}

func (*EmbeddedAuthor) AllowedFields() []string          { return []string{"ID", "Name"} }
func (*EmbeddedAuthor) AllowedProtectedFields() []string { return nil }

type EmbeddedMoney struct{ Cents int }

func (*EmbeddedMoney) AllowedFields() []string          { return []string{"*"} }
func (*EmbeddedMoney) AllowedProtectedFields() []string { return nil }
func (m *EmbeddedMoney) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]int{"cents": m.Cents})
}

// Two embeds with a MarshalJSON, so that neither is promoted to the struct holding them.
type EmbeddedFee struct{ Cents int }

func (f *EmbeddedFee) MarshalJSON() ([]byte, error) { return json.Marshal(f.Cents) }

type taggedEmbeds struct {
	ID             string `json:"id"`
	EmbeddedAuthor `json:"author"`
	EmbeddedMoney  `json:"total"`
	EmbeddedFee    `json:"fee"`
}

func (taggedEmbeds) AllowedFields() []string          { return []string{"*"} }
func (taggedEmbeds) AllowedProtectedFields() []string { return nil }

type taggedEmbedLeftOut struct {
	EmbeddedAuthor `json:"author"`
	ID             string
	Note           string
}

func (taggedEmbedLeftOut) AllowedFields() []string          { return []string{"ID"} }
func (taggedEmbedLeftOut) AllowedProtectedFields() []string { return nil }

// TestAnEmbedWithAJSONNameIsAField: encoding/json writes an embed whose tag names it under that
// name. One with a list on its pointer was inlined instead, so the key was lost, and the
// author's id with it.
func TestAnEmbedWithAJSONNameIsAField(t *testing.T) {
	post := taggedEmbeds{"p1", EmbeddedAuthor{"a1", "Ann", "SECRET"}, EmbeddedMoney{100}, EmbeddedFee{5}}
	assert.JSONEq(t, `{"id":"p1","author":{"id":"a1","name":"Ann"},"total":{"cents":100},"fee":5}`, bodyWritten(t, post))

	hidden := taggedEmbedLeftOut{EmbeddedAuthor{"a1", "Ann", "SECRET"}, "1", "private"}
	assert.JSONEq(t, `{"ID":"1"}`, bodyWritten(t, hidden))
	assert.NotContains(t, bodyWritten(t, anyField{hidden}), "a1", "the list does not name the author")
}

// strictStatus is an enum that refuses to write a value it does not know, "" included.
type strictStatus string

func (s strictStatus) MarshalText() ([]byte, error) {
	if s == "" {
		return nil, errors.New("invalid status")
	}
	return []byte(s), nil
}

type orderWithStatus struct {
	ID     string       `json:"id"`
	Status strictStatus `json:"status"`
	Note   string       `json:"note"`
}

func (orderWithStatus) AllowedFields() []string          { return []string{"ID"} }
func (orderWithStatus) AllowedProtectedFields() []string { return nil }

// TestAHiddenFieldWithoutAZeroValueIsLeftOut: a hidden field is written as its zero value where
// the DTO sits in an any. An enum may refuse to write that, which failed the whole response.
func TestAHiddenFieldWithoutAZeroValueIsLeftOut(t *testing.T) {
	order := orderWithStatus{"1", "paid", "private"}
	for want, body := range map[string]any{
		`{"items":{"id":"1"}}`:       anyField{&order},
		`{"items":[{"id":"1"}]}`:     anyField{[]orderWithStatus{order}},
		`{"items":{"a":{"id":"1"}}}`: anyField{map[string]*orderWithStatus{"a": &order}},
		`{"Order":{"id":"1"},"N":1}`: struct {
			Order *orderWithStatus
			N     int
		}{&order, 1},
		`{"Orders":[{"id":"1"}]}`:        struct{ Orders [1]orderWithStatus }{[1]orderWithStatus{order}},
		`{"items":{"Order":{"id":"1"}}}`: anyField{struct{ Order orderWithStatus }{order}},
	} {
		assert.JSONEq(t, want, bodyWritten(t, body))
	}
	raw, err := json.Marshal(&ApiReturnObject{Errors: []any{order, "text", nil}})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"errors":[{"id":"1"},"text",null]`)
	assert.Equal(t, orderWithStatus{"1", "paid", "private"}, order, "the application's value is untouched")
}

type chainNode struct {
	Value int
	Next  *chainNode
}

// TestALongChainIsNotACycle: a depth limit stood in for looking for a cycle, and refused a list
// of 500 that encoding/json writes.
func TestALongChainIsNotACycle(t *testing.T) {
	var head *chainNode
	for i := 0; i < 5000; i++ {
		head = &chainNode{Value: i, Next: head}
	}
	want, err := json.Marshal(head)
	require.NoError(t, err)
	assert.JSONEq(t, `{"items":`+string(want)+`}`, bodyWritten(t, anyField{head}))

	loop := &chainNode{}
	loop.Next = &chainNode{Next: loop}
	list := []any{nil}
	list[0] = list
	self := map[string]any{}
	self["self"] = self
	for name, body := range map[string]any{"pointer": loop, "any": anyField{loop}, "slice": list, "map": self} {
		_, err = json.Marshal(&ApiReturnObject{Body: body})
		assert.ErrorContains(t, err, "contains itself", name)
	}
}
