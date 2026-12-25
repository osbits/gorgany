package model

import (
	"encoding"
	"encoding/json"
	"errors"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/osbits/gorgany/v2/app/core"
	dbfield "github.com/osbits/gorgany/v2/db/field"
	"github.com/osbits/gorgany/v2/util"
)

// untrackedDepth is how deep a value may nest before what it points to is remembered, to find
// one that contains itself. encoding/json starts at the same depth.
const untrackedDepth = 1000

// nesting is the way from a value down to the one being looked at.
type nesting struct {
	depth int
	seen  map[nestedValue]struct{}
}

type nestedValue struct {
	typ     reflect.Type
	pointer uintptr
	length  int
}

// enter steps into v, and fails when v is already on the way down to itself. The value it
// returns goes to leave.
func (n *nesting) enter(v reflect.Value) (nestedValue, error) {
	n.depth++
	if n.depth <= untrackedDepth {
		return nestedValue{}, nil
	}

	entered := nestedValue{typ: v.Type()}
	switch v.Kind() {
	case reflect.Pointer, reflect.Map:
		entered.pointer = v.Pointer()
	case reflect.Slice:
		entered.pointer, entered.length = v.Pointer(), v.Len()
	case reflect.Struct:
		if v.CanAddr() {
			entered.pointer = v.UnsafeAddr()
		}
	}
	if entered.pointer == 0 {
		return nestedValue{}, nil
	}
	if _, again := n.seen[entered]; again {
		return nestedValue{}, errors.New("dto: a cycle: " + v.Type().String() + " contains itself")
	}
	if n.seen == nil {
		n.seen = make(map[nestedValue]struct{})
	}
	n.seen[entered] = struct{}{}
	return entered, nil
}

func (n *nesting) leave(entered nestedValue) {
	n.depth--
	if entered.pointer != 0 {
		delete(n.seen, entered)
	}
}

var (
	limitedFieldsType = reflect.TypeFor[core.LimitedFieldsMarshaller]()
	jsonMarshalerType = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
)

// restrictChildren zeroes, in every DTO nested in the struct v, the fields that DTO's own
// AllowedFields leaves out. encoding/json knows nothing of the list, so a DTO that kept a
// field to itself in a response of its own gave it away inside another one.
//
// v is a copy the caller owns, and must be addressable. What it points to is copied before it
// is changed, so the application's values are never touched. inPlace says whether encoding/json
// will find v addressable too; see marshalsItself.
func restrictChildren(v reflect.Value, inPlace bool, path *nesting) error {
	for i := 0; i < v.NumField(); i++ {
		field := v.Type().Field(i)
		if !isMarshalled(field) {
			continue
		}
		if err := restrictNested(v.Field(i), inPlace, path); err != nil {
			return err
		}
	}
	return nil
}

func restrictNested(v reflect.Value, inPlace bool, path *nesting) error {
	if !mayHoldDto(v.Type()) {
		return nil
	}
	entered, err := path.enter(v)
	if err != nil {
		return err
	}
	defer path.leave(entered)
	v = settable(v)

	switch v.Kind() {
	case reflect.Struct:
		if isNullField(v.Type()) {
			return restrictNested(v.FieldByName("V"), false, path)
		}
		// A type that marshals itself decides what it writes.
		if marshalsItself(v.Type(), inPlace) {
			return nil
		}
		if isLimited(v.Type()) {
			if err := zeroFieldsNotIn(v, allowedFieldsOf(v)); err != nil {
				return err
			}
		}
		return restrictChildren(v, inPlace, path)

	case reflect.Pointer:
		if v.IsNil() || marshalsItself(v.Type().Elem(), true) && !isNullField(v.Type().Elem()) {
			return nil
		}
		copied := reflect.New(v.Type().Elem())
		copied.Elem().Set(v.Elem())
		if err := restrictNested(copied.Elem(), true, path); err != nil {
			return err
		}
		v.Set(copied.Convert(v.Type()))

	case reflect.Interface:
		if v.IsNil() {
			return nil
		}
		copied := reflect.New(v.Elem().Type()).Elem()
		copied.Set(v.Elem())
		if err := restrictNested(copied, false, path); err != nil {
			return err
		}
		v.Set(copied)

	case reflect.Slice:
		if v.IsNil() || marshalsItself(v.Type(), inPlace) {
			return nil
		}
		copied := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		reflect.Copy(copied, v)
		for i := 0; i < copied.Len(); i++ {
			if err := restrictNested(copied.Index(i), true, path); err != nil {
				return err
			}
		}
		v.Set(copied)

	case reflect.Array:
		if marshalsItself(v.Type(), inPlace) {
			return nil
		}
		for i := 0; i < v.Len(); i++ {
			if err := restrictNested(v.Index(i), inPlace, path); err != nil {
				return err
			}
		}

	case reflect.Map:
		if v.IsNil() || marshalsItself(v.Type(), inPlace) {
			return nil
		}
		copied := reflect.MakeMapWithSize(v.Type(), v.Len())
		for entries := v.MapRange(); entries.Next(); {
			value := reflect.New(v.Type().Elem()).Elem()
			value.Set(entries.Value())
			if err := restrictNested(value, false, path); err != nil {
				return err
			}
			copied.SetMapIndex(entries.Key(), value)
		}
		v.Set(copied)
	}
	return nil
}

// zeroFieldsNotIn zeroes the fields of the struct v that allowed does not name, under the
// envelope's rules (ApiReturnObject): naming an embedded struct admits all of it, a plain
// embed is otherwise held to the outer list field by field, and an embed with a list of its
// own answers to that one. An embed with a name in its json tag is a field like any other.
func zeroFieldsNotIn(v reflect.Value, allowed []string) error {
	if allowsEveryField(allowed) {
		return nil
	}

	for i := 0; i < v.NumField(); i++ {
		field := v.Type().Field(i)
		if !isMarshalled(field) || containsFold(allowed, field.Name) ||
			parseJSONTag(field).HasName && inheritsListOf(v.Type(), i, v.Field(i)) {
			continue
		}
		value := settable(v.Field(i))
		embedded := field.Type
		if embedded.Kind() == reflect.Pointer {
			embedded = embedded.Elem()
		}
		if field.Anonymous && !parseJSONTag(field).HasName &&
			embedded.Kind() == reflect.Struct && !marshalsItself(embedded, true) {
			switch {
			case isLimited(embedded):
			case value.Kind() == reflect.Struct:
				if err := zeroFieldsNotIn(value, allowed); err != nil {
					return err
				}
			case !value.IsNil():
				copied := reflect.New(embedded)
				copied.Elem().Set(value.Elem())
				if err := zeroFieldsNotIn(copied.Elem(), allowed); err != nil {
					return err
				}
				value.Set(copied.Convert(value.Type()))
			}
			continue
		}
		if !zeroIsWritable(field) {
			return &noZeroValueError{v.Type(), field.Name}
		}
		value.SetZero()
	}
	return nil
}

// noZeroValueError is a hidden field that cannot be written as its zero value.
type noZeroValueError struct {
	dto   reflect.Type
	field string
}

func (e *noZeroValueError) Error() string {
	return "dto: " + e.dto.String() + " hides " + e.field + ", whose zero value encoding/json cannot write"
}

type fieldShape struct {
	typ reflect.Type
	tag reflect.StructTag
}

var writableZeros sync.Map // fieldShape to bool

// zeroIsWritable reports whether encoding/json can write a field that holds its zero value. An
// enum whose MarshalText refuses a value it does not know cannot be.
func zeroIsWritable(field reflect.StructField) (writable bool) {
	shape := fieldShape{field.Type, field.Tag}
	if known, ok := writableZeros.Load(shape); ok {
		return known.(bool)
	}
	defer func() {
		if recover() != nil {
			writable = false
		}
		writableZeros.Store(shape, writable)
	}()

	alone := reflect.StructOf([]reflect.StructField{{Name: "Field", Type: field.Type, Tag: field.Tag}})
	_, err := json.Marshal(reflect.New(alone).Interface())
	return err == nil
}

// allowedFieldsOf asks the struct v for its list. A list that cannot be had allows nothing:
// the method may be promoted from an embedded pointer that is nil.
func allowedFieldsOf(v reflect.Value) (allowed []string) {
	defer func() {
		if recover() != nil {
			allowed = nil
		}
	}()

	return v.Addr().Interface().(core.LimitedFieldsMarshaller).AllowedFields()
}

// inheritsListOf reports whether the struct type t has no AllowedFields of its own but the one of
// its embedded field number i, as it has the embed's other methods. That list names the embed's
// fields and not the embed, which would be left out of the response altogether.
//
// A list that t declares itself decides, even one that reads the same as the embed's.
func inheritsListOf(t reflect.Type, i int, embed reflect.Value) bool {
	if !t.Field(i).Anonymous || embed.Kind() == reflect.Pointer && embed.IsNil() {
		return false
	}
	known, ok := listOwners.Load(t)
	if !ok {
		known, _ = listOwners.LoadOrStore(t, embedWithList(t))
	}
	return known.(int) == i
}

var listOwners sync.Map // reflect.Type of a struct to embedWithList of it

// embedWithList returns the number of the embedded field that gives the struct type t its
// AllowedFields, or -1 when t declares it, or has none.
func embedWithList(t reflect.Type) int {
	if !promotesList(t) {
		return -1
	}
	owner, shallowest := -1, maxPromotion
	for i := range t.NumField() {
		if field := t.Field(i); field.Anonymous {
			if depth := listDepth(field.Type, 1); depth < shallowest {
				owner, shallowest = i, depth
			}
		}
	}
	if owner < 0 || !isLimited(util.IndirectType(t.Field(owner).Type)) {
		return -1
	}
	return owner
}

// maxPromotion ends the search in a struct that embeds a pointer to itself.
const maxPromotion = 16

// listDepth returns how deep the AllowedFields that t has is declared, when t is at depth, or
// maxPromotion when it has none. Go promotes the shallowest one.
func listDepth(t reflect.Type, depth int) int {
	t = util.IndirectType(t)
	if _, ok := listMethod(t); !ok || depth >= maxPromotion {
		return maxPromotion
	}
	if t.Kind() != reflect.Struct || !promotesList(t) {
		return depth
	}
	shallowest := maxPromotion
	for i := range t.NumField() {
		if field := t.Field(i); field.Anonymous {
			shallowest = min(shallowest, listDepth(field.Type, depth+1))
		}
	}
	return shallowest
}

// listMethod returns the AllowedFields of t, or of the pointer to it.
func listMethod(t reflect.Type) (reflect.Method, bool) {
	if method, ok := t.MethodByName("AllowedFields"); ok {
		return method, true
	}
	return reflect.PointerTo(t).MethodByName("AllowedFields")
}

// promotesList reports whether the AllowedFields of the struct type t is one the compiler made to
// call the method of an embedded field.
//
// reflect does not tell, but the position of its code does: "<autogenerated>" instead of a file.
// All of the code is looked at, since the method it calls may be inlined at its beginning.
func promotesList(t reflect.Type) bool {
	method, ok := listMethod(t)
	if !ok {
		return false
	}
	entry := method.Func.Pointer()
	for pc := entry; ; pc++ {
		code := runtime.FuncForPC(pc)
		if code == nil || code.Entry() != entry {
			return false
		}
		if file, _ := code.FileLine(pc); file == "<autogenerated>" {
			return true
		}
	}
}

// isLimited reports whether the struct type t declares an AllowedFields list, on the value or
// on the pointer.
func isLimited(t reflect.Type) bool {
	return reflect.PointerTo(t).Implements(limitedFieldsType)
}

// addressable returns v, or a copy of it that has an address. A method declared on the pointer,
// AllowedFields or MarshalJSON, can only be found on such a value.
func addressable(v reflect.Value) reflect.Value {
	if v.CanAddr() {
		return v
	}
	copied := reflect.New(v.Type()).Elem()
	copied.Set(v)
	return copied
}

// settable returns v in a form reflection lets go of. An embedded struct of unexported type is
// the one value that needs it: encoding/json writes its exported fields, and reflection refuses
// to replace it. v is always part of a copy this file made, so writing to it is safe.
func settable(v reflect.Value) reflect.Value {
	if v.CanSet() || !v.CanAddr() {
		return v
	}
	return reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem()
}

// restricted returns what encoding/json has to write for v, with every nested DTO keeping to its
// list: a copy of v, or the finished JSON when a hidden field has no zero value to stand for it.
func restricted(v reflect.Value) (any, error) {
	copied := reflect.New(v.Type()).Elem()
	copied.Set(v)
	err := restrictNested(copied, false, &nesting{})
	var noZero *noZeroValueError
	if errors.As(err, &noZero) {
		return writeNested(v, false, &nesting{})
	}
	if err != nil {
		return nil, err
	}
	return copied.Interface(), nil
}

// isMarshalled reports whether encoding/json looks at a field: an exported one, or an embedded
// struct of unexported type, whose exported fields it promotes. A field tagged "-" is not
// followed, so a cycle the DTO keeps out of the response that way does no harm.
func isMarshalled(field reflect.StructField) bool {
	if !field.IsExported() {
		embedded := field.Type
		if embedded.Kind() == reflect.Pointer {
			embedded = embedded.Elem()
		}
		if !field.Anonymous || embedded.Kind() != reflect.Struct {
			return false
		}
	}
	return !parseJSONTag(field).Skip
}

// marshalsItself reports whether encoding/json will call a method of t instead of writing its
// fields. A method declared on the pointer is only called on a value that has an address, which
// one held by an interface or a map has not: there the fields are written, and have to be
// restricted.
func marshalsItself(t reflect.Type, inPlace bool) bool {
	if t.Implements(jsonMarshalerType) || t.Implements(textMarshalerType) {
		return true
	}
	pointer := reflect.PointerTo(t)
	return inPlace && (pointer.Implements(jsonMarshalerType) || pointer.Implements(textMarshalerType))
}

var nullFieldPackage = reflect.TypeFor[dbfield.NullField[int]]().PkgPath()

// isNullField reports whether t is a field.NullField. It marshals itself, by giving encoding/json
// the value it holds, so a DTO in it has to be held to its list like any other.
func isNullField(t reflect.Type) bool {
	return t.Kind() == reflect.Struct && t.PkgPath() == nullFieldPackage && strings.HasPrefix(t.Name(), "NullField[")
}

// mayHoldDto reports whether a value of type t can hold a struct at all, which spares copying
// a []byte or a map of strings.
func mayHoldDto(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Struct, reflect.Interface:
		return true
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		// A type may be defined in terms of itself (type tree []tree), so one level is
		// looked through here and the rest when it is reached.
		switch t.Elem().Kind() {
		case reflect.Struct, reflect.Interface, reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			return true
		}
	}
	return false
}
