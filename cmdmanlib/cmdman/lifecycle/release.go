package lifecycle

import (
	"cmp"
	"slices"
	"sync"

	"github.com/ngicks/cmdman/common/model"
)

// FailedRelease is one run of a release event that failed.
type FailedRelease struct {
	// Holder is the holder of the resource as it was before the run. A run that
	// found no holder, or one it could not look up or decode, gets one built
	// from the run, with the value the run got. A holder that stores no release
	// gets the release, directory and environment of the run.
	Holder Holder
	Err    error
	// OnError is the on_error the failure was handled under: the hook's own,
	// turned into continue by [Options.Force], or fail for a run that was
	// cancelled, as a cancellation fails the run whatever on_error says.
	OnError model.OnError
	// ReportOnly reports that Holder was built from the run and copies no
	// stored holder. Running the release from it again would release a value
	// it may not know, and its success would drop whatever holder is stored.
	ReportOnly bool
}

// Fails reports whether the failure fails the verb that ran it.
func (f FailedRelease) Fails() bool {
	return f.OnError == model.OnErrorFail
}

// recorder collects the failed releases of one verb. It is safe for concurrent
// use.
type recorder struct {
	mu     sync.Mutex
	failed []FailedRelease
}

func (r *recorder) record(f FailedRelease) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failed = append(r.failed, f)
}

// failures returns what r recorded, ordered by holder name.
func (r *recorder) failures() []FailedRelease {
	r.mu.Lock()
	out := slices.Clone(r.failed)
	r.mu.Unlock()
	SortFailedReleases(out)
	return out
}

// SortFailedReleases orders failed by holder name, keeping the order of the
// records of one holder. Releases run concurrently, so the order they were
// recorded in says nothing.
func SortFailedReleases(failed []FailedRelease) {
	slices.SortStableFunc(failed, func(a, b FailedRelease) int {
		return cmp.Compare(a.Holder.Name(), b.Holder.Name())
	})
}
