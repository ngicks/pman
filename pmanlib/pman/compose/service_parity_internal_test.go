package compose

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ngicks/go-common/contextkey"

	"github.com/ngicks/pman/pmanlib/pman"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

// warnLogger returns a logger that captures records into buf and a context with
// it injected, so service-layer warnings can be asserted.
func warnLogger() (*bytes.Buffer, context.Context) {
	buf := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	return buf, contextkey.WithSlogLogger(context.Background(), logger)
}

func TestSendKeysBroadcastsToProjectCommands(t *testing.T) {
	var (
		mu  sync.Mutex
		got = map[string]pman.SendKeysRequest{}
	)
	svc := &Service{svc: testPmanSvc{
		list: func(context.Context, pman.ListRequest) ([]store.CommandEntry, error) {
			return []store.CommandEntry{
				buildTestEntry("id-alpha", "alpha"),
				buildTestEntry("id-beta", "beta"),
			}, nil
		},
		sendKeys: func(_ context.Context, id string, req pman.SendKeysRequest) error {
			mu.Lock()
			got[id] = req
			mu.Unlock()
			return nil
		},
	}}

	res, err := svc.SendKeys(context.Background(), ProjectSelection{WorkDir: "/wd"}, SendKeysOption{
		Keys: []string{"Enter"},
	})
	if err != nil {
		t.Fatalf("SendKeys failed: %v", err)
	}
	if len(res.Outcomes) != 2 {
		t.Fatalf("expected 2 outcomes, got %#v", res.Outcomes)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, id := range []string{"id-alpha", "id-beta"} {
		req, ok := got[id]
		if !ok {
			t.Fatalf("expected send-keys delivered to %q; got %#v", id, got)
		}
		if !slices.Equal(req.Keys, []string{"Enter"}) {
			t.Fatalf("unexpected keys for %q: %#v", id, req.Keys)
		}
	}
}

func TestSendKeysEmptyProjectWarns(t *testing.T) {
	buf, ctx := warnLogger()
	svc := &Service{svc: testPmanSvc{
		list: func(context.Context, pman.ListRequest) ([]store.CommandEntry, error) {
			return nil, nil
		},
	}}

	res, err := svc.SendKeys(ctx, ProjectSelection{WorkDir: "/wd", Project: "p"}, SendKeysOption{
		Keys: []string{"Enter"},
	})
	if err != nil {
		t.Fatalf("SendKeys failed: %v", err)
	}
	if len(res.Outcomes) != 0 {
		t.Fatalf("expected no outcomes for empty project, got %#v", res.Outcomes)
	}
	if !strings.Contains(buf.String(), "no commands found") {
		t.Fatalf("expected empty-project warning; got log:\n%s", buf.String())
	}
}

func TestSendKeysRequiresKeys(t *testing.T) {
	svc := &Service{svc: testPmanSvc{}}
	if _, err := svc.SendKeys(
		context.Background(),
		ProjectSelection{WorkDir: "/wd"},
		SendKeysOption{},
	); err == nil {
		t.Fatal("expected error when no keys are supplied")
	}
}

func TestCaptureScreenTargetsResolvedCommand(t *testing.T) {
	var (
		gotID  string
		gotReq pman.CaptureScreenRequest
	)
	svc := &Service{svc: testPmanSvc{
		list: func(context.Context, pman.ListRequest) ([]store.CommandEntry, error) {
			return []store.CommandEntry{
				buildTestEntry("id-alpha", "alpha"),
				buildTestEntry("id-beta", "beta"),
			}, nil
		},
		capture: func(
			_ context.Context,
			id string,
			req pman.CaptureScreenRequest,
		) ([]byte, error) {
			gotID = id
			gotReq = req
			return []byte("screen"), nil
		},
	}}

	content, err := svc.CaptureScreen(
		context.Background(),
		ProjectSelection{WorkDir: "/wd"},
		CaptureScreenOption{
			CommandName:            "alpha",
			Escapes:                true,
			AltScreen:              true,
			Quiet:                  true,
			PreserveTrailingSpaces: true,
			StartLine:              "-",
			EndLine:                "10",
		},
	)
	if err != nil {
		t.Fatalf("CaptureScreen failed: %v", err)
	}
	if string(content) != "screen" {
		t.Fatalf("expected the captured bytes passed through, got %q", content)
	}
	if gotID != "id-alpha" {
		t.Fatalf("expected capture against id-alpha, got %q", gotID)
	}
	want := pman.CaptureScreenRequest{
		Escapes:                true,
		AltScreen:              true,
		Quiet:                  true,
		PreserveTrailingSpaces: true,
		StartLine:              "-",
		EndLine:                "10",
	}
	if gotReq != want {
		t.Fatalf("unexpected request: %#v, want %#v", gotReq, want)
	}
}

func TestCaptureScreenUnknownCommandErrors(t *testing.T) {
	svc := &Service{svc: testPmanSvc{
		list: func(context.Context, pman.ListRequest) ([]store.CommandEntry, error) {
			return []store.CommandEntry{buildTestEntry("id-alpha", "alpha")}, nil
		},
	}}

	if _, err := svc.CaptureScreen(
		context.Background(),
		ProjectSelection{WorkDir: "/wd"},
		CaptureScreenOption{CommandName: "ghost"},
	); err == nil {
		t.Fatal("expected error for an unknown command name")
	}
}

// TestCaptureScreenErrorNamesComposeCommand verifies the underlying capture
// error stays readable and reachable while naming the service the caller asked
// for - the resolved pman ID alone means nothing to them.
func TestCaptureScreenErrorNamesComposeCommand(t *testing.T) {
	want := errors.New("command has no terminal screen")
	svc := &Service{svc: testPmanSvc{
		list: func(context.Context, pman.ListRequest) ([]store.CommandEntry, error) {
			return []store.CommandEntry{buildTestEntry("id-alpha", "alpha")}, nil
		},
		capture: func(context.Context, string, pman.CaptureScreenRequest) ([]byte, error) {
			return nil, want
		},
	}}

	_, err := svc.CaptureScreen(
		context.Background(),
		ProjectSelection{WorkDir: "/wd"},
		CaptureScreenOption{CommandName: "alpha"},
	)
	if !errors.Is(err, want) {
		t.Fatalf("expected the underlying error wrapped, got %v", err)
	}
	if !strings.Contains(err.Error(), `"alpha"`) {
		t.Fatalf("expected the compose command name in the error, got: %v", err)
	}
}

func TestEventsSetsProjectIDFilter(t *testing.T) {
	var gotReq pman.EventsRequest
	sub := &pman.EventsSubscription{}
	svc := &Service{svc: testPmanSvc{
		list: func(context.Context, pman.ListRequest) ([]store.CommandEntry, error) {
			return []store.CommandEntry{
				buildTestEntry("id-alpha", "alpha"),
				buildTestEntry("id-beta", "beta"),
			}, nil
		},
		events: func(_ context.Context, req pman.EventsRequest) (*pman.EventsSubscription, error) {
			gotReq = req
			return sub, nil
		},
	}}

	out, err := svc.Events(context.Background(), ProjectSelection{WorkDir: "/wd"}, EventsOption{
		NoFollow: true,
	})
	if err != nil {
		t.Fatalf("Events failed: %v", err)
	}
	if out != sub {
		t.Fatal("expected the underlying subscription to be passed through")
	}
	if !gotReq.NoFollow {
		t.Fatal("expected NoFollow to be passed through")
	}
	if !slices.Equal(gotReq.IDFilter, []string{"id-alpha", "id-beta"}) {
		t.Fatalf("expected IDFilter from project entries, got %v", gotReq.IDFilter)
	}
}

func TestEventsEmptyProjectReturnsNilAndWarns(t *testing.T) {
	buf, ctx := warnLogger()
	called := false
	svc := &Service{svc: testPmanSvc{
		list: func(context.Context, pman.ListRequest) ([]store.CommandEntry, error) {
			return nil, nil
		},
		events: func(context.Context, pman.EventsRequest) (*pman.EventsSubscription, error) {
			called = true
			return &pman.EventsSubscription{}, nil
		},
	}}

	sub, err := svc.Events(ctx, ProjectSelection{WorkDir: "/wd", Project: "p"}, EventsOption{})
	if err != nil {
		t.Fatalf("Events failed: %v", err)
	}
	if sub != nil {
		t.Fatal("expected nil subscription for empty project")
	}
	if called {
		t.Fatal("underlying svc.Events must not be called for an empty project")
	}
	if !strings.Contains(buf.String(), "no commands found") {
		t.Fatalf("expected empty-project warning; got log:\n%s", buf.String())
	}
}

func TestInspectReturnsProjectOutputsSorted(t *testing.T) {
	svc := &Service{svc: testPmanSvc{
		list: func(context.Context, pman.ListRequest) ([]store.CommandEntry, error) {
			// Intentionally out of name order to exercise the sort.
			return []store.CommandEntry{
				buildTestEntry("id-beta", "beta"),
				buildTestEntry("id-alpha", "alpha"),
			}, nil
		},
		inspect: func(_ context.Context, id string) (*pman.InspectOutput, error) {
			return &pman.InspectOutput{ID: id}, nil
		},
	}}

	out, err := svc.Inspect(context.Background(), ProjectSelection{WorkDir: "/wd"}, InspectOption{})
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("expected 2 outputs, got %d", len(out))
	}
	if out[0].ID != "id-alpha" || out[1].ID != "id-beta" {
		t.Fatalf("expected outputs sorted by command name; got %q, %q", out[0].ID, out[1].ID)
	}
}

func TestResolveCommandID(t *testing.T) {
	svc := &Service{svc: testPmanSvc{
		list: func(context.Context, pman.ListRequest) ([]store.CommandEntry, error) {
			return []store.CommandEntry{buildTestEntry("id-alpha", "alpha")}, nil
		},
	}}

	id, err := svc.ResolveCommandID(
		context.Background(), ProjectSelection{WorkDir: "/wd"}, "alpha", 0)
	if err != nil {
		t.Fatalf("resolveCommandID(alpha) failed: %v", err)
	}
	if id != "id-alpha" {
		t.Fatalf("expected id-alpha, got %q", id)
	}

	if _, err := svc.ResolveCommandID(
		context.Background(), ProjectSelection{WorkDir: "/wd"}, "ghost", 0); err == nil {
		t.Fatal("expected error for an unknown command name")
	}
}
