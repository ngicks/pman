package compose

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/lifecycle"

	"golang.org/x/sync/errgroup"
	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman"
	"github.com/ngicks/cmdman/common/model"
)

// unreleasedEvents returns the PhaseUnreleased events rec got, in order.
func unreleasedEvents(rec *commandPhaseReporter) []Event {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var out []Event
	for _, ev := range rec.events {
		if ev.Phase == PhaseUnreleased {
			out = append(out, ev)
		}
	}
	return out
}

func TestDownReportsEveryFailedRelease(t *testing.T) {
	for _, tc := range []struct {
		name     string
		onError  model.OnError
		force    bool
		fails    bool
		wantHeld bool
		wantKept bool
	}{
		{name: "fail", onError: model.OnErrorFail, fails: true, wantHeld: true, wantKept: true},
		{name: "fail forced", onError: model.OnErrorFail, force: true, wantHeld: true},
		{name: "continue", onError: model.OnErrorContinue, wantHeld: true},
		{name: "ignore", onError: model.OnErrorIgnore},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeCmdman()
			rec := &commandPhaseReporter{}
			s := f.service(rec)
			nc := stepCommand("web", 1, portHook(tc.onError))
			r := acquirePort(t, f, s, nc, model.EventTypeRunning)
			release := lifecycle.ExecCommandName(r.Name, "port", model.LifecycleStopPost)
			// The retry fails with a code of its own, which the outcome reports.
			exit := 0
			f.run = func(name string, _ cmdman.CreateRequest) fakeRun {
				if name != release {
					return fakeRun{exit: new(0)}
				}
				exit++
				return fakeRun{exit: new(exit)}
			}

			res, err := s.Down(t.Context(), storedSelection(), DownOption{Force: tc.force})

			assert.NilError(t, err)
			assert.Equal(t, execCreated(f, release), 2, "the stopped replica's release ran again")
			assert.Equal(t, len(res.Releases), 1, "%+v", res.Releases)
			o := res.Releases[0]
			assert.Equal(t, o.Holder, lifecycle.HolderName(r.Name, "port"))
			assert.Equal(t, o.Command, "web")
			assert.Equal(t, o.Resource, "port")
			assert.Equal(t, o.Value, "port-1")
			assert.Assert(t, o.Retried)
			failure := o.Warning
			if tc.fails {
				failure = o.Err
				assert.NilError(t, o.Warning)
			} else {
				assert.NilError(t, o.Err)
			}
			assert.ErrorContains(t, failure, `hook "port" stop_post of `+r.Name)
			assert.ErrorContains(t, failure, "exited with code 2")

			events := unreleasedEvents(rec)
			assert.Equal(t, len(events), 1, "%+v", events)
			ev := events[0]
			assert.Equal(t, ev.Command, "web")
			assert.Equal(t, ev.Resource, "port")
			assert.Equal(t, ev.Value, "port-1")
			assert.Assert(t, ev.Retried)
			assert.Equal(t, ev.Err, failure)
			assert.Assert(t, ev.Phase.Terminal())
			assert.Assert(t, !ev.Phase.Failed())

			_, held := holderValue(t, f, r, "port")
			assert.Equal(t, held, tc.wantHeld)
			_, kept := f.get(r.Name)
			assert.Equal(t, kept, tc.wantKept)
		})
	}
}

func TestOnlyDownReportsUnreleasedResources(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(t *testing.T, s *Service, nc Command)
	}{
		{
			name: "stop",
			run: func(t *testing.T, s *Service, _ Command) {
				_, err := s.Stop(t.Context(), storedSelection(), StopOption{})
				assert.NilError(t, err)
			},
		},
		{
			name: "restart",
			run: func(t *testing.T, s *Service, _ Command) {
				_, err := s.Restart(t.Context(), storedSelection(), RestartOption{})
				assert.NilError(t, err)
			},
		},
		{
			name: "recreate",
			run: func(t *testing.T, s *Service, nc Command) {
				changed := nc
				changed.Args = []string{"sleep", "600"}
				_, err := s.Create(t.Context(), stepSpec(changed), CreateOption{})
				assert.NilError(t, err)
			},
		},
		{
			name: "scale-down",
			run: func(t *testing.T, s *Service, nc Command) {
				scaled := nc
				scaled.Scale = 1
				_, err := s.Create(t.Context(), stepSpec(scaled), CreateOption{})
				assert.NilError(t, err)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeCmdman()
			rec := &commandPhaseReporter{}
			s := f.service(rec)
			nc := stepCommand("web", 2, portHook(model.OnErrorContinue))
			acquireReplicaPort(t, f, s, nc, 1, model.EventTypeRunning)
			acquireReplicaPort(t, f, s, nc, 2, model.EventTypeRunning)
			f.run = func(name string, _ cmdman.CreateRequest) fakeRun {
				switch {
				case strings.HasSuffix(name, ".port.stop_post"):
					return fakeRun{exit: new(1)}
				case strings.HasSuffix(name, ".port.start_pre"):
					return fakeRun{exit: new(0), stdout: []string{"port-new"}}
				}
				return fakeRun{exit: new(0)}
			}

			tc.run(t, s, nc)

			assert.Assert(t, rec.hookPhaseSeen(PhaseHookWarning), "a release failed")
			assert.Equal(t, len(unreleasedEvents(rec)), 0)
		})
	}
}

func TestAddUnreleasedListsEachResourceOnce(t *testing.T) {
	rec := &commandPhaseReporter{}
	s := &Service{reporter: rec}
	holder := func(key, value string) lifecycle.Holder {
		r := testHookReplica()
		return lifecycle.Holder{Key: key, Owner: r.Name, Value: value}
	}
	stranded, kept, dropped := holder("a", "va"), holder("b", "vb"), holder("c", "vc")
	listErr := errors.New("list failed")
	strandedErr := errors.New("stranded failed")
	keptErr := errors.New("kept failed")
	droppedErr := errors.New("dropped failed")
	outcomes := []ReleaseOutcome{
		{Err: listErr},
		{Holder: stranded.Name(), Resource: "a", Value: "va", Err: strandedErr},
	}
	failed := []failedRelease{
		{holder: stranded, display: "web", err: strandedErr, onError: model.OnErrorFail},
		{holder: kept, display: "web", err: keptErr, onError: model.OnErrorContinue},
		{holder: kept, display: "web", err: keptErr, onError: model.OnErrorContinue},
		{holder: dropped, display: "web", err: droppedErr, onError: model.OnErrorIgnore},
	}

	got := s.addUnreleased(outcomes, failed)

	assert.Equal(t, len(got), 4, "%+v", got)
	assert.Equal(t, got[0].Holder, "")
	assert.Equal(t, got[0].Err, listErr)
	for i, want := range []struct {
		holder lifecycle.Holder
		err    error
		warn   error
	}{
		{holder: stranded, err: strandedErr},
		{holder: kept, warn: keptErr},
		{holder: dropped, warn: droppedErr},
	} {
		o := got[i+1]
		assert.Equal(t, o.Holder, want.holder.Name())
		assert.Equal(t, o.Command, "web")
		assert.Equal(t, o.Resource, want.holder.Key)
		assert.Equal(t, o.Value, want.holder.Value)
		assert.Equal(t, o.Err, want.err)
		assert.Equal(t, o.Warning, want.warn)
	}
	events := unreleasedEvents(rec)
	assert.Equal(t, len(events), 3, "one event per resource: %+v", events)
	for i, key := range []string{"a", "b", "c"} {
		assert.Equal(t, events[i].Resource, key)
		assert.Equal(t, events[i].Command, "web")
	}
}

func TestReleaseRecorderIsSafeForConcurrentUse(t *testing.T) {
	rec := &releaseRecorder{}
	ctx := withReleaseRecorder(t.Context(), rec)
	var eg errgroup.Group
	for i := range 20 {
		eg.Go(func() error {
			releaseRecorderFrom(ctx).record(failedRelease{holder: lifecycle.Holder{
				Key:   "k",
				Owner: fmt.Sprintf("r%02d", 19-i),
			}})
			return nil
		})
	}
	assert.NilError(t, eg.Wait())

	failed := rec.failures()
	assert.Equal(t, len(failed), 20)
	assert.Assert(t, slices.IsSortedFunc(failed, func(a, b failedRelease) int {
		return strings.Compare(a.holder.Name(), b.holder.Name())
	}))

	assert.Assert(t, releaseRecorderFrom(t.Context()) == nil)
	var none *releaseRecorder
	none.record(failedRelease{})
	assert.Equal(t, len(none.failures()), 0)
}
