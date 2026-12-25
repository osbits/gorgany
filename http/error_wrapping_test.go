package http

import (
	"bytes"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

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
