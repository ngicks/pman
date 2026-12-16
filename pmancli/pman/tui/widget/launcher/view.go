package launcher

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/ngicks/pman/pmancli/pman/tui/internal/core"
)

// The launcher fills its window edge to edge (D27): `tmux display-popup` already
// creates the small centered window and draws its border, then hands the program
// that window as its whole terminal. Drawing another box inside it would waste
// popup space and double the borders.
const (
	// launcherHeadLines is the input line plus the blank under it, and
	// launcherPaneTop the first row either pane draws on with nothing between them
	// — the baseline paneTop() adds the suggestion list's lines to (D43).
	launcherHeadLines = 2
	launcherPaneTop   = launcherHeadLines + 1
	launcherGapLines  = 1
	// launcherLeftPct is the locations pane's share of the width: the left pane
	// carries paths, the right one names.
	launcherLeftPct = 55
	// launcherMenuRows caps the suggestion list (D43). It is an aid to typing and
	// the panes under it are what the launcher is for, so it takes a few rows at
	// most and says how many candidates that left out.
	launcherMenuRows = 6
)

var (
	styleLauncherPrompt = lipgloss.NewStyle().Foreground(core.ColorAccent)
	styleLauncherWork   = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	styleLauncherFail   = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
)

// launcherSpinnerFrames animates the in-flight marker (D29). This family is one
// cell wide under every runewidth condition; the ◐◓◑◒ half-circles were the other
// candidate but ◐ and ◑ are East-Asian Ambiguous, so two of their four frames
// would measure 2 without the core.Cells pin — a spinner that changes width would
// jitter the whole name column as it turns.
var launcherSpinnerFrames = []string{"◜", "◝", "◞", "◟"}

// launcherMarker is what one row's marker slot shows. bell stays false until the
// monitor serves runtime state (phase 2, D12/D23); the precedence lives here
// already so wiring it up is one assignment rather than a rewrite.
type launcherMarker struct {
	starting bool
	bell     bool
	running  bool
}

// glyph is the raw glyph the marker slot shows. Precedence: a bring-up in flight
// outranks everything, because it is the state the user just asked for and the
// one that is about to change (D29); then an unread bell (D23); then the status
// dot; nothing at all when the entry is neither running nor starting. render
// draws exactly this glyph, so the width math and the drawing cannot pick
// different ones.
func (mk launcherMarker) glyph(frame int) string {
	switch {
	case mk.starting:
		return launcherSpinnerFrames[frame%len(launcherSpinnerFrames)]
	case !mk.running:
		return ""
	case mk.bell:
		return core.GlyphBell
	default:
		// Hollow, not filled: a running project that has reported nothing is
		// "nothing said so far", not a claim that all is idle (D24).
		return core.GlyphHollow
	}
}

// render is the marker slot, styled.
func (mk launcherMarker) render(frame int, bg core.RowBg) string {
	g := mk.glyph(frame)
	switch {
	case g == "":
		return ""
	case mk.starting:
		// Yellow like `working`: something is happening and you did not ask for it
		// to need you.
		return bg.Style(styleLauncherWork).Render(g)
	case g == core.GlyphBell:
		return bg.Plain(g)
	default:
		return bg.Style(core.StyleMarkerIdle).Render(g)
	}
}

// View implements tea.Model.
func (m Model) View() tea.View {
	v := tea.NewView(m.viewContent())
	v.AltScreen = m.altScreen
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

func (m Model) viewContent() string {
	if m.quitting || m.width == 0 || m.height == 0 {
		return ""
	}
	out, _, _ := m.screen()
	return out
}

// launcherPane is where a pane's rows landed: the screen line of each visible
// row and the row's index within its list. A click is resolved against the rows
// that were actually drawn rather than against a position computed a second time.
type launcherPane struct {
	x0, x1  int   // screen x range, x1 exclusive
	rowLine []int // screen y of each visible row
	cursor  []int // the row's index within its list
}

func (p launcherPane) at(x, y int) (int, bool) {
	if x < p.x0 || x >= p.x1 {
		return 0, false
	}
	for k, line := range p.rowLine {
		if y == line {
			return p.cursor[k], true
		}
	}
	return 0, false
}

// clickAt moves the left cursor or toggles a project, whichever pane was hit,
// and focuses that pane so the keyboard carries on from where you clicked (D31).
// It also takes back a teardown waiting to be confirmed: the click is about to
// move the cursor, and a question left standing over another row would be
// answered about the wrong project.
func (m Model) clickAt(x, y int) Model {
	m.pendingDown = core.DownTarget{}
	if y == 0 {
		// Clicking the text area puts the keyboard back in it.
		m.focus = zoneInput
		return m
	}
	_, left, right := m.screen()
	// The click is resolved against the screen as it was drawn, list included, and
	// only then is the list dropped: it is an input-zone affordance, and the
	// keyboard has just left the input zone (D43).
	if i, ok := left.at(x, y); ok {
		m.focus = zoneLeft
		if i != m.leftSel {
			m.leftSel, m.rightSel, m.rightOff = i, 0, 0
		}
		return m.closeMenu().clampLeft()
	}
	if i, ok := right.at(x, y); ok {
		m.focus, m.rightSel = zoneRight, i
		return m.closeMenu().clampRight().toggle()
	}
	return m
}

// launcherWheelStep is how far one wheel notch scrolls.
const launcherWheelStep = 3

// wheel scrolls the pane the pointer is over, cursor unmoved — scrolling away
// from the cursor is what a wheel is for (D31).
func (m Model) wheel(msg tea.MouseWheelMsg) Model {
	d := launcherWheelStep
	switch msg.Button {
	case tea.MouseWheelUp:
		d = -launcherWheelStep
	case tea.MouseWheelDown:
	default:
		return m
	}
	leftW, _ := m.widths()
	if msg.X < leftW {
		n := len(m.matched())
		m.leftOff = min(max(m.leftOff+d, 0), max(n-1, 0))
		return m
	}
	li, ok := m.currentLoc()
	if !ok {
		return m
	}
	m.rightOff = min(max(m.rightOff+d, 0), max(len(m.locs[li].projects)-1, 0))
	return m
}

// paneTop is the first row either pane draws on: the head lines, plus whatever
// the suggestion list is spending under the input (D43).
func (m Model) paneTop() int { return launcherPaneTop + m.menuGrid().lines() }

func (m Model) budget() int {
	return max(m.height-m.paneTop()-launcherGapLines-len(m.footerLines()), 1)
}

// menuGrid is where the suggestion list's candidates land: a zsh-style grid
// filled row-major, windowed to the rows the screen can spare. It is derived
// rather than stored so a resize re-lays it out, and the window follows the
// insertion rather than stranding it off the bottom of a long list.
type menuGrid struct {
	cell   int // one candidate's column width, in cells
	cols   int
	off    int // the first grid row on screen
	rows   int // grid rows on screen, 0 when the list cannot be drawn at all
	hidden int // candidates the window leaves out, above it and below it
	tail   int // the line the "+N more" count spends, 0 when nothing is hidden
}

func (g menuGrid) lines() int { return g.rows + g.tail }

func (m Model) menuGrid() menuGrid {
	n := len(m.menu.cands)
	if n == 0 || m.width <= 0 {
		return menuGrid{}
	}
	cell := 0
	for _, l := range m.menu.labels {
		cell = max(cell, core.Cells.StringWidth(l))
	}
	// A gutter either side of the widest label, and never wider than the window:
	// a column that overruns it would be truncated to nothing worth reading.
	cell = min(cell+2, m.width)
	cols := max(m.width/cell, 1)
	total := (n + cols - 1) / cols
	// What the list may spend, computed from the window rather than from budget()
	// — budget() is computed from *this*, through paneTop. The panes keep a row
	// and the footer keeps its lines: a suggestion that hides the list it is
	// suggesting into is no help at all.
	fit := min(
		launcherMenuRows,
		m.height-launcherPaneTop-launcherGapLines-len(m.footerLines())-1,
	)
	g := menuGrid{cell: cell, cols: cols, rows: min(total, fit)}
	if total > g.rows {
		g.rows, g.tail = g.rows-1, 1
	}
	if g.rows <= 0 {
		// Nothing but the count would be left, which says nothing at all.
		return menuGrid{}
	}
	if m.menu.sel >= 0 {
		g.off = min(max(m.menu.sel/cols-g.rows+1, 0), total-g.rows)
	}
	g.hidden = n - (min(n, (g.off+g.rows)*cols) - g.off*cols)
	return g
}

// menuLines is the suggestion list as it is drawn: one line per grid row, the
// candidate now in the input carrying the cursor block its pane rows carry, and
// a count of whatever did not fit.
func (m Model) menuLines() []string {
	g := m.menuGrid()
	if g.rows == 0 {
		return nil
	}
	out := make([]string, 0, g.lines())
	for r := g.off; r < g.off+g.rows; r++ {
		var b strings.Builder
		for c := range g.cols {
			i := r*g.cols + c
			if i >= len(m.menu.labels) {
				break
			}
			bg, st := core.BgNone, m.weakStyle()
			if i == m.menu.sel {
				bg, st = core.BgAccent, lipgloss.NewStyle().Bold(true)
			}
			b.WriteString(bg.Style(st).Render(core.PadCells(" "+m.menu.labels[i], g.cell)))
		}
		out = append(out, core.PadLine(b.String(), m.width, core.BgNone))
	}
	if g.tail > 0 {
		out = append(out, core.PadLine(
			core.StyleActive.Render(fmt.Sprintf("  +%d more", g.hidden)), m.width, core.BgNone))
	}
	return out
}

func (m Model) widths() (leftW, rightW int) {
	leftW = max(m.width*launcherLeftPct/100, 1)
	if m.width >= 24 {
		leftW = min(max(leftW, 12), m.width-12)
	}
	return leftW, max(m.width-leftW-1, 1)
}

// screen renders the whole window edge to edge and reports both panes' row maps.
func (m Model) screen() (out string, left, right launcherPane) {
	leftW, rightW := m.widths()
	f := m.matched()
	scope := "history"
	if m.filter != "" {
		scope = fmt.Sprintf("%d/%d", len(f), len(m.locs))
	}
	lines := append([]string{m.inputLine(scope)}, m.menuLines()...)
	lines = append(lines, "")

	leftRows, leftMap := m.leftPane(leftW, f)
	rightRows, rightMap := m.rightPane(rightW)
	lines = append(lines, m.paneHead("locations", leftW, m.focus == zoneLeft)+
		core.StyleActive.Render("│")+m.paneHead(m.rightTitle(), rightW, m.focus == zoneRight))
	for i := range max(len(leftRows), len(rightRows)) {
		l, r := strings.Repeat(" ", leftW), ""
		if i < len(leftRows) {
			l = leftRows[i]
		}
		if i < len(rightRows) {
			r = rightRows[i]
		}
		lines = append(lines, l+core.StyleActive.Render("│")+r)
	}
	foot := m.footerLines()
	for len(lines) < m.height-len(foot) {
		lines = append(lines, "")
	}
	lines = append(lines, foot...)
	if len(lines) > m.height {
		lines = lines[:m.height]
	}
	leftMap.x0, leftMap.x1 = 0, leftW
	rightMap.x0, rightMap.x1 = leftW+1, m.width
	// Nothing may exceed the window: a popup is narrow and a spilling line would
	// wrap, pushing every row below it off its own line.
	return lipgloss.NewStyle().MaxWidth(m.width).Render(strings.Join(lines, "\n")),
		leftMap, rightMap
}

// inputLine is the text area. Its focus has to be legible at a glance, since
// whether a letter types or acts depends on it: focused, the prompt is lit and
// carries a cursor block; unfocused, both go dim and the block is gone.
func (m Model) inputLine(scope string) string {
	if m.focus != zoneInput {
		text := m.filter
		if text == "" {
			text = "(no filter)"
		}
		return core.StyleActive.Render("› " + text + "   " + scope)
	}
	return styleLauncherPrompt.Render("› ") + m.filter + styleLauncherPrompt.Render("▌") +
		core.StyleActive.Render("   "+scope)
}

func (m Model) paneHead(s string, w int, focused bool) string {
	st := core.StyleActive
	if focused {
		st = styleLauncherPrompt
	}
	return core.PadLine(st.Render(" "+s), w, core.BgNone)
}

func (m Model) rightTitle() string {
	li, ok := m.currentLoc()
	if !ok {
		return "projects"
	}
	return "projects at " + m.locs[li].label()
}

// leftPane draws the locations: marker, git-aware label, and as much of the path
// as the column can spare.
func (m Model) leftPane(w int, f []int) ([]string, launcherPane) {
	var (
		out []string
		pm  launcherPane
	)
	cost := make([]int, len(f))
	for i := range cost {
		cost[i] = 1
	}
	top := m.paneTop()
	n := rowWindow(cost, m.leftOff, m.budget())
	for k := range n {
		idx := m.leftOff + k
		l := m.locs[f[idx]]
		bg := launcherRowBg(idx == m.leftSel, m.focus == zoneLeft)
		mk := l.marker()
		gap := strings.Repeat(" ", max(core.MarkerSlot-core.GlyphWidth(mk.glyph(m.spin)), 0))
		row := bg.Plain(core.MarkerMargin) + mk.render(m.spin, bg) +
			bg.Style(lipgloss.NewStyle().Bold(idx == m.leftSel)).Render(gap+l.label())
		if tw := w - lipgloss.Width(row) - 2; tw >= 10 {
			tail := core.ShortPath(l.Dir, tw)
			gap := max(w-lipgloss.Width(row)-lipgloss.Width(tail)-1, 0)
			row += bg.Plain(strings.Repeat(" ", gap)) +
				bg.Style(core.StyleActive).Render(tail) + bg.Plain(" ")
		}
		pm.rowLine = append(pm.rowLine, top+len(out))
		pm.cursor = append(pm.cursor, idx)
		out = append(out, core.PadLine(row, w, bg))
	}
	switch {
	case len(f) == 0 && !m.loaded:
		out = append(out, core.PadLine(core.StyleActive.Render("  loading…"), w, core.BgNone))
	case len(f) == 0:
		out = append(
			out,
			core.PadLine(core.StyleActive.Render("  no location matches"), w, core.BgNone),
		)
	}
	if hidden := len(f) - m.leftOff - n; hidden > 0 {
		out = append(
			out,
			core.PadLine(
				core.StyleActive.Render(fmt.Sprintf("  … %d more", hidden)),
				w,
				core.BgNone,
			),
		)
	}
	return out, pm
}

// rightPane draws the projects at the selected location: a toggle box, the
// running marker, the project name and the compose file it comes from.
func (m Model) rightPane(w int) ([]string, launcherPane) {
	var (
		out []string
		pm  launcherPane
	)
	li, ok := m.currentLoc()
	if !ok {
		return out, pm
	}
	ps := m.locs[li].projects
	if len(ps) == 0 {
		return []string{
			core.PadLine(core.StyleActive.Render("  no compose file here"), w, core.BgNone),
		}, pm
	}
	cost := m.rightCost(li)
	top := m.paneTop()
	n := rowWindow(cost, m.rightOff, m.budget())
	for k := range n {
		idx := m.rightOff + k
		p := ps[idx]
		bg := launcherRowBg(idx == m.rightSel, m.focus == zoneRight)
		box := "[ ]"
		if p.enabled {
			box = "[x]"
		}
		mk := launcherMarker{starting: p.starting, running: p.Running}
		gap := strings.Repeat(" ", max(core.MarkerSlot-core.GlyphWidth(mk.glyph(m.spin)), 0))
		row := bg.Plain(core.MarkerMargin) + bg.Style(m.weakStyle()).Render(box) + bg.Plain(" ") +
			mk.render(m.spin, bg) +
			bg.Style(lipgloss.NewStyle().Bold(idx == m.rightSel)).Render(gap+p.Name)
		file := p.File
		if !p.HasMux {
			file += " · no mux"
		}
		if fw := w - lipgloss.Width(row) - 2; fw >= 6 {
			f := core.ShortPath(file, fw)
			gap := max(w-lipgloss.Width(row)-lipgloss.Width(f)-1, 0)
			row += bg.Plain(strings.Repeat(" ", gap)) +
				bg.Style(core.StyleActive).Render(f) + bg.Plain(" ")
		}
		pm.rowLine = append(pm.rowLine, top+len(out))
		pm.cursor = append(pm.cursor, idx)
		out = append(out, core.PadLine(row, w, bg))
		if li == m.failedLoc && idx == m.failedPrj {
			// Keep-and-surface (D10): the row stays, the reason it cannot land is
			// spelled out under it, with the removal offer where removal is the
			// answer. core.PadLine truncates from the right, which is what a message
			// wants — core.ShortPath's keep-the-tail is for paths only.
			out = append(
				out,
				core.PadLine(styleLauncherFail.Render("  ✖ "+m.failureText(p)), w, core.BgNone),
			)
		}
	}
	if hidden := len(ps) - m.rightOff - n; hidden > 0 {
		out = append(
			out,
			core.PadLine(
				core.StyleActive.Render(fmt.Sprintf("  … %d more", hidden)),
				w,
				core.BgNone,
			),
		)
	}
	return out, pm
}

// failureText is the inline error line: the reason, plus the removal offer only
// for the entry whose file is gone — ctrl+d drops a history row, and a compose
// file that merely fails to parse is not one to forget.
func (m Model) failureText(p launcherProject) string {
	text := m.failedMsg
	if text == "" {
		text = p.Problem
	}
	if p.Missing {
		text += " · ctrl+d drops it"
	}
	return text
}

func (m Model) footerLines() []string {
	var full string
	switch {
	case m.cycling():
		// The list only ever shows over the input zone, and shift+tab is a key
		// nobody finds without being told.
		full = "tab next · shift+tab prev · enter accept · esc cancel · type to filter"
	case m.menuOpen():
		// Nothing is in the input yet, so there is nothing for enter to accept:
		// offering it would promise the query a step that goes to the locations.
		full = "tab next · shift+tab prev · esc cancel · type to filter"
	case m.focus == zoneInput:
		full = "type to filter · tab complete · ↑↓ move · enter → locations · esc clear/quit"
	case m.focus == zoneLeft:
		full = "j/k move · enter → projects · s start · S launch · d/D down · / input · esc back"
	case m.focus == zoneRight:
		full = "space toggle · s start enabled · S launch · d/D down · / input · esc ← locations"
	}
	if m.width < lipgloss.Width(full) {
		full = "enter → · j/k move · s start · S launch · d/D down · / input · esc back"
	}
	hints := core.StyleActive.Render(full)
	// The question comes before the note, since the next key answers it.
	if m.pendingDown.Project != "" {
		return []string{
			styleLauncherWork.Render("· " + core.ComposeDownPrompt(m.pendingDown.Project)),
			hints,
		}
	}
	if m.note != "" {
		return []string{styleLauncherPrompt.Render("· " + m.note), hints}
	}
	return []string{hints}
}

// launcherRowBg is the background a row carries. The cursor of the unfocused
// pane keeps the weaker block, so both panes show where they stand without
// competing (D31 kept the dual cursor).
func launcherRowBg(cursor, focused bool) core.RowBg {
	switch {
	case cursor && focused:
		return core.BgAccent
	case cursor:
		return core.BgWeak
	}
	return core.BgNone
}

// deriveWeak recomputes the toggle-box shade from whatever the terminal has
// reported so far, so the two answers may arrive in either order (D26).
func (m Model) deriveWeak() Model {
	if weak := core.DeriveWeak(m.termFg, m.termBg, m.fgDark); weak != nil {
		m.weak = weak
	}
	return m
}

func (m Model) weakStyle() lipgloss.Style { return core.WeakStyle(m.weak) }
