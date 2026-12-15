package lifecycle

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/go-common/contextkey"
	"golang.org/x/sync/errgroup"
)

// runExec starts the exec command id, forwards its output as output events
// while it runs, and waits for it to stop. It fails unless the command exited
// with code 0. When ctx is cancelled it stops the command before it returns,
// so no hook outlives the verb that ran it.
func (c *call) runExec(ctx context.Context, run run, id string) (*int, error) {
	if err := c.r.backend.StartCommand(ctx, id); err != nil {
		if ctx.Err() != nil {
			c.stopCancelledExec(ctx, run, id)
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("start hook command %s: %w", run.name, err)
	}

	followCtx, cancelFollow := context.WithCancel(ctx)
	defer cancelFollow()
	var g errgroup.Group
	if c.opt.Observer != nil {
		g.Go(func() error {
			c.forwardOutput(followCtx, run, id)
			return nil
		})
	}
	exit, waitErr := c.r.backend.WaitCommand(ctx, id)
	drain := time.AfterFunc(hookOutputDrain, cancelFollow)
	_ = g.Wait()
	drain.Stop()

	if ctx.Err() != nil {
		c.stopCancelledExec(ctx, run, id)
		return nil, ctx.Err()
	}
	return hookExit(run.name, exit, waitErr)
}

// hookExit judges the outcome of an exec command from its wait. Only an exit
// code of 0 is a success: a wait for the command to stop also ends on a
// monitor that failed without any exit code.
func hookExit(name string, exit *int, waitErr error) (*int, error) {
	switch {
	case waitErr != nil:
		return exit, fmt.Errorf("wait for hook command %s: %w", name, waitErr)
	case exit == nil:
		return nil, fmt.Errorf("hook command %s ended without an exit code", name)
	case *exit != 0:
		return exit, fmt.Errorf("hook command %s exited with code %d", name, *exit)
	default:
		return exit, nil
	}
}

// stopCancelledExec stops the exec command id of a cancelled hook when it is
// starting or running. A start cut short can leave it never started. ctx is
// already done, so the stop runs on a context of its own that keeps ctx's
// values.
func (c *call) stopCancelledExec(ctx context.Context, run run, id string) {
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hookStopTimeout)
	defer cancel()
	logger := contextkey.ValueSlogLoggerDefault(ctx)
	entries, err := c.r.backend.FindCommands(stopCtx,
		execSelector(c.owner.Name, run.hook.Name, run.event))
	if err != nil {
		logger.WarnContext(ctx,
			"lifecycle: look up cancelled hook command", "command", run.name, "error", err)
		return
	}
	for _, e := range entries {
		if e.ID != id || !e.live() {
			continue
		}
		if err := c.r.backend.StopCommand(stopCtx, e.ID); err != nil {
			logger.WarnContext(ctx,
				"lifecycle: stop cancelled hook command", "command", run.name, "error", err)
		}
	}
}

// recordResource stores what the exec command id of an acquire event printed
// as the resource value, or drops the value once a release event worked.
func (c *call) recordResource(ctx context.Context, run run, id string) error {
	h := run.hook
	if !run.event.Acquires() {
		return c.r.DropHolder(ctx, c.owner.Name, h.Resource)
	}
	value, err := c.r.readResourceValue(ctx, id)
	if err != nil {
		return fmt.Errorf("read resource %q from %s: %w", h.Resource, run.name, err)
	}
	release := hookRelease(h, run.event)
	envEvent := run.event
	if release != nil {
		envEvent = release.Event
	}
	return c.r.PutHolder(ctx, Holder{
		Owner:   c.owner.Name,
		Key:     h.Resource,
		Value:   value,
		Release: release,
		Dir:     c.owner.Dir,
		Env:     slices.Concat(c.owner.Env, c.r.hookEnv(c.owner.Context, h, envEvent)),
		Context: c.owner.Context,
	})
}

// hookRelease returns the event of h that releases the resource acquired at
// acquire, or nil when h sets none.
func hookRelease(h model.LifecycleHook, acquire model.LifecycleEvent) *Release {
	for _, ev := range acquire.Releases() {
		if exec, ok := h.Events[ev]; ok {
			return &Release{
				Event:   ev,
				Args:    slices.Clone(exec.Args),
				OnError: exec.OnError.Resolved(),
			}
		}
	}
	return nil
}
