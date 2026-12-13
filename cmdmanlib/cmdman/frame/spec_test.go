package frame_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/frame"
	"github.com/ngicks/cmdman/cmdmanlib/pkg/muxctl"
	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/go-common/contextkey"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/assert/cmp"
)

// normalize decodes content and normalizes it with a discarding logger.
func normalize(t *testing.T, content string) (frame.Spec, error) {
	t.Helper()
	raw, err := frame.Decode(strings.NewReader(content))
	assert.NilError(t, err)
	return frame.Normalize(context.Background(), "", raw)
}

func TestNormalize(t *testing.T) {
	spec, err := normalize(t, `
frame:
  - edge: left
    size: 20%
    component: switcher
  - edge: bottom
    size: 2
    component: switcher
  - edge: right
    size: 30%
    command: ["btop"]
    managed: true
`)
	assert.NilError(t, err)
	assert.Equal(t, len(spec.Entries), 3)

	assert.Equal(t, spec.Entries[0].Edge, frame.EdgeLeft)
	assert.Equal(t, spec.Entries[0].Size, muxctl.Size{N: 20, Percent: true})
	assert.Equal(t, spec.Entries[0].Component, frame.ComponentSwitcher)
	assert.Assert(t, spec.Entries[0].Command == nil)

	assert.Equal(t, spec.Entries[1].Edge, frame.EdgeBottom)
	assert.Equal(t, spec.Entries[1].Size, muxctl.Size{N: 2, Absolute: true})

	assert.Equal(t, spec.Entries[2].Edge, frame.EdgeRight)
	assert.Equal(t, spec.Entries[2].Managed, true)
	assert.DeepEqual(t, spec.Entries[2].Command, []string{"btop"})
	assert.Equal(t, spec.Entries[2].Component, "")
}

// A frame entry has no siblings to share a ratio with, so a bare number is
// cells — the spelling IDEA.md's example uses — where muxctl reads it as a
// proportional weight.
func TestNormalize_SizeSpellings(t *testing.T) {
	for _, tc := range []struct {
		scalar string
		want   muxctl.Size
	}{
		{"2", muxctl.Size{N: 2, Absolute: true}},
		{`"2"`, muxctl.Size{N: 2, Absolute: true}},
		{"2c", muxctl.Size{N: 2, Absolute: true}},
		{"20%", muxctl.Size{N: 20, Percent: true}},
		{"100%", muxctl.Size{N: 100, Percent: true}},
	} {
		t.Run(tc.scalar, func(t *testing.T) {
			spec, err := normalize(t, "frame:\n  - edge: top\n    size: "+tc.scalar+
				"\n    component: switcher\n")
			assert.NilError(t, err)
			assert.Equal(t, spec.Entries[0].Size, tc.want)
		})
	}
}

func TestNormalize_Errors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "no entries",
			content: "frame: []\n",
			want:    "no entries",
		},
		{
			name:    "missing frame key",
			content: "other: 1\n",
			want:    "no entries",
		},
		{
			name:    "unknown edge",
			content: "frame:\n  - edge: middle\n    size: 2\n    component: switcher\n",
			want:    `unknown edge "middle"`,
		},
		{
			name:    "missing edge",
			content: "frame:\n  - size: 2\n    component: switcher\n",
			want:    "edge is required",
		},
		{
			name:    "missing size",
			content: "frame:\n  - edge: top\n    component: switcher\n",
			want:    "size is required",
		},
		{
			name: "both component and command",
			content: "frame:\n  - edge: top\n    size: 2\n    component: switcher\n" +
				"    command: [btop]\n",
			want: "mutually exclusive",
		},
		{
			name:    "neither component nor command",
			content: "frame:\n  - edge: top\n    size: 2\n",
			want:    "one of component: or command: is required",
		},
		{
			name:    "unknown component",
			content: "frame:\n  - edge: top\n    size: 2\n    component: clock\n",
			want:    `unknown component "clock"`,
		},
		{
			// A widget is not a component: project-manager is popup-summoned
			// only, so a def naming it is as unknown as a clock (D6).
			name:    "widget that is not a built-in component",
			content: "frame:\n  - edge: top\n    size: 2\n    component: project-manager\n",
			want:    `unknown component "project-manager"`,
		},
		{
			name: "managed on a component entry",
			content: "frame:\n  - edge: top\n    size: 2\n    component: switcher\n" +
				"    managed: true\n",
			want: "managed: applies to command: entries only",
		},
		{
			name:    "entry index in the message",
			content: "frame:\n  - edge: top\n    size: 2\n    component: switcher\n  - edge: top\n",
			want:    "entry 1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := normalize(t, tc.content)
			assert.Assert(t, err != nil, "expected an error")
			assert.Assert(t, cmp.Contains(err.Error(), tc.want))
		})
	}
}

// Sizes are rejected by the shared muxctl grammar, so the frame layer inherits
// its bounds.
func TestNormalize_InvalidSizes(t *testing.T) {
	for _, scalar := range []string{"0", "-1", "101%", "0%", "wide", `""`} {
		t.Run(scalar, func(t *testing.T) {
			_, err := frame.Decode(strings.NewReader(
				"frame:\n  - edge: top\n    size: " + scalar + "\n    component: switcher\n",
			))
			assert.Assert(t, err != nil, "expected a decode error")
		})
	}
}

func TestNormalize_WarnsUnknownFields(t *testing.T) {
	raw, err := frame.Decode(strings.NewReader(`
name: mine
frame:
  - edge: top
    size: 2
    component: switcher
    zorder: 3
    kolor: red
`))
	assert.NilError(t, err)

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	ctx := contextkey.WithSlogLogger(context.Background(), logger)

	spec, err := frame.Normalize(ctx, "/conf/frame/mine.yaml", raw)
	assert.NilError(t, err)
	assert.Equal(t, len(spec.Entries), 1)

	out := buf.String()
	assert.Assert(t, cmp.Contains(out, "ignoring unrecognized top-level field"))
	assert.Assert(t, cmp.Contains(out, "field=name"))
	assert.Assert(t, cmp.Contains(out, "ignoring unrecognized entry field"))
	assert.Assert(t, cmp.Contains(out, "entry=0"))
	// One warning per stray key, sorted.
	assert.Assert(t, strings.Index(out, "field=kolor") < strings.Index(out, "field=zorder"))
}

// A managed entry's hooks: reaches Spec untouched, so the create path can hand
// it to the supervised command's CommandConfig.Hooks (D17).
func TestNormalize_Hooks(t *testing.T) {
	spec, err := normalize(t, `
frame:
  - edge: right
    size: 30%
    command: ["tail", "-f", "app.log"]
    managed: true
    hooks:
      bell:
        action: block
        exec: ["notify-send", "done"]
      title:
        action: passthrough
`)
	assert.NilError(t, err)
	assert.DeepEqual(t, spec.Entries[0].Hooks, model.HookSet{
		model.HookEventBell: {
			Action: model.HookActionBlock,
			Exec:   []string{"notify-send", "done"},
		},
		model.HookEventTitle: {Action: model.HookActionPassthrough},
	})
}

// Hooks are monitor behavior: an entry with no supervised command behind it has
// nothing to attach them to, so they warn and are dropped rather than pretending
// to take effect. A component entry can never be managed, so it lands here too.
func TestNormalize_HooksWithoutManagedWarn(t *testing.T) {
	for _, tc := range []struct {
		name  string
		entry string
	}{
		{
			name:  "ephemeral command entry",
			entry: "    command: [btop]\n",
		},
		{
			name:  "component entry",
			entry: "    component: switcher\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := frame.Decode(strings.NewReader(
				"frame:\n  - edge: top\n    size: 2\n" + tc.entry +
					"    hooks:\n      bell:\n        action: block\n",
			))
			assert.NilError(t, err)

			var buf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&buf, nil))
			ctx := contextkey.WithSlogLogger(context.Background(), logger)

			spec, err := frame.Normalize(ctx, "/conf/frame/mine.yaml", raw)
			assert.NilError(t, err)
			assert.Assert(t, spec.Entries[0].Hooks == nil)

			out := buf.String()
			assert.Assert(t, cmp.Contains(out, "ignoring hooks:"))
			assert.Assert(t, cmp.Contains(out, "entry=0"))
			assert.Assert(t, cmp.Contains(out, "/conf/frame/mine.yaml"))
		})
	}
}

// A kept hook set is validated at load time so a typo names the def file rather
// than surfacing later at the create path.
func TestNormalize_HooksInvalid(t *testing.T) {
	_, err := normalize(t, "frame:\n  - edge: top\n    size: 2\n    command: [btop]\n"+
		"    managed: true\n    hooks:\n      bel:\n        action: block\n")
	assert.Assert(t, err != nil, "expected an error")
	assert.Assert(t, cmp.Contains(err.Error(), `unknown event "bel"`))
	assert.Assert(t, cmp.Contains(err.Error(), "entry 0"))
}

func TestBuiltinComponents(t *testing.T) {
	assert.DeepEqual(t, frame.BuiltinComponents(), []string{"switcher"})
	assert.Assert(t, frame.IsBuiltinComponent(frame.ComponentSwitcher))
	assert.Assert(t, !frame.IsBuiltinComponent("clock"))
}
