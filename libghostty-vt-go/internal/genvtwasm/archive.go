package genvtwasm

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
)

// download stores the body of url at path and fails unless its SHA-256 is
// wantSha256.
func download(ctx context.Context, url, path, wantSha256 string) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("downloading %s: %w", url, err)
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %q", resp.Status)
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), resp.Body)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != wantSha256 {
		return fmt.Errorf("sha256 mismatch: got %s, want %s", got, wantSha256)
	}
	return nil
}

func fileSha256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("hashing: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hashing %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// extractTarGz extracts archive into dir. It fails when an entry or the target
// of a link is outside dir.
func extractTarGz(ctx context.Context, archive, dir string) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("extracting %s: %w", archive, err)
		}
	}()

	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gr.Close()

	// Root also refuses a path that leaves dir through an extracted symlink.
	// A check of the entry name alone would miss it.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()

	var symlinks []string
	for tr := tar.NewReader(gr); ; {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if err := extractEntry(root, hdr, tr); err != nil {
			return fmt.Errorf("entry %q: %w", hdr.Name, err)
		}
		if hdr.Typeflag == tar.TypeSymlink {
			symlinks = append(symlinks, hdr.Name)
		}
	}

	// Root.Symlink accepts any target, and zig follows links without a Root.
	// The check comes last because a later entry can replace the meaning of a
	// target by adding another symlink on its way.
	for _, name := range symlinks {
		if _, err := root.Stat(
			filepath.Clean(name),
		); err != nil &&
			!errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("symlink %q: %w", name, err)
		}
	}
	return nil
}

func extractEntry(root *os.Root, hdr *tar.Header, content io.Reader) error {
	if hdr.Typeflag == tar.TypeXGlobalHeader {
		return nil
	}

	name := filepath.Clean(hdr.Name)
	perm := hdr.FileInfo().Mode().Perm()
	if hdr.Typeflag == tar.TypeDir {
		// Later entries and the removal of the work directory need access to
		// the directory, whatever its mode in the archive is.
		return root.MkdirAll(name, perm|0o700)
	}

	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	switch hdr.Typeflag {
	case tar.TypeReg:
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, content)
		return errors.Join(err, f.Close())
	case tar.TypeSymlink:
		return root.Symlink(hdr.Linkname, name)
	case tar.TypeLink:
		return root.Link(filepath.Clean(hdr.Linkname), name)
	default:
		return fmt.Errorf("unsupported entry type %q", hdr.Typeflag)
	}
}
