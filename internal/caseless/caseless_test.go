package caseless

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFold(t *testing.T) {
	for _, same := range [][2]string{
		{"/public/invoices/7.txt", "/public/INVOICES/7.TXT"},
		{"/public/invoices", "/public/invoice\u017f"}, // a long s
		{"/public/keys", "/public/\u212aeys"},         // the Kelvin sign
		{"/public/b\u00fcro", "/public/BU\u0308RO"},   // one letter, or a letter and its dots
	} {
		assert.Equal(t, Fold(same[0]), Fold(same[1]), "%q", same)
	}
	assert.NotEqual(t, Fold("/public/a"), Fold("/public/b"))
}
