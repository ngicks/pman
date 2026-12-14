package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/store/gen/query"
	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/cmdman/common/monstate"
)

// FoldResult is the outcome of [Store.FoldMonitorFiles].
type FoldResult struct {
	// State is the command's state after the fold.
	State model.EventType
	// Advanced reports that the fold changed the state row or recorded exits.
	Advanced bool
}

// FoldMonitorFiles copies the state files the monitor of command id keeps in
// commandDir into the store. The files are the truth and the store is a copy:
// the CommandState row is overwritten with state.json, and every exits.jsonl
// line later than the newest stored exit of id is recorded with its timestamp
// verbatim. Both happen in one transaction, and a repeated fold changes
// nothing.
//
// Without state.json the store is left as it is: a command whose monitor never
// wrote one keeps its row. Exit lines are recorded even when state.json still
// holds the state before them, which is a monitor that died between the two
// writes.
//
// An error satisfying errors.Is(err, sql.ErrNoRows) reports that id has no
// record.
func (s *Store) FoldMonitorFiles(
	ctx context.Context,
	id, commandDir string,
) (FoldResult, error) {
	// The monitor appends the exit line before it replaces state.json, so
	// reading state.json first sees no state newer than the exits read next.
	file, err := monstate.ReadState(commandDir)
	if errors.Is(err, fs.ErrNotExist) {
		row, err := s.queries.GetCommandState(ctx, id)
		if err != nil {
			return FoldResult{}, fmt.Errorf("fold %s: %w", id, err)
		}
		return FoldResult{State: model.EventType(row.State)}, nil
	}
	if err != nil {
		return FoldResult{}, fmt.Errorf("fold %s: %w", id, err)
	}
	want, err := foldedRow(id, file)
	if err != nil {
		return FoldResult{}, fmt.Errorf("fold %s: %w", id, err)
	}

	// A row equal to state.json was folded from this very file, and that fold
	// read every exit line appended before the file was written. The monitor
	// appends exits before it replaces state.json, so an unchanged file means no
	// exit line the store lacks, short of a monitor that died between the two
	// writes; writing the "monitor died" state replaces the file and the fold
	// of that file records the line. Every listing folds every command, and
	// this keeps the common case at one file read and one row read.
	row, err := s.queries.GetCommandState(ctx, id)
	if err != nil {
		return FoldResult{}, fmt.Errorf("fold %s: %w", id, err)
	}
	if rowMatches(row, want) {
		return FoldResult{State: file.State}, nil
	}

	exits, err := monstate.ReadExits(commandDir, time.Time{})
	if err != nil {
		return FoldResult{}, fmt.Errorf("fold %s: %w", id, err)
	}

	// Most folds find the store up to date. Checking outside a write
	// transaction keeps them from contending for the write lock.
	plan, err := planFold(ctx, s.queries, id, want, exits)
	if err != nil {
		return FoldResult{}, fmt.Errorf("fold %s: %w", id, err)
	}
	if plan.empty() {
		return FoldResult{State: file.State}, nil
	}

	advanced, err := s.applyFold(ctx, id, want, exits)
	if err != nil {
		return FoldResult{}, fmt.Errorf("fold %s: %w", id, err)
	}
	return FoldResult{State: file.State, Advanced: advanced}, nil
}

// applyFold plans the fold again inside a write transaction and applies it.
//
// The transaction begins IMMEDIATE: a deferred one that reads first and then
// writes fails with SQLITE_BUSY, without waiting for the busy timeout, when
// another connection committed in between, and several processes fold the same
// command at once.
func (s *Store) applyFold(
	ctx context.Context,
	id string,
	want query.UpdateCommandStateParams,
	exits []monstate.Exit,
) (advanced bool, err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return false, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()

	q := query.New(conn)
	plan, err := planFold(ctx, q, id, want, exits)
	if err != nil {
		return false, err
	}
	if plan.updateRow {
		if err := q.UpdateCommandState(ctx, want); err != nil {
			return false, fmt.Errorf("update state: %w", err)
		}
	}
	for _, e := range plan.newExits {
		if err := q.InsertCommandExitCode(ctx, query.InsertCommandExitCodeParams{
			ID:        id,
			Timestamp: e.Timestamp,
			Exitcode:  int64(e.ExitCode),
		}); err != nil {
			return false, fmt.Errorf("insert exit: %w", err)
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return false, err
	}
	committed = true
	return !plan.empty(), nil
}

type foldPlan struct {
	updateRow bool
	newExits  []monstate.Exit
}

func (p foldPlan) empty() bool {
	return !p.updateRow && len(p.newExits) == 0
}

func planFold(
	ctx context.Context,
	q *query.Queries,
	id string,
	want query.UpdateCommandStateParams,
	exits []monstate.Exit,
) (foldPlan, error) {
	row, err := q.GetCommandState(ctx, id)
	if err != nil {
		return foldPlan{}, err
	}
	var plan foldPlan
	plan.updateRow = !rowMatches(row, want)

	if len(exits) == 0 {
		return plan, nil
	}
	newest, err := newestExit(ctx, q, id)
	if err != nil {
		return foldPlan{}, err
	}
	for _, e := range exits {
		// ReadExits returns only lines with a parseable timestamp.
		ts, _ := time.Parse(time.RFC3339Nano, e.Timestamp)
		if ts.After(newest) {
			plan.newExits = append(plan.newExits, e)
		}
	}
	return plan, nil
}

// newestExit returns the latest stored exit time of id, or the zero time when
// there is none.
//
// The stored timestamps mix whole seconds with nanosecond fractions. Text order
// puts "…05Z" after "…05.1Z", so neither SQL MAX nor ORDER BY finds the latest
// within a second; the timestamps are parsed and compared here instead.
func newestExit(ctx context.Context, q *query.Queries, id string) (time.Time, error) {
	rows, err := q.GetExitHistory(ctx, id)
	if err != nil {
		return time.Time{}, fmt.Errorf("get exit history: %w", err)
	}
	var newest time.Time
	for _, r := range rows {
		ts, err := time.Parse(time.RFC3339Nano, r.Timestamp)
		if err != nil {
			continue
		}
		if ts.After(newest) {
			newest = ts
		}
	}
	return newest, nil
}

// rowMatches reports whether row holds exactly what want writes. The JSON is
// compared as text: both sides come from marshaling a model.CommandState, so
// equal states give equal text.
func rowMatches(row query.GetCommandStateRow, want query.UpdateCommandStateParams) bool {
	return row.State == want.State &&
		row.Exitcode == want.Exitcode &&
		row.Json == want.Json
}

func foldedRow(id string, file monstate.State) (query.UpdateCommandStateParams, error) {
	data, err := json.Marshal(&file.Detail)
	if err != nil {
		return query.UpdateCommandStateParams{}, err
	}
	return query.UpdateCommandStateParams{
		State:    string(file.State),
		Exitcode: nullableInt64(file.ExitCode),
		Json:     string(data),
		ID:       id,
	}, nil
}
