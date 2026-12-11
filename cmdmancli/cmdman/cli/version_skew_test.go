package cli_test

import (
	"strings"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/cmdmancli/cmdman/cli"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman"
)

func TestVersionSkewNotesPrintsEachSkewOnce(t *testing.T) {
	var notes cli.VersionSkewNotes
	older := func(id string) cmdman.VersionSkew {
		return cmdman.VersionSkew{
			CommandId:             id,
			LibraryVersion:        "v0.1.3",
			MonitorLibraryVersion: "v0.1.2",
			MonitorBinaryVersion:  "v0.1.2",
		}
	}
	notes.Handle(t.Context(), older("a"))
	notes.Handle(t.Context(), older("b"))
	notes.Handle(t.Context(), cmdman.VersionSkew{
		CommandId:      "c",
		LibraryVersion: "v0.1.3",
		Unreported:     true,
	})

	var out strings.Builder
	notes.Print(&out)
	assert.Equal(t, out.String(),
		"warning: "+older("a").String()+"\n"+
			"warning: the monitor of c does not report its version; pmon is likely"+
			" older than this cmdman (cmdmanlib v0.1.3)\n")
}
