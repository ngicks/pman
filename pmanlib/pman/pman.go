// Package pman is the command-daemon service that backs the pman
// binary: it persists command definitions, spawns per-command monitor
// processes, and controls them over their Unix-domain sockets. The
// CLI under cmd/pman is a thin wiring layer on top of this package.
package pman

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"

	"github.com/ngicks/go-common/contextkey"
	"github.com/ngicks/pman/common/eventlog"
	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/common/pmonclient"
	"github.com/ngicks/pman/pmanlib/pman/healthcheck"
	"github.com/ngicks/pman/pmanlib/pman/pmonctl"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

type Service struct {
	cfg PmanConfig

	versionSkewHandler func(ctx context.Context, skew VersionSkew)

	healthcheckScheduler           healthcheck.Scheduler
	healthcheckTimerFailureHandler func(ctx context.Context, f HealthcheckTimerFailure)

	mu      sync.Mutex
	store   *store.Store
	evtLog  *eventlog.Writer
	evtLogE error
}

// NewService constructs a Service from an already-normalized config.
func NewService(cfg PmanConfig, opts ...ServiceOption) *Service {
	s := &Service{cfg: cfg}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func isMonitorUnavailable(err error) bool {
	return errors.Is(err, pmonclient.ErrMonitorUnavailable)
}

// eventLog lazily opens (and caches) the process-wide event log writer.
// Errors are remembered so a missing/un-writable log doesn't repeatedly
// surface in every operation, but emitEvent will only log and continue.
func (s *Service) eventLog() (*eventlog.Writer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.evtLog != nil {
		return s.evtLog, nil
	}
	if s.evtLogE != nil {
		return nil, s.evtLogE
	}
	path, err := s.cfg.EventLogPath()
	if err != nil {
		s.evtLogE = err
		return nil, err
	}
	w, err := eventlog.NewWriter(path)
	if err != nil {
		s.evtLogE = err
		return nil, err
	}
	s.evtLog = w
	return w, nil
}

// emitEvent appends an event best-effort. Failures are logged but do not
// fail the calling operation. The logger is derived from ctx.
func (s *Service) emitEvent(ctx context.Context, e model.Event) {
	w, err := s.eventLog()
	if err != nil {
		contextkey.ValueSlogLoggerDefault(ctx).
			WarnContext(ctx, "eventlog: open writer", "error", err)
		return
	}
	if err := w.Append(e); err != nil {
		contextkey.ValueSlogLoggerDefault(ctx).
			WarnContext(ctx, "eventlog: append", "type", e.Type, "id", e.ID, "error", err)
	}
}

func (s *Service) Config() PmanConfig {
	return s.cfg
}

// Close releases resources owned by the service.
func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.closeStoreNoLock(); err != nil {
		return err
	}
	return nil
}

// commandState returns id's state after folding the monitor's state files into
// st. Every read of a command's state goes through it.
func (s *Service) commandState(
	ctx context.Context,
	st *store.Store,
	id string,
) (model.EventType, *int, *model.CommandState, error) {
	return pmonctl.FoldedCommandState(ctx, st, s.cfg, id)
}

// commandRemoved reports whether err, returned by [Service.commandState],
// says the command's record is gone. final is the exited state the fold of
// that call read before it auto-removed the command, or nil when the record
// was gone before.
func commandRemoved(err error) (final *pmonctl.Folded, removed bool) {
	if !errors.Is(err, store.ErrCommandNotFound) {
		return nil, false
	}
	if re, ok := errors.AsType[*pmonctl.RemovedError](err); ok {
		return re.Final, true
	}
	return nil, true
}

// lookupMiss returns what resolving idOrName returns for an unknown command
// when err says the command is gone, and nil otherwise. A command removed
// between its lookup and the read of its state reads as unknown.
func lookupMiss(err error, idOrName string) error {
	if _, removed := commandRemoved(err); !removed {
		return nil
	}
	return fmt.Errorf("%w matching %q", store.ErrCommandNotFound, idOrName)
}

// FoldAndCleanup folds the state files of command id's monitor into the store
// and removes the command when it was created with auto-remove and its run has
// exited. id is an exact id. A command already gone is no error.
func (s *Service) FoldAndCleanup(ctx context.Context, id string) error {
	// The state files live in the command dir, so without it there is nothing to
	// fold. Returning before the store opens keeps a cleanup that starts after
	// the data dir was removed from creating a database there.
	dir, err := s.cfg.CommandDir(id)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	st, err := s.openStore(ctx, true)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	_, _, cfg, cfgErr := st.GetCommandConfig(id)
	folded, err := pmonctl.FoldAndCleanup(ctx, st, s.cfg, id)
	if err != nil {
		return fmt.Errorf("fold %s: %w", id, err)
	}
	// Only a command this cleanup removed loses its timer here. The cleanup of
	// a monitor runs after a restart may have started the next run already,
	// possibly from inside the timer's own unit, and a timer left behind
	// unschedules itself at its next run.
	if folded.Removed && cfgErr == nil && cfg.Healthcheck != nil {
		s.unscheduleHealthcheck(ctx, id)
	}
	return nil
}

func (s *Service) openStore(ctx context.Context, validate bool) (*store.Store, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store != nil {
		return s.store, nil
	}
	dbPath, err := s.cfg.DBPath()
	if err != nil {
		return nil, err
	}
	if s.cfg.TransientStore {
		// OpenStore creates missing parents readable by everyone. The runtime
		// dir may be in a shared /tmp, and command definitions hold the
		// environment of their commands.
		root, err := s.cfg.RuntimeRoot()
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(root, 0o700); err != nil {
			return nil, fmt.Errorf("create transient store dir: %w", err)
		}
	}
	s.store, err = store.OpenStore(ctx, dbPath, validate)
	return s.store, err
}

func (s *Service) closeStoreNoLock() error {
	if s.store == nil {
		return nil
	}
	err := s.store.Close()
	s.store = nil
	return err
}

func (s *Service) OpenAttachSession(
	ctx context.Context,
	idOrName string,
) (*Session, error) {
	client, id, err := s.connectMonitorByName(ctx, idOrName)
	if err != nil {
		return nil, err
	}

	session := &Session{client: client}
	// The size goes ahead of the stream: a viewer that sizes its own terminal
	// emulator needs it before the replay.
	if rows, cols, ok, err := client.PtySize(ctx); err == nil && ok {
		session.sizeReport = &AttachMessage{Resize: true, Rows: int(rows), Cols: int(cols)}
	}

	attachPath, err := s.cfg.AttachSocketPath(id)
	if err != nil {
		client.Close()
		return nil, err
	}
	session.stream, err = pmonclient.DialAttach(ctx, attachPath)
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("attach: %w", err)
	}
	return session, nil
}

// connectMonitorByName resolves idOrName and connects to its monitor. It
// returns the command's id next to the client.
func (s *Service) connectMonitorByName(
	ctx context.Context,
	idOrName string,
) (*pmonclient.Client, string, error) {
	st, err := s.openStore(ctx, true)
	if err != nil {
		return nil, "", fmt.Errorf("open store: %w", err)
	}
	id, _, _, err := st.GetCommandConfig(idOrName)
	if err != nil {
		return nil, "", fmt.Errorf("resolve command: %w", err)
	}
	_, _, stateJSON, err := s.commandState(ctx, st, id)
	if miss := lookupMiss(err, idOrName); miss != nil {
		return nil, "", fmt.Errorf("resolve command: %w", miss)
	}
	if err != nil {
		return nil, "", fmt.Errorf("get state: %w", err)
	}

	client, err := s.connectMonitor(ctx, stateJSON)
	if err != nil {
		if idOrName != id {
			return nil, "", fmt.Errorf("%q(%q): %w", idOrName, id, err)
		}
		return nil, "", fmt.Errorf("%q: %w", id, err)
	}

	return client, id, nil
}

func (s *Service) connectMonitor(
	ctx context.Context,
	state *model.CommandState,
) (*pmonclient.Client, error) {
	return pmonclient.Dial(ctx, state.SocketPath)
}

func resolveTargets(st *store.Store, args []string, labels map[string]string) ([]string, error) {
	var ids []string

	for _, a := range args {
		id, err := st.ResolveID(a)
		if err != nil {
			return nil, fmt.Errorf("resolve %q: %w", a, err)
		}
		ids = append(ids, id)
	}

	if len(labels) > 0 {
		labelIDs, err := st.FindByLabels(labels)
		if err != nil {
			return nil, fmt.Errorf("find by labels: %w", err)
		}
		ids = append(ids, labelIDs...)
	}

	if len(ids) == 0 {
		return nil, fmt.Errorf("no commands specified")
	}
	return ids, nil
}

func generateID() string {
	var buf [16]byte
	_, _ = rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}
