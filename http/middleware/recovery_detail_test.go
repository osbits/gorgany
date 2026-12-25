package middleware

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbits/gorgany/v2/app/core"
)

// TestAPanicsTextStaysOnTheServerInProduction: the text of a panic went out in the response in
// every mode. It holds whatever the code put there: a query, a path, a connection string.
func TestAPanicsTextStaysOnTheServerInProduction(t *testing.T) {
	brokenHandler := map[string]core.ErrorHandler{"Default": func(error, core.HttpMessage) { panic("broken too") }}

	for name, test := range map[string]struct {
		handlers map[string]core.ErrorHandler
		value    any
	}{
		"a string":                 {map[string]core.ErrorHandler{}, "dsn postgres://app:SECRET@db"},
		"an error, handler panics": {brokenHandler, errors.New("dsn postgres://app:SECRET@db")},
		"an error":                 {map[string]core.ErrorHandler{}, errors.New("dsn postgres://app:SECRET@db")},
	} {
		t.Run(name, func(t *testing.T) {
			withErrorHandlers(t, test.handlers)
			answer := func(mode string) string {
				t.Setenv("MODE", mode)
				message := newMessage(http.MethodGet, "/boom", nil)
				NewRecoveryMiddleware().Handle(func(core.HttpMessage) { panic(test.value) })(message)
				assert.Equal(t, http.StatusInternalServerError, message.recorded.Status)
				body, err := envelope(message.recorded.Body)
				require.NoError(t, err)
				return fmt.Sprint(body["errors"], message.recorded.Text)
			}

			assert.NotContains(t, answer("prod"), "SECRET")
			assert.NotContains(t, answer(""), "SECRET", "nobody chose a mode")
			assert.Contains(t, answer("dev"), "SECRET", "development still shows it")
		})
	}
}
