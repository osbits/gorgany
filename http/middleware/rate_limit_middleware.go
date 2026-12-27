package middleware

import (
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/osbits/gorgany/v2/app/core"
	grghttp "github.com/osbits/gorgany/v2/http"
	"github.com/osbits/gorgany/v2/service/dto"
)

// RateLimitStore is the seam a distributed backend plugs into.
//
// The framework ships one implementation, MemoryRateLimitStore, which is the right
// first move: there is no Redis dependency in this repo and adding one for this is not
// worth it. But a token bucket in process memory is per-instance, so an app behind three
// replicas gets three times the configured rate — which is why the store is an interface
// rather than a struct field, and why Allow carries everything a shared backend needs to
// make the decision on its own.
//
// An implementation must be safe for concurrent use.
type RateLimitStore interface {
	// Allow reports whether one token is available for key under the given rate, and
	// consumes it if so. retryAfter is how long the caller should wait before the next
	// attempt, and is only meaningful when allowed is false.
	Allow(key string, rate RateLimit, now time.Time) (allowed bool, remaining int, retryAfter time.Duration)
}

// RateLimit is a token-bucket rate: Burst tokens, refilled at Burst per Window.
//
// Burst is both the bucket size and the refill amount, which is what makes the rate
// readable as "10 requests per minute" while still letting a client spend all ten at
// once after a quiet period.
type RateLimit struct {
	// Burst is the maximum number of requests in a window. Must be positive.
	Burst int
	// Window is the period over which Burst requests are allowed. Must be positive.
	Window time.Duration
}

// Validate rejects a rate that would let everything through or nothing at all.
func (r RateLimit) Validate() error {
	if r.Burst <= 0 {
		return fmt.Errorf("rate limit: Burst must be positive, got %d", r.Burst)
	}
	if r.Window <= 0 {
		return fmt.Errorf("rate limit: Window must be positive, got %s", r.Window)
	}
	return nil
}

// PerMinute is a rate of n requests per minute.
func PerMinute(n int) RateLimit {
	return RateLimit{Burst: n, Window: time.Minute}
}

// PerSecond is a rate of n requests per second.
func PerSecond(n int) RateLimit {
	return RateLimit{Burst: n, Window: time.Second}
}

// PerHour is a rate of n requests per hour.
func PerHour(n int) RateLimit {
	return RateLimit{Burst: n, Window: time.Hour}
}

// RateLimitMiddleware limits how often one client may call the routes it covers.
//
// Nothing in the framework rate-limited anything before v2.0: it shipped session auth,
// JWT auth, OTP-capable user services and CSRF, and no way to stop a login or OTP
// endpoint being brute-forced. This is the missing piece, not a complete answer — see
// RateLimitStore on what a multi-instance deployment needs.
//
// Use it as a filter over a pattern, the same way as any other middleware:
//
//	http.NewMiddlewareConfigBuilder().
//	    WithPattern("/session/login").
//	    AsFilter().
//	    WithMiddleware(middleware.NewRateLimitMiddleware(middleware.PerMinute(5))).
//	    Build()
//
// The key is IP plus route by default, so a client exhausting its budget on the login
// endpoint can still use the rest of the app. Set KeyFunc to key on something else — a
// username from the body, an API key header, a tenant id.
type RateLimitMiddleware struct {
	// Rate is the limit applied to each key.
	Rate RateLimit

	// Store holds the buckets. Nil means a MemoryRateLimitStore created on first use.
	Store RateLimitStore

	// KeyFunc derives the bucket key from the request. Nil means IP plus route.
	KeyFunc func(core.HttpMessage) string

	// Proxies decides which peers may report the client's address, and in which header. Nil
	// means the framework's policy, grghttp.DefaultTrustedProxies: http.security.trustedProxies
	// and http.security.clientIPHeader, which RouteProvider installs at boot. With no proxy
	// listed there, the client is the connection's peer and forwarded headers are ignored.
	//
	// Set it only for a limiter that must depart from that policy. &grghttp.TrustedProxies{}
	// keys on the peer whatever the configuration says. For a request in a batch of
	// BulkController that is the peer of the batch.
	Proxies *grghttp.TrustedProxies

	// Deprecated: list the proxies in http.security.trustedProxies instead. The policy applies
	// to every limiter, so this switches nothing on.
	//
	// It used to key on the left-most X-Forwarded-For entry, or X-Real-IP, from any peer.
	// Behind a proxy that appends to X-Forwarded-For (nginx's $proxy_add_x_forwarded_for,
	// AWS ALB) the left-most entry is the one the client sent, so a client that changed it
	// on every request got a new bucket every time and was never limited.
	//
	// What it still does is refuse to run without a policy. Set while no proxy is trusted,
	// CheckConfig fails, so the router stops the boot, and Handle panics. Keying on the peer
	// instead would quietly put every client behind the proxy into one bucket.
	TrustForwardedFor bool

	once          sync.Once
	resolvedStore RateLimitStore
}

// NewRateLimitMiddleware creates a rate limiter at the given rate.
//
// It panics on an invalid rate. A Burst of 0 would reject every request and a Window of
// 0 would allow every one; both are misconfigurations with no valid reading, and boot is
// where a developer sees them.
func NewRateLimitMiddleware(rate RateLimit) *RateLimitMiddleware {
	if err := rate.Validate(); err != nil {
		panic(err)
	}
	return &RateLimitMiddleware{Rate: rate}
}

var (
	_ core.IMiddleware            = (*RateLimitMiddleware)(nil)
	_ core.IMiddlewareConfigCheck = (*RateLimitMiddleware)(nil)
)

// CheckConfig reports a rate or a proxy setting the limiter cannot serve with. The router calls
// it when the limiter is registered, so the mistake stops the boot.
func (thiz *RateLimitMiddleware) CheckConfig() error {
	if err := thiz.Rate.Validate(); err != nil {
		return err
	}

	if thiz.TrustForwardedFor && !thiz.proxies().Enabled() {
		return fmt.Errorf("rate limit: TrustForwardedFor (CsrfController.TrustRateLimitForwardedFor) "+
			"is set, but no proxy is trusted. List your proxies in %s and name the header they "+
			"write in %s (docs/DEPLOYMENT.md, \"Behind a reverse proxy\"), then remove the flag",
			grghttp.ConfigTrustedProxies, grghttp.ConfigClientIPHeader)
	}

	return nil
}

// Rate-limit response headers, as the de-facto convention has them.
const (
	RateLimitLimitHeader     = "X-RateLimit-Limit"
	RateLimitRemainingHeader = "X-RateLimit-Remaining"
	RateLimitResetHeader     = "X-RateLimit-Reset"
	RetryAfterHeader         = "Retry-After"
)

// TooManyRequestsHttpStatus is the status a rejected request gets.
var TooManyRequestsHttpStatus = core.HttpStatus{Status: http.StatusTooManyRequests, Code: "TOO_MANY_REQUESTS"}

func (thiz *RateLimitMiddleware) Handle(next func(core.HttpMessage)) func(core.HttpMessage) {
	return func(message core.HttpMessage) {
		rate := thiz.Rate
		if err := thiz.CheckConfig(); err != nil {
			// A zero-value middleware constructed by hand rather than through
			// NewRateLimitMiddleware, or a trust setting with no policy behind it, on a
			// limiter the router never saw. Refusing every request would be worse than
			// saying so, and letting every request through silently would defeat the
			// point of installing it.
			panic(err)
		}

		key := thiz.key(message)
		allowed, remaining, retryAfter := thiz.store().Allow(key, rate, time.Now())

		thiz.setHeaders(message, rate, remaining, retryAfter)

		if !allowed {
			thiz.reject(message, retryAfter)
			return
		}

		next(message)
	}
}

// store returns the configured store, defaulting to an in-memory one.
func (thiz *RateLimitMiddleware) store() RateLimitStore {
	thiz.once.Do(func() {
		if thiz.Store != nil {
			thiz.resolvedStore = thiz.Store
			return
		}
		thiz.resolvedStore = NewMemoryRateLimitStore()
	})
	return thiz.resolvedStore
}

// key derives the bucket key for this request.
func (thiz *RateLimitMiddleware) key(message core.HttpMessage) string {
	if thiz.KeyFunc != nil {
		return thiz.KeyFunc(message)
	}

	return thiz.ClientIP(message) + "\x00" + routeKey(message)
}

// ClientIP resolves the address to key on, under Proxies (see grghttp.TrustedProxies). The
// port is never part of it: keyed on the port, every connection would get its own bucket,
// which is the same as no limit at all.
//
// A client with a public IPv6 address is keyed on its network, 2001:db8:1:2:: for 2001:db8:1:2::50.
// A connection to the internet usually comes with a network of 64 bits at least, and whoever has it
// can send each request from another of its addresses. message.Request().IP() has the address itself.
//
// Exported because a custom KeyFunc almost always wants it — keying on a username alone
// lets one attacker lock out every account by guessing against each in turn.
func (thiz *RateLimitMiddleware) ClientIP(message core.HttpMessage) string {
	req := message.Request()
	if req == nil {
		return "unknown"
	}

	if ip := thiz.proxies().ClientIP(req.RawRequest()); ip != "" {
		return networkOf(ip)
	}
	return "unknown"
}

// publicIPv6 is the part of the IPv6 addresses that the internet uses (RFC 4291, IANA).
var publicIPv6 = netip.MustParsePrefix("2000::/3")

// networkOf returns the first address of the /64 that ip is in, for a public IPv6 address. Any other is
// returned as it is. Outside of the public ones a /64 is not one client: a private network has many in
// it, all of link-local is one, and a translator (64:ff9b::/96, 64:ff9b:1::/48) puts all of IPv4 into one.
func networkOf(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil || !publicIPv6.Contains(addr.WithZone("")) {
		return ip
	}
	return netip.PrefixFrom(addr, 64).Masked().Addr().String()
}

// proxies is the trusted-proxy policy in effect for this limiter.
func (thiz *RateLimitMiddleware) proxies() *grghttp.TrustedProxies {
	if thiz.Proxies != nil {
		return thiz.Proxies
	}
	return grghttp.DefaultTrustedProxies()
}

// routeKey identifies the route, so exhausting the budget on one endpoint does not lock
// a client out of the whole app.
//
// It is the method and the chi route pattern, /{lang}/login rather than /en/login. Keyed on
// the path, every value of a parameter had a bucket of its own, so a client that changed a
// parameter the handler does not check was never limited.
//
// A path that matches no route shares one bucket per client. It is not keyed on the path,
// because a filter that runs after this one may still rewrite it, to lower case for one, and
// each spelling would then be a new bucket for the same route.
//
// Outside a chi router there is no pattern, and the path is used with its numeric and
// UUID-shaped segments collapsed.
func routeKey(message core.HttpMessage) string {
	req := message.Request()
	if req == nil {
		return "unknown"
	}

	raw := req.RawRequest()
	if raw == nil || raw.URL == nil {
		return "unknown"
	}

	if route := chi.RouteContext(raw.Context()); route != nil {
		if pattern := routePattern(route, raw); pattern != "" {
			return raw.Method + " " + pattern
		}
		return "unmatched"
	}

	segments := strings.Split(raw.URL.Path, "/")
	for i, segment := range segments {
		if looksLikeAnIdentifier(segment) {
			segments[i] = "*"
		}
	}

	return raw.Method + " " + strings.Join(segments, "/")
}

// routePattern is the pattern of the route a request matches, or "" when it matches none.
//
// A middleware attached to a route runs after routing and finds the pattern in the context. A
// filter runs before it, so the router is asked which route it would choose.
func routePattern(route *chi.Context, raw *http.Request) string {
	if pattern := route.RoutePattern(); pattern != "" {
		return pattern
	}
	if route.Routes == nil {
		return ""
	}

	// The path chi itself routes on.
	path := raw.URL.RawPath
	if path == "" {
		path = raw.URL.Path
	}
	if path == "" {
		path = "/"
	}
	return route.Routes.Find(chi.NewRouteContext(), raw.Method, path)
}

// looksLikeAnIdentifier reports whether a path segment is probably a parameter value
// rather than a fixed part of the route.
func looksLikeAnIdentifier(segment string) bool {
	if segment == "" {
		return false
	}

	if _, err := strconv.Atoi(segment); err == nil {
		return true
	}

	// A UUID, or anything else long and hex-with-dashes.
	if len(segment) >= 32 {
		for _, r := range segment {
			isHex := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
			if !isHex && r != '-' {
				return false
			}
		}
		return true
	}

	return false
}

// setHeaders publishes the client's budget, so a well-behaved client can back off before
// being rejected.
func (thiz *RateLimitMiddleware) setHeaders(message core.HttpMessage, rate RateLimit, remaining int, retryAfter time.Duration) {
	response := message.Response()
	if response == nil {
		return
	}

	header := response.Header()
	if header == nil {
		return
	}

	header.Set(RateLimitLimitHeader, strconv.Itoa(rate.Burst))
	header.Set(RateLimitRemainingHeader, strconv.Itoa(remaining))
	if retryAfter > 0 {
		header.Set(RateLimitResetHeader, strconv.Itoa(int(secondsCeil(retryAfter))))
	}
}

func (thiz *RateLimitMiddleware) reject(message core.HttpMessage, retryAfter time.Duration) {
	seconds := secondsCeil(retryAfter)

	if response := message.Response(); response != nil {
		if header := response.Header(); header != nil {
			header.Set(RetryAfterHeader, strconv.FormatInt(seconds, 10))
		}
	}

	reason := fmt.Sprintf("Too many requests. Retry in %d second(s).", seconds)

	if grghttp.WantsJSON(message) {
		message.Response().JSON(
			dto.ReturnObject(nil, TooManyRequestsHttpStatus, reason),
			TooManyRequestsHttpStatus.Status)
		return
	}

	message.Response().Text(reason, TooManyRequestsHttpStatus.Status)
}

// secondsCeil rounds a duration up to whole seconds, with a floor of 1.
//
// Retry-After is expressed in seconds, so rounding *down* a 400ms wait would produce
// "retry in 0 seconds" — an instruction to retry immediately, into the same rejection.
func secondsCeil(d time.Duration) int64 {
	if d <= 0 {
		return 1
	}
	seconds := int64(d / time.Second)
	if d%time.Second != 0 {
		seconds++
	}
	if seconds < 1 {
		return 1
	}
	return seconds
}
