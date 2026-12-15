// Package pmonctl is cmdman's side of the per-command pmon monitor process:
// it finds and spawns pmon, waits for the state the monitor reports, folds the
// monitor's state files into the store, cleans up after monitors that died,
// and holds a command's PID lock to keep a monitor from coming up. Talking to
// a running monitor is package common/pmonclient.
package pmonctl
