package compose

import (
	"context"

	"github.com/ngicks/pman/common/logdriver"
	"github.com/ngicks/pman/pmanlib/pman"
	"github.com/ngicks/pman/pmanlib/pman/lifecycle"
	"github.com/ngicks/pman/pmanlib/pman/mux"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

var _ pmanSvc = (*pman.Service)(nil)

// pmanSvc is the minimal interface the compose package needs from pman.Service.
// Defined here (consumer side) per the small-interface-at-consumer rule.
// *pman.Service satisfies this interface.
//
// Nothing here serves the frame verbs. The seam a default_frame's managed entry
// needs is [mux.FrameSvc], which no pman type answers to; it reaches compose
// as its own dependency instead (see [WithFrameSvc]), so mirroring the service
// stays a mirror of the service.
type pmanSvc interface {
	Config() pman.PmanConfig
	Start(ctx context.Context, req pman.StartRequest) error
	Wait(ctx context.Context, req pman.WaitRequest) ([]pman.WaitResult, error)
	List(ctx context.Context, req pman.ListRequest) ([]store.CommandEntry, error)
	Create(ctx context.Context, req pman.CreateRequest) (*pman.CreateResult, error)
	Remove(ctx context.Context, req pman.RemoveRequest) ([]pman.RemoveResult, error)
	Stop(ctx context.Context, req pman.StopRequest) ([]pman.StopResult, error)
	Signal(ctx context.Context, idOrName string, sig int32) error
	Logs(ctx context.Context, req pman.LogsRequest) (logdriver.Reader, error)
	Inspect(ctx context.Context, idOrName string) (*pman.InspectOutput, error)
	Events(ctx context.Context, req pman.EventsRequest) (*pman.EventsSubscription, error)
	OpenAttachSession(ctx context.Context, idOrName string) (*pman.Session, error)
	SendKeys(ctx context.Context, idOrName string, req pman.SendKeysRequest) error
	CaptureScreen(
		ctx context.Context,
		idOrName string,
		req pman.CaptureScreenRequest,
	) ([]byte, error)
	RecordComposeHistory(ctx context.Context, req pman.ComposeHistoryRequest) error
	LifecycleRelease(
		ctx context.Context,
		h lifecycle.Holder,
		opt pman.LifecycleOption,
	) (warning error, out lifecycle.Outcome, err error)
	PutResourceHolder(ctx context.Context, h lifecycle.Holder) error
	RuntimeStates(
		ctx context.Context,
		entries []store.CommandEntry,
		opt pman.RuntimeStatesOption,
	) map[string]pman.RuntimeState
}

// Service wraps a pmanSvc with compose-specific reconciliation logic.
// It is testable without the CLI.
type Service struct {
	svc pmanSvc
	// reporter receives lifecycle state-trace events during create, up, start,
	// stop, restart, down and scale. nil disables reporting (see report).
	reporter Reporter
	// frameSvc is the seam [Service.MuxUp] hands to mux for the default_frame it
	// shows (V9). nil is the "no service behind the frame verbs" value; see
	// [WithFrameSvc] for who sets it and what a def costs when nobody did.
	frameSvc mux.FrameSvc
	// parallelLimit bounds how many replicas one stop, down or restart stops at
	// a time. Below 1 is unbounded (see [WithParallelLimit]).
	parallelLimit int
}

// NewService constructs a compose.Service from an existing pman.Service.
// Options such as WithReporter customize the service.
//
// A nil svc is allowed and yields a Service with no underlying pman service
// (s.svc stays a genuine nil interface, not a typed-nil pointer). Such a Service
// is valid only for verbs that never consume the underlying service — e.g.
// [Service.MuxDown], whose teardown needs only the project identity, and
// [Service.MuxLs], which degrades its live replica counts to "unknown".
func NewService(svc *pman.Service, opts ...ServiceOption) *Service {
	s := &Service{}
	// Guard the assignment so a nil *pman.Service does not become a non-nil
	// interface holding a typed-nil pointer (which would defeat s.svc != nil).
	if svc != nil {
		s.svc = svc
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// runtimeStates dials the given commands' monitors under the overall budget
// every glance-style listing shares ([pman.RuntimeStatesBudget]). The dial
// timeout underneath is per socket, so a project whose monitors are all gone
// would otherwise spend it once per batch of workers — and `ps` completes a TAB
// press.
func (s *Service) runtimeStates(
	ctx context.Context,
	entries []store.CommandEntry,
) map[string]pman.RuntimeState {
	ctx, cancel := context.WithTimeout(ctx, pman.RuntimeStatesBudget)
	defer cancel()
	return s.svc.RuntimeStates(ctx, entries, pman.RuntimeStatesOption{})
}
