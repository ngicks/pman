package monstate_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"
	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/cmdman/common/monstate"
)

func TestReadStateMissing(t *testing.T) {
	_, err := monstate.ReadState(t.TempDir())
	assert.Assert(t, errors.Is(err, fs.ErrNotExist), "err = %v", err)
}

func TestWriteStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	code := 3
	want := monstate.State{
		State:    model.EventTypeExited,
		ExitCode: &code,
		Detail: model.CommandState{
			MonitorPID:   42,
			SocketPath:   "/run/x/pmon.sock",
			StartedAt:    "2026-12-10T09:00:00Z",
			RestartCount: 1,
		},
	}
	assert.NilError(t, monstate.WriteState(dir, want))

	got, err := monstate.ReadState(dir)
	assert.NilError(t, err)
	want.Version = monstate.Version
	assert.DeepEqual(t, got, want)
}

func TestWriteStateNullExitCode(t *testing.T) {
	dir := t.TempDir()
	assert.NilError(t, monstate.WriteState(dir, monstate.State{State: model.EventTypeRunning}))
	b, err := os.ReadFile(filepath.Join(dir, monstate.StateFileName))
	assert.NilError(t, err)
	assert.Assert(t, strings.Contains(string(b), `"exit_code":null`), "state.json = %s", b)
}

func TestWriteStateReplacesAtomically(t *testing.T) {
	dir := t.TempDir()
	for i := range 20 {
		assert.NilError(t, monstate.WriteState(dir, monstate.State{
			State:  model.EventTypeRunning,
			Detail: model.CommandState{RestartCount: i},
		}))
		got, err := monstate.ReadState(dir)
		assert.NilError(t, err)
		assert.Equal(t, got.Detail.RestartCount, i)
	}

	entries, err := os.ReadDir(dir)
	assert.NilError(t, err)
	assert.Equal(t, len(entries), 1, "no temporary file is left behind")
	assert.Equal(t, entries[0].Name(), monstate.StateFileName)
}

func TestWriteStateConcurrentReadsSeeWholeFiles(t *testing.T) {
	dir := t.TempDir()
	assert.NilError(t, monstate.WriteState(dir, monstate.State{State: model.EventTypeRunning}))

	const rounds = 200
	var g errgroup.Group
	g.Go(func() error {
		for i := range rounds {
			err := monstate.WriteState(dir, monstate.State{
				State:  model.EventTypeRunning,
				Detail: model.CommandState{RestartCount: i, Error: strings.Repeat("x", i*64)},
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	g.Go(func() error {
		for range rounds {
			s, err := monstate.ReadState(dir)
			if err != nil {
				return err
			}
			if len(s.Detail.Error) != s.Detail.RestartCount*64 {
				return fmt.Errorf("mixed state: %d bytes for round %d",
					len(s.Detail.Error), s.Detail.RestartCount)
			}
		}
		return nil
	})
	assert.NilError(t, g.Wait())
}

func TestReadStateIgnoresLeftoverTempFile(t *testing.T) {
	dir := t.TempDir()
	assert.NilError(t, monstate.WriteState(dir, monstate.State{State: model.EventTypeRunning}))
	leftover := filepath.Join(dir, "."+monstate.StateFileName+".123.tmp")
	assert.NilError(t, os.WriteFile(leftover, []byte(`{"version":1,"sta`), 0o600))

	got, err := monstate.ReadState(dir)
	assert.NilError(t, err)
	assert.Equal(t, got.State, model.EventTypeRunning)

	assert.NilError(t, monstate.WriteState(dir, monstate.State{State: model.EventTypeExited}))
	got, err = monstate.ReadState(dir)
	assert.NilError(t, err)
	assert.Equal(t, got.State, model.EventTypeExited)
}

func TestReadStateRejectsOtherVersion(t *testing.T) {
	dir := t.TempDir()
	assert.NilError(t, os.WriteFile(
		filepath.Join(dir, monstate.StateFileName),
		[]byte(`{"version":2,"state":"running"}`),
		0o600,
	))
	_, err := monstate.ReadState(dir)
	assert.Assert(t, errors.Is(err, monstate.ErrUnsupportedVersion), "err = %v", err)
}

func TestReadExitsMissing(t *testing.T) {
	exits, err := monstate.ReadExits(t.TempDir(), time.Time{})
	assert.NilError(t, err)
	assert.Equal(t, len(exits), 0)
}

func TestReadExitsAfter(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	all := []monstate.Exit{
		monstate.NewExit(base, 0),
		monstate.NewExit(base.Add(500*time.Millisecond), 1),
		monstate.NewExit(base.Add(time.Second), 2),
	}
	for _, e := range all {
		assert.NilError(t, monstate.AppendExit(dir, e))
	}
	assert.Equal(t, all[1].Timestamp, "2026-12-10T09:00:00.500000000Z")

	got, err := monstate.ReadExits(dir, time.Time{})
	assert.NilError(t, err)
	assert.DeepEqual(t, got, all)

	got, err = monstate.ReadExits(dir, base)
	assert.NilError(t, err)
	assert.DeepEqual(t, got, all[1:])

	got, err = monstate.ReadExits(dir, base.Add(999*time.Millisecond))
	assert.NilError(t, err)
	assert.DeepEqual(t, got, all[2:])

	got, err = monstate.ReadExits(dir, base.Add(time.Second))
	assert.NilError(t, err)
	assert.Equal(t, len(got), 0)
}

func TestReadExitsAcceptsSecondPrecision(t *testing.T) {
	dir := t.TempDir()
	assert.NilError(t, monstate.AppendExit(
		dir,
		monstate.Exit{Timestamp: "2026-12-10T09:00:01Z", ExitCode: 4},
	))
	got, err := monstate.ReadExits(dir, time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC))
	assert.NilError(t, err)
	assert.DeepEqual(t, got, []monstate.Exit{{Timestamp: "2026-12-10T09:00:01Z", ExitCode: 4}})
}

func TestReadExitsIgnoresTornLastLine(t *testing.T) {
	dir := t.TempDir()
	first := monstate.NewExit(time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC), 0)
	assert.NilError(t, monstate.AppendExit(dir, first))
	appendRaw(t, dir, `{"timestamp":"2026-12-10T09:00:0`)

	got, err := monstate.ReadExits(dir, time.Time{})
	assert.NilError(t, err)
	assert.DeepEqual(t, got, []monstate.Exit{first})

	second := monstate.NewExit(time.Date(2026, 12, 10, 9, 0, 5, 0, time.UTC), 7)
	assert.NilError(t, monstate.AppendExit(dir, second))
	got, err = monstate.ReadExits(dir, time.Time{})
	assert.NilError(t, err)
	assert.DeepEqual(t, got, []monstate.Exit{first, second})
}

func appendRaw(t *testing.T, dir, s string) {
	t.Helper()
	f, err := os.OpenFile(
		filepath.Join(dir, monstate.ExitsFileName),
		os.O_WRONLY|os.O_APPEND|os.O_CREATE,
		0o600,
	)
	assert.NilError(t, err)
	_, err = f.WriteString(s)
	assert.NilError(t, err)
	assert.NilError(t, f.Close())
}
