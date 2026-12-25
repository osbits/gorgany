package http

import (
	"encoding"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/db"
	dbfield "github.com/osbits/gorgany/v2/db/field"
	"github.com/osbits/gorgany/v2/log"
	"github.com/osbits/gorgany/v2/model"
	"github.com/osbits/gorgany/v2/service/cache"
	"github.com/osbits/gorgany/v2/util"
)

// valueBinder fills a DTO from the decoded values of a request.
//
// The three body parsers differ in how they decode a request and share this. Each used to have
// its own copy, and a correction made to one was missing from the others.
type valueBinder struct {
	// tag is the struct tag with the name of a field in the request.
	tag string

	// form is set for a query string and a form, where every value is text and nothing tells a
	// list of one value from a value.
	form bool
}

var (
	jsonBinder = valueBinder{tag: model.JSONTagName}
	formBinder = valueBinder{tag: model.SchemeTagName, form: true}
)

func (b valueBinder) initStruct(dest any, inputMap map[string]any) error {
	if dest == nil {
		return fmt.Errorf("destination cannot be nil")
	}

	for key, value := range inputMap {
		// No field has an empty name. Below, an empty key stands for dest itself.
		if key == "" {
			continue
		}
		if err := b.processValue(dest, value, key); err != nil {
			if b.form {
				return fieldParseError(key, err)
			}
			return err
		}
	}
	return nil
}

// processValue binds value to the field of dest that key names, or to dest itself when key is
// empty, which it is for an element of a list or a map.
func (b valueBinder) processValue(dest any, value any, key string) error {
	rvDest := reflect.ValueOf(dest)
	if rvDest.Kind() != reflect.Pointer || rvDest.IsNil() {
		return fmt.Errorf("destination must be a valid pointer")
	}
	rvDest = rvDest.Elem()

	field := rvDest
	if key != "" {
		// A Bind method of the DTO comes before the field.
		found, err := b.callBindMethodIfExists(dest, key, value)
		if err != nil || found {
			return err
		}

		if util.IndirectValue(rvDest).Kind() == reflect.Struct {
			info := getTypeInfo(rvDest.Type(), b.tag)
			var ok bool
			if field, ok = info.field(rvDest, key); !ok {
				return nil
			}
		}
	}

	return b.setFieldValue(field, key, value)
}

func (b valueBinder) setFieldValue(field reflect.Value, key string, value any) error {
	if !field.IsValid() || !field.CanSet() {
		if b.form {
			return fmt.Errorf("field %s is not settable", key)
		}
		if viper.GetBool("http.input.parser.debug") {
			log.Log().Warnf("DEBUG: JsonParser: Field '%s' is not settable. Skipping.\n", key)
		}
		return nil
	}

	switch field.Kind() {
	case reflect.Pointer:
		return b.setPointer(field, key, value)
	case reflect.Slice:
		return b.setSlice(field, key, value)
	case reflect.Struct:
		return b.setStruct(field, key, value)
	case reflect.Map:
		return b.setMap(field, key, value)
	case reflect.Interface:
		return b.setInterface(field, key, value)
	default:
		return b.setPrimitive(field, key, value)
	}
}

func (b valueBinder) setInterface(field reflect.Value, key string, value any) error {
	if value == nil {
		field.Set(reflect.Zero(field.Type()))
		return nil
	}

	value, err := plainValue(value)
	if err != nil {
		return newValidationError(key, "%v", err)
	}
	reflectedValue := reflect.ValueOf(value)
	if !reflectedValue.Type().AssignableTo(field.Type()) {
		return newValidationError(key, "Cannot assign value of type %s to type %s", reflectedValue.Type(), field.Type())
	}

	field.Set(reflectedValue)
	return nil
}

func (b valueBinder) setPointer(field reflect.Value, key string, value any) error {
	if value == nil {
		field.Set(reflect.Zero(field.Type()))
		return nil
	}

	field.Set(reflect.New(field.Type().Elem()))
	return b.setFieldValue(field.Elem(), key, value)
}

func (b valueBinder) setSlice(field reflect.Value, key string, value any) error {
	if value == nil {
		field.Set(reflect.Zero(field.Type()))
		return nil
	}
	if bound, err := bindText(field, key, value); bound {
		return err
	}

	list := reflect.ValueOf(value)
	if list.Kind() != reflect.Slice {
		if !b.form {
			return newValidationError(key, "Value must be a slice")
		}
		// ?tags=a is how a query string writes a list of one.
		list = reflect.ValueOf([]any{value})
	}

	newSlice := reflect.MakeSlice(field.Type(), 0, list.Len())
	for i := 0; i < list.Len(); i++ {
		element := reflect.New(field.Type().Elem())
		if err := b.processValue(element.Interface(), list.Index(i).Interface(), ""); err != nil {
			return elementError(key, err)
		}
		newSlice = reflect.Append(newSlice, element.Elem())
	}

	field.Set(newSlice)
	return nil
}

func (b valueBinder) setMap(field reflect.Value, key string, value any) error {
	if value == nil {
		field.Set(reflect.Zero(field.Type()))
		return nil
	}
	object, ok := asObject(value)
	if !ok {
		return newValidationError(key, "Value must be map")
	}

	newMap := reflect.MakeMap(field.Type())
	for name, item := range object {
		mapKey := reflect.New(field.Type().Key()).Elem()
		if err := b.setPrimitive(mapKey, key, name); err != nil {
			return err
		}
		element := reflect.New(field.Type().Elem())
		if err := b.processValue(element.Interface(), item, ""); err != nil {
			return elementError(key, err)
		}
		newMap.SetMapIndex(mapKey, element.Elem())
	}

	field.Set(newMap)
	return nil
}

func (b valueBinder) setStruct(field reflect.Value, key string, value any) error {
	if bound, err := bindObject(field, key, value); bound {
		return err
	}

	// Before the dates: a domain with a CreatedAt is named by its primary key, not by a date.
	if field.Type() != timeType {
		if found, err := b.initDomain(field, key, value); err != nil || found {
			return err
		}
		if bound, err := b.setNullable(field, key, value); bound {
			return err
		}
	}

	if ok, err := setTimeLikeFromValue(field, value, b.tag); ok {
		if err != nil {
			return newValidationError(key, "Cannot parse time value: %v", err)
		}
		return nil
	}

	if object, ok := asObject(value); ok {
		return b.initStruct(field.Addr().Interface(), object)
	}

	if bound, err := bindText(field, key, value); bound {
		return err
	}

	if value != nil {
		return newValidationError(key, "Cannot set non-object value to struct field")
	}
	return nil
}

// setNullable binds a single value to one of the sql.Null types, or a field.NullField around one:
// to the value it holds, which makes it valid. An object names the fields of a sql.Null type one
// by one. For a NullField it is the value, as a NullField is written; {"v": …, "valid": …}, which
// was the only way before, is still read. So is one of the two alone: {"valid": false} is null.
//
// Empty text is no value in a form, where it is what an empty input sends, and never a date.
func (b valueBinder) setNullable(field reflect.Value, key string, value any) (bool, error) {
	holder, isNullField := field, false
	if t := field.Type(); t.PkgPath() == nullFieldPackage && strings.HasPrefix(t.Name(), "NullField[") {
		holder, isNullField = field.Field(0), true
	}
	if t := holder.Type(); t.PkgPath() != "database/sql" || t.NumField() != 2 || t.Field(1).Name != "Valid" {
		return false, nil
	}
	held, valid := holder.Field(0), holder.Field(1)
	if object, isObject := asObject(value); isObject && (!isNullField || b.namesNullFields(object, held.Type())) {
		return false, nil
	}

	field.Set(reflect.Zero(field.Type()))
	isDate, _, _ := isTimeLikeType(held.Type(), b.tag)
	if value == nil || value == "" && (b.form || isDate) {
		return true, nil
	}
	if reflect.TypeOf(value).Kind() == reflect.Slice && held.Kind() != reflect.Slice {
		return true, newValidationError(key, "Value must be a single one")
	}
	if err := b.setFieldValue(held, key, value); err != nil {
		return true, err
	}
	valid.SetBool(true)
	return true, nil
}

// namesNullFields reports whether object is {"v": …, "valid": …}, or one of the two, for a NullField
// that holds a value of type held, and not a value with members of these names.
func (b valueBinder) namesNullFields(object map[string]any, held reflect.Type) bool {
	_, hasValue := object["v"]
	valid, hasValid := object["valid"]
	names := 0
	for _, has := range []bool{hasValue, hasValid} {
		if has {
			names++
		}
	}
	if names == 0 || names != len(object) {
		return false
	}
	if _, err := strconv.ParseBool(textOf(valid)); hasValid && err != nil {
		return false
	}
	switch util.IndirectType(held).Kind() {
	case reflect.Map, reflect.Interface:
		return hasValid // {"v": 1} is as good a map as any
	case reflect.Struct:
		fields := getTypeInfo(held, b.tag).fields
		_, ownValue := fields["v"]
		_, ownValid := fields["valid"]
		return !ownValue && !ownValid
	}
	return true
}

func (b valueBinder) setPrimitive(field reflect.Value, key string, value any) error {
	if value == nil {
		field.Set(reflect.Zero(field.Type()))
		return nil
	}
	if number, ok := value.(json.Number); ok && field.Type() == numberType {
		field.SetString(number.String()) // with every digit, which is what the type is for
		return nil
	}
	if bound, err := bindText(field, key, value); bound {
		return err
	}
	if _, isObject := asObject(value); isObject {
		return newValidationError(key, "Value must be a single one") // not the text map[a:1]
	}

	text := textOf(value)
	primitive, err := util.ResolvePrimitive(field.Kind(), text)
	if err != nil {
		return newValidationError(key, "Cannot convert '%s' to type %s: %v", text, field.Type().String(), err)
	}

	converted := reflect.ValueOf(primitive)
	if !converted.CanConvert(field.Type()) {
		return newValidationError(key, "Cannot convert '%s' to type %s", text, field.Type().String())
	}
	field.Set(converted.Convert(field.Type()))
	return nil
}

// callBindMethodIfExists hands value to the method Bind<FieldName> of a DTO, if it has one for a
// field of that name, and reports whether it did. The method may return an error or nothing.
//
// The argument is bound to the type of the parameter as a field of that type would be. A type
// that did not match used to panic, and so did a JSON null.
func (b valueBinder) callBindMethodIfExists(command any, fieldName string, value any) (bool, error) {
	receiver := reflect.ValueOf(command)
	if util.IndirectValue(receiver).Kind() != reflect.Struct {
		return false, nil
	}

	info := getTypeInfo(receiver.Type(), b.tag)
	if _, ok := info.fields[fieldName]; !ok {
		return false, nil
	}
	method, ok := info.bindMethods[util.StudlyCase(fieldName)]
	if !ok {
		return false, nil
	}
	methodValue := receiver.MethodByName(method.Name)
	if !methodValue.IsValid() {
		return false, nil
	}

	var outputs []reflect.Value
	switch methodType := methodValue.Type(); methodType.NumIn() {
	case 0:
		outputs = methodValue.Call(nil)
	case 1:
		argument := reflect.New(methodType.In(0)).Elem()
		if _, isObject := asObject(value); argument.Kind() == reflect.Interface && value != nil && !isObject {
			// A parameter of type any has always been given the text of anything but an object.
			value = textOf(value)
		}
		if methodType.IsVariadic() && value != nil && reflect.TypeOf(value).Kind() != reflect.Slice {
			value = []any{value}
		}
		if err := b.setFieldValue(argument, fieldName, value); err != nil {
			return false, err
		}
		if methodType.IsVariadic() {
			outputs = methodValue.CallSlice([]reflect.Value{argument})
		} else {
			outputs = methodValue.Call([]reflect.Value{argument})
		}
	default:
		return false, fmt.Errorf("method %s must take one parameter", method.Name)
	}

	if len(outputs) == 0 || outputs[0].IsZero() {
		return true, nil
	}
	output, ok := outputs[0].Interface().(error)
	if !ok {
		return false, fmt.Errorf("method %s must return error or nothing", method.Name)
	}

	if validationErrors := validationErrorsIn(output); validationErrors != nil {
		return false, validationErrors
	}
	return false, newValidationError(fieldName, "%s", output.Error())
}

// initDomain loads the domain object a request names by its primary key. It reports whether the
// field is a domain and was dealt with.
func (b valueBinder) initDomain(field reflect.Value, fieldName string, value any) (bool, error) {
	instance := reflect.New(field.Type()).Interface()
	if !util.IsGenericImplemented(instance, (*core.IDomain[any])(nil)) {
		return false, nil
	}
	if value == nil || value == "" { // an empty select names no record
		field.Set(reflect.Zero(field.Type()))
		return true, nil
	}

	scheme := cache.GetDomainSchemeCache().ParseDomain(instance)
	if scheme == nil || scheme.PrioritizedPrimaryField == nil {
		return false, fmt.Errorf("domain type %s has no primary field defined", field.Type().Name())
	}
	primaryField := scheme.PrioritizedPrimaryField

	id, err := b.domainKey(util.IndirectType(primaryField.FieldType), fieldName, value)
	if err != nil {
		return false, err
	}

	dest := reflect.New(field.Type()).Interface()
	if err := db.Builder().WhereEqual(primaryField.DBName, id).Get(dest); err != nil {
		return false, fmt.Errorf("database error when loading domain object: %w", err)
	}

	domainMeta, ok := dest.(core.IDomainMeta)
	if !ok || !domainMeta.GetLoaded() {
		return false, newValidationError(fieldName, "Record with specified primary key (%s) was not found", textOf(value))
	}

	field.Set(reflect.ValueOf(dest).Elem())
	return true, nil
}

// domainKey turns the value a request names a record by into the type of its primary key. What
// the column cannot hold is the client's mistake, and not a failed query.
func (b valueBinder) domainKey(keyType reflect.Type, fieldName string, value any) (any, error) {
	needed := core.GeneralDataTypeOf(keyType.Kind())
	actual := core.Unknown
	switch value.(type) {
	case json.Number:
		actual = core.Numeric
	case string:
		actual = core.String
	case bool:
		actual = core.Bool
	}

	wellTyped := needed == actual
	if b.form || needed == core.Unknown { // a uuid is written as text
		wellTyped = actual == core.String
	}
	if !wellTyped {
		return nil, newValidationError(fieldName, "Input value must be %s, got %s", needed, actual)
	}

	key := reflect.New(keyType).Elem()
	if err := b.setPrimitive(key, fieldName, value); err != nil {
		return nil, err
	}
	return key.Interface(), nil
}

// bindText gives the text of a single value to a type that reads it itself and has no other way
// to be bound: a uuid, an IP address, a decimal. A type with a basic kind is set as before.
func bindText(field reflect.Value, key string, value any) (bool, error) {
	switch field.Kind() {
	case reflect.Array, reflect.Struct, reflect.Slice:
	default:
		return false, nil
	}
	switch value.(type) {
	case string, json.Number:
	default:
		return false, nil
	}
	if !field.CanAddr() || !field.Addr().CanInterface() {
		return false, nil
	}
	reader, ok := field.Addr().Interface().(encoding.TextUnmarshaler)
	if !ok {
		return false, nil
	}

	// A number is passed on with every digit, as a decimal wants it. One no float64 can hold is
	// refused, as encoding/json refuses it for a plain field: a type of any precision would work
	// on 1e30000000 for seconds.
	text := fmt.Sprintf("%v", value)
	if number, ok := value.(json.Number); ok && !isInRange(number) {
		return true, newValidationError(key, "The number %s is out of range", text)
	}
	if err := reader.UnmarshalText([]byte(text)); err != nil {
		return true, newValidationError(key, "Cannot convert '%s' to type %s: %v", text, field.Type().String(), err)
	}
	return true, nil
}

// isInRange reports whether a float64 can hold number, if not every digit of it.
func isInRange(number json.Number) bool {
	float, err := number.Float64()
	if err != nil {
		return false
	}
	mantissa, _, _ := strings.Cut(strings.ToLower(number.String()), "e")
	return float != 0 || !strings.ContainsAny(mantissa, "123456789")
}

// asObject returns value as an object. A form writes one as sort[0][field]=…, whose members are
// text.
func asObject(value any) (map[string]any, bool) {
	switch object := value.(type) {
	case map[string]any:
		return object, true
	case map[string]string:
		converted := make(map[string]any, len(object))
		for name, text := range object {
			converted[name] = text
		}
		return converted, true
	}
	return nil, false
}

// textOf writes a value as text, a number the way a person would.
func textOf(value any) string {
	number, ok := value.(json.Number)
	if !ok {
		return fmt.Sprintf("%v", value)
	}

	// An integer as it was sent: a float64 holds 15 digits of it and prints a million as 1e+06.
	text := number.String()
	if !strings.ContainsAny(text, ".eE") {
		return text
	}
	// 1.0 and 1e3 are integers too.
	float, err := number.Float64()
	if err != nil || math.Abs(float) >= 1e21 {
		return text
	}
	return strconv.FormatFloat(float, 'f', -1, 64)
}

// plainValue turns the numbers in a decoded JSON value into float64, which is what
// encoding/json gives to a value of type any.
func plainValue(value any) (any, error) {
	switch typed := value.(type) {
	case json.Number:
		float, err := typed.Float64()
		if err != nil {
			return nil, fmt.Errorf("the number %s is out of range", typed)
		}
		return float, nil
	case []any:
		plain := make([]any, len(typed))
		for i := range typed {
			var err error
			if plain[i], err = plainValue(typed[i]); err != nil {
				return nil, err
			}
		}
		return plain, nil
	case map[string]any:
		plain := make(map[string]any, len(typed))
		for name := range typed {
			var err error
			if plain[name], err = plainValue(typed[name]); err != nil {
				return nil, err
			}
		}
		return plain, nil
	}
	return value, nil
}

var (
	timeType         = reflect.TypeFor[time.Time]()
	numberType       = reflect.TypeFor[json.Number]()
	nullFieldPackage = reflect.TypeFor[dbfield.NullField[int]]().PkgPath()
)
