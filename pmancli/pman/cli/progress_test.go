package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/pmanlib/pman"
	"github.com/ngicks/pman/pmanlib/pman/compose"
)

func TestParseProgressMode(t *testing.T) {
	cases := map[string]struct {
		want    ProgressMode
		wantErr bool
	}{
		"":      {want: ProgressAuto},
		"auto":  {want: ProgressAuto},
		"tty":   {want: ProgressTTY},
		"json":  {want: ProgressJSON},
		"quiet": {want: ProgressQuiet},
		"bogus": {wantErr: true},
	}
	for in, want := range cases {
		got, err := ParseProgressMode(in)
		if want.wantErr {
			if err == nil {
				t.Errorf("ParseProgressMode(%q): expected error, got %q", in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseProgressMode(%q): unexpected error: %v", in, err)
			continue
		}
		if got != want.want {
			t.Errorf("ParseProgressMode(%q) = %q, want %q", in, got, want.want)
		}
	}
}

func TestResolveProgressModeNonTerminalIsJSON(t *testing.T) {
	// A bytes.Buffer is not a terminal-backed *os.File, so auto resolves to json.
	var buf bytes.Buffer
	if got := resolveProgressMode(&buf, ProgressAuto); got != ProgressJSON {
		t.Fatalf("auto on non-terminal = %q, want json", got)
	}
	// Explicit modes pass through unchanged regardless of the writer.
	for _, m := range []ProgressMode{ProgressTTY, ProgressJSON, ProgressQuiet} {
		if got := resolveProgressMode(&buf, m); got != m {
			t.Fatalf("resolveProgressMode(%q) = %q, want unchanged", m, got)
		}
	}
}

func TestJSONReporterEmitsJSONL(t *testing.T) {
	var buf bytes.Buffer
	r := newJSONReporter(&buf, "up")

	exit := 2
	r.Report(compose.Event{Command: "api", Phase: compose.PhaseStarting})
	r.Report(compose.Event{Command: "api", Phase: compose.PhaseRunning})
	r.Report(compose.Event{Command: "worker", Phase: compose.PhaseExited, ExitCode: &exit})
	r.Report(compose.Event{
		Command: "db",
		Phase:   compose.PhaseError,
		Err:     errors.New("start command \"db\": boom"),
	})
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	lines := splitNonEmptyLines(buf.String())
	if len(lines) != 4 {
		t.Fatalf("expected 4 JSONL lines, got %d:\n%s", len(lines), buf.String())
	}

	var got []progressLine
	for _, l := range lines {
		var pl progressLine
		if err := json.Unmarshal([]byte(l), &pl); err != nil {
			t.Fatalf("invalid JSON line %q: %v", l, err)
		}
		got = append(got, pl)
	}

	// op is stamped on every line.
	for _, pl := range got {
		if pl.Op != "up" {
			t.Errorf("op = %q, want up", pl.Op)
		}
	}
	// Transient vs terminal flag.
	if got[0].Phase != "starting" || got[0].Terminal {
		t.Errorf("starting line wrong: %+v", got[0])
	}
	if got[1].Phase != "running" || !got[1].Terminal {
		t.Errorf("running line wrong: %+v", got[1])
	}
	// Exit code surfaced on terminal exited phase.
	if got[2].Phase != "exited" || got[2].ExitCode == nil || *got[2].ExitCode != 2 {
		t.Errorf("exited line wrong: %+v", got[2])
	}
	// Error string surfaced on error phase.
	if got[3].Phase != "error" || !strings.Contains(got[3].Error, "boom") {
		t.Errorf("error line wrong: %+v", got[3])
	}
	// Non-error lines omit the error field.
	if got[0].Error != "" {
		t.Errorf("starting line should omit error, got %q", got[0].Error)
	}
}

func TestTTYReporterRendersTrace(t *testing.T) {
	var buf bytes.Buffer
	r := newTTYReporter(&buf)

	r.Report(compose.Event{Command: "api", Phase: compose.PhaseStarting})
	r.Report(compose.Event{Command: "worker", Phase: compose.PhaseStarting})
	r.Report(compose.Event{Command: "api", Phase: compose.PhaseRunning})
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	out := buf.String()
	// Both commands and their latest phase labels appear in the repainted block.
	for _, want := range []string{"api", "worker", "Starting", "Running"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in rendered trace:\n%q", want, out)
		}
	}
	// The renderer repaints in place using cursor-up controls rather than
	// appending fresh blocks each time.
	if !strings.Contains(out, "\x1b[") {
		t.Fatalf("expected ANSI cursor controls in rendered trace:\n%q", out)
	}
}

// TestTTYReporterFailureIsSticky verifies that once a command fails during an
// operation, a later non-failure phase does not repaint it as success: the final
// frame keeps the failure kind and detail visible. This is the case the original
// report hit — a recreate whose stop failed was masked by the idempotent
// "running" the start phase reports for the still-running command.
func TestTTYReporterFailureIsSticky(t *testing.T) {
	var buf bytes.Buffer
	r := newTTYReporter(&buf)

	exit := 0
	r.Report(compose.Event{Command: "shell", Phase: compose.PhaseStopping})
	r.Report(compose.Event{
		Command: "shell",
		Phase:   compose.PhaseError,
		Err:     errors.New(`stop command "shell" for recreate: monitor unreachable`),
	})
	// The start phase later reports the still-running command as running; this
	// must not overwrite the failure.
	r.Report(compose.Event{Command: "shell", Phase: compose.PhaseRunning, ExitCode: &exit})
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "✘") {
		t.Fatalf("expected failure glyph in trace:\n%q", out)
	}
	if !strings.Contains(out, "monitor unreachable") {
		t.Fatalf("expected the failure detail (its kind) in trace:\n%q", out)
	}
	// The masked "running" phase must never have been rendered.
	if strings.Contains(out, "Running") {
		t.Fatalf("a failed command must not be repainted as Running:\n%q", out)
	}
}

// TestTTYReporterKeepsStepMilestones verifies that a command moving through
// several lifecycle steps keeps each settled milestone on its own line. A
// recreated-then-restarted command emits stopping→stopped→recreating→recreated→
// starting→running; the final frame must show "Stopped", "Recreated", and
// "Running" each still visible (not collapsed to the latest phase), while the
// transient phases have collapsed onto their step's line.
func TestTTYReporterKeepsStepMilestones(t *testing.T) {
	var buf bytes.Buffer
	r := newTTYReporter(&buf)

	for _, p := range []compose.Phase{
		compose.PhaseStopping, compose.PhaseStopped,
		compose.PhaseRecreating, compose.PhaseRecreated,
		compose.PhaseStarting, compose.PhaseRunning,
	} {
		r.Report(compose.Event{Command: "api", Phase: p})
	}
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	final := lastFrame(buf.String())
	// Every settled milestone stays visible on its own line.
	for _, want := range []string{"Stopped", "Recreated", "Running"} {
		if !strings.Contains(final, want) {
			t.Errorf("final frame missing milestone %q:\n%q", want, final)
		}
	}
	// Transient phases collapsed onto their step's line, leaving only the result.
	for _, gone := range []string{"Stopping", "Recreating", "Starting"} {
		if strings.Contains(final, gone) {
			t.Errorf("final frame still shows transient phase %q:\n%q", gone, final)
		}
	}
	// Three milestones => three lines for the one command.
	if got := strings.Count(final, "api"); got != 3 {
		t.Errorf("expected 3 milestone lines for api, got %d:\n%q", got, final)
	}
}

// TestTTYReporterRepaintHasNoTrailingNewline guards the scroll-leak fix: a
// repaint must write no newline after its last line. A trailing newline on the
// terminal's bottom row scrolls the screen every spinner tick, desyncs the
// cursor-up count, and leaks a copy of the block into scrollback each tick — the
// reported failure where a scaled `up` printed dozens of duplicate lines. An
// N-line frame must therefore contain exactly N-1 newlines and not end in one.
func TestTTYReporterRepaintHasNoTrailingNewline(t *testing.T) {
	var buf bytes.Buffer
	r := newTTYReporter(&buf)

	// A 3-line block of in-flight (transient) replicas — the state the spinner
	// repaints repeatedly.
	r.Report(compose.Event{Command: "web-1", Phase: compose.PhaseStarting})
	r.Report(compose.Event{Command: "web-2", Phase: compose.PhaseStarting})
	r.Report(compose.Event{Command: "web-3", Phase: compose.PhaseStarting})

	// Simulate several spinner repaints of the unchanged block. Holding r.mu makes
	// the manual render mutually exclusive with the animate goroutine's renders.
	for range 5 {
		r.mu.Lock()
		buf.Reset()
		r.render()
		out := buf.String()
		r.mu.Unlock()
		if n := strings.Count(out, "\n"); n != 2 {
			t.Fatalf(
				"3-line repaint emitted %d newlines, want 2 (no trailing newline):\n%q",
				n,
				out,
			)
		}
		if strings.HasSuffix(out, "\n") {
			t.Fatalf(
				"repaint must not end with a newline (would scroll at the bottom row):\n%q",
				out,
			)
		}
	}

	// Close moves the cursor below the block so later output starts on a fresh line.
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !strings.HasSuffix(buf.String(), "\n") {
		t.Fatalf("output should end with a newline after Close:\n%q", buf.String())
	}
}

func TestJSONReporterReportsForcedKill(t *testing.T) {
	var buf bytes.Buffer
	r := newJSONReporter(&buf, "down")

	r.Report(compose.Event{Command: "api", Phase: compose.PhaseStopped, ForceKilled: true})
	r.Report(compose.Event{Command: "worker", Phase: compose.PhaseStopped})
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	lines := splitNonEmptyLines(buf.String())
	if len(lines) != 2 {
		t.Fatalf("expected 2 JSONL lines, got %d:\n%s", len(lines), buf.String())
	}
	if !strings.Contains(lines[0], `"forceKilled":true`) {
		t.Errorf("api line does not say it was force-killed: %s", lines[0])
	}
	if strings.Contains(lines[1], "forceKilled") {
		t.Errorf("worker line mentions a forced kill: %s", lines[1])
	}
}

// A force-killed stop gets a warning row right below its stopped line, and the
// repaint counts that row like any other, so the block still repaints in place.
func TestTTYReporterWarnsOfForcedKill(t *testing.T) {
	var buf bytes.Buffer
	r := newTTYReporter(&buf)

	r.Report(compose.Event{Command: "api", Phase: compose.PhaseStopping})
	r.Report(compose.Event{Command: "api", Phase: compose.PhaseStopped, ForceKilled: true})
	r.Report(compose.Event{Command: "worker", Phase: compose.PhaseStopped})
	r.Report(compose.Event{Command: "api", Phase: compose.PhaseRemoving})
	r.Report(compose.Event{Command: "api", Phase: compose.PhaseRemoved})
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	final := lastFrame(buf.String())
	rows := strings.Split(strings.TrimSuffix(final, "\n"), "\n")
	if len(rows) != 4 {
		t.Fatalf("expected 4 rows (api stopped, its warning, api removed, worker), got %d:\n%q",
			len(rows), final)
	}
	if !strings.Contains(rows[0], "Stopped") || !strings.Contains(rows[1], forceKilledNote) {
		t.Errorf("the warning does not follow api's stopped line:\n%q", final)
	}
	if got := strings.Count(final, forceKilledNote); got != 1 {
		t.Errorf("the warning shows %d times, want once:\n%q", got, final)
	}
	// The cursor-up that opens the final frame climbs every row of the previous
	// one, the warning row included.
	if !strings.Contains(buf.String(), "\x1b[3A") {
		t.Errorf("no repaint climbed the 4-row block:\n%q", buf.String())
	}
}

func TestPrintStopForceKilled(t *testing.T) {
	var buf bytes.Buffer
	PrintStopForceKilled(&buf, []pman.StopResult{
		{ID: "id-a", ForceKilled: true},
		{ID: "id-b"},
		{ID: "id-c", Err: errors.New("boom")},
	})
	want := "stop id-a: " + forceKilledNote + "\n"
	if got := buf.String(); got != want {
		t.Fatalf("PrintStopForceKilled wrote %q, want %q", got, want)
	}
}

func TestTTYReporterWithoutEventsWritesNothing(t *testing.T) {
	var buf bytes.Buffer
	r := newTTYReporter(&buf)

	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("a reporter that got no event should write nothing, wrote %q", buf.String())
	}
}

// lastFrame returns the body of the renderer's final in-place repaint:
// everything after the last cursor-up-to-top control it emits at the start of
// each frame. Earlier frames (including transient phases mid-step) precede it.
func lastFrame(out string) string {
	cursorUp := regexp.MustCompile(`\x1b\[\d+A`)
	locs := cursorUp.FindAllStringIndex(out, -1)
	if len(locs) == 0 {
		return out
	}
	return out[locs[len(locs)-1][1]:]
}

func TestProgressMarkerByCategory(t *testing.T) {
	// Each status category gets a distinct glyph. lipgloss emits no color codes
	// to a non-terminal test stdout, so the marker is the bare glyph.
	cases := map[compose.Phase]string{
		compose.PhaseCreated:   "◌", // pending
		compose.PhaseRecreated: "◌",
		compose.PhaseUnchanged: "◌",
		compose.PhaseRunning:   "●", // running
		compose.PhaseHealthy:   "●",
		compose.PhaseExited:    "✔", // completed
		compose.PhaseStopped:   "✔",
		compose.PhaseRemoved:   "✔",
		compose.PhaseSkipped:   "⊘", // skipped
		compose.PhaseError:     "✘", // failed
		compose.PhaseFailed:    "✘",
		compose.PhaseUnhealthy: "✘",
	}
	for phase, want := range cases {
		if got := progressMarker(phase, 0); !strings.Contains(got, want) {
			t.Errorf("progressMarker(%q) = %q, want glyph %q", phase, got, want)
		}
	}
	// Pending must not reuse the running/completed glyph (the original complaint).
	pending := progressMarker(compose.PhaseCreated, 0)
	if strings.Contains(pending, "✔") || strings.Contains(pending, "●") {
		t.Errorf("pending marker %q must differ from running/completed glyphs", pending)
	}
	// In-progress phases animate with a spinner frame.
	if got := progressMarker(compose.PhaseStarting, 0); !strings.Contains(got, spinnerFrames[0]) {
		t.Errorf("in-progress marker %q should use a spinner frame", got)
	}
}

func TestResultErrHelpers(t *testing.T) {
	boom := errors.New("boom")

	if err := UpResultErr(&compose.UpResult{}); err != nil {
		t.Errorf("clean up result should be nil, got %v", err)
	}
	up := &compose.UpResult{
		Starts: []compose.StartOutcome{{Command: "api", Err: boom}},
	}
	if err := UpResultErr(up); err == nil {
		t.Errorf("up with a failed start should return an error")
	}

	if err := StopResultErr(nil); err != nil {
		t.Errorf("empty stop result should be nil, got %v", err)
	}
	stops := []compose.StopOutcome{{Command: "api"}, {Command: "db", Err: boom}}
	if err := StopResultErr(stops); err == nil {
		t.Errorf("stop with a failure should return an error")
	}

	down := &compose.DownResult{
		Removes: []compose.RemoveOutcome{{Command: "api", Err: boom}},
	}
	if err := DownResultErr(down); err == nil {
		t.Errorf("down with a failed remove should return an error")
	}
	released := &compose.DownResult{
		Releases: []compose.ReleaseOutcome{{Holder: "web.res.scratch", Err: boom}},
	}
	if err := DownResultErr(released); err == nil {
		t.Errorf("down with a failed release should return an error")
	}
	warned := &compose.DownResult{
		Releases: []compose.ReleaseOutcome{{Holder: "web.res.scratch", Warning: boom}},
	}
	if err := DownResultErr(warned); err != nil {
		t.Errorf("a release that failed with only a warning should not fail the down, got %v", err)
	}
}

func TestDownResultErrCountsEachFailureOnce(t *testing.T) {
	boom := errors.New("boom")
	kept := fmt.Errorf("remove command: %w: %w", compose.ErrReplicaKept, boom)
	cases := map[string]struct {
		result compose.DownResult
		want   string
	}{
		"failed stop_post release": {
			result: compose.DownResult{
				Stops:   []compose.StopOutcome{{Command: "web", Err: boom}},
				Removes: []compose.RemoveOutcome{{Command: "web", Err: kept}},
				Releases: []compose.ReleaseOutcome{
					{Holder: "web.res.port", Command: "web", Err: boom},
				},
			},
			want: "1 compose down operation(s) failed",
		},
		"failed stop_post release of one of two replicas": {
			result: compose.DownResult{
				Stops: []compose.StopOutcome{{Command: "web", Err: boom}},
				Removes: []compose.RemoveOutcome{
					{Command: "web-1", Err: kept},
					{Command: "web-2"},
				},
				Releases: []compose.ReleaseOutcome{
					{Holder: "web-1.res.port", Command: "web-1", Err: boom},
				},
			},
			want: "1 compose down operation(s) failed",
		},
		"failed remove_post release": {
			result: compose.DownResult{
				Stops:   []compose.StopOutcome{{Command: "web"}},
				Removes: []compose.RemoveOutcome{{Command: "web", Err: boom}},
				Releases: []compose.ReleaseOutcome{
					{Holder: "web.res.scratch", Command: "web", Err: boom},
				},
			},
			want: "1 compose down operation(s) failed",
		},
		"failed stored release beside a failed stop": {
			result: compose.DownResult{
				Stops: []compose.StopOutcome{{Command: "web", Err: boom}},
				Releases: []compose.ReleaseOutcome{
					{Holder: "db.res.volume", Command: "db", Err: boom},
				},
			},
			want: "2 compose down operation(s) failed",
		},
		"holders not listed beside a failed removal": {
			result: compose.DownResult{
				Removes:  []compose.RemoveOutcome{{Command: "web", Err: boom}},
				Releases: []compose.ReleaseOutcome{{Err: boom}},
			},
			want: "2 compose down operation(s) failed",
		},
		"kept removal without a failed stop": {
			result: compose.DownResult{
				Removes: []compose.RemoveOutcome{{Command: "web", Err: kept}},
			},
			want: "1 compose down operation(s) failed",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := DownResultErr(&tc.result)
			if err == nil || err.Error() != tc.want {
				t.Errorf("DownResultErr = %v, want %q", err, tc.want)
			}
		})
	}
}

func splitNonEmptyLines(s string) []string {
	var out []string
	for l := range strings.SplitSeq(strings.TrimSpace(s), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

// A line printed while the block is on screen goes above it, and the block is
// drawn again below the line.
func TestTTYReporterInterrupt(t *testing.T) {
	var out bytes.Buffer
	r := newTTYReporter(&out)
	// Settled phases keep the spinner from repainting during the test.
	r.Report(compose.Event{Command: "db", Phase: compose.PhaseRunning})
	r.Report(compose.Event{Command: "api", Phase: compose.PhaseRunning})
	out.Reset()

	r.Interrupt(func() { out.WriteString("warning: x\n") })

	got := out.String()
	assert.Assert(t, strings.HasPrefix(got, "\x1b[1A\r\x1b[Jwarning: x\n\r\x1b[2K"), "%q", got)
	assert.Assert(t, !strings.Contains(got[len("\x1b[1A"):], "\x1b[1A"), "%q", got)
	assert.Assert(t, strings.Contains(got, "db") && strings.Contains(got, "api"), "%q", got)
	assert.NilError(t, r.Close())

	out.Reset()
	r.Interrupt(func() { out.WriteString("warning: y\n") })
	assert.Equal(t, out.String(), "warning: y\n")
}
