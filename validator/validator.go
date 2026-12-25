package validator

import (
	"fmt"
	"maps"
	"reflect"

	goValidator "github.com/go-playground/validator/v10"
	"github.com/osbits/gorgany/v2/app/core"
	error2 "github.com/osbits/gorgany/v2/err"
	"github.com/osbits/gorgany/v2/i18n"
	"github.com/osbits/gorgany/v2/model"
	"github.com/osbits/gorgany/v2/util"
)

func New() core.IValidator {
	v := &Validator{Validate: goValidator.New(), settings: newSettings()}

	// Report a field by the name the client used for it, not by its Go name.
	//
	// This is go-playground's own hook for the job, so it applies uniformly to
	// FieldError.Field() and FieldError.Namespace() and needs no second tag parser —
	// model.WireFieldName is the same tag handling the response marshaller uses.
	v.RegisterTagNameFunc(func(field reflect.StructField) string {
		return model.WireFieldName(field)
	})

	v.RegisterCustomTypeFunc(validateFile, model.File{})
	err := v.RegisterValidation("mime", validateMimeType, true)
	if err != nil {
		panic(err)
	}

	err = v.RegisterValidation("maxSize", validateFileSize)
	if err != nil {
		panic(err)
	}

	err = v.RegisterValidation("unique", validateUnique)
	if err != nil {
		panic(err)
	}

	v.RegisterCustomTypeFunc(validateLocalizedString, model.LocalizedString{})
	err = v.RegisterValidation("lsCompletelyRequired", validateRequiredLocalizedString) //all langs in LocalizedString must not be empty
	if err != nil {
		panic(err)
	}

	v.RegisterCustomTypeFunc(validateMapStringString, map[string]string{})
	err = v.RegisterValidation("mapStringStringCompletelyRequired", validateRequiredMapStringString) //all langs in LocalizedString must not be empty
	if err != nil {
		panic(err)
	}

	return v
}

type Validator struct {
	*goValidator.Validate
	settings *settings
}

var (
	_ core.IValidator          = (*Validator)(nil)
	_ core.ILocalizedValidator = (*Validator)(nil)
)

// ValidateStruct validates s and reports failures in the default locale.
//
// Use ValidateStructForLocale to render the messages in a request's locale; the HTTP
// input resolver does that automatically.
func (v *Validator) ValidateStruct(s any) error {
	return v.ValidateStructForLocale(s, i18n.DefaultLocale())
}

// ValidateStructForLocale validates s and renders its messages in locale.
func (v *Validator) ValidateStructForLocale(s any, locale string) error {
	overridden, err := v.overriddenFields(s)
	if err != nil {
		return err
	}

	// Following a value that contains itself overflows the stack, which ends the process.
	if err := v.refuseCycle(s, overridden); err != nil {
		return err
	}

	err = v.StructExcept(s, overridden...)
	if err == nil {
		return nil
	}

	if _, ok := err.(*goValidator.InvalidValidationError); ok {
		return err
	}

	fieldErrors, ok := err.(goValidator.ValidationErrors)
	if !ok {
		// StructExcept documents these two as the only error types it produces. If a
		// future version adds a third, surface it rather than asserting it away.
		return err
	}

	validationErrors := make(error2.ValidationErrors, 0, len(fieldErrors))
	for _, e := range fieldErrors {
		// e.Field() is the wire name because New() registered a tag-name function.
		field := e.Field()
		validationErrors.AddValidationError(error2.ValidationError{
			Field: field,
			Err:   message(e, field, locale),
			Rule:  e.Tag(),
			Param: e.Param(),
			Path:  wireNamespace(e),
		})
	}

	if len(validationErrors) > 0 {
		return &validationErrors
	}

	return nil
}

// overriddenFields lists the namespaces to exclude from validation because a field of
// the outer struct shadows a field promoted from an embedded one. Validating both would
// report the same field twice, the second time against rules the client has no way to
// satisfy through the promoted path — the promoted field is unreachable in Go.
//
// Two embedded structs next to each other do not shadow one another. When both have a field of
// one Go name, a request can set each of them if their wire names differ, so the rules of both
// apply. The second one is excluded when no request reaches it, because the binder gives a value to
// the first field on a wire name, or when it was not made for the way s is read (see reach).
//
// The namespaces are built from **Go** field names, because that is what StructExcept
// matches against; the tag-name function rewrites what FieldError reports, not what
// StructExcept accepts. Verified, because getting this wrong is silent: an exclusion
// naming a namespace that does not exist is a no-op.
//
// The previous implementation had five faults, every one of them silent:
//
//  1. parentKey was reassigned *inside* the loop over embedded fields and accumulated
//     across iterations, so a struct embedding A and B yielded ["A.Name", "A.B.Name"]
//     where the second entry should have been "B.Name". Map iteration order is
//     randomised, so which struct got the corrupt namespace varied per run.
//  2. It keyed embedded fields by reflect.Type.Name(), which is "" for an embedded
//     pointer — collapsing every embedded pointer onto one map entry and dropping all
//     but one of them.
//  3. It called field.Addr(), which panics when the struct arrived by value.
//     ValidateStruct(SomeDto{}) panicked outright.
//  4. It recursed through an embedded pointer's *value*, so a nil embedded pointer
//     panicked with "reflect: call of reflect.Value.Type on zero Value".
//  5. It walked unexported fields, which validate rules cannot apply to anyway, and
//     which reflect cannot read.
//
// It now walks types rather than values, which removes faults 3 and 4 by construction,
// and derives the namespace per branch rather than mutating one in place.
//
// It also reports the collision the brief asked to be made loud: two distinct fields of
// the *same* struct sharing one wire name. That is not shadowing — it is a DTO the body
// parser cannot bind unambiguously, so one of the two silently stays zero and validation
// reports a name the client cannot match to either.
func (v *Validator) overriddenFields(s any) ([]string, error) {
	// The nil check has to come before IndirectType, which dereferences the type it is
	// given: ValidateStruct(nil) would panic inside it rather than reaching
	// StructExcept's InvalidValidationError.
	declared := reflect.TypeOf(s)
	if declared == nil {
		return nil, nil
	}

	rt := util.IndirectType(declared)
	if rt == nil || rt.Kind() != reflect.Struct {
		// Not a struct. StructExcept reports that far more precisely than this walk
		// can, so leave it to do so.
		return nil, nil
	}

	w := &overrideWalk{
		seenNames: map[string]bool{},
		seenTypes: map[reflect.Type]bool{},
		excluded:  make([]string, 0),
	}
	for i := range w.bound {
		w.bound[i] = map[string]bool{}
	}
	for i := range rt.NumField() {
		w.embeds = w.embeds || rt.Field(i).Anonymous
	}
	if err := w.walk(rt, "", nil, perTag{}); err != nil {
		return nil, err
	}
	if len(w.siblings) == 0 {
		return w.excluded, nil
	}

	used := boundBy(s)
	if used == (perTag{}) {
		used = w.named
	}
	for _, one := range w.siblings {
		for i := range wireTags {
			if (used[i] || used == perTag{}) && !one.reached[i] {
				w.excluded = append(w.excluded, one.namespace)
				break
			}
		}
	}
	return w.excluded, nil
}

// wireTags are the tags the body parsers bind by: json for a JSON body, scheme for a form and a
// query string.
var wireTags = [...]string{model.JSONTagName, model.SchemeTagName}

// perTag has an answer for each of wireTags.
type perTag [len(wireTags)]bool

// boundBy returns which of wireTags a request is read into s by. It is none when s does not say, as
// one the application fills itself.
func boundBy(s any) (used perTag) {
	defer func() { _ = recover() }() // its ContentType may be that of an embedded pointer, which is nil

	type hasContentType interface{ ContentType() core.ContentType }
	typed, ok := s.(hasContentType)
	if !ok {
		pointer := reflect.New(reflect.TypeOf(s))
		pointer.Elem().Set(reflect.ValueOf(s))
		if typed, ok = pointer.Interface().(hasContentType); !ok {
			return used
		}
	}
	switch typed.ContentType() {
	case core.ApplicationJson:
		used[0] = true
	case core.MultipartFormData, core.Query:
		used[1] = true
	}
	return used
}

// overrideWalk carries the state of one overriddenFields walk. The walk goes the way the body
// parsers do, the fields of a struct first and then its embedded structs in order.
type overrideWalk struct {
	// embeds is false for a struct without an embedded one, in which nothing is excluded.
	embeds bool
	// seenNames are the Go names of all fields so far.
	seenNames map[string]bool
	// bound are the wire names, for each of wireTags, that a field so far is bound by.
	bound [len(wireTags)]map[string]bool
	// named are the wireTags that some field has a name in.
	named perTag
	// siblings are the fields whose Go name another embedded struct had first.
	siblings []sibling
	// seenTypes breaks the cycle a struct embedding a pointer to its own type creates;
	// without it the walk recurses until the stack runs out.
	seenTypes map[reflect.Type]bool
	excluded  []string
}

type sibling struct {
	namespace string
	reached   perTag
}

// reach returns by which of wireTags a request sets field, and takes its wire names. hidden says by
// which the struct it is in is not bound.
//
// A field with a name in one tag only is not reached by the other. The binder does set it there, by a
// name made of the Go name, but nobody chose that one, so its rules are not held against a request.
// Nor are those of an upload, which goes to the first field with its Go name, whatever the tag says.
func (w *overrideWalk) reach(field reflect.StructField, hidden perTag) (reached perTag) {
	if field.Type.Implements(reflect.TypeFor[core.IFile]()) {
		return reached
	}
	var tags [len(wireTags)]model.StructTag
	named := false
	for i, tagName := range wireTags {
		tags[i] = model.ParseStructTag(field, tagName)
		named = named || tags[i].HasName
		w.named[i] = w.named[i] || tags[i].HasName
	}
	for i, tag := range tags {
		if hidden[i] || tag.Skip {
			continue
		}
		name := util.CamelCase(field.Name)
		if tag.HasName {
			name = tag.Name
		}
		reached[i] = !w.bound[i][name] && (tag.HasName || !named)
		w.bound[i][name] = true
	}
	return reached
}

// walk visits the struct type rt. enclosing are the Go names of the fields of the structs it is
// embedded in, which shadow its own.
func (w *overrideWalk) walk(
	rt reflect.Type, namespace string, enclosing map[string]bool, hidden perTag) error {

	if w.seenTypes[rt] {
		return nil
	}
	w.seenTypes[rt] = true
	defer delete(w.seenTypes, rt)

	type embedded struct {
		rt     reflect.Type
		name   string
		hidden perTag
	}
	embeddeds := make([]embedded, 0)
	names := maps.Clone(enclosing)
	if names == nil {
		names = make(map[string]bool)
	}

	// Wire names claimed within this one struct, for the collision check. Scoped per
	// level, because a shadowing field legitimately reuses the promoted field's wire
	// name — that is the case being excluded, not a conflict.
	wireNames := make(map[string]string)

	for i := 0; i < rt.NumField(); i++ {
		field := rt.Field(i)

		if field.Anonymous {
			embeddedType := util.IndirectType(field.Type)
			if embeddedType != nil && embeddedType.Kind() == reflect.Struct {
				// Keyed by the field's own name, which Go defines as the embedded
				// type's name and which is populated for an embedded pointer too —
				// unlike reflect.Type.Name() on a pointer type.
				below := hidden
				for i, tagName := range wireTags {
					below[i] = below[i] || model.ParseStructTag(field, tagName).Skip
				}
				embeddeds = append(embeddeds, embedded{rt: embeddedType, name: field.Name, hidden: below})
			}
			continue
		}

		if !field.IsExported() {
			if w.embeds {
				w.reach(field, hidden) // it has no rules, but the binder lets it take a name
			}
			continue
		}

		// Two fields of one struct cannot share a Go name, so any collision here
		// necessarily involves an explicit tag.
		wire := model.WireFieldName(field)
		if previous, taken := wireNames[wire]; taken {
			return fmt.Errorf(
				"validator: %s has two fields on the wire name %q (%s and %s); the body "+
					"parser can only bind one of them, so give one a distinct json/scheme tag",
				rt, wire, previous, field.Name)
		}
		wireNames[wire] = field.Name

		if !w.embeds {
			continue
		}
		reached := w.reach(field, hidden)
		switch {
		case enclosing[field.Name]:
			w.excluded = append(w.excluded, join(namespace, field.Name))
		case w.seenNames[field.Name]:
			w.siblings = append(w.siblings, sibling{join(namespace, field.Name), reached})
		}
		w.seenNames[field.Name] = true
		names[field.Name] = true
	}

	for _, e := range embeddeds {
		if err := w.walk(e.rt, join(namespace, e.name), names, e.hidden); err != nil {
			return err
		}
	}

	return nil
}

func join(namespace, name string) string {
	if namespace == "" {
		return name
	}
	return namespace + "." + name
}
