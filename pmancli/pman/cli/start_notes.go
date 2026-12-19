package cli

import (
	"io"

	"github.com/ngicks/pman/pmanlib/pman"
)

// StartNotes collects the warnings the starts of a verb observe besides their
// results: monitor version skews, printed once the verb ends, and healthcheck
// timers that could not be scheduled, printed as they arrive.
type StartNotes struct {
	errOut io.Writer
	skews  VersionSkewNotes
	timers *HealthcheckTimerNotes
}

// NewStartNotes returns notes that print to errOut.
func NewStartNotes(errOut io.Writer) *StartNotes {
	return &StartNotes{errOut: errOut, timers: NewHealthcheckTimerNotes(errOut)}
}

// ServiceOptions returns the options that hand the observations of a
// [pman.Service] to n.
func (n *StartNotes) ServiceOptions() []pman.ServiceOption {
	return []pman.ServiceOption{
		pman.WithVersionSkewHandler(n.skews.Handle),
		pman.WithHealthcheckTimerFailureHandler(n.timers.Handle),
	}
}

// Above makes warnings printed while the verb runs go above the live display
// of p.
func (n *StartNotes) Above(p ComposeProgress) {
	n.timers.Above(p)
}

// Print writes the warnings left for the end of the verb.
func (n *StartNotes) Print() {
	n.skews.Print(n.errOut)
	n.timers.Print()
}
