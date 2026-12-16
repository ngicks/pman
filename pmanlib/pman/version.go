package pman

import "github.com/ngicks/pman/pmanlib/internal/libver"

// Version returns the release-controlled version of the pmanlib module.
//
// The constant itself lives in an internal package, where kama bump-libver
// finds it by its textmod directive; this accessor exposes it to other
// modules.
func Version() string {
	return libver.Version
}
