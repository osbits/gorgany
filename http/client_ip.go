package http

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/osbits/gorgany/v2/internal/relay"
	"github.com/spf13/viper"
)

const (
	// ConfigTrustedProxies lists the reverse proxies allowed to report a request's client
	// address: CIDR ranges (10.0.0.0/8) or single addresses (192.0.2.10), as a YAML list or as
	// one string separated by commas or spaces, which is what a ${VAR} placeholder resolves
	// to. Empty, the default, trusts no proxy.
	ConfigTrustedProxies = "http.security.trustedProxies"

	// ConfigClientIPHeader names the header those proxies report the client address in:
	// X-Forwarded-For, X-Real-IP, or another single-address header a CDN sets, such as
	// CF-Connecting-IP. Required whenever ConfigTrustedProxies lists a proxy.
	ConfigClientIPHeader = "http.security.clientIPHeader"

	// ForwardedForHeader is the list header: each proxy appends the address it received the
	// request from.
	ForwardedForHeader = "X-Forwarded-For"

	// RealIPHeader is the usual single-address header: the proxy replaces it with the
	// address it received the request from.
	RealIPHeader = "X-Real-IP"
)

// TrustedProxies decides which address a request came from.
//
// The one address a server can rely on is the connection's peer, RemoteAddr. Behind a reverse
// proxy the peer is the proxy, and the client's address arrives in a header the proxy writes.
// A client can send the same header, and nothing on the wire tells the two apart. So a header
// is read only when the peer is a proxy listed here, and only the part such a proxy wrote:
//
//   - X-Forwarded-For is read right to left, across every line of it, past each address that
//     is itself a trusted proxy. The first address that is not one is the client. Everything
//     to its left was already in the header when the request reached the first trusted proxy,
//     so the client chose it.
//   - Any other header must carry exactly one address, because the proxy is expected to
//     replace whatever the client sent rather than add to it.
//
// A port is dropped, since keyed on it every connection would be a new client. An entry that
// is not an address makes the whole header untrustworthy, and the answer is the peer.
//
// A request that BulkController sent to the application came from the client of the batch, not from
// the server. The controller signs where the batch came from, so nobody else can say so this way.
//
// The zero value, and nil, trust no proxy: the answer is the peer.
type TrustedProxies struct {
	prefixes []netip.Prefix
	header   string
}

// NewTrustedProxies trusts the given proxies, CIDR ranges or single addresses, to report the
// client in header.
//
// header is required when any proxy is listed. It is never defaulted: a proxy that sets only
// X-Real-IP passes the client's own X-Forwarded-For through untouched, so assuming the wrong
// one hands the choice of address back to the client.
func NewTrustedProxies(proxies []string, header string) (*TrustedProxies, error) {
	prefixes, err := parseTrustedProxies(proxies)
	if err != nil {
		return nil, err
	}

	name, err := parseClientIPHeader(header, len(prefixes) > 0)
	if err != nil {
		return nil, err
	}

	return &TrustedProxies{prefixes: prefixes, header: name}, nil
}

// MustTrustedProxies is NewTrustedProxies for a policy written in code, which panics on a
// mistake instead of returning it.
func MustTrustedProxies(proxies []string, header string) *TrustedProxies {
	trusted, err := NewTrustedProxies(proxies, header)
	if err != nil {
		panic(err)
	}
	return trusted
}

// TrustedProxiesFromConfig builds the policy ConfigTrustedProxies and ConfigClientIPHeader
// describe.
func TrustedProxiesFromConfig() (*TrustedProxies, error) {
	entries, err := configuredProxies(viper.Get(ConfigTrustedProxies))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigTrustedProxies, err)
	}

	prefixes, err := parseTrustedProxies(entries)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigTrustedProxies, err)
	}

	name, err := parseClientIPHeader(viper.GetString(ConfigClientIPHeader), len(prefixes) > 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigClientIPHeader, err)
	}

	return &TrustedProxies{prefixes: prefixes, header: name}, nil
}

// Enabled reports whether any proxy is trusted.
func (thiz *TrustedProxies) Enabled() bool {
	return thiz != nil && len(thiz.prefixes) > 0
}

// Header is the canonical name of the header the proxies report the client in, or "" when
// no proxy is trusted.
func (thiz *TrustedProxies) Header() string {
	if !thiz.Enabled() {
		return ""
	}
	return thiz.header
}

// Trusts reports whether addr is a trusted proxy.
func (thiz *TrustedProxies) Trusts(addr netip.Addr) bool {
	if thiz == nil {
		return false
	}

	addr = addr.Unmap().WithZone("")
	for _, prefix := range thiz.prefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// ClientIP is the address the request came from, in canonical form.
//
// When RemoteAddr is not an IP address at all (a Unix socket, a test double), no header of a
// proxy is read and the answer is RemoteAddr's host part, or RemoteAddr itself.
func (thiz *TrustedProxies) ClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}

	peer, ok := parseAddr(r.RemoteAddr)
	if batch, relayed := relay.From(r.Header); relayed {
		if thiz == DefaultTrustedProxies() {
			return batch.Client.String()
		}
		// Another policy may trust less than the default one, which found that client. It reads
		// the request as if it had come from where the batch did.
		peer, ok = batch.Peer, true
	}
	if !ok {
		if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
			return host
		}
		return r.RemoteAddr
	}

	if !thiz.Trusts(peer) {
		return peer.String()
	}

	if thiz.header == ForwardedForHeader {
		return thiz.fromForwardedFor(r.Header, peer).String()
	}
	return fromSingleAddressHeader(r.Header.Values(thiz.header), peer).String()
}

// fromForwardedFor walks X-Forwarded-For from the right.
//
// Every line counts, last line last. A proxy may add a line of its own instead of extending the
// existing one, and header.Get returns only the first line, which is the client's whenever the
// client sent one.
func (thiz *TrustedProxies) fromForwardedFor(header http.Header, peer netip.Addr) netip.Addr {
	lines := header.Values(ForwardedForHeader)

	// A request from a trusted proxy that names nobody came from the proxy itself, a health
	// check for instance. So did one whose every entry is a trusted proxy, and then the
	// left-most is the one that sent it.
	client := peer

	for i := len(lines) - 1; i >= 0; i-- {
		rest := lines[i]
		for {
			entry := rest
			comma := strings.LastIndexByte(rest, ',')
			if comma >= 0 {
				entry, rest = rest[comma+1:], rest[:comma]
			}

			addr, ok := parseAddr(entry)
			if !ok {
				return peer
			}
			if !thiz.Trusts(addr) {
				return addr
			}
			client = addr

			if comma < 0 {
				break
			}
		}
	}

	return client
}

// fromSingleAddressHeader reads a header the proxy replaces rather than appends to.
//
// Anything but exactly one line, holding exactly one address, means the proxy did not replace
// it: none, and it said nothing; two, and it added its own line beside the client's.
func fromSingleAddressHeader(lines []string, peer netip.Addr) netip.Addr {
	if len(lines) != 1 {
		return peer
	}

	addr, ok := parseAddr(lines[0])
	if !ok {
		return peer
	}
	return addr
}

// parseAddr reads one address in any of the forms a proxy or RemoteAddr writes it:
// 203.0.113.7, 203.0.113.7:50112, 2001:db8::7, [2001:db8::7] or [2001:db8::7]:50112. The port
// and any zone are dropped, and an IPv4-mapped address is read as IPv4, so one client has one
// spelling.
func parseAddr(raw string) (netip.Addr, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return netip.Addr{}, false
	}

	addr, err := netip.ParseAddr(raw)
	if err != nil {
		host, _, splitErr := net.SplitHostPort(raw)
		switch {
		case splitErr == nil:
		case strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]"):
			host = raw[1 : len(raw)-1]
		default:
			return netip.Addr{}, false
		}

		if addr, err = netip.ParseAddr(host); err != nil {
			return netip.Addr{}, false
		}
	}

	return addr.Unmap().WithZone(""), true
}

// parseTrustedProxies reads CIDR ranges and single addresses into prefixes. Empty entries are
// skipped, so a trailing comma is harmless.
func parseTrustedProxies(entries []string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix

	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}

		var prefix netip.Prefix
		if strings.Contains(entry, "/") {
			parsed, err := netip.ParsePrefix(entry)
			if err != nil {
				return nil, fmt.Errorf("trusted proxy %q is not a CIDR range: %w", entry, err)
			}
			prefix = parsed
		} else {
			addr, err := netip.ParseAddr(entry)
			if err != nil {
				return nil, fmt.Errorf("trusted proxy %q is not an IP address: %w", entry, err)
			}
			addr = addr.WithZone("")
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}

		// Addresses are compared unmapped, so an IPv4-mapped range has to be too.
		if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
		prefix = prefix.Masked()

		// Every address a trusted proxy means every entry in X-Forwarded-For is walked past,
		// and the left-most, which the client wrote, is the answer. That is the defect this
		// type exists to remove, so it is refused rather than honoured.
		if prefix.Bits() == 0 {
			return nil, fmt.Errorf("trusted proxy %q covers every address, which would let any "+
				"client name its own; list the proxies' own addresses or ranges", entry)
		}

		prefixes = append(prefixes, prefix)
	}

	return prefixes, nil
}

// parseClientIPHeader validates and canonicalises the header name.
func parseClientIPHeader(header string, required bool) (string, error) {
	header = strings.TrimSpace(header)
	if header == "" {
		if required {
			return "", fmt.Errorf("no client IP header is named: set it to the header your "+
				"proxy writes, %s or %s. It is not defaulted, because a proxy that sets only "+
				"%s passes the client's own %s through", ForwardedForHeader, RealIPHeader,
				RealIPHeader, ForwardedForHeader)
		}
		return "", nil
	}

	for _, r := range header {
		if r > unicode.MaxASCII || !(r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return "", fmt.Errorf("client IP header %q is not a header name", header)
		}
	}

	name := http.CanonicalHeaderKey(header)
	if name == "Forwarded" {
		return "", fmt.Errorf("the RFC 7239 Forwarded header is not supported; use %s or a "+
			"single-address header such as %s", ForwardedForHeader, RealIPHeader)
	}
	return name, nil
}

// configuredProxies accepts a YAML list, or one string separated by commas or whitespace: a
// ${VAR} placeholder resolves only as a whole string, never inside a list.
func configuredProxies(raw any) ([]string, error) {
	switch value := raw.(type) {
	case nil:
		return nil, nil
	case string:
		return strings.FieldsFunc(value, func(r rune) bool {
			return r == ',' || unicode.IsSpace(r)
		}), nil
	case []string:
		return value, nil
	case []any:
		entries := make([]string, 0, len(value))
		for _, item := range value {
			entry, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("entry %v is a %T, not a string", item, item)
			}
			entries = append(entries, entry)
		}
		return entries, nil
	default:
		return nil, fmt.Errorf("must be a list of CIDR ranges or addresses, not a %T", raw)
	}
}

// noTrustedProxies is what DefaultTrustedProxies answers before a policy is installed.
var noTrustedProxies = &TrustedProxies{}

var defaultTrustedProxies atomic.Pointer[TrustedProxies]

// DefaultTrustedProxies is the policy the framework resolves client addresses with:
// HTTPRequestScope.IP, and every RateLimitMiddleware whose Proxies is nil, CsrfController's
// included. It is the policy installed last, by LoadTrustedProxies (RouteProvider.Boot calls
// it) or SetDefaultTrustedProxies, and until then one that trusts no proxy.
func DefaultTrustedProxies() *TrustedProxies {
	if installed := defaultTrustedProxies.Load(); installed != nil {
		return installed
	}
	return noTrustedProxies
}

// SetDefaultTrustedProxies installs a policy and returns the one it replaces. Nil installs one
// that trusts no proxy.
//
// For tests, and for code that serves the framework's messages without RouteProvider.
// RouteProvider.Boot installs the configured policy and replaces whatever was set before it.
func SetDefaultTrustedProxies(trusted *TrustedProxies) *TrustedProxies {
	if trusted == nil {
		trusted = noTrustedProxies
	}
	if previous := defaultTrustedProxies.Swap(trusted); previous != nil {
		return previous
	}
	return noTrustedProxies
}

// LoadTrustedProxies installs the configured policy, TrustedProxiesFromConfig, as the
// default. On an error the default is left as it was.
func LoadTrustedProxies() error {
	trusted, err := TrustedProxiesFromConfig()
	if err != nil {
		return err
	}
	SetDefaultTrustedProxies(trusted)
	return nil
}
