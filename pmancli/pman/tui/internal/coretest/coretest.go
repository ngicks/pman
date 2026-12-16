// Package coretest holds the test doubles the TUI's models are exercised
// against: a scriptable [core.Backend] with the stream fakes it hands out, and
// the key messages a driven model is fed.
//
// It is a normal package rather than a _test file because every model package
// under pman/tui needs the same backend, and a fake that lived in one of them
// could not be reached from the others.
package coretest

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ngicks/pman/pmancli/pman/tui/internal/core"
)

// FakeBackend is a scripted [core.Backend]: the listings it answers with are
// set on it, and the calls it took are recorded for the test to assert on.
type FakeBackend struct {
	Cmds  []core.CommandInfo
	Projs []core.ProjectInfo
	// Dir is what Cwd reports; the accessor owns the name Cwd.
	Dir string
	// Identity and IdentityOK are what ActiveIdentity answers: the mux
	// ownership stamp of the project the caller sits in, and whether any probe
	// answered at all. The zero value is "no probe answered", which is the
	// cwd-matching fallback every pre-existing test was written against.
	Identity   string
	IdentityOK bool

	Started     []string
	Stopped     []string
	Restarted   []string
	Removed     []string
	RemoveForce map[string]bool

	LogStreams  []*FakeLogStream // one per Logs call
	EventStream *FakeEventStream
	AttachIDs   []string
	AttachOut   string
	AttachErr   error

	// MuxCycled, MuxPaths and MuxWorkdirs are the project names, compose files
	// and work directories passed to CycleMux, index-aligned. All three are
	// recorded because all three are what name a project (D20): a call that
	// dropped one would still look right against the name alone.
	MuxCycled   []string
	MuxPaths    []string
	MuxWorkdirs []string
	MuxErr      error

	MuxDowns   []DownCall // calls taken by MuxDown
	MuxDownErr error      // error returned by MuxDown

	Switched  []core.SwitchTarget // targets passed to SwitchToProject
	SwitchErr error               // error returned by SwitchToProject

	LayoutsInfo core.LayoutsInfo // info returned by ListLayouts
	LayoutsErr  error            // error returned by ListLayouts
	LayoutsReq  []string         // project names passed to ListLayouts
	// AppliedLayouts, AppliedProjects, AppliedPaths and AppliedWorkdirs are the
	// layout names, project names, compose files and work directories passed to
	// ApplyLayout, index-aligned.
	AppliedLayouts  []string
	AppliedProjects []string
	AppliedPaths    []string
	AppliedWorkdirs []string
	ApplyLayoutErr  error // error returned by ApplyLayout

	ManagerInfo core.ProjectManagerInfo // info returned by ProjectManager
	ManagerErr  error                   // error returned by ProjectManager
	// ManagerReq and ManagerPaths are the project names and compose files
	// passed to ProjectManager, index-aligned.
	ManagerReq    []string
	ManagerPaths  []string
	ScalesSet     []ScaleCall      // calls taken by SetScale
	SetScaleErr   error            // error returned by SetScale
	ScalesCycled  []CycleScaleCall // calls taken by CycleScale
	CycleScaleErr error            // error returned by CycleScale
	Summoned      []SummonCall     // calls taken by SummonProjectManager
	SummonErr     error            // error returned by SummonProjectManager

	Definition     string   // text returned by ProjectDefinition
	DefinitionErr  error    // error returned by ProjectDefinition
	DefRequested   []string // project names passed to ProjectDefinition
	ComposePath    string   // path returned by ComposeFilePath
	ComposePathErr error    // error returned by ComposeFilePath
	PathRequested  []string // project names passed to ComposeFilePath

	ComposeUpCalled []string              // project names passed to ComposeUp
	ComposeUpEvents []core.ComposeUpEvent // events pre-loaded into the stream
	ComposeUpErr    error                 // error returned by ComposeUp (open failure)
	ComposeUpStream *FakeComposeUpStream

	// ComposeDowns are the targets LaunchComposeDown was called with, and
	// ComposeDownLaunchErr the error it returns. A launch answers with the job
	// DownJobs holds for the target, or a running job named after the project.
	ComposeDowns         []DownCall
	ComposeDownLaunchErr error
	// DownJobs is the latest compose down job of each project, which
	// FindComposeDown answers with; DownFinds are the targets it was asked about.
	DownJobs  map[core.DownTarget]core.DownJob
	DownFinds []DownCall
	// ComposeDownProgress are the running summaries every followed job reports,
	// and ComposeDownSummary and ComposeDownErr the end it reports after them.
	// DownFollowed are the jobs FollowComposeDown was asked to follow.
	ComposeDownProgress []core.DownSummary
	ComposeDownSummary  core.DownSummary
	ComposeDownErr      error
	DownFollowed        []core.DownJob

	LaunchLocs       []core.LaunchLocation // locations returned by ListLaunchTargets
	LaunchErr        error                 // error returned by ListLaunchTargets
	ResolveDirLoc    core.LaunchLocation   // location returned by ResolveLaunchDir
	ResolveDirErr    error                 // error returned by ResolveLaunchDir
	ResolveDirReq    []string              // dirs passed to ResolveLaunchDir
	StartedProjects  []core.LaunchTarget   // targets passed to StartProject
	StartProjectErr  error                 // error returned by StartProject
	LaunchedProjects []core.LaunchTarget   // targets passed to LaunchProject
	LaunchOutcome    core.LaunchOutcome    // outcome returned by LaunchProject
	LaunchProjectErr error                 // error returned by LaunchProject
	ForgotTargets    []core.LaunchTarget   // targets passed to ForgetLaunchTarget
	ForgetErr        error                 // error returned by ForgetLaunchTarget

	RawIDs     []string         // ids passed to RawView
	RawChunks  [][]byte         // chunks pre-loaded into each RawView stream
	RawErr     error            // error returned by RawView (open failure)
	RawStreams []*FakeRawStream // one per RawView call

	WatchIDs []string // ids passed to WatchRuntimeState, in call order
	WatchErr error    // error returned by WatchRuntimeState (subscribe failure)
	// WatchStreams holds the stream handed out per id — the latest one when a
	// dropped id is subscribed again; every subscribe is in WatchIDs.
	WatchStreams map[string]*FakeRuntimeStateStream
}

// ScaleCall is one recorded [FakeBackend.SetScale] call. Path is the compose
// file the caller named and Workdir the work directory, which are the other
// half of the project the scale lands in (D20).
type ScaleCall struct {
	Project  string
	Path     string
	Workdir  string
	Service  string
	Replicas int
}

// CycleScaleCall is one recorded [FakeBackend.CycleScale] call. Set is the
// 1-based replica asked for, 0 meaning "advance to the next"; Path and Workdir
// are what they are on ScaleCall.
type CycleScaleCall struct {
	Project string
	Path    string
	Workdir string
	Command string
	Set     int
}

// SummonCall is one recorded [FakeBackend.SummonProjectManager] call: the
// project the summon named — compose file and work directory and all, since
// naming it is the whole of what the switcher's m does (D9/D20).
type SummonCall struct {
	Project string
	Path    string
	Workdir string
}

// DownCall is one recorded teardown call — [FakeBackend.MuxDown]'s or
// [FakeBackend.LaunchComposeDown]'s, and the lookup [FakeBackend.FindComposeDown]
// makes. All of them name their project the same way, so they record the same
// three fields: the name plus the compose file and work directory that complete
// it — a call that dropped one would still look right against the name alone.
type DownCall struct {
	Project string
	Path    string
	Workdir string
}

func downCall(t core.DownTarget) DownCall {
	return DownCall{Project: t.Project, Path: t.Path, Workdir: t.WorkDir}
}

var _ core.Backend = (*FakeBackend)(nil)

func (f *FakeBackend) ListCommands(context.Context) ([]core.CommandInfo, error) {
	return f.Cmds, nil
}

func (f *FakeBackend) ListProjects(context.Context) ([]core.ProjectInfo, error) {
	return f.Projs, nil
}

func (f *FakeBackend) Cwd() string { return f.Dir }

func (f *FakeBackend) ActiveIdentity(context.Context) (string, bool) {
	return f.Identity, f.IdentityOK
}

func (f *FakeBackend) Start(_ context.Context, id string) error {
	f.Started = append(f.Started, id)
	return nil
}

func (f *FakeBackend) Stop(_ context.Context, id string) error {
	f.Stopped = append(f.Stopped, id)
	return nil
}

func (f *FakeBackend) Restart(_ context.Context, id string) error {
	f.Restarted = append(f.Restarted, id)
	return nil
}

func (f *FakeBackend) Remove(_ context.Context, id string, force bool) error {
	f.Removed = append(f.Removed, id)
	if f.RemoveForce == nil {
		f.RemoveForce = map[string]bool{}
	}
	f.RemoveForce[id] = force
	return nil
}

func (f *FakeBackend) Events(context.Context) (core.EventStream, error) {
	if f.EventStream == nil {
		f.EventStream = &FakeEventStream{Ch: make(chan core.EventSignal, 1)}
	}
	return f.EventStream, nil
}

func (f *FakeBackend) WatchRuntimeState(
	_ context.Context,
	id string,
) (core.RuntimeStateStream, error) {
	f.WatchIDs = append(f.WatchIDs, id)
	if f.WatchErr != nil {
		return nil, f.WatchErr
	}
	s := NewFakeRuntimeStateStream(id)
	if f.WatchStreams == nil {
		f.WatchStreams = map[string]*FakeRuntimeStateStream{}
	}
	f.WatchStreams[id] = s
	return s, nil
}

// WatchClosed reports the ids whose runtime-state stream the consumer closed,
// in id order. Only the latest stream per id is held, so an id that was closed
// and subscribed again reports as open.
func (f *FakeBackend) WatchClosed() []string {
	var ids []string
	for id, s := range f.WatchStreams {
		if s.IsClosed() {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (f *FakeBackend) Logs(_ context.Context, _ string, _ int) (core.LogStream, error) {
	ls := &FakeLogStream{Ch: make(chan core.LogLine, 16)}
	f.LogStreams = append(f.LogStreams, ls)
	return ls, nil
}

func (f *FakeBackend) Attach(_ context.Context, id string) (string, error) {
	f.AttachIDs = append(f.AttachIDs, id)
	return f.AttachOut, f.AttachErr
}

func (f *FakeBackend) CycleMux(
	_ context.Context,
	projectName, composeFile, workDir string,
) error {
	f.MuxCycled = append(f.MuxCycled, projectName)
	f.MuxPaths = append(f.MuxPaths, composeFile)
	f.MuxWorkdirs = append(f.MuxWorkdirs, workDir)
	return f.MuxErr
}

func (f *FakeBackend) MuxDown(
	_ context.Context,
	projectName, composeFile, workDir string,
) error {
	f.MuxDowns = append(f.MuxDowns, DownCall{
		Project: projectName,
		Path:    composeFile,
		Workdir: workDir,
	})
	return f.MuxDownErr
}

func (f *FakeBackend) SwitchToProject(_ context.Context, target core.SwitchTarget) error {
	f.Switched = append(f.Switched, target)
	return f.SwitchErr
}

func (f *FakeBackend) ListLayouts(
	_ context.Context,
	projectName, _ string,
) (core.LayoutsInfo, error) {
	f.LayoutsReq = append(f.LayoutsReq, projectName)
	return f.LayoutsInfo, f.LayoutsErr
}

func (f *FakeBackend) ApplyLayout(
	_ context.Context,
	projectName, composeFile, workDir, layoutName string,
) error {
	f.AppliedLayouts = append(f.AppliedLayouts, layoutName)
	f.AppliedProjects = append(f.AppliedProjects, projectName)
	f.AppliedPaths = append(f.AppliedPaths, composeFile)
	f.AppliedWorkdirs = append(f.AppliedWorkdirs, workDir)
	return f.ApplyLayoutErr
}

func (f *FakeBackend) ProjectManager(
	_ context.Context,
	projectName, composeFile string,
) (core.ProjectManagerInfo, error) {
	f.ManagerReq = append(f.ManagerReq, projectName)
	f.ManagerPaths = append(f.ManagerPaths, composeFile)
	return f.ManagerInfo, f.ManagerErr
}

func (f *FakeBackend) SetScale(
	_ context.Context,
	projectName, composeFile, workDir, service string,
	replicas int,
) error {
	f.ScalesSet = append(f.ScalesSet, ScaleCall{
		Project:  projectName,
		Path:     composeFile,
		Workdir:  workDir,
		Service:  service,
		Replicas: replicas,
	})
	return f.SetScaleErr
}

func (f *FakeBackend) CycleScale(
	_ context.Context,
	projectName, composeFile, workDir, command string,
	set int,
) error {
	f.ScalesCycled = append(f.ScalesCycled, CycleScaleCall{
		Project: projectName,
		Path:    composeFile,
		Workdir: workDir,
		Command: command,
		Set:     set,
	})
	return f.CycleScaleErr
}

func (f *FakeBackend) SummonProjectManager(
	_ context.Context,
	projectName, composeFile, workDir string,
) error {
	f.Summoned = append(f.Summoned, SummonCall{
		Project: projectName,
		Path:    composeFile,
		Workdir: workDir,
	})
	return f.SummonErr
}

func (f *FakeBackend) ProjectDefinition(_ context.Context, projectName, _ string) (string, error) {
	f.DefRequested = append(f.DefRequested, projectName)
	return f.Definition, f.DefinitionErr
}

func (f *FakeBackend) ComposeFilePath(_ context.Context, projectName, _ string) (string, error) {
	f.PathRequested = append(f.PathRequested, projectName)
	return f.ComposePath, f.ComposePathErr
}

func (f *FakeBackend) ComposeUp(
	_ context.Context,
	projectName, _ string,
) (core.ComposeUpStream, error) {
	f.ComposeUpCalled = append(f.ComposeUpCalled, projectName)
	if f.ComposeUpErr != nil {
		return nil, f.ComposeUpErr
	}
	s := &FakeComposeUpStream{Ch: make(chan core.ComposeUpEvent, len(f.ComposeUpEvents))}
	for _, ev := range f.ComposeUpEvents {
		s.Ch <- ev
	}
	f.ComposeUpStream = s
	return s, nil
}

func (f *FakeBackend) LaunchComposeDown(
	_ context.Context,
	target core.DownTarget,
) (core.DownJob, error) {
	f.ComposeDowns = append(f.ComposeDowns, downCall(target))
	if f.ComposeDownLaunchErr != nil {
		return core.DownJob{}, f.ComposeDownLaunchErr
	}
	if job, ok := f.DownJobs[target]; ok {
		return job, nil
	}
	return core.DownJob{ID: target.Project + ".down"}, nil
}

func (f *FakeBackend) FindComposeDown(
	_ context.Context,
	target core.DownTarget,
) (core.DownJob, bool, error) {
	f.DownFinds = append(f.DownFinds, downCall(target))
	job, ok := f.DownJobs[target]
	return job, ok, nil
}

// FollowComposeDown hands out a stream that reports ComposeDownProgress and then
// the end. A job found Finished reports its end alone, as a real one does: it
// has nothing running left to report.
func (f *FakeBackend) FollowComposeDown(
	_ context.Context,
	job core.DownJob,
) (core.DownStream, error) {
	f.DownFollowed = append(f.DownFollowed, job)
	progress := f.ComposeDownProgress
	if job.Finished {
		progress = nil
	}
	s := &FakeDownStream{
		Ch:      make(chan core.DownSummary, len(progress)),
		Summary: f.ComposeDownSummary,
		OpErr:   f.ComposeDownErr,
	}
	for _, p := range progress {
		s.Ch <- p
	}
	close(s.Ch)
	return s, nil
}

func (f *FakeBackend) ListLaunchTargets(context.Context) ([]core.LaunchLocation, error) {
	return f.LaunchLocs, f.LaunchErr
}

func (f *FakeBackend) ResolveLaunchDir(
	_ context.Context,
	dir string,
) (core.LaunchLocation, error) {
	f.ResolveDirReq = append(f.ResolveDirReq, dir)
	return f.ResolveDirLoc, f.ResolveDirErr
}

func (f *FakeBackend) StartProject(_ context.Context, t core.LaunchTarget) error {
	f.StartedProjects = append(f.StartedProjects, t)
	return f.StartProjectErr
}

func (f *FakeBackend) LaunchProject(
	_ context.Context,
	t core.LaunchTarget,
) (core.LaunchOutcome, error) {
	f.LaunchedProjects = append(f.LaunchedProjects, t)
	return f.LaunchOutcome, f.LaunchProjectErr
}

func (f *FakeBackend) ForgetLaunchTarget(_ context.Context, t core.LaunchTarget) error {
	f.ForgotTargets = append(f.ForgotTargets, t)
	return f.ForgetErr
}

func (f *FakeBackend) RawView(_ context.Context, id string) (core.RawStream, error) {
	f.RawIDs = append(f.RawIDs, id)
	if f.RawErr != nil {
		return nil, f.RawErr
	}
	s := NewFakeRawStream(len(f.RawChunks) + 1)
	for _, c := range f.RawChunks {
		s.Ch <- core.RawChunk{Bytes: c}
	}
	f.RawStreams = append(f.RawStreams, s)
	return s, nil
}

// FakeRawStream is closed off the update loop (see closeRawAsync), so its
// closed state is mutex-guarded and closedCh lets a test wait for an async
// close without racing the goroutine.
type FakeRawStream struct {
	Ch        chan core.RawChunk
	closedCh  chan struct{}
	closeOnce sync.Once

	mu     sync.Mutex
	closed bool
}

func NewFakeRawStream(buf int) *FakeRawStream {
	return &FakeRawStream{Ch: make(chan core.RawChunk, buf), closedCh: make(chan struct{})}
}

func (s *FakeRawStream) Chunks() <-chan core.RawChunk { return s.Ch }

func (s *FakeRawStream) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		close(s.Ch)
		close(s.closedCh)
	})
	return nil
}

// IsClosed reports the close state without racing an async Close.
func (s *FakeRawStream) IsClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// WaitClosed blocks briefly for an async Close, failing the test if it never
// happens (closeRawAsync runs Close in a goroutine).
func (s *FakeRawStream) WaitClosed(t *testing.T) {
	t.Helper()
	select {
	case <-s.closedCh:
	case <-time.After(time.Second):
		t.Fatalf("raw stream was not closed")
	}
}

// FakeRuntimeStateStream is the runtime-state stream the fake backend hands out
// per command id. A test drives both ends: Push delivers what a monitor would
// have pushed, EndStream is the monitor leaving an active state, and
// IsClosed/WaitClosed observe the consumer's Close. Its close state is
// mutex-guarded because the watcher may close a dropped stream off the update
// loop.
type FakeRuntimeStateStream struct {
	// ID is the command id the stream was subscribed for, carried so a test
	// holding one stream can name it.
	ID string
	Ch chan core.RuntimeStateUpdate

	closedCh chan struct{}

	mu     sync.Mutex
	closed bool
	ended  bool
}

func NewFakeRuntimeStateStream(id string) *FakeRuntimeStateStream {
	return &FakeRuntimeStateStream{
		ID:       id,
		Ch:       make(chan core.RuntimeStateUpdate, 16),
		closedCh: make(chan struct{}),
	}
}

func (s *FakeRuntimeStateStream) Updates() <-chan core.RuntimeStateUpdate { return s.Ch }

// Close is the consumer's close: it records the close and ends the channel.
func (s *FakeRuntimeStateStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.closedCh)
	}
	s.end()
	return nil
}

// Push delivers one update, as a monitor's snapshot or change push would.
func (s *FakeRuntimeStateStream) Push(u core.RuntimeStateUpdate) { s.Ch <- u }

// PushState delivers one pushed view, the shape of every update but the
// terminal error.
func (s *FakeRuntimeStateStream) PushState(v core.RuntimeStateView) {
	s.Push(core.RuntimeStateUpdate{State: v})
}

// EndStream ends the stream from the monitor's side — the command left an
// active state — without the consumer having closed it.
func (s *FakeRuntimeStateStream) EndStream() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.end()
}

// end closes the update channel once. The caller holds mu.
func (s *FakeRuntimeStateStream) end() {
	if !s.ended {
		s.ended = true
		close(s.Ch)
	}
}

// IsClosed reports whether the consumer closed the stream, without racing a
// close that runs off the update loop.
func (s *FakeRuntimeStateStream) IsClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// WaitClosed blocks briefly for an async Close, failing the test if it never
// happens.
func (s *FakeRuntimeStateStream) WaitClosed(t *testing.T) {
	t.Helper()
	select {
	case <-s.closedCh:
	case <-time.After(time.Second):
		t.Fatalf("runtime state stream for %q was not closed", s.ID)
	}
}

type FakeComposeUpStream struct {
	Ch chan core.ComposeUpEvent
	// OpErr is the operation-level error; the accessor owns the name Err.
	OpErr  error
	Closed bool
}

func (s *FakeComposeUpStream) Events() <-chan core.ComposeUpEvent { return s.Ch }
func (s *FakeComposeUpStream) Err() error                         { return s.OpErr }
func (s *FakeComposeUpStream) Close() error {
	if !s.Closed {
		s.Closed = true
		close(s.Ch)
	}
	return nil
}

// FakeDownStream is a compose down job's stream with every report loaded up
// front: Ch holds the running summaries and is already closed, so a reader
// that drains it reaches the end Summary and OpErr report.
type FakeDownStream struct {
	Ch      chan core.DownSummary
	Summary core.DownSummary
	// OpErr is the end's error; the accessor owns the name Err.
	OpErr  error
	Closed bool
}

func (s *FakeDownStream) Summaries() <-chan core.DownSummary { return s.Ch }
func (s *FakeDownStream) Result() (core.DownSummary, error)  { return s.Summary, s.OpErr }
func (s *FakeDownStream) Close() error {
	s.Closed = true
	return nil
}

type FakeLogStream struct {
	Ch     chan core.LogLine
	Closed bool
}

func (s *FakeLogStream) Lines() <-chan core.LogLine { return s.Ch }
func (s *FakeLogStream) Close() error {
	if !s.Closed {
		s.Closed = true
		close(s.Ch)
	}
	return nil
}

type FakeEventStream struct {
	Ch     chan core.EventSignal
	Closed bool
}

func (s *FakeEventStream) Signals() <-chan core.EventSignal { return s.Ch }
func (s *FakeEventStream) Close() error {
	if !s.Closed {
		s.Closed = true
		close(s.Ch)
	}
	return nil
}

// Kr is a single-rune key press.
func Kr(s string) tea.KeyMsg { return tea.KeyPressMsg{Code: []rune(s)[0], Text: s} }

// The named key presses a driven model is fed.
var (
	KEnter = tea.KeyPressMsg{Code: tea.KeyEnter}
	KEsc   = tea.KeyPressMsg{Code: tea.KeyEscape}
	KTab   = tea.KeyPressMsg{Code: tea.KeyTab}
)

// MsgIsQuit reports whether a command's message is bubbletea's quit.
func MsgIsQuit(msg tea.Msg) bool {
	// tea.Quit returns a tea.QuitMsg.
	_, ok := msg.(tea.QuitMsg)
	return ok
}
