package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/store/gen/query"
	"github.com/ngicks/cmdman/common/model"
)

// InsertCommandConfig inserts a new CommandConfig row.
func (s *Store) InsertCommandConfig(id, name string, cfg *model.CommandConfig) error {
	params, err := insertCommandConfigParams(id, name, cfg)
	if err != nil {
		return err
	}
	return s.queries.InsertCommandConfig(context.Background(), params)
}

func insertCommandConfigParams(
	id, name string,
	cfg *model.CommandConfig,
) (query.InsertCommandConfigParams, error) {
	data, err := json.Marshal(cfg)
	if err != nil {
		return query.InsertCommandConfigParams{}, err
	}
	return query.InsertCommandConfigParams{
		ID:        id,
		Name:      nullableString(name),
		Createdat: time.Now().UTC().Format(time.RFC3339),
		Json:      string(data),
	}, nil
}

// ResolveIDByName returns the ID of the command named exactly name, or
// sql.ErrNoRows when no command carries that name. Unlike ResolveID it never
// falls back to matching IDs, so a name that happens to prefix an ID does not
// resolve to that command.
func (s *Store) ResolveIDByName(name string) (string, error) {
	return s.queries.ResolveIDByName(context.Background(), name)
}

// CommandName returns the name of the command with exactly id, or "" when the
// command has no name. It returns sql.ErrNoRows when no command has that id.
func (s *Store) CommandName(id string) (string, error) {
	row, err := s.queries.GetCommandConfig(context.Background(), id)
	if err != nil {
		return "", err
	}
	return row.Name.String, nil
}

// GetCommandConfig retrieves a CommandConfig by exact name, exact ID, or ID prefix.
// If the input matches multiple commands by prefix, an error is returned.
func (s *Store) GetCommandConfig(
	idOrName string,
) (id, name string, cfg *model.CommandConfig, err error) {
	resolvedID, err := s.ResolveID(idOrName)
	if err != nil {
		return "", "", nil, err
	}
	row, err := s.queries.GetCommandConfig(context.Background(), resolvedID)
	if err != nil {
		return "", "", nil, err
	}
	id = row.ID
	if row.Name.Valid {
		name = row.Name.String
	}
	cfg = &model.CommandConfig{}
	if err := json.Unmarshal([]byte(row.Json), cfg); err != nil {
		return "", "", nil, err
	}
	cfg.BackfillDefaults()
	return id, name, cfg, nil
}

// ErrCommandNotFound reports that no command matches a name, an id or an id
// prefix, or that the command an id named has no record any more.
var ErrCommandNotFound = errors.New("no command found")

// ResolveID resolves an ID prefix or exact name to a full command ID.
// If the input matches multiple commands by prefix, an error is returned.
func (s *Store) ResolveID(idOrName string) (string, error) {
	ctx := context.Background()
	if id, err := s.queries.ResolveIDByName(ctx, idOrName); err == nil {
		return id, nil
	}
	if id, err := s.queries.ResolveIDByID(ctx, idOrName); err == nil {
		return id, nil
	}

	matches, err := s.queries.ResolveIDByPrefix(ctx, idOrName)
	if err != nil {
		return "", err
	}

	switch len(matches) {
	case 0:
		return "", fmt.Errorf("%w matching %q", ErrCommandNotFound, idOrName)
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("ambiguous ID prefix %q matches %d commands", idOrName, len(matches))
	}
}

func nullableString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}
