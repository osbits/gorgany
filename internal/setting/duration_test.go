package setting

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDuration(t *testing.T) {
	t.Cleanup(viper.Reset)
	viper.SetConfigType("yaml")
	require.NoError(t, viper.ReadConfig(strings.NewReader(`
t:
  seconds: 1800
  quoted: "1800"
  fraction: 1.5
  unit: 30m
  spaced: " 45s "
  nanoseconds: 60000000000
  none: -1
  empty: ""
  word: soon
  list: [1]
`)))
	viper.Set("t.typed", time.Minute)

	for key, want := range map[string]time.Duration{
		"seconds": 30 * time.Minute, "quoted": 30 * time.Minute, "fraction": 1500 * time.Millisecond,
		"unit": 30 * time.Minute, "spaced": 45 * time.Second, "nanoseconds": time.Minute,
		"none": -time.Second, "typed": time.Minute, "empty": 0, "word": 0, "list": 0, "unset": 0,
	} {
		assert.Equal(t, want, Duration("t."+key), key)
	}
}

// TestSeconds: a session that should never end is configured with a very large number.
func TestSeconds(t *testing.T) {
	t.Cleanup(viper.Reset)
	for value, want := range map[any]time.Duration{
		3600: time.Hour, "3600": time.Hour, "1h": time.Hour,
		3153600000: 876000 * time.Hour, 99999999999999: math.MaxInt64, "": 0,
	} {
		viper.Set("t.value", value)
		assert.Equal(t, want, Seconds("t.value"), "%v", value)
	}
}
