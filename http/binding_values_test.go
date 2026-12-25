package http

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	dbfield "github.com/osbits/gorgany/v2/db/field"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	error2 "github.com/osbits/gorgany/v2/err"
	"github.com/osbits/gorgany/v2/model"
)

type colour string

type boundItem struct {
	Name string `json:"name" scheme:"name"`
	Age  int    `json:"age" scheme:"age"`
}

type boundEvent struct {
	Title     string    `json:"title" scheme:"title"`
	StartsAt  time.Time `json:"startsAt" scheme:"startsAt"`
	CreatedAt time.Time `json:"-" scheme:"-"`
}

type boundValues struct {
	Int     int                    `json:"int" scheme:"int"`
	Int8    int8                   `json:"int8" scheme:"int8"`
	Int64   int64                  `json:"int64" scheme:"int64"`
	Uint8   uint8                  `json:"uint8" scheme:"uint8"`
	Uint16  uint16                 `json:"uint16" scheme:"uint16"`
	Uint32  uint32                 `json:"uint32" scheme:"uint32"`
	Uint64  uint64                 `json:"uint64" scheme:"uint64"`
	Float   float64                `json:"float" scheme:"float"`
	Float32 float32                `json:"float32" scheme:"float32"`
	Text    string                 `json:"text" scheme:"text"`
	Any     any                    `json:"any" scheme:"any"`
	Bag     map[string]any         `json:"bag" scheme:"bag"`
	Counts  map[string]int         `json:"counts" scheme:"counts"`
	ByAge   map[int]string         `json:"byAge" scheme:"byAge"`
	Colours map[colour]int         `json:"colours" scheme:"colours"`
	Tags    []string               `json:"tags" scheme:"tags"`
	Numbers []int                  `json:"numbers" scheme:"numbers"`
	Items   []boundItem            `json:"items" scheme:"items"`
	Refs    []*boundItem           `json:"refs" scheme:"refs"`
	Pair    [2]int                 `json:"pair" scheme:"pair"`
	ID      uuid.UUID              `json:"id" scheme:"id"`
	IDs     []uuid.UUID            `json:"ids" scheme:"ids"`
	Parent  *uuid.UUID             `json:"parent" scheme:"parent"`
	Address netip.Addr             `json:"address" scheme:"address"`
	Event   boundEvent             `json:"event" scheme:"event"`
	Events  []boundEvent           `json:"events" scheme:"events"`
	Day     model.DateLocal        `json:"day" scheme:"day"`
	When    model.FormDateLocal    `json:"when" scheme:"when"`
	Sort    []model.SortParam      `json:"sort" scheme:"sort"`
	Secret  time.Time              `json:"-" scheme:"-"`
	Bound   []string               `json:"bound" scheme:"bound"`
	Colour  colour                 `json:"colour" scheme:"colour"`
	Options map[string]interface{} `json:"options" scheme:"options"`

	Exact  json.Number                  `json:"exact" scheme:"exact"`
	Amount written                      `json:"amount" scheme:"amount"`
	Minute model.DateTimeLocal          `json:"minute" scheme:"minute"`
	Due    dbfield.NullField[time.Time] `json:"due" scheme:"due"`
	Count  dbfield.NullField[int]       `json:"count" scheme:"count"`
	Remark dbfield.NullField[string]    `json:"remark" scheme:"remark"`
	Item   dbfield.NullField[boundItem] `json:"item" scheme:"item"`
	Gone   sql.NullTime                 `json:"gone" scheme:"gone"`
	Given  any                          `json:"given" scheme:"given"`

	bound []string
	given any
}

// written is a decimal type: it is given the digits of a number, not the number.
type written struct{ digits string }

func (w *written) UnmarshalText(text []byte) error { w.digits = string(text); return nil }

func (b *boundValues) BindGiven(value any) error { b.given = value; return nil }

func (b *boundValues) BindBound(values []string) error { b.bound = values; return nil }
func (b *boundValues) BindColour(value colour) error   { b.Colour = "bound " + value; return nil }

func bindJSON(t *testing.T, body string) (boundValues, error) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	message, _ := newTestMessage(t, request)
	var dest boundValues
	err := (&JsonParser{message: message}).Parse(&dest)
	return dest, err
}

func bindQuery(t *testing.T, query string) (boundValues, error) {
	t.Helper()
	message, _ := newTestMessage(t, httptest.NewRequest(http.MethodGet, "/?"+query, nil))
	var dest boundValues
	err := (&QueryParser{message: message}).Parse(&dest)
	return dest, err
}

func bindForm(t *testing.T, query string) (boundValues, error) {
	t.Helper()
	values, err := url.ParseQuery(query)
	require.NoError(t, err)
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	for name, all := range values {
		for _, value := range all {
			require.NoError(t, writer.WriteField(name, value))
		}
	}
	require.NoError(t, writer.Close())
	request := httptest.NewRequest(http.MethodPost, "/", body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	message, _ := newTestMessage(t, request)
	var dest boundValues
	err = (&MultipartParser{message: message}).Parse(&dest)
	return dest, err
}

const anID = "6ba7b810-9dad-11d1-80b4-00c04fd430c8"

func TestJSONValuesBindAsWritten(t *testing.T) {
	id, starts := uuid.MustParse(anID), time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	for body, want := range map[string]boundValues{
		// A float64 prints a million as 1e+06, which is not an integer.
		`{"int":1000000}`:                  {Int: 1000000},
		`{"int64":9007199254740993}`:       {Int64: 9007199254740993},
		`{"int64":-9223372036854775808}`:   {Int64: math.MinInt64},
		`{"uint64":18446744073709551615}`:  {Uint64: math.MaxUint64},
		`{"int":1.0,"int8":1e2}`:           {Int: 1, Int8: 100},
		`{"int":"7"}`:                      {Int: 7},
		`{"text":1000000}`:                 {Text: "1000000"},
		`{"text":12345678901234567890123}`: {Text: "12345678901234567890123"},
		`{"text":1.50}`:                    {Text: "1.5"},
		`{"float":2500000.5}`:              {Float: 2500000.5},
		`{"float32":1.5}`:                  {Float32: 1.5},
		`{"any":1000000}`:                  {Any: float64(1000000)},
		`{"any":[1,{"a":2}]}`:              {Any: []any{float64(1), map[string]any{"a": float64(2)}}},
		`{"bag":{"a":1000000,"b":[1]}}`:    {Bag: map[string]any{"a": float64(1000000), "b": []any{float64(1)}}},
		`{"counts":{"a":1000000}}`:         {Counts: map[string]int{"a": 1000000}},
		`{"byAge":{"7":"x"}}`:              {ByAge: map[int]string{7: "x"}},
		`{"colours":{"red":1}}`:            {Colours: map[colour]int{"red": 1}},
		`{"numbers":[1000000,2]}`:          {Numbers: []int{1000000, 2}},

		`{"tags":null,"bag":null,"items":null,"id":null,"event":null,"when":null}`: {},
		`{"tags":["a",null]}`:           {Tags: []string{"a", ""}},
		`{"items":[{"name":"a"},null]}`: {Items: []boundItem{{Name: "a"}, {}}},
		`{"refs":[{"name":"a"},null]}`:  {Refs: []*boundItem{{Name: "a"}, nil}},

		`{"id":"` + anID + `"}`:     {ID: id},
		`{"ids":["` + anID + `"]}`:  {IDs: []uuid.UUID{id}},
		`{"parent":"` + anID + `"}`: {Parent: &id},
		`{"address":"10.0.0.1"}`:    {Address: netip.MustParseAddr("10.0.0.1")},

		`{"event":{"title":"a","startsAt":"2026-05-01T10:00:00Z"}}`:    {Event: boundEvent{Title: "a", StartsAt: starts}},
		`{"events":[{"title":"a","startsAt":"2026-05-01T10:00:00Z"}]}`: {Events: []boundEvent{{Title: "a", StartsAt: starts}}},
		`{"when":"` + starts.Format("2006-01-02") + `"}`:               {When: model.FormDateLocal{Time: starts.Truncate(24 * time.Hour)}},

		// The empty name addressed the whole DTO, and its first time.Time whatever its tag said.
		`{"":"2026-05-01T10:00:00Z"}`:                       {},
		`{"event":{"":"2026-05-01T10:00:00Z","title":"a"}}`: {Event: boundEvent{Title: "a"}},

		// A decimal and a json.Number have every digit; a float64 has some sixteen.
		`{"amount":9007199254740993.25,"exact":9007199254740993.25}`: {
			Amount: written{"9007199254740993.25"}, Exact: "9007199254740993.25"},
		`{"amount":0e5}`: {Amount: written{"0e5"}},

		`{"day":"2026-05-01","minute":"2026-05-01"}`: {
			Day:    model.DateLocal{FormDateLocal: model.FormDateLocal{Time: starts.Truncate(24 * time.Hour)}},
			Minute: model.DateTimeLocal{FormDateLocal: model.FormDateLocal{Time: starts.Truncate(24 * time.Hour)}}},
		`{"due":"2026-05-01T10:00:00Z","count":0,"remark":"","gone":"2026-05-01T10:00:00Z"}`: {
			Due: nullOf(starts), Count: nullOf(0), Remark: nullOf(""), Gone: sql.NullTime{Time: starts, Valid: true}},
		`{"item":{"v":{"name":"a"},"valid":true}}`:            {Item: nullOf(boundItem{Name: "a"})},
		`{"due":"","gone":""}`:                                {},
		`{"due":null,"count":null,"remark":null,"gone":null}`: {},

		`{"given":["a","b"]}`:  {given: "[a b]"},
		`{"given":{"a":true}}`: {given: map[string]any{"a": true}},

		`{"bound":["a","b"]}`: {bound: []string{"a", "b"}},
		`{"bound":null}`:      {},
		`{"colour":"red"}`:    {Colour: "bound red"},
	} {
		t.Run(body, func(t *testing.T) {
			got, err := bindJSON(t, body)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func TestJSONValuesThatDoNotFitNameTheirField(t *testing.T) {
	for body, field := range map[string]string{
		`{"int":1.5}`:                   "int",
		`{"int8":300}`:                  "int8", // was stored as 44
		`{"uint8":256}`:                 "uint8",
		`{"uint8":-1}`:                  "uint8",
		`{"int64":9223372036854775808}`: "int64",
		`{"float32":1e300}`:             "float32",
		`{"any":1e999}`:                 "any",
		`{"tags":"a"}`:                  "tags",
		`{"numbers":["x"]}`:             "numbers",
		`{"counts":{"a":"x"}}`:          "counts",
		`{"byAge":{"x":"y"}}`:           "byAge",
		`{"items":["x"]}`:               "items",
		`{"items":[{"age":"x"}]}`:       "age",
		`{"pair":[1,2]}`:                "pair",
		`{"id":"nope"}`:                 "id",
		`{"id":5}`:                      "id",
		`{"ids":["nope"]}`:              "ids",
		`{"address":"nope"}`:            "address",
		`{"event":"nope"}`:              "event",
		`{"event":{"startsAt":"x"}}`:    "startsAt",
		`{"bound":"a"}`:                 "bound",
		`{"amount":1e30000000}`:         "amount", // a decimal of that many digits takes seconds
		`{"amount":1e-30000000}`:        "amount",
		`{"count":"x"}`:                 "count",
		`{"remark":["a"]}`:              "remark", // not the text [a]
		`{"due":"x"}`:                   "due",
		`{"day":"x"}`:                   "day",
		`{"colour":["a"]}`:              "",
	} {
		if field == "" {
			continue
		}
		t.Run(body, func(t *testing.T) {
			_, err := bindJSON(t, body)
			var refused *error2.ValidationErrors
			require.IsType(t, refused, err, "Catch goes by the type, and answers anything else with a 500")
			require.Len(t, *err.(*error2.ValidationErrors), 1)
			assert.Equal(t, field, (*err.(*error2.ValidationErrors))[0].Field)
		})
	}
}

func TestQueryAndFormValuesBind(t *testing.T) {
	for query, want := range map[string]boundValues{
		"tags=a":                    {Tags: []string{"a"}},
		"tags=a&tags=b":             {Tags: []string{"a", "b"}},
		"numbers=5":                 {Numbers: []int{5}},
		"uint16=65535&uint32=70000": {Uint16: 65535, Uint32: 70000},
		"sort[0][field]=Email&sort[0][order]=desc&sort[1][field]=Id": {Sort: []model.SortParam{
			{Field: "Email", Order: "desc"}, {Field: "Id"}}},
		"items[0][name]=a&items[0][age]=5": {Items: []boundItem{{Name: "a", Age: 5}}},
		"refs[0][name]=a":                  {Refs: []*boundItem{{Name: "a"}}},
		"id=" + anID:                       {ID: uuid.MustParse(anID)},
		"ids=" + anID:                      {IDs: []uuid.UUID{uuid.MustParse(anID)}},
		"when=2026-05-01":                  {When: model.FormDateLocal{Time: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)}},
		"=2026-05-01":                      {},
		"day=2026-05-01&due=2026-05-01&count=5&remark=a": {
			Day: model.DateLocal{FormDateLocal: model.FormDateLocal{Time: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)}},
			Due: nullOf(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)), Count: nullOf(5), Remark: nullOf("a")},
		"day=&due=&count=&remark=&gone=": {}, // empty inputs
		"bound=a":                        {bound: []string{"a"}},
		"bound=a&bound=b":                {bound: []string{"a", "b"}},
		"colour=red":                     {Colour: "bound red"},
	} {
		for name, bind := range map[string]func(*testing.T, string) (boundValues, error){"query": bindQuery, "form": bindForm} {
			t.Run(name+" "+query, func(t *testing.T) {
				got, err := bind(t, query)
				require.NoError(t, err)
				assert.Equal(t, want, got)
			})
		}
	}

	for query, field := range map[string]string{
		"uint8=256":         "uint8",
		"int8=-200":         "int8",
		"id=nope":           "id",
		"items[0][age]=x":   "age",
		"event=nope":        "event",
		"items=a":           "items",
		"pair=1":            "pair",
		"remark=a&remark=b": "remark",
		"event[0][title]=a": "event",
	} {
		for name, bind := range map[string]func(*testing.T, string) (boundValues, error){"query": bindQuery, "form": bindForm} {
			t.Run(name+" "+query, func(t *testing.T) {
				_, err := bind(t, query)
				var refused *error2.ValidationErrors
				require.IsType(t, refused, err)
				assert.Equal(t, field, (*err.(*error2.ValidationErrors))[0].Field)
			})
		}
	}
}

// TestNoValueCrashesABinder sends every kind of value to every kind of field. A request that does
// not fit is the client's mistake: 422, never a panic and never an error Catch answers with 500.
func TestNoValueCrashesABinder(t *testing.T) {
	dto := reflect.TypeOf(boundValues{})
	check := func(t *testing.T, input string, bind func(*testing.T, string) (boundValues, error)) {
		t.Helper()
		var err error
		require.NotPanics(t, func() { _, err = bind(t, input) }, input)
		if err != nil {
			var refused *error2.ValidationErrors
			require.IsType(t, refused, err, input)
			for _, entry := range *err.(*error2.ValidationErrors) {
				assert.NotEmpty(t, entry.Field, input)
			}
		}
	}
	for i := 0; i < dto.NumField(); i++ {
		name := dto.Field(i).Tag.Get("scheme")
		if name == "" || name == "-" {
			continue
		}
		for _, value := range []string{
			`null`, `true`, `0`, `-1`, `1.5`, `1e400`, `123456789012345678901234567890`, `""`, `"x"`, `"5"`,
			`"2026-05-01"`, `[]`, `[null]`, `[1,"a",null,{},[]]`, `{}`, `{"":1}`, `{"a":null}`, `{"a":[{"b":1}]}`, `{"1":2}`,
			`{"title":{"a":1},"startsAt":5}`, `[[[]]]`,
		} {
			check(t, `{"`+name+`":`+value+`}`, bindJSON)
		}
		for _, query := range []string{"%s=x", "%s=5&%s=x", "%s=-1", "%s=2026-05-01", "%s[0][a]=1", "%s[3][field]=1", "%s[0][title]=1&%s[1][title]=2"} {
			query = strings.ReplaceAll(query, "%s", name)
			check(t, query, bindQuery)
			check(t, query, bindForm)
		}
	}
}

func TestARecordIsNamedByAKeyOfItsType(t *testing.T) {
	number, id := reflect.TypeOf(uint(0)), reflect.TypeOf(uuid.UUID{})
	for _, test := range []struct {
		binder valueBinder
		key    reflect.Type
		value  any
		want   any
	}{
		{jsonBinder, number, json.Number("1000000"), uint(1000000)},
		{jsonBinder, number, "5", nil},
		{jsonBinder, number, json.Number("-5"), nil},
		{jsonBinder, number, map[string]any{}, nil},
		{jsonBinder, id, anID, uuid.MustParse(anID)},
		{jsonBinder, id, "nope", nil}, // the database refused it: a 500
		{jsonBinder, id, json.Number("5"), nil},
		{jsonBinder, id, []any{}, nil},
		{formBinder, number, "5", uint(5)},
		{formBinder, number, "x", nil},
		{formBinder, number, []string{"5", "6"}, nil},
		{formBinder, id, anID, uuid.MustParse(anID)},
	} {
		got, err := test.binder.domainKey(test.key, "owner", test.value)
		assert.Equal(t, test.want, got, "%v", test.value)
		if test.want == nil {
			var refused *error2.ValidationErrors
			assert.ErrorAs(t, err, &refused, "%v", test.value)
		}
	}
}

// resolve reads the parameters of handler from a request to a path with these values.
func resolve(t *testing.T, handler any, values ...string) ([]reflect.Value, error) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	route := chi.NewRouteContext()
	for i, value := range values {
		route.URLParams.Add("param"+strconv.Itoa(i), value)
	}
	request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, route))
	message, _ := newTestMessage(t, request)
	return (&InputResolver{ReflectedHandler: reflect.ValueOf(handler), Message: message}).Resolve()
}

func TestPathParametersOfEverySize(t *testing.T) {
	var got any
	for _, handler := range []any{
		func(id uint8) { got = id }, func(id uint16) { got = id }, func(id uint32) { got = id }, func(id uint64) { got = id },
		func(id int8) { got = id }, func(id int16) { got = id }, func(id int32) { got = id }, func(id uint) { got = id },
	} {
		args, err := resolve(t, handler, "7")
		require.NoError(t, err)
		require.NotPanics(t, func() { reflect.ValueOf(handler).Call(args) })
		assert.EqualValues(t, 7, got)
	}

	_, err := resolve(t, func(uint16) {}, "70000")
	var refused *error2.ValidationErrors
	require.ErrorAs(t, err, &refused)
}

// TestAFormThatContradictsItselfIsMalformed: the decoder's refusal was answered with a 500.
func TestAFormThatContradictsItselfIsMalformed(t *testing.T) {
	_, err := bindForm(t, "items[0][name]=a&items[0][name]=b")
	var malformed *error2.InputBodyParseError
	require.ErrorAs(t, err, &malformed)
}

func TestABodyIsOneJSONObject(t *testing.T) {
	for _, body := range []string{`{"int":1} x`, `{"int":1}{"int":2}`, `[1]`, `5`, ` `, `{"int":`} {
		_, err := bindJSON(t, body)
		var malformed *error2.InputBodyParseError
		require.ErrorAs(t, err, &malformed, body)
	}
	_, err := bindJSON(t, "{\"int\":1}\n ")
	require.NoError(t, err)
}

func nullOf[T any](v T) dbfield.NullField[T] { return dbfield.NewNullField(&v) }

// formDate is a date an application has written, which hides its fields from every binder.
type formDate struct {
	Time  time.Time `json:"-" scheme:"-"`
	Valid bool      `json:"-" scheme:"-"`
}

// formOnly hides its time from the binder that is not in use.
type formOnly struct {
	Time time.Time `json:"-"`
	Note string
}

type accountOwner struct {
	model.Domain[accountOwner] `gorm:"-"`
	ID                         uint `gorm:"primaryKey"`
	CreatedAt                  time.Time
}

func TestWhichStructsAreBoundFromADate(t *testing.T) {
	day := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	bind := func(binder valueBinder, dest, value any) error {
		return binder.setFieldValue(reflect.ValueOf(dest).Elem(), "field", value)
	}
	for _, binder := range []valueBinder{jsonBinder, formBinder} {
		var date formDate
		require.NoError(t, bind(binder, &date, "2026-05-01"), "no other field could be meant")
		assert.Equal(t, day, date.Time)

		assert.Error(t, bind(binder, &boundEvent{}, "x"))
	}
	var date formOnly
	require.NoError(t, bind(formBinder, &date, "2026-05-01"), "json:\"-\" says nothing about a form")
	assert.Equal(t, day, date.Time)
	assert.Error(t, bind(jsonBinder, &formOnly{}, "2026-05-01"))
}

// TestARecordWithADateIsNamedByItsKey: the date was tried first, so a record with a CreatedAt could
// not be named at all.
func TestARecordWithADateIsNamedByItsKey(t *testing.T) {
	var refused *error2.ValidationErrors
	err := jsonBinder.setFieldValue(reflect.ValueOf(&accountOwner{}).Elem(), "owner", "2026-05-01")
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, (*refused)[0].Err, "must be")

	for _, nothing := range []any{nil, ""} {
		owner := accountOwner{ID: 5, CreatedAt: time.Now()}
		require.NoError(t, formBinder.setFieldValue(reflect.ValueOf(&owner).Elem(), "owner", nothing))
		assert.Equal(t, accountOwner{}, owner, "%v names no record", nothing)
	}
}

type refusingItem struct {
	Name string `json:"name"`
}

func (i *refusingItem) BindName(name string) error {
	entry := error2.ValidationError{Field: "name", Err: "is taken"}
	switch name {
	case "value":
		return entry
	case "wrapped":
		return fmt.Errorf("item: %w", &entry)
	}
	return error2.ValidationErrors{entry}
}

// TestARefusalInAListSaysWhy: a single ValidationError unwraps to an empty list, and the client was
// sent that: a 422 without a reason.
func TestARefusalInAListSaysWhy(t *testing.T) {
	for _, how := range []string{"value", "wrapped", "list"} {
		var items []refusingItem
		err := jsonBinder.setFieldValue(reflect.ValueOf(&items).Elem(), "items", []any{map[string]any{"name": how}})
		var refused *error2.ValidationErrors
		require.IsType(t, refused, err, how)
		require.Len(t, *err.(*error2.ValidationErrors), 1, how)
		assert.Equal(t, "is taken", (*err.(*error2.ValidationErrors))[0].Err, how)
	}
}

// TestAnObjectIsTheValueOfANullField: a NullField is written as the value it holds, and what a
// client had just read could not be sent back.
func TestAnObjectIsTheValueOfANullField(t *testing.T) {
	want := nullOf(boundItem{Name: "a"})
	for _, body := range []string{`{"item":{"name":"a"}}`, `{"item":{"v":{"name":"a"},"valid":true}}`} {
		got, err := bindJSON(t, body)
		require.NoError(t, err, body)
		assert.Equal(t, want, got.Item, body)
	}
	got, err := bindJSON(t, `{"item":{}}`)
	require.NoError(t, err)
	assert.True(t, got.Item.Valid, "an empty object is one")
	got, err = bindJSON(t, `{"item":{"v":{"name":"a"},"valid":true,"note":1}}`)
	require.NoError(t, err)
	assert.Equal(t, want, got.Item, "a key nobody knows is ignored, as anywhere")
	for _, body := range []string{`{"item":null}`, `{"item":{"valid":false}}`, `{"item":{"v":{"name":"a"}}}`,
		`{"item":{"valid":null}}`, `{"item":{"v":null,"valid":null}}`, `{"item":{"v":{"name":"a"},"valid":null}}`} {
		got, err = bindJSON(t, body)
		require.NoError(t, err, body)
		assert.False(t, got.Item.Valid, body)
	}

	type coupon struct {
		V     int  `json:"v"`
		Valid bool `json:"valid"`
	}
	var dest struct {
		Coupon dbfield.NullField[coupon]         `json:"coupon"`
		Extra  dbfield.NullField[map[string]any] `json:"extra"`
	}
	require.NoError(t, jsonBinder.initStruct(&dest, map[string]any{
		"coupon": map[string]any{"v": json.Number("3"), "valid": false},
		"extra":  map[string]any{"valid": "until May"},
	}))
	assert.Equal(t, nullOf(coupon{V: 3}), dest.Coupon, "a value with members of these names")
	assert.Equal(t, nullOf(map[string]any{"valid": "until May"}), dest.Extra)
}

// TestAnObjectIsNoText: an object for a text field was stored as Go prints it, map[$ne:x].
func TestAnObjectIsNoText(t *testing.T) {
	type command struct {
		Name  string                    `json:"name"`
		Alias dbfield.NullField[string] `json:"alias"`
		Size  dbfield.NullField[int]    `json:"size"`
	}
	for field, value := range map[string]any{
		"name": map[string]any{"$ne": "x"}, "alias": map[string]any{"$ne": "x"}, "size": map[string]any{"a": true},
	} {
		var dest command
		assert.Error(t, jsonBinder.initStruct(&dest, map[string]any{field: value}), field)
		assert.Equal(t, command{}, dest, field)
	}
	dest := command{Alias: nullOf("old"), Size: nullOf(3)}
	require.NoError(t, jsonBinder.initStruct(&dest, map[string]any{
		"alias": map[string]any{"valid": false}, "size": map[string]any{"valid": nil}}))
	assert.False(t, dest.Alias.Valid)
	assert.False(t, dest.Size.Valid)
}

// TestOneListTakesNoOtherParameterAlong: forms that use the id of a record as the index were read by
// the whole name of a parameter, and an index over the limit left the handler without any.
func TestOneListTakesNoOtherParameterAlong(t *testing.T) {
	read := func(query string) *HTTPRequestScope {
		return NewHTTPRequestScope(httptest.NewRequest(http.MethodGet, "/?"+query, nil))
	}
	scope := read("owner=7&tag=a&tag=b&prices[10452][amount]=5&filter[0][field]=tenant&twice[0][a]=1&twice[0][a]=2&x=1&x[0][a]=2")
	assert.Equal(t, []map[string]string{{"field": "tenant"}}, scope.QueryParamsMap("filter"), "a list that can be read is one")
	assert.Equal(t, []string{"1", "2"}, scope.QueryParams("twice[0][a]"))
	assert.Equal(t, "1", scope.QueryParam("x"))
	assert.Equal(t, "2", scope.QueryParam("x[0][a]"))
	assert.Equal(t, "7", scope.QueryParam("owner"))
	assert.Equal(t, "5", scope.QueryParam("prices[10452][amount]"))
	assert.Equal(t, []string{"a", "b"}, scope.QueryParams("tag"))
	assert.Equal(t, "7", scope.Query().GetString("owner"))
	message, _ := newTestMessage(t, scope.R)
	assert.Error(t, (&QueryParser{message: message}).Parse(&struct{ Owner string }{}), "a DTO is told")

	scope = read("prices[45][amount]=5")
	assert.Equal(t, "5", scope.QueryParam("prices[45][amount]"))
	assert.Equal(t, "5", scope.Query().GetString("prices[45][amount]"))
	assert.Empty(t, scope.QueryParam("prices[46][amount]"))
	assert.Len(t, scope.QueryParamsMap("prices"), 46)
	assert.Empty(t, scope.QueryParam("prices[45][nothing]"))
	assert.Nil(t, read("a=%zz&owner=7").Query(), "that is no query string")
}

// TestAFloatIsANumber: NaN and Inf were bound, and no response with them can be written as JSON.
func TestAFloatIsANumber(t *testing.T) {
	for _, text := range []string{"NaN", "Inf", "-inf", "Infinity"} {
		_, err := resolve(t, func(float64) {}, text)
		var refused *error2.ValidationErrors
		require.ErrorAs(t, err, &refused, text)
	}
	args, err := resolve(t, func(float64) {}, "-1.5e3")
	require.NoError(t, err)
	assert.Equal(t, -1500.0, args[0].Interface())
}

// TestAPathParameterMayHaveATypeOfItsOwn: the route was registered, and every request to it failed.
func TestAPathParameterMayHaveATypeOfItsOwn(t *testing.T) {
	type userID string
	type page int8
	handler := func(userID, page) {}
	require.NoError(t, ValidateHandlerParameters(handler))
	args, err := resolve(t, handler, "u-1", "7")
	require.NoError(t, err)
	assert.Equal(t, userID("u-1"), args[0].Interface())
	assert.Equal(t, page(7), args[1].Interface())

	_, err = resolve(t, handler, "u-1")
	assert.ErrorContains(t, err, "1 parameters", "a route with too few is an error, not a panic")
}
