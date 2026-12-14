package cmdman

import (
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/eventlog"
	"github.com/ngicks/cmdman/common/model"
)

// A command another process removed takes its exit code along. The exit event
// the monitor appended before the removal still carries it.
func TestAwaitExitEvent(t *testing.T) {
	t.Run("exit event arrives", func(t *testing.T) {
		events := make(chan eventlog.Record, 2)
		events <- eventlog.Record{Event: model.Event{Type: model.EventTypeRunning}}
		events <- eventlog.Record{Event: model.Event{
			Type: model.EventTypeExited, ExitCode: new(7),
		}}
		got := awaitExitEvent(t.Context(), events, nil, time.Second)
		assert.DeepEqual(t, got, new(7))
	})

	t.Run("no event keeps the last exit", func(t *testing.T) {
		events := make(chan eventlog.Record)
		got := awaitExitEvent(t.Context(), events, new(2), 50*time.Millisecond)
		assert.DeepEqual(t, got, new(2))
	})

	t.Run("no subscription", func(t *testing.T) {
		assert.Assert(t, awaitExitEvent(t.Context(), nil, nil, time.Second) == nil)
	})
}
