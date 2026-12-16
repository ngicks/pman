package tui_test

import (
	"slices"
	"testing"

	"gotest.tools/v3/assert"
	"gotest.tools/v3/assert/cmp"

	"github.com/ngicks/pman/pmancli/pman/tui"
	"github.com/ngicks/pman/pmanlib/pman/frame"
)

// TestBuiltinComponentsMatchWidgets pins the direction of the contract that
// matters: every built-in component name a def may reference must be a widget
// the entrypoint can actually run. The converse does not hold — a widget need
// not be dockable chrome (the launcher is a popup selector, and the switcher
// is the sole built-in component since the statusbar widget's removal).
func TestBuiltinComponentsMatchWidgets(t *testing.T) {
	widgets := tui.WidgetKeys()
	slices.Sort(widgets)
	for _, component := range frame.BuiltinComponents() {
		assert.Check(t, cmp.Contains(widgets, component))
	}
}
