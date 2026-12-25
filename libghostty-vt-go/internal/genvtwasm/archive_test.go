package genvtwasm

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"
)

func TestDownload(t *testing.T) {
	const body = "tarball"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ok" {
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	sum := sha256.Sum256([]byte(body))
	want := hex.EncodeToString(sum[:])

	path := filepath.Join(t.TempDir(), "ok")
	assert.NilError(t, download(t.Context(), srv.URL+"/ok", path, want))
	got, err := os.ReadFile(path)
	assert.NilError(t, err)
	assert.Equal(t, string(got), body)

	err = download(t.Context(), srv.URL+"/ok", filepath.Join(t.TempDir(), "f"), ghosttyVtSha256)
	assert.ErrorContains(t, err, "sha256 mismatch")

	err = download(t.Context(), srv.URL+"/missing", filepath.Join(t.TempDir(), "f"), want)
	assert.ErrorContains(t, err, "404")
}

func TestExtractTarGz(t *testing.T) {
	dir, err := extract(t,
		tar.Header{Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": "c"}},
		tar.Header{Typeflag: tar.TypeDir, Name: "a/", Mode: 0o555},
		tar.Header{Typeflag: tar.TypeReg, Name: "a/plain", Mode: 0o644},
		tar.Header{Typeflag: tar.TypeReg, Name: "a/tool", Mode: 0o755},
		tar.Header{Typeflag: tar.TypeSymlink, Name: "b/link", Linkname: "../a/tool"},
		tar.Header{Typeflag: tar.TypeSymlink, Name: "b/dangling", Linkname: "missing"},
		tar.Header{Typeflag: tar.TypeLink, Name: "b/hard", Linkname: "a/tool"},
	)
	assert.NilError(t, err)

	for name, executable := range map[string]bool{
		"a/plain": false, "a/tool": true, "b/link": true, "b/hard": true,
	} {
		info, err := os.Stat(filepath.Join(dir, name))
		assert.NilError(t, err)
		assert.Equal(t, info.Mode().Perm()&0o100 != 0, executable, name)
	}
	info, err := os.Stat(filepath.Join(dir, "a"))
	assert.NilError(t, err)
	assert.Equal(t, info.Mode().Perm()&0o700, os.FileMode(0o700))
	target, err := os.Readlink(filepath.Join(dir, "b/link"))
	assert.NilError(t, err)
	assert.Equal(t, target, "../a/tool")
}

func TestExtractTarGz_rejects_escape(t *testing.T) {
	symlink := func(name, target string) tar.Header {
		return tar.Header{Typeflag: tar.TypeSymlink, Name: name, Linkname: target}
	}
	file := func(name string) tar.Header {
		return tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644}
	}
	for name, headers := range map[string][]tar.Header{
		"parent":                  {file("../x")},
		"parent inside the name":  {file("a/../../x")},
		"absolute":                {file("/x")},
		"directory":               {{Typeflag: tar.TypeDir, Name: "../x", Mode: 0o755}},
		"absolute symlink":        {symlink("l", "/etc")},
		"symlink":                 {symlink("a/l", "../../x")},
		"write through a symlink": {symlink("l", ".."), file("l/x")},
		"symlink through a symlink": {
			file("a/f"), symlink("a/up", ".."), symlink("a/up/l", ".."),
		},
		"hardlink": {{Typeflag: tar.TypeLink, Name: "l", Linkname: "../outside"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir, err := extract(t, headers...)
			assert.ErrorContains(t, err, "escapes")
			_, err = os.Lstat(filepath.Join(filepath.Dir(dir), "x"))
			assert.ErrorIs(t, err, os.ErrNotExist)
		})
	}
}

// extract writes an archive of headers and extracts it into dir. Every regular
// file is empty. The parent of dir holds a file named outside.
func extract(t *testing.T, headers ...tar.Header) (dir string, err error) {
	t.Helper()
	parent := t.TempDir()
	assert.NilError(t, os.WriteFile(filepath.Join(parent, "outside"), nil, 0o644))
	dir = filepath.Join(parent, "dir")
	assert.NilError(t, os.Mkdir(dir, 0o755))

	archive := filepath.Join(parent, "archive.tar.gz")
	f, err := os.Create(archive)
	assert.NilError(t, err)
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	for _, hdr := range headers {
		assert.NilError(t, tw.WriteHeader(&hdr))
	}
	assert.NilError(t, tw.Close())
	assert.NilError(t, gw.Close())
	assert.NilError(t, f.Close())

	return dir, extractTarGz(t.Context(), archive, dir)
}
