// Package credential checks the password of a login.
package credential

import (
	"reflect"
	"sync"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/util"
	"golang.org/x/crypto/bcrypt"
)

// nobody is the hash an unknown user's password is compared with. It costs as much as one from
// util.HashWithSalt.
var nobody = sync.OnceValue(func() string {
	hash, err := util.HashWithSalt("nobody has this password")
	if err != nil {
		panic(err) // only for a text over bcrypt's length limit
	}
	return hash
})

// Match reports whether password is the password of user, who may be nil.
//
// The answer takes as long for a user who does not exist, or who has no password, as for one
// who does. Comparing nothing was answered at once, which told a caller which names exist.
func Match(user core.Authenticable, password string) bool {
	hash := ""
	if value := reflect.ValueOf(user); value.IsValid() && (value.Kind() != reflect.Pointer || !value.IsNil()) {
		hash = user.GetPassword()
	}
	if _, err := bcrypt.Cost([]byte(hash)); err != nil {
		util.CompareSaltedHash(nobody(), password)
		return false
	}
	return util.CompareSaltedHash(hash, password)
}
