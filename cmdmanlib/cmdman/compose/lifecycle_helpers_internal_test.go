package compose

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/lifecycle"
	"github.com/ngicks/cmdman/common/model"
)

// hookReplica is a replica of a compose command as its lifecycle hooks see it.
type hookReplica struct {
	Project    string
	WorkDir    string
	Command    string
	ScaleIndex int
	Scale      int
	// Name is the replica's cmdman command name.
	Name string
	// Display labels the replica in progress events.
	Display string
	Dir     string
	Env     []string
}

func (r hookReplica) resourceRef(key string) resourceRef {
	return resourceRef{
		Project:    r.Project,
		WorkDir:    r.WorkDir,
		Command:    r.Command,
		ScaleIndex: r.ScaleIndex,
		Key:        key,
	}
}

func (r hookReplica) context() model.LifecycleContext {
	return lifecycleContext(r.Project, r.WorkDir, r.Command, r.ScaleIndex)
}

// owner is r as the owner of hooks.
func (r hookReplica) owner(hooks []model.LifecycleHook) lifecycle.Owner {
	return lifecycle.Owner{
		Name:    r.Name,
		Dir:     r.Dir,
		Env:     r.Env,
		Hooks:   hooks,
		Context: r.context(),
	}
}

// testHookReplica is replica 1 of command web in project proj, named the way
// compose names it.
func testHookReplica() hookReplica {
	ref := resourceRef{Project: "proj", WorkDir: "/wd", Command: "web", ScaleIndex: 1}
	return hookReplica{
		Project:    "proj",
		WorkDir:    "/wd",
		Command:    "web",
		ScaleIndex: 1,
		Scale:      1,
		Name:       ref.replicaName(),
		Display:    "web",
		Dir:        "/wd/web",
		Env:        []string{"REPLICA_VAR=replica"},
	}
}

// specHookReplica describes replica scaleIndex of nc as compose creates it.
func (s *Service) specHookReplica(spec ComposeSpec, nc Command, scaleIndex int) hookReplica {
	cfg := s.svc.Config()
	dir := nc.Dir
	if dir == "" {
		dir = cfg.DefaultWorkingDir
	}
	var env []string
	if nc.ImportHostEnv {
		env = append(env, cfg.DefaultEnvironment...)
	}
	env = append(env, nc.Env...)
	env = append(env,
		composeContextEnv(spec.Project, spec.WorkDir, nc.Name, scaleIndex, nc.Scale)...)
	return hookReplica{
		Project:    spec.Project,
		WorkDir:    spec.WorkDir,
		Command:    nc.Name,
		ScaleIndex: scaleIndex,
		Scale:      max(nc.Scale, 1),
		Name:       InstanceName(nc.GeneratedName, scaleIndex),
		Display:    instanceDisplayName(nc, scaleIndex),
		Dir:        dir,
		Env:        env,
	}
}

// runEvent runs ev of hooks for r on f, through the lifecycle verb ev belongs
// to with nothing between its pre and post events, reporting to the reporter
// of s and recording failed releases in the recorder ctx carries.
func (f *fakeCmdman) runEvent(
	ctx context.Context,
	s *Service,
	r hookReplica,
	hooks []model.LifecycleHook,
	ev model.LifecycleEvent,
) error {
	noop := func(context.Context) error { return nil }
	opt := lifecycle.Options{Observer: s.hookObserver(r.Display, r.ScaleIndex)}
	owner := r.owner(hooks)
	run := f.runner()
	var (
		out lifecycle.Outcome
		err error
	)
	switch ev {
	case model.LifecycleCreatePre, model.LifecycleCreatePost:
		out, err = run.Create(ctx, owner, opt, noop)
	case model.LifecycleStartPre, model.LifecycleStartPost:
		out, err = run.Start(ctx, owner, opt, noop)
	case model.LifecycleStopPre, model.LifecycleStopPost:
		out, err = run.Stop(ctx, owner, opt, noop)
	default:
		opt.KeepStopReleases = true
		out, err = run.Remove(ctx, owner, opt, noop)
	}
	releaseRecorderFrom(ctx).recordAll(r.Display, out.FailedReleases)
	return err
}

// testHolder is the holder of resource key of r valued value.
func testHolder(r hookReplica, key, value string, release *lifecycle.Release) lifecycle.Holder {
	return lifecycle.Holder{
		Owner:   r.Name,
		Key:     key,
		Value:   value,
		Release: release,
		Dir:     r.Dir,
		Env:     []string{"HOLDER_VAR=holder"},
		Context: r.context(),
	}
}

// putHolder stores h on f as test setup, which leaves no call in the call log.
func (f *fakeCmdman) putHolder(h lifecycle.Holder) {
	if err := f.runner().PutHolder(context.Background(), h); err != nil {
		panic(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = f.calls[:len(f.calls)-1]
}

// putTestHolder stores a holder of resource key for r with value.
func putTestHolder(f *fakeCmdman, r hookReplica, key, value string) {
	f.putHolder(testHolder(r, key, value, nil))
}

func holderValue(t *testing.T, f *fakeCmdman, r hookReplica, key string) (string, bool) {
	t.Helper()
	e, ok := f.get(lifecycle.HolderName(r.Name, key))
	if !ok {
		return "", false
	}
	return e.ConfigJSON.Labels[lifecycle.LabelResourceValue], true
}

// execLabels returns the labels of the exec command of hook's ev for r.
func execLabels(r hookReplica, hook string, ev model.LifecycleEvent) map[string]string {
	labels := r.context().Labels
	labels[lifecycle.LabelIntermediate] = lifecycle.IntermediateExec
	labels[lifecycle.LabelOwner] = r.Name
	labels[lifecycle.LabelHook] = hook
	labels[lifecycle.LabelHookEvent] = string(ev)
	return labels
}

// scratchHook acquires resource scratch at create_pre and releases it at
// remove_post, each with on_error.
func scratchHook(acquireOnError, releaseOnError model.OnError) model.LifecycleHook {
	return model.LifecycleHook{
		Name:     "scratch",
		Resource: "scratch",
		Events: map[model.LifecycleEvent]model.LifecycleExec{
			model.LifecycleCreatePre:  {Args: []string{"mktemp", "-d"}, OnError: acquireOnError},
			model.LifecycleRemovePost: {Args: []string{"rm", "-rf"}, OnError: releaseOnError},
		},
	}
}

// hookPhases returns the phases of the hook events recorded for hook.
func hookPhases(rec *commandPhaseReporter, hook string) []Phase {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var out []Phase
	for _, ev := range rec.events {
		if ev.Hook == hook {
			out = append(out, ev.Phase)
		}
	}
	return out
}

func envValue(env []string, key string) (string, bool) {
	for _, kv := range slices.Backward(env) {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v, true
		}
	}
	return "", false
}
