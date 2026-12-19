package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/ngicks/pman/common/logdriver"
	"github.com/ngicks/pman/pmanlib/pman"
	"github.com/ngicks/pman/pmanlib/pman/compose"
)

// PrintComposeLogs consumes log messages from compose.Service.Logs and writes
// each line to out (stdout) or errOut (stderr) by stream, prefixed with the log
// timestamp and originating compose command name. It returns the first write
// error.
func PrintComposeLogs(out, errOut io.Writer, msgs <-chan compose.LogMessage) error {
	for msg := range msgs {
		w := out
		if msg.Record.Line.Stream == logdriver.StreamStderr {
			w = errOut
		}
		if w == nil {
			continue
		}
		line := msg.Record.Line.Line
		if _, err := fmt.Fprintf(
			w,
			"%s %s |%s",
			formatLogTime(msg.Record.Line.Time),
			msg.Command,
			line,
		); err != nil {
			return fmt.Errorf("write logs for command %q: %w", msg.Command, err)
		}
		if len(line) > 0 && line[len(line)-1] != '\n' {
			if _, err := fmt.Fprintln(w); err != nil {
				return fmt.Errorf("write logs for command %q: %w", msg.Command, err)
			}
		}
	}
	return nil
}

// composeLsRow and composePsRow are the data models for the compose ls / ps
// tables and their user --format. Each embeds the original input row (so its
// fields and {{json .}} keep working) and adds the table layout via tableMeta
// (.W, .Win), which is json:"-".
type composeLsRow struct {
	compose.ProjectSummary
	tableMeta
}

type composePsRow struct {
	compose.CommandStatus
	tableMeta
}

// DefaultComposeLsRowFormat and DefaultComposePsRowFormat render one row of the
// built-in compose ls / compose ps tables: each column is laid out with "cell"
// against the width the model already measured, and the trailing column runs
// through "fit". They are ordinary per-row templates — the direct and compose
// subcommands share the exact same template functions.
const (
	DefaultComposeLsRowFormat = `{{- cell .Project .W.Project -}}
{{- cell (printf "%d" .Commands) .W.Commands -}}
{{- cell (printf "%d" .Running) .W.Running -}}
{{- cell (printf "%d" .Exited) .W.Exited -}}
{{- cell (printf "%d" .Failed) .W.Failed -}}
{{- cell (printf "%d" .Intermediates) .W.Intermediates -}}
{{- cell .WorkDir .W.WorkDir -}}
{{- fit .ComposeFile .Win .W.Used -}}`

	DefaultComposePsRowFormat = `{{- cell (or .Command "-") .W.Command -}}
{{- cell (shortID .ID) .W.ID -}}
{{- cell .Name .W.Name -}}
{{- cell (or .Intermediate "-") .W.Kind -}}
{{- cell (or .Owner "-") .W.Owner -}}
{{- cell (printf "%v" .State) .W.State -}}
{{- cell (exitCode .ExitCode) .W.Code -}}
{{- cell (healthStatus .Health) .W.Health -}}
{{- cell (or .Status "-") .W.Status -}}
{{- cell .Bell .W.Bell -}}
{{- cell (or .Detail "-") .W.Detail -}}
{{- cell (title .Title) .W.Title -}}
{{- fit (join " " .Argv) .Win .W.Used -}}`
)

// Bell renders the bell column; see composeStatusRow.Bell.
func (r composePsRow) Bell() string { return bellMark(r.BellUnread) }

// RenderComposeProjects renders the compose ls output. format selects the
// layout:
//   - "" or "table": the default width-aware aligned table.
//   - "json": an indented JSON array of project summaries.
//   - anything else: a Go text/template applied per project summary.
func RenderComposeProjects(out io.Writer, summaries []compose.ProjectSummary, format string) error {
	if format == "json" {
		return renderJSONArray(out, summaries)
	}

	w := measureComposeLs(summaries)
	meta := tableMeta{W: w, Win: terminalWidth(out)}
	rows := make([]composeLsRow, len(summaries))
	for i, s := range summaries {
		rows[i] = composeLsRow{ProjectSummary: s, tableMeta: meta}
	}

	if format == "" || format == "table" {
		fmt.Fprintln(out, cell("PROJECT", w["Project"])+cell("COMMANDS", w["Commands"])+
			cell("RUNNING", w["Running"])+cell("EXITED", w["Exited"])+
			cell("FAILED", w["Failed"])+cell("INTERMEDIATES", w["Intermediates"])+
			cell("WORKDIR", w["WorkDir"])+"FILE")
		format = DefaultComposeLsRowFormat
	}
	return renderTemplate(out, rows, format)
}

func measureComposeLs(summaries []compose.ProjectSummary) map[string]int {
	w := map[string]int{
		"Project":       width("PROJECT"),
		"Commands":      width("COMMANDS"),
		"Running":       width("RUNNING"),
		"Exited":        width("EXITED"),
		"Failed":        width("FAILED"),
		"Intermediates": width("INTERMEDIATES"),
		"WorkDir":       width("WORKDIR"),
	}
	for _, s := range summaries {
		w["Project"] = max(w["Project"], width(s.Project))
		w["Commands"] = max(w["Commands"], width(fmt.Sprintf("%d", s.Commands)))
		w["Running"] = max(w["Running"], width(fmt.Sprintf("%d", s.Running)))
		w["Exited"] = max(w["Exited"], width(fmt.Sprintf("%d", s.Exited)))
		w["Failed"] = max(w["Failed"], width(fmt.Sprintf("%d", s.Failed)))
		w["Intermediates"] = max(
			w["Intermediates"], width(fmt.Sprintf("%d", s.Intermediates)))
		w["WorkDir"] = max(w["WorkDir"], width(s.WorkDir))
	}
	w["Used"] = w["Project"] + w["Commands"] + w["Running"] + w["Exited"] +
		w["Failed"] + w["Intermediates"] + w["WorkDir"] + 7*len(columnGap)
	return w
}

// RenderComposePs renders the compose ps output. format selects the layout:
//   - "" or "table": the default width-aware aligned table.
//   - "json": an indented JSON array of command statuses.
//   - anything else: a Go text/template applied per command status.
func RenderComposePs(out io.Writer, statuses []compose.CommandStatus, format string) error {
	if format == "json" {
		return renderJSONArray(out, statuses)
	}

	w := measureComposePs(statuses)
	meta := tableMeta{W: w, Win: terminalWidth(out)}
	rows := make([]composePsRow, len(statuses))
	for i, s := range statuses {
		rows[i] = composePsRow{CommandStatus: s, tableMeta: meta}
	}

	if format == "" || format == "table" {
		fmt.Fprintln(out, cell("COMMAND", w["Command"])+cell("ID", w["ID"])+
			cell("NAME", w["Name"])+cell("KIND", w["Kind"])+cell("OWNER", w["Owner"])+
			cell("STATE", w["State"])+
			cell("EXIT CODE", w["Code"])+cell("HEALTH", w["Health"])+
			cell("STATUS", w["Status"])+
			cell("BELL", w["Bell"])+cell("DETAIL", w["Detail"])+
			cell("TITLE", w["Title"])+"ARGV")
		format = DefaultComposePsRowFormat
	}
	return renderTemplate(out, rows, format)
}

func measureComposePs(statuses []compose.CommandStatus) map[string]int {
	w := map[string]int{
		"Command": width("COMMAND"),
		"ID":      width("ID"),
		"Name":    width("NAME"),
		"Kind":    width("KIND"),
		"Owner":   width("OWNER"),
		"State":   width("STATE"),
		"Code":    width("EXIT CODE"),
		"Health":  width("HEALTH"),
		"Status":  width("STATUS"),
		"Detail":  width("DETAIL"),
		"Bell":    width("BELL"),
		"Title":   width("TITLE"),
	}
	for _, s := range statuses {
		w["Command"] = max(w["Command"], width(s.Command))
		w["ID"] = max(w["ID"], width(shortID(s.ID)))
		w["Name"] = max(w["Name"], width(s.Name))
		w["Kind"] = max(w["Kind"], width(s.Intermediate))
		w["Owner"] = max(w["Owner"], width(s.Owner))
		w["State"] = max(w["State"], width(fmt.Sprintf("%v", s.State)))
		w["Code"] = max(w["Code"], width(exitCode(s.ExitCode)))
		w["Health"] = max(w["Health"], width(healthText(s.Health)))
		w["Status"] = max(w["Status"], width(s.Status))
		w["Detail"] = max(w["Detail"], width(s.Detail))
		w["Title"] = max(w["Title"], width(titleText(s.Title)))
	}
	w["Used"] = w["Command"] + w["ID"] + w["Name"] + w["Kind"] + w["Owner"] + w["State"] +
		w["Code"] + w["Health"] + w["Status"] + w["Detail"] + w["Bell"] + w["Title"] +
		12*len(columnGap)
	return w
}

// RenderComposeInspect renders the compose inspect output. When format is empty
// it emits an indented JSON array of inspect outputs. Otherwise format is a Go
// text/template applied per output, newline-terminated.
func RenderComposeInspect(out io.Writer, outputs []*pman.InspectOutput, format string) error {
	if format == "" {
		return renderJSONArray(out, outputs)
	}
	return renderTemplate(out, outputs, format)
}

// RenderComposeConfig writes the resolved project as a canonical compose YAML
// document — the file's own format, fully resolved. The encoder sorts map keys
// and Env is pre-sorted, so the output is byte-stable for a given spec.
func RenderComposeConfig(out io.Writer, spec compose.CanonicalSpec) error {
	enc := yaml.NewEncoder(out)
	enc.SetIndent(2)
	if err := enc.Encode(spec); err != nil {
		_ = enc.Close()
		return fmt.Errorf("encode compose config: %w", err)
	}
	return enc.Close()
}

// renderJSONArray writes v as an indented JSON document. A nil slice is
// normalized to an empty array so the output is always valid JSON ("[]" rather
// than "null").
func renderJSONArray[T any](out io.Writer, items []T) error {
	if items == nil {
		items = []T{}
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(items)
}

// ComposePsFormatUsage returns the --format usage string for compose ps.
func ComposePsFormatUsage() string {
	return composeFormatUsage[compose.CommandStatus]()
}

// ComposeLsFormatUsage returns the --format usage string for compose ls.
func ComposeLsFormatUsage() string {
	return composeFormatUsage[compose.ProjectSummary]()
}

func composeFormatUsage[T any]() string {
	t := reflect.TypeFor[T]()
	var fields []string
	for f := range t.Fields() {
		fields = append(fields, fmt.Sprintf(".%s (%s)", f.Name, f.Type))
	}
	return fmt.Sprintf(
		`Output format: "table" (default), "json", or a Go text/template string.`+
			"\nTemplate fields:\n  %s\nTemplate functions: %s",
		strings.Join(fields, ", "),
		templateFuncList(),
	)
}

func formatLogTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339Nano)
}

// printStatusLine writes a left-aligned status column followed by a command name.
func printStatusLine(out io.Writer, status, command string) {
	fmt.Fprintf(out, "%-12s %s\n", status, command)
}

// reportErrors writes each error to errOut and, when any are present, returns a
// combined error naming how many of the given operations failed. It returns nil
// when errs is empty.
func reportErrors(errOut io.Writer, noun string, errs []error) error {
	if len(errs) == 0 {
		return nil
	}
	for _, e := range errs {
		fmt.Fprintln(errOut, "error:", e)
	}
	return fmt.Errorf("%d %s(s) failed", len(errs), noun)
}

// printActions writes a status line per create action and returns the errors.
func printActions(out io.Writer, actions []compose.ActionOutcome) []error {
	var errs []error
	for _, a := range actions {
		status := a.Action
		if a.Err != nil {
			status = "error"
			errs = append(errs, a.Err)
		}
		printStatusLine(out, status, a.Command)
	}
	return errs
}

// PrintCreateResult writes a status line per create action and returns a combined
// error when any action failed.
func PrintCreateResult(out, errOut io.Writer, result *compose.CreateResult) error {
	return reportErrors(errOut, "compose action", printActions(out, result.Actions))
}

// PrintSignalResult writes a status line per signal outcome and returns a
// combined error when any signal failed.
func PrintSignalResult(out, errOut io.Writer, outcomes []compose.SignalOutcome) error {
	var errs []error
	for _, o := range outcomes {
		status := "signaled"
		if o.Err != nil {
			status = "error"
			errs = append(errs, o.Err)
		}
		printStatusLine(out, status, o.Command)
	}
	return reportErrors(errOut, "compose signal operation", errs)
}

// PrintSendKeysResult writes a status line per send-keys outcome and returns a
// combined error when any send failed.
func PrintSendKeysResult(out, errOut io.Writer, outcomes []compose.SendKeysOutcome) error {
	var errs []error
	for _, o := range outcomes {
		status := "sent"
		if o.Err != nil {
			status = "error"
			errs = append(errs, o.Err)
		}
		printStatusLine(out, status, o.Command)
	}
	return reportErrors(errOut, "compose send-keys operation", errs)
}

// PrintWaitResult writes a status line per wait outcome, including the exit code
// when available, and returns a combined error when any wait failed.
func PrintWaitResult(out, errOut io.Writer, outcomes []compose.WaitOutcome) error {
	var errs []error
	for _, o := range outcomes {
		switch {
		case o.Err != nil:
			fmt.Fprintf(out, "%-12s %s (error: %v)\n", "error", o.Command, o.Err)
			errs = append(errs, o.Err)
		case o.ExitCode != nil:
			fmt.Fprintf(out, "%-12s %s (exit code: %d)\n", "done", o.Command, *o.ExitCode)
		default:
			printStatusLine(out, "done", o.Command)
		}
	}
	return reportErrors(errOut, "compose wait operation", errs)
}

// PrintRestartResult writes a status line per restart outcome and returns a
// combined error when any stop or start failed.
func PrintRestartResult(out, errOut io.Writer, restarts []compose.RestartOutcome) error {
	for _, r := range restarts {
		switch {
		case r.StopErr != nil:
			fmt.Fprintf(out, "%-12s %s (stop: %v)\n", "error", r.Command, r.StopErr)
		case r.StartErr != nil:
			fmt.Fprintf(out, "%-12s %s (start: %v)\n", "error", r.Command, r.StartErr)
		default:
			printStatusLine(out, "restarted", r.Command)
		}
	}
	var errs []error
	for _, r := range restarts {
		if r.StopErr != nil {
			errs = append(errs, r.StopErr)
		}
		if r.StartErr != nil {
			errs = append(errs, r.StartErr)
		}
	}
	return reportErrors(errOut, "compose restart operation", errs)
}
