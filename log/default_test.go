package log

import (
	"bytes"
	stdlog "log"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

// captured returns what write logs, with the time left out.
func captured(t *testing.T, write func()) string {
	t.Helper()
	var out bytes.Buffer
	flags, prefix := stdlog.Flags(), stdlog.Prefix()
	stdlog.SetOutput(&out)
	stdlog.SetFlags(0)
	defer func() {
		stdlog.SetOutput(os.Stderr)
		stdlog.SetFlags(flags)
		stdlog.SetPrefix(prefix)
	}()
	write()
	return out.String()
}

// TestEveryLineHasItsOwnLevel: the level was the prefix of the logger all goroutines share, so under
// load an error was logged as INFO, and the other way round.
func TestEveryLineHasItsOwnLevel(t *testing.T) {
	out := captured(t, func() {
		var wait sync.WaitGroup
		for range 8 {
			wait.Go(func() {
				for range 500 {
					Log().Info("fine")
				}
			})
			wait.Go(func() {
				for range 500 {
					Log().Errorf("%s", "broken")
				}
			})
		}
		wait.Wait()
	})
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	assert.Len(t, lines, 8000)
	for _, line := range lines {
		if strings.HasPrefix(line, "INFO [log/default_test.go:") != strings.HasSuffix(line, " fine") ||
			strings.HasPrefix(line, "ERROR [log/default_test.go:") != strings.HasSuffix(line, " broken") {
			t.Fatalf("the level of another line: %q", line)
		}
	}
}

// TestAValueCannotStartALine: a user name with a line break wrote an entry of its own into the log.
func TestAValueCannotStartALine(t *testing.T) {
	forged := "bob\nERROR [auth/x.go:1] admin\r\x1b[2Kgone\u2028next\ttab é"
	out := captured(t, func() { Log().Infof("login of %s failed", forged) })
	assert.Regexp(t, `^INFO \[log/default_test\.go:\d+\] login of bob\n`+
		`\tERROR \[auth/x\.go:1\] admin\\r\\x1b\[2Kgone\\u2028next\ttab é failed\n$`, out)

	assert.Regexp(t, `^WARN \[log/default_test\.go:\d+\] one\n$`, captured(t, func() { Log().Warn("one\n") }))
}

// TestTheStandardLoggerIsLeftAlone: its prefix stayed that of the last line of the framework, so the
// application's own lines were labelled with it.
func TestTheStandardLoggerIsLeftAlone(t *testing.T) {
	out := captured(t, func() {
		stdlog.SetPrefix("app: ")
		logger := &DefaultLogger{}
		logger.SetPrefix("worker")
		logger.Error("broken")
		stdlog.Print("mine")
	})
	assert.Regexp(t, `^ERROR worker \[log/default_test\.go:\d+\] broken\napp: mine\n$`, out)
}

func TestPanicLogsWhereAndPanicsWithTheMessage(t *testing.T) {
	out := captured(t, func() {
		assert.PanicsWithValue(t, "no\nway", func() { Log().Panicf("no\n%s", "way") })
		assert.PanicsWithValue(t, "never", func() { Log().Panic("never") })
	})
	assert.Regexp(t, `^PANIC \[log/default_test\.go:\d+\] no\n\tway\nPANIC \[log/default_test\.go:\d+\] never\n$`, out)
}

type logsItself struct{}

func (logsItself) String() string {
	Log().Info("inner")
	return "outer"
}

// TestAValueMayLogWhileItIsWritten without waiting for the line it is a part of.
func TestAValueMayLogWhileItIsWritten(t *testing.T) {
	out := captured(t, func() { Log().Info(logsItself{}) })
	assert.Equal(t, 2, strings.Count(out, "\n"))
}

// TestColorsWorkAndEndWithTheirEntry: a value that hides the text after it hid the entries that
// followed, and an application's own colors are to be seen as such.
func TestColorsWorkAndEndWithTheirEntry(t *testing.T) {
	for given, want := range map[string]string{
		"\x1b[32mready\x1b[0m":       "\x1b[32mready\x1b[0m",
		"\x1b[1;31mred\x1b[m":        "\x1b[1;31mred\x1b[m",
		"bob\x1b[8m":                 "bob\x1b[8m\x1b[0m",
		"\x1b[32m\x1b[2Jgone":        "\x1b[32m\\x1b[2Jgone\x1b[0m",
		"\x1b]0;title\x07":           "\\x1b]0;title\\a",
		"one\r\ntwo\r\n":             "one\n\ttwo",
		"over\rwritten":              "over\\rwritten",
		"\u200fשלום\u200e \u202eabc": "\u200fשלום\u200e \\u202eabc",
	} {
		assert.Equal(t, want, oneEntry(given))
	}
}
