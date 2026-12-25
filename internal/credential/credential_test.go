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
		fastest := time.Hour
		for range 3 {
			started := time.Now()
			assert.False(t, Match(who, "wrong"))
			fastest = min(fastest, time.Since(started))
		}
		return fastest
	}
	known := elapsed(&user{password: hash})
	for name, who := range map[string]core.Authenticable{
		"unknown":            nil,
		"unknown, typed":     (*user)(nil),
		"without a password": &user{},
	} {
		// Answered at once before: some hundred nanoseconds against tens of milliseconds.
		assert.Greater(t, elapsed(who), known/3, name)
	}
	assert.False(t, Match(nil, "nobody"))

	// An application may hash at a higher cost than HashWithSalt.
	slow, err := bcrypt.GenerateFromPassword([]byte("right"), bcrypt.DefaultCost+2)
	require.NoError(t, err)
	assert.Greater(t, elapsed(&user{password: string(slow)}), 2*known)
	assert.Greater(t, elapsed(nil), 2*known)
}
