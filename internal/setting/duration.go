// Package setting reads configuration values that viper reads in a way nobody means.
package setting

import (
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"

	"github.com/osbits/gorgany/v2/log"
)

// Duration returns the duration configured under key: "30m" as Go writes it, or a number of
// seconds. It is zero for a key that is not set.
//
// viper.GetDuration takes a number without a unit for nanoseconds, so `activityTimeout: 1800`
// was over after two microseconds. A number of a thousand million or more is still taken for
// nanoseconds: that is one second written the old way, and thirty years written the new one.
func Duration(key string) time.Duration {
	switch value := viper.Get(key).(type) {
	case nil:
		return 0
	case time.Duration:
		return value
	case string:
		text := strings.TrimSpace(value)
		if text == "" {
			return 0
		}
		if number, err := strconv.ParseFloat(text, 64); err == nil {
			return fromNumber(number)
		}
		if duration, err := time.ParseDuration(text); err == nil {
			return duration
		}
	default:
		if number, err := strconv.ParseFloat(viper.GetString(key), 64); err == nil {
			return fromNumber(number)
		}
	}
	log.Log().Warnf("config: %s is neither a duration such as \"30m\" nor a number of seconds, and is ignored", key)
	return 0
}

func fromNumber(number float64) time.Duration {
	if number >= 1e9 || number <= -1e9 {
		return time.Duration(number)
	}
	return time.Duration(number * float64(time.Second))
}
