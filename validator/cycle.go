package validator

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	goValidator "github.com/go-playground/validator/v10"
)

var valuerType = reflect.TypeFor[goValidator.Valuer]()

// settings are what an application told the validator that decides which values it looks into. The
// library does not give them back, so the methods that set them note them here.
type settings struct {
	tagName     string
	aliases     map[string]string
	customTypes map[reflect.Type]bool
	rules       map[reflect.Type]map[string]string
}

func newSettings() *settings {
	return &settings{tagName: "validate", aliases: map[string]string{},
		customTypes: map[reflect.Type]bool{}, rules: map[reflect.Type]map[string]string{}}
}

// SetTagName sets the struct tag that holds the rules.
func (v *Validator) SetTagName(name string) {
	v.Validate.SetTagName(name)
	if v.settings != nil {
		v.settings.tagName = name
	}
}

// RegisterAlias gives a list of rules a name of its own.
func (v *Validator) RegisterAlias(alias, tags string) {
	v.Validate.RegisterAlias(alias, tags)
	if v.settings != nil {
		v.settings.aliases[alias] = tags
	}
}

// RegisterCustomTypeFunc has fn return what is validated in place of a value of one of types.
func (v *Validator) RegisterCustomTypeFunc(fn goValidator.CustomTypeFunc, types ...any) {
	v.Validate.RegisterCustomTypeFunc(fn, types...)
	if v.settings != nil {
		for _, t := range types {
			v.settings.customTypes[reflect.TypeOf(t)] = true
		}
	}
}

// RegisterStructValidationMapRules sets the rules of the fields of types, in place of their tags.
func (v *Validator) RegisterStructValidationMapRules(rules map[string]string, types ...any) {
	v.Validate.RegisterStructValidationMapRules(rules, types...)
	if v.settings != nil {
		rules = maps.Clone(rules)
		for _, t := range types {
			if typ := reflect.TypeOf(t); typ != nil && typ.Kind() == reflect.Pointer {
				v.settings.rules[typ.Elem()] = rules
			} else {
				v.settings.rules[typ] = rules
			}
		}
	}
}

// refuseCycle returns an error when validating s would never end, because a value in it contains
// itself. go-playground follows a pointer to a struct whether the field has a rule or not, so two
// models that point at each other are enough.
//
// It goes where the validation goes. What a Valuer or a custom type function returns is not looked
// into, so a cycle through one is not found, and a rule that fails on the way to a cycle is not
// reported, but the cycle is. excluded are the fields left out, as overriddenFields names them.
func (v *Validator) refuseCycle(s any, excluded []string) error {
	if v.settings == nil { // it was made without New, so what it was told is not known
		return nil
	}
	if s == nil || !mayContainItself(reflect.TypeOf(s)) {
		return nil
	}
	w := &cycleWalk{settings: v.settings, excluded: excluded, state: map[visited]bool{}}
	return w.walk(reflect.ValueOf(s), nil, true, "")
}

// visited is a value the walk went into: a struct, or a slice or map with the rules left for what
// is in it, since those end a walk that only dives.
type visited struct {
	typ     reflect.Type
	address uintptr
	length  int
	rules   string
}

type cycleWalk struct {
	*settings
	excluded []string
	// state has the values met so far: true on the way down to the present one, false when done.
	state map[visited]bool
}

// place is where a value was found. It is written out only for an error: a list a thousand entries
// deep would otherwise hold a thousand paths.
type place struct {
	in    *place
	field string // or, in a slice or a map:
	index int
	key   reflect.Value
}

func (p *place) String() string {
	var parts []string
	for ; p != nil; p = p.in {
		switch {
		case p.field != "" && p.in == nil:
			parts = append(parts, p.field)
		case p.field != "":
			parts = append(parts, "."+p.field)
		case p.key.IsValid():
			parts = append(parts, fmt.Sprintf("[%v]", p.key))
		default:
			parts = append(parts, "["+strconv.Itoa(p.index)+"]")
		}
	}
	if len(parts) > 20 { // a long way there says no more than its two ends
		parts = slices.Concat(parts[:10], []string{" ... "}, parts[len(parts)-10:])
	}
	slices.Reverse(parts)
	return strings.Join(parts, "")
}

// maxIndirections is how many pointers and interfaces may be between a field and its value.
const maxIndirections = 1000

// walk follows v by what is left of the rules of its field. embedded says that only embedded structs
// lead to it.
func (w *cycleWalk) walk(v reflect.Value, at *place, embedded bool, rules string) error {
	for n := 0; ; n++ {
		if !v.IsValid() || v.CanInterface() && v.Type().Implements(valuerType) {
			return nil
		}
		if v.Kind() != reflect.Pointer && v.Kind() != reflect.Interface {
			break
		}
		if v.IsNil() {
			return nil
		}
		if n == maxIndirections {
			return w.refuse(v.Type(), at)
		}
		v = v.Elem()
	}
	if w.customTypes[v.Type()] {
		return nil
	}

	for rules != "" {
		var rule string
		rule, rules, _ = strings.Cut(rules, ",")
		switch rule {
		case "structonly", "nostructlevel", "endkeys":
			return nil
		case "dive":
			return w.dive(v, at, rules)
		}
		if tags, ok := w.aliases[rule]; ok {
			rules = tags + "," + rules
		}
	}
	if v.Kind() != reflect.Struct {
		return nil
	}

	var address uintptr // a value without one is a copy, and what it points to is found without it
	if v.CanAddr() {
		address = v.UnsafeAddr()
	}
	met := visited{typ: v.Type(), address: address}
	if embedded && len(w.excluded) > 0 {
		met.rules = "embedded" // found another way, nothing is left out of it
	}
	return w.within(met, at, func() error {
		own := w.rules[v.Type()]
		for i := range v.NumField() {
			field := v.Type().Field(i)
			if !field.IsExported() && !field.Anonymous || !mayContainItself(field.Type) {
				continue
			}
			rules, ok := own[field.Name]
			if !ok {
				rules = field.Tag.Get(w.tagName)
			}
			if rules == "-" {
				continue
			}
			below := &place{in: at, field: field.Name}
			if embedded && len(w.excluded) > 0 && slices.Contains(w.excluded, below.String()) {
				continue
			}
			if err := w.walk(v.Field(i), below, embedded && field.Anonymous, rules); err != nil {
				return err
			}
		}
		return nil
	})
}

// dive follows the elements of v.
func (w *cycleWalk) dive(v reflect.Value, at *place, rules string) error {
	if v.Kind() != reflect.Slice && v.Kind() != reflect.Array && v.Kind() != reflect.Map {
		return nil
	}
	if v.Len() == 0 || !mayContainItself(v.Type().Elem()) {
		return nil
	}
	switch v.Kind() {
	case reflect.Array:
		return w.elements(v, at, rules)
	case reflect.Slice:
		return w.within(visited{v.Type(), v.Pointer(), v.Len(), rules}, at, func() error {
			return w.elements(v, at, rules)
		})
	}

	// Nothing is looked into for the rules of the keys. If the values have none, only a struct is, or
	// what points to one.
	values, onlyStructs := rules, false
	if strings.HasPrefix(rules, "keys,") {
		_, values, _ = strings.Cut(rules, "endkeys")
		values = strings.TrimPrefix(values, ",")
		onlyStructs = values == ""
	}
	return w.within(visited{v.Type(), v.Pointer(), 0, rules}, at, func() error {
		for entry := v.MapRange(); entry.Next(); {
			value := entry.Value()
			if onlyStructs && value.Kind() != reflect.Struct &&
				(value.Kind() != reflect.Pointer || value.Type().Elem().Kind() != reflect.Struct) {
				continue
			}
			if err := w.walk(value, &place{in: at, key: entry.Key()}, false, values); err != nil {
				return err
			}
		}
		return nil
	})
}

func (w *cycleWalk) elements(v reflect.Value, at *place, rules string) error {
	for i := range v.Len() {
		if err := w.walk(v.Index(i), &place{in: at, index: i}, false, rules); err != nil {
			return err
		}
	}
	return nil
}

// recursiveTypes has the answers of mayContainItself.
var recursiveTypes sync.Map // reflect.Type to bool

// mayContainItself reports whether a value can be found again in one of type t, or in what that leads
// to. That takes a type that leads back to itself, or an interface. Most DTOs have neither.
func mayContainItself(t reflect.Type) bool {
	if known, ok := recursiveTypes.Load(t); ok {
		return known.(bool)
	}
	entered := map[reflect.Type]bool{} // true on the way down to the present one, false when done
	var recursive func(t reflect.Type) bool
	recursive = func(t reflect.Type) bool {
		if onTheWay, before := entered[t]; before {
			return onTheWay
		}
		entered[t] = true
		defer func() { entered[t] = false }()
		switch t.Kind() {
		case reflect.Interface:
			return true
		case reflect.Pointer, reflect.Slice, reflect.Array:
			return recursive(t.Elem())
		case reflect.Map:
			return recursive(t.Key()) || recursive(t.Elem())
		case reflect.Struct:
			for i := range t.NumField() {
				if field := t.Field(i); (field.IsExported() || field.Anonymous) && recursive(field.Type) {
					return true
				}
			}
		}
		return false
	}
	is := recursive(t)
	recursiveTypes.Store(t, is)
	return is
}

// within runs follow, which looks into the value that is met at a place, unless that was done
// before.
func (w *cycleWalk) within(met visited, at *place, follow func() error) error {
	if met.address == 0 {
		return follow()
	}
	if entered, before := w.state[met]; entered {
		return w.refuse(met.typ, at)
	} else if before {
		return nil
	}
	w.state[met] = true
	err := follow()
	w.state[met] = false
	return err
}

func (w *cycleWalk) refuse(typ reflect.Type, at *place) error {
	return fmt.Errorf("validator: %s contains itself, at %s, so validating it would never end; "+
		`give the field that leads back %s:"-"`, typ, at, w.tagName)
}
