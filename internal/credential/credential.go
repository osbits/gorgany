// Package credential checks the password of a login.
package credential

import (
	"reflect"
	"sync/atomic"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/util"
	"golang.org/x/crypto/bcrypt"
)

// highestCost is the highest bcrypt cost a password has been checked at so far.
var highestCost atomic.Int64

// Match reports whether password is the password of user, who may be nil.
//
// The answer takes as long for a user who does not exist, or who has no password, as for one
// who does. Comparing nothing was answered at once, which told a caller which names exist.
//
// How long that is depends on the cost the application hashes with, which is known once the
// first user has tried to sign in. Until then it is the cost of util.HashWithSalt.
func Match(user core.Authenticable, password string) bool {
	hash := ""
	if value := reflect.ValueOf(user); value.IsValid() && (value.Kind() != reflect.Pointer || !value.IsNil()) {
		hash = user.GetPassword()
	}

	cost, err := bcrypt.Cost([]byte(hash))
	if err != nil {
		// Making a hash is the same work as comparing with one.
		_, _ = bcrypt.GenerateFromPassword([]byte("nobody"), max(int(highestCost.Load()), bcrypt.DefaultCost))
		return false
	}
	for seen := highestCost.Load(); int64(cost) > seen && !highestCost.CompareAndSwap(seen, int64(cost)); {
		seen = highestCost.Load()
	}
	return util.CompareSaltedHash(hash, password)
}
