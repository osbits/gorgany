package provider

import (
	"errors"
	"testing"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAnErrorAtBootIsLogged: a provider of the application whose binding fails left the framework's
// without what it needs, and nothing told.
func TestAnErrorAtBootIsLogged(t *testing.T) {
	t.Run("texts", func(t *testing.T) {
		c := service.NewContainer()
		require.NoError(t, c.SingletonLazy(func() (core.Ii18nManager, error) { return nil, errors.New("no texts") }))
		log := captureProviderLog(t)
		NewI18nProvider().Boot(c)
		assert.Contains(t, log.text(), "no texts")
	})
	t.Run("routes", func(t *testing.T) {
		c := service.NewContainer()
		require.NoError(t, c.SingletonLazy(func() (core.IWebContext, error) { return nil, errors.New("no web context") }))
		log := captureProviderLog(t)
		NewRouteProvider().Boot(c)
		assert.Contains(t, log.text(), "no web context")
	})
}
