// Package versioninfo combines the project-supplied version strings with the
// VCS / build info embedded by `go build` (via runtime/debug.ReadBuildInfo).
//
// The version constants live in internal/libver/libver.go of each module,
// rewritten by kama bump-libver. Callers pass the binary's constant and the
// library's into ReadVersionInfo to get the full picture.
package versioninfo

import (
	"cmp"
	"runtime/debug"
	"slices"
	"strings"
)

// Info is the combined version + build descriptor returned by ReadVersionInfo.
//
// Build-derived fields are empty when build info is unavailable (e.g. tests,
// `-buildvcs=false`, or builds outside a VCS checkout).
type Info struct {
	Version    string // the binary's version string (e.g. libver.Version)
	LibVersion string // the version string of the pmanlib module it links
	Commit     string // vcs.revision
	CommitTime string // vcs.time
	Modified   bool   // vcs.modified == "true"
	GoVersion  string // bi.GoVersion (the toolchain that built the binary)
	// BuildSettings holds the settings of the build other than the vcs.*
	// ones, such as -ldflags, CGO_ENABLED and GOARCH, sorted by key.
	BuildSettings []debug.BuildSetting
}

// ReadVersionInfo combines version and libVersion with the VCS / build info
// recorded by `go build`. Pass the binary's Version constant and the
// library's; the rest is derived from runtime/debug.ReadBuildInfo.
func ReadVersionInfo(version, libVersion string) Info {
	info := Info{Version: version, LibVersion: libVersion}
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return info
	}
	info.GoVersion = bi.GoVersion
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			info.Commit = s.Value
		case "vcs.time":
			info.CommitTime = s.Value
		case "vcs.modified":
			info.Modified = s.Value == "true"
		default:
			if !strings.HasPrefix(s.Key, "vcs") {
				info.BuildSettings = append(info.BuildSettings, s)
			}
		}
	}
	// The go command fixes the order of the settings it records, but nothing
	// promises it stays fixed across toolchains; sorting keeps the output of
	// two builds comparable line by line.
	slices.SortStableFunc(info.BuildSettings, func(a, b debug.BuildSetting) int {
		return cmp.Compare(a.Key, b.Key)
	})
	return info
}
