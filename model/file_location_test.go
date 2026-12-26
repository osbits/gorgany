package model

import (
	"bytes"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// inStorageBesideASecret changes into an application's directory that has a file outside
// resource/public, resource/secret.txt, and returns a function that fails the test unless that file
// is as it was and nothing else has been created outside of resource/public and resource/temp.
func inStorageBesideASecret(t *testing.T) func() {
	t.Helper()
	parent := t.TempDir()
	app := filepath.Join(parent, "app")
	require.NoError(t, os.MkdirAll(filepath.Join(app, PublicStorage), 0o755))
	t.Chdir(app)
	require.NoError(t, os.WriteFile("resource/secret.txt", []byte("secret"), 0o600))

	return func() {
		t.Helper()
		var outside []string
		require.NoError(t, filepath.WalkDir(parent, func(name string, entry os.DirEntry, err error) error {
			require.NoError(t, err)
			relative, err := filepath.Rel(app, name)
			require.NoError(t, err)
			if relative = filepath.ToSlash(relative); relative == PublicStorage || relative == TempStorage {
				return filepath.SkipDir
			}
			if !entry.IsDir() || !strings.HasPrefix(PublicStorage, relative) && relative != "." && relative != ".." {
				outside = append(outside, relative)
			}
			return nil
		}))
		assert.Equal(t, []string{"resource/secret.txt"}, outside)
		content, err := os.ReadFile("resource/secret.txt")
		require.NoError(t, err)
		assert.Equal(t, "secret", string(content))
	}
}

// TestAFileIsNotWrittenOutsideThePublicFolder: the path went into the name of the file as it came, so one
// with ../ in it, from a request for example, created folders and files anywhere the process may write.
func TestAFileIsNotWrittenOutsideThePublicFolder(t *testing.T) {
	for _, target := range []struct{ path, name string }{
		{"..", "a.txt"},
		{"../private", "a.txt"},
		{"../../..", "a.txt"},
		{"avatars/../../private", "a.txt"},
		{"/../private", "a.txt"},
		{"../public-other", "a.txt"},
		{"avatars", "../../a.txt"},
		{"avatars", "../../secret.txt"},
		{"avatars", ".."},
	} {
		t.Run(target.path+" "+target.name, func(t *testing.T) {
			unchanged := inStorageBesideASecret(t)

			file := &File{}
			file.SetName(target.name)
			_, err := file.Write(target.path, strings.NewReader("text"))
			assert.Error(t, err)
			assert.Empty(t, file.GetPath(), "a file that was not written has no place")

			upload, err := NewMultipartFile("a.txt", strings.NewReader("text"))
			require.NoError(t, err)
			defer upload.Close()
			if target.name != "a.txt" {
				upload.SetName(target.name)
			}
			_, err = upload.Write(target.path, nil)
			assert.Error(t, err)
			assert.Empty(t, upload.GetPath())

			unchanged()
		})
	}
}

// TestNoFolderIsCreatedOutsideThePublicFolder, not even when the name leads back into it.
func TestNoFolderIsCreatedOutsideThePublicFolder(t *testing.T) {
	unchanged := inStorageBesideASecret(t)
	file := &File{}
	file.SetName("../public/a.txt")
	_, err := file.Write("../private", strings.NewReader("text"))
	require.NoError(t, err)
	assert.FileExists(t, PublicStorage+"/a.txt")

	upload, err := NewMultipartFile("a.txt", strings.NewReader("text"))
	require.NoError(t, err)
	defer upload.Close()
	upload.SetName("../public/b.txt")
	_, err = upload.Write("../private", nil)
	require.NoError(t, err)
	unchanged()
}

// TestARefusedPathLeavesTheStoredFile: Write removes the file from its old place first, which must not
// happen for a path that it then refuses.
func TestARefusedPathLeavesTheStoredFile(t *testing.T) {
	inStorageBesideASecret(t)
	upload, err := NewMultipartFile("a.txt", strings.NewReader("text"))
	require.NoError(t, err)
	defer upload.Close()
	_, err = upload.Write("avatars", nil)
	require.NoError(t, err)

	_, err = upload.Write("../private", nil)
	require.Error(t, err)
	assert.Equal(t, "avatars", upload.GetPath())
	assert.True(t, upload.IsExists())
}

// TestAFileOutsideThePublicFolderIsNotReached by a File whose place came from a column or, as the names
// are bound, from the body of a request.
func TestAFileOutsideThePublicFolderIsNotReached(t *testing.T) {
	for _, place := range []struct{ path, name string }{
		{"..", "secret.txt"},
		{"/..", "secret.txt"},
		{"avatars/../..", "secret.txt"},
		{"avatars", "../../secret.txt"},
		{"../../resource", "secret.txt"},
	} {
		t.Run(place.path+" "+place.name, func(t *testing.T) {
			unchanged := inStorageBesideASecret(t)
			file := &File{}
			file.Path, file.Name = place.path, place.name

			assert.Empty(t, file.FullPath())
			assert.Empty(t, file.PublicPath())
			assert.False(t, file.IsExists())

			var content bytes.Buffer
			_, err := file.Read(&content)
			assert.Error(t, err)
			assert.Empty(t, content.String())

			_, err = file.GetSize()
			assert.Error(t, err)
			_, err = (&file.AbstractFile).GetSize()
			assert.Error(t, err)
			assert.Empty(t, file.AbstractFile.FullPath())

			_, err = file.Writer()
			assert.Error(t, err)
			assert.Error(t, file.Delete())

			_, err = file.Write("avatars", strings.NewReader("text"))
			if strings.Contains(place.name, "/") {
				assert.Error(t, err)
			}

			body, err := json.Marshal(File{MultipartFile{AbstractFile: AbstractFile{Name: place.name, Path: place.path}}})
			require.NoError(t, err)
			assert.Equal(t, "null", string(body))

			unchanged()
		})
	}

	t.Run("a column", func(t *testing.T) {
		unchanged := inStorageBesideASecret(t)
		file := &File{}
		require.NoError(t, file.Scan("../secret.txt"))
		assert.Error(t, file.Delete())
		unchanged()
	})

	t.Run("an upload that moves away from there", func(t *testing.T) {
		unchanged := inStorageBesideASecret(t)
		upload, err := NewMultipartFile("a.txt", strings.NewReader("text"))
		require.NoError(t, err)
		defer upload.Close()
		upload.Path = ".."
		upload.SetName("secret.txt")
		_, err = upload.Read(&bytes.Buffer{})
		assert.Error(t, err, "its temp copy is not what this place names")
		_, err = upload.Write("avatars", nil)
		assert.Error(t, err)
		unchanged()
	})
}

// TestThePathsOfAnApplicationKeepWorking, however they are written, as long as they end up inside.
func TestThePathsOfAnApplicationKeepWorking(t *testing.T) {
	for given, stored := range map[string]string{
		"avatars":              "avatars",
		"/avatars":             "avatars",
		"avatars/":             "avatars",
		"./avatars":            "avatars",
		"storage/2026/12":      "storage/2026/12",
		"avatars/../documents": "documents",
		"a..b/...":             "a..b/...",
	} {
		t.Run(given, func(t *testing.T) {
			inIsolatedStorage(t)
			upload, err := NewMultipartFile("a.txt", strings.NewReader("text"))
			require.NoError(t, err)
			defer upload.Close()
			_, err = upload.Write(given, nil)
			require.NoError(t, err)

			assert.Equal(t, path.Join(PublicStorage, stored, upload.GetName()), upload.FullPath())
			assert.Equal(t, path.Join("/public", stored, upload.GetName()), upload.PublicPath())
			assert.FileExists(t, filepath.Join(PublicStorage, filepath.FromSlash(stored), upload.GetName()))

			file := &File{}
			file.SetName("b.txt")
			_, err = file.Write(given, strings.NewReader("text"))
			require.NoError(t, err)
			column, err := file.Value()
			require.NoError(t, err)

			read := &File{}
			require.NoError(t, read.Scan(column))
			var content bytes.Buffer
			_, err = read.Read(&content)
			require.NoError(t, err)
			assert.Equal(t, "text", content.String())
			require.NoError(t, read.Delete())
			assert.False(t, file.IsExists())
		})
	}
}

// TestAFolderThatIsALinkKeepsWorking: a deployment may link resource/public, or a folder in it, to a disk
// of its own. Only the operator can make that link, and a path from outside cannot lead through it to
// another place.
func TestAFolderThatIsALinkKeepsWorking(t *testing.T) {
	for link, onDisk := range map[string]string{
		PublicStorage:              "storage/avatars",
		PublicStorage + "/storage": "avatars",
	} {
		t.Run(link, func(t *testing.T) {
			inIsolatedStorage(t)
			disk := t.TempDir()
			require.NoError(t, os.MkdirAll(path.Dir(link), 0o755))
			if err := os.Symlink(disk, link); err != nil {
				t.Skipf("no symbolic links here: %v", err)
			}

			upload, err := NewMultipartFile("a.txt", strings.NewReader("text"))
			require.NoError(t, err)
			defer upload.Close()
			_, err = upload.Write("storage/avatars", nil)
			require.NoError(t, err)
			assert.FileExists(t, filepath.Join(disk, onDisk, upload.GetName()))
			assert.True(t, upload.IsExists())
			require.NoError(t, upload.Delete())

			upload.Path = "storage/../.."
			assert.Empty(t, upload.FullPath())
		})
	}
}

// TestAnUploadHasANameThatCannotBeGuessed: it was the time and a number below 10000, and everybody who
// knows the name of a public file can fetch it.
func TestAnUploadHasANameThatCannotBeGuessed(t *testing.T) {
	inIsolatedStorage(t)
	names := map[string]bool{}
	for range 50 {
		upload, err := NewMultipartFile("My photo.png", bytes.NewReader(pngBytes(600)))
		require.NoError(t, err)
		require.NoError(t, upload.Close())
		assert.Regexp(t, regexp.MustCompile(`^[A-Z2-7]{26,}-My-photo\.png$`), upload.GetName())
		names[upload.GetName()] = true
	}
	assert.Len(t, names, 50)
}

// TestWriterWrites: it opened the file for reading, so every write to it failed.
func TestWriterWrites(t *testing.T) {
	inIsolatedStorage(t)
	file := &File{}
	file.SetName("a.txt")
	_, err := file.Writer()
	require.Error(t, err, "a file without a path has no place yet")

	_, err = file.Write("notes", strings.NewReader("the first text"))
	require.NoError(t, err)

	writer, err := file.Writer()
	require.NoError(t, err)
	_, err = writer.Write([]byte("second"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	content, err := os.ReadFile(file.FullPath())
	require.NoError(t, err)
	assert.Equal(t, "second", string(content), "it replaces the content, as Write does")
}
