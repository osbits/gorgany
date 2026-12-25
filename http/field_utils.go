package http

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	error2 "github.com/osbits/gorgany/v2/err"
	"github.com/osbits/gorgany/v2/model"
)

// sanitizeFieldName removes potentially dangerous characters from field names
func sanitizeFieldName(name string) string {
	var result []rune
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			result = append(result, r)
		}
	}
	return string(result)
}

// fieldParseError attaches a field name to a parse failure so it survives as structured
// data rather than as prose inside a message.
//
// Both body parsers used to write
//
//	return fmt.Errorf("failed to process field %s: %w", key, err)
//
// which is where the field name went to die: the name was known right there, and putting it
// in the message meant the only way to get it back out was to read English. Everything
// downstream then reported the failure as field "GeneralError" (G2), so a client could not
// map it to the input it sent — the exact problem B2 set out to fix.
//
// An inner *ValidationErrors passes through untouched. It already names its fields, and more
// precisely than this level can: a nested DTO knows its own path, where the caller only
// knows the key it was iterating.
func fieldParseError(field string, err error) error {
	if nested := validationErrorsIn(err); nested != nil {
		return nested
	}

	return newValidationError(sanitizeFieldName(field), "%s", err.Error())
}

// elementError is the error of a list or map one of whose elements could not be bound.
//
// Validation errors are returned as they are, under the name of the list when they have none.
// Catch goes by the type of the error, so wrapped in another one a client's mistake in a JSON
// body was answered with a 500.
func elementError(list string, err error) error {
	nested := validationErrorsIn(err)
	if nested == nil {
		return fmt.Errorf("failed to process an element: %w", err)
	}
	for i := range *nested {
		if (*nested)[i].Field == "" {
			(*nested)[i].Field = sanitizeFieldName(list)
		}
	}
	return nested
}

// validationErrorsIn returns the validation errors err is or wraps, nil if there are none. A single
// one may be passed as a value, and unwraps to an empty list, which says nothing to the client.
func validationErrorsIn(err error) *error2.ValidationErrors {
	var list *error2.ValidationErrors
	if errors.As(err, &list) && list != nil && len(*list) > 0 {
		return list
	}
	var value error2.ValidationErrors
	if errors.As(err, &value) && len(value) > 0 {
		return &value
	}
	var one error2.ValidationError
	if errors.As(err, &one) {
		return &error2.ValidationErrors{one}
	}
	var pointer *error2.ValidationError
	if errors.As(err, &pointer) && pointer != nil {
		return &error2.ValidationErrors{*pointer}
	}
	return nil
}

// isTimeLikeType reports whether a single value can stand for t: a time.Time, or a struct around
// one, and which field the time is in. tag is the one the request is bound by.
//
// A time the tag hides from requests does not count when t has another field a request may set:
// that is a DTO with a timestamp of its own, not a date with some extras.
func isTimeLikeType(t reflect.Type, tag string) (ok bool, index []int, direct bool) {
	if t == timeType {
		return true, nil, true
	}
	if t.Kind() != reflect.Struct {
		return false, nil, false
	}
	hidden, others := -1, false
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		skipped := model.ParseStructTag(f, tag).Skip
		switch {
		case f.Type == timeType && !skipped:
			return true, []int{i}, false
		case f.Type == timeType && hidden < 0:
			hidden = i
		case f.IsExported() && !skipped:
			others = true
		}
	}
	if hidden >= 0 && !others {
		return true, []int{hidden}, false
	}
	// model.DateLocal is a struct around a struct around a time.
	if t.NumField() == 1 && t.Field(0).Anonymous {
		if ok, inner, direct := isTimeLikeType(t.Field(0).Type, tag); ok && !direct {
			return true, append([]int{0}, inner...), false
		}
	}
	return false, nil, false
}

// parseTimeString tries multiple formats commonly used in the project and RFC standards
func parseTimeString(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	var t time.Time
	var err error
	// Try project-wide formats first
	layouts := []string{
		core.GlobalDateTimeFormat,
		core.GlobalDateFormat,
		time.RFC3339,
		time.RFC3339Nano,
	}
	for _, layout := range layouts {
		t, err = time.Parse(layout, s)
		if err == nil {
			return t, nil
		}
	}
	return time.Time{}, err
}

// setTimeLikeFromValue attempts to set a struct field of time-like type from a string value
// Returns true if the field was recognized as time-like and set (or cleared), false otherwise.
func setTimeLikeFromValue(field reflect.Value, value any, tag string) (bool, error) {
	// Only applicable to struct kinds (including time.Time which is also a struct)
	if field.Kind() != reflect.Struct {
		return false, nil
	}

	ok, index, direct := isTimeLikeType(field.Type(), tag)
	if !ok {
		return false, nil
	}

	// An object is bound member by member. A DTO with a date among its fields is no date.
	if _, isObject := asObject(value); isObject && !direct {
		return false, nil
	}

	// Accept only string inputs for time parsing; nil or empty string resets to zero time
	if value == nil {
		// zero out the time-like field
		if direct {
			field.Set(reflect.Zero(field.Type()))
			return true, nil
		}
		// wrapper with inner time.Time
		inner := field.FieldByIndex(index)
		if inner.CanSet() {
			inner.Set(reflect.Zero(inner.Type()))
		}
		return true, nil
	}

	strVal, okCast := value.(string)
	if !okCast {
		// In JSON maps may provide non-string; attempt to format
		strVal = strings.TrimSpace(strings.Trim(fmt.Sprintf("%v", value), `"`))
	}
	if strVal == "" {
		if direct {
			field.Set(reflect.Zero(field.Type()))
		} else {
			inner := field.FieldByIndex(index)
			if inner.CanSet() {
				inner.Set(reflect.Zero(inner.Type()))
			}
		}
		return true, nil
	}

	t, err := parseTimeString(strVal)
	if err != nil {
		return true, err
	}

	if direct {
		field.Set(reflect.ValueOf(t))
		return true, nil
	}
	inner := field.FieldByIndex(index)
	if inner.CanSet() {
		inner.Set(reflect.ValueOf(t))
	}
	return true, nil
}

// objectBinder is a type that builds itself from the whole object a request sends for it,
// because its fields only make sense, or can only be checked, together.
type objectBinder interface {
	BindRequestObject(object map[string]any) error
}

// bindObject hands value to a field that is an objectBinder, and reports whether it was one.
func bindObject(field reflect.Value, key string, value any) (bool, error) {
	object, ok := asObject(value)
	if !ok || !field.CanAddr() || !field.Addr().CanInterface() {
		return false, nil
	}
	binder, ok := field.Addr().Interface().(objectBinder)
	if !ok {
		return false, nil
	}
	plain, err := plainValue(object)
	if err != nil {
		return true, newValidationError(key, "%v", err)
	}
	if err := binder.BindRequestObject(plain.(map[string]any)); err != nil {
		return true, newValidationError(key, "%v", err)
	}
	return true, nil
}
