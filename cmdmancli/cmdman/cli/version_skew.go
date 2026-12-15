package cli

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman"
)

// VersionSkewNotes collects the monitor version skews a verb's starts observe
// and prints them once the verb ends. Its Handle method is the handler of
// [cmdman.WithVersionSkewHandler].
//
// Printing waits for the end so a warning does not cut through compose
// progress output. One pmon serves every command, so the starts of a
// compose project usually report the same skew; it is printed once.
type VersionSkewNotes struct {
	mu    sync.Mutex
	seen  map[versionSkewKey]bool
	skews []cmdman.VersionSkew
}

type versionSkewKey struct {
	unreported     bool
	libraryVersion string
	binaryVersion  string
	protocol       uint32
}

// Handle records skew. It is safe for concurrent use.
func (n *VersionSkewNotes) Handle(_ context.Context, skew cmdman.VersionSkew) {
	key := versionSkewKey{
		unreported:     skew.Unreported,
		libraryVersion: skew.MonitorLibraryVersion,
		binaryVersion:  skew.MonitorBinaryVersion,
		protocol:       skew.MonitorProtocolVersion,
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.seen[key] {
		return
	}
	if n.seen == nil {
		n.seen = make(map[versionSkewKey]bool)
	}
	n.seen[key] = true
	n.skews = append(n.skews, skew)
}

// Print writes one warning line to errOut for each distinct skew recorded.
func (n *VersionSkewNotes) Print(errOut io.Writer) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, skew := range n.skews {
		fmt.Fprintf(errOut, "warning: %s\n", skew)
	}
}
