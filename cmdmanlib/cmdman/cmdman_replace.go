package cmdman

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/store"
	"github.com/ngicks/cmdman/common/model"
)

// removeReplaced removes the command name that a create with Replace replaces,
// when it has lifecycle hooks, through the hooked remove path with opt: its
// remove_pre and remove_post hooks run and so do the stored stop releases of
// its resources. The new command shares the name, and with it the holders, so
// skipping them would let the new acquire overwrite a value that was never
// released. A running or starting command is refused, as the swap refuses it.
// A remove hook that fails under on_error fail fails the replace. After a
// failed remove_pre the command stays.
//
// A command without lifecycle hooks is left to the swap in commitCreate, which
// keeps it in place when the create fails.
func (s *Service) removeReplaced(ctx context.Context, name string, opt LifecycleOption) error {
	st, err := s.openStore(ctx, true)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	oldID, err := st.ResolveIDByName(name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("look up %q: %w", name, err)
	}
	_, _, oldCfg, err := st.GetCommandConfig(oldID)
	if err != nil {
		return fmt.Errorf("get config of %q: %w", name, err)
	}
	if len(oldCfg.LifecycleHooks) == 0 {
		return nil
	}
	state, _, _, err := s.commandState(ctx, st, oldID)
	if _, removed := commandRemoved(err); removed {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get state of %q: %w", name, err)
	}
	if state == model.EventTypeRunning || state == model.EventTypeStarting {
		return fmt.Errorf("command %q is %s, stop it before replacing", name, state)
	}
	opt.KeepStopReleases = false
	res := s.removeWithHooks(ctx, st, oldID, false, opt)
	switch {
	case res.Err != nil && res.Removed:
		return fmt.Errorf("replace %q: the replaced command is removed: %w", name, res.Err)
	case res.Err != nil:
		return fmt.Errorf("replace %q: %w", name, res.Err)
	}
	return nil
}

// replaceOrInsertCommand stores id under name with cfg, replacing the stopped
// command already named name, or inserting as a plain create when there is none.
//
// Every step that can fail runs before the store swaps the rows, and the swap is
// a single transaction, so an error leaves the existing command as it was.
func (s *Service) replaceOrInsertCommand(
	ctx context.Context,
	st *store.Store,
	id, name string,
	cfg *model.CommandConfig,
) error {
	oldID, err := st.ResolveIDByName(name)
	if errors.Is(err, sql.ErrNoRows) {
		return insertCommand(st, id, name, cfg)
	}
	if err != nil {
		return fmt.Errorf("look up %q: %w", name, err)
	}

	state, _, _, err := s.commandState(ctx, st, oldID)
	if _, removed := commandRemoved(err); removed {
		// The fold behind the read auto-removed the old command, whose run had
		// exited.
		return insertCommand(st, id, name, cfg)
	}
	if err != nil {
		return fmt.Errorf("get state of %q: %w", name, err)
	}
	if state == model.EventTypeRunning || state == model.EventTypeStarting {
		return fmt.Errorf("command %q is %s, stop it before replacing", name, state)
	}
	_, _, oldCfg, err := st.GetCommandConfig(oldID)
	if err != nil {
		return fmt.Errorf("get config of %q: %w", name, err)
	}
	oldRuntimeDir, err := s.cfg.MonitorRuntimeDir(oldID)
	if err != nil {
		return err
	}

	// The new command directory is keyed by the fresh id, so writing it ahead
	// of the swap cannot disturb the command being replaced. Writing it after
	// the swap instead would leave a committed command without its config file
	// whenever the write fails.
	if err := store.WriteCommandConfig(cfg.CommandDir, cfg); err != nil {
		return fmt.Errorf("materialize config: %w", err)
	}
	if err := st.ReplaceCommand(oldID, id, name, cfg); err != nil {
		_ = os.RemoveAll(cfg.CommandDir)
		return fmt.Errorf("replace %q: %w", name, err)
	}

	if oldCfg.CommandDir != "" {
		_ = os.RemoveAll(oldCfg.CommandDir)
	}
	_ = os.RemoveAll(oldRuntimeDir)

	s.emitEvent(ctx, model.Event{
		Time: time.Now().UTC(),
		Type: model.EventTypeRemoved,
		ID:   oldID,
	})
	return nil
}
