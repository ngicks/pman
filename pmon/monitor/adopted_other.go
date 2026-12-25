//go:build !linux && !plan9 && !windows && !wasm

package monitor

import "context"

// startReaper does nothing here. The monitor is no subreaper outside Linux, so
// init adopts and reaps what a command orphans.
func (r *childRegistry) startReaper(context.Context) (stop func()) {
	return func() {}
}
