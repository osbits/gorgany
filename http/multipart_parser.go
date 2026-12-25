package http

import (
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"reflect"
	"sync"

	"github.com/gorilla/schema"
	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/db"
	"github.com/osbits/gorgany/v2/decoder"
	mpart "github.com/osbits/gorgany/v2/decoder/multipart"
	error2 "github.com/osbits/gorgany/v2/err"
	"github.com/osbits/gorgany/v2/model"
	"github.com/osbits/gorgany/v2/service/cache"
	"github.com/osbits/gorgany/v2/util"
	"github.com/spf13/viper"
)

// Upload limit defaults. These were compile-time constants, so an app that needed
// an 11 MB upload had to read Request().BodyReader by hand. They are now the
// defaults behind the config keys below.
const (
	// DefaultMaxMultipartSize is the default cap on total multipart form size.
	DefaultMaxMultipartSize int64 = 32 * 1024 * 1024 // 32MB
	// DefaultMaxFiles is the default cap on files in a single request.
	DefaultMaxFiles = 100
	// DefaultMaxFileSize is the default cap on one file.
	DefaultMaxFileSize int64 = 10 * 1024 * 1024 // 10MB
)

// Config keys for the upload limits. All three are in bytes except maxFiles.
const (
	// ConfigMaxMultipartSize caps total multipart form size, in bytes.
	ConfigMaxMultipartSize = "http.upload.maxMultipartSize"
	// ConfigMaxFiles caps the number of files in a single request.
	ConfigMaxFiles = "http.upload.maxFiles"
	// ConfigMaxFileSize caps the size of one file, in bytes.
	ConfigMaxFileSize = "http.upload.maxFileSize"
)

// uploadLimits resolves the effective upload limits from config.
//
// A value of 0 or less means "unset", so the default applies; that keeps the
// pre-v2 numbers in force for every app that configures nothing. To lift a limit
// entirely, set it to a deliberately large number rather than to zero — an
// accidentally empty config value must not silently disable a limit.
type uploadLimits struct {
	MaxMultipartSize int64
	MaxFiles         int
	MaxFileSize      int64
}

func resolveUploadLimits() uploadLimits {
	limits := uploadLimits{
		MaxMultipartSize: DefaultMaxMultipartSize,
		MaxFiles:         DefaultMaxFiles,
		MaxFileSize:      DefaultMaxFileSize,
	}

	if configured := viper.GetInt64(ConfigMaxMultipartSize); configured > 0 {
		limits.MaxMultipartSize = configured
	}
	if configured := viper.GetInt(ConfigMaxFiles); configured > 0 {
		limits.MaxFiles = configured
	}
	if configured := viper.GetInt64(ConfigMaxFileSize); configured > 0 {
		limits.MaxFileSize = configured
	}

	return limits
}

// countUploadedParts is how many files a multipart form actually carries.
//
// Exported behaviour depends on this being parts and not field names — see the call in Parse,
// and HTTPRequestScope.enforceUploadLimits, which applies the same limits to FormFile and
// GetFiles.
func countUploadedParts(files map[string][]*multipart.FileHeader) int {
	total := 0
	for _, headers := range files {
		total += len(headers)
	}
	return total
}

// multipartTypeCache stores reflection information for types to avoid repeated lookups
var multipartTypeCache = struct {
	sync.RWMutex
	m map[reflect.Type]*typeInfo
}{
	m: make(map[reflect.Type]*typeInfo),
}

// MultipartParser handles parsing of multipart form data into Go structures
type MultipartParser struct {
	message core.HttpMessage
}

// Parse parses multipart form data into the provided structure
// It handles both form values and file uploads
func (p *MultipartParser) Parse(arg interface{}) error {
	limits := resolveUploadLimits()

	multipartForm := p.message.Request().GetMultipartFormValues()
	if multipartForm == nil {
		// A nil form means the body was malformed or over a limit; either way there is
		// nothing to bind. This used to fall straight through to validateFormSize, which
		// ranged over form.File on the nil pointer — so a malformed multipart body was a
		// panic on every request, from an unauthenticated caller, with no valid input
		// needed to reach it.
		return error2.NewInputBodyParseError("", string(core.MultipartFormData), fmt.Errorf(
			"the multipart body could not be read: it is malformed, or larger than the %d-byte upload budget",
			limits.MaxMultipartSize))
	}

	// Validate total form size
	if err := p.validateFormSize(multipartForm, limits); err != nil {
		return err
	}

	// Validate number of files.
	//
	// The count is the number of *parts*, summed across field names, not the number of field
	// names. `len(multipartForm.File)` counts map keys, so a hundred parts all called "file"
	// counted as one and sailed past a limit of a hundred — which is the shape an attacker
	// would send, not the shape a form does.
	if total := countUploadedParts(multipartForm.File); total > limits.MaxFiles {
		return &error2.ValidationErrors{
			error2.ValidationError{
				Field: "files",
				Err:   fmt.Sprintf("Too many files. Maximum allowed is %d", limits.MaxFiles),
			},
		}
	}

	// Validate individual file sizes
	if err := p.validateFileSizes(multipartForm.File, limits); err != nil {
		return err
	}

	queryParams, err := decoder.ParseUrlValues(multipartForm.Value)
	if err != nil {
		return fmt.Errorf("failed to parse form values: %w", err)
	}

	err = p.initStruct(arg, queryParams)
	if err != nil {
		validationErrors := make(error2.ValidationErrors, 0)
		if errors.As(err, &schema.MultiError{}) {
			multiError := err.(schema.MultiError)
			for key, err := range multiError {
				validationErrors.AddValidationError(error2.ValidationError{
					Field: sanitizeFieldName(key),
					Err:   err.Error(),
				})
			}
		} else {
			checkAndAddIfValidationError(err, &validationErrors)
		}
		return &validationErrors
	}

	storedFiles, err := mpart.DecodeFiles(multipartForm.File, arg)
	if err != nil {
		// Nothing is bound into the DTO on this path, so the temp copies written before the
		// failure have no owner and are released immediately.
		for _, stored := range storedFiles {
			_ = stored.Close()
		}

		// A part that named a field the DTO cannot hold knows exactly which field it was, so
		// the client is told that rather than having one reason fanned across every part it
		// sent — which is what the fallback below does, and all it could do.
		var bindError *mpart.FieldBindError
		if errors.As(err, &bindError) && bindError.Field != "" {
			return &error2.ValidationErrors{
				error2.ValidationError{
					Field: sanitizeFieldName(bindError.Field),
					Err:   bindError.Reason,
				},
			}
		}

		reason := "Incorrect files"
		var typeError *model.UploadTypeError
		if errors.As(err, &typeError) {
			// The type is the one piece of the failure a client can act on, and it is not
			// derived from anything the client sent — it is what the bytes sniffed as.
			reason = fmt.Sprintf("Content of type %s is not allowed", typeError.MediaType)
		} else if errors.As(err, &bindError) {
			reason = bindError.Reason
		}

		validationErrors := make(error2.ValidationErrors, 0)
		for key := range multipartForm.File {
			validationErrors.AddValidationError(error2.ValidationError{
				Field: sanitizeFieldName(key),
				Err:   reason,
			})
		}
		return &validationErrors
	}

	p.releaseWithRequest(storedFiles)

	return nil
}

// releaseWithRequest hands the temp copies of the bound uploads to the request, which
// closes them once the handler has finished with them.
//
// They cannot be closed here: DecodeFiles has just bound them into the handler's DTO, and
// publishing one with Write reads from the temp copy this would delete. That is the trap
// the `todo: need to fix the closing (removing) of temp files` guarded against, and leaving
// the cleanup commented out meant every upload stayed in resource/temp for good.
func (p *MultipartParser) releaseWithRequest(storedFiles []io.Closer) {
	if len(storedFiles) == 0 {
		return
	}

	registrar, ok := p.message.(interface{ RegisterCloser(io.Closer) })
	if !ok {
		// A message that does not take part in request-scoped cleanup is also not one that
		// can be handing the DTO to anything outliving this call, so closing now is the
		// safe reading — and far better than leaking.
		for _, stored := range storedFiles {
			_ = stored.Close()
		}
		return
	}

	for _, stored := range storedFiles {
		registrar.RegisterCloser(stored)
	}
}

// validateFormSize checks if the total form size is within limits
func (p *MultipartParser) validateFormSize(form *multipart.Form, limits uploadLimits) error {
	if form == nil {
		return nil
	}

	var totalSize int64
	for _, files := range form.File {
		for _, file := range files {
			totalSize += file.Size
		}
	}

	if totalSize > limits.MaxMultipartSize {
		return &error2.ValidationErrors{
			error2.ValidationError{
				Field: "form",
				Err:   fmt.Sprintf("Total form size exceeds maximum allowed size of %d bytes", limits.MaxMultipartSize),
			},
		}
	}
	return nil
}

// validateFileSizes checks if individual file sizes are within limits
func (p *MultipartParser) validateFileSizes(files map[string][]*multipart.FileHeader, limits uploadLimits) error {
	for fieldName, fileList := range files {
		for _, file := range fileList {
			if file.Size > limits.MaxFileSize {
				return &error2.ValidationErrors{
					error2.ValidationError{
						Field: sanitizeFieldName(fieldName),
						Err:   fmt.Sprintf("File size exceeds maximum allowed size of %d bytes", limits.MaxFileSize),
					},
				}
			}
		}
	}
	return nil
}

func (p *MultipartParser) initStruct(dest interface{}, inputMap map[string]any) error {
	if dest == nil {
		return fmt.Errorf("destination cannot be nil")
	}

	rvDest := reflect.ValueOf(dest)
	if rvDest.Kind() != reflect.Ptr {
		return fmt.Errorf("destination must be a pointer")
	}

	for key, value := range inputMap {
		if err := p.processValue(dest, value, key); err != nil {
			return fieldParseError(key, err)
		}
	}
	return nil
}

func (p *MultipartParser) processValue(dest any, value interface{}, key string) error {
	if dest == nil {
		return fmt.Errorf("destination cannot be nil")
	}

	rvDest := reflect.ValueOf(dest)
	if rvDest.Kind() != reflect.Ptr || !rvDest.IsValid() {
		return fmt.Errorf("destination must be a valid pointer")
	}
	rvDest = rvDest.Elem()

	field := rvDest
	if key != "" {
		found, err := p.callBindMethodIfExists(dest, key, value)
		if err != nil {
			return err
		}
		if found {
			return nil
		}

		if util.IndirectValue(rvDest).Kind() == reflect.Struct {
			info := getTypeInfo(rvDest.Type(), model.SchemeTagName)
			var ok bool
			if field, ok = info.field(rvDest, key); !ok {
				return nil
			}
		}
	}

	return p.setFieldValue(field, key, value)
}

func (p *MultipartParser) setFieldValue(field reflect.Value, key string, value interface{}) error {
	if !field.IsValid() {
		return fmt.Errorf("invalid field")
	}

	if !field.CanSet() {
		return fmt.Errorf("field %s cannot be set", key)
	}

	switch field.Kind() {
	case reflect.Ptr:
		return p.setPointer(field, key, value)
	case reflect.Slice:
		return p.setSlice(field, key, value)
	case reflect.Struct:
		return p.setStruct(field, key, value)
	case reflect.Map:
		return p.setMap(field, key, value)
	case reflect.Interface:
		return p.setInterface(field, key, value)
	default:
		return p.setPrimitive(field, value)
	}
}

func (p *MultipartParser) setInterface(field reflect.Value, key string, value interface{}) error {
	if value == nil {
		field.Set(reflect.Zero(field.Type()))
		return nil
	}

	reflectedValue := reflect.ValueOf(value)
	if !reflectedValue.Type().AssignableTo(field.Type()) {
		return newValidationError(key, "Cannot assign value of type %s to type %s", reflectedValue.Type(), field.Type())
	}

	field.Set(reflectedValue)
	return nil
}

func (p *MultipartParser) setPointer(field reflect.Value, key string, value interface{}) error {
	if value == nil && field.Kind() == reflect.Ptr {
		return nil
	}
	indirectType := field.Type().Elem()
	field.Set(reflect.New(indirectType).Elem().Addr().Convert(reflect.PointerTo(indirectType)))
	return p.setFieldValue(field.Elem(), key, value)
}

func (p *MultipartParser) setSlice(field reflect.Value, key string, value interface{}) error {
	if !field.IsValid() || !field.CanSet() {
		return fmt.Errorf("invalid or unsettable slice field")
	}

	elementType := field.Type().Elem()

	reflectedValue := reflect.ValueOf(value)
	if reflectedValue.Kind() != reflect.Slice {
		return &error2.ValidationErrors{
			error2.ValidationError{Field: key, Err: "Value must be a slice"},
		}
	}

	sliceLen := reflectedValue.Len()
	// Create a new slice with the correct capacity
	newSlice := reflect.MakeSlice(field.Type(), 0, sliceLen)

	for i := 0; i < sliceLen; i++ {
		// Create a new element of the correct type
		rv := reflect.New(elementType).Elem()
		if err := p.processValue(rv.Addr().Interface(), reflectedValue.Index(i).Interface(), ""); err != nil {
			return fmt.Errorf("failed to process slice element: %w", err)
		}
		newSlice = reflect.Append(newSlice, rv)
	}

	field.Set(newSlice)
	return nil
}

func (p *MultipartParser) setMap(field reflect.Value, key string, value interface{}) error {
	m, ok := value.(map[string]any)
	if !ok {
		return &error2.ValidationErrors{
			error2.ValidationError{Field: key, Err: "Value must be map"},
		}
	}

	field.Set(reflect.MakeMap(field.Type()))
	for k, v := range m {
		mapValueRType := field.Type().Elem()
		rv := reflect.New(mapValueRType).Elem().Addr().Convert(reflect.PointerTo(mapValueRType)).Elem()
		err := p.processValue(rv.Addr().Interface(), v, "")
		if err != nil {
			return err
		}
		field.SetMapIndex(reflect.ValueOf(k), rv)
	}
	return nil
}

func (p *MultipartParser) setStruct(field reflect.Value, key string, value interface{}) error {
	// Handle time-like structs from string form values
	if ok, err := setTimeLikeFromValue(field, value); ok {
		if err != nil {
			return newValidationError(key, "Cannot parse time value: %v", err)
		}
		return nil
	}

	if bound, err := bindObject(field, key, value); bound {
		return err
	}

	found, err := p.initDomain(field, key, value)
	if err != nil {
		return err
	}
	if found {
		return nil
	}

	if nestedValue, ok := value.(map[string]any); ok {
		err = p.initStruct(field.Addr().Interface(), nestedValue)
		if err != nil {
			return err
		}
		return nil
	}
	return nil
}

func (p *MultipartParser) setPrimitive(field reflect.Value, value interface{}) error {
	if value == nil {
		return nil
	}

	primitive, err := util.ResolvePrimitive(field.Kind(), fmt.Sprintf("%v", value))
	if err != nil {
		return err
	}
	field.Set(reflect.ValueOf(primitive).Convert(field.Type()))
	return nil
}

func (p *MultipartParser) callBindMethodIfExists(command any, fieldName string, value any) (bool, error) {
	rvArg := reflect.ValueOf(command)
	t := rvArg.Type()

	if util.IndirectValue(rvArg).Kind() != reflect.Struct {
		return false, nil
	}

	info := getTypeInfo(t, "scheme")

	if _, ok := info.fields[fieldName]; !ok {
		return false, nil
	}

	method, ok := info.bindMethods[util.StudlyCase(fieldName)]
	if !ok {
		return false, nil
	}

	// Get the method value from the receiver
	methodValue := rvArg.MethodByName(method.Name)
	if !methodValue.IsValid() {
		return false, nil
	}

	var processedValue any
	if _, ok := value.(map[string]any); !ok {
		var err error
		// Check if method expects a parameter
		if methodValue.Type().NumIn() > 0 {
			processedValue, err = util.ResolvePrimitive(methodValue.Type().In(0).Kind(), fmt.Sprintf("%v", value))
			if err != nil {
				return false, &error2.ValidationErrors{
					error2.ValidationError{Field: fieldName, Err: err.Error()},
				}
			}
		}
	}

	outputs := methodValue.Call([]reflect.Value{reflect.ValueOf(processedValue)})
	if len(outputs) > 0 {
		if outputs[0].IsZero() {
			return true, nil
		}

		output, ok := outputs[0].Interface().(error)
		if !ok {
			return false, fmt.Errorf("Bind method must return error or nothing")
		}

		var validationErrors *error2.ValidationErrors
		if errors.As(output, &validationErrors) {
			return false, output
		}

		return false, &error2.ValidationErrors{error2.ValidationError{
			Field: fieldName,
			Err:   output.Error(),
		}}
	}

	return true, nil
}

func (p *MultipartParser) initDomain(field reflect.Value, fieldName string, value any) (bool, error) {
	if field.Kind() != reflect.Struct {
		return false, nil
	}

	s := reflect.New(field.Type()).Interface()
	if !util.IsGenericImplemented(s, (*core.IDomain[any])(nil)) {
		return false, nil
	}

	scheme := cache.GetDomainSchemeCache().ParseDomain(s)
	if scheme == nil {
		return false, fmt.Errorf("failed to Parse domain scheme")
	}

	primaryField := scheme.PrioritizedPrimaryField
	if primaryField == nil {
		return false, fmt.Errorf("no primary field found in domain scheme")
	}

	dest := reflect.New(field.Type()).Interface()

	id, err := util.ResolvePrimitive(primaryField.FieldType.Kind(), fmt.Sprintf("%v", value))
	if err != nil {
		return false, &error2.ValidationErrors{
			error2.ValidationError{Field: fieldName, Err: fmt.Sprintf("invalid ID value: %v", err)},
		}
	}

	neededGeneralType := core.GeneralDataTypeOf(util.IndirectType(primaryField.FieldType).Kind())
	if neededGeneralType != core.GeneralDataTypeOf(reflect.TypeOf(id).Kind()) {
		return false, &error2.ValidationErrors{
			error2.ValidationError{Field: fieldName, Err: fmt.Sprintf("Input value must be %s", neededGeneralType)},
		}
	}

	if err := db.Builder().WhereEqual(primaryField.DBName, value).Get(dest); err != nil {
		return false, fmt.Errorf("failed to fetch domain: %w", err)
	}

	domainMeta, ok := dest.(core.IDomainMeta)
	if !ok {
		return false, fmt.Errorf("destination does not implement IDomainMeta")
	}

	if !domainMeta.GetLoaded() {
		return false, &error2.ValidationErrors{
			error2.ValidationError{Field: fieldName, Err: fmt.Sprintf("Record with specified primary key (%v) was not found", value)},
		}
	}

	field.Set(reflect.ValueOf(dest).Elem())
	return true, nil
}
