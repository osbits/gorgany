package model

import (
	"encoding"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/osbits/gorgany/v2/app/core"
)

// maxNestedDepth is how deep a DTO may nest. encoding/json starts looking for a pointer cycle
// at the same depth, so only a value it would refuse as well gets here.
const maxNestedDepth = 1000

var (
	limitedFieldsType = reflect.TypeFor[core.LimitedFieldsMarshaller]()
	jsonMarshalerType = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
)

// restrictChildren zeroes, in every DTO nested in the struct v, the fields that DTO's own
// AllowedFields leaves out. encoding/json knows nothing of the list, so a DTO that kept a
// field to itself in a response of its own gave it away inside another one.
//
// v is a copy the caller owns, and must be settable. What it points to is copied before it is
// changed, so the application's values are never touched.
func restrictChildren(v reflect.Value, depth int) error {
	for i := 0; i < v.NumField(); i++ {
		field := v.Type().Field(i)
		if !isMarshalled(field) {
			continue
		}
		if err := restrictNested(v.Field(i), depth+1); err != nil {
			return err
		}
	}
	return nil
}

func restrictNested(v reflect.Value, depth int) error {
	if !mayHoldDto(v.Type()) {
		return nil
	}
	if depth > maxNestedDepth {
		return errors.New("dto: nested too deeply, or a cycle: " + v.Type().String())
	}

	switch v.Kind() {
	case reflect.Struct:
		// A type that marshals itself decides what it writes.
		if marshalsItself(v.Type()) {
			return nil
		}
		if reflect.PointerTo(v.Type()).Implements(limitedFieldsType) {
			zeroFieldsNotIn(v, allowedFieldsOf(v))
		}
		return restrictChildren(v, depth)

	case reflect.Pointer:
		if v.IsNil() {
			return nil
		}
		if !v.CanSet() {
			// An embedded pointer to an unexported type. encoding/json writes its exported
			// fields, and reflection cannot replace the pointer with one to a copy.
			if v.Type().Implements(limitedFieldsType) {
				return errors.New("dto: cannot restrict the embedded " + v.Type().String() +
					"; embed it by value or export its type")
			}
			return nil
		}
		copied := reflect.New(v.Type().Elem())
		copied.Elem().Set(v.Elem())
		if err := restrictNested(copied.Elem(), depth+1); err != nil {
			return err
		}
		v.Set(copied.Convert(v.Type()))

	case reflect.Interface:
		if v.IsNil() || !v.CanSet() {
			return nil
		}
		copied := reflect.New(v.Elem().Type()).Elem()
		copied.Set(v.Elem())
		if err := restrictNested(copied, depth+1); err != nil {
			return err
		}
		v.Set(copied)

	case reflect.Slice:
		if v.IsNil() || marshalsItself(v.Type()) {
			return nil
		}
		copied := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		reflect.Copy(copied, v)
		for i := 0; i < copied.Len(); i++ {
			if err := restrictNested(copied.Index(i), depth+1); err != nil {
				return err
			}
		}
		v.Set(copied)

	case reflect.Array:
		if marshalsItself(v.Type()) {
			return nil
		}
		for i := 0; i < v.Len(); i++ {
			if err := restrictNested(v.Index(i), depth+1); err != nil {
				return err
			}
		}

	case reflect.Map:
		if v.IsNil() || marshalsItself(v.Type()) {
			return nil
		}
		copied := reflect.MakeMapWithSize(v.Type(), v.Len())
		for entries := v.MapRange(); entries.Next(); {
			value := reflect.New(v.Type().Elem()).Elem()
			value.Set(entries.Value())
			if err := restrictNested(value, depth+1); err != nil {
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
// own answers to that one.
func zeroFieldsNotIn(v reflect.Value, allowed []string) {
	if allowsEveryField(allowed) {
		return
	}

	for i := 0; i < v.NumField(); i++ {
		field := v.Type().Field(i)
		if !isMarshalled(field) || containsFold(allowed, field.Name) {
			continue
		}
		if field.Anonymous && field.Type.Kind() == reflect.Struct && !marshalsItself(field.Type) {
			if !reflect.PointerTo(field.Type).Implements(limitedFieldsType) {
				zeroFieldsNotIn(v.Field(i), allowed)
			}
			continue
		}
		if embedded := v.Field(i); field.Anonymous && field.Type.Kind() == reflect.Pointer &&
			field.Type.Elem().Kind() == reflect.Struct && !marshalsItself(field.Type) &&
			!embedded.IsNil() && embedded.CanSet() {
			if !field.Type.Implements(limitedFieldsType) {
				copied := reflect.New(field.Type.Elem())
				copied.Elem().Set(embedded.Elem())
				zeroFieldsNotIn(copied.Elem(), allowed)
				embedded.Set(copied)
			}
			continue
		}
		if v.Field(i).CanSet() {
			v.Field(i).SetZero()
		}
	}
}

// allowedFieldsOf asks the struct v for its list. A list that cannot be had allows nothing:
// the method may be promoted from an embedded pointer that is nil.
func allowedFieldsOf(v reflect.Value) (allowed []string) {
	defer func() {
		if recover() != nil {
			allowed = nil
		}
	}()

	pointer := v.Addr()
	if !pointer.CanInterface() {
		// An embedded struct of unexported type, which reflection may not hand out.
		pointer = reflect.New(v.Type())
	}
	return pointer.Interface().(core.LimitedFieldsMarshaller).AllowedFields()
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

func marshalsItself(t reflect.Type) bool {
	pointer := reflect.PointerTo(t)
	return pointer.Implements(jsonMarshalerType) || pointer.Implements(textMarshalerType) ||
		t.Implements(jsonMarshalerType) || t.Implements(textMarshalerType)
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
