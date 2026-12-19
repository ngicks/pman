package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman"
)

// PrintHealthcheckRun reports res and err, the outcome of
// [pman.Service.HealthcheckRun], the way podman does: a passed probe prints
// nothing and returns nil; a failed probe prints the command's health status to
// out and returns an [*ExitCodeError] with code 1, which makes the process exit
// 1 without an error message. err is returned as it is, after the status of a
// recorded probe whose on-failure action failed.
func PrintHealthcheckRun(out io.Writer, res pman.HealthcheckRunResult, err error) error {
	if err != nil {
		if res.Recorded && !res.Passed {
			fmt.Fprintln(out, healthText(res.Status))
		}
		return err
	}
	if res.Passed {
		return nil
	}
	fmt.Fprintln(out, healthText(res.Status))
	return &ExitCodeError{Code: 1}
}

// health renders the health column of a listing from a command's health
// state, using "-" for a command that has none.
func health(h *model.HealthState) string {
	if h == nil {
		return "-"
	}
	return healthText(h.Status)
}

// healthText renders a health status, using "-" for the empty status.
func healthText(s model.HealthStatus) string {
	if s == "" {
		return "-"
	}
	return string(s)
}

// HealthcheckTimerNotes prints the healthcheck timers a verb's starts could
// not schedule to errOut as each failure arrives. A verb such as compose up can
// go on to wait for the health of a command whose timer is missing, so the
// warning cannot wait for the verb to end. Its Handle method is the handler of
// [pman.WithHealthcheckTimerFailureHandler].
//
// The starts of a compose project usually fail for the same reason (no
// service manager to talk to). The first failure of each distinct error is
// printed with that error. Print names the other commands that failed with
// it once the verb ends.
type HealthcheckTimerNotes struct {
	mu       sync.Mutex
	errOut   io.Writer
	progress ComposeProgress
	errs     []string
	byErr    map[string][]string
}

// NewHealthcheckTimerNotes returns notes that print to errOut. The zero
// HealthcheckTimerNotes prints nothing.
func NewHealthcheckTimerNotes(errOut io.Writer) *HealthcheckTimerNotes {
	return &HealthcheckTimerNotes{errOut: errOut}
}

// Above makes later warnings print above the live display of p rather than
// through it.
func (n *HealthcheckTimerNotes) Above(p ComposeProgress) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.progress = p
}

// Handle prints f unless an earlier failure had the same error. It is safe for
// concurrent use.
func (n *HealthcheckTimerNotes) Handle(_ context.Context, f pman.HealthcheckTimerFailure) {
	msg := f.Err.Error()
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.byErr == nil {
		n.byErr = make(map[string][]string)
	}
	ids, seen := n.byErr[msg]
	if slices.Contains(ids, f.CommandId) {
		return
	}
	n.byErr[msg] = append(ids, f.CommandId)
	if seen {
		return
	}
	n.errs = append(n.errs, msg)
	if n.errOut == nil {
		return
	}
	line := fmt.Sprintf("warning: %s\n", f)
	write := func() { _, _ = io.WriteString(n.errOut, line) }
	if p, ok := n.progress.(interruptible); ok {
		p.Interrupt(write)
		return
	}
	write()
}

// Print writes one warning line to errOut for each error that more than one
// command failed with, naming the commands Handle did not print.
func (n *HealthcheckTimerNotes) Print() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.errOut == nil {
		return
	}
	for _, msg := range n.errs {
		rest := n.byErr[msg][1:]
		switch len(rest) {
		case 0:
		case 1:
			fmt.Fprintf(n.errOut,
				"warning: the healthcheck timer of %s was not scheduled for the same reason\n",
				rest[0])
		default:
			fmt.Fprintf(n.errOut,
				"warning: the healthcheck timers of %s were not scheduled for the same reason\n",
				strings.Join(rest, ", "))
		}
	}
}
