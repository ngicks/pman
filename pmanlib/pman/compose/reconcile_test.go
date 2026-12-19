package compose

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

// fullClosure marks every command in the spec as in-closure.
func fullClosure(spec ComposeSpec) map[string]struct{} {
	closure := make(map[string]struct{}, len(spec.Commands))
	for _, c := range spec.Commands {
		closure[c.Name] = struct{}{}
	}
	return closure
}

// recordOrder returns an action that appends each visited command name to a
// shared slice and reports a clean terminal state.
func recordOrder(mu *sync.Mutex, order *[]string) graphAction {
	return func(_ context.Context, _ *reconcileGraph, v *graphVertex) actionResult {
		mu.Lock()
		*order = append(*order, string(v.ID))
		mu.Unlock()
		zero := 0
		return actionResult{State: model.EventTypeExited, ExitCode: &zero}
	}
}

// before reports whether a appears before b in order.
func before(order []string, a, b string) bool {
	ia := slices.Index(order, a)
	ib := slices.Index(order, b)
	return ia >= 0 && ib >= 0 && ia < ib
}

func TestBuildReconcileGraphVirtualEdges(t *testing.T) {
	spec := reconcileSpec(
		reconcileCmd("api"),
		reconcileCmd("worker", AfterSpec{Name: "api", Condition: ConditionRunning}),
	)
	g := buildReconcileGraph(spec, nil, fullClosure(spec), nil)

	begin := g.Vertices[beginVertex]
	end := g.Vertices[endVertex]
	if len(begin.Children) != 2 || len(end.Parents) != 2 {
		t.Fatalf("begin/end must connect every command: begin=%d end=%d",
			len(begin.Children), len(end.Parents))
	}

	worker := g.Vertices["worker"]
	// worker's parents: begin + api.
	if _, ok := worker.Parents[beginVertex]; !ok {
		t.Fatal("worker should have begin as a parent")
	}
	if edge, ok := worker.Parents["api"]; !ok || edge.Condition != ConditionRunning {
		t.Fatalf("worker should depend on api with running condition, got %#v", worker.Parents)
	}
	// api's children: end + worker.
	if _, ok := g.Vertices["api"].Children["worker"]; !ok {
		t.Fatal("api should have worker as a dependent child")
	}
}

// TestWalkUpVisitsDependentsBeforeDependencies exercises the up-walk direction:
// dependents are reconciled before the dependencies they sit on. This validates
// the reusable graph for stop/down stop phases.
func TestWalkUpVisitsDependentsBeforeDependencies(t *testing.T) {
	// Linear chain a -> b -> c (c depends on b depends on a) plus an independent d.
	spec := reconcileSpec(
		reconcileCmd("a"),
		reconcileCmd("b", AfterSpec{Name: "a", Condition: ConditionRunning}),
		reconcileCmd("c", AfterSpec{Name: "b", Condition: ConditionRunning}),
		reconcileCmd("d"),
	)
	g := buildReconcileGraph(spec, nil, fullClosure(spec), nil)

	var (
		mu    sync.Mutex
		order []string
	)
	g.walk(context.Background(), walkFromEnd, 4, recordOrder(&mu, &order))

	if len(order) != 4 {
		t.Fatalf("expected all four commands visited, got %v", order)
	}
	if !before(order, "c", "b") || !before(order, "b", "a") {
		t.Fatalf("up walk must visit dependents before dependencies, got %v", order)
	}
}

// TestWalkDownVisitsDependenciesBeforeDependents is the mirror: dependencies are
// reconciled before dependents during a down walk.
func TestWalkDownVisitsDependenciesBeforeDependents(t *testing.T) {
	spec := reconcileSpec(
		reconcileCmd("a"),
		reconcileCmd("b", AfterSpec{Name: "a", Condition: ConditionRunning}),
		reconcileCmd("c", AfterSpec{Name: "b", Condition: ConditionRunning}),
	)
	g := buildReconcileGraph(spec, nil, fullClosure(spec), nil)

	var (
		mu    sync.Mutex
		order []string
	)
	g.walk(context.Background(), walkFromBegin, 4, recordOrder(&mu, &order))

	if !before(order, "a", "b") || !before(order, "b", "c") {
		t.Fatalf("down walk must visit dependencies before dependents, got %v", order)
	}
}

// TestWalkDownClosureExcludesUntargetedCommands verifies vertices outside the
// closure are never acted on, while their snapshot can still satisfy an edge.
func TestWalkDownClosureExcludesUntargetedCommands(t *testing.T) {
	spec := reconcileSpec(
		reconcileCmd("api"),
		reconcileCmd("worker", AfterSpec{Name: "api", Condition: ConditionRunning}),
	)
	// Only worker is targeted; api is out of closure but already running.
	closure := map[string]struct{}{"worker": {}}
	snaps := map[string]commandSnapshot{
		"api": {State: model.EventTypeRunning},
	}
	g := buildReconcileGraph(spec, snaps, closure, nil)

	var (
		mu    sync.Mutex
		order []string
	)
	g.walk(context.Background(), walkFromBegin, 4, recordOrder(&mu, &order))

	if !slices.Equal(order, []string{"worker"}) {
		t.Fatalf("only the in-closure worker should be acted on, got %v", order)
	}
	if g.Vertices["worker"].Err != nil {
		t.Fatalf("worker should be satisfied by api's running snapshot, got %v",
			g.Vertices["worker"].Err)
	}
}

// healthSnapshot is the snapshot of a single replica in state whose current
// run has health status (none when status is empty).
func healthSnapshot(state model.EventType, status model.HealthStatus) commandSnapshot {
	entry := store.CommandEntry{State: state}
	if status != "" {
		entry.Health = &model.HealthState{Status: status}
	}
	return commandSnapshot{
		Instances: []instanceSnapshot{{ScaleIndex: 1, State: state, Entry: entry}},
		State:     state,
	}
}

func TestWalkDownHealthyOutOfClosure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		snap    commandSnapshot
		blocked bool
	}{
		{
			name: "healthy",
			snap: healthSnapshot(model.EventTypeRunning, model.HealthStatusHealthy),
		},
		{
			name:    "starting",
			snap:    healthSnapshot(model.EventTypeRunning, model.HealthStatusStarting),
			blocked: true,
		},
		{
			name:    "unhealthy",
			snap:    healthSnapshot(model.EventTypeRunning, model.HealthStatusUnhealthy),
			blocked: true,
		},
		{
			name:    "not running",
			snap:    healthSnapshot(model.EventTypeExited, ""),
			blocked: true,
		},
		{name: "absent", snap: commandSnapshot{}, blocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := reconcileSpec(
				reconcileCmd("api"),
				reconcileCmd("worker", AfterSpec{Name: "api", Condition: ConditionHealthy}),
			)
			closure := map[string]struct{}{"worker": {}}
			g := buildReconcileGraph(
				spec, map[string]commandSnapshot{"api": tc.snap}, closure, nil)

			var (
				mu    sync.Mutex
				order []string
			)
			g.walk(context.Background(), walkFromBegin, 4, recordOrder(&mu, &order))

			worker := g.Vertices["worker"]
			if !tc.blocked {
				if worker.Err != nil || !slices.Equal(order, []string{"worker"}) {
					t.Fatalf("worker should start on a healthy api, got order %v err %v",
						order, worker.Err)
				}
				return
			}
			if len(order) != 0 || !worker.Blocked {
				t.Fatalf("worker should be blocked, got order %v", order)
			}
			want := `dependency "api" is not healthy and is outside the reconciliation set`
			if worker.Err == nil || worker.Err.Error() != want {
				t.Fatalf("worker error = %v, want %q", worker.Err, want)
			}
		})
	}
}

func TestWalkDownHealthyInClosure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		res     actionResult
		wantErr string
	}{
		{
			name: "healthy",
			res:  actionResult{State: model.EventTypeRunning, Healthy: true},
		},
		{
			name: "unhealthy",
			res: actionResult{
				State:     model.EventTypeRunning,
				HealthErr: errors.New("command is unhealthy"),
			},
			wantErr: `dependency "api" did not become healthy: command is unhealthy`,
		},
		{
			name:    "not awaited",
			res:     actionResult{State: model.EventTypeRunning},
			wantErr: `dependency "api" was not observed healthy`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := reconcileSpec(
				reconcileCmd("api"),
				reconcileCmd("worker", AfterSpec{Name: "api", Condition: ConditionHealthy}),
			)
			g := buildReconcileGraph(spec, nil, fullClosure(spec), nil)
			if !g.anyDependentNeedsHealthy("api") || g.anyDependentNeedsCompletion("api") {
				t.Fatal("api should be awaited for health and not for completion")
			}

			var (
				mu    sync.Mutex
				order []string
			)
			g.walk(context.Background(), walkFromBegin, 4,
				func(_ context.Context, _ *reconcileGraph, v *graphVertex) actionResult {
					mu.Lock()
					order = append(order, string(v.ID))
					mu.Unlock()
					if v.ID == "api" {
						return tc.res
					}
					return actionResult{State: model.EventTypeRunning}
				})

			worker := g.Vertices["worker"]
			if g.Vertices["api"].Err != nil {
				t.Fatalf("a failed health wait must not fail api: %v", g.Vertices["api"].Err)
			}
			if tc.wantErr == "" {
				if worker.Err != nil || !slices.Equal(order, []string{"api", "worker"}) {
					t.Fatalf("worker should start after api, got order %v err %v",
						order, worker.Err)
				}
				return
			}
			if !slices.Equal(order, []string{"api"}) {
				t.Fatalf("worker must not start, got order %v", order)
			}
			if worker.Err == nil || worker.Err.Error() != tc.wantErr {
				t.Fatalf("worker error = %v, want %q", worker.Err, tc.wantErr)
			}
		})
	}
}
