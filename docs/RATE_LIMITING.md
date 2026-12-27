# Rate limiting

Nothing in the framework rate-limited anything before v2.0. It shipped session auth, JWT
auth, OTP-capable user services and CSRF, and no way to stop a login or OTP endpoint
being brute-forced.

## Using it

Install it as a filter over the pattern you want to protect:

```go
routeProvider.AddMiddleware(
    http.NewMiddlewareConfigBuilder().
        WithPattern("/session/login").
        AsFilter().
        WithMiddleware(middleware.NewRateLimitMiddleware(middleware.PerMinute(5))).
        Build(),
)
```

`PerSecond(n)`, `PerMinute(n)` and `PerHour(n)` cover the common cases; `RateLimit{Burst,
Window}` is the general form.

The rate is a token bucket: `Burst` requests are allowed at once, and the bucket refills
at `Burst` per `Window`. So `PerMinute(10)` means a client may spend all ten immediately
after a quiet period and then gets one back every six seconds — which is usually what
"10 per minute" is meant to convey.

## What a client sees

Every response carries the client's budget:

```
X-RateLimit-Limit: 5
X-RateLimit-Remaining: 3
```

A rejected request gets `429` with the standard envelope (or plain text for a browser —
the same negotiation rule as every other framework error), plus:

```
Retry-After: 12
```

`Retry-After` is in whole seconds and is never `0`: rounding a 400ms wait down would tell
the client to retry immediately, straight back into the rejection.

## The bucket key

By default: **client IP plus route**. Exhausting the budget on the login endpoint leaves
the rest of the app usable.

Two details of the route half that matter:

- The method is part of the key, so `GET /widgets` and `POST /widgets` have separate
  budgets.
- The route is its pattern, so `/widgets/1` and `/widgets/2` share the bucket of
  `/widgets/{id}`, and `/en/login` and `/de/login` that of `/{lang}/login`. Keyed on the path,
  walking the values of a parameter would bypass the limit entirely.

A client with a public IPv6 address (`2000::/3`) is its network of 64 bits, not its address. A
connection to the internet usually comes with such a network at least, so one client has more
addresses than it could ever use up, and a bucket for each would be no limit.
`limiter.ClientIP(message)` returns the first address of the network, `2001:db8:1:2::` for
`2001:db8:1:2::50`; for the address itself, call `message.Request().IP()`. Other addresses, such as
`fd00::/8`, `::1` and those of a translator in `64:ff9b::/96`, are not grouped. Know the limits of
this:

- An office or a household whose devices are in one network shares its buckets, as it does behind
  one IPv4 address. So do the customers of a hosting provider that puts them into one network.
- Many connections come with more than one network: a `/56` has 256 of them, a `/48` has 65,536.
  Limit the attempts for each account as well, where guessing is worth it, such as on a login.
- If a translator in front of the server puts the IPv4 clients into a public prefix of your own
  (SIIT-DC, or NAT64 with its own prefix), they are all in one network and share the buckets. Set a
  `KeyFunc` that uses `message.Request().IP()` then, and adds the route if each is to have its own.

The requests in a batch of `BulkController` count for the client that sent the batch, each in the bucket of
its own route. The controller sends them to the application over HTTP, with the address of the client in the
header `X-Gorgany-Relayed-For`, which it signs with a key that only this process has. So `app.server.host`
should lead to the instance itself: another one cannot check the signature, and counts the request by the
address that it comes from. Do not log that header or return it in a response. Until a minute after the
`Timeout` of the batch, by default 90 seconds from its start, whoever has it can send requests in the name of
that address.

Requests that match no route share one bucket per client. A limiter registered as a filter sees
the path before later filters rewrite it, so register it after `CaseSensitiveMiddleware` and
`SupportEndSlashMiddleware`; before them, a path they would still correct lands in that shared
bucket.

To key on something else — a tenant, an API key, a username from the body — set
`KeyFunc`:

```go
limiter := middleware.NewRateLimitMiddleware(middleware.PerMinute(5))
limiter.KeyFunc = func(message core.HttpMessage) string {
    return limiter.ClientIP(message) + "|" + message.Request().Header().Get("X-Api-Key")
}
```

Keep the IP in the key unless you have a reason not to. Keying on a username alone lets
one attacker lock out every account by guessing against each in turn.

## Behind a proxy

The client IP comes from the framework's trusted-proxy policy, which every limiter shares
with `CsrfController` and `message.Request().IP()`. By default no proxy is trusted:
`X-Forwarded-For` and `X-Real-IP` are **ignored**, and the client is the connection's peer.
A client can send either header, so reading it from anyone lets a client choose its own
bucket, and choosing a new one for every request is the same as no limit at all.

Behind a reverse proxy, list the proxy and name the header it writes:

```yaml
http:
  security:
    trustedProxies: ["10.0.0.0/8"]      # CIDR ranges or single addresses
    clientIPHeader: X-Forwarded-For     # or X-Real-IP; required, never assumed
```

Forwarded headers are then read only on a connection from a listed proxy. `X-Forwarded-For`
is read **right to left**, across all of its lines, skipping every address that is itself a
listed proxy. The first address that is not a proxy is the client. The left-most entry is
not used: an appending proxy (nginx's `$proxy_add_x_forwarded_for`, AWS ALB) adds its own
entry after whatever the client sent, so the left-most entry is the client's choice. Ports
are dropped, and an entry that is not an address makes the limiter key on the proxy.
[DEPLOYMENT.md](DEPLOYMENT.md#behind-a-reverse-proxy) covers which addresses to list for
nginx, a load balancer and a CDN.

**Every proxy hop must be listed.** An unlisted hop is taken for the client, so behind a CDN
whose edge addresses are not listed, every client of one edge location shares one bucket.

A limiter that must depart from the policy sets its own:

```go
limiter.Proxies = http.MustTrustedProxies([]string{"10.0.0.2"}, http.ForwardedForHeader)
limiter.Proxies = &http.TrustedProxies{} // key on the peer, whatever the configuration says
```

For a request in a batch, the peer is that of the batch, in such a limiter too. `app.server.host` has to lead
to the application itself then. Such a limiter reads what a proxy in between adds to the header, and would
count all batches as one client. It also has to be impossible to get the header `X-Gorgany-Relayed-For` from
the application, because this limiter believes the forwarded headers of whoever has one.

`TrustForwardedFor` is **deprecated**. Before this change it keyed on the left-most
`X-Forwarded-For` entry from any peer, which let a client behind an appending proxy get a new
bucket on every request. Now it only asserts that a proxy is in front. With no proxy listed
the router refuses the limiter and the boot stops. With the proxies listed it changes
nothing, so remove it.

## Multiple instances

The default store, `MemoryRateLimitStore`, holds buckets in process memory. **Limits are
therefore per-instance**: an app behind three replicas allows three times the configured
rate.

That is a deliberate first move — there is no Redis dependency in this repo and adding one
for rate limiting is not worth it — but the seam is there for when it matters:

```go
type RateLimitStore interface {
    Allow(key string, rate RateLimit, now time.Time) (allowed bool, remaining int, retryAfter time.Duration)
}
```

`Allow` receives everything a shared backend needs to decide on its own. Set
`limiter.Store` to your implementation. It must be safe for concurrent use.

The in-memory store sweeps idle buckets periodically (`DefaultRateLimitSweepInterval`, 10
minutes). Without that the map is an unbounded, caller-controlled allocation — a slow
memory exhaustion reachable by anyone who can send requests from many addresses. A bucket
idle for two full windows has refilled completely, so discarding it is equivalent to
keeping it.

## Misconfiguration

`NewRateLimitMiddleware` panics on a `Burst` of 0 (which would reject every request) or a
`Window` of 0 (which would allow every one). Both are misconfigurations with no valid
reading, and boot is where a developer sees them.

A zero-value `RateLimitMiddleware{}` built by hand is refused too, rather than silently
allowing everything: a middleware installed to limit requests that limits nothing is worse
than no middleware at all. The router checks every limiter it registers (`CheckConfig`), so
this and `TrustForwardedFor` without a trusted proxy stop the boot. A limiter the router
never sees panics on its first request instead.
