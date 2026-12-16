package cli

import (
	"io"

	"github.com/ngicks/pman/common/logdriver"
	"github.com/ngicks/pman/pmanlib/pkg/stdcopy"
)

// RenderLogs copies structured log records to stdout and stderr.
func RenderLogs(stdout, stderr io.Writer, records <-chan logdriver.Record) error {
	return stdcopy.Copy(stdout, stderr, records)
}
