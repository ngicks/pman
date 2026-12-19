package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"
	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/common/config"
	"github.com/ngicks/pman/common/model"
)

func insertHealthTestCommand(t *testing.T, st *Store, id string) {
	t.Helper()
	cfg := &model.CommandConfig{
		Argv:            []string{"/bin/true"},
		Dir:             "/tmp",
		Env:             testEnv(),
		RestartPolicy:   model.RestartPolicyNo,
		ScrollbackBytes: config.DefaultScrollbackBytes,
		LogDriver:       model.DefaultLogDriver,
		CommandDir:      "/tmp/cmd/" + id,
	}
	assert.NilError(t, st.InsertCommandConfig(id, "", cfg))
	assert.NilError(t, st.InsertCommandState(id, model.EventTypeRunning, &model.CommandState{}))
}

func bumpStreak(prev *model.HealthState) (*model.HealthState, error) {
	next := &model.HealthState{Status: model.HealthStatusStarting, RunStartedAt: "run"}
	if prev != nil {
		next.FailingStreak = prev.FailingStreak
	}
	next.FailingStreak++
	return next, nil
}

func TestCommandHealthReadModifyWrite(t *testing.T) {
	st := testStore(t)
	ctx := t.Context()
	insertHealthTestCommand(t, st, "h-1")

	got, err := st.GetCommandHealth(ctx, "h-1")
	assert.NilError(t, err)
	assert.Assert(t, got == nil)

	prev, next, err := st.UpdateCommandHealth(ctx, "h-1", bumpStreak)
	assert.NilError(t, err)
	assert.Assert(t, prev == nil)
	assert.Equal(t, next.FailingStreak, 1)

	prev, next, err = st.UpdateCommandHealth(ctx, "h-1", bumpStreak)
	assert.NilError(t, err)
	assert.Equal(t, prev.FailingStreak, 1)
	assert.Equal(t, next.FailingStreak, 2)

	got, err = st.GetCommandHealth(ctx, "h-1")
	assert.NilError(t, err)
	assert.DeepEqual(t, got, next)

	all, err := st.ListCommandHealth(ctx)
	assert.NilError(t, err)
	assert.DeepEqual(t, all, map[string]*model.HealthState{"h-1": next})
}

func TestCommandHealthUpdateErrorRollsBack(t *testing.T) {
	st := testStore(t)
	ctx := t.Context()
	insertHealthTestCommand(t, st, "h-1")
	_, _, err := st.UpdateCommandHealth(ctx, "h-1", bumpStreak)
	assert.NilError(t, err)

	errUpdate := errors.New("boom")
	_, _, err = st.UpdateCommandHealth(ctx, "h-1",
		func(*model.HealthState) (*model.HealthState, error) { return nil, errUpdate })
	assert.Assert(t, errors.Is(err, errUpdate), "err = %v", err)

	got, err := st.GetCommandHealth(ctx, "h-1")
	assert.NilError(t, err)
	assert.Equal(t, got.FailingStreak, 1)
}

func TestCommandHealthUpdateUnknownCommand(t *testing.T) {
	st := testStore(t)
	_, _, err := st.UpdateCommandHealth(t.Context(), "nope", bumpStreak)
	assert.Assert(t, errors.Is(err, ErrCommandNotFound), "err = %v", err)
}

// Two processes probing one command at once each open the database on their
// own. Holding the write lock from the read to the write keeps either from
// overwriting the other's streak.
func TestCommandHealthConcurrentUpdates(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	open := func() *Store {
		st, err := OpenStore(t.Context(), dbPath, true)
		assert.NilError(t, err)
		t.Cleanup(func() { st.Close() })
		return st
	}
	a, b := open(), open()
	insertHealthTestCommand(t, a, "h-1")

	// The first update holds the transaction open until the second has had
	// time to start, so the two overlap.
	slow := func(prev *model.HealthState) (*model.HealthState, error) {
		time.Sleep(100 * time.Millisecond)
		return bumpStreak(prev)
	}
	const rounds = 5
	var g errgroup.Group
	for _, st := range []*Store{a, b} {
		g.Go(func() error {
			for range rounds {
				if _, _, err := st.UpdateCommandHealth(
					context.Background(), "h-1", slow,
				); err != nil {
					return err
				}
			}
			return nil
		})
	}
	assert.NilError(t, g.Wait())

	got, err := a.GetCommandHealth(t.Context(), "h-1")
	assert.NilError(t, err)
	assert.Equal(t, got.FailingStreak, 2*rounds)
}

func TestDeleteCommandDropsHealth(t *testing.T) {
	st := testStore(t)
	ctx := t.Context()
	insertHealthTestCommand(t, st, "h-1")
	_, _, err := st.UpdateCommandHealth(ctx, "h-1", bumpStreak)
	assert.NilError(t, err)

	assert.NilError(t, st.DeleteCommand("h-1"))

	all, err := st.ListCommandHealth(ctx)
	assert.NilError(t, err)
	assert.Equal(t, len(all), 0)
}
