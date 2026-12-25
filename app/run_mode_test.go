package app

import (
	"bytes"
	stdlog "log"
	"os"
	"testing"

	"github.com/osbits/gorgany/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAServerWithoutAModeKeepsItsErrorsToItself: a production server whose environment was set up
// without MODE showed every client its errors and stack traces.
func TestAServerWithoutAModeKeepsItsErrorsToItself(t *testing.T) {
	var out bytes.Buffer
	previous := stdlog.Writer()
	stdlog.SetOutput(&out)
	defer stdlog.SetOutput(previous)

	t.Setenv("MODE", "")
	assert.EqualValues(t, gorgany.Prod, GetRunMode(), "an empty value")
	require.NoError(t, os.Unsetenv("MODE"))
	assert.EqualValues(t, gorgany.Prod, GetRunMode(), "no value")
	tellOfProdByDefault()
	assert.Contains(t, out.String(), "INFO")
	assert.Contains(t, out.String(), "MODE=dev", "a developer is told how to see them")

	for _, mode := range []gorgany.RunMode{gorgany.Dev, gorgany.Prod} {
		out.Reset()
		t.Setenv("MODE", string(mode))
		tellOfProdByDefault()
		assert.Equal(t, mode, GetRunMode())
		assert.Empty(t, out.String())
	}
}
