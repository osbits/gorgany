package http

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rate limiter keyed on the left-most X-Forwarded-For entry and HTTPRequestScope.IP
// returned it from any caller. Behind a proxy that appends to the header, that entry is the
// one the client sent. These pin the replacement: a header counts only from a trusted proxy,
// and only the part such a proxy wrote.

// proxyRequest is a request whose peer is remoteAddr, carrying each header line given, in
// order. Lines are added rather than set, so a test can send the same header twice the way a
// client line followed by a proxy line arrives.
func proxyRequest(remoteAddr string, lines ...[2]string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = remoteAddr
	for _, line := range lines {
		r.Header.Add(line[0], line[1])
	}
	return r
}

func xff(value string) [2]string    { return [2]string{ForwardedForHeader, value} }
func realIP(value string) [2]string { return [2]string{RealIPHeader, value} }

// behindOneProxy trusts the load balancer at 10.0.0.2, which appends to X-Forwarded-For.
func behindOneProxy() *TrustedProxies {
	return MustTrustedProxies([]string{"10.0.0.2"}, ForwardedForHeader)
}

// --------------------------------------------------------------- whom to trust

func TestWithNoPolicyTheClientIsThePeer(t *testing.T) {
	for _, trusted := range []*TrustedProxies{nil, {}, MustTrustedProxies(nil, "")} {
		r := proxyRequest("10.0.0.2:40000", xff("203.0.113.9"), realIP("203.0.113.8"))
		assert.Equal(t, "10.0.0.2", trusted.ClientIP(r))
	}
}

func TestHeadersFromAnUntrustedPeerAreIgnored(t *testing.T) {
	// The app is reachable directly as well as through the proxy, and this caller skipped it.
	r := proxyRequest("198.51.100.4:40000", xff("203.0.113.9"))
	assert.Equal(t, "198.51.100.4", behindOneProxy().ClientIP(r))
}

// TestRotatingTheLeftmostEntryDoesNotChangeTheClient is the reported bypass. The client sends
// a different X-Forwarded-For each time; nginx's $proxy_add_x_forwarded_for and AWS ALB
// append the address they saw. Keyed on the left-most entry, every request was a new client.
func TestRotatingTheLeftmostEntryDoesNotChangeTheClient(t *testing.T) {
	trusted := behindOneProxy()

	for i := 0; i < 5; i++ {
		r := proxyRequest("10.0.0.2:40000", xff(fmt.Sprintf("192.0.2.%d, 203.0.113.9", i)))
		assert.Equal(t, "203.0.113.9", trusted.ClientIP(r))
	}
}

// TestEveryHeaderLineIsRead. header.Get returns only the first line, which is the client's
// when a proxy adds a line of its own instead of extending the existing one.
func TestEveryHeaderLineIsRead(t *testing.T) {
	r := proxyRequest("10.0.0.2:40000", xff("192.0.2.1"), xff("203.0.113.9"))
	assert.Equal(t, "203.0.113.9", behindOneProxy().ClientIP(r))

	r = proxyRequest("10.0.0.2:40000", xff("192.0.2.1, 192.0.2.2"), xff("198.51.100.1, 10.0.0.3"))
	trusted := MustTrustedProxies([]string{"10.0.0.0/24"}, ForwardedForHeader)
	assert.Equal(t, "198.51.100.1", trusted.ClientIP(r))
}

func TestTheWalkSkipsEveryTrustedHop(t *testing.T) {
	// client -> CDN edge (192.0.2.50) -> load balancer (10.0.0.7) -> app. Both proxies trusted.
	trusted := MustTrustedProxies([]string{"192.0.2.0/24", "10.0.0.0/8"}, ForwardedForHeader)
	r := proxyRequest("10.0.0.7:40000", xff("198.51.100.99, 203.0.113.9, 192.0.2.50"))

	assert.Equal(t, "203.0.113.9", trusted.ClientIP(r))
}

// TestAnUnlistedHopBecomesTheClient is the price of the right-to-left walk, pinned so it is
// documented rather than discovered: a CDN edge that is not listed is taken for the client,
// and everyone behind that edge shares its identity.
func TestAnUnlistedHopBecomesTheClient(t *testing.T) {
	r := proxyRequest("10.0.0.7:40000", xff("203.0.113.9, 192.0.2.50"))
	trusted := MustTrustedProxies([]string{"10.0.0.0/8"}, ForwardedForHeader)

	assert.Equal(t, "192.0.2.50", trusted.ClientIP(r))
}

func TestARequestFromInsideTheTrustedNetworkIsItsSender(t *testing.T) {
	trusted := MustTrustedProxies([]string{"10.0.0.0/8"}, ForwardedForHeader)

	// A health check from the proxy itself names nobody.
	assert.Equal(t, "10.0.0.2", trusted.ClientIP(proxyRequest("10.0.0.2:40000")))

	// An internal service calling through the proxy: every entry is trusted, and the
	// left-most is the one that sent it.
	r := proxyRequest("10.0.0.2:40000", xff("10.1.2.3, 10.0.0.5"))
	assert.Equal(t, "10.1.2.3", trusted.ClientIP(r))
}

// ----------------------------------------------------------------- what is read

// TestPortsAreDropped. Some proxies write address:port. Keyed on it, every connection would
// be a new client.
func TestPortsAreDropped(t *testing.T) {
	trusted := behindOneProxy()

	for entry, want := range map[string]string{
		"203.0.113.50:50112":          "203.0.113.50",
		"[2001:db8::7]:50112":         "2001:db8::7",
		"[2001:db8::7]":               "2001:db8::7",
		"2001:db8::7":                 "2001:db8::7",
		"2001:DB8:0:0:0:0:0:7":        "2001:db8::7",
		"::ffff:203.0.113.50":         "203.0.113.50",
		"[::ffff:203.0.113.50]:50112": "203.0.113.50",
		"  203.0.113.50  ":            "203.0.113.50",
	} {
		r := proxyRequest("10.0.0.2:40000", xff("192.0.2.1, "+entry))
		assert.Equalf(t, want, trusted.ClientIP(r), "entry %q", entry)
	}
}

// TestAMalformedEntryFallsBackToThePeer. An entry that is not an address, where a trusted
// proxy should have written one, means the header cannot be trusted at all.
func TestAMalformedEntryFallsBackToThePeer(t *testing.T) {
	trusted := MustTrustedProxies([]string{"10.0.0.0/8"}, ForwardedForHeader)

	for _, header := range []string{
		"203.0.113.9, unknown",
		"203.0.113.9, ",
		"203.0.113.9,,10.0.0.5",
		"203.0.113.9, example.com",
		"203.0.113.9, 10.0.0.300",
		"203.0.113.9, _hidden",
		`203.0.113.9, "[2001:db8::7]"`,
		"garbage, 10.0.0.5",
	} {
		r := proxyRequest("10.0.0.2:40000", xff(header))
		assert.Equalf(t, "10.0.0.2", trusted.ClientIP(r), "header %q", header)
	}
}

// TestTheWalkStopsBeforeWhatTheClientWrote. Rubbish to the left of the client entry is the
// client's own, and is never reached.
func TestTheWalkStopsBeforeWhatTheClientWrote(t *testing.T) {
	r := proxyRequest("10.0.0.2:40000", xff("rubbish, also rubbish, 203.0.113.9"))
	assert.Equal(t, "203.0.113.9", behindOneProxy().ClientIP(r))
}

// TestTheNamedHeaderIsTheOnlyOneRead. A proxy that sets only X-Real-IP passes the client's own
// X-Forwarded-For through untouched, so falling back from one header to the other would hand
// the choice back to the client.
func TestTheNamedHeaderIsTheOnlyOneRead(t *testing.T) {
	r := proxyRequest("10.0.0.2:40000", xff("192.0.2.66"), realIP("203.0.113.9"))

	byRealIP := MustTrustedProxies([]string{"10.0.0.2"}, RealIPHeader)
	assert.Equal(t, "203.0.113.9", byRealIP.ClientIP(r))

	onlyXff := proxyRequest("10.0.0.2:40000", xff("192.0.2.66"))
	assert.Equal(t, "10.0.0.2", byRealIP.ClientIP(onlyXff),
		"X-Real-IP was named, so a client's X-Forwarded-For must not stand in for it")

	onlyRealIP := proxyRequest("10.0.0.2:40000", realIP("192.0.2.66"))
	assert.Equal(t, "10.0.0.2", behindOneProxy().ClientIP(onlyRealIP),
		"X-Forwarded-For was named, so a client's X-Real-IP must not stand in for it")
}

// TestASingleAddressHeaderMustHoldExactlyOne. Two lines mean the proxy added its own beside
// the client's instead of replacing it, and there is no telling which is which.
func TestASingleAddressHeaderMustHoldExactlyOne(t *testing.T) {
	trusted := MustTrustedProxies([]string{"10.0.0.2"}, RealIPHeader)

	for _, r := range []*http.Request{
		proxyRequest("10.0.0.2:40000", realIP("192.0.2.66"), realIP("203.0.113.9")),
		proxyRequest("10.0.0.2:40000", realIP("192.0.2.66, 203.0.113.9")),
		proxyRequest("10.0.0.2:40000", realIP("not an address")),
	} {
		assert.Equal(t, "10.0.0.2", trusted.ClientIP(r))
	}

	assert.Equal(t, "2001:db8::7",
		trusted.ClientIP(proxyRequest("10.0.0.2:40000", realIP("[2001:db8::7]:443"))))
}

func TestACdnHeaderCanBeNamed(t *testing.T) {
	trusted := MustTrustedProxies([]string{"10.0.0.2"}, "cf-connecting-ip")
	assert.Equal(t, "Cf-Connecting-Ip", trusted.Header())

	r := proxyRequest("10.0.0.2:40000", [2]string{"CF-Connecting-IP", "203.0.113.9"}, xff("192.0.2.66"))
	assert.Equal(t, "203.0.113.9", trusted.ClientIP(r))
}

func TestThePeerIsCanonical(t *testing.T) {
	assert.Equal(t, "203.0.113.9", (*TrustedProxies)(nil).ClientIP(proxyRequest("[::ffff:203.0.113.9]:1")))
	assert.Equal(t, "2001:db8::1", (*TrustedProxies)(nil).ClientIP(proxyRequest("[2001:0db8::1]:1")))

	// An IPv4-mapped peer is matched against an IPv4 range.
	r := proxyRequest("[::ffff:10.0.0.2]:40000", xff("203.0.113.9"))
	assert.Equal(t, "203.0.113.9", behindOneProxy().ClientIP(r))
}

func TestAPeerThatIsNotAnAddressIsReturnedAsItIs(t *testing.T) {
	trusted := behindOneProxy()

	assert.Equal(t, "", trusted.ClientIP(proxyRequest("", xff("203.0.113.9"))))
	assert.Equal(t, "@", trusted.ClientIP(proxyRequest("@", xff("203.0.113.9"))))
	assert.Equal(t, "pipe", trusted.ClientIP(proxyRequest("pipe:0", xff("203.0.113.9"))))
	assert.Equal(t, "", trusted.ClientIP(nil))
}

// ---------------------------------------------------------------- construction

func TestProxiesAreRangesOrAddresses(t *testing.T) {
	trusted := MustTrustedProxies([]string{"10.0.0.0/8", " 192.0.2.10 ", "2001:db8::/32", "", "172.16.5.4/12"}, ForwardedForHeader)

	for addr, want := range map[string]bool{
		"10.255.0.1":      true,
		"192.0.2.10":      true,
		"192.0.2.11":      false,
		"2001:db8::99":    true,
		"2001:db9::1":     false,
		"172.31.0.1":      true, // 172.16.5.4/12 is read as 172.16.0.0/12
		"::ffff:10.0.0.1": true,
	} {
		assert.Equalf(t, want, trusted.Trusts(netip.MustParseAddr(addr)), "address %s", addr)
	}
	assert.True(t, trusted.Enabled())
	assert.Equal(t, ForwardedForHeader, trusted.Header())
}

func TestAnIPv4MappedRangeMatchesIPv4(t *testing.T) {
	trusted := MustTrustedProxies([]string{"::ffff:10.0.0.0/104"}, ForwardedForHeader)
	assert.True(t, trusted.Trusts(netip.MustParseAddr("10.1.2.3")))
}

func TestMalformedProxiesAreRefused(t *testing.T) {
	for _, entry := range []string{"10.0.0.300", "10.0.0.0/33", "example.com", "10.0.0.0/8/8", "fe80::1%eth0/64"} {
		_, err := NewTrustedProxies([]string{entry}, ForwardedForHeader)
		assert.Errorf(t, err, "entry %q", entry)
	}
}

// TestARangeCoveringEverythingIsRefused. Trusting every address walks past every entry to the
// left-most, which the client wrote: the defect this type removes.
func TestARangeCoveringEverythingIsRefused(t *testing.T) {
	for _, entry := range []string{"0.0.0.0/0", "::/0", "203.0.113.9/0"} {
		_, err := NewTrustedProxies([]string{entry}, ForwardedForHeader)
		require.Errorf(t, err, "entry %q", entry)
		assert.Contains(t, err.Error(), "every address")
	}
}

// TestTheHeaderIsNeverDefaulted. Assuming X-Forwarded-For behind a proxy that sets only
// X-Real-IP reads a header the client wrote.
func TestTheHeaderIsNeverDefaulted(t *testing.T) {
	_, err := NewTrustedProxies([]string{"10.0.0.2"}, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), ForwardedForHeader)
	assert.Contains(t, err.Error(), RealIPHeader)

	// With no proxy there is nothing to read it from, so it may be left out, or set ahead of
	// a proxy list that arrives per environment.
	for _, header := range []string{"", ForwardedForHeader} {
		trusted, err := NewTrustedProxies(nil, header)
		require.NoError(t, err)
		assert.False(t, trusted.Enabled())
		assert.Equal(t, "", trusted.Header())
	}
}

func TestUnusableHeadersAreRefused(t *testing.T) {
	for _, header := range []string{"Forwarded", "forwarded", "X Forwarded For", "X-Forwarded-For:", "Ünïcode"} {
		_, err := NewTrustedProxies([]string{"10.0.0.2"}, header)
		assert.Errorf(t, err, "header %q", header)
	}
}

// ----------------------------------------------------------------- the default

func TestConfigAcceptsAListOrAString(t *testing.T) {
	withTrustedProxyConfig(t, []any{"10.0.0.0/8", "192.0.2.10"}, "x-forwarded-for")
	trusted, err := TrustedProxiesFromConfig()
	require.NoError(t, err)
	assert.True(t, trusted.Trusts(netip.MustParseAddr("192.0.2.10")))
	assert.Equal(t, ForwardedForHeader, trusted.Header())

	// What `trustedProxies: ${TRUSTED_PROXIES}` resolves to.
	withTrustedProxyConfig(t, "10.0.0.0/8, 192.0.2.10 2001:db8::/32,", RealIPHeader)
	trusted, err = TrustedProxiesFromConfig()
	require.NoError(t, err)
	assert.True(t, trusted.Trusts(netip.MustParseAddr("2001:db8::1")))
	assert.True(t, trusted.Trusts(netip.MustParseAddr("192.0.2.10")))

	// An unset placeholder resolves to "", which trusts nothing.
	withTrustedProxyConfig(t, "", ForwardedForHeader)
	trusted, err = TrustedProxiesFromConfig()
	require.NoError(t, err)
	assert.False(t, trusted.Enabled())
}

func TestConfigErrorsNameTheKey(t *testing.T) {
	withTrustedProxyConfig(t, []any{"10.0.0.0/8", 42}, ForwardedForHeader)
	_, err := TrustedProxiesFromConfig()
	require.Error(t, err)
	assert.Contains(t, err.Error(), ConfigTrustedProxies)

	withTrustedProxyConfig(t, []any{"${PROXY}"}, ForwardedForHeader)
	_, err = TrustedProxiesFromConfig()
	require.Error(t, err, "a placeholder inside a list is never resolved, so it must not pass")
	assert.Contains(t, err.Error(), ConfigTrustedProxies)

	withTrustedProxyConfig(t, map[string]any{"a": "10.0.0.0/8"}, ForwardedForHeader)
	_, err = TrustedProxiesFromConfig()
	require.Error(t, err)
	assert.Contains(t, err.Error(), ConfigTrustedProxies)

	withTrustedProxyConfig(t, []any{"10.0.0.0/8"}, "")
	_, err = TrustedProxiesFromConfig()
	require.Error(t, err)
	assert.Contains(t, err.Error(), ConfigClientIPHeader)
}

func TestLoadInstallsTheConfiguredPolicy(t *testing.T) {
	previous := SetDefaultTrustedProxies(nil)
	t.Cleanup(func() { SetDefaultTrustedProxies(previous) })

	withTrustedProxyConfig(t, []any{"10.0.0.2"}, ForwardedForHeader)
	require.NoError(t, LoadTrustedProxies())
	assert.True(t, DefaultTrustedProxies().Enabled())

	// A broken configuration is refused, and leaves the default it found.
	withTrustedProxyConfig(t, []any{"0.0.0.0/0"}, ForwardedForHeader)
	require.Error(t, LoadTrustedProxies())
	assert.True(t, DefaultTrustedProxies().Trusts(netip.MustParseAddr("10.0.0.2")))

	SetDefaultTrustedProxies(nil)
	assert.False(t, DefaultTrustedProxies().Enabled())
}

func TestTheDefaultTrustsNothingUntilInstalled(t *testing.T) {
	previous := SetDefaultTrustedProxies(nil)
	t.Cleanup(func() { SetDefaultTrustedProxies(previous) })

	assert.False(t, DefaultTrustedProxies().Enabled())

	installed := behindOneProxy()
	assert.False(t, SetDefaultTrustedProxies(installed).Enabled())
	assert.Same(t, installed, DefaultTrustedProxies())
}

func withTrustedProxyConfig(t *testing.T, proxies any, header string) {
	t.Helper()

	previousProxies, previousHeader := viper.Get(ConfigTrustedProxies), viper.Get(ConfigClientIPHeader)
	viper.Set(ConfigTrustedProxies, proxies)
	viper.Set(ConfigClientIPHeader, header)
	t.Cleanup(func() {
		viper.Set(ConfigTrustedProxies, previousProxies)
		viper.Set(ConfigClientIPHeader, previousHeader)
	})
}
