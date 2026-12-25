package http

import (
	"bytes"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-playground/validator/v10"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbits/gorgany/v2/app/core"
	error2 "github.com/osbits/gorgany/v2/err"
)

type outOfStock struct{ item string }

func (e *outOfStock) Error() string { return e.item + " is out of stock" }

// TestAWrappedErrorReachesItsHandler: a service that said where a validation error came from with
// fmt.Errorf("…: %w", err) turned it into a 500.
func TestAWrappedErrorReachesItsHandler(t *testing.T) {
	var given error
	SetErrorHandlers(map[string]core.ErrorHandler{
		"outOfStock": func(err error, message core.HttpMessage) {
			given = err
			message.Response().Text("sold out", http.StatusConflict)
		},
	})
	t.Cleanup(func() { SetErrorHandlers(map[string]core.ErrorHandler{}) })

	status := func(err error) int {
		request := httptest.NewRequest(http.MethodPost, "/", nil)
		request.Header.Set("Accept", "application/json")
		message, recorder := newTestMessage(t, request)
		Catch(err, message)
		return recorder.Code
	}

	entry := error2.ValidationError{Field: "name", Err: "is required"}
	stock := &outOfStock{"tea"}
	for name, test := range map[string]struct {
		err  error
		want int
	}{
		"plain":              {&error2.ValidationErrors{entry}, 422},
		"wrapped":            {fmt.Errorf("invoice: %w", &error2.ValidationErrors{entry}), 422},
		"wrapped twice":      {fmt.Errorf("job: %w", fmt.Errorf("invoice: %w", &entry)), 422},
		"by value":           {entry, 422},
		"a list by value":    {fmt.Errorf("invoice: %w", error2.ValidationErrors{entry}), 422},
		"joined":             {errors.Join(errors.New("first"), &entry), 422},
		"a body":             {fmt.Errorf("import: %w", error2.NewInputBodyParseError("", "csv", errors.New("x"))), 400},
		"a token":            {fmt.Errorf("auth: %w", error2.NewJwtAuthError()), 401},
		"the application's":  {fmt.Errorf("order: %w", stock), 409},
		"the outermost wins": {&wrappedStock{outOfStock: stock, cause: &entry}, 422},
		"unknown":            {fmt.Errorf("order: %w", errors.New("disk full")), 500},
	} {
		assert.Equal(t, test.want, status(test.err), name)
	}
	assert.Equal(t, http.StatusConflict, status(fmt.Errorf("order: %w", stock)))
	assert.Same(t, stock, given, "the handler is given the error it is registered for")
}

type wrappedStock struct {
	*outOfStock
	cause error
}

func (w *wrappedStock) Unwrap() error { return w.cause }

// TestAMultipartFormIsReadAsAForm: PostForm read the body through the limit for a JSON body, and
// found no fields in it.
func TestAMultipartFormIsReadAsAForm(t *testing.T) {
	withViper(t, map[string]any{"http.security.body.maxSizeMB": 1})
	body, contentType := multipartBody(t, map[string]string{core.CSRFFormFieldName: "token"}, 3<<20)
	request := httptest.NewRequest(http.MethodPost, "/", body)
	request.Header.Set("Content-Type", contentType)
	message, _ := newTestMessage(t, request)

	values, err := PostFormValues(message)
	assert.NoError(t, err)
	assert.Equal(t, "token", values.Get(core.CSRFFormFieldName))

	form := message.Request().GetMultipartFormValues()
	if assert.NotNil(t, form, "the handler still gets the upload") {
		assert.Equal(t, int64(3<<20), form.File["file"][0].Size)
	}
	assert.NoError(t, message.Close())
}

func multipartBody(t *testing.T, fields map[string]string, fileSize int) (*bytes.Buffer, string) {
	t.Helper()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	for name, value := range fields {
		require.NoError(t, writer.WriteField(name, value))
	}
	part, err := writer.CreateFormFile("file", "a.txt")
	require.NoError(t, err)
	_, err = part.Write(bytes.Repeat([]byte("a"), fileSize))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return body, writer.FormDataContentType()
}

type ownWrapper struct{ cause error }

func (w *ownWrapper) Error() string { return "wrapped" }
func (w *ownWrapper) Unwrap() error { return w.cause } // panics on a nil pointer

type circle struct{}

func (c circle) Error() string   { return "again" }
func (c circle) Unwrap() []error { return []error{c, c} }

// TestAnErrorOfAnotherPackageIsNotOurs: handlers go by the bare name of a type, and go-playground's
// ValidationErrors were given to the framework's handler, past the application's default one.
func TestAnErrorOfAnotherPackageIsNotOurs(t *testing.T) {
	foreign := validator.New().Struct(struct {
		Name string `validate:"required"`
	}{})
	require.IsType(t, validator.ValidationErrors{}, foreign)
	ours := &error2.ValidationErrors{{Field: "name", Err: "is required"}}
	own := func(status int) core.ErrorHandler {
		return func(_ error, message core.HttpMessage) { message.Response().Text("", status) }
	}
	t.Cleanup(func() { SetErrorHandlers(map[string]core.ErrorHandler{}) })

	for name, test := range map[string]struct {
		handlers map[string]core.ErrorHandler
		err      error
		want     int
	}{
		"plain":                {map[string]core.ErrorHandler{"Default": own(418)}, foreign, 418},
		"wrapped":              {map[string]core.ErrorHandler{"Default": own(418)}, fmt.Errorf("x: %w", foreign), 418},
		"beside ours":          {map[string]core.ErrorHandler{"Default": own(418)}, errors.Join(foreign, ours), 422},
		"with its handler":     {map[string]core.ErrorHandler{"ValidationErrors": own(400)}, foreign, 400},
		"ours, own handler":    {map[string]core.ErrorHandler{"ValidationErrors": own(400)}, fmt.Errorf("x: %w", ours), 400},
		"no default handler":   {map[string]core.ErrorHandler{"Default": nil}, errors.New("x"), 500},
		"unwraps to itself":    {nil, circle{}, 500},
		"unwraps with a panic": {nil, (*ownWrapper)(nil), 500},
		"no error":             {nil, nil, 500},
	} {
		SetErrorHandlers(test.handlers)
		request := httptest.NewRequest(http.MethodPost, "/", nil)
		request.Header.Set("Accept", "application/json")
		message, recorder := newTestMessage(t, request)
		require.NotPanics(t, func() { Catch(test.err, message) }, name)
		assert.Equal(t, test.want, recorder.Code, name)
	}
}
