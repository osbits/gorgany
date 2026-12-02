package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The defaults of the `connect` block.
const (
	// DefaultConnectRetryFor is how long a datasource keeps trying to make its first
	// connection when its config does not say. It covers the gaps a healthy deployment has at
	// start: a container whose network is attached a few seconds after the process starts, a
	// database or a proxy sidecar that starts beside the application, a DNS name that is not
	// published yet.
	DefaultConnectRetryFor = 30 * time.Second

	// NoConnectRetry, as Connect.RetryFor, makes one attempt and no more, which is what every
	// version before v2.7.0 did on Postgres and MySQL. It is what `retry_for: 0` parses to,
	// because the zero value of the field has to mean "not configured".
	NoConnectRetry time.Duration = -1
)

// Connect is the `connect` block of a datasource: how patiently its constructor makes the
// first connection.
//
// Until v2.7.0 Postgres and MySQL tried once. A server that could not be reached at that
// instant failed the constructor, and the provider panics on that, so a rollout failed on a
// network gap of a few seconds while the database was healthy. Failing fast on a database
// that is down is right; the budget below is what tells the two apart.
//
// It applies where the constructor connects, so not under lazy_connect, which connects on the
// first query. Only errors that can pass are retried: a refused, reset or timed-out
// connection, a name that does not resolve, and the errors by which a server says it is
// starting, busy or failing over. A wrong password, a database that does not exist and a
// certificate that does not verify fail on the first attempt, as they always have.
type Connect struct {
	// RetryFor is the whole budget: no attempt starts once this long has passed since the
	// first. Zero means DefaultConnectRetryFor, and any negative value, NoConnectRetry by
	// name, means one attempt.
	RetryFor time.Duration

	// AttemptTimeout bounds one attempt. Zero leaves it to the engine: five seconds on
	// Postgres and MySQL while retrying and no bound at all with NoConnectRetry, as before,
	// and thirty seconds on SQL Server, as before. A negative value is refused.
	AttemptTimeout time.Duration
}

// Budget is how long the constructor keeps trying, zero when it tries once.
func (c Connect) Budget() time.Duration {
	switch {
	case c.RetryFor < 0:
		return 0
	case c.RetryFor == 0:
		return DefaultConnectRetryFor
	default:
		return c.RetryFor
	}
}

// knownConnectKeys are the `connect` keys, lowercased — see knownKeys for why.
var knownConnectKeys = map[string]bool{
	"retry_for": true, "attempt_timeout": true,
}

// connectKeyAliases are what someone writes instead of ours — see keyAliases.
var connectKeyAliases = map[string]string{
	"retry":         "retry_for",
	"retry_budget":  "retry_for",
	"budget":        "retry_for",
	"retry_timeout": "retry_for",
	"timeout":       "attempt_timeout",
	"dial_timeout":  "attempt_timeout",
}

// parseConnect decodes the optional `connect` block, as strictly as parseAuth decodes `auth`.
func parseConnect(raw map[string]any) (Connect, error) {
	var connect Connect

	connectRaw, ok := raw["connect"]
	if !ok || connectRaw == nil {
		return connect, nil
	}

	connectInput, ok := toStringMap(connectRaw)
	if !ok {
		return connect, fmt.Errorf("datasource config: key 'connect' must be a map, got %T", connectRaw)
	}
	fields := foldKeys(connectInput)

	if unknown := unknownKeys(connectInput, knownConnectKeys); len(unknown) > 0 {
		parts := []string{fmt.Sprintf("datasource config: unknown key(s) %s under 'connect'",
			strings.Join(quoteAll(unknown), ", "))}
		for _, key := range unknown {
			if nearest, found := nearestKey(key, knownConnectKeys, connectKeyAliases); found {
				parts = append(parts, fmt.Sprintf("did you mean '%s' instead of '%s'?", nearest, key))
			}
		}
		parts = append(parts, "recognised keys are "+strings.Join(sortedKeysOf(knownConnectKeys), ", "))
		return connect, errors.New(strings.Join(parts, " — "))
	}

	retryFor, set, err := optDurationUnder(fields, "connect", "retry_for")
	if err != nil {
		return connect, err
	}
	switch {
	case !set:
	case retryFor == 0:
		connect.RetryFor = NoConnectRetry
	default:
		connect.RetryFor = retryFor
	}

	if connect.AttemptTimeout, _, err = optDurationUnder(fields, "connect", "attempt_timeout"); err != nil {
		return connect, err
	}

	return connect, nil
}

// optDurationUnder reads raw[key] as a duration that is not negative, and reports whether it
// was there at all, since zero is a value of its own for retry_for.
//
// It takes a Go duration ("30s", "1m30s") or a number of seconds, as a number or as the text
// an environment variable holds. The other durations in a datasource are whole seconds, so a
// bare number here means seconds too, never nanoseconds as it would to time.ParseDuration's
// callers. An empty string is an absent key: it is what an unset ${VAR} placeholder becomes.
func optDurationUnder(raw map[string]any, parent, key string) (time.Duration, bool, error) {
	v, ok := raw[key]
	if !ok || v == nil {
		return 0, false, nil
	}

	var duration time.Duration
	switch value := v.(type) {
	case time.Duration:
		duration = value
	case string:
		text := strings.TrimSpace(value)
		if text == "" {
			return 0, false, nil
		}
		if seconds, err := strconv.ParseFloat(text, 64); err == nil {
			duration = time.Duration(seconds * float64(time.Second))
			break
		}
		parsed, err := time.ParseDuration(text)
		if err != nil {
			return 0, false, fmt.Errorf("datasource config: key '%s' must be a duration such as 30s, "+
				"or a number of seconds, got %q", qualify(parent, key), value)
		}
		duration = parsed
	case int:
		duration = time.Duration(value) * time.Second
	case int32:
		duration = time.Duration(value) * time.Second
	case int64:
		duration = time.Duration(value) * time.Second
	case uint:
		duration = time.Duration(value) * time.Second
	case uint64:
		duration = time.Duration(value) * time.Second
	case float64:
		duration = time.Duration(value * float64(time.Second))
	default:
		return 0, false, fmt.Errorf("datasource config: key '%s' must be a duration such as 30s, "+
			"or a number of seconds, got %T (%v)", qualify(parent, key), v, v)
	}

	if duration < 0 {
		return 0, false, fmt.Errorf("datasource config: key '%s' must not be negative, got %v", qualify(parent, key), v)
	}
	return duration, true, nil
}
