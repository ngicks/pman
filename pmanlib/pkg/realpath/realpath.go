// Package realpath gives a directory one spelling, so that paths which name it
// can be compared, hashed and stored as strings.
package realpath

import (
	"os"
	"path/filepath"
)

// Resolve returns p as an absolute, clean path without symlinks. An empty p
// stays empty.
//
// Where p does not exist, the part that does is resolved and the rest is
// appended as it is written. A project keeps its identity after its directory
// is deleted, also when a parent of that directory is a symlink. The same
// fallback covers a path that cannot be read.
func Resolve(p string) string {
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		// filepath.Abs is not used: it joins p to os.Getwd, which reports $PWD,
		// and cleans the result. A leading ".." would then drop the name of a
		// symlink instead of the last element of the real directory.
		wd, err := os.Getwd()
		if err != nil {
			return filepath.Clean(p)
		}
		p = filepath.Join(resolveExisting(wd), p)
	}
	return resolveExisting(filepath.Clean(p))
}

func resolveExisting(p string) string {
	existing, missing := p, ""
	for {
		if resolved, err := filepath.EvalSymlinks(existing); err == nil {
			return filepath.Join(resolved, missing)
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return p
		}
		missing = filepath.Join(filepath.Base(existing), missing)
		existing = parent
	}
}
