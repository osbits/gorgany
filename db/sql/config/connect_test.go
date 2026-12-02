package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The `connect` block says how patiently a datasource makes its first connection. These tests
// pin how it is read: what an absent block means, that retry_for: 0 is a value of its own, and
// that it is parsed as strictly as the rest of the datasource.

func connectOf(t *testing.T, connect any) Connect {
	t.Helper()
	cfg, err := Parse(map[string]any{"driver": "postgres_gorm", "host": "h", "db": "d", "connect": connect})
	require.NoError(t, err)
	return cfg.Connect
}

// TestAnAbsentConnectBlockRetriesForTheDefault: the next team gets the retry without having
// read about it.
func TestAnAbsentConnectBlockRetriesForTheDefault(t *testing.T) {
	cfg, err := Parse(map[string]any{"driver": "postgres_gorm", "host": "h", "db": "d"})
	require.NoError(t, err)

	assert.Equal(t, Connect{}, cfg.Connect)
	assert.Equal(t, 30*time.Second, cfg.Connect.Budget())
	assert.Equal(t, DefaultConnectRetryFor, connectOf(t, nil).Budget(), "a null block is an absent one")
	assert.Equal(t, DefaultConnectRetryFor, connectOf(t, map[string]any{}).Budget())
	assert.Equal(t, DefaultConnectRetryFor, (DataSource{}).Connect.Budget(), "and so is a config built by hand")
}

// TestRetryForZeroIsOneAttempt: zero is what an application writes to get v2.6's single
// attempt, so it cannot also be what an absent key parses to.
func TestRetryForZeroIsOneAttempt(t *testing.T) {
	for _, zero := range []any{0, "0", "0s", 0.0, int64(0)} {
		connect := connectOf(t, map[string]any{"retry_for": zero})
		assert.Equalf(t, NoConnectRetry, connect.RetryFor, "retry_for: %#v", zero)
		assert.Zerof(t, connect.Budget(), "retry_for: %#v", zero)
	}
	assert.Zero(t, Connect{RetryFor: -time.Hour}.Budget(), "any negative value built by hand is one attempt")
}

// TestConnectDurationsTakeAUnitOrSeconds: the other durations of a datasource are whole
// seconds, and a value that arrives from an environment variable is text either way.
func TestConnectDurationsTakeAUnitOrSeconds(t *testing.T) {
	for value, want := range map[any]time.Duration{
		"60s":    time.Minute,
		"1m30s":  90 * time.Second,
		"250ms":  250 * time.Millisecond,
		" 45s ":  45 * time.Second,
		90:       90 * time.Second,
		"90":     90 * time.Second,
		2.5:      2500 * time.Millisecond,
		"2.5":    2500 * time.Millisecond,
		int64(7): 7 * time.Second,
	} {
		connect := connectOf(t, map[string]any{"retry_for": value, "attempt_timeout": value})
		assert.Equalf(t, want, connect.RetryFor, "retry_for: %#v", value)
		assert.Equalf(t, want, connect.AttemptTimeout, "attempt_timeout: %#v", value)
		assert.Equalf(t, want, connect.Budget(), "retry_for: %#v", value)
	}
}

// TestAnEmptyConnectValueIsAnAbsentOne: it is what an unset ${VAR} placeholder becomes, and
// reading it as zero would switch the retry off for an operator who set nothing.
func TestAnEmptyConnectValueIsAnAbsentOne(t *testing.T) {
	connect := connectOf(t, map[string]any{"retry_for": "", "attempt_timeout": "  "})
	assert.Equal(t, Connect{}, connect)
	assert.Equal(t, DefaultConnectRetryFor, connect.Budget())
}

// TestKeysAreMatchedInAnyCase, as everywhere else in a datasource.
func TestConnectKeysAreMatchedInAnyCase(t *testing.T) {
	connect := connectOf(t, map[string]any{"Retry_For": "10s", "ATTEMPT_TIMEOUT": 2})
	assert.Equal(t, Connect{RetryFor: 10 * time.Second, AttemptTimeout: 2 * time.Second}, connect)
}

// TestAConnectBlockIsParsedStrictly: a value that is ignored here is a retry the operator
// believes they have.
func TestAConnectBlockIsParsedStrictly(t *testing.T) {
	for name, tc := range map[string]struct {
		connect any
		want    []string
	}{
		"not a map":          {"30s", []string{"'connect' must be a map"}},
		"a negative budget":  {map[string]any{"retry_for": "-5s"}, []string{"connect.retry_for", "must not be negative"}},
		"a negative timeout": {map[string]any{"attempt_timeout": -1}, []string{"connect.attempt_timeout", "must not be negative"}},
		"not a duration":     {map[string]any{"retry_for": "soon"}, []string{"connect.retry_for", "duration such as 30s"}},
		"a list":             {map[string]any{"retry_for": []any{1}}, []string{"connect.retry_for", "duration such as 30s"}},
		"a typo":             {map[string]any{"retry_fro": "30s"}, []string{"unknown key(s) 'retry_fro' under 'connect'", "did you mean 'retry_for'"}},
		"another vocabulary": {map[string]any{"timeout": "5s"}, []string{"did you mean 'attempt_timeout' instead of 'timeout'"}},
		"an unrelated key":   {map[string]any{"colour": "blue"}, []string{"unknown key(s) 'colour' under 'connect'", "recognised keys are attempt_timeout, retry_for"}},
		"a retry count":      {map[string]any{"retry": 5}, []string{"did you mean 'retry_for' instead of 'retry'"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(map[string]any{"driver": "postgres_gorm", "host": "h", "db": "d", "connect": tc.connect})
			require.Error(t, err)
			for _, want := range tc.want {
				assert.Contains(t, err.Error(), want)
			}
		})
	}
}

// TestRetryKeysWrittenBesideTheHostPointIntoTheBlock: the key lives under connect, and edit
// distance would not find it from the top level.
func TestRetryKeysWrittenBesideTheHostPointIntoTheBlock(t *testing.T) {
	for key, want := range map[string]string{
		"retry_for":       "connect.retry_for",
		"retry":           "connect.retry_for",
		"attempt_timeout": "connect.attempt_timeout",
	} {
		_, err := Parse(map[string]any{"driver": "postgres_gorm", "host": "h", "db": "d", key: "30s"})
		require.Error(t, err)
		assert.Containsf(t, err.Error(), "did you mean '"+want+"'", "%s", key)
	}
}

// TestValidateRefusesANegativeAttemptTimeout: a config built by hand never went through Parse.
func TestValidateRefusesANegativeAttemptTimeout(t *testing.T) {
	cfg := DataSource{Host: "h", Database: "d", Connect: Connect{AttemptTimeout: -time.Second}}
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connect.attempt_timeout")

	cfg.Connect = Connect{RetryFor: NoConnectRetry}
	assert.NoError(t, cfg.Validate(), "a negative retry_for is NoConnectRetry, not a mistake")
}
