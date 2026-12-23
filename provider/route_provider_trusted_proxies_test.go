package provider

import (
	"net/netip"
	"testing"

	"github.com/osbits/gorgany/v2/http"
	"github.com/osbits/gorgany/v2/http/middleware"
	"github.com/osbits/gorgany/v2/service"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RouteProvider.Boot installs http.security.trustedProxies as the framework's policy before it
// registers anything, so the rate limiters it registers, CsrfController's among them, and
// every message it serves resolve the client with it.

func TestBootInstallsTheConfiguredTrustedProxies(t *testing.T) {
	withTrustedProxies(t, []any{"10.0.0.0/8"}, "X-Forwarded-For")

	p := NewRouteProvider()
	p.Register(service.NewContainer())
	require.NotPanics(t, func() { p.Boot(service.NewContainer()) })

	assert.True(t, http.DefaultTrustedProxies().Trusts(netip.MustParseAddr("10.1.2.3")))
	assert.Equal(t, "X-Forwarded-For", http.DefaultTrustedProxies().Header())
}

// TestBootRefusesAMalformedProxyList. A typo would otherwise trust nobody, and put every client
// behind the proxy in one rate-limit bucket, without a word.
func TestBootRefusesAMalformedProxyList(t *testing.T) {
	for name, config := range map[string][2]any{
		"a bad range":        {[]any{"10.0.0.0/33"}, "X-Forwarded-For"},
		"every address":      {[]any{"0.0.0.0/0"}, "X-Forwarded-For"},
		"no header named":    {[]any{"10.0.0.0/8"}, ""},
		"unsupported header": {[]any{"10.0.0.0/8"}, "Forwarded"},
	} {
		t.Run(name, func(t *testing.T) {
			withTrustedProxies(t, config[0], config[1].(string))
			assert.Panics(t, func() { NewRouteProvider().Boot(service.NewContainer()) })
		})
	}
}

// TestBootRefusesTheDeprecatedFlagWithoutAPolicy. TrustForwardedFor used to key on the
// left-most X-Forwarded-For entry. An app still setting it has a proxy in front and has not
// listed it: keying on the proxy would put every client in one bucket, so the boot stops.
func TestBootRefusesTheDeprecatedFlagWithoutAPolicy(t *testing.T) {
	withTrustedProxies(t, nil, "")

	limiter := middleware.NewRateLimitMiddleware(middleware.PerMinute(5))
	limiter.TrustForwardedFor = true

	c := service.NewContainer()
	p := NewRouteProvider()
	p.DisableCsrfController()
	p.AddMiddleware(http.NewMiddlewareConfigBuilder().
		WithPattern("/session/login").
		AsFilter().
		WithMiddleware(limiter).
		Build())
	p.Register(c)

	assert.PanicsWithError(t,
		"middleware *middleware.RateLimitMiddleware on /session/login: "+limiter.CheckConfig().Error(),
		func() { p.Boot(c) })

	withTrustedProxies(t, []any{"10.0.0.0/8"}, "X-Forwarded-For")
	c = service.NewContainer()
	p.Register(c)
	assert.NotPanics(t, func() { p.Boot(c) }, "listing the proxy satisfies it")
}

func withTrustedProxies(t *testing.T, proxies any, header string) {
	t.Helper()

	previousPolicy := http.SetDefaultTrustedProxies(nil)
	previousProxies, previousHeader := viper.Get(http.ConfigTrustedProxies), viper.Get(http.ConfigClientIPHeader)
	viper.Set(http.ConfigTrustedProxies, proxies)
	viper.Set(http.ConfigClientIPHeader, header)

	t.Cleanup(func() {
		viper.Set(http.ConfigTrustedProxies, previousProxies)
		viper.Set(http.ConfigClientIPHeader, previousHeader)
		http.SetDefaultTrustedProxies(previousPolicy)
	})
}
