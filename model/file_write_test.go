package model

import (
	"os"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestFileWriteClosesTheFile, and does not leave it to the garbage collector.
func TestFileWriteClosesTheFile(t *testing.T) {
	open := func() int {
		entries, err := os.ReadDir("/dev/fd")
		if err != nil {
			t.Skip("no /dev/fd here")
		}
		return len(entries)
	}
	t.Chdir(t.TempDir())
	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	before := open()
	for range 20 {
		file := &File{}
		file.SetName("a.txt")
		written, err := file.Write("uploads", strings.NewReader("text"))
		require.NoError(t, err)
		require.EqualValues(t, 4, written)
	}
	require.Less(t, open(), before+10)
}
