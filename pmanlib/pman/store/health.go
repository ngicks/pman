package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman/store/gen/query"
)

// GetCommandHealth returns the stored health of command id, or nil when no
// healthcheck run has recorded any. The stored state may belong to an earlier
// run of the command; the caller checks [model.HealthState.BelongsTo].
func (s *Store) GetCommandHealth(ctx context.Context, id string) (*model.HealthState, error) {
	return getCommandHealth(ctx, s.queries, id)
}

// ListCommandHealth returns the stored health of every command that has one,
// keyed by command id.
func (s *Store) ListCommandHealth(ctx context.Context) (map[string]*model.HealthState, error) {
	rows, err := s.queries.ListCommandHealth(ctx)
	if err != nil {
		return nil, fmt.Errorf("list command health: %w", err)
	}
	out := make(map[string]*model.HealthState, len(rows))
	for _, r := range rows {
		var h model.HealthState
		if err := json.Unmarshal([]byte(r.Json), &h); err != nil {
			return nil, fmt.Errorf("decode health of %s: %w", r.ID, err)
		}
		out[r.ID] = &h
	}
	return out, nil
}

// UpdateCommandHealth replaces the stored health of command id with what
// update returns for the stored one, nil when there is none. The read, update
// and write happen in one transaction that holds the database's write lock
// from its start, so concurrent updates of one command apply one after the
// other and none is lost. An error from update rolls the transaction back and
// is returned as it is.
//
// prev is what update received and next what it returned. A command without a
// record fails the update.
func (s *Store) UpdateCommandHealth(
	ctx context.Context,
	id string,
	update func(prev *model.HealthState) (*model.HealthState, error),
) (prev, next *model.HealthState, err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer conn.Close()
	// IMMEDIATE for the reason applyFold gives: a deferred transaction that
	// reads and then writes fails at once with SQLITE_BUSY when another
	// process committed in between, and probes of one command may overlap.
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return nil, nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()

	q := query.New(conn)
	if _, err := q.GetCommandConfig(ctx, id); errors.Is(err, sql.ErrNoRows) {
		return nil, nil, fmt.Errorf("%w: %s", ErrCommandNotFound, id)
	} else if err != nil {
		return nil, nil, fmt.Errorf("get command config: %w", err)
	}
	prev, err = getCommandHealth(ctx, q, id)
	if err != nil {
		return nil, nil, err
	}
	next, err = update(prev)
	if err != nil {
		return nil, nil, err
	}
	if next == nil {
		return nil, nil, errors.New("update command health: update returned no health")
	}
	data, err := json.Marshal(next)
	if err != nil {
		return nil, nil, err
	}
	if err := q.UpsertCommandHealth(ctx, query.UpsertCommandHealthParams{
		ID:            id,
		Status:        string(next.Status),
		Failingstreak: int64(next.FailingStreak),
		Json:          string(data),
	}); err != nil {
		return nil, nil, fmt.Errorf("write command health: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return nil, nil, err
	}
	committed = true
	return prev, next, nil
}

func getCommandHealth(
	ctx context.Context,
	q *query.Queries,
	id string,
) (*model.HealthState, error) {
	row, err := q.GetCommandHealth(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get command health: %w", err)
	}
	var h model.HealthState
	if err := json.Unmarshal([]byte(row.Json), &h); err != nil {
		return nil, fmt.Errorf("decode health of %s: %w", id, err)
	}
	return &h, nil
}
