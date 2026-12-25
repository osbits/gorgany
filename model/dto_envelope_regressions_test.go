package model

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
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

type ListedAuthor struct{ ID, Name, Secret string }

func (ListedAuthor) AllowedFields() []string          { return []string{"ID", "Name"} }
func (ListedAuthor) AllowedProtectedFields() []string { return nil }

type postOfListedAuthor struct {
	ListedAuthor `json:"author"`
	ID           string `json:"id"`
}

func (postOfListedAuthor) AllowedFields() []string          { return []string{"*"} }
func (postOfListedAuthor) AllowedProtectedFields() []string { return nil }

type postHidingItsAuthor struct {
	ListedAuthor `json:"author"`
	ID           string `json:"id"`
}

func (postHidingItsAuthor) AllowedFields() []string          { return []string{"ID"} }
func (postHidingItsAuthor) AllowedProtectedFields() []string { return nil }

// listingNothing has no list of its own, and so the one of its author.
type listingNothing struct {
	ListedAuthor `json:"author"`
	Note         string `json:"note"`
}

type listingNothingByPointer struct {
	*EmbeddedAuthor `json:"author"`
	Note            string `json:"note"`
}

// TestAListOnTheValueMakesNoDifference: an embed whose AllowedFields is declared on the value was
// inlined although its tag names it, and overwrote the id of the DTO around it.
func TestAListOnTheValueMakesNoDifference(t *testing.T) {
	author := ListedAuthor{"a1", "Ann", "SECRET"}
	for _, wrap := range []func(any) (any, string){
		func(dto any) (any, string) { return dto, "%s" },
		func(dto any) (any, string) { return anyField{[]any{dto}}, `{"items":[%s]}` },
	} {
		for want, dto := range map[string]any{
			`{"id":"p1","author":{"ID":"a1","Name":"Ann"}}`: postOfListedAuthor{author, "p1"},
			`{"id":"p1"}`:                                     postHidingItsAuthor{author, "p1"},
			`{"author":{"ID":"a1","Name":"Ann"}}`:             listingNothing{author, "private"},
			`{"author":{"id":"a1","name":"Ann","secret":""}}`: listingNothingByPointer{&EmbeddedAuthor{"a1", "Ann", "SECRET"}, "private"},
			`{}`: listingNothingByPointer{nil, "private"},
		} {
			body, format := wrap(dto)
			written := bodyWritten(t, body)
			assert.NotContains(t, written, "SECRET")
			assert.NotContains(t, written, "private")
			if format == "%s" {
				assert.JSONEq(t, want, written)
			}
		}
	}
}

var sharedList = []string{"ID", "Name"}

// LeafAuthor has a list the compiler inlines into the method of a struct that embeds it.
type LeafAuthor struct{ ID, Name, Secret string }

func (LeafAuthor) AllowedFields() []string          { return sharedList }
func (LeafAuthor) AllowedProtectedFields() []string { return nil }

type PointerAuthor struct{ ID, Name, Secret string }

func (*PointerAuthor) AllowedFields() []string          { return []string{"ID", "Name"} }
func (*PointerAuthor) AllowedProtectedFields() []string { return nil }

type samePost struct {
	LeafAuthor `json:"author"`
	ID, Name   string
}

func (samePost) AllowedFields() []string { return sharedList }

type sameAsLeaf struct {
	LeafAuthor `json:"author"`
	ID, Name   string
}

func (p sameAsLeaf) AllowedFields() []string { return p.LeafAuthor.AllowedFields() }

type sameByPointer struct {
	PointerAuthor `json:"author"`
	ID, Name      string
}

func (*sameByPointer) AllowedFields() []string { return []string{"ID", "Name"} }

type sameMixed struct {
	*PointerAuthor `json:"author"`
	ID, Name       string
}

func (sameMixed) AllowedFields() []string { return []string{"ID", "Name"} }

type inheritsLeaf struct {
	LeafAuthor `json:"author"`
	ID         string
}

type inheritsPointer struct {
	PointerAuthor `json:"author"`
	ID            string
}

type MiddleAuthor struct{ LeafAuthor }

type inheritsDeeper struct {
	MiddleAuthor `json:"author"`
	ID           string
}

type listOnly struct{}

func (listOnly) AllowedFields() []string { return []string{"ID"} }

type Listing struct{ listOnly }

// twoLists has the list of Listing, which is less deep than the one of MiddleAuthor's author.
type twoLists struct {
	PointerListing `json:"listing"`
	Deep           `json:"deep"`
	ID             string
}

type PointerListing struct{ ID, Secret string }

func (PointerListing) AllowedFields() []string          { return []string{"ID"} }
func (PointerListing) AllowedProtectedFields() []string { return nil }

type Deep struct{ MiddleAuthor }

type SelfListed struct {
	*SelfListed
	*PointerAuthor `json:"author"`
	ID             string
}

// TestAListOfItsOwnDecides: a DTO that lists the same names as its embed was taken for one that has
// no list of its own, and the embed it leaves out was written.
func TestAListOfItsOwnDecides(t *testing.T) {
	leaf, pointer := LeafAuthor{"a1", "Ann", "SECRET"}, PointerAuthor{"a1", "Ann", "SECRET"}
	for name, dto := range map[string]any{
		"value":     samePost{leaf, "p1", "post"},
		"delegated": sameAsLeaf{leaf, "p1", "post"},
		"pointer":   sameByPointer{pointer, "p1", "post"},
		"mixed":     sameMixed{&pointer, "p1", "post"},
	} {
		assert.JSONEq(t, `{"ID":"p1","Name":"post"}`, bodyWritten(t, dto), name)
		assert.NotContains(t, bodyWritten(t, anyField{dto}), "a1", name)
		assert.NotContains(t, bodyWritten(t, anyField{dto}), "SECRET", name)
	}

	for name, test := range map[string]struct {
		dto  any
		want string
	}{
		"value":    {inheritsLeaf{leaf, "p1"}, `{"ID":"p1","author":{"ID":"a1","Name":"Ann"}}`},
		"pointer":  {inheritsPointer{pointer, "p1"}, `{"ID":"p1","author":{"ID":"a1","Name":"Ann"}}`},
		"deeper":   {inheritsDeeper{MiddleAuthor{leaf}, "p1"}, `{"ID":"p1","author":{"ID":"a1","Name":"Ann"}}`},
		"two":      {twoLists{PointerListing{"l1", "SECRET"}, Deep{MiddleAuthor{leaf}}, "p1"}, `{"ID":"p1","listing":{"ID":"l1"}}`},
		"circular": {SelfListed{nil, &pointer, "p1"}, `{"ID":"p1","author":{"ID":"a1","Name":"Ann","Secret":""}}`},
	} {
		assert.JSONEq(t, test.want, bodyWritten(t, test.dto), name)
		assert.NotContains(t, bodyWritten(t, anyField{test.dto}), "SECRET", name)
	}
	assert.Equal(t, -1, embedWithList(reflect.TypeFor[Listing]()), "a list alone does not make a DTO")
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
	const written = `{"id":"1","note":""}`
	for name, test := range map[string]struct {
		body any
		want string
	}{
		"pointer":           {anyField{&order}, `{"items":` + written + `}`},
		"slice":             {anyField{[]orderWithStatus{order}}, `{"items":[` + written + `]}`},
		"map":               {anyField{map[string]*orderWithStatus{"a": &order}}, `{"items":{"a":` + written + `}}`},
		"map with int keys": {anyField{map[int]orderWithStatus{7: order}}, `{"items":{"7":` + written + `}}`},
		"pointer field":     {struct{ Order *orderWithStatus }{&order}, `{"Order":` + written + `}`},
		"array field":       {struct{ Orders [1]orderWithStatus }{[1]orderWithStatus{order}}, `{"Orders":[` + written + `]}`},
		"nested":            {anyField{struct{ Order orderWithStatus }{order}}, `{"items":{"Order":` + written + `}}`},
		"the errors":        {nil, `null`},
	} {
		raw, err := json.Marshal(&ApiReturnObject{Body: test.body, Errors: []any{order, "text", nil}})
		require.NoError(t, err, name)
		assert.JSONEq(t, `{"status":0,"status_code":"","body":`+test.want+`,"errors":[`+written+`,"text",null]}`, string(raw), name)
	}
	assert.Equal(t, orderWithStatus{"1", "paid", "private"}, order, "the application's value is untouched")

	readsAll := NewAccessControlConfig()
	readsAll.AddDomainOperation("read", OperationConfig{Allowed: true})
	readsAll.AddFieldAccess("order", map[string]OperationConfig{"read": {Allowed: true}})
	user := &DBTestUser{ID: "7", Roles: []string{"user"}}
	filtered := NewFieldFilteredDto(struct{ Order orderWithStatus }{order}, rbacFor(readsAll, user, nil), context.Background(), user)
	raw, err := json.Marshal(filtered)
	require.NoError(t, err)
	assert.JSONEq(t, `{"Order":`+written+`}`, string(raw), "a filtered DTO holding one")
}

type pointerText struct{ V string }

func (p *pointerText) MarshalText() ([]byte, error) { return []byte("text " + p.V), nil }

type Base struct {
	Name   string `json:"name"`
	Shared string
	Deep   int `json:"deep,omitempty"`
}
type Other struct {
	Shared string
	Tagged string `json:"Shared2"`
}
type lowerBase struct{ Promoted []any }
type NamedEmbed struct{ X int }
type everyShape struct {
	Base
	*Other
	*lowerBase
	NamedEmbed `json:"embed"`
	Name       string `json:"name"`
	Any        any
	Totals     map[int]any
	IDs        map[uuid.UUID][]any `json:"ids,omitempty"`
	Cursor     []byte
	Extra      json.RawMessage
	ExtraPtr   *json.RawMessage `json:",omitempty"`
	Tags       []string
	Empty      []any
	None       []any           `json:"none,omitempty"`
	Quoted     int             `json:"quoted,string"`
	Zero       struct{ A any } `json:"zero,omitzero"`
	When       time.Time       `json:"when,omitzero"`
	WhenPtr    *time.Time
	IP         net.IP
	Text       pointerText
	TextPtr    *pointerText
	Texts      []pointerText
	TextMap    map[string]pointerText
	Pair       [2]any
	HTML       string `json:"<html>"`
	Odd        string `json:"a b$"`
	Hidden     any    `json:"-"`
	Dash       any    `json:"-,"`
	unexported any
}

type selfEmbedding struct {
	X              int
	*selfEmbedding //nolint:unused // the test is about it
}

// TestTheWriterAgreesWithEncodingJSON: what stands around a DTO must not change its shape
// because of a field that DTO hides.
func TestTheWriterAgreesWithEncodingJSON(t *testing.T) {
	when, raw := time.Date(2026, 12, 25, 1, 2, 3, 4, time.UTC), json.RawMessage(`{"q": "<1>"}`)
	full := everyShape{
		Base: Base{"base", "base", 1}, Other: &Other{"other", "tagged"}, lowerBase: &lowerBase{[]any{1, nil}},
		NamedEmbed: NamedEmbed{3}, Name: "outer", Any: &everyShape{Any: 1.5}, Totals: map[int]any{2: "b", 1: nil},
		IDs: map[uuid.UUID][]any{{1}: {pointerText{"x"}, &pointerText{"y"}}}, Cursor: []byte("abc"), Extra: raw, ExtraPtr: &raw,
		Tags: []string{"<b>"}, Empty: []any{}, None: []any{}, Quoted: 5, When: when, WhenPtr: &when, IP: net.IPv4(1, 2, 3, 4),
		Text: pointerText{"a"}, TextPtr: &pointerText{"b"}, Texts: []pointerText{{"c"}}, TextMap: map[string]pointerText{"k": {"d"}},
		Pair: [2]any{when, map[string]any{"z": 1, "a": []any{}}}, HTML: "h", Odd: "o", Hidden: "SECRET", Dash: "d", unexported: "SECRET",
	}
	for i, value := range []any{
		full, &full, []everyShape{full}, [1]everyShape{full}, map[string]everyShape{"k": full}, []any{full, &full, nil},
		selfEmbedding{X: 1}, everyShape{}, &everyShape{}, struct {
			Base
			Other
		}{}, struct {
			Base
			*Other
		}{}, (*everyShape)(nil), map[int]any(nil),
	} {
		want, err := json.Marshal(value)
		require.NoError(t, err)
		got, err := writeNested(reflect.ValueOf(value), false, &nesting{})
		require.NoError(t, err)
		assert.JSONEq(t, string(want), string(got), "value %d", i)
		assert.NotContains(t, string(got), "SECRET")
	}

	// The shape around a DTO is the same whether or not it hides an enum.
	around := func(item any) string {
		return bodyWritten(t, anyField{struct {
			Page any
			Item any
		}{full, item}})
	}
	assert.JSONEq(t, around(json.RawMessage(`{"id":"1","note":""}`)), around(orderWithStatus{"1", "paid", "private"}))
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
