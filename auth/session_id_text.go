package auth

import "strings"

// shortId is what a message says of a session identifier. The identifier itself is the value of the
// session cookie: with it, whoever reads the log is the user. The first characters are enough to find
// the row, and leave the other 56 of the framework's own identifiers unknown. A shorter one, from a
// factory of the application, is not shown at all.
func shortId(id string) string {
	const shown = 8
	if len(id) < 4*shown {
		return "(id not shown)"
	}
	return id[:shown] + "..."
}

// withoutId returns err with id shortened in its text. The ORM names the key of a row it did not
// find, and a driver may name one that is there already.
func withoutId(err error, id string) error {
	const (
		tooShortToTell = 8  // a "7" may be anything in the text
		shownByMySQL   = 64 // characters of a duplicate key; it leaves out the others
	)
	if err == nil || len(id) < tooShortToTell {
		return err
	}
	text := strings.ReplaceAll(err.Error(), id, shortId(id))
	if len(id) > shownByMySQL {
		text = strings.ReplaceAll(text, id[:shownByMySQL], shortId(id))
	}
	if text == err.Error() {
		return err
	}
	return &errorWithoutId{text: text, err: err}
}

type errorWithoutId struct {
	text string
	err  error
}

func (e *errorWithoutId) Error() string { return e.text }
func (e *errorWithoutId) Unwrap() error { return e.err }
