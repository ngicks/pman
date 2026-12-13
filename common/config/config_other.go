//go:build !linux

package config

import "github.com/ngicks/cmdman/common/eventlog"

// defaultEventWatcherKind falls back to stat-polling on platforms without
// an inotify backend wired up.
func defaultEventWatcherKind() eventlog.WatcherKind {
	return eventlog.WatcherKindPoll
}
