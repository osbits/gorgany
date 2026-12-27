package credential

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/util"
)

type user struct {
	core.Authenticable
	password string
}

func (u *user) GetPassword() string { return u.password }

func TestMatch(t *testing.T) {
	hash, err := util.HashWithSalt("right")
	require.NoError(t, err)
	assert.True(t, Match(&user{password: hash}, "right"))

	elapsed := func(who core.Authenticable) time.Duration {
		started := time.Now()
		assert.False(t, Match(who, "wrong"))
		return time.Since(started)
	}
	// takes reports whether who takes more than so many times as long as a known user. Other work on
	// the machine makes a run slower and never faster, so the fastest of each count, and there are
	// more runs if two do not show it.
	known := time.Hour
	takes := func(who core.Authenticable, times float64) bool {
		fastest := time.Hour
		for run := range 12 {
			known = min(known, elapsed(&user{password: hash}))
			fastest = min(fastest, elapsed(who))
			if run > 0 && float64(fastest) > times*float64(known) {
				return true
			}
		}
		return false
	}
	for name, who := range map[string]core.Authenticable{
		"unknown":            nil,
		"unknown, typed":     (*user)(nil),
		"without a password": &user{},
	} {
		// Answered at once before: some hundred nanoseconds against tens of milliseconds.
		assert.True(t, takes(who, 1.0/3), name)
	}
	assert.False(t, Match(nil, "nobody"))

	// An application may hash at a higher cost than HashWithSalt.
	slow, err := bcrypt.GenerateFromPassword([]byte("right"), bcrypt.DefaultCost+2)
	require.NoError(t, err)
	assert.True(t, takes(&user{password: string(slow)}, 2))
	assert.True(t, takes(nil, 2))
}
