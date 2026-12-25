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
	var nested *error2.ValidationErrors
	if errors.As(err, &nested) && nested != nil && len(*nested) > 0 {
		return err
	}

	return newValidationError(sanitizeFieldName(field), "%s", err.Error())
}

// elementError is the error of a list or map one of whose elements could not be bound.
//
// Validation errors are returned as they are, under the name of the list when they have none.
// Catch goes by the type of the error, so wrapped in another one a client's mistake in a JSON
// body was answered with a 500.
func elementError(list string, err error) error {
	var nested *error2.ValidationErrors
	if !errors.As(err, &nested) || nested == nil {
		return fmt.Errorf("failed to process an element: %w", err)
	}
	for i := range *nested {
		if (*nested)[i].Field == "" {
			(*nested)[i].Field = sanitizeFieldName(list)
		}
	}
	return nested
}

// isTimeLikeType reports whether a single value can stand for t: a time.Time, or a struct
// around one. The field is not one that a request must not set, unless it is all t has.
func isTimeLikeType(t reflect.Type) (bool, int, bool) {
	// returns: ok, fieldIndex, directTime
	if t == timeType {
		return true, -1, true
	}
	if t.Kind() != reflect.Struct {
		return false, -1, false
	}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Type != timeType {
			continue
		}
		hidden := model.ParseStructTag(f, model.JSONTagName).Skip || model.ParseStructTag(f, model.SchemeTagName).Skip
		if !hidden || t.NumField() == 1 {
			return true, i, false
		}
	}
	return false, -1, false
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
func setTimeLikeFromValue(field reflect.Value, value any) (bool, error) {
	// Only applicable to struct kinds (including time.Time which is also a struct)
	if field.Kind() != reflect.Struct {
		return false, nil
	}

	ok, idx, direct := isTimeLikeType(field.Type())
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
		inner := field.Field(idx)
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
			inner := field.Field(idx)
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
	inner := field.Field(idx)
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
