package app

import (
	"bytes"
	stdlog "log"
	"testing"

	"github.com/osbits/gorgany/v2"
	"github.com/stretchr/testify/assert"
)

// TestAServerSaysWhenNobodyChoseItsMode: a production server without MODE shows every client its
// errors and stack traces, and nothing pointed that out.
func TestAServerSaysWhenNobodyChoseItsMode(t *testing.T) {
	var out bytes.Buffer
	previous := stdlog.Writer()
	stdlog.SetOutput(&out)
	defer stdlog.SetOutput(previous)

	t.Setenv("MODE", "")
	warnOfDevByDefault()
	assert.Equal(t, gorgany.Dev, GetRunMode(), "the default stays")
	assert.Contains(t, out.String(), "WARN")
	assert.Contains(t, out.String(), "MODE=prod")

	for _, mode := range []gorgany.RunMode{gorgany.Dev, "prod"} {
		out.Reset()
		t.Setenv("MODE", string(mode))
		warnOfDevByDefault()
		assert.Equal(t, mode, GetRunMode())
		assert.Empty(t, out.String())
	}
}
