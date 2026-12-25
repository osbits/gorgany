package model

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
)

// writeNested writes v the way encoding/json does, with every DTO in it held to its list.
//
// restrictNested does that by handing encoding/json a copy in which a hidden field holds its
// zero value. An enum may refuse to write that one, and then this takes over, because a field
// can only be left out of a value of a fixed type by writing the value here. Everything else
// comes out the same, so a response does not change its shape with what is in it.
//
// v is only read. inPlace says whether encoding/json would find v addressable; see
// marshalsItself.
func writeNested(v reflect.Value, inPlace bool, path *nesting) (json.RawMessage, error) {
	if isNullField(v.Type()) && v.FieldByName("Valid").Bool() {
		return writeNested(v.FieldByName("V"), false, path)
	}
	if !mayHoldDto(v.Type()) || v.Kind() != reflect.Pointer && marshalsItself(v.Type(), inPlace) {
		return writeAlone(v, inPlace)
	}
	entered, err := path.enter(v)
	if err != nil {
		return nil, err
	}
	defer path.leave(entered)

	switch v.Kind() {
	case reflect.Struct:
		v = addressable(v)
		allowed := []string{"*"}
		if isLimited(v.Type()) {
			allowed = allowedFieldsOf(v)
		}
		return writeStruct(v, allowed, inPlace, path)

	case reflect.Pointer:
		if v.IsNil() || marshalsItself(v.Type().Elem(), true) && !isNullField(v.Type().Elem()) {
			return writeAlone(v, inPlace)
		}
		return writeNested(v.Elem(), true, path)

	case reflect.Interface:
		if v.IsNil() {
			return writeAlone(v, inPlace)
		}
		return writeNested(v.Elem(), false, path)

	case reflect.Map:
		if v.IsNil() {
			return writeAlone(v, inPlace)
		}
		written := reflect.MakeMapWithSize(reflect.MapOf(v.Type().Key(), reflect.TypeFor[json.RawMessage]()), v.Len())
		for entries := v.MapRange(); entries.Next(); {
			value, err := writeNested(entries.Value(), false, path)
			if err != nil {
				return nil, err
			}
			written.SetMapIndex(entries.Key(), reflect.ValueOf(value))
		}
		return json.Marshal(written.Interface())

	default: // a slice or an array, by mayHoldDto
		if v.Kind() == reflect.Slice {
			if v.IsNil() {
				return writeAlone(v, inPlace)
			}
			inPlace = true
		}
		var list bytes.Buffer
		list.WriteByte('[')
		for i := 0; i < v.Len(); i++ {
			if i > 0 {
				list.WriteByte(',')
			}
			item, err := writeNested(v.Index(i), inPlace, path)
			if err != nil {
				return nil, err
			}
			list.Write(item)
		}
		list.WriteByte(']')
		return list.Bytes(), nil
	}
}

// writeAlone writes a value that needs no restricting.
func writeAlone(v reflect.Value, inPlace bool) (json.RawMessage, error) {
	if inPlace {
		copied := reflect.New(v.Type())
		copied.Elem().Set(v)
		v = copied
	}
	return json.Marshal(v.Interface())
}

// member is a field on its way into a JSON object. One that is left out has no value, and still
// hides a field of the same name further down.
type member struct {
	name   string
	value  json.RawMessage
	depth  int
	tagged bool
}

// writeStruct writes the struct v, which must be addressable, with the fields allowed names. A
// field it does not name is written as its zero value, or left out when that cannot be written.
func writeStruct(v reflect.Value, allowed []string, inPlace bool, path *nesting) (json.RawMessage, error) {
	members, err := structMembers(v, allowed, inPlace, 0, path)
	if err != nil {
		return nil, err
	}

	var object bytes.Buffer
	object.WriteByte('{')
	for i, field := range members {
		if field.value == nil || !dominates(members, i) {
			continue
		}
		if object.Len() > 1 {
			object.WriteByte(',')
		}
		name, err := json.Marshal(field.name)
		if err != nil {
			return nil, err
		}
		object.Write(name)
		object.WriteByte(':')
		object.Write(field.value)
	}
	object.WriteByte('}')
	return object.Bytes(), nil
}

// dominates reports whether encoding/json writes members[i] rather than another field of its
// name: the one nested least, then the only one with a tag, and none when that leaves several.
func dominates(members []member, i int) bool {
	for j, other := range members {
		if i == j || other.name != members[i].name || other.depth > members[i].depth {
			continue
		}
		if other.depth < members[i].depth || other.tagged || !members[i].tagged {
			return false
		}
	}
	return true
}

func structMembers(v reflect.Value, allowed []string, inPlace bool, depth int, path *nesting) ([]member, error) {
	var members []member
	for i := 0; i < v.NumField(); i++ {
		field := v.Type().Field(i)
		if !isMarshalled(field) {
			continue
		}
		value := settable(v.Field(i))
		tag := parseJSONTag(field)
		admitted := allowsEveryField(allowed) || containsFold(allowed, field.Name)

		embedded := field.Type
		if embedded.Kind() == reflect.Pointer {
			embedded = embedded.Elem()
		}
		if field.Anonymous && !tag.HasName && embedded.Kind() == reflect.Struct {
			promoted, err := promotedMembers(value, allowed, admitted, inPlace, depth+1, path)
			if err != nil {
				return nil, err
			}
			members = append(members, promoted...)
			continue
		}

		// The field is written by itself, in a struct of one, which leaves its tag to
		// encoding/json. A stand-in takes the place of a value that is written here.
		alone := reflect.StructField{Name: field.Name, Type: field.Type, Tag: field.Tag}
		if !field.IsExported() {
			alone.Name = "Field"
		}
		var nested json.RawMessage
		omitted := false
		switch {
		case !admitted && !zeroIsWritable(field):
			omitted = true
		case !admitted:
			value = reflect.Zero(field.Type)
		case mayHoldDto(field.Type):
			if omitted = isOmitted(value, field, tag); omitted {
				break
			}
			var err error
			if nested, err = writeNested(value, inPlace, path); err != nil {
				return nil, err
			}
			alone.Type, value = reflect.TypeFor[json.RawMessage](), reflect.ValueOf(json.RawMessage("0"))
		}

		written := member{name: tag.Name, depth: depth, tagged: tag.HasName}
		if !omitted {
			object := reflect.New(reflect.StructOf([]reflect.StructField{alone}))
			object.Elem().Field(0).Set(value)
			raw, err := writeAlone(object.Elem(), inPlace)
			if err != nil {
				return nil, err
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				return nil, err
			}
			for name, value := range fields { // one, or none if it is empty
				written.name, written.value = name, value
			}
			if nested != nil {
				written.value = nested
			}
		}
		members = append(members, written)
	}
	return members, nil
}

// promotedMembers returns the fields of an embedded struct: under its own list when it has one,
// all of them when the outer list names the embed, and by the outer list otherwise.
func promotedMembers(embed reflect.Value, allowed []string, admitted, inPlace bool, depth int, path *nesting) ([]member, error) {
	if embed.Kind() == reflect.Pointer {
		if embed.IsNil() {
			return absentMembers(embed.Type().Elem(), depth, nil), nil
		}
		embed, inPlace = embed.Elem(), true
	}
	entered, err := path.enter(embed)
	if err != nil {
		return nil, err
	}
	defer path.leave(entered)

	if isLimited(embed.Type()) {
		allowed = allowedFieldsOf(embed)
	} else if admitted {
		allowed = []string{"*"}
	}
	return structMembers(embed, allowed, inPlace, depth, path)
}

// absentMembers returns the fields of an embedded struct that is not there. encoding/json settles
// which field has a name by the types alone, so these still count. within holds the structs
// around t, one of which it may embed again.
func absentMembers(t reflect.Type, depth int, within []reflect.Type) []member {
	if slices.Contains(within, t) {
		return nil
	}
	within = append(within, t)

	var members []member
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !isMarshalled(field) {
			continue
		}
		tag := parseJSONTag(field)
		embedded := field.Type
		if embedded.Kind() == reflect.Pointer {
			embedded = embedded.Elem()
		}
		if field.Anonymous && !tag.HasName && embedded.Kind() == reflect.Struct {
			members = append(members, absentMembers(embedded, depth+1, within)...)
			continue
		}
		members = append(members, member{name: tag.Name, depth: depth, tagged: tag.HasName})
	}
	return members
}

// isOmitted reports whether omitempty or omitzero leaves a field out.
func isOmitted(value reflect.Value, field reflect.StructField, tag StructTag) bool {
	if tag.OmitEmpty && IsEmptyValue(value) {
		return true
	}
	_, options, _ := strings.Cut(field.Tag.Get(JSONTagName), ",")
	if !containsFold(strings.Split(options, ","), "omitzero") {
		return false
	}
	if value.IsZero() {
		return true
	}
	zeroer, ok := value.Interface().(interface{ IsZero() bool })
	return ok && zeroer.IsZero()
}
