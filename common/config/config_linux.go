//go:build linux

package config

import "github.com/ngicks/pman/common/eventlog"

// defaultEventWatcherKind returns the watcher backend used when the user
// has not selected one. Linux defaults to inotify since it is available
// and avoids per-poll syscalls.
func defaultEventWatcherKind() eventlog.WatcherKind {
	return eventlog.WatcherKindInotify
}
