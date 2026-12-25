package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sync"

	"github.com/osbits/gorgany/v2/app/core"
	error2 "github.com/osbits/gorgany/v2/err"
	"github.com/osbits/gorgany/v2/model"
	"github.com/osbits/gorgany/v2/util"
)

const (
	// Maximum allowed size of JSON input in bytes
	maxJSONSize = 10 * 1024 * 1024 // 10MB
	// Maximum allowed nesting depth of JSON structures
	maxJSONDepth = 32
)

// typeCache stores reflection information for types to avoid repeated lookups.
//
// It is keyed by type *and* tag name. It used to be keyed by type alone while the JSON
// parser built its field map from `json` tags and the query and multipart parsers from
// `scheme` tags, so a DTO bound both ways got whichever map was built first: a `json:"-"`
// field could become bindable from a JSON body because the query parser had cached a map
// in which it was named.
var typeCache = struct {
	sync.RWMutex
	m map[typeCacheKey]*typeInfo
}{
	m: make(map[typeCacheKey]*typeInfo),
}

type typeCacheKey struct {
	t   reflect.Type
	tag string
}

// typeInfo stores cached reflection information for a type
type typeInfo struct {
	// fields maps a wire name to its struct field. Each field's Index is the full path
	// from the outer struct, through any embedded structs, so a promoted field is bound
	// where it lives rather than wherever FieldByName finds a field of the same Go name.
	fields      map[string]reflect.StructField
	bindMethods map[string]reflect.Method
}

// field returns the settable field that key binds to in v, allocating nil embedded
// pointers on the way. ok is false when key names no bindable field, or when it lives
// behind a nil embedded pointer that cannot be allocated (an unexported embed).
func (info *typeInfo) field(v reflect.Value, key string) (reflect.Value, bool) {
	structField, ok := info.fields[key]
	if !ok {
		return reflect.Value{}, false
	}

	for _, i := range structField.Index {
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				if !v.CanSet() {
					return reflect.Value{}, false
				}
				v.Set(reflect.New(v.Type().Elem()))
			}
			v = v.Elem()
		}
		v = v.Field(i)
	}

	return v, true
}

// getTypeInfo returns cached reflection information for a type
func getTypeInfo(t reflect.Type, fieldNameByTag string) *typeInfo {
	indirectT := util.IndirectType(t)
	key := typeCacheKey{t: t, tag: fieldNameByTag}

	typeCache.RLock()
	if info, ok := typeCache.m[key]; ok {
		typeCache.RUnlock()
		return info
	}
	typeCache.RUnlock()

	typeCache.Lock()
	defer typeCache.Unlock()

	// Double-check after acquiring write lock
	if info, ok := typeCache.m[key]; ok {
		return info
	}

	info := &typeInfo{
		fields:      make(map[string]reflect.StructField),
		bindMethods: make(map[string]reflect.Method),
	}

	if indirectT.Kind() == reflect.Struct {
		addStructFields(indirectT, fieldNameByTag, nil, info.fields, map[reflect.Type]bool{})

		for i := 0; i < t.NumMethod(); i++ {
			method := t.Method(i)
			if len(method.Name) > 4 && method.Name[:4] == "Bind" {
				fieldName := method.Name[4:]
				info.bindMethods[fieldName] = method
			}
		}
	}

	typeCache.m[key] = info
	return info
}

// addStructFields collects the fields of structType that a request may bind, keyed by
// wire name, with tag semantics matching encoding/json:
//
//   - `-` means the field is never bound, and an embedded struct tagged `-` contributes
//     none of its fields. This used to be read as the literal wire name "-", so a field
//     tagged `json:"-"` to keep it out of client input (a role, an owner id) was bound
//     from any body carrying the key "-", and an embed tagged `-` was walked anyway;
//   - `-,` names the field "-";
//   - a tag with no name part (`json:",omitempty"`) falls back to the default name
//     instead of binding the field under the empty key.
//
// A shallower field wins over a promoted one of the same wire name. index is the path
// from the outermost struct to structType, and visiting stops a struct that embeds a
// pointer to itself from recursing forever.
func addStructFields(
	structType reflect.Type,
	tagName string,
	index []int,
	fieldsMap map[string]reflect.StructField,
	visiting map[reflect.Type]bool,
) {
	if visiting[structType] {
		return
	}
	visiting[structType] = true
	defer delete(visiting, structType)

	type embeddedStruct struct {
		t     reflect.Type
		index []int
	}
	embeddedFields := make([]embeddedStruct, 0)

	for i := 0; i < structType.NumField(); i++ {
		field := structType.Field(i)

		tag := model.ParseStructTag(field, tagName)
		if tag.Skip {
			continue
		}

		fieldIndex := append(append(make([]int, 0, len(index)+1), index...), i)

		if field.Anonymous {
			embeddedType := field.Type
			if embeddedType.Kind() == reflect.Pointer {
				embeddedType = embeddedType.Elem()
			}

			if embeddedType.Kind() == reflect.Struct {
				embeddedFields = append(embeddedFields, embeddedStruct{t: embeddedType, index: fieldIndex})
			}

			continue
		}

		fieldName := util.CamelCase(field.Name)
		if tag.HasName {
			fieldName = tag.Name
		}

		if _, ok := fieldsMap[fieldName]; ok {
			continue
		}

		field.Index = fieldIndex
		fieldsMap[fieldName] = field
	}

	for _, embedded := range embeddedFields {
		addStructFields(embedded.t, tagName, embedded.index, fieldsMap, visiting)
	}
}

// newValidationError creates a ValidationErrors with a single error entry
func newValidationError(field string, format string, args ...interface{}) *error2.ValidationErrors {
	return &error2.ValidationErrors{
		error2.ValidationError{
			Field: field,
			Err:   fmt.Sprintf(format, args...),
		},
	}
}

// JsonParser handles custom JSON unmarshaling with support for special types and behaviors
// such as custom field binding methods and domain object loading.
type JsonParser struct {
	message core.HttpMessage
}

// Parse decodes the request body into dest.
//
// A body that cannot be parsed at all returns *err.InputBodyParseError, which the
// framework's error handler answers with 400. A body that parses but holds a value a
// field cannot accept returns *err.ValidationErrors, answered with 422. That split is
// the point of B3: InputBodyParseError had zero call sites while http/error.go and the
// fixture app both registered handlers for it, so app authors reasonably believed it was
// the hook for malformed bodies. It was not — every parse failure arrived as
// ValidationErrors, and a syntax error arrived as an *empty* one (see below), which the
// validation handler turned into a 301 redirect to the referer.
func (p *JsonParser) Parse(dest interface{}) error {
	body, err := p.message.Request().Body()
	if err != nil {
		return error2.NewInputBodyParseError("", core.ApplicationJson.String(),
			fmt.Errorf("failed to read request body: %w", err))
	}

	if len(body) == 0 {
		return nil
	}

	// Check input size
	if len(body) > maxJSONSize {
		return error2.NewInputBodyParseError(string(body), core.ApplicationJson.String(),
			fmt.Errorf("body is %d bytes, over the %d-byte limit", len(body), maxJSONSize))
	}

	// Check JSON depth
	if err := p.checkJSONDepth(body); err != nil {
		return err
	}

	inputMap, err := decodeObject(body)
	if err != nil {
		// This used to switch on errors.Is(err, &json.SyntaxError{}) and
		// errors.Is(err, &json.UnmarshalTypeError{}). errors.Is compares with == for a
		// type that implements no Is method, and both operands were freshly allocated
		// pointers, so neither case could ever match. Every malformed body fell to the
		// default branch, which produced an empty ValidationErrors — a non-nil error
		// with no entries, which processValidationErrors answered with a 301 redirect
		// to the Referer. errors.As is the call that works.
		var syntaxError *json.SyntaxError
		if errors.As(err, &syntaxError) {
			return error2.NewInputBodyParseError(string(body), core.ApplicationJson.String(),
				fmt.Errorf("invalid JSON syntax at byte %d: %w", syntaxError.Offset, err))
		}

		// Unmarshalling into map[string]interface{} accepts any JSON *object*, so this
		// fires when the body is a top-level array, string, number or boolean.
		var typeError *json.UnmarshalTypeError
		if errors.As(err, &typeError) {
			return error2.NewInputBodyParseError(string(body), core.ApplicationJson.String(),
				fmt.Errorf("body must be a JSON object, got %s: %w", typeError.Value, err))
		}

		return error2.NewInputBodyParseError(string(body), core.ApplicationJson.String(), err)
	}

	return jsonBinder.initStruct(dest, inputMap)
}

// decodeObject decodes a JSON object with its numbers as they were written.
func decodeObject(body []byte) (map[string]any, error) {
	object := make(map[string]any)
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	err := decoder.Decode(&object)
	if err == nil {
		if _, err = decoder.Token(); err == io.EOF {
			return object, nil
		}
	}

	// The errors of json.Unmarshal say more, and it does not accept anything after the object.
	if invalid := json.Unmarshal(body, &map[string]any{}); invalid != nil {
		return nil, invalid
	}
	return nil, err
}

// checkJSONDepth verifies that the JSON input doesn't exceed the maximum allowed nesting depth
func (p *JsonParser) checkJSONDepth(body []byte) error {
	var depth int
	var inString bool
	var escape bool

	for i := 0; i < len(body); i++ {
		c := body[i]
		if escape {
			escape = false
			continue
		}

		if c == '\\' {
			escape = true
			continue
		}

		if c == '"' && !escape {
			inString = !inString
			continue
		}

		if !inString {
			switch c {
			case '{', '[':
				depth++
				if depth > maxJSONDepth {
					// A refusal to parse, not a field-level complaint: there is no
					// field to name, and the caller gets 400 rather than 422.
					return error2.NewInputBodyParseError(string(body), core.ApplicationJson.String(),
						fmt.Errorf("nesting exceeds the %d-level limit", maxJSONDepth))
				}
			case '}', ']':
				depth--
			}
		}
	}

	return nil
}
