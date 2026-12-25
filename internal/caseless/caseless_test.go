package caseless

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestSpellingsOfOnePath(t *testing.T) {
	for _, same := range [][2]string{
		{"/public/invoices/7.txt", "/public/INVOICES/7.TXT"},
		{"/public/invoices", "/public/invoice\u017f"}, // a long s
		{"/public/keys", "/public/\u212aeys"},         // the Kelvin sign
		{"/public/b\u00fcro", "/public/BU\u0308RO"},   // one letter, or a letter and its dots
	} {
		assert.True(t, Equal(same[0], same[1]), "%q", same)
		assert.True(t, HasPrefix(same[0]+"/x", same[1]), "%q", same)
		assert.True(t, HasPrefix(same[1]+strings.Repeat("/\u1f88", 500), same[0]), "%q", same)
		assert.False(t, Equal(same[1]+strings.Repeat("\u212a", 500), same[0]), "%q", same)
	}
	assert.False(t, Equal("/public/a", "/public/b"))
	assert.False(t, HasPrefix("/public", "/public/"))
	assert.True(t, HasPrefix("/anything", ""))
	assert.True(t, HasPrefix(strings.Repeat("\u212a", 1000), strings.Repeat("k", 1000)), "the most a character shrinks")
}

// TestALongPathIsNotFolded: a filter runs before anybody has signed in, and a megabyte of accents
// took a third of a second.
func TestALongPathIsNotFolded(t *testing.T) {
	path := "/" + strings.Repeat("\u0390", 1<<19)
	started := time.Now()
	for range 100 {
		HasPrefix(path, "/admin/")
		Equal(path, "/admin")
	}
	assert.Less(t, time.Since(started), 100*time.Millisecond)
}
