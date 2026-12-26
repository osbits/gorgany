package http

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbits/gorgany/v2/model"
)

// TestARequestCannotNameAFileOutsideThePublicFolder: a model.File in the target of a request takes its
// name and path from it, and reading, measuring or deleting it then reached any file of the process. JSON
// fills every such field, and a query or a form those in a list and one that is embedded itself.
func TestARequestCannotNameAFileOutsideThePublicFolder(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll(model.PublicStorage+"/avatars", 0o755))
	require.NoError(t, os.WriteFile("resource/secret.txt", []byte("secret"), 0o600))
	require.NoError(t, os.WriteFile(model.PublicStorage+"/avatars/a.txt", []byte("public"), 0o600))

	type profile struct {
		Avatar model.File   `json:"avatar"`
		Photos []model.File `json:"photos" scheme:"photos"`
	}
	fromJSON := func(t *testing.T, body string) *profile {
		req, err := http.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		target := &profile{}
		require.NoError(t, (&JsonParser{message: &jsonMockHttpMessage{req: req}}).Parse(target))
		return target
	}

	fromForm := func(t *testing.T, fields map[string]string, target any) {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for name, value := range fields {
			require.NoError(t, form.WriteField(name, value))
		}
		require.NoError(t, form.Close())
		req, err := http.NewRequest(http.MethodPost, "/", &body)
		require.NoError(t, err)
		req.Header.Set("Content-Type", form.FormDataContentType())
		require.NoError(t, (&MultipartParser{message: &mockHttpMessage{req: req}}).Parse(target))
	}

	for source, bind := range map[string]func(t *testing.T, name, path string) *model.File{
		"a field in JSON": func(t *testing.T, name, path string) *model.File {
			return &fromJSON(t, `{"avatar":{"name":"`+name+`","path":"`+path+`"}}`).Avatar
		},
		"a list in JSON": func(t *testing.T, name, path string) *model.File {
			return &fromJSON(t, `{"photos":[{"name":"`+name+`","path":"`+path+`"}]}`).Photos[0]
		},
		"a list in the query": func(t *testing.T, name, path string) *model.File {
			values := url.Values{"photos[0][name]": {name}, "photos[0][path]": {path}}
			req, err := http.NewRequest(http.MethodGet, "/?"+values.Encode(), nil)
			require.NoError(t, err)
			target := &profile{}
			require.NoError(t, (&QueryParser{message: &queryMockHttpMessage{req: req}}).Parse(target))
			require.Len(t, target.Photos, 1)
			return &target.Photos[0]
		},
		"a list in a form": func(t *testing.T, name, path string) *model.File {
			target := &profile{}
			fromForm(t, map[string]string{"photos[0][name]": name, "photos[0][path]": path}, target)
			require.Len(t, target.Photos, 1)
			return &target.Photos[0]
		},
		"an embedded file in a form": func(t *testing.T, name, path string) *model.File {
			target := &struct{ model.File }{}
			fromForm(t, map[string]string{"name": name, "path": path}, target)
			return &target.File
		},
	} {
		t.Run(source, func(t *testing.T) {
			file := bind(t, "a.txt", "avatars")
			var content bytes.Buffer
			_, err := file.Read(&content)
			require.NoError(t, err, "a file in the public folder can be named, as before")
			assert.Equal(t, "public", content.String())

			file = bind(t, "secret.txt", "..")
			require.Equal(t, "..", file.GetPath(), "the request sets the path, or this test is about nothing")
			content.Reset()
			_, err = file.Read(&content)
			assert.Error(t, err)
			assert.Empty(t, content.String())
			_, err = file.GetSize()
			assert.Error(t, err)
			assert.Error(t, file.Delete())
			assert.FileExists(t, "resource/secret.txt")
		})
	}
}
