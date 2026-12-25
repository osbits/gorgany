package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/err"
	"github.com/osbits/gorgany/v2/log"
	"github.com/osbits/gorgany/v2/util"
)

type ApiReturnObject struct {
	Errors     []any
	HttpStatus core.HttpStatus
	Body       any
}

func (thiz *ApiReturnObject) MarshalJSON() ([]byte, error) {
	tmpStruct := struct {
		Status int    `json:"status"`
		Code   string `json:"status_code"`
		Body   any    `json:"body"`
		Errors []any  `json:"errors"`
	}{}

	tmpStruct.Status = thiz.HttpStatus.Status
	tmpStruct.Code = thiz.HttpStatus.Code

	var body any
	var e error

	if thiz.Body != nil {
		rvBody := util.IndirectValue(reflect.ValueOf(thiz.Body))
		body, e = thiz.callBuilderFunc(rvBody, &nesting{})
	}

	if e != nil {
		return nil, e
	}

	tmpStruct.Body = body

	if thiz.Errors != nil {
		tmpStruct.Errors = make([]any, len(thiz.Errors))
	}
	for i, item := range thiz.Errors {
		if item == nil {
			continue
		}
		if tmpStruct.Errors[i], e = thiz.buildBodyOther(reflect.ValueOf(item), &nesting{}); e != nil {
			return nil, e
		}
	}

	return json.Marshal(tmpStruct)
}

func (thiz *ApiReturnObject) AddValidationError(e err.ValidationError) {
	if thiz.HttpStatus != core.ValidationHttpStatus {
		thiz.HttpStatus = core.ValidationHttpStatus
	}
	thiz.Errors = append(thiz.Errors, e)
}

func (thiz *ApiReturnObject) AddError(e any, status core.HttpStatus) {
	thiz.HttpStatus = core.ValidationHttpStatus
	thiz.Errors = append(thiz.Errors, e)
}

func (thiz *ApiReturnObject) SetHttpStatus(status core.HttpStatus) {
	thiz.HttpStatus = status
}

func (thiz *ApiReturnObject) SetBody(body any) {
	thiz.Body = body
}

func (thiz *ApiReturnObject) HasErrors() bool {
	return len(thiz.Errors) > 0
}

// callBuilderFunc builds the body of a value. path is the way to it: a value that contains
// itself is an error, as it is from encoding/json, where it used to overflow the stack and end
// the process.
func (thiz *ApiReturnObject) callBuilderFunc(reflectedValue reflect.Value, path *nesting) (any, error) {
	var body any

	if !reflectedValue.IsValid() {
		log.Log().Warnf("The value passed to the ApiReturnObject is invalid")
		return nil, nil
	}
	if reflectedValue.Kind() == reflect.Struct {
		return thiz.buildBodyElement(reflectedValue, path)
	}

	entered, e := path.enter(reflectedValue)
	if e != nil {
		return nil, e
	}
	defer path.leave(entered)

	if reflectedValue.Kind() == reflect.Slice {
		body, e = thiz.buildBodySlice(reflectedValue, path)
	} else if reflectedValue.Kind() == reflect.Map {
		body, e = thiz.buildBodyMap(reflectedValue, path)
	} else {
		body, e = thiz.buildBodyOther(reflectedValue, path)
	}

	return body, e
}

// buildBodyOther prepares a value that encoding/json writes: a scalar, and also an interface, an
// array, or a pointer in a field. It knows nothing of AllowedFields, so the DTOs in there are
// held to their lists first.
//
// A field hidden that way is written as its zero value. When it has none that can be written,
// the DTO is built here instead, which leaves a hidden field out.
func (thiz *ApiReturnObject) buildBodyOther(value reflect.Value, path *nesting) (any, error) {
	body, cause := restricted(value)
	var noZero *noZeroValueError
	if !errors.As(cause, &noZero) {
		return body, cause
	}

	for value.Kind() == reflect.Interface || value.Kind() == reflect.Pointer {
		value = value.Elem()
	}
	switch value.Kind() {
	case reflect.Struct, reflect.Slice:
		return thiz.callBuilderFunc(value, path)
	case reflect.Array:
		return thiz.buildBodySlice(value, path)
	case reflect.Map:
		if value.Type().Key().Kind() == reflect.String {
			return thiz.callBuilderFunc(value, path)
		}
	}
	return nil, cause
}

func (thiz *ApiReturnObject) buildBodySlice(reflectSlice reflect.Value, path *nesting) ([]any, error) {
	slice := make([]any, 0)
	for i := 0; i < reflectSlice.Len(); i++ {

		var sliceElement any
		var e error

		rElement := util.IndirectValue(reflectSlice.Index(i))
		sliceElement, e = thiz.callBuilderFunc(rElement, path)

		if e != nil {
			return nil, e
		}

		slice = append(slice, sliceElement)
	}
	return slice, nil
}

func (thiz *ApiReturnObject) buildBodyMap(reflectMap reflect.Value, path *nesting) (map[string]any, error) {
	finalMap := make(map[string]any)
	for _, key := range reflectMap.MapKeys() {
		if key.Kind() != reflect.String {
			continue
		}

		value := reflectMap.MapIndex(key)

		rElement := util.IndirectValue(value)
		mapElement, e := thiz.callBuilderFunc(rElement, path)

		if e != nil {
			return nil, e
		}

		finalMap[key.String()] = mapElement
	}
	return finalMap, nil
}

func (thiz *ApiReturnObject) buildBodyElement(element reflect.Value, path *nesting) (any, error) {
	return thiz.buildBodyElementWithin(element, nil, path)
}

// buildBodyElementWithin builds element's body. inherited is the AllowedFields list of the
// struct that inlines element as a plain embedded struct, or nil when no outer list
// restricts it.
//
// A plain embed's fields are promoted into the outer struct, so the outer struct's list is
// the one that governs them. They used to be built with an implicit ["*"]: a DTO declaring
// AllowedFields() []string{"ID", "Nickname"} that embedded its User entity shipped the
// user's email, role and password hash, because the promoted fields never reached the
// allowlist check. An embed that implements LimitedFieldsMarshaller itself still governs
// its own fields, as it always has.
func (thiz *ApiReturnObject) buildBodyElementWithin(element reflect.Value, inherited []string, path *nesting) (any, error) {
	body := make(map[string]any)

	entered, e := path.enter(element)
	if e != nil {
		return nil, e
	}
	defer path.leave(entered)

	// MarshalJSON and AllowedFields may be declared on the pointer, and were not found on the
	// dereferenced value this gets: every field of such a DTO was written.
	element = addressable(element)

	if marshaller, ok := element.Addr().Interface().(json.Marshaler); ok {
		fieldContent, e := marshaller.MarshalJSON()
		if e != nil {
			return nil, e
		}
		return json.RawMessage(fieldContent), nil
	}

	allowedFields := []string{"*"}
	if inherited != nil {
		allowedFields = inherited
	}
	if isLimited(element.Type()) {
		allowedFields = allowedFieldsOf(element)
	}

	if len(allowedFields) == 0 {
		return body, nil
	}

	allows := func(goName string) bool {
		return allowedFields[0] == "*" || util.InArrayFunc(allowedFields, func(el string) bool {
			return strings.EqualFold(el, goName)
		})
	}

	// The names this struct declares at its own depth, computed before anything is
	// written.
	//
	// encoding/json always prefers the shallower field when an inlined embed and an outer
	// field share a wire name. This marshaller wrote in declaration order — an outer field
	// by assignment, an embed by MergeMaps, which overwrites — so whichever came *later*
	// won. With the embed declared first the two agreed by luck; with the outer field
	// first, the embed silently won and a struct's wire output depended on field order in
	// a way encoding/json never does.
	shallowNames := thiz.shallowWireNames(element)

	for i := 0; i < element.NumField(); i++ {
		rvField := element.Field(i)
		rtField := element.Type().Field(i)

		// Unexported fields are never serialised.
		//
		// This includes an *embedded field of unexported type*, whose field name is
		// the lowercase type name. encoding/json does promote the exported fields of
		// such a struct; this marshaller cannot, because it reads values through
		// reflect.Value.Interface(), which panics on any value reached through an
		// unexported field. Skipping is what the pre-v2 code did too, so this is a
		// documented boundary rather than a change: embed an exported type to have
		// its fields inlined. See docs/DIALECTS.md's sibling note in MIGRATION_v2.md.
		if !rtField.IsExported() {
			continue
		}

		tag := parseJSONTag(rtField)

		// `json:"-"` means "never serialise this field". The envelope marshaller
		// does not go through encoding/json — it reflects field by field — and it
		// used to ignore the tag entirely and emit the field under its Go name. A
		// DTO field marked json:"-" to keep a password hash off the wire was
		// therefore serialised anyway. This is the security half of the fix.
		if tag.Skip {
			continue
		}

		// An embed with a list of its own is inlined under that list. A named field of such a
		// type is an ordinary field, built further down; it used to be dropped here.
		//
		// So is an embed with a name in its json tag, as encoding/json has it. The ones whose
		// list this function always found were inlined in spite of the tag, and clients read
		// them that way, so those stay.
		embedType := util.IndirectType(rtField.Type)
		if rtField.Anonymous && embedType.Kind() == reflect.Struct && isLimited(embedType) &&
			(!tag.HasName || rtField.Type.Implements(limitedFieldsType)) {
			embed := util.IndirectValue(rvField)
			if !embed.IsValid() {
				continue // a nil pointer contributes nothing
			}
			nestedElement, e := thiz.buildBodyElement(embed, path)
			if e != nil {
				return nil, e
			}
			// buildBodyElement returns a json.RawMessage instead of a map when the value
			// marshals itself, so this assertion could fail for an embedded type that is
			// both a LimitedFieldsMarshaller and a json.Marshaler. Reached from any response
			// DTO with an embedded struct, which makes it a panic on a response path.
			nestedFields, ok := nestedElement.(map[string]any)
			if !ok {
				return nil, fmt.Errorf(
					"dto: embedded field %s of %s marshals itself, so its fields cannot be "+
						"inlined; give it an explicit json tag to nest it instead",
					rtField.Name, element.Type())
			}
			mergeInlined(body, nestedFields, shallowNames)
			continue
		}

		// An anonymous embedded struct is inlined the way encoding/json inlines
		// it, so its fields appear at this level. Previously only an embedded
		// struct that happened to implement core.LimitedFieldsMarshaller was
		// inlined; every other one was nested under its Go *type* name, producing
		// {"OwnerCardDto": {...}} where encoding/json produces the fields inline.
		//
		// An embedded field with an explicit name in its json tag is NOT inlined,
		// matching encoding/json: the tag names it, so it becomes a real key.
		//
		// Naming the embed itself in AllowedFields (its type name, which is its field
		// name) admits all of its fields. Otherwise each promoted field must be named
		// individually, by its own Go name.
		if rtField.Anonymous && !tag.HasName {
			var embedAllowed []string
			if !allows(rtField.Name) {
				embedAllowed = allowedFields
			}
			if inlined, ok := thiz.inlineEmbedded(rvField, embedAllowed, path); ok {
				nested, e := inlined()
				if e != nil {
					return nil, e
				}
				mergeInlined(body, nested, shallowNames)
				continue
			}
		}

		if !allows(rtField.Name) {
			continue
		}

		// `omitempty` drops an empty value, using encoding/json's own predicate. It used
		// to be ignored entirely, so an empty field shipped as null / "" / 0; then it
		// used reflect.Value.IsZero(), which is a *different* predicate and diverged in
		// both directions. See model.IsEmptyValue.
		if tag.OmitEmpty && IsEmptyValue(rvField) {
			continue
		}

		if nestedValue, e := thiz.callBuilderFunc(rvField, path); e == nil {
			body[tag.Name] = nestedValue
		} else {
			return nil, e
		}
	}

	return body, nil
}

// shallowWireNames collects the wire names element declares at its own depth — every
// exported, non-skipped field that is not an inlined embed.
//
// An embed carrying an explicit json name counts: the tag makes it a real key at this
// depth rather than something to inline, so it wins over a promoted field of the same name
// exactly as encoding/json has it.
func (thiz *ApiReturnObject) shallowWireNames(element reflect.Value) map[string]bool {
	names := make(map[string]bool)

	for i := 0; i < element.NumField(); i++ {
		rtField := element.Type().Field(i)
		if !rtField.IsExported() {
			continue
		}

		tag := parseJSONTag(rtField)
		if tag.Skip {
			continue
		}

		// An anonymous field with no explicit name is a candidate for inlining, so it
		// contributes its *promoted* names rather than one of its own.
		if rtField.Anonymous && !tag.HasName {
			continue
		}

		names[tag.Name] = true
	}

	return names
}

// mergeInlined copies an embed's promoted fields into body, skipping any name the outer
// struct declares at its own depth.
//
// This is the shallower-field-wins rule, applied before the write rather than depending on
// which happened to be written last. It replaces util.MergeMaps at both inlining sites;
// MergeMaps overwrites unconditionally, which is what made the result order-dependent.
func mergeInlined(body map[string]any, promoted map[string]any, shallowNames map[string]bool) {
	for name, value := range promoted {
		if shallowNames[name] {
			continue
		}
		body[name] = value
	}
}

// inlineEmbedded returns a builder for an anonymous embedded struct's fields when
// that struct should be inlined, matching encoding/json's rules: a struct (or a
// non-nil pointer to one) is inlined; anything else — an embedded interface, or an
// embedded named non-struct type — is a normal field. allowed is the outer struct's
// AllowedFields list when it restricts the promoted fields, nil when it does not.
func (thiz *ApiReturnObject) inlineEmbedded(rvField reflect.Value, allowed []string, path *nesting) (func() (map[string]any, error), bool) {
	if util.IndirectType(rvField.Type()).Kind() != reflect.Struct {
		return nil, false
	}

	// A nil embedded pointer contributes nothing, exactly as encoding/json emits
	// nothing for it.
	if rvField.Kind() == reflect.Ptr && rvField.IsNil() {
		return func() (map[string]any, error) { return map[string]any{}, nil }, true
	}

	value := util.IndirectValue(rvField)

	// A type with its own MarshalJSON is not inlined: encoding/json calls the
	// method and uses the whole result.
	if _, ok := value.Interface().(json.Marshaler); ok {
		return nil, false
	}
	if rvField.CanAddr() {
		if _, ok := rvField.Addr().Interface().(json.Marshaler); ok {
			return nil, false
		}
	}

	return func() (map[string]any, error) {
		nested, e := thiz.buildBodyElementWithin(value, allowed, path)
		if e != nil {
			return nil, e
		}
		asMap, ok := nested.(map[string]any)
		if !ok {
			// buildBodyElement returned a json.RawMessage, meaning the embedded
			// type marshals itself. Nothing to inline.
			return nil, fmt.Errorf("cannot inline embedded field of type %s", value.Type())
		}
		return asMap, nil
	}, true
}

// jsonTag is StructTag; parseJSONTag is ParseStructTag bound to the json tag. The
// definitions moved to struct_tag.go when validation errors needed the same tag
// handling to report wire names (B2) — the alternative was a second tag parser that
// could drift from this one.
type jsonTag = StructTag

func parseJSONTag(rtField reflect.StructField) jsonTag {
	return ParseStructTag(rtField, JSONTagName)
}
