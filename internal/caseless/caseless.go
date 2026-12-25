// Package caseless compares paths the way a file system that ignores case does.
package caseless

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// HasPrefix reports whether path starts with prefix, in any spelling that such a file system, the
// default on macOS and Windows, takes for the same.
func HasPrefix(path, prefix string) bool {
	prefix = fold(prefix)
	return strings.HasPrefix(fold(head(path, prefix)), prefix)
}

// Equal reports whether path and other are spellings of the same path.
func Equal(path, other string) bool {
	other = fold(other)
	return fold(head(path, other)) == other
}

// head cuts path down to what a comparison with folded can need. Folding is slow, and a client
// may send a path of a megabyte. No character loses more than three quarters of its bytes in
// folding, so what is left of a longer path is longer than folded too.
func head(path, folded string) string {
	limit := 4*len(folded) + 64
	if len(path) <= limit {
		return path
	}
	for limit > 0 && !utf8.RuneStart(path[limit]) {
		limit--
	}
	return path[:limit]
}

// fold returns the one form all spellings of a path share.
func fold(path string) string {
	for i := 0; i < len(path); i++ {
		if path[i] >= utf8.RuneSelf {
			return norm.NFD.String(cases.Fold().String(norm.NFD.String(path)))
		}
	}
	return strings.ToLower(path)
}
