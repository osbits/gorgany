package model

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type nestedOwner struct {
	Name   string
	Secret string
	Boss   *nestedOwner
}

func (nestedOwner) AllowedFields() []string          { return []string{"name", "boss"} }
func (nestedOwner) AllowedProtectedFields() []string { return nil }

type nestedPointerOwner struct{ Name, Secret string }

func (*nestedPointerOwner) AllowedFields() []string          { return []string{"Name"} }
func (*nestedPointerOwner) AllowedProtectedFields() []string { return nil }

type PlainBase struct{ Region, Secret string }

type nestedWithPlainEmbed struct {
	PlainBase
	*PlainNotes
	Name string
}

type PlainNotes struct{ Note, Hidden string }

func (nestedWithPlainEmbed) AllowedFields() []string          { return []string{"Name", "Region", "Note"} }
func (nestedWithPlainEmbed) AllowedProtectedFields() []string { return nil }

type nestedSelfMarshalling struct{ Secret string }

func (nestedSelfMarshalling) AllowedFields() []string          { return nil }
func (nestedSelfMarshalling) AllowedProtectedFields() []string { return nil }
func (nestedSelfMarshalling) MarshalJSON() ([]byte, error)     { return []byte(`"own form"`), nil }

type nestingPlain struct {
	Value   any
	At      time.Time
	Private *nestingPlain `json:"-"`
	hidden  string
}

type nestingLimited struct{ nestingPlain }

func (nestingLimited) AllowedFields() []string          { return []string{"*"} }
func (nestingLimited) AllowedProtectedFields() []string { return nil }

type unexportedEmbedHolder struct {
	nestedPointerOwner
	Title string
}

type unexportedList []nestedOwner

type unexportedListHolder struct {
	unexportedList
	Title string
}

func TestANestedDtoKeepsToItsOwnAllowlist(t *testing.T) {
	owner := nestedOwner{Name: "ann", Secret: "SECRET", Boss: &nestedOwner{Name: "bob", Secret: "SECRET"}}
	wantOwner := `{"Name":"ann","Secret":"","Boss":{"Name":"bob","Secret":"","Boss":null}}`
	pointerOwner := nestedPointerOwner{Name: "cid", Secret: "SECRET"}
	wantPointerOwner := `{"Name":"cid","Secret":""}`

	ctx := context.Background()
	access := readableFieldsAccess{fields: []string{"value", "at"}}

	for name, test := range map[string]struct {
		value any
		want  string
	}{
		"value":                  {owner, wantOwner},
		"pointer":                {&owner, wantOwner},
		"slice":                  {[]nestedOwner{owner}, "[" + wantOwner + "]"},
		"slice of pointers":      {[]*nestedOwner{&owner, nil}, "[" + wantOwner + ",null]"},
		"slice of any":           {[]any{owner, "x", 1, nil}, "[" + wantOwner + `,"x",1,null]`},
		"array":                  {[1]nestedOwner{owner}, "[" + wantOwner + "]"},
		"map":                    {map[string]nestedOwner{"a": owner}, `{"a":` + wantOwner + `}`},
		"map of slices":          {map[string][]any{"a": {&owner}}, `{"a":[` + wantOwner + `]}`},
		"pointer receiver":       {pointerOwner, wantPointerOwner},
		"inside a plain struct":  {struct{ In nestedOwner }{owner}, `{"In":` + wantOwner + `}`},
		"embedded in a plain":    {unexportedEmbedHolder{pointerOwner, "t"}, ""},
		"plain embeds":           {nestedWithPlainEmbed{PlainBase{"eu", "SECRET"}, &PlainNotes{"n", "SECRET"}, "d"}, `{"Region":"eu","Note":"n","Name":"d","Hidden":"","Secret":""}`},
		"marshals itself":        {nestedSelfMarshalling{"SECRET"}, `"own form"`},
		"bytes, unlimited types": {map[string]any{"b": []byte("hi"), "p": PlainBase{Region: "eu"}}, `{"b":"aGk=","p":{"Region":"eu","Secret":""}}`},
		"unexported list embed":  {unexportedListHolder{unexportedList{owner}, "t"}, `{"Title":"t"}`},
		"nil":                    {nil, "null"},
	} {
		t.Run(name, func(t *testing.T) {
			at := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
			plain := nestingPlain{Value: test.value, At: at, hidden: "x"}
			plain.Private = &plain // a cycle the tag keeps out of the response

			before, err := json.Marshal(test.value)
			require.NoError(t, err)

			for kind, wrapped := range map[string]any{
				"filtered dto":      NewFieldFilteredDto(&plain, access, ctx, nil),
				"no access control": NewFieldFilteringMarshaller(nestingLimited{plain}, nil, ctx, nil),
			} {
				out, err := json.Marshal(wrapped)
				require.NoError(t, err, kind)
				assert.NotContains(t, string(out), "SECRET", kind)
				if test.want != "" {
					assert.JSONEq(t, `{"Value":`+test.want+`,"At":"2026-12-23T00:00:00Z"}`, string(out), kind)
				}
			}

			after, err := json.Marshal(test.value)
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after), "the original is not modified")
		})
	}
}

// A cycle has to come back as an error, as it does from encoding/json, and not as a stack
// overflow, which would end the process.
func TestACycleOfNestedDtosIsAnError(t *testing.T) {
	loop := &nestedOwner{Name: "ann"}
	loop.Boss = loop

	_, err := json.Marshal(NewFieldFilteredDto(nestingPlain{Value: loop},
		readableFieldsAccess{fields: []string{"value"}}, context.Background(), nil))
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "cycle"), err.Error())
}
