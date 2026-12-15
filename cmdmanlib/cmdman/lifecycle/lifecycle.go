// Package lifecycle runs the lifecycle hooks of a cmdman command
// ([model.LifecycleHook]) around the verbs that create, start, stop and remove
// it.
//
// Every hook event runs as a cmdman command of its own, the exec command,
// named by [ExecCommandName]: it is created, started and waited for, its
// output is forwarded to an [Observer], and it is removed once it worked. A
// failed one is kept so its output stays readable with cmdman logs. A resource
// a hook acquires is recorded in a holder, a cmdman command that is never
// started, named by [HolderName]; the release event gets the recorded value.
//
// The package reaches cmdman through a [Backend] of hook-free verbs, so the
// commands it creates run no hooks of their own.
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/ngicks/cmdman/common/logdriver"
	"github.com/ngicks/cmdman/common/model"
)

// Owner is the command whose lifecycle hooks run.
type Owner struct {
	// Name is the cmdman command name, or the ID of a command without one. The
	// names of the commands the hooks create derive from it.
	Name string
	// Dir and Env are the working directory and resolved environment the hook
	// commands inherit.
	Dir   string
	Env   []string
	Hooks []model.LifecycleHook
	// Context adds labels and variable aliases to the hook commands.
	Context model.LifecycleContext
}

// Options configures one verb.
type Options struct {
	// Observer receives the progress of every hook run. Nil observes nothing.
	Observer Observer
	// Force turns every on_error fail, explicit or by default, into continue:
	// a failing hook is reported and the verb goes on.
	Force bool
	// KeepStopReleases keeps [Runner.Remove] from running the stored stop_pre
	// or stop_post release of the resources the owner still holds. A caller
	// that runs them itself, or that stopped the owner in the same operation,
	// sets it.
	KeepStopReleases bool
}

// Outcome is what one verb leaves besides its error.
type Outcome struct {
	// FailedReleases are the release events that failed during the verb,
	// whatever their on_error, ordered by holder name.
	FailedReleases []FailedRelease
	// Removed reports that [Runner.Remove] removed the owner, which it does
	// even when remove_post fails afterwards.
	Removed bool
}

// Observer receives the progress of hook runs.
type Observer interface {
	ObserveHook(ev HookEvent)
}

// ObserverFunc adapts a func to [Observer].
type ObserverFunc func(ev HookEvent)

func (f ObserverFunc) ObserveHook(ev HookEvent) { f(ev) }

// Phase is the state of one hook run a [HookEvent] reports.
type Phase string

const (
	// PhaseRunning reports that the exec command started.
	PhaseRunning Phase = "running"
	// PhaseOutput carries one line of output of a running hook.
	PhaseOutput Phase = "output"
	// PhaseSucceeded ends a run that exited 0.
	PhaseSucceeded Phase = "succeeded"
	// PhaseFailed ends a run whose failure fails the verb.
	PhaseFailed Phase = "failed"
	// PhaseWarning ends a failed run that on_error continue let pass.
	PhaseWarning Phase = "warning"
	// PhaseIgnored ends a failed run that on_error ignore let pass.
	PhaseIgnored Phase = "ignored"
)

// HookEvent is the progress of one hook run.
type HookEvent struct {
	// Owner is [Owner.Name] of the command the hook runs for.
	Owner string
	Hook  string
	Event model.LifecycleEvent
	// Exec is the name of the exec command.
	Exec  string
	Phase Phase
	// Err is the failure that ended the run.
	Err error
	// ExitCode is the exit code of the exec command, when it has one.
	ExitCode *int
	// Stream and Line carry the output of a PhaseOutput event.
	Stream logdriver.Stream
	Line   string
}

// HookError is the failure of one hook run.
type HookError struct {
	Owner string
	Hook  string
	Event model.LifecycleEvent
	// Exec is the name of the exec command. A failed exec command is kept for
	// inspection unless the run was cancelled.
	Exec     string
	ExitCode *int
	Err      error
}

func (e *HookError) Error() string {
	return fmt.Sprintf("hook %q %s of %s: %v", e.Hook, e.Event, e.Owner, e.Err)
}

func (e *HookError) Unwrap() error { return e.Err }

// IsHookError reports whether err is or wraps a [*HookError].
func IsHookError(err error) bool {
	_, ok := errors.AsType[*HookError](err)
	return ok
}

// Runner runs lifecycle hooks on a [Backend].
type Runner struct {
	backend Backend
	// env is added to the environment of every exec command.
	env []string
}

// NewRunner returns a Runner on backend. env is added to the environment of
// every exec command; a caller passes what lets a cmdman the hook runs reach
// the same store, such as CMDMAN_DATA_DIR.
func NewRunner(backend Backend, env []string) *Runner {
	return &Runner{backend: backend, env: slices.Clone(env)}
}

// Create runs create_pre of o's hooks, then create, then create_post. A hook
// that fails under on_error fail ends Create with a [*HookError]: a failing
// create_pre skips create, and a failing create_post comes after a create that
// already happened.
func (r *Runner) Create(
	ctx context.Context,
	o Owner,
	opt Options,
	create func(ctx context.Context) error,
) (Outcome, error) {
	c := r.call(o, opt)
	err := c.around(ctx, model.LifecycleCreatePre, model.LifecycleCreatePost, create)
	return c.outcome(), err
}

// Start runs start_pre of o's hooks, then start, then start_post, as
// [Runner.Create] does.
func (r *Runner) Start(
	ctx context.Context,
	o Owner,
	opt Options,
	start func(ctx context.Context) error,
) (Outcome, error) {
	c := r.call(o, opt)
	err := c.around(ctx, model.LifecycleStartPre, model.LifecycleStartPost, start)
	return c.outcome(), err
}

// Stop runs stop_pre of o's hooks, then stop, then stop_post, as
// [Runner.Create] does. The error of stop itself is returned as it is, so
// [IsHookError] tells a failed hook from a failed stop: the owner still runs
// after a failed stop_pre and has stopped after a failed stop_post.
func (r *Runner) Stop(
	ctx context.Context,
	o Owner,
	opt Options,
	stop func(ctx context.Context) error,
) (Outcome, error) {
	c := r.call(o, opt)
	err := c.around(ctx, model.LifecycleStopPre, model.LifecycleStopPost, stop)
	return c.outcome(), err
}

// Remove runs remove_pre of o's hooks, then remove, then remove_post.
// remove_post still finds the resource values of o: a holder outlives its
// owner. A failed remove_post leaves the owner removed, which
// [Outcome.Removed] reports.
//
// Once the owner is gone, Remove removes the exec commands its failed hooks
// left for inspection, since no later verb of the owner would replace or
// remove them. Unless opt.KeepStopReleases is set, it then runs the stored
// stop_pre or stop_post release of every resource the owner still holds: a
// remove does not stop the owner through [Runner.Stop], so those releases
// would otherwise never run. Their failures join the error.
func (r *Runner) Remove(
	ctx context.Context,
	o Owner,
	opt Options,
	remove func(ctx context.Context) error,
) (Outcome, error) {
	c := r.call(o, opt)
	if _, err := c.runEvent(ctx, model.LifecycleRemovePre); err != nil {
		return c.outcome(), err
	}
	if err := remove(ctx); err != nil {
		return c.outcome(), err
	}
	c.removed = true
	_, err := c.runEvent(ctx, model.LifecycleRemovePost)
	c.removeLeftExecs(ctx)
	if !opt.KeepStopReleases {
		err = errors.Join(err, c.releaseStopResources(ctx))
	}
	return c.outcome(), err
}

// RunRelease runs the release stored in h, whose owner is gone or has
// stopped, as the release hook would have run: in the directory and
// environment h keeps for it, with the resource key and the value h keeps
// added. The value comes from h rather than from the stored holder, which a
// release that failed under on_error ignore has already dropped. A failure is
// handled under the on_error h stores, which opt.Force turns from fail into
// continue: it is returned as err for fail and as warning for continue.
func (r *Runner) RunRelease(
	ctx context.Context,
	h Holder,
	opt Options,
) (warning error, out Outcome, err error) {
	c := r.call(Owner{
		Name:    h.Owner,
		Dir:     h.Dir,
		Env:     h.Env,
		Context: h.Context,
	}, opt)
	warning, err = c.runRelease(ctx, h)
	return warning, c.outcome(), err
}

func (r *Runner) call(o Owner, opt Options) *call {
	hooks := o.Hooks
	if opt.Force {
		hooks = forcedHooks(hooks)
	}
	return &call{r: r, owner: o, hooks: hooks, opt: opt}
}

// call is one verb of one owner.
type call struct {
	r     *Runner
	owner Owner
	// hooks are owner.Hooks as [Options.Force] leaves them.
	hooks   []model.LifecycleHook
	opt     Options
	rec     recorder
	removed bool
}

func (c *call) outcome() Outcome {
	return Outcome{FailedReleases: c.rec.failures(), Removed: c.removed}
}

func (c *call) around(
	ctx context.Context,
	pre, post model.LifecycleEvent,
	do func(ctx context.Context) error,
) error {
	if _, err := c.runEvent(ctx, pre); err != nil {
		return err
	}
	if err := do(ctx); err != nil {
		return err
	}
	_, err := c.runEvent(ctx, post)
	return err
}

// forcedHooks returns hooks with every on_error fail, explicit or by default,
// turned into continue. ignore is left as it is: it already lets the verb go
// on, and a release that fails under it still drops the resource.
func forcedHooks(hooks []model.LifecycleHook) []model.LifecycleHook {
	out := make([]model.LifecycleHook, len(hooks))
	for i, h := range hooks {
		events := make(map[model.LifecycleEvent]model.LifecycleExec, len(h.Events))
		for ev, exec := range h.Events {
			if exec.OnError.Resolved() == model.OnErrorFail {
				exec.OnError = model.OnErrorContinue
			}
			events[ev] = exec
		}
		h.Events = events
		out[i] = h
	}
	return out
}
