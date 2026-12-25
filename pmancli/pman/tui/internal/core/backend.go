package core

import (
	"context"

	"github.com/ngicks/pman/common/logdriver"
	"github.com/ngicks/pman/common/model"
)

// CommandInfo is the compose-scoped command row data the model renders. It is
// a backend-neutral projection of a store command entry so the model can be
// exercised without a live service.
type CommandInfo struct {
	ID        string
	Name      string
	Project   string
	Workdir   string
	State     model.EventType
	ExitCode  *int
	LogDriver logdriver.LogDriver
	// Tty reports whether the command runs under a pseudo-terminal. The preview
	// pane uses it (with State) to decide between the vt terminal-view and the
	// sanitized log fallback.
	Tty bool
	// ForceKilled reports that the stop that ended the command's latest run
	// ran out its grace period and resorted to SIGKILL.
	ForceKilled bool
	// Unhealthy reports that the healthcheck of the command's current run
	// found it unhealthy.
	Unhealthy bool

	// ScaleIndex and ScaleCount are the command's replica identity within its
	// compose command: its 1-based index among the replicas, and the replica
	// count desired as of the create that stamped its labels. Both are zero for
	// a command that is not one replica among several — a standalone command,
	// or a compose command running a single instance — so the zero value reads
	// as "unscaled" and there is nothing for a scale badge to say.
	ScaleIndex int
	ScaleCount int

	// Title, Status, Detail and BellUnread are the runtime state a command
	// reports about its current run: the title it set, the status it reported
	// (working/waiting/done, "" when it reported none) with its detail, and
	// whether a bell is still unread.
	//
	// The production listing leaves all four zero — no store entry speaks for
	// them, and rows get them from the runtime-state streams the watcher holds
	// (see [RuntimeWatcher]). They are here so a Backend that does serve a
	// snapshot — the test fakes — can seed a row without a stream, and the zero
	// value reads as "nothing said so far" rather than as a claim about the
	// command.
	Title      string
	Status     string
	Detail     string
	BellUnread bool
}

// ProjectInfo is the Compose-tab row data for a discovered compose project.
type ProjectInfo struct {
	Name     string
	Path     string
	Workdir  string
	Commands int
	Running  int
	Exited   int
	Failed   int
	Active   bool
	HasMux   bool
	Modified string

	// Identity is the project's multiplexer ownership stamp — the key
	// [Backend.SwitchToProject] finds the project's window by, and stamps on the
	// one it creates. It is opaque here: only the backend can derive it, and it
	// is "" for a project no window could ever be addressed for (a named def
	// that has never run anywhere in particular).
	Identity string
}

// SwitchTarget is the project a switcher selection lands in. Identity addresses
// the window; WorkDir and Project describe the project well enough to build one
// when no window carries that stamp yet.
type SwitchTarget struct {
	// Identity is the multiplexer ownership stamp carried from
	// [ProjectInfo.Identity]. An empty Identity is not a switch: the landing
	// would fall back to the bare `pman-<project>` stamp, which a same-named
	// project under another work directory can wear, so the backend refuses it.
	Identity string
	// WorkDir is the project's directory — where a created window's shell opens.
	WorkDir string
	// Project is the compose project name, which names a created window.
	Project string
}

// LayoutsInfo is one project's mux-layout data: its layout names in definition
// order plus the running dashboard's current layout marker. It is a
// backend-neutral projection so the model can be exercised without a live
// mux/tmux server.
type LayoutsInfo struct {
	// Project is the resolved current project name (the project whose mux window
	// the caller is in, then the cwd-active mux project, then the project the
	// caller named).
	Project string
	// Path is the resolved compose file path, carried so an apply can target the
	// same file the listing came from.
	Path string
	// Names are the layout names in definition order.
	Names []string
	// Current is the 0-based index of the layout the running dashboard currently
	// displays, or -1 when no dashboard is running (or the marker is unknown).
	Current int
}

// ProjectManagerInfo aggregates the project-manager view data for one project,
// following the LayoutsInfo projection convention.
type ProjectManagerInfo struct {
	// Project is the resolved project name and Path its compose file, carried
	// so an action can target the same project the listing came from.
	Project string
	Path    string
	// WorkDir is the resolved project's work directory — the other half of its
	// identity, since a compose file names a project only together with the
	// directory it stands in (D20). It is carried for the same reason Path is,
	// and matters more: the widget is summoned into, or bound to, a window
	// somewhere else entirely, so an action that leaves it out targets a project
	// of the panel's own directory instead of the one on screen.
	WorkDir string
	// Services are the project's compose commands in definition order.
	Services []ServiceScaleInfo
	// Layouts is the project's mux-layout projection (see LayoutsInfo).
	Layouts LayoutsInfo
}

// ServiceScaleInfo is one service row: its replica count, the 1-based replica
// its dashboard pane currently shows (0 = unknown / not cycling), and whether
// the mux leaf is an unpinned cycle target.
//
// Replicas is the live per-service instance count in the store — the number of
// the project's commands carrying that service's labels, compose-ps style,
// exited replicas included — NOT CommandInfo.ScaleCount, which goes stale after
// a compose scale (D11). It is the base the widget's +/- apply to, so a service
// that has never been created reads 0.
//
// Shown comes from the project's persisted mux scale state, which reports a
// service only when every dashboard window of the project agrees on its
// position (D14): agreement is invocation-dependent rather than an invariant,
// and disagreement renders as unknown instead of as one window's answer.
type ServiceScaleInfo struct {
	Name     string
	Replicas int
	Shown    int
	Cyclable bool
}

// DownSummary is what a compose teardown did: how many of the project's
// commands its stop phase stopped and how many its remove phase removed. A
// command that had already exited is not stopped by the teardown, so it counts
// as removed and not as stopped.
//
// Stopped and Removed count the commands the teardown got through, so they stay
// meaningful next to a non-nil error: a teardown that failed on one command
// still tore the others down, and the widget has both halves to report.
//
// ForceKilled counts the stopped commands whose stop ran out its grace period
// and resorted to SIGKILL.
//
// Unreleased counts the resources whose release failed, whatever on_error the
// release ran under. Only a failure under on_error fail fails the teardown, but
// a resource that on_error continue or ignore let pass is still left behind
// for the user to clean up.
//
// Running marks the summary of a teardown that is still under way: the counts
// are what it has got through so far.
type DownSummary struct {
	Stopped     int
	Removed     int
	ForceKilled int
	Unreleased  int
	Running     bool
}

// DownJob is a project's compose down run as a supervised command of its own,
// so the teardown outlives the widget that asked for it. ID is that command's
// id.
//
// Finished reports that the job's run was over by the time the launch or the
// lookup returned it, so following it has nothing live to read. From a launch,
// that run is one the request asked for: a down that finished while the launch
// waited its turn, or one the launch started that was over before the start
// returned. From a lookup, it is the last run there was, over before the widget
// asked, which a listing the widget loaded may already show. A job that never
// got going and that nothing is bringing up is finished too: following it
// reports that it did not start.
type DownJob struct {
	ID       string
	Finished bool
}

// DownStream delivers what a compose down job has done while it runs. Each
// value on Summaries is the running total so far, and a consumer slower than
// the job sees only the latest one. The channel closes once the job's run is
// over, and Result then reports the teardown's final summary and the failure
// its exit status stands for.
type DownStream interface {
	Summaries() <-chan DownSummary
	Result() (DownSummary, error)
	Close() error
}

// Backend abstracts the pman/compose services the TUI talks to. It exists so
// the model can be exercised without a live service. Methods that perform I/O
// take a context and run off the bubbletea update loop; their results are
// delivered back as messages.
//
// The interface grows across the TUI feature set: the core shell only needs
// list loading and the working directory; runtime (events, preview, actions,
// attach) and mux methods are layered on by their respective concerns.
type Backend interface {
	// ListCommands returns compose-scoped command entries (already filtered to
	// entries carrying the compose project/workdir labels).
	ListCommands(ctx context.Context) ([]CommandInfo, error)
	// ListProjects returns compose project summaries for the Compose tab.
	ListProjects(ctx context.Context) ([]ProjectInfo, error)
	// Cwd returns the current working directory as a real path, used for
	// active-project detection. It returns "" when the working directory
	// cannot be determined.
	Cwd() string
	// ActiveIdentity resolves the active project's mux ownership stamp
	// (ProjectInfo.Identity) from, in order, the explicit mux token the
	// backend was constructed with, then the enclosing mux window. ok=false
	// means neither probe answered; callers fall back to Cwd() matching.
	ActiveIdentity(ctx context.Context) (identity string, ok bool)

	// Start starts a command that is not currently running or starting.
	Start(ctx context.Context, id string) error
	// Stop stops a running command using service defaults for signal/timeout.
	Stop(ctx context.Context, id string) error
	// Restart restarts a command using service defaults for signal/timeout.
	Restart(ctx context.Context, id string) error
	// Remove removes a command. force stops the command before removal and is
	// required when the command is running.
	Remove(ctx context.Context, id string, force bool) error

	// Events subscribes to lifecycle change signals. Each signal is a cue to
	// re-list; the stream is a local event-log tail, not a network stream.
	Events(ctx context.Context) (EventStream, error)
	// WatchRuntimeState subscribes to one command's monitor runtime-state
	// stream: an initial snapshot, then a push per change. The stream closes
	// when the monitor leaves an active state.
	WatchRuntimeState(ctx context.Context, id string) (RuntimeStateStream, error)
	// Logs opens a Tail+Follow reader for the preview pane. tail sizes the
	// initial snapshot.
	Logs(ctx context.Context, id string, tail int) (LogStream, error)
	// RawView opens a read-only raw stdout stream (scrollback replay then live)
	// for the terminal-view preview of a running, TTY-backed command. It never
	// forwards stdin, so the previewed command is unaffected by the preview.
	RawView(ctx context.Context, id string) (RawStream, error)
	// Attach hands the terminal to an attach session for the command and
	// returns an outcome ("detached" or "exited") plus any real error. It is
	// invoked from a released-terminal context (tea.Exec).
	Attach(ctx context.Context, id string) (outcome string, err error)

	// CycleMux cycles the mux layout for a compose project by invoking the
	// existing compose mux path. The TUI does not track layout state; mux owns
	// its persisted tmux window marker. projectName identifies the project,
	// composeFile (may be empty) is its compose file path and workDir its work
	// directory — empty means "the backend's own", which is what a caller whose
	// project came from its own directory passes (see ProjectManagerInfo.WorkDir
	// for the caller that does not).
	CycleMux(ctx context.Context, projectName, composeFile, workDir string) error
	// MuxDown tears down the project's mux dashboard windows; the supervised
	// commands keep running, since the dashboard is only a viewer of them. The
	// project is named the way CycleMux names it, and a project whose spec has no
	// mux: section comes back as an error the widget shows in its status line.
	MuxDown(ctx context.Context, projectName, composeFile, workDir string) error

	// ListLayouts returns the current project's mux layouts in definition order
	// plus the running dashboard's current layout marker (see LayoutsInfo). The
	// current project is the project whose mux window the caller is in, then the
	// cwd-active mux project, then the project projectName/composeFile names
	// (which may be empty when the caller names none).
	ListLayouts(ctx context.Context, projectName, composeFile string) (LayoutsInfo, error)
	// ApplyLayout applies the named layout to the project's running dashboard,
	// starting one at that layout when none is running. It wraps the same compose
	// mux path as CycleMux with an explicit layout selector.
	// projectName/composeFile/workDir identify the project the way CycleMux's do,
	// as resolved by ListLayouts.
	ApplyLayout(ctx context.Context, projectName, composeFile, workDir, layoutName string) error

	// ProjectManager returns everything the project-manager widget renders for
	// one project (see ProjectManagerInfo). The project is resolved the way
	// ListLayouts resolves it — the project whose mux window the caller is in,
	// then the cwd-active mux project, then projectName/composeFile (which may
	// be empty when the caller has no selection of its own) — unless the
	// invocation named a compose target explicitly, which outranks all of it
	// (D17): a widget summoned for one project must not resolve the project of
	// the window its popup happens to open over.
	ProjectManager(ctx context.Context, projectName, composeFile string) (ProjectManagerInfo, error)
	// SetScale sets the replica count of one service, wrapping the compose
	// scale path (ephemeral override + Up scoped to that service). The project
	// is named the way CycleMux names it, and the widget passes the loaded
	// view's own WorkDir: a scale that leaves it out creates the service in a
	// project of the caller's directory and reports that as done.
	SetScale(
		ctx context.Context, projectName, composeFile, workDir, service string, replicas int,
	) error
	// CycleScale changes which replica the command's dashboard pane shows:
	// set > 0 selects that 1-based replica, set == 0 advances to the next. It
	// reaches every dashboard window of the project, which is what keeps their
	// positions in agreement (see ServiceScaleInfo.Shown). The project is named
	// as SetScale names it — the work directory is part of the identity the
	// dashboard windows are found by.
	CycleScale(
		ctx context.Context, projectName, composeFile, workDir, command string, set int,
	) error
	// SummonProjectManager opens the project-manager widget in a multiplexer
	// floating pane targeting the given project — the switcher's m (D7/D9). The
	// project is named explicitly rather than detected, so the panel manages the
	// row the cursor was on and not the window the popup opened over. workDir is
	// that row's own work directory, the half of the project's identity a compose
	// file does not carry (D20); it is empty for a group the listing never placed
	// anywhere. Where no floating pane is available (a plain terminal, or a
	// multiplexer the popup seam does not support yet) the reason comes back as
	// an error, which the switcher shows inline (D4).
	SummonProjectManager(ctx context.Context, projectName, composeFile, workDir string) error

	// SwitchToProject puts the client in front of the target's window — the
	// docked switcher's enter/click (D6). A project with no window of its own
	// gets one built for it and lands in that; what it does not get is a
	// bring-up, which stays the launcher's gesture. A landing that fails comes
	// back as an error, which the switcher shows in place of its hint line.
	SwitchToProject(ctx context.Context, target SwitchTarget) error

	// ProjectDefinition returns the raw compose YAML file text for a project, as
	// shown by the read-only definition viewer. projectName identifies the
	// project and composeFile (may be empty) is its compose file path; an empty
	// path is resolved on demand for never-run named projects.
	ProjectDefinition(ctx context.Context, projectName, composeFile string) (string, error)
	// ComposeFilePath resolves the compose file path for a project so the editor
	// handoff can open it. composeFile (may be empty) is used directly when set;
	// an empty path is resolved on demand for never-run named projects.
	ComposeFilePath(ctx context.Context, projectName, composeFile string) (string, error)

	// ComposeUp runs "compose up" for a project and streams per-service progress
	// events for the live progress overlay. projectName identifies the project
	// and composeFile (may be empty) is its compose file path; an empty path is
	// resolved on demand. The returned stream delivers events until the operation
	// finishes (its channel closes), at which point Err reports the
	// operation-level error.
	ComposeUp(ctx context.Context, projectName, composeFile string) (ComposeUpStream, error)
	// LaunchComposeDown starts the job that stops and removes the project's
	// supervised commands and closes its multiplexer windows (see DownJob), or
	// finds the job that already answers for it: one still running, or one that
	// finished while the request waited for it. It returns once the job is
	// running or over, and FollowComposeDown reports what it does.
	//
	// The project is named the way CycleMux names it, except that no mux: section
	// is required: a project that never had a dashboard is torn down like any
	// other. It is destructive — every command of the project goes away, not only
	// the ones on screen — so widgets gate it behind a confirm.
	LaunchComposeDown(ctx context.Context, target DownTarget) (DownJob, error)
	// FindComposeDown finds the latest compose down job of the project, running
	// or finished, for a widget that opens on it. A job that never got going and
	// that nothing is bringing up comes back finished (see DownJob). ok is false
	// when the project has none.
	FindComposeDown(ctx context.Context, target DownTarget) (job DownJob, ok bool, err error)
	// FollowComposeDown reads what a compose down job does, from its start, until
	// its run is over (see DownStream). A job that is already over is reported
	// all the same.
	FollowComposeDown(ctx context.Context, job DownJob) (DownStream, error)

	// ListLaunchTargets returns the launcher's merged list: compose history,
	// the ListProjects merge, and the projects whose mux window is currently
	// running, grouped by target directory and ordered by recency (D7). Git
	// info is read per entry as the listing is built (D41).
	ListLaunchTargets(ctx context.Context) ([]LaunchLocation, error)
	// ResolveLaunchDir builds the location row for one directory on its own, so
	// a path the user typed can be selected even though it is not among the
	// listed locations (D28). dir is an absolute path to an existing directory;
	// the row is what ListLaunchTargets would have produced for it — the compose
	// projects discovered there merged with the directory's history, git info
	// read the same way. A directory with neither compose file nor history is
	// still a location: it comes back with no projects, and the caller decides
	// what that renders as. Only a failure that hides what is there is an error.
	ResolveLaunchDir(ctx context.Context, dir string) (LaunchLocation, error)
	// StartProject brings a project up in the background without moving focus —
	// the launcher's `s` (D4). It returns when the bring-up reached its terminal
	// phase, which is what stops the row's spinner.
	StartProject(ctx context.Context, target LaunchTarget) error
	// LaunchProject brings a project up and lands focus inside it — the
	// launcher's `S` (D4/D10). It returns once the caller is (or can be) looking
	// at the project's window; see LaunchOutcome for the two endings that are
	// not simply "done": D9's mux-less warning and D8's attach handoff.
	LaunchProject(ctx context.Context, target LaunchTarget) (LaunchOutcome, error)
	// ForgetLaunchTarget removes a project's compose-history entry, the offer
	// made when its compose file no longer resolves (D10/Q12). Forgetting a
	// project that was never recorded is not an error: the same offer is made
	// for a discovered project whose file has gone.
	ForgetLaunchTarget(ctx context.Context, target LaunchTarget) error
}

// EventSignal is one lifecycle change cue. A non-nil Err is a local event-tail
// error to surface in the footer without closing the TUI.
type EventSignal struct {
	Err error
}

// EventStream delivers lifecycle change signals until closed.
type EventStream interface {
	Signals() <-chan EventSignal
	Close() error
}

// RuntimeStateView is the pushed runtime state, mirroring the
// Title/Status/Detail/BellUnread fields on CommandInfo.
type RuntimeStateView struct {
	Title      string
	Status     string
	Detail     string
	BellUnread bool
}

// RuntimeStateUpdate is one stream message; a non-nil Err is a terminal read
// error (the channel closes after it).
type RuntimeStateUpdate struct {
	State RuntimeStateView
	Err   error
}

// RuntimeStateStream delivers runtime-state updates until closed.
type RuntimeStateStream interface {
	Updates() <-chan RuntimeStateUpdate
	Close() error
}

// LogLine is one preview line; a non-nil Err is a read error to surface.
type LogLine struct {
	Text string
	Err  error
}

// LogStream delivers preview lines (Tail snapshot then Follow) until closed.
type LogStream interface {
	Lines() <-chan LogLine
	Close() error
}

// RawChunk is one message from an attach stream: raw stdout bytes, a PTY size
// report (Resize != nil), or a read error (Err != nil).
type RawChunk struct {
	Bytes  []byte
	Resize *RawSize
	Err    error
}

// RawSize is a reported PTY window size, used to size the terminal-view emulator
// to the command's actual render dimensions.
type RawSize struct {
	Rows int
	Cols int
}

// RawStream delivers raw stdout chunks (scrollback replay then live) from a
// read-only attach session until closed. The chunks are fed verbatim into the
// terminal-view emulator; Close releases the underlying attach session.
type RawStream interface {
	Chunks() <-chan RawChunk
	Close() error
}

// ComposeUpEvent is one progress event from a compose up run, projected for the
// progress overlay so the model stays decoupled from the compose package. It
// mirrors a compose lifecycle event (command, phase token, exit code, error)
// plus the phase's terminal/failure classification, which the overlay uses to
// pick the per-service glyph.
type ComposeUpEvent struct {
	// Command is the compose command (service) name.
	Command string
	// Phase is the lifecycle phase token the command transitioned into, e.g.
	// "creating", "running", "exited", "failed".
	Phase string
	// Terminal reports whether Phase is a result rather than work in flight.
	Terminal bool
	// Failed reports whether Phase is a terminal failure.
	Failed bool
	// ExitCode is the observed exit code when known.
	ExitCode *int
	// Err carries the detail for a failure phase.
	Err error
}

// ComposeUpStream delivers compose up progress events for the live overlay until
// closed. The event channel closes when the operation reaches its terminal phase
// (the Up call returned); Err reports the operation-level error and is readable
// once the channel is observed closed.
type ComposeUpStream interface {
	Events() <-chan ComposeUpEvent
	Err() error
	Close() error
}

// Attach outcomes.
const (
	AttachDetached = "detached"
	AttachExited   = "exited"
)

// Options configures a TUI run.
type Options struct {
	// Backend is the data/command source. Required.
	Backend Backend
	// Version is the version string shown at the right edge of the footer.
	Version string
	// AltScreen runs the program in the alternate screen buffer. Direct mode
	// uses the alternate screen; popup mode may opt out.
	AltScreen bool
	// PopupMode indicates the TUI runs inside a multiplexer popup. In popup
	// mode, mux layout actions rearrange the underlying window safely; in
	// direct mode they would clobber the TUI, so they require a warning first.
	PopupMode bool
	// InitialTab selects the tab shown on startup. The zero value is
	// TabCommands, so leaving it unset keeps the default.
	InitialTab Tab
	// Widget restricts the run to a single widget view — no tab bar, no tab
	// switching, the widget owns the whole pane. The zero value, WidgetNone,
	// runs the full multi-tab TUI, so leaving it unset changes nothing.
	Widget Widget
	// NoQuit unbinds the quit keys (V6). A widget docked in a frame pane always
	// runs with it: a pane whose viewer exits leaves a dead hole in the fixture,
	// so quitting is a standalone-run affordance.
	NoQuit bool
}
