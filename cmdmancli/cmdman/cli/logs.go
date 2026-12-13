package cli

import (
	"io"

	"github.com/ngicks/cmdman/cmdmanlib/pkg/stdcopy"
	"github.com/ngicks/cmdman/common/logdriver"
)

// RenderLogs copies structured log records to stdout and stderr.
func RenderLogs(stdout, stderr io.Writer, records <-chan logdriver.Record) error {
	return stdcopy.Copy(stdout, stderr, records)
}
