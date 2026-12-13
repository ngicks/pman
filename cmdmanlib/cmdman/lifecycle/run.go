package lifecycle

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/ngicks/cmdman/common/logdriver"
	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/go-common/contextkey"
)

const (
	// hookOutputDrain bounds how long the output of a hook is still forwarded
	// once its exec command stopped. The stream normally ends with the run; the
	// bound keeps a monitor that never closes it from holding the hook open.
	hookOutputDrain = 2 * time.Second
	// hookStopTimeout bounds stopping the exec command of a cancelled hook.
	// cmdman waits up to 10s for the stop signal to work and as long again
	// after SIGKILL.
	hookStopTimeout = 30 * time.Second
)

// runEvent runs ev of every hook of c that sets it, one after another in
// declaration order.
//
// A hook whose on_error is fail stops the walk: the error is returned and is
// the verb's failure. One whose on_error is continue is reported as a warning
// event and returned among warnings. One whose on_error is ignore is reported
// as an ignored event and adds no warning. A cancelled ctx stops the walk
// whatever on_error says.
func (c *call) runEvent(
	ctx context.Context,
	ev model.LifecycleEvent,
) (warnings []error, err error) {
	for _, h := range c.hooks {
		exec, ok := h.Events[ev]
		if !ok {
			continue
		}
		warning, err := c.runHook(ctx, run{
			hook:  h,
			event: ev,
			exec:  exec,
			name:  ExecCommandName(c.owner.Name, h.Name, ev),
			env:   slices.Concat(c.owner.Env, c.r.hookEnv(c.owner.Context, h, ev)),
		})
		if err != nil {
			return warnings, err
		}
		if warning != nil {
			warnings = append(warnings, warning)
		}
	}
	return warnings, nil
}

// run is one run of one hook event.
type run struct {
	hook  model.LifecycleHook
	event model.LifecycleEvent
	exec  model.LifecycleExec
	// name is the name of the exec command.
	name string
	// env is the environment of the exec command, less the resource value.
	env []string
	// held is the holder of the resource the hook declares, as the caller read
	// it. Nil has the run look the holder up.
	held *Holder
}

func (run run) releases() bool {
	return run.hook.Resource != "" && !run.event.Acquires()
}

func (c *call) report(run run, phase Phase, err error, exit *int) {
	if c.opt.Observer == nil {
		return
	}
	c.opt.Observer.ObserveHook(HookEvent{
		Owner:    c.owner.Name,
		Hook:     run.hook.Name,
		Event:    run.event,
		Exec:     run.name,
		Phase:    phase,
		Err:      err,
		ExitCode: exit,
	})
}

func (c *call) reportOutput(run run, stream logdriver.Stream, line string) {
	c.opt.Observer.ObserveHook(HookEvent{
		Owner:  c.owner.Name,
		Hook:   run.hook.Name,
		Event:  run.event,
		Exec:   run.name,
		Phase:  PhaseOutput,
		Stream: stream,
		Line:   line,
	})
}

// runRelease is [Runner.RunRelease] within c, whose owner the caller built
// from h.
func (c *call) runRelease(ctx context.Context, h Holder) (warning, err error) {
	rel := h.Release
	if rel == nil {
		return nil, fmt.Errorf("resource holder %s stores no release", h.Name())
	}
	hooks := []model.LifecycleHook{{
		Name:     h.HookName(),
		Resource: h.Key,
		Events: map[model.LifecycleEvent]model.LifecycleExec{
			rel.Event: {Args: rel.Args, OnError: rel.OnError},
		},
	}}
	if c.opt.Force {
		hooks = forcedHooks(hooks)
	}
	hook := hooks[0]
	return c.runHook(ctx, run{
		hook:  hook,
		event: rel.Event,
		exec:  hook.Events[rel.Event],
		name:  ExecCommandName(h.Owner, hook.Name, rel.Event),
		env: append(slices.Clone(h.Env),
			envWithAliases(h.Context.EnvAliases, ENV_CMDMAN_RESOURCE_KEY, h.Key)...),
		held: &h,
	})
}

// runHook runs run and applies its on_error to a failure. It returns the
// failure as err for on_error fail, as warning for on_error continue, and
// neither for on_error ignore. Either is a [*HookError].
//
// The failure of a release event is recorded in c, whatever on_error says,
// along with the holder as it was before the run.
func (c *call) runHook(ctx context.Context, run run) (warning, err error) {
	exit, held, value, err := c.execHook(ctx, run)
	if err == nil {
		c.report(run, PhaseSucceeded, nil, exit)
		return nil, nil
	}
	err = &HookError{
		Owner:    c.owner.Name,
		Hook:     run.hook.Name,
		Event:    run.event,
		Exec:     run.name,
		ExitCode: exit,
		Err:      err,
	}
	onError := run.exec.OnError.Resolved()
	if run.releases() {
		recorded := onError
		if ctx.Err() != nil {
			recorded = model.OnErrorFail
		}
		record := Holder{
			Owner:   c.owner.Name,
			Key:     run.hook.Resource,
			Value:   value,
			Context: c.owner.Context,
		}
		if held != nil {
			record = *held
		}
		if record.Release == nil {
			// A holder stored by hand keeps no release, nor the directory and
			// environment of one. The record takes those of this run, so a
			// retry runs as this run did and replaces its exec command.
			record.Release = &Release{
				Event:   run.event,
				Args:    slices.Clone(run.exec.Args),
				OnError: onError,
			}
			record.Dir = c.owner.Dir
			record.Env = slices.Clone(run.env)
		}
		c.rec.record(FailedRelease{
			Holder:     record,
			Err:        err,
			OnError:    recorded,
			ReportOnly: held == nil,
		})
	}
	if ctx.Err() != nil {
		c.report(run, PhaseFailed, err, exit)
		return nil, err
	}
	switch onError {
	case model.OnErrorContinue:
		c.report(run, PhaseWarning, err, exit)
		return err, nil
	case model.OnErrorIgnore:
		// The run still needs a terminal event, or a progress view keeps it in
		// flight forever.
		c.report(run, PhaseIgnored, err, exit)
		logger := contextkey.ValueSlogLoggerDefault(ctx)
		logger.InfoContext(ctx, "lifecycle: ignoring failed hook", "error", err)
		if run.releases() {
			// Releasing the resource is what the failed hook was for, and
			// ignore says its failure does not matter, so the value is
			// dropped as if the release had worked.
			if err := c.r.DropHolder(ctx, c.owner.Name, run.hook.Resource); err != nil {
				logger.WarnContext(ctx, "lifecycle: drop resource after ignored release failure",
					"resource", run.hook.Resource, "error", err)
			}
		}
		return nil, nil
	default:
		c.report(run, PhaseFailed, err, exit)
		return nil, err
	}
}

// execHook runs run and records what it acquired or released. The exec
// command is removed when everything worked and kept otherwise, so a failure
// can be read back with cmdman logs and inspect. The failure of a release
// names the value it was to release, which the holder keeps unless on_error is
// ignore. held is the holder of the resource the hook declares as it was
// before the run, or nil when there is none or it cannot be looked up or
// decoded. value is the stored value the run got, read off the holder's label
// even when the rest of the holder cannot be decoded, and empty when the
// lookup failed and nothing ran. A run that carries the holder takes it and
// its value from there.
func (c *call) execHook(
	ctx context.Context,
	run run,
) (exit *int, held *Holder, value string, err error) {
	switch {
	case run.hook.Resource == "":
	case run.held != nil:
		held = run.held
		value = held.Value
	default:
		holder, err := c.r.FindHolder(ctx, c.owner.Name, run.hook.Resource)
		if err != nil {
			return nil, nil, "", err
		}
		if holder != nil {
			value = holder.Labels[LabelResourceValue]
			if decoded, err := DecodeHolder(*holder); err == nil {
				held = &decoded
			}
		}
	}
	exit, err = c.execHookValue(ctx, run, value)
	if err != nil && run.releases() {
		err = fmt.Errorf("release resource %q (value %q): %w", run.hook.Resource, value, err)
	}
	return exit, held, value, err
}

// execHookValue is [call.execHook] once value, the stored value of the
// resource the hook declares, has been read.
func (c *call) execHookValue(ctx context.Context, run run, value string) (*int, error) {
	labels := execLabels(c.owner.Name, c.owner.Context.Labels, run.hook.Name, run.event)
	if err := c.r.clearStaleExecs(
		ctx, execSelector(c.owner.Name, run.hook.Name, run.event)); err != nil {
		return nil, err
	}

	env := slices.Clone(run.env)
	if run.hook.Resource != "" {
		env = append(env,
			envWithAliases(c.owner.Context.EnvAliases, ENV_CMDMAN_RESOURCE_VALUE, value)...)
	}
	id, err := c.r.backend.CreateCommand(ctx, CommandSpec{
		Name:      run.name,
		Dir:       c.owner.Dir,
		Argv:      run.exec.Args,
		Env:       env,
		InjectEnv: true,
		// The exec command's stdout is read back for a resource value, which
		// needs a driver that keeps the output.
		LogDriver: logdriver.DriverK8sFile,
		Labels:    labels,
	})
	if err != nil {
		return nil, fmt.Errorf("create hook command %s: %w", run.name, err)
	}

	c.report(run, PhaseRunning, nil, nil)
	exit, err := c.runExec(ctx, run, id)
	if err != nil {
		return exit, err
	}

	if run.hook.Resource != "" {
		if err := c.recordResource(ctx, run, id); err != nil {
			return exit, err
		}
	}

	if err := c.r.backend.RemoveCommand(ctx, id); err != nil {
		contextkey.ValueSlogLoggerDefault(ctx).WarnContext(ctx,
			"lifecycle: remove finished hook command", "command", run.name, "error", err)
	}
	return exit, nil
}
