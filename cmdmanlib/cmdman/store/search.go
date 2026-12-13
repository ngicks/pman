package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/store/gen/query"
	"github.com/ngicks/cmdman/common/model"
)

// SearchQuery selects commands by predicates over their config JSON, state JSON
// and plain columns. Build predicates from a [Field] with [Eq], [Has] and the
// other constructors in search_predicate.go.
//
// A command matches when it satisfies every predicate in Predicates and, for
// each group in AnyOf, at least one predicate of that group. The zero value
// matches every command. An empty AnyOf group matches no command.
type SearchQuery struct {
	Predicates []Predicate
	AnyOf      [][]Predicate
	// OrderBy defaults to [OrderByCreatedAt]. Ties are broken by ID ascending.
	OrderBy OrderKey
	Desc    bool
	// Limit caps the number of returned commands. Zero means no limit.
	Limit  int
	Offset int
}

// OrderKey names the column search results are sorted by.
type OrderKey string

const (
	OrderByCreatedAt OrderKey = "created_at"
	OrderByName      OrderKey = "name"
	OrderByID        OrderKey = "id"
)

// ErrInvalidSearchQuery is wrapped by every error [SearchQuery.Validate] returns.
var ErrInvalidSearchQuery = errors.New("invalid search query")

// SearchCommands returns the commands matching q, joined with their state.
func (s *Store) SearchCommands(ctx context.Context, q SearchQuery) ([]CommandEntry, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	groups, err := json.Marshal(q.wireGroups())
	if err != nil {
		return nil, fmt.Errorf("search commands: encode predicates: %w", err)
	}
	orderBy := q.OrderBy
	if orderBy == "" {
		orderBy = OrderByCreatedAt
	}
	limit := int64(q.Limit)
	if limit == 0 {
		// SQLite reads a negative LIMIT as no limit.
		limit = -1
	}
	rows, err := s.queries.SearchCommands(ctx, query.SearchCommandsParams{
		OrderBy:   string(orderBy),
		OrderDesc: q.Desc,
		Groups:    string(groups),
		RowOffset: int64(q.Offset),
		RowLimit:  limit,
	})
	if err != nil {
		return nil, fmt.Errorf("search commands: %w", err)
	}
	var entries []CommandEntry
	for _, r := range rows {
		e, err := newCommandEntry(
			r.ID, r.Name, r.Createdat, r.State, r.Exitcode, r.ConfigJson, r.StateJson,
		)
		if err != nil {
			return nil, fmt.Errorf("search commands: %s: %w", r.ID, err)
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// Validate reports whether q is well formed. Every error wraps
// [ErrInvalidSearchQuery].
func (q SearchQuery) Validate() error {
	for i, p := range q.Predicates {
		if err := p.validate(); err != nil {
			return fmt.Errorf("%w: predicates[%d]: %w", ErrInvalidSearchQuery, i, err)
		}
	}
	for i, g := range q.AnyOf {
		for j, p := range g {
			if err := p.validate(); err != nil {
				return fmt.Errorf("%w: any_of[%d][%d]: %w", ErrInvalidSearchQuery, i, j, err)
			}
		}
	}
	switch q.OrderBy {
	case "", OrderByCreatedAt, OrderByName, OrderByID:
	default:
		return fmt.Errorf("%w: unknown order key %q", ErrInvalidSearchQuery, q.OrderBy)
	}
	if q.Limit < 0 {
		return fmt.Errorf("%w: negative limit %d", ErrInvalidSearchQuery, q.Limit)
	}
	if q.Offset < 0 {
		return fmt.Errorf("%w: negative offset %d", ErrInvalidSearchQuery, q.Offset)
	}
	return nil
}

// wirePredicate is the per-predicate object schema/query/search.sql reads.
type wirePredicate struct {
	Doc   Doc    `json:"doc"`
	Path  string `json:"path"`
	Op    Op     `json:"op"`
	Value any    `json:"value,omitzero"`
}

// wireGroups lowers q into the AND-of-OR-groups the query evaluates: each
// top-level predicate becomes a group of its own. OpIn is lowered to OR-ed
// OpEq predicates, so the SQL never iterates a value list.
func (q SearchQuery) wireGroups() [][]wirePredicate {
	// Slices are never nil: json_each over a JSON null yields one row, which
	// would turn "no predicates" into a group that matches nothing.
	groups := make([][]wirePredicate, 0, len(q.Predicates)+len(q.AnyOf))
	for _, p := range q.Predicates {
		groups = append(groups, p.wire(make([]wirePredicate, 0, 1)))
	}
	for _, g := range q.AnyOf {
		group := make([]wirePredicate, 0, len(g))
		for _, p := range g {
			group = p.wire(group)
		}
		groups = append(groups, group)
	}
	return groups
}

func (p Predicate) wire(dst []wirePredicate) []wirePredicate {
	path := p.Field.jsonPath()
	if p.Op == OpIn {
		for _, v := range p.Values {
			dst = append(dst, wirePredicate{Doc: p.Field.doc, Path: path, Op: OpEq, Value: v})
		}
		return dst
	}
	return append(dst, wirePredicate{Doc: p.Field.doc, Path: path, Op: p.Op, Value: p.Value})
}

func newCommandEntry(
	id string,
	name sql.NullString,
	createdAt, state string,
	exitCode sql.NullInt64,
	configJSON, stateJSON string,
) (CommandEntry, error) {
	e := CommandEntry{
		ID:        id,
		Name:      name.String,
		CreatedAt: createdAt,
		State:     model.EventType(state),
	}
	if exitCode.Valid {
		e.ExitCode = new(int(exitCode.Int64))
	}
	e.ConfigJSON = &model.CommandConfig{}
	if err := json.Unmarshal([]byte(configJSON), e.ConfigJSON); err != nil {
		return CommandEntry{}, fmt.Errorf("decode config: %w", err)
	}
	e.ConfigJSON.BackfillDefaults()
	e.StateJSON = &model.CommandState{}
	if err := json.Unmarshal([]byte(stateJSON), e.StateJSON); err != nil {
		return CommandEntry{}, fmt.Errorf("decode state: %w", err)
	}
	return e, nil
}
