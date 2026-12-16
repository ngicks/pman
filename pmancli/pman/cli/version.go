package cli

import (
	"fmt"
	"io"

	"github.com/ngicks/pman/pmancli/internal/versioninfo"
)

// Version writes info to w as aligned "key: value" lines: the binary's and
// the library's version, the commit, the commit time, the Go version, then
// one line per build setting. It leaves out the fields the build info lacks.
func Version(w io.Writer, info versioninfo.Info) error {
	type line struct{ key, value string }

	lines := []line{
		{"version", info.Version},
		{"lib version", info.LibVersion},
	}
	if info.Commit != "" {
		modified := ""
		if info.Modified {
			modified = " (modified)"
		}
		lines = append(lines, line{"commit", info.Commit + modified})
	}
	if info.CommitTime != "" {
		lines = append(lines, line{"commit time", info.CommitTime})
	}
	if info.GoVersion != "" {
		lines = append(lines, line{"go version", info.GoVersion})
	}
	for _, s := range info.BuildSettings {
		lines = append(lines, line{s.Key, s.Value})
	}

	// Byte counts and %-*s are cell-exact here: the keys are fixed labels and
	// Go build setting names, all ASCII.
	width := 0
	for _, l := range lines {
		width = max(width, len(l.key)+len(":"))
	}
	for _, l := range lines {
		var err error
		if l.value == "" {
			// An empty setting, such as CGO_CFLAGS, still tells how the
			// binary was built; padding it would only leave trailing blanks.
			_, err = fmt.Fprintf(w, "%s:\n", l.key)
		} else {
			_, err = fmt.Fprintf(w, "%-*s %s\n", width, l.key+":", l.value)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
