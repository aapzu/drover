package ui

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type dragKind int

const (
	dragNone dragKind = iota
	dragPending
	dragCard
	dragColumn
	dragPreview
	dragLane
	dragAssistant
	dragSelect
	dragForward
)

// throttled reports whether motion during the drag may be dropped: the drag
// only follows the pointer, and its release applies the final position.
func (k dragKind) throttled() bool {
	switch k {
	case dragPending, dragCard, dragColumn, dragPreview, dragLane, dragAssistant:
		return true
	}
	return false
}

type dragState struct {
	kind     dragKind
	task     string
	fromCol  int
	col      int
	colX     int
	x, y     int
	startX   int
	startY   int
	clickAt  time.Time
	clickFor string
	target   mouseTarget
	sel      selTarget
}

// moved reports whether the pointer at x, y is far enough from where the press
// began to turn it into a drag.
func (d dragState) moved(x, y int) bool { return abs(x-d.startX) >= 2 || y != d.startY }

const doubleClick = 400 * time.Millisecond

// isDoubleClick reports whether this press on card id follows one on it a
// moment ago.
func (m Model) isDoubleClick(id string) bool {
	return m.drag.clickFor == id && time.Since(m.drag.clickAt) < doubleClick
}

func (m Model) updateMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.mode != modeBoard && m.mode != modeLive && m.mode != modeFilter && m.mode != modeAssistant && m.mode != modeQuick {
		m.drag = dragState{}
		return m, nil
	}
	l := m.layout()
	if target, ok := m.forwardTarget(msg, l); ok {
		return m.forwardMouse(target, msg, l)
	}
	switch {
	case msg.Action == tea.MouseActionPress && (msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown):
		h := l.hitTest(m, msg.X, msg.Y)
		if h.kind == hitAssistant || h.kind == hitAssistantEdge || h.kind == hitAssistantTitle {
			return m.wheelAssistant(msg, l)
		}
		if h.kind == hitPreview || h.kind == hitPreviewEdge {
			if name, ok := m.wheelTarget(); ok {
				x, y := l.previewCell(msg)
				m.keys.send(wheelJob(name, msg.Button == tea.MouseButtonWheelUp, x, y))
				cmd := m.requestPreview(true)
				return m, cmd
			}
			if name, ok := m.pagerTarget(); ok {
				m.keys.send(pageJob(name, msg.Button == tea.MouseButtonWheelUp))
				cmd := m.requestPreview(true)
				return m, cmd
			}
			if msg.Button == tea.MouseButtonWheelUp {
				return m.scrollPreview(3)
			}
			return m.scrollPreview(-3)
		}
		if m.mode == modeLive || m.mode == modeAssistant || (h.kind != hitCard && h.kind != hitColumn) {
			return m, nil
		}
		m.col = h.col
		if m.mode == modeQuick {
			m.mode = modeBoard
		}
		key := tea.KeyMsg{Type: tea.KeyDown}
		if msg.Button == tea.MouseButtonWheelUp {
			key.Type = tea.KeyUp
		}
		return m.updateBoard(key)

	case msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft:
		h := l.hitTest(m, msg.X, msg.Y)
		m.drag = dragState{clickAt: m.drag.clickAt, clickFor: m.drag.clickFor}
		m.sel, m.assist.sel = selection{}, selection{}
		switch h.kind {
		case hitCard:
			m.mode = modeBoard
			m.col = h.col
			m.selected[m.columns()[h.col].ID] = h.task.ID
			if m.isDoubleClick(h.task.ID) {
				m.drag = dragState{}
				return m.updateBoard(tea.KeyMsg{Type: tea.KeyEnter})
			}
			m.drag = dragState{kind: dragPending, task: h.task.ID, fromCol: h.col,
				startX: msg.X, startY: msg.Y, x: msg.X, y: msg.Y, clickAt: time.Now(), clickFor: h.task.ID}
		case hitColumn:
			m.mode = modeBoard
			m.col = h.col
		case hitQuick:
			m.mode = modeQuick
			if h.task == nil {
				break
			}
			m.quickSel = h.task.ID
			if m.isDoubleClick(h.task.ID) {
				m.drag = dragState{}
				return m.updateQuick(tea.KeyMsg{Type: tea.KeyEnter})
			}
			m.drag = dragState{clickAt: time.Now(), clickFor: h.task.ID}
		case hitColumnEdge:
			m.drag = dragState{kind: dragColumn, col: h.col, colX: h.box.x}
		case hitPreviewEdge:
			m.drag = dragState{kind: dragPreview}
		case hitLaneEdge:
			m.drag = dragState{kind: dragLane}
		case hitAssistantEdge:
			m.drag = dragState{kind: dragAssistant}
		case hitPreview:
			m = m.beginSelect(l, selPreview, msg.X, msg.Y)
			if m.mode != modeLive {
				return m.startLive()
			}
		case hitAssistantTitle:
			cmd := m.zoomAssistant()
			return m, cmd
		case hitAssistant:
			if m.assist.running() {
				m = m.beginSelect(l, selAssistant, msg.X, msg.Y)
			}
			if m.mode != modeAssistant {
				cmd := m.focusAssistant()
				return m, cmd
			}
		}

	case msg.Action == tea.MouseActionMotion:
		switch m.drag.kind {
		case dragPending:
			if m.drag.moved(msg.X, msg.Y) {
				m.drag.kind = dragCard
			}
			m.drag.x, m.drag.y = msg.X, msg.Y
		case dragCard:
			m.drag.x, m.drag.y = msg.X, msg.Y
		case dragColumn, dragPreview, dragLane, dragAssistant:
			m = m.resizeTo(m.drag, l, msg.X, msg.Y)
		case dragSelect:
			return m.extendSelection(l, msg.X, msg.Y)
		}

	case msg.Action == tea.MouseActionRelease:
		d := m.drag
		m.drag = dragState{clickAt: d.clickAt, clickFor: d.clickFor}
		if d.kind == dragPending && d.moved(msg.X, msg.Y) {
			d.kind = dragCard
		}
		switch d.kind {
		case dragCard:
			m.drag = dragState{}
			h := l.hitTest(m, msg.X, msg.Y)
			t := m.task(d.task)
			if t == nil || (h.kind != hitCard && h.kind != hitColumn && h.kind != hitColumnEdge) || h.col == d.fromCol {
				return m, nil
			}
			target := m.columns()[h.col]
			m.col = h.col
			m.selected[target.ID] = t.ID
			cmd := m.moveCmd(t, target)
			return m, cmd
		case dragColumn, dragPreview, dragLane, dragAssistant:
			m = m.resizeTo(d, l, msg.X, msg.Y)
			m.savePrefs()
		case dragSelect:
			if text := m.pane(d.sel, l).selectedText(); strings.TrimSpace(text) != "" {
				return m, copyText(text)
			}
		}
	}
	return m, nil
}

// resizeTo applies a resize drag d with the pointer at x, y. The release applies
// it too, so a motion the event filter dropped can't leave the size stale.
func (m Model) resizeTo(d dragState, l layout, x, y int) Model {
	switch d.kind {
	case dragColumn:
		if d.col >= len(m.columns()) {
			return m
		}
		id := m.columns()[d.col].ID
		m.prefs.ColumnWidths[id] = clamp(x-d.colX+2, minResizedWidth, m.columnsWidth())
	case dragPreview:
		m.prefs.PreviewHeight = clamp(l.bodyY+l.bodyH-y, minPreviewHeight, l.bodyH-minBoardHeight)
	case dragLane:
		if lo, hi := laneBounds(l.boardH); lo <= hi {
			m.prefs.ReviewLaneHeight = clamp(l.bodyY+l.boardH-y, lo, hi)
		}
	case dragAssistant:
		m.prefs.AssistantWidth = m.clampAssistantWidth(m.width - x)
	}
	return m
}

// mouseTarget is a pane whose agent reads mouse reports.
type mouseTarget struct {
	session   string
	assistant bool
}

// forwardTarget is the pane msg belongs to: a press inside the live preview
// or the focused assistant panel, or the motion and release that follow such
// a press.
func (m Model) forwardTarget(msg tea.MouseMsg, l layout) (mouseTarget, bool) {
	if msg.Action != tea.MouseActionPress {
		return m.drag.target, m.drag.kind == dragForward
	}
	switch msg.Button {
	case tea.MouseButtonLeft, tea.MouseButtonMiddle, tea.MouseButtonRight:
		preview, previewOK := m.clickTarget()
		assistant, assistantOK := m.assistantClickTarget()
		if !previewOK && !assistantOK {
			return mouseTarget{}, false
		}
		switch l.hitTest(m, msg.X, msg.Y).kind {
		case hitPreview:
			return mouseTarget{session: preview}, previewOK
		case hitAssistant:
			return mouseTarget{session: assistant, assistant: true}, assistantOK
		}
	}
	return mouseTarget{}, false
}

func (m Model) forwardMouse(t mouseTarget, msg tea.MouseMsg, l layout) (tea.Model, tea.Cmd) {
	x, y := l.previewCell(msg)
	focused := m.mode == modeLive
	refresh := func() tea.Cmd { return m.requestPreview(true) }
	if t.assistant {
		x, y = l.assistantCell(msg)
		focused = m.mode == modeAssistant
		refresh = func() tea.Cmd { return afterKey(m.captureAssistantCmd()) }
	}
	switch msg.Action {
	case tea.MouseActionPress:
		m.drag = dragState{kind: dragForward, target: t}
		m.sel, m.assist.sel = selection{}, selection{}
	case tea.MouseActionMotion:
		if focused {
			m.keys.sendDroppable(mouseJob(t.session, msg, x, y))
		}
		return m, nil
	case tea.MouseActionRelease:
		m.drag = dragState{}
	}
	m.keys.send(mouseJob(t.session, msg, x, y))
	return m, refresh()
}

// extendSelection moves the selection's end to the cell under the pointer,
// scrolling its pane when the pointer is on or past the pane's border.
func (m Model) extendSelection(l layout, x, y int) (tea.Model, tea.Cmd) {
	t := m.drag.sel
	var cmd tea.Cmd
	if d := edgeScroll(m.pane(t, l), y); d != 0 {
		var next tea.Model
		next, cmd = m.scrollPane(t, d)
		m = next.(Model)
	}
	p := m.pane(t, l)
	if pt, ok := p.pointAt(x, y); ok {
		m.setSel(t, p.extend(p.sel, pt))
	}
	return m, cmd
}

// scrollPane scrolls pane t up by lines, if it has history to scroll.
func (m Model) scrollPane(t selTarget, lines int) (tea.Model, tea.Cmd) {
	if t == selAssistant {
		return m.scrollAssistant(lines)
	}
	if cur := m.current(); cur == nil || !m.showsCapture(cur) {
		return m, nil
	}
	return m.scrollPreview(lines)
}

func edgeScroll(p selPane, y int) int {
	switch {
	case y < p.y0:
		return 1
	case y >= p.y0+p.h:
		return -1
	}
	return 0
}

// dropTarget is the column a dragged card would land in, or -1.
func (m Model) dropTarget(l layout) int {
	if m.drag.kind != dragCard {
		return -1
	}
	h := l.hitTest(m, m.drag.x, m.drag.y)
	if h.kind != hitCard && h.kind != hitColumn && h.kind != hitColumnEdge {
		return -1
	}
	if h.col == m.drag.fromCol {
		return -1
	}
	return h.col
}

// overlay draws fg over base with its top-left corner at x, y.
func overlay(base, fg string, x, y int) string {
	lines := strings.Split(base, "\n")
	for i, fl := range strings.Split(fg, "\n") {
		row := y + i
		if row < 0 || row >= len(lines) {
			continue
		}
		bl := lines[row]
		if pad := x - ansi.StringWidth(bl); pad > 0 {
			bl += strings.Repeat(" ", pad)
		}
		lines[row] = ansi.Truncate(bl, x, "") + fl + ansi.TruncateLeft(bl, x+lipgloss.Width(fl), "")
	}
	return strings.Join(lines, "\n")
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
