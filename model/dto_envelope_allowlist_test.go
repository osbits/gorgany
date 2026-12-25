package model

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbits/gorgany/v2/app/core"
)

// valueDto declares its list on the value, pointerDto on the pointer. Both are how the
// interface is implemented in practice, and both have to hold.
type valueDto struct {
	Name   string `json:"name"`
	Secret string `json:"secret"`
}

func (valueDto) AllowedFields() []string          { return []string{"Name"} }
func (valueDto) AllowedProtectedFields() []string { return nil }

type pointerDto struct {
	Name   string `json:"name"`
	Secret string `json:"secret"`
}

func (*pointerDto) AllowedFields() []string          { return []string{"Name"} }
func (*pointerDto) AllowedProtectedFields() []string { return nil }

type pointerSelfMarshalling struct {
	Name         string
	PasswordHash string
}

func (d *pointerSelfMarshalling) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"name": d.Name})
}

type anyField struct {
	Items any `json:"items"`
}

type plainMiddle struct {
	Owner valueDto `json:"owner"`
	Blob  []byte   `json:"blob"`
}

type middleHolder struct {
	Mid *plainMiddle `json:"mid"`
}

type pointerDtoField struct {
	Owner pointerDto `json:"owner"`
}

// ExportedPointerDto is exported because an embed has to be, to be inlined.
type ExportedPointerDto struct {
	Name   string `json:"name"`
	Secret string `json:"secret"`
}

func (*ExportedPointerDto) AllowedFields() []string          { return []string{"Name"} }
func (*ExportedPointerDto) AllowedProtectedFields() []string { return nil }

type ownListOverEmbed struct {
	ExportedPointerDto
	Extra string `json:"extra"`
}

func (ownListOverEmbed) AllowedFields() []string          { return []string{"*"} }
func (ownListOverEmbed) AllowedProtectedFields() []string { return nil }

type innerEmails struct{ Email, PasswordHash string }

type pointerEmbedDto struct {
	*innerEmails
	Name string
}

func (pointerEmbedDto) AllowedFields() []string          { return []string{"Name"} }
func (pointerEmbedDto) AllowedProtectedFields() []string { return nil }

type embedsLimitedByPointer struct {
	*innerHolder
	Title string
}

type innerHolder struct{ Owner valueDto }

type selfMarshallingLimited struct{ Name, Secret string }

func (selfMarshallingLimited) AllowedFields() []string          { return []string{"Name"} }
func (selfMarshallingLimited) AllowedProtectedFields() []string { return nil }
func (d *selfMarshallingLimited) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"name": d.Name})
}

// TestTheEnvelopeHoldsEveryDtoToItsAllowlist: ApiReturnObject asked the dereferenced value for
// its list, so one declared on the pointer was never found, and it handed a pointer, an
// interface or an array to encoding/json, which knows nothing of the list. IOrm.List returns
// []*T, so the ordinary list endpoint was one of the shapes that leaked.
func TestTheEnvelopeHoldsEveryDtoToItsAllowlist(t *testing.T) {
	value, pointer := valueDto{"n", "SECRET"}, pointerDto{"n", "SECRET"}
	valuePointer, pointerPointer := &value, &pointer

	for name, test := range map[string]struct {
		body any
		want string
	}{
		"value":                             {value, `{"name":"n"}`},
		"pointer receiver, by value":        {pointer, `{"name":"n"}`},
		"pointer receiver, by pointer":      {&pointer, `{"name":"n"}`},
		"pointer receiver, slice":           {[]pointerDto{pointer}, `[{"name":"n"}]`},
		"pointer receiver, IOrm.List":       {[]*pointerDto{&pointer}, `[{"name":"n"}]`},
		"pointer receiver, map":             {map[string]pointerDto{"a": pointer}, `{"a":{"name":"n"}}`},
		"pointer receiver, field":           {pointerDtoField{pointer}, `{"owner":{"name":"n"}}`},
		"pointer receiver, embed":           {ownListOverEmbed{ExportedPointerDto{"n", "SECRET"}, "x"}, `{"name":"n","extra":"x"}`},
		"pointer to pointer":                {&valuePointer, `{"name":"n","secret":""}`},
		"pointer to pointer, receiver":      {&pointerPointer, `{"name":"n","secret":""}`},
		"any field, value":                  {anyField{value}, `{"items":{"name":"n","secret":""}}`},
		"any field, pointer receiver":       {anyField{pointer}, `{"items":{"name":"n","secret":""}}`},
		"any field, slice":                  {anyField{[]valueDto{value}}, `{"items":[{"name":"n","secret":""}]}`},
		"any field, slice of any":           {anyField{[]any{&value, 1, nil}}, `{"items":[{"name":"n","secret":""},1,null]}`},
		"any field, nil":                    {anyField{}, `{"items":null}`},
		"map of holders":                    {map[string]any{"x": anyField{value}}, `{"x":{"items":{"name":"n","secret":""}}}`},
		"pointer to a plain struct":         {middleHolder{&plainMiddle{value, []byte("hi")}}, `{"mid":{"owner":{"name":"n","secret":""},"blob":"aGk="}}`},
		"pointer to a slice":                {struct{ Items *[]valueDto }{&[]valueDto{value}}, `{"Items":[{"name":"n","secret":""}]}`},
		"array":                             {struct{ Items [1]valueDto }{[1]valueDto{value}}, `{"Items":[{"name":"n","secret":""}]}`},
		"pointer receiver MarshalJSON":      {&pointerSelfMarshalling{"n", "SECRET"}, `{"name":"n"}`},
		"pointer receiver MarshalJSON list": {[]*pointerSelfMarshalling{{"n", "SECRET"}}, `[{"name":"n"}]`},
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := json.Marshal(&ApiReturnObject{HttpStatus: core.SuccessHttpStatus, Body: test.body})
			require.NoError(t, err)
			var envelope struct {
				Body json.RawMessage `json:"body"`
			}
			require.NoError(t, json.Unmarshal(raw, &envelope))
			assert.JSONEq(t, test.want, string(envelope.Body))
		})
	}
	assert.Equal(t, valueDto{"n", "SECRET"}, value, "the original is not modified")

	raw, err := json.Marshal(&ApiReturnObject{Errors: []any{value}})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "SECRET", "an error is a DTO's way out as well")
}

// TestAFilteredDtoIsWrittenInTheEnvelope: the wrappers marshal themselves with a pointer
// receiver, which the envelope did not see, so it wrote {} for every one of them.
func TestAFilteredDtoIsWrittenInTheEnvelope(t *testing.T) {
	access := readableFieldsAccess{fields: []string{"name"}}
	dto := NewFieldFilteredDto(&PlainBase{Region: "eu"}, readableFieldsAccess{fields: []string{"region"}}, context.Background(), nil)
	page := NewFieldFilteredPagination([]any{pointerDto{"n", "SECRET"}}, 1, 1, 10, access, context.Background(), nil)

	raw, err := json.Marshal(&ApiReturnObject{Body: map[string]any{"dto": dto, "page": page}})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"dto":{"Region":"eu","Secret":""}`)
	assert.Contains(t, string(raw), `"items":[{"name":"n","secret":""}]`)
}

// TestAFilteredDtoFindsAnyAllowlist covers the shapes in which v2.8.0's nested allowlist, and
// the filtered wrapper itself, still missed a list.
func TestAFilteredDtoFindsAnyAllowlist(t *testing.T) {
	ctx := context.Background()
	marshal := func(dto any, readable ...string) string {
		raw, err := json.Marshal(NewFieldFilteredDto(dto, readableFieldsAccess{fields: readable}, ctx, nil))
		require.NoError(t, err)
		return string(raw)
	}

	assert.JSONEq(t, `{"name":"n","secret":""}`, marshal(pointerDto{"n", "SECRET"}, "name", "secret"),
		"a list declared on the pointer, with the DTO passed by value")

	inner := &innerEmails{Email: "a@example.com", PasswordHash: "SECRET"}
	assert.JSONEq(t, `{"Items":{"Email":"","PasswordHash":"","Name":"ann"}}`,
		marshal(struct{ Items any }{pointerEmbedDto{inner, "ann"}}, "items"),
		"fields promoted through an embedded pointer to an unexported struct")
	assert.Equal(t, "SECRET", inner.PasswordHash, "the original is not modified")

	assert.JSONEq(t, `{"Items":{"Owner":{"name":"n","secret":""},"Title":"t"}}`,
		marshal(struct{ Items any }{embedsLimitedByPointer{&innerHolder{valueDto{"n", "SECRET"}}, "t"}}, "items"),
		"a limited DTO inside such an embed")

	for name, items := range map[string]any{
		"in an interface": selfMarshallingLimited{"n", "SECRET"},
		"in a map":        map[string]selfMarshallingLimited{"a": {"n", "SECRET"}},
		"in a slice":      []selfMarshallingLimited{{"n", "SECRET"}},
	} {
		assert.NotContains(t, marshal(struct{ Items any }{items}, "items"), "SECRET",
			"%s: encoding/json does not always call a MarshalJSON declared on the pointer", name)
	}
}

type cyclicDto struct {
	Name     string
	Children []*cyclicDto
}

// TestACycleInTheEnvelopeIsAnError: it was a stack overflow, which ends the process and which
// no recovery middleware can catch.
func TestACycleInTheEnvelopeIsAnError(t *testing.T) {
	loop := &cyclicDto{Name: "ann"}
	loop.Children = []*cyclicDto{loop}

	_, err := json.Marshal(&ApiReturnObject{Body: loop})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cycle")
}
