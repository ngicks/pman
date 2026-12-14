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
	// ExitCode and Detail are the exit code and the detail of the state.json
	// the fold read. Both are nil when there was no state.json.
	ExitCode *int
	Detail   *model.CommandState
	// Advanced reports that the fold changed the state row or recorded exits.
	Advanced bool
}

// FoldMonitorFiles copies the state files the monitor of command id keeps in
// commandDir into the store. The files are the truth and the store is a copy:
// the CommandState row is overwritten with state.json, and every exits.jsonl
// line whose timestamp is not the instant of a stored exit of id is recorded
// with its timestamp verbatim. Both happen in one transaction, and a repeated
// fold changes nothing.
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
	file, want, err := readFoldFiles(id, commandDir)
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
		return foldResult(file, false), nil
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
		return foldResult(file, false), nil
	}

	res, err := s.applyFold(ctx, id, commandDir)
	if err != nil {
		return FoldResult{}, fmt.Errorf("fold %s: %w", id, err)
	}
	return res, nil
}

// readFoldFiles reads state.json of commandDir and the row it folds into.
//
// The monitor appends the exit line before it replaces state.json, so reading
// state.json ahead of exits.jsonl sees no state newer than the exits read next.
func readFoldFiles(
	id, commandDir string,
) (monstate.State, query.UpdateCommandStateParams, error) {
	file, err := monstate.ReadState(commandDir)
	if err != nil {
		return monstate.State{}, query.UpdateCommandStateParams{}, err
	}
	want, err := foldedRow(id, file)
	if err != nil {
		return monstate.State{}, query.UpdateCommandStateParams{}, err
	}
	return file, want, nil
}

func foldResult(file monstate.State, advanced bool) FoldResult {
	return FoldResult{
		State:    file.State,
		ExitCode: file.ExitCode,
		Detail:   &file.Detail,
		Advanced: advanced,
	}
}

// applyFold reads the state files again inside a write transaction, plans the
// fold of what it read and applies it.
//
// The files read ahead of the transaction may be outdated by the time it
// holds the write lock: another process may have folded a newer state.json
// meanwhile, and writing the older content over it would bring a finished run
// back. Only a read under the write lock is safe to write.
//
// The transaction begins IMMEDIATE: a deferred one that reads first and then
// writes fails with SQLITE_BUSY, without waiting for the busy timeout, when
// another connection committed in between, and several processes fold the same
// command at once.
func (s *Store) applyFold(ctx context.Context, id, commandDir string) (FoldResult, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return FoldResult{}, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return FoldResult{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()

	q := query.New(conn)
	file, want, err := readFoldFiles(id, commandDir)
	if errors.Is(err, fs.ErrNotExist) {
		row, err := q.GetCommandState(ctx, id)
		if err != nil {
			return FoldResult{}, err
		}
		return FoldResult{State: model.EventType(row.State)}, nil
	}
	if err != nil {
		return FoldResult{}, err
	}
	exits, err := monstate.ReadExits(commandDir, time.Time{})
	if err != nil {
		return FoldResult{}, err
	}

	plan, err := planFold(ctx, q, id, want, exits)
	if err != nil {
		return FoldResult{}, err
	}
	if plan.updateRow {
		if err := q.UpdateCommandState(ctx, want); err != nil {
			return FoldResult{}, fmt.Errorf("update state: %w", err)
		}
	}
	for _, e := range plan.newExits {
		if err := q.InsertCommandExitCode(ctx, query.InsertCommandExitCodeParams{
			ID:        id,
			Timestamp: e.Timestamp,
			Exitcode:  int64(e.ExitCode),
		}); err != nil {
			return FoldResult{}, fmt.Errorf("insert exit: %w", err)
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return FoldResult{}, err
	}
	committed = true
	return foldResult(file, !plan.empty()), nil
}

type foldPlan struct {
	updateRow bool
	newExits  []monstate.Exit
}

func (p foldPlan) empty() bool {
	return !p.updateRow && len(p.newExits) == 0
}

// planFold compares the store with want and exits.
//
// An exit line is new unless a stored exit of id, or an earlier line, has the
// same instant. Comparing instants rather than picking lines later than the
// newest stored exit keeps the exit of a run that ended after a backwards step
// of the wall clock.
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
	stored, err := storedExitInstants(ctx, q, id)
	if err != nil {
		return foldPlan{}, err
	}
	for _, e := range exits {
		// ReadExits returns only lines with a parseable timestamp.
		ts, _ := time.Parse(time.RFC3339Nano, e.Timestamp)
		if _, ok := stored[ts.UnixNano()]; ok {
			continue
		}
		stored[ts.UnixNano()] = struct{}{}
		plan.newExits = append(plan.newExits, e)
	}
	return plan, nil
}

// storedExitInstants returns the stored exit times of id as Unix nanoseconds.
//
// The stored timestamps mix whole seconds with nanosecond fractions, so the
// text of two equal instants can differ; the timestamps are parsed and compared
// as instants instead.
func storedExitInstants(
	ctx context.Context,
	q *query.Queries,
	id string,
) (map[int64]struct{}, error) {
	rows, err := q.GetExitHistory(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get exit history: %w", err)
	}
	instants := make(map[int64]struct{}, len(rows))
	for _, r := range rows {
		ts, err := time.Parse(time.RFC3339Nano, r.Timestamp)
		if err != nil {
			continue
		}
		instants[ts.UnixNano()] = struct{}{}
	}
	return instants, nil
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
