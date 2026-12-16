package lifecycle

import (
	"context"
	"errors"
	"fmt"

	"github.com/ngicks/go-common/contextkey"
)

// releaseStopResources runs the stored stop_pre or stop_post release of every
// resource held for the owner of c, as [call.runRelease] runs it under the
// on_error stored with it. Every release is tried, and their failures are
// returned. A release that fails keeps its value for a later remove. A holder
// that cannot be read is left alone with a warning.
func (c *call) releaseStopResources(ctx context.Context) error {
	logger := contextkey.ValueSlogLoggerDefault(ctx)
	entries, err := c.r.backend.FindCommands(ctx, map[string]string{
		LabelIntermediate: IntermediateHolder,
		LabelOwner:        c.owner.Name,
	})
	if err != nil {
		return fmt.Errorf("look up resource holders of %s: %w", c.owner.Name, err)
	}
	var errs []error
	for _, e := range entries {
		h, err := DecodeHolder(e)
		if err != nil {
			logger.WarnContext(ctx, "lifecycle: skip unreadable resource holder",
				"holder", e.Name, "error", err)
			continue
		}
		if !h.ReleasedAtStop() {
			continue
		}
		if _, err := c.runRelease(ctx, h); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// removeLeftExecs removes the exec commands of the owner of c that are not
// running. A failure is logged, not returned: it leaves a record for
// inspection behind and touches nothing of the owner.
func (c *call) removeLeftExecs(ctx context.Context) {
	logger := contextkey.ValueSlogLoggerDefault(ctx)
	entries, err := c.r.backend.FindCommands(ctx, map[string]string{
		LabelIntermediate: IntermediateExec,
		LabelOwner:        c.owner.Name,
	})
	if err != nil {
		logger.WarnContext(ctx, "lifecycle: look up hook commands left by failed hooks",
			"command", c.owner.Name, "error", err)
		return
	}
	for _, e := range entries {
		if e.live() {
			continue
		}
		if err := c.r.backend.RemoveCommand(ctx, e.ID); err != nil {
			logger.WarnContext(ctx, "lifecycle: remove hook command left by a failed hook",
				"command", e.Name, "error", err)
		}
	}
}

// clearStaleExecs stops and removes the exec commands an earlier run of the
// same hook event left, as selected by labels, so the name is free again and no
// earlier run is still going when the next one starts. Only a starting or
// running one is stopped: one that never started, such as the exec command of
// a run that died between its create and its start, has no monitor a stop could
// reach.
func (r *Runner) clearStaleExecs(ctx context.Context, labels map[string]string) error {
	entries, err := r.backend.FindCommands(ctx, labels)
	if err != nil {
		return fmt.Errorf("look up earlier hook commands: %w", err)
	}
	for _, e := range entries {
		if e.live() {
			if err := r.backend.StopCommand(ctx, e.ID); err != nil {
				return fmt.Errorf("stop earlier hook command %s: %w", e.Name, err)
			}
		}
		if err := r.backend.RemoveCommand(ctx, e.ID); err != nil {
			return fmt.Errorf("remove earlier hook command %s: %w", e.Name, err)
		}
	}
	return nil
}
