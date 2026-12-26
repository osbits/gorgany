package validator

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbits/gorgany/v2/model"
)

// TestMaxSizeDoesNotMeasureAFileOutsideThePublicFolder: whether the rule passed said how large any file of
// the server was, as a request can set the path.
func TestMaxSizeDoesNotMeasureAFileOutsideThePublicFolder(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll(model.PublicStorage+"/avatars", 0o755))
	require.NoError(t, os.WriteFile("resource/secret.txt", []byte("secret"), 0o600))
	require.NoError(t, os.WriteFile(model.PublicStorage+"/avatars/a.txt", []byte("public"), 0o600))

	type profile struct {
		Avatar model.File `json:"avatar" validate:"maxSize=100"`
	}
	validate := func(path, name string) error {
		target := &profile{}
		target.Avatar.Path, target.Avatar.Name = path, name
		return New().ValidateStruct(target)
	}
	assert.NoError(t, validate("avatars", "a.txt"))
	assert.Error(t, validate("..", "secret.txt"))
}
