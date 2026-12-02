package config

import (
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `${VAR}` has one meaning for an unset variable: warn, or stop the boot. That is right for a
// setting an environment must provide and wrong for one whose absence is ordinary, which then
// either warned at every boot or was read with os.Getenv and left the config file. These tests
// pin `${VAR:-default}`, the way to say a variable is optional.

// TestADefaultedPlaceholderWithAnUnsetVariableTakesTheDefaultSilently is the point of it.
func TestADefaultedPlaceholderWithAnUnsetVariableTakesTheDefaultSilently(t *testing.T) {
	read := captureWarnings(t)

	loadYAML(t, `
preview:
  probe_host: ${DEFINITELY_NOT_SET_ANYWHERE:-}
retry:
  budget: ${DEFINITELY_NOT_SET_EITHER:-60s}
  url: ${DEFINITELY_NOT_SET_AT_ALL:-https://example.test:8443/a?b=c}
`)
	require.NoError(t, ResolveEnvPlaceholders())

	assert.Equal(t, "", viper.GetString("preview.probe_host"))
	assert.True(t, viper.IsSet("preview.probe_host"), "the key is present and empty")
	assert.Equal(t, "60s", viper.GetString("retry.budget"))
	assert.Equal(t, "https://example.test:8443/a?b=c", viper.GetString("retry.url"))
	assert.Empty(t, read(), "an optional variable that is not set is not worth a warning")
}

// TestADefaultedPlaceholderWithASetVariableTakesTheVariable.
func TestADefaultedPlaceholderWithASetVariableTakesTheVariable(t *testing.T) {
	t.Setenv("GORGANY_TEST_BUDGET", "5s")
	read := captureWarnings(t)

	loadYAML(t, `
retry:
  budget: ${GORGANY_TEST_BUDGET:-60s}
`)
	require.NoError(t, ResolveEnvPlaceholders())

	assert.Equal(t, "5s", viper.GetString("retry.budget"))
	assert.Empty(t, read())
}

// TestADefaultedPlaceholderWithAnEmptyVariableTakesTheDefault is the shell's `:-`: unset or
// empty. It is the one place an empty variable is not a value of its own (compare
// TestAnExplicitlyEmptyVariableIsARealValue), and it is what `VAR=` in a compose file or a
// CI variable left blank means to the person who wrote it.
func TestADefaultedPlaceholderWithAnEmptyVariableTakesTheDefault(t *testing.T) {
	t.Setenv("GORGANY_TEST_BUDGET", "")

	loadYAML(t, `
retry:
  budget: ${GORGANY_TEST_BUDGET:-60s}
`)
	require.NoError(t, ResolveEnvPlaceholders())

	assert.Equal(t, "60s", viper.GetString("retry.budget"))
}

// TestADefaultIsReadAsTheTypeItsReaderAsksFor: the default is text, as a variable's value is,
// and viper casts it.
func TestADefaultIsReadAsTheTypeItsReaderAsksFor(t *testing.T) {
	loadYAML(t, `
feature:
  enabled: ${DEFINITELY_NOT_SET_ANYWHERE:-true}
  workers: ${DEFINITELY_NOT_SET_EITHER:-4}
`)
	require.NoError(t, ResolveEnvPlaceholders())

	assert.True(t, viper.GetBool("feature.enabled"))
	assert.Equal(t, 4, viper.GetInt("feature.workers"))
}

// TestAPlainPlaceholderStillWarns: the strictness is the default, and the new form is the
// opt-out.
func TestAPlainPlaceholderStillWarns(t *testing.T) {
	read := captureWarnings(t)

	loadYAML(t, `
some:
  key: ${DEFINITELY_NOT_SET_ANYWHERE}
  other: ${DEFINITELY_NOT_SET_EITHER:-}
`)
	require.NoError(t, ResolveEnvPlaceholders())

	warnings := read()
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], "some.key")
}

// TestADefaultedPlaceholderLeavesSiblingsAlone: the substitution goes through the same merge
// as every other, so a datasource keeps its other keys.
func TestADefaultedPlaceholderLeavesSiblingsAlone(t *testing.T) {
	loadYAML(t, `
databases:
  default:
    driver: postgres_gorm
    host: ${DEFINITELY_NOT_SET_ANYWHERE:-localhost}
    port: 5432
`)
	require.NoError(t, ResolveEnvPlaceholders())

	assert.Equal(t, map[string]any{"driver": "postgres_gorm", "host": "localhost", "port": 5432},
		viper.GetStringMap("databases.default"))
}

// TestASecurityRelevantKeyRefusesADefault: a default for a signing key is a signing key in the
// repository, and one for the secure-cookie flag is a way to ship cookies without Secure
// wherever the variable was forgotten.
func TestASecurityRelevantKeyRefusesADefault(t *testing.T) {
	for _, key := range append(append([]string{}, SecurityRelevantKeys...), datasourceSecretKeys...) {
		t.Run(key, func(t *testing.T) {
			loadYAML(t, buildNestedYAML(key, "${DEFINITELY_NOT_SET_ANYWHERE:-anything}"))

			err := ResolveEnvPlaceholders()

			require.Error(t, err)
			assert.Contains(t, err.Error(), key)
			assert.Contains(t, err.Error(), "must not have a default")
			assert.Contains(t, err.Error(), "DEFINITELY_NOT_SET_ANYWHERE")
			assert.NotContains(t, err.Error(), "anything",
				"the default may be a secret, and the error may reach a log")
			assert.Equal(t, "${DEFINITELY_NOT_SET_ANYWHERE:-anything}", viper.GetString(key),
				"and it is not substituted, so a caller that ignored the error reads no usable default")
		})
	}
}

// TestASecurityRelevantKeyRefusesADefaultEvenWhenTheVariableIsSet: otherwise the mistake is
// found only in the environment that lacks the variable, which is production's first deploy.
func TestASecurityRelevantKeyRefusesADefaultEvenWhenTheVariableIsSet(t *testing.T) {
	t.Setenv("GORGANY_TEST_JWT_SECRET", "a-real-secret-of-reasonable-length")

	loadYAML(t, `
auth:
  jwt:
    secret: ${GORGANY_TEST_JWT_SECRET:-}
`)

	err := ResolveEnvPlaceholders()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "auth.jwt.secret")
}

// TestADefaultedAndAnUnsetSecurityKeyAreReportedTogether: one failed deploy, both findings.
func TestADefaultedAndAnUnsetSecurityKeyAreReportedTogether(t *testing.T) {
	loadYAML(t, `
auth:
  jwt:
    secret: ${DEFINITELY_NOT_SET_ANYWHERE}
  session:
    cookie:
      secure: ${DEFINITELY_NOT_SET_EITHER:-false}
`)

	err := ResolveEnvPlaceholders()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "auth.jwt.secret")
	assert.Contains(t, err.Error(), "auth.session.cookie.secure")
}

// TestADatabasePasswordMayHaveADefault: it is not among the keys that stop the boot when
// unset, for the reasons secretKeyPatterns gives, so it is not among those that refuse a
// default either. `${DB_PASSWORD:-postgres}` is how a development config stays runnable.
func TestADatabasePasswordMayHaveADefault(t *testing.T) {
	loadYAML(t, `
databases:
  default:
    password: ${DEFINITELY_NOT_SET_ANYWHERE:-postgres}
`)
	require.NoError(t, ResolveEnvPlaceholders())

	assert.Equal(t, "postgres", viper.GetString("databases.default.password"))
}
