package compose

import (
	"cmp"
	"context"
	"slices"
	"sync"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/lifecycle"
	"github.com/ngicks/cmdman/common/model"
)

// failedRelease is one run of a release event that failed.
type failedRelease struct {
	// holder is the holder of the resource as it was before the run. A run that
	// found no holder, or one it could not look up or decode, gets one built
	// from the run, with the value the run got. A holder that stores no release
	// gets the release, directory and environment of the run.
	holder lifecycle.Holder
	// display is the name the progress events of the run gave the replica.
	display string
	err     error
	// onError is the on_error the failure was handled under: the hook's own,
	// turned into continue by a forced teardown, or fail for a run that was
	// cancelled, as a cancellation fails the run whatever on_error says.
	onError model.OnError
	// retried reports that the release ran once more after this failure and
	// failed again. err and onError are then those of that last run.
	retried bool
	// reportOnly reports that holder was built from the run and copies no
	// stored holder. Down reports such a release and never runs it again. A run
	// from holder would release a value it may not know, and its success would
	// drop whatever holder is stored.
	reportOnly bool
}

// fails reports whether the failure fails the operation that ran it.
func (f failedRelease) fails() bool {
	return f.onError == model.OnErrorFail
}

// releaseRecorder collects the failed releases of one operation. A nil
// releaseRecorder records nothing. It is safe for concurrent use.
type releaseRecorder struct {
	mu     sync.Mutex
	failed []failedRelease
}

type releaseRecorderKey struct{}

// withReleaseRecorder returns a ctx that carries rec, so every release run
// under it reports its failure to rec.
func withReleaseRecorder(ctx context.Context, rec *releaseRecorder) context.Context {
	return context.WithValue(ctx, releaseRecorderKey{}, rec)
}

// releaseRecorderFrom returns the releaseRecorder ctx carries, or nil.
func releaseRecorderFrom(ctx context.Context) *releaseRecorder {
	rec, _ := ctx.Value(releaseRecorderKey{}).(*releaseRecorder)
	return rec
}

// recordAll records failed, the failed releases a verb on the replica display
// reported.
func (r *releaseRecorder) recordAll(display string, failed []lifecycle.FailedRelease) {
	for _, f := range failed {
		r.record(failedRelease{
			holder:     f.Holder,
			display:    display,
			err:        f.Err,
			onError:    f.OnError,
			reportOnly: f.ReportOnly,
		})
	}
}

func (r *releaseRecorder) record(f failedRelease) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failed = append(r.failed, f)
}

// failures returns what r recorded, ordered by holder name. Releases run
// concurrently, so the order they were recorded in says nothing.
func (r *releaseRecorder) failures() []failedRelease {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	out := slices.Clone(r.failed)
	r.mu.Unlock()
	sortFailures(out)
	return out
}

// take returns what r recorded, ordered as [releaseRecorder.failures] orders
// it, and forgets it.
func (r *releaseRecorder) take() []failedRelease {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	out := r.failed
	r.failed = nil
	r.mu.Unlock()
	sortFailures(out)
	return out
}

func sortFailures(failed []failedRelease) {
	slices.SortStableFunc(failed, func(a, b failedRelease) int {
		return cmp.Compare(a.holder.Name(), b.holder.Name())
	})
}
