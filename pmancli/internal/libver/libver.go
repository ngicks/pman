// Package libver pins the module-wide, release-controlled version string.
//
// The file lives at the fixed path internal/libver/libver.go so a reader
// always knows where the version is; the package declares Version and
// nothing else.
package libver

// Version is the human-readable version string for the pmancli module.
// kama bump-libver finds it by its textmod directive, rewrites it, commits
// and tags the release pmancli/<version>, then bumps it to the next
// development version. From the repository root:
//
//	go run github.com/ngicks/kama/kamacli/cmd/kama@v0.0.0-20261129042046-a8a2b0658a2f \
//		bump-libver --release pmancli
//
// Add --dry-run to print the versions and the steps without changing
// anything. Edit by hand only when the release tool is unavailable (e.g.
// cherry-pick of a release commit).
//
//kama:textmod libver, format="ver"
const Version = "v0.1.3-devel"
