package http

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

type unwritable struct{}

func (unwritable) MarshalText() ([]byte, error) { return nil, errors.New("SECRET detail") }

// TestAResponseThatCannotBeEncodedIsA500: the status went out before the body was encoded, and
// the error was dropped, so the client got a 200 with nothing in it.
func TestAResponseThatCannotBeEncodedIsA500(t *testing.T) {
	recorder := httptest.NewRecorder()
	scope := NewHTTPResponseScope(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	scope.JSON(map[string]any{"a": unwritable{}}, http.StatusOK)
	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "Internal error")
	assert.NotContains(t, recorder.Body.String(), "SECRET")

	recorder = httptest.NewRecorder()
	NewHTTPResponseScope(recorder, httptest.NewRequest(http.MethodGet, "/", nil)).JSON(map[string]string{"a": "<b>"}, http.StatusCreated)
	assert.Equal(t, http.StatusCreated, recorder.Code)
	assert.Equal(t, "{\"a\":\"\\u003cb\\u003e\"}\n", recorder.Body.String(), "written as it was before")
}
