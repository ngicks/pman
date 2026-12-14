// Package common holds what both cmdmanlib and the pmon monitor need: the
// domain model, the configuration, the log driver, the event log, the
// monitor's protocol and client, its state files and a few generic helpers.
package common

import "github.com/ngicks/cmdman/common/internal/libver"

// Version returns the release-controlled version of the common module.
//
// The constant itself lives in an internal package, where kama bump-libver
// finds it by its textmod directive; this accessor exposes it to other
// modules.
func Version() string {
	return libver.Version
}
