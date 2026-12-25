package http

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	error2 "github.com/osbits/gorgany/v2/err"
)

// TestAMalformedQueryStringIsABadRequest: Query returns nil for one, and the binder went on
// with it, so any client could turn a route with a query DTO into a panic and a 500.
func TestAMalformedQueryStringIsABadRequest(t *testing.T) {
	for _, query := range []string{"limit=%zz", "limit=1;2", "a[0][b]=1&a[0][b]=2"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.RawQuery = query
		req.Header.Set("Accept", "application/json")
		message, recorder := newTestMessage(t, req)

		var dest struct {
			Limit int `scheme:"limit"`
		}
		var err error
		require.NotPanics(t, func() { err = (&QueryParser{message: message}).Parse(&dest) }, query)
		var parseError *error2.InputBodyParseError
		require.ErrorAs(t, err, &parseError, query)

		Catch(err, message)
		assert.Equal(t, http.StatusBadRequest, recorder.Code, query)
	}
}
