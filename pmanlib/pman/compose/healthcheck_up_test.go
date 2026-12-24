package compose_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/assert/cmp"

	"github.com/ngicks/pman/common/config"
	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman"
	"github.com/ngicks/pman/pmanlib/pman/compose"
	"github.com/ngicks/pman/pmanlib/pman/pmonctl/pmontest"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

// liveService returns a pman Service whose starts spawn a pmon built from
// source and whose store lives in a fresh directory. No timer probes its
// commands: a test runs every probe itself. Every command left at the end of
// the test is removed with force, which also stops its monitor.
func liveService(t *testing.T) (*pman.Service, string) {
	t.Helper()
	// t.TempDir is named after the test, and a long name pushes the monitor's
	// socket path past its length limit.
	dir, err := os.MkdirTemp("", "chc-*")
	assert.NilError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	cfg, err := config.DefaultConfig()
	assert.NilError(t, err)
	cfg.DataDir = dir
	cfg.RuntimeDir = dir
	cfg.DefaultWorkingDir = dir
	cfg.PmonPath = pmontest.Binary(t)
	// The monitor reads no config file of the user's.
	cfg.ConfigPath = filepath.Join(t.TempDir(), "config.json")
	assert.NilError(t, os.WriteFile(cfg.ConfigPath, []byte("{}"), 0o600))
	assert.NilError(t, cfg.Validate())

	svc := pman.NewService(cfg)
	t.Cleanup(func() {
		ctx := context.Background()
		entries, err := svc.List(ctx, pman.ListRequest{AllStates: true})
		assert.NilError(t, err)
		ids := make([]string, 0, len(entries))
		for _, e := range entries {
			ids = append(ids, e.ID)
		}
		if len(ids) == 0 {
			return
		}
		results, err := svc.Remove(ctx, pman.RemoveRequest{Targets: ids, Force: true})
		assert.NilError(t, err)
		for _, r := range results {
			assert.NilError(t, r.Err)
		}
	})
	return svc, dir
}

// healthyGateSpec is a project whose api starts once db is healthy. db runs
// dbArgs and probes with dbTest, turning unhealthy at the first failure.
func healthyGateSpec(t *testing.T, workDir, dbArgs, dbTest string) compose.ComposeSpec {
	t.Helper()
	spec, err := normalizeYAML(t, t.Context(), fmt.Sprintf(`name: hc
work_dir: %s
commands:
  db:
    args: %s
    healthcheck:
      test: %s
      retries: 1
  api:
    args: [sleep, "300"]
    after:
      db:
        condition: healthy
`, workDir, dbArgs, dbTest))
	assert.NilError(t, err)
	return spec
}

// phaseRecorder is a Reporter that keeps every event.
type phaseRecorder struct {
	mu     sync.Mutex
	events []compose.Event
}

func (r *phaseRecorder) Report(ev compose.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
}

func (r *phaseRecorder) phases(command string) []compose.Phase {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []compose.Phase
	for _, ev := range r.events {
		if ev.Command == command && ev.Hook == "" {
			out = append(out, ev.Phase)
		}
	}
	return out
}

// upProbing runs up of spec and, while it runs, probes the replica named
// probeTarget until a probe is recorded. An empty probeTarget probes nothing.
func upProbing(
	t *testing.T,
	svc *pman.Service,
	csvc *compose.Service,
	spec compose.ComposeSpec,
	probeTarget string,
) *compose.UpResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	var (
		eg  errgroup.Group
		res *compose.UpResult
	)
	upDone := make(chan struct{})
	eg.Go(func() error {
		defer close(upDone)
		var err error
		res, err = csvc.Up(ctx, spec, compose.UpOption{})
		return err
	})

	for probeTarget != "" {
		select {
		case <-upDone:
			probeTarget = ""
			continue
		case <-time.After(50 * time.Millisecond):
		}
		r, err := svc.HealthcheckRun(ctx, pman.HealthcheckRunRequest{IdOrName: probeTarget})
		switch {
		case errors.Is(err, pman.ErrNotRunning), errors.Is(err, store.ErrCommandNotFound):
		case err != nil:
			t.Fatalf("healthcheck run %s: %v", probeTarget, err)
		case r.Recorded:
			probeTarget = ""
		}
	}
	assert.NilError(t, eg.Wait())
	return res
}

func startErrs(res *compose.UpResult) map[string]error {
	out := map[string]error{}
	for _, s := range res.Starts {
		out[s.Command] = s.Err
	}
	return out
}

func TestUpHealthyCondition(t *testing.T) {
	t.Run("healthy parent starts the dependent", func(t *testing.T) {
		svc, dir := liveService(t)
		rec := &phaseRecorder{}
		csvc := compose.NewService(svc, compose.WithReporter(rec))
		spec := healthyGateSpec(t, dir, `[sleep, "300"]`, `[CMD, "true"]`)
		db := spec.Commands[1]
		assert.Equal(t, db.Name, "db")

		res := upProbing(t, svc, csvc, spec, db.InstanceNames()[0])

		errs := startErrs(res)
		assert.NilError(t, errs["db"])
		assert.NilError(t, errs["api"])
		assert.DeepEqual(t, rec.phases("db"), []compose.Phase{
			compose.PhaseCreating, compose.PhaseCreated,
			compose.PhaseStarting, compose.PhaseWaiting, compose.PhaseHealthy,
		})
		api, err := svc.Inspect(t.Context(), spec.Commands[0].InstanceNames()[0])
		assert.NilError(t, err)
		assert.Equal(t, api.State, model.EventTypeRunning)

		ps, err := csvc.Ps(t.Context(), compose.SelectionFromSpec(&spec), compose.PsOption{})
		assert.NilError(t, err)
		health := map[string]model.HealthStatus{}
		for _, st := range ps {
			health[st.Command] = st.Health
		}
		assert.DeepEqual(t, health, map[string]model.HealthStatus{
			"db":  model.HealthStatusHealthy,
			"api": "",
		})

		// compose wait for healthy returns at once for db, and fails api,
		// which has no healthcheck.
		wres, err := csvc.Wait(t.Context(), compose.SelectionFromSpec(&spec), compose.WaitOption{
			Condition: pman.WaitConditionHealthy,
		})
		assert.NilError(t, err)
		waitErrs := map[string]error{}
		for _, o := range wres.Outcomes {
			waitErrs[o.Command] = o.Err
		}
		assert.NilError(t, waitErrs["db"])
		assert.Assert(t, errors.Is(waitErrs["api"], pman.ErrNoHealthcheck), waitErrs["api"])
	})

	t.Run("unhealthy parent fails the dependent", func(t *testing.T) {
		svc, dir := liveService(t)
		rec := &phaseRecorder{}
		csvc := compose.NewService(svc, compose.WithReporter(rec))
		spec := healthyGateSpec(t, dir, `[sleep, "300"]`, `[CMD, "false"]`)

		res := upProbing(t, svc, csvc, spec, spec.Commands[1].InstanceNames()[0])

		errs := startErrs(res)
		assert.NilError(t, errs["db"])
		assert.Assert(t, cmp.ErrorContains(errs["api"],
			`dependency "db" did not become healthy`))
		assert.Assert(t, cmp.ErrorContains(errs["api"], "command is unhealthy"))
		phases := rec.phases("db")
		assert.Equal(t, phases[len(phases)-1], compose.PhaseUnhealthy)
		api, err := svc.Inspect(t.Context(), spec.Commands[0].InstanceNames()[0])
		assert.NilError(t, err)
		assert.Equal(t, api.State, model.EventTypeCreated)
	})

	t.Run("parent that exits fails the dependent", func(t *testing.T) {
		svc, dir := liveService(t)
		csvc := compose.NewService(svc)
		spec := healthyGateSpec(t, dir, `[sleep, "0.5"]`, `[CMD, "true"]`)

		res := upProbing(t, svc, csvc, spec, "")

		errs := startErrs(res)
		assert.NilError(t, errs["db"])
		assert.Assert(t, cmp.ErrorContains(errs["api"],
			`dependency "db" did not become healthy`))
		assert.Assert(t, cmp.ErrorContains(errs["api"], "command run ended"))
	})
}

// An up cancelled while it waits for a parent to turn healthy reports the
// parent as an error, not as unhealthy: its health is unknown.
func TestUpHealthyConditionCancelled(t *testing.T) {
	svc, dir := liveService(t)
	rec := &phaseRecorder{}
	csvc := compose.NewService(svc, compose.WithReporter(rec))
	spec := healthyGateSpec(t, dir, `[sleep, "300"]`, `[CMD, "true"]`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := csvc.Up(ctx, spec, compose.UpOption{})
		done <- err
	}()
	deadline := time.After(30 * time.Second)
	for !slices.Contains(rec.phases("db"), compose.PhaseWaiting) {
		select {
		case err := <-done:
			t.Fatalf("up ended before it waited for db: %v", err)
		case <-deadline:
			t.Fatalf("up did not wait for db: %v", rec.phases("db"))
		case <-time.After(20 * time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("up did not return after its context was cancelled")
	}

	phases := rec.phases("db")
	assert.Assert(t, !slices.Contains(phases, compose.PhaseUnhealthy), "phases: %v", phases)
	assert.Equal(t, phases[len(phases)-1], compose.PhaseError)
	assert.Assert(t, !slices.Contains(rec.phases("api"), compose.PhaseStarting),
		"api phases: %v", rec.phases("api"))
}

func TestComposeWaitHealthy(t *testing.T) {
	svc, dir := liveService(t)
	csvc := compose.NewService(svc)
	spec, err := normalizeYAML(t, t.Context(), fmt.Sprintf(`name: hcwait
work_dir: %s
commands:
  db:
    args: [sleep, "300"]
    healthcheck:
      test: [CMD, "true"]
`, dir))
	assert.NilError(t, err)
	_, err = csvc.Up(t.Context(), spec, compose.UpOption{})
	assert.NilError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var (
		eg   errgroup.Group
		wres *compose.WaitResult
	)
	waitDone := make(chan struct{})
	eg.Go(func() error {
		defer close(waitDone)
		var err error
		wres, err = csvc.Wait(ctx, compose.SelectionFromSpec(&spec), compose.WaitOption{
			Targets:   compose.TargetsOf("db"),
			Condition: pman.WaitConditionHealthy,
		})
		return err
	})

	// The wait is still waiting: nothing has probed db yet.
	select {
	case <-waitDone:
		t.Fatal("compose wait returned before db was probed")
	case <-time.After(300 * time.Millisecond):
	}
	r, err := svc.HealthcheckRun(
		ctx,
		pman.HealthcheckRunRequest{IdOrName: spec.Commands[0].InstanceNames()[0]},
	)
	assert.NilError(t, err)
	assert.Equal(t, r.Status, model.HealthStatusHealthy)

	assert.NilError(t, eg.Wait())
	assert.Equal(t, len(wres.Outcomes), 1)
	assert.Equal(t, wres.Outcomes[0].Command, "db")
	assert.NilError(t, wres.Outcomes[0].Err)
}
