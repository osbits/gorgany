package http

import (
	"fmt"
	gohttp "net/http"
	"reflect"

	"github.com/osbits/gorgany/v2"
	"github.com/osbits/gorgany/v2/app"
	"github.com/osbits/gorgany/v2/app/core"
	error2 "github.com/osbits/gorgany/v2/err"
	"github.com/osbits/gorgany/v2/service/dto"
	"github.com/osbits/gorgany/v2/util"
)

var defaultHandlers = map[string]core.ErrorHandler{
	"ValidationErrors":     processValidationErrors,
	"ValidationError":      processValidationError,
	"InputBodyParseError":  processBodyParsingError,
	"InputParamParseError": processInputParsingError,
	"Default":              processDefaultError,
	"JwtAuthError":         processJwtAuthError,
}

var customHandlers = make(map[string]core.ErrorHandler)

func SetErrorHandlers(handlers map[string]core.ErrorHandler) {
	customHandlers = handlers
}

func GetErrorHandler(errName string) core.ErrorHandler {
	if h, ok := customHandlers[errName]; ok {
		return h
	}
	if h, ok := defaultHandlers[errName]; ok {
		return h
	}
	if h, ok := customHandlers["Default"]; ok {
		return h
	}

	return processDefaultError
}

// maxWrappedErrors is how many errors Catch looks at inside one. An error may unwrap to itself.
const maxWrappedErrors = 100

// Catch answers err with the handler registered for its type.
//
// The error may be wrapped: a service that adds context with fmt.Errorf("…: %w", err) turned a
// validation error into a 500. The outermost error whose type has a handler counts, and it is
// what the handler is given.
func Catch(err error, message core.HttpMessage) {
	left := maxWrappedErrors
	if handler, handled := findErrorHandler(err, true, &left); handler != nil {
		handler(handled, message)
		return
	}
	if handler := customHandlers["Default"]; handler != nil {
		handler(err, message)
		return
	}
	processDefaultError(err, message)
}

func findErrorHandler(err error, outermost bool, left *int) (handler core.ErrorHandler, handled error) {
	if err == nil || *left == 0 {
		return nil, nil
	}
	*left--

	if handler := handlerOf(err, outermost); handler != nil {
		return handler, err
	}
	for _, wrapped := range unwrap(err) {
		if handler, handled = findErrorHandler(wrapped, false, left); handler != nil {
			return handler, handled
		}
	}
	return nil, nil
}

// handlerOf returns the handler for the type of err itself.
//
// Handlers are registered under the bare name of a type, and other packages use the same names:
// go-playground's validator has ValidationErrors too. The framework's handlers know only its own
// types. An application's is asked by name, but for a wrapped error of another package that is
// called like one of the framework's: that one has always gone to the default handler.
func handlerOf(err error, outermost bool) core.ErrorHandler {
	t := util.IndirectType(reflect.TypeOf(err))
	name := t.Name()
	if name == "" || name == "Default" {
		return nil
	}
	builtin := defaultHandlers[name]
	ours := t.PkgPath() == frameworkErrors
	if handler := customHandlers[name]; handler != nil && (outermost || ours || builtin == nil) {
		return handler
	}
	if ours {
		return builtin
	}
	return nil
}

var frameworkErrors = reflect.TypeFor[error2.ValidationError]().PkgPath()

// unwrap returns the errors err wraps. An Unwrap that panics, as one on a nil pointer may, wraps
// nothing: the request still has to be answered.
func unwrap(err error) (wrapped []error) {
	defer func() {
		if recover() != nil {
			wrapped = nil
		}
	}()
	switch wrapper := err.(type) {
	case interface{ Unwrap() error }:
		return []error{wrapper.Unwrap()}
	case interface{ Unwrap() []error }:
		return wrapper.Unwrap()
	}
	return nil
}

// processDefaultError is the catch-all 500.
//
// It used to answer every caller with text/plain, so an API client got an HTML-shaped
// body it could not parse (C2). The dev-mode detail — the error and a stacktrace — is
// unchanged and still only in dev; prod stays generic, because an unclassified error
// message can carry anything.
func processDefaultError(err error, message core.HttpMessage) {
	error2.PrintError(err)

	reason := "Oops... Internal error."
	if app.GetRunMode() == gorgany.Dev {
		reason = fmt.Sprintf("Oops... 500 error.\n %v \n%s", err, error2.GetStacktrace())
	}

	if WantsJSON(message) {
		message.Response().JSON(
			dto.ReturnObject(nil, core.InternalErrorHttpStatus, reason),
			core.InternalErrorHttpStatus.Status)
		return
	}

	message.Response().Text(reason, core.InternalErrorHttpStatus.Status)
}

// processValidationErrors answers a DTO that failed validation.
//
// Three defects, all of them in the four lines this replaces.
//
// It answered *every* caller with a redirect, API clients included — so B2's whole point,
// a validation payload a client can read, was unobservable through the framework default.
// docs/VALIDATION.md and MIGRATE_TO_V2_PROMPT.md both already documented the 422 this now
// returns. The reason nothing caught it is that e2e/fixture-app registers its own handler
// for ValidationErrors, so the e2e harness never reached this one, and C2 negotiated the
// other four default handlers but not this one.
//
// The redirect was a 301, which is permanently cacheable and which browsers rewrite to a
// GET — so a browser could cache "POST this URL → GET that one" for good. 303 See Other is
// the post-redirect-get status, and it is not cacheable by default.
//
// And it passed Referer() straight through, so a client that sends no Referer — a privacy
// setting, a direct POST — got Location: "" and a redirect to nowhere. There is nothing to
// go back to in that case, so the errors are returned instead.
func processValidationErrors(err error, message core.HttpMessage) {
	validationErrors, ok := err.(*error2.ValidationErrors)
	if value, isValue := err.(error2.ValidationErrors); isValue {
		validationErrors, ok = &value, true
	}
	if !ok || validationErrors == nil {
		// Catch dispatches on the error's bare type name, so any type named
		// ValidationErrors from any package reaches this handler. The unchecked
		// assertion this replaces panicked on one.
		processDefaultError(err, message)
		return
	}

	if WantsJSON(message) {
		respondWithValidationErrors(message, validationErrors)
		return
	}

	target := refererOf(message)
	if target == "" {
		respondWithValidationErrors(message, validationErrors)
		return
	}

	message.RedirectWithFlash(target, gohttp.StatusSeeOther,
		map[string]any{"validation": validationErrors})
}

func processValidationError(err error, message core.HttpMessage) {
	validationError, ok := err.(*error2.ValidationError)
	if value, isValue := err.(error2.ValidationError); isValue {
		validationError, ok = &value, true
	}
	if !ok || validationError == nil {
		processDefaultError(err, message)
		return
	}

	processValidationErrors(&error2.ValidationErrors{*validationError}, message)
}

// respondWithValidationErrors writes the 422 envelope docs/VALIDATION.md documents.
func respondWithValidationErrors(message core.HttpMessage, validationErrors *error2.ValidationErrors) {
	message.Response().JSON(
		dto.ReturnObject(nil, core.ValidationHttpStatus, *validationErrors),
		core.ValidationHttpStatus.Status)
}

// refererOf reads the Referer header, tolerating a message with no raw request.
func refererOf(message core.HttpMessage) string {
	if message == nil || message.Request() == nil {
		return ""
	}
	if raw := message.Request().RawRequest(); raw != nil {
		return raw.Referer()
	}
	return ""
}

// processInputParsingError answers a path or query parameter that could not be
// converted to the handler's parameter type.
//
// It used to write Text("", 404) — an empty body, and a 404 for what is a malformed
// request rather than a missing resource. The status is unchanged to keep the break
// behaviour-only where it is observable, but the body is now negotiated and says what
// went wrong (C2).
func processInputParsingError(err error, message core.HttpMessage) {
	error2.PrintError(err)

	reason := "A request parameter could not be parsed"
	if parseError, ok := err.(*error2.InputParamParseError); ok {
		reason = parseError.Error()
	}

	if WantsJSON(message) {
		message.Response().JSON(
			dto.ReturnObject(nil, core.NotFoundHttpStatus, reason),
			core.NotFoundHttpStatus.Status)
		return
	}

	message.Response().Text(reason, core.NotFoundHttpStatus.Status)
}

// processBodyParsingError answers a body the framework could not parse with 400.
//
// It used to write Text("", 400) — an empty body with a text/plain content type, which
// told an API client nothing. It was also unreachable: nothing constructed
// InputBodyParseError, so a malformed body arrived as an empty ValidationErrors and
// processValidationErrors redirected to the Referer with a 301 (B3).
//
// Neither the response nor the log echoes the body. That was not true of the log until
// F2: InputBodyParseError.Error() included the body, and this function opens by logging
// the error, so every malformed body was written verbatim at Error level — a truncated
// POST to a login route put a cleartext password in `docker logs`. The body stays on the
// struct for a caller who reaches for it deliberately; see err.InputBodyParseError.Body.
func processBodyParsingError(err error, message core.HttpMessage) {
	// Log the request line rather than the body. Without it the entry says only that
	// *something* sent bad JSON, which is not enough to find the caller.
	error2.PrintError(fmt.Errorf("%s: %w", requestLine(message), err))

	reason := "The request body could not be parsed"
	if parseError, ok := err.(*error2.InputBodyParseError); ok && parseError.RawError != nil {
		reason = parseError.RawError.Error()
	}

	if WantsJSON(message) {
		message.Response().JSON(
			dto.ReturnObject(nil, core.BadRequestHttpStatus, reason),
			core.BadRequestHttpStatus.Status)
		return
	}

	message.Response().Text(reason, core.BadRequestHttpStatus.Status)
}

// processJwtAuthError answers an invalid or expired Bearer token.
//
// It used to write Text("", 401) — an empty body, which is the one case where that was
// almost defensible, since a JWT client rarely reads it. Negotiated anyway, so an API
// client gets the same envelope shape from every error path (C2).
func processJwtAuthError(err error, message core.HttpMessage) {
	error2.PrintError(err)

	const reason = "Unauthenticated. JWT is invalid or expired"

	if WantsJSON(message) {
		message.Response().JSON(
			dto.ReturnObject(nil, core.NotAuthorizedHttpStatus, reason),
			core.NotAuthorizedHttpStatus.Status)
		return
	}

	message.Response().Text(reason, core.NotAuthorizedHttpStatus.Status)
}

// requestLine renders "METHOD /path" for a log entry, or "<unknown request>" when the
// message has no raw request — which the error handlers can be reached with, since they
// also serve failures from before the request scope was built.
func requestLine(message core.HttpMessage) string {
	if message == nil || message.Request() == nil {
		return "<unknown request>"
	}

	raw := message.Request().RawRequest()
	if raw == nil {
		return "<unknown request>"
	}

	path := ""
	if raw.URL != nil {
		// URL.Path, not RequestURI: a query string is caller-supplied and often carries
		// a token, and this is a log line.
		path = raw.URL.Path
	}
	return raw.Method + " " + path
}
