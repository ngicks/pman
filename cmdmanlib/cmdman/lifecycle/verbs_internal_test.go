package lifecycle

import (
	"context"
	"errors"
	"strings"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/model"
)

// markHook runs true at each of events under onError.
func markHook(
	name string,
	onError model.OnError,
	events ...model.LifecycleEvent,
) model.LifecycleHook {
	h := model.LifecycleHook{Name: name, Events: map[model.LifecycleEvent]model.LifecycleExec{}}
	for _, ev := range events {
		h.Events[ev] = model.LifecycleExec{Args: []string{"true"}, OnError: onError}
	}
	return h
}

// trace records the exec commands started and the verb itself, in order.
func trace(f *fakeBackend, verb string) func(context.Context) error {
	return func(context.Context) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, verb)
		return nil
	}
}

func startsAndVerbs(calls []string) []string {
	var out []string
	for _, c := range calls {
		switch {
		case strings.HasPrefix(c, "start "):
			name := strings.TrimPrefix(c, "start web.hook.")
			out = append(out, name)
		case !strings.Contains(c, " "):
			out = append(out, c)
		}
	}
	return out
}

func TestVerbsRunPreThenVerbThenPost(t *testing.T) {
	type verb func(*Runner, context.Context, Owner, Options, func(context.Context) error) (
		Outcome, error)
	for _, tc := range []struct {
		name string
		pre  model.LifecycleEvent
		post model.LifecycleEvent
		run  verb
	}{
		{"create", model.LifecycleCreatePre, model.LifecycleCreatePost, (*Runner).Create},
		{"start", model.LifecycleStartPre, model.LifecycleStartPost, (*Runner).Start},
		{"stop", model.LifecycleStopPre, model.LifecycleStopPost, (*Runner).Stop},
		{"remove", model.LifecycleRemovePre, model.LifecycleRemovePost, (*Runner).Remove},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBackend()
			o := testOwner(markHook("m", "", model.LifecycleEvents()...))

			_, err := tc.run(f.runner(), t.Context(), o, Options{}, trace(f, "verb"))

			assert.NilError(t, err)
			assert.DeepEqual(t, startsAndVerbs(f.callLog()), []string{
				"m." + string(tc.pre), "verb", "m." + string(tc.post),
			})
		})
	}
}

func TestFailingPreSkipsTheVerb(t *testing.T) {
	f := newFakeBackend()
	f.run = func(string, CommandSpec) fakeRun { return fakeRun{exit: new(1)} }
	o := testOwner(markHook("m", "", model.LifecycleStopPre, model.LifecycleStopPost))

	_, err := f.runner().Stop(t.Context(), o, Options{}, trace(f, "verb"))

	assert.Assert(t, IsHookError(err), "got %v", err)
	assert.DeepEqual(t, startsAndVerbs(f.callLog()), []string{"m.stop_pre"})
}

func TestVerbErrorIsNoHookError(t *testing.T) {
	f := newFakeBackend()
	o := testOwner(markHook("m", "", model.LifecycleStopPost))
	failed := errors.New("stop failed")

	_, err := f.runner().Stop(t.Context(), o, Options{},
		func(context.Context) error { return failed })

	assert.Assert(t, errors.Is(err, failed))
	assert.Assert(t, !IsHookError(err))
}

func TestOnErrorOfPreAndPost(t *testing.T) {
	for _, tc := range []struct {
		onError  model.OnError
		force    bool
		wantErr  bool
		wantPost bool
		phase    Phase
	}{
		{onError: model.OnErrorFail, wantErr: true, phase: PhaseFailed},
		{onError: model.OnErrorFail, force: true, wantPost: true, phase: PhaseWarning},
		{onError: model.OnErrorContinue, wantPost: true, phase: PhaseWarning},
		{onError: model.OnErrorIgnore, wantPost: true, phase: PhaseIgnored},
	} {
		name := string(tc.onError)
		if tc.force {
			name += " forced"
		}
		t.Run(name, func(t *testing.T) {
			f := newFakeBackend()
			f.run = func(name string, _ CommandSpec) fakeRun {
				if strings.HasSuffix(name, ".start_pre") {
					return fakeRun{exit: new(1)}
				}
				return fakeRun{exit: new(0)}
			}
			obs := &recordingObserver{}
			o := testOwner(
				markHook("pre", tc.onError, model.LifecycleStartPre),
				markHook("post", "", model.LifecycleStartPost),
			)

			_, err := f.runner().Start(t.Context(), o,
				Options{Observer: obs, Force: tc.force}, trace(f, "verb"))

			assert.Equal(t, err != nil, tc.wantErr, "got %v", err)
			assert.Equal(t, obs.phases("pre")[1], tc.phase)
			want := []string{"pre.start_pre"}
			if tc.wantPost {
				want = append(want, "verb", "post.start_post")
			}
			assert.DeepEqual(t, startsAndVerbs(f.callLog()), want)
		})
	}
}

func TestRemoveRunsStopReleasesAndRemovesLeftExecs(t *testing.T) {
	for _, keep := range []bool{false, true} {
		name := "runs stop releases"
		if keep {
			name = "keeps stop releases"
		}
		t.Run(name, func(t *testing.T) {
			f := newFakeBackend()
			f.run = func(string, CommandSpec) fakeRun {
				return fakeRun{exit: new(0), stdout: []string{"port-1"}}
			}
			port := model.LifecycleHook{
				Name:     "port",
				Resource: "port",
				Events: map[model.LifecycleEvent]model.LifecycleExec{
					model.LifecycleStartPre: {Args: []string{"alloc"}},
					model.LifecycleStopPost: {Args: []string{"free"}},
				},
			}
			o := testOwner(port)
			_, _, err := runEvent(t.Context(), f, o, Options{}, model.LifecycleStartPre)
			assert.NilError(t, err)
			left := ExecCommandName(o.Name, "old", model.LifecycleStartPost)
			f.put(CommandSpec{
				Name:   left,
				Labels: execLabels(o.Name, nil, "old", model.LifecycleStartPost),
			}, model.EventTypeExited)

			out, err := f.runner().Remove(t.Context(), o, Options{KeepStopReleases: keep},
				trace(f, "verb"))

			assert.NilError(t, err)
			assert.Assert(t, out.Removed)
			_, leftKept := f.get(left)
			assert.Assert(t, !leftKept, "the exec commands of a removed owner go")
			_, held := holderValue(f, o, "port")
			assert.Equal(t, held, keep)
		})
	}
}

func TestRemovePostFailureStillRemoves(t *testing.T) {
	f := newFakeBackend()
	f.run = func(string, CommandSpec) fakeRun { return fakeRun{exit: new(1)} }
	o := testOwner(markHook("m", "", model.LifecycleRemovePost))

	out, err := f.runner().Remove(t.Context(), o, Options{}, trace(f, "verb"))

	assert.Assert(t, IsHookError(err))
	assert.Assert(t, out.Removed)
	_, kept := f.get(ExecCommandName(o.Name, "m", model.LifecycleRemovePost))
	assert.Assert(t, !kept, "the failed exec command of a removed owner goes with it")
}

func TestRunRelease(t *testing.T) {
	f := newFakeBackend()
	var got CommandSpec
	f.run = func(_ string, spec CommandSpec) fakeRun {
		got = spec
		return fakeRun{exit: new(0)}
	}
	h := Holder{
		Owner:   "gone",
		Key:     "net",
		Value:   "net-1",
		Release: &Release{Event: model.LifecycleRemovePost, Args: []string{"rm"}},
		Dir:     "/wd",
		Env:     []string{ENV_CMDMAN_LIFECYCLE_HOOK_NAME + "=slot"},
		Context: testOwner().Context,
	}
	assert.NilError(t, f.runner().PutHolder(t.Context(), h))

	warning, _, err := f.runner().RunRelease(t.Context(), h, Options{})

	assert.NilError(t, err)
	assert.NilError(t, warning)
	assert.Equal(t, got.Name, ExecCommandName("gone", "slot", model.LifecycleRemovePost))
	for key, want := range map[string]string{
		ENV_CMDMAN_RESOURCE_KEY:   "net",
		"X_RESOURCE_KEY":          "net",
		ENV_CMDMAN_RESOURCE_VALUE: "net-1",
		"X_RESOURCE_VALUE":        "net-1",
	} {
		v, ok := envValue(got.Env, key)
		assert.Assert(t, ok, "env %s is missing", key)
		assert.Equal(t, v, want)
	}
	_, held := f.get(h.Name())
	assert.Assert(t, !held)
}

func TestHolderRoundTrip(t *testing.T) {
	f := newFakeBackend()
	h := Holder{
		Owner: "web",
		Key:   "net",
		Value: "net-123",
		Release: &Release{
			Event: model.LifecycleStopPost, Args: []string{"podman", "network", "rm"},
			OnError: model.OnErrorIgnore,
		},
		Dir:     "/wd/web",
		Env:     []string{"A=1"},
		Context: testOwner().Context,
	}
	assert.NilError(t, f.runner().PutHolder(t.Context(), h))

	stored, ok := f.get(HolderName("web", "net"))
	assert.Assert(t, ok)
	assert.DeepEqual(t, stored.Labels, map[string]string{
		"x.project":        "proj",
		LabelIntermediate:  IntermediateHolder,
		LabelOwner:         "web",
		LabelResourceKey:   "net",
		LabelResourceValue: "net-123",
		LabelResourceRelease: `{"event":"stop_post","args":["podman","network","rm"],` +
			`"on_error":"ignore"}`,
		LabelEnvAliases: `{"CMDMAN_LIFECYCLE_HOOK_EVENT":"X_HOOK_EVENT",` +
			`"CMDMAN_LIFECYCLE_HOOK_NAME":"X_HOOK_NAME","CMDMAN_RESOURCE_KEY":"X_RESOURCE_KEY",` +
			`"CMDMAN_RESOURCE_VALUE":"X_RESOURCE_VALUE"}`,
	})
	decoded, err := DecodeHolder(stored)
	assert.NilError(t, err)
	assert.DeepEqual(t, decoded, h)
	assert.Assert(t, decoded.ReleasedAtStop())
	assert.Equal(t, decoded.HookName(), "net", "the key stands in for an unnamed hook")
}

func TestForcedHooks(t *testing.T) {
	hooks := []model.LifecycleHook{{
		Name: "h",
		Events: map[model.LifecycleEvent]model.LifecycleExec{
			model.LifecycleStopPre:    {Args: []string{"a"}},
			model.LifecycleStopPost:   {Args: []string{"b"}, OnError: model.OnErrorFail},
			model.LifecycleRemovePre:  {Args: []string{"c"}, OnError: model.OnErrorContinue},
			model.LifecycleRemovePost: {Args: []string{"d"}, OnError: model.OnErrorIgnore},
		},
	}}

	got := forcedHooks(hooks)

	want := map[model.LifecycleEvent]model.OnError{
		model.LifecycleStopPre:    model.OnErrorContinue,
		model.LifecycleStopPost:   model.OnErrorContinue,
		model.LifecycleRemovePre:  model.OnErrorContinue,
		model.LifecycleRemovePost: model.OnErrorIgnore,
	}
	for ev, onError := range want {
		assert.Equal(t, got[0].Events[ev].OnError, onError, "%s", ev)
	}
	assert.Equal(t, hooks[0].Events[model.LifecycleStopPre].OnError, model.OnError(""),
		"the input is left as it is")
}
