package log

import (
	"fmt"
	"log"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// DefaultLogger writes through the standard library's logger, one entry per call. A line break in
// what it is given continues the entry on an indented line, and any other control character is
// written as an escape sequence, so a value from a request cannot pass for an entry of its own. The
// codes that color text work, and end with the entry.
type DefaultLogger struct {
	prefix string
}

func (thiz *DefaultLogger) SetPrefix(prefix string) {
	thiz.prefix = prefix
}

func (thiz *DefaultLogger) Info(v ...any) {
	write(thiz.buildPrefix("INFO"), fmt.Sprint(v...))
}

func (thiz *DefaultLogger) Infof(format string, v ...any) {
	write(thiz.buildPrefix("INFO"), fmt.Sprintf(format, v...))
}

func (thiz *DefaultLogger) Warn(v ...any) {
	write(thiz.buildPrefix("WARN"), fmt.Sprint(v...))
}

func (thiz *DefaultLogger) Warnf(format string, v ...any) {
	write(thiz.buildPrefix("WARN"), fmt.Sprintf(format, v...))
}

func (thiz *DefaultLogger) Error(v ...any) {
	write(thiz.buildPrefix("ERROR"), fmt.Sprint(v...))
}

func (thiz *DefaultLogger) Errorf(format string, v ...any) {
	write(thiz.buildPrefix("ERROR"), fmt.Sprintf(format, v...))
}

func (thiz *DefaultLogger) Panic(v ...any) {
	message := fmt.Sprint(v...)
	write(thiz.buildPrefix("PANIC"), message)
	panic(message)
}

func (thiz *DefaultLogger) Panicf(format string, v ...any) {
	message := fmt.Sprintf(format, v...)
	write(thiz.buildPrefix("PANIC"), message)
	panic(message)
}

func (thiz *DefaultLogger) Engine() any {
	return log.Default()
}

// buildPrefix must be called by the method the application calls: it names the caller of that.
func (thiz *DefaultLogger) buildPrefix(level string) string {
	prefix := level + " "
	if thiz.prefix != "" {
		prefix = prefix + thiz.prefix + " "
	}

	_, file, line, _ := runtime.Caller(2)
	if file == "" {
		return prefix
	}
	splitFileName := strings.Split(file, "/")
	splitFileNameSize := len(splitFileName)

	if splitFileNameSize < 2 {
		return prefix
	}

	pkgFileName := splitFileName[splitFileNameSize-2] + "/" + splitFileName[splitFileNameSize-1]

	prefix = prefix + "[" + pkgFileName + ":" + fmt.Sprint(line) + "] "
	return prefix
}

// writing holds the prefix of the standard logger, which every goroutine shares, for one entry.
var writing sync.Mutex

// write writes one entry. The standard logger gets back the prefix the application gave it. It is
// that logger that writes, and not one beside it, because only it knows when its writer is free.
func write(prefix, message string) {
	message = oneEntry(message)

	writing.Lock()
	defer writing.Unlock()

	previous := log.Prefix()
	log.SetPrefix(prefix)
	defer log.SetPrefix(previous)

	log.Print(message)
}

// color is the terminal code that sets the color and style of the text after it.
var color = regexp.MustCompile(`^\x1b\[[0-9;]{0,32}m`)

const endOfColor = "\x1b[0m"

// oneEntry returns message as the text of a single entry.
func oneEntry(message string) string {
	message = strings.TrimRight(message, "\r\n")

	plain := true
	for _, r := range message {
		if r == utf8.RuneError || r == '\n' || isUnsafe(r) {
			plain = false
			break
		}
	}
	if plain {
		return message
	}

	var entry strings.Builder
	entry.Grow(len(message) + 16)
	colored := false
	for rest := message; rest != ""; {
		r, size := utf8.DecodeRuneInString(rest)
		switch {
		case r == utf8.RuneError && size == 1:
			// Not UTF-8. A terminal may read such a byte as a control character.
			fmt.Fprintf(&entry, `\x%02x`, rest[0])
		case strings.HasPrefix(rest, "\r\n"):
			size = 2
			entry.WriteString("\n\t")
		case r == '\n':
			entry.WriteString("\n\t")
		case r == '\x1b' && color.MatchString(rest):
			code := color.FindString(rest)
			size = len(code)
			entry.WriteString(code)
			colored = code != endOfColor && code != "\x1b[m"
		case isUnsafe(r):
			quoted := fmt.Sprintf("%+q", r)
			entry.WriteString(quoted[1 : len(quoted)-1])
		default:
			entry.WriteString(rest[:size])
		}
		rest = rest[size:]
	}
	if colored {
		entry.WriteString(endOfColor)
	}
	return entry.String()
}

// isUnsafe reports whether a terminal or a log viewer does something with r other than show it:
// move, erase, start a line or turn the direction of the text. The marks that right-to-left text is
// written with, which turn nothing, are not among them.
func isUnsafe(r rune) bool {
	switch r {
	case '\n', '\t', '\u200e', '\u200f', '\u061c':
		return false
	case '\u2028', '\u2029':
		return true
	}
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
}
