package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/store"
)

func wheelDown(x, y int) tea.MouseMsg {
	return mouse(tea.MouseActionPress, tea.MouseButtonWheelDown, x, y)
}

func TestWheelOverBoard(t *testing.T) {
	tests := []struct {
		name   string
		live   bool
		button tea.MouseButton
		col    int
		card   string
	}{
		{"moves the selection", false, tea.MouseButtonWheelDown, 0, "c0-t1"},
		{"keeps the live card selected", true, tea.MouseButtonWheelDown, 1, "c1-t0"},
		{"left keeps the selection", false, tea.MouseButtonWheelLeft, 1, "c1-t0"},
		{"right keeps the selection", false, tea.MouseButtonWheelRight, 1, "c1-t0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := testModel(120, 40, 2, 3)
			m.col = 1
			if tt.live {
				m.snap.Live = map[string]string{"c1-t0": "sess"}
				m.mode = modeLive
			}
			y := m.layout().bodyY + columnHeaderHeight + 1

			next, _ := m.Update(mouse(tea.MouseActionPress, tt.button, 1, y))
			got := next.(Model)
			if got.col != tt.col || got.current().ID != tt.card || got.mode != m.mode {
				t.Fatalf("mode %v col %d card %s", got.mode, got.col, got.current().ID)
			}
		})
	}
}

func TestWheelOverPreviewScrollsInLiveMode(t *testing.T) {
	m := testModel(120, 40, 2, 3)
	m.snap.Live = map[string]string{"c0-t0": "sess"}
	m.mode = modeLive
	m.previewHistory = 100
	l := m.layout()

	up := mouse(tea.MouseActionPress, tea.MouseButtonWheelUp, 5, l.previewY+2)
	next, _ := m.Update(up)
	got := next.(Model)
	if got.mode != modeLive || got.previewScroll != 3 {
		t.Fatalf("mode %v scroll %d", got.mode, got.previewScroll)
	}
}

func TestHorizontalWheelOverPreviewDoesNotScroll(t *testing.T) {
	m := testModel(120, 40, 2, 3)
	m.snap.Live = map[string]string{"c0-t0": "sess"}
	m.mode = modeLive
	m.previewHistory = 100
	m.previewScroll = 3
	l := m.layout()

	for _, button := range []tea.MouseButton{tea.MouseButtonWheelLeft, tea.MouseButtonWheelRight} {
		msg := mouse(tea.MouseActionPress, button, 5, l.previewY+2)
		next, _ := m.Update(msg)
		if got := next.(Model).previewScroll; got != 3 {
			t.Fatalf("button %v moved scroll to %d", button, got)
		}
	}
}

func sentJob(m Model) (keyJob, bool) {
	select {
	case job := <-m.keys.jobs:
		return job, true
	default:
		return keyJob{}, false
	}
}

func TestWheelPagesAgentThatHasNoHistoryAndIgnoresTheMouse(t *testing.T) {
	setup := func(md mode) Model {
		m := testModel(120, 40, 1, 1)
		id := m.snap.Tasks[0].ID
		m.snap.Live = map[string]string{id: "sess"}
		m.keys = &keySender{jobs: make(chan keyJob, 4)}
		m.previewFor = id
		m.mode = md
		return m
	}
	y := setup(modeLive).layout().previewY + 3
	for _, c := range []struct {
		name   string
		button tea.MouseButton
		want   string
	}{
		{"up", tea.MouseButtonWheelUp, "PPage"},
		{"down", tea.MouseButtonWheelDown, "NPage"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := setup(modeLive)
			m.Update(mouse(tea.MouseActionPress, c.button, 10, y))
			job, ok := sentJob(m)
			if !ok || job.session != "sess" || job.key != c.want {
				t.Fatalf("sent %+v (sent=%v), want key %q to sess", job, ok, c.want)
			}
		})
	}
	t.Run("not on the board", func(t *testing.T) {
		m := setup(modeBoard)
		m.Update(mouse(tea.MouseActionPress, tea.MouseButtonWheelUp, 10, y))
		if job, ok := sentJob(m); ok {
			t.Fatalf("sent %+v from the board", job)
		}
	})
	t.Run("not when tmux has history", func(t *testing.T) {
		m := setup(modeLive)
		m.previewHistory = 100
		next, _ := m.Update(mouse(tea.MouseActionPress, tea.MouseButtonWheelUp, 10, y))
		if job, ok := sentJob(m); ok {
			t.Fatalf("sent %+v despite history", job)
		}
		if got := next.(Model).previewScroll; got != 3 {
			t.Fatalf("previewScroll = %d, want 3", got)
		}
	})
	t.Run("not for a stale preview", func(t *testing.T) {
		m := setup(modeLive)
		m.previewFor = "other"
		m.Update(mouse(tea.MouseActionPress, tea.MouseButtonWheelUp, 10, y))
		if job, ok := sentJob(m); ok {
			t.Fatalf("sent %+v for another task's preview", job)
		}
	})
	t.Run("not when the agent isn't running", func(t *testing.T) {
		m := setup(modeLive)
		m.snap.Live = nil
		m.Update(mouse(tea.MouseActionPress, tea.MouseButtonWheelUp, 10, y))
		if job, ok := sentJob(m); ok {
			t.Fatalf("sent %+v without a live session", job)
		}
	})
}

func TestWheelGoesToAgentThatTracksMouse(t *testing.T) {
	setup := func() Model {
		m := testModel(120, 40, 1, 1)
		id := m.snap.Tasks[0].ID
		m.snap.Live = map[string]string{id: "sess"}
		m.keys = &keySender{jobs: make(chan keyJob, 4)}
		m.previewFor, m.previewMouse = id, true
		return m
	}
	l := setup().layout()
	cases := []struct {
		name   string
		button tea.MouseButton
		x, y   int
		want   string
	}{
		{"up", tea.MouseButtonWheelUp, 10, l.previewY + 3, "\x1b[<64;10;3M"},
		{"down", tea.MouseButtonWheelDown, 10, l.previewY + 3, "\x1b[<65;10;3M"},
		{"left border", tea.MouseButtonWheelUp, 0, l.previewY + 3, "\x1b[<64;1;3M"},
		{"right border", tea.MouseButtonWheelUp, 119, l.previewY + 3, "\x1b[<64;118;3M"},
		{"top border", tea.MouseButtonWheelUp, 10, l.previewY, "\x1b[<64;10;1M"},
		{"bottom border", tea.MouseButtonWheelUp, 10, l.previewY + l.previewH - 1, fmt.Sprintf("\x1b[<64;10;%dM", l.previewH-2)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := setup()
			m.Update(mouse(tea.MouseActionPress, c.button, c.x, c.y))
			job, ok := sentJob(m)
			if !ok || job.session != "sess" || job.literal != c.want {
				t.Fatalf("sent %+v (sent=%v), want %q to sess", job, ok, c.want)
			}
		})
	}

	t.Run("a burst captures once", func(t *testing.T) {
		m := setup()
		y := l.previewY + 3
		next, first := m.Update(mouse(tea.MouseActionPress, tea.MouseButtonWheelUp, 10, y))
		_, second := next.Update(mouse(tea.MouseActionPress, tea.MouseButtonWheelUp, 10, y))
		if first == nil || second != nil {
			t.Fatalf("first wheel captured %v, second %v", first != nil, second != nil)
		}
	})

	scrolls := map[string]func(*Model){
		"pane has scrollback": func(m *Model) { m.previewHistory = 50 },
		"agent ignores mouse": func(m *Model) { m.previewMouse = false },
		"stale selection":     func(m *Model) { m.previewFor = "other" },
	}
	for name, mutate := range scrolls {
		t.Run(name, func(t *testing.T) {
			m := setup()
			mutate(&m)
			m.Update(mouse(tea.MouseActionPress, tea.MouseButtonWheelUp, 10, l.previewY+3))
			if job, ok := sentJob(m); ok {
				t.Fatalf("sent %+v, want the preview to scroll instead", job)
			}
		})
	}
}

// mouseModel is three columns of two cards with a temp project root so saving the layout works.
func mouseModel(t *testing.T) Model { return mouseModelWith(t, 2) }

func mouseModelWith(t *testing.T, tasksPerColumn int) Model {
	t.Helper()
	m := testModel(120, 40, 3, tasksPerColumn)
	m.eng = &engine.Engine{Root: t.TempDir()}
	return m
}

func mouse(action tea.MouseAction, button tea.MouseButton, x, y int) tea.MouseMsg {
	return tea.MouseMsg{X: x, Y: y, Action: action, Button: button}
}

func mousePress(x, y int) tea.MouseMsg { return mouse(tea.MouseActionPress, tea.MouseButtonLeft, x, y) }
func mouseMotion(x, y int) tea.MouseMsg {
	return mouse(tea.MouseActionMotion, tea.MouseButtonNone, x, y)
}

func mouseRelease(x, y int) tea.MouseMsg {
	return mouse(tea.MouseActionRelease, tea.MouseButtonLeft, x, y)
}

// firstCardY is a row inside the first card of every column.
func firstCardY(m Model) int { return m.layout().bodyY + columnHeaderHeight + 1 }

func TestDraggingACardMovesItToTheColumnItIsDroppedOn(t *testing.T) {
	m := mouseModel(t)
	y := firstCardY(m)

	m, _ = update(m, mousePress(5, y))
	if m.drag.kind != dragPending || m.drag.task != "c0-t0" || m.selected["c0"] != "c0-t0" {
		t.Fatalf("press: drag %+v selected %v", m.drag, m.selected)
	}
	m, _ = update(m, mouseMotion(6, y))
	if m.drag.kind != dragPending {
		t.Fatalf("a one cell wobble started a drag: %v", m.drag.kind)
	}
	m, _ = update(m, mouseMotion(45, y))
	if m.drag.kind != dragCard || m.dropTarget(m.layout()) != 1 {
		t.Fatalf("motion: drag %v drop target %d", m.drag.kind, m.dropTarget(m.layout()))
	}
	if view := m.View(); !strings.Contains(view, "drop to move here") {
		t.Errorf("the target column doesn't invite a drop:\n%s", view)
	}

	m, cmd := update(m, mouseRelease(45, y))
	if cmd == nil || m.drag.kind != dragNone || m.col != 1 || m.selected["c1"] != "c0-t0" {
		t.Fatalf("release: cmd nil %v drag %v col %d selected %v", cmd == nil, m.drag.kind, m.col, m.selected)
	}
	if got := m.busy["c0-t0"]; got.label != "moving" || got.column != "c1" {
		t.Errorf("busy = %+v, want the card moving to c1", got)
	}
}

func TestACardDragStartsOnceThePointerMovesAway(t *testing.T) {
	tests := []struct {
		name   string
		dx, dy int
		drag   dragKind
	}{
		{"a row down", 0, 1, dragCard},
		{"two cells right", 2, 0, dragCard},
		{"two cells left", -2, 0, dragCard},
		{"one cell left", -1, 0, dragPending},
		{"one cell right", 1, 0, dragPending},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := mouseModel(t)
			y := firstCardY(m)
			m, _ = update(m, mousePress(45, y))
			m, _ = update(m, mouseMotion(45+tt.dx, y+tt.dy))
			if m.drag.kind != tt.drag {
				t.Errorf("drag = %v, want %v", m.drag.kind, tt.drag)
			}
		})
	}
}

func TestReleasingACardWhereNothingTakesItMovesNothing(t *testing.T) {
	tests := []struct {
		name string
		x, y func(l layout) int
		move bool
	}{
		{"the same column", func(l layout) int { return 20 }, func(l layout) int { return l.bodyY + 5 }, false},
		{"the same column's edge", func(l layout) int { return 39 }, func(l layout) int { return l.bodyY + 5 }, false},
		{"the header row", func(l layout) int { return 45 }, func(l layout) int { return 0 }, false},
		{"the preview", func(l layout) int { return 45 }, func(l layout) int { return l.previewY + 3 }, false},
		{"another column's header", func(l layout) int { return 45 }, func(l layout) int { return l.bodyY }, true},
		{"another column's empty space", func(l layout) int { return 85 }, func(l layout) int { return l.bodyY + l.boardH - 1 }, true},
		{"another column's edge", func(l layout) int { return 78 }, func(l layout) int { return l.bodyY + 5 }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := mouseModel(t)
			l := m.layout()
			m, _ = update(m, mousePress(5, firstCardY(m)))
			m, _ = update(m, mouseMotion(tt.x(l), tt.y(l)))
			if got := m.dropTarget(l) >= 0; got != tt.move {
				t.Errorf("drop target %d, moves = %v", m.dropTarget(l), tt.move)
			}
			m, cmd := update(m, mouseRelease(tt.x(l), tt.y(l)))
			if (cmd != nil) != tt.move || (len(m.busy) != 0) != tt.move || m.drag.kind != dragNone {
				t.Errorf("cmd nil %v busy %v drag %v", cmd == nil, m.busy, m.drag.kind)
			}
		})
	}
}

func TestClickingACardSelectsItWithoutMovingIt(t *testing.T) {
	m := mouseModel(t)
	y := firstCardY(m) + 6
	m, _ = update(m, mousePress(5, y))
	m, cmd := update(m, mouseRelease(5, y))
	if cmd != nil || len(m.busy) != 0 || m.drag.kind != dragNone || m.selected["c0"] != "c0-t1" {
		t.Errorf("cmd nil %v busy %v drag %v selected %v", cmd == nil, m.busy, m.drag.kind, m.selected)
	}
	if m.drag.clickFor != "c0-t1" {
		t.Errorf("the click was forgotten: %+v", m.drag)
	}
}

func TestClickingAColumnHeaderSelectsTheColumn(t *testing.T) {
	m := mouseModel(t)
	m.mode = modeFilter
	m, _ = update(m, mousePress(45, m.layout().bodyY))
	if m.col != 1 || m.mode != modeBoard {
		t.Errorf("col %d mode %v", m.col, m.mode)
	}
}

func TestClickingAnEmptyColumnKeepsTheFocus(t *testing.T) {
	m := mouseModel(t)
	m.snap.Tasks = slices.DeleteFunc(m.snap.Tasks, func(task *store.Task) bool { return task.ColumnID == "c1" })
	m.col = 2
	if next, _ := update(m, mousePress(85, m.layout().bodyY)); next.col != 2 {
		t.Fatalf("clicking a column's header moved the focus to %d, want 2 (it is already there)", next.col)
	}
	m.col = 0
	if next, _ := update(m, mousePress(85, m.layout().bodyY)); next.col != 2 {
		t.Fatalf("clicking a non-empty column's header left the focus on %d, want 2", next.col)
	}
	m.col = 2
	for _, y := range []int{m.layout().bodyY, firstCardY(m)} {
		next, _ := update(m, mousePress(45, y))
		if next.col != 2 {
			t.Errorf("clicking the empty column at y=%d moved the focus to %d", y, next.col)
		}
		next, _ = update(m, wheelDown(45, y))
		if next.col != 2 {
			t.Errorf("wheel over the empty column at y=%d moved the focus to %d", y, next.col)
		}
	}
}

func TestDoubleClickAttaches(t *testing.T) {
	tests := []struct {
		name  string
		setup func(m *Model)
		busy  bool
	}{
		{"two clicks in a row", func(*Model) {}, true},
		{"too slow", func(m *Model) { m.drag.clickAt = time.Now().Add(-time.Second) }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := mouseModel(t)
			y := firstCardY(m)
			m, _ = update(m, mousePress(5, y))
			m, _ = update(m, mouseRelease(5, y))
			tt.setup(&m)
			m, cmd := update(m, mousePress(5, y))
			got := m.busy["c0-t0"].label
			if (got == "starting agent") != tt.busy || (cmd != nil) != tt.busy {
				t.Errorf("busy %q cmd nil %v", got, cmd == nil)
			}
			if tt.busy && m.drag.kind != dragNone {
				t.Errorf("drag = %v after attaching", m.drag.kind)
			}
		})
	}

	m := mouseModel(t)
	y := firstCardY(m)
	m, _ = update(m, mousePress(5, y))
	m, _ = update(m, mouseRelease(5, y))
	m, _ = update(m, mousePress(45, y))
	if len(m.busy) != 0 || m.drag.kind != dragPending {
		t.Errorf("a click on another card attached: busy %v drag %v", m.busy, m.drag.kind)
	}
}

func TestDragFromTheColumnEdgeResizesTheColumnAndSavesIt(t *testing.T) {
	m := mouseModel(t)
	y := firstCardY(m)
	m, _ = update(m, mousePress(39, y))
	if m.drag.kind != dragColumn || m.drag.col != 0 {
		t.Fatalf("drag = %+v", m.drag)
	}
	m, _ = update(m, mouseMotion(60, y))
	if on, before := m.layout().hitTest(m, 60, y), m.layout().hitTest(m, 59, y); on.kind != hitColumnEdge || before.kind == hitColumnEdge {
		t.Errorf("hit under the pointer %v, one cell left %v; want the resize handle to start under the pointer", on.kind, before.kind)
	}
	m, _ = update(m, mouseMotion(2, y))
	if got := m.prefs.ColumnWidths["c0"]; got != minResizedWidth {
		t.Errorf("width = %d, want clamped to %d", got, minResizedWidth)
	}
	m, _ = update(m, mouseMotion(60, y))
	if loadPrefs(m.eng.Root).ColumnWidths["c0"] != 0 {
		t.Error("the layout was saved before the drag ended")
	}
	m, _ = update(m, mouseRelease(60, y))
	if saved := loadPrefs(m.eng.Root).ColumnWidths["c0"]; m.drag.kind != dragNone || saved == 0 || saved != m.prefs.ColumnWidths["c0"] {
		t.Errorf("drag %v saved widths %v, want the width on screen", m.drag.kind, loadPrefs(m.eng.Root).ColumnWidths)
	}
}

func TestDragFromThePreviewBorderResizesThePreviewAndSavesIt(t *testing.T) {
	m := mouseModel(t)
	l := m.layout()
	m, _ = update(m, mousePress(10, l.previewY))
	if m.drag.kind != dragPreview {
		t.Fatalf("drag = %v", m.drag.kind)
	}

	for _, tt := range []struct{ y, want int }{{20, 19}, {2, l.bodyH - minBoardHeight}, {38, minPreviewHeight}} {
		m, _ = update(m, mouseMotion(10, tt.y))
		if got := m.layout().previewH; got != tt.want {
			t.Errorf("pointer at row %d: preview is %d rows, want %d", tt.y, got, tt.want)
		}
	}
	m, _ = update(m, mouseMotion(10, 20))
	if loadPrefs(m.eng.Root).PreviewHeight != 0 {
		t.Error("the layout was saved before the drag ended")
	}
	m, _ = update(m, mouseRelease(10, 20))
	if got := loadPrefs(m.eng.Root).PreviewHeight; got != 19 || m.drag.kind != dragNone {
		t.Errorf("saved preview height %d, drag %v", got, m.drag.kind)
	}
}

func TestDragFromTheLaneDividerResizesTheReviewLaneAndSavesIt(t *testing.T) {
	m := laneModel(t)
	l := m.layout()
	lo, hi := laneBounds(l.boardH)
	m, _ = update(m, mousePress(10, l.bodyY+l.laneY))
	if m.drag.kind != dragLane {
		t.Fatalf("drag = %v", m.drag.kind)
	}

	for _, tt := range []struct{ y, want int }{{l.bodyY + l.boardH - 15, 15}, {0, hi}, {l.bodyY + l.boardH, lo}} {
		m, _ = update(m, mouseMotion(10, tt.y))
		if got := m.layout().laneH; got != tt.want {
			t.Errorf("pointer at row %d: lane is %d rows, want %d", tt.y, got, tt.want)
		}
	}
	m, _ = update(m, mouseMotion(10, l.bodyY+l.boardH-15))
	if loadPrefs(m.eng.Root).ReviewLaneHeight != 0 {
		t.Error("the layout was saved before the drag ended")
	}
	m, _ = update(m, mouseRelease(10, l.bodyY+l.boardH-15))
	if got := loadPrefs(m.eng.Root).ReviewLaneHeight; got != 15 || m.drag.kind != dragNone {
		t.Errorf("saved lane height %d, drag %v", got, m.drag.kind)
	}
}

func TestDraggingTheLaneDividerOnABoardTooShortToResizeSavesNothing(t *testing.T) {
	m := laneModel(t)
	m.height = 8
	l := m.layout()
	if l.laneH == 0 {
		t.Fatal("no divider to drag")
	}
	if lo, hi := laneBounds(l.boardH); lo <= hi {
		t.Fatalf("board of %d rows can be resized", l.boardH)
	}
	m, _ = update(m, mousePress(10, l.bodyY+l.laneY))
	m, _ = update(m, mouseMotion(10, l.bodyY+l.laneY-2))
	m, _ = update(m, mouseRelease(10, l.bodyY+l.laneY-2))
	if got := m.prefs.ReviewLaneHeight; got != 0 {
		t.Errorf("lane height %d saved", got)
	}
}

func TestClickingThePreviewTypesIntoTheAgentOnlyWhenOneRuns(t *testing.T) {
	m := mouseModel(t)
	m, _ = update(m, mousePress(10, m.layout().previewY+3))
	if m.mode != modeBoard || !strings.Contains(m.flash, "No running agent to type into") {
		t.Errorf("mode %v flash %q", m.mode, m.flash)
	}
}

func TestDropTarget(t *testing.T) {
	m := mouseModel(t)
	l := m.layout()
	y := firstCardY(m)
	tests := []struct {
		name string
		drag dragState
		want int
	}{
		{"not dragging", dragState{kind: dragPending, x: 45, y: y}, -1},
		{"over another column", dragState{kind: dragCard, x: 45, y: y}, 1},
		{"over a column's empty space", dragState{kind: dragCard, x: 85, y: l.bodyY + 20}, 2},
		{"over the source column", dragState{kind: dragCard, x: 5, y: y}, -1},
		{"over the header row", dragState{kind: dragCard, x: 45, y: 0}, -1},
		{"over the preview", dragState{kind: dragCard, x: 45, y: l.previewY + 2}, -1},
	}
	for _, tt := range tests {
		m.drag = tt.drag
		m.drag.task = m.tasksForColumn(0)[0].ID
		if got := m.dropTarget(l); got != tt.want {
			t.Errorf("%s: drop target %d, want %d", tt.name, got, tt.want)
		}
	}
}

func trackingModel() Model {
	m := liveModel()
	m.previewFor = m.current().ID
	m.previewMouse = true
	return m
}

func motion(button tea.MouseButton, x, y int) tea.MouseMsg {
	return mouse(tea.MouseActionMotion, button, x, y)
}

func TestLiveClicksGoToAgentThatTracksMouse(t *testing.T) {
	l := trackingModel().layout()
	x, y := 5, l.previewY+3

	m, cmd := update(trackingModel(), mousePress(x, y))
	job, ok := sentJob(m)
	if !ok || job.session != "sess" || job.literal != "\x1b[<0;5;3M" {
		t.Fatalf("press job = %+v, %v", job, ok)
	}
	if m.sel != (selection{}) || m.drag.kind != dragForward || cmd == nil {
		t.Errorf("sel %+v drag %v cmd nil %v", m.sel, m.drag.kind, cmd == nil)
	}

	m, cmd = update(m, motion(tea.MouseButtonLeft, x+2, y))
	if job, _ := sentJob(m); job.literal != "\x1b[<32;7;3M" || cmd != nil {
		t.Errorf("motion job = %+v, cmd nil %v", job, cmd == nil)
	}

	m, _ = update(m, mouse(tea.MouseActionRelease, tea.MouseButtonLeft, x+2, y))
	if job, _ := sentJob(m); job.literal != "\x1b[<0;7;3m" {
		t.Errorf("release job = %+v", job)
	}
	if m.drag != (dragState{}) {
		t.Errorf("drag = %+v", m.drag)
	}
}

func TestLiveClicksClampToThePreview(t *testing.T) {
	l := trackingModel().layout()
	tests := []struct {
		name string
		msg  tea.MouseMsg
		want string
	}{
		{"left border", mousePress(0, l.previewY+2), "\x1b[<0;1;2M"},
		{"right border", mousePress(l.boardW-1, l.previewY+2), fmt.Sprintf("\x1b[<0;%d;2M", l.boardW-2)},
		{"bottom border", mousePress(5, l.previewY+l.previewH-1), fmt.Sprintf("\x1b[<0;5;%dM", l.previewH-2)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := update(trackingModel(), tt.msg)
			if job, _ := sentJob(m); job.literal != tt.want {
				t.Errorf("job = %q, want %q", job.literal, tt.want)
			}
		})
	}

	m, _ := update(trackingModel(), mousePress(5, l.previewY+2))
	sentJob(m)
	m, _ = update(m, mouse(tea.MouseActionRelease, tea.MouseButtonLeft, 200, 0))
	if job, _ := sentJob(m); job.literal != fmt.Sprintf("\x1b[<0;%d;1m", l.boardW-2) {
		t.Errorf("release outside the preview = %q", job.literal)
	}
}

func TestMouseJobEncodesButtonsAndModifiers(t *testing.T) {
	tests := []struct {
		name string
		msg  tea.MouseMsg
		want string
	}{
		{"middle", tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonMiddle}, "\x1b[<1;4;2M"},
		{"right", tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonRight}, "\x1b[<2;4;2M"},
		{"alt left", tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, Alt: true}, "\x1b[<8;4;2M"},
		{"ctrl shift right", tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonRight, Ctrl: true, Shift: true}, "\x1b[<22;4;2M"},
		{"release", tea.MouseMsg{Action: tea.MouseActionRelease, Button: tea.MouseButtonMiddle}, "\x1b[<1;4;2m"},
		{"drag", tea.MouseMsg{Action: tea.MouseActionMotion, Button: tea.MouseButtonRight}, "\x1b[<34;4;2M"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mouseJob("sess", tt.msg, 4, 2).literal; got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLiveClicksSelectTextUnlessAgentTracksMouse(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*Model)
	}{
		{"agent ignores the mouse", func(m *Model) { m.previewMouse = false }},
		{"preview is scrolled back", func(m *Model) { m.previewScroll = 3 }},
		{"preview shows another task", func(m *Model) { m.previewFor = "other" }},
		{"session is gone", func(m *Model) { m.snap.Live = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := trackingModel()
			tt.setup(&m)

			m, _ = update(m, mousePress(5, m.layout().previewY+1))
			if job, ok := sentJob(m); ok {
				t.Errorf("sent %+v", job)
			}
			if m.drag.kind == dragForward {
				t.Error("started forwarding")
			}
		})
	}
}

func TestOnlyPreviewPressesAreForwarded(t *testing.T) {
	l := trackingModel().layout()
	tests := []struct {
		name string
		msg  tea.MouseMsg
	}{
		{"card", mousePress(1, l.bodyY+columnHeaderHeight+1)},
		{"resize edge", mousePress(5, l.previewY)},
		{"horizontal wheel", mouse(tea.MouseActionPress, tea.MouseButtonWheelLeft, 5, l.previewY+2)},
		{"no button", mouse(tea.MouseActionPress, tea.MouseButtonNone, 5, l.previewY+2)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := update(trackingModel(), tt.msg)
			if job, ok := sentJob(m); ok {
				t.Errorf("sent %+v", job)
			}
		})
	}
}

func TestFirstPreviewClickEntersLiveModeWithoutForwarding(t *testing.T) {
	m := trackingModel()
	m.mode = modeBoard

	m, _ = update(m, mousePress(5, m.layout().previewY+2))
	if job, ok := sentJob(m); ok || m.mode != modeLive {
		t.Errorf("mode %v, sent %+v", m.mode, job)
	}
}

func TestForwardedDragKeepsItsSessionAndStopsWhenLiveModeEnds(t *testing.T) {
	l := trackingModel().layout()
	m, _ := update(trackingModel(), mousePress(5, l.previewY+2))
	sentJob(m)

	m.mode = modeBoard
	m, cmd := update(m, motion(tea.MouseButtonLeft, 6, l.previewY+2))
	if job, ok := sentJob(m); ok || cmd != nil {
		t.Errorf("motion after leaving live mode sent %+v", job)
	}

	m.snap.Live = map[string]string{"c0-t0": "other"}
	m, _ = update(m, mouse(tea.MouseActionRelease, tea.MouseButtonLeft, 6, l.previewY+2))
	if job, _ := sentJob(m); job.session != "sess" || job.literal != "\x1b[<0;6;2m" || m.drag.kind != dragNone {
		t.Errorf("release job = %+v, drag %v", job, m.drag.kind)
	}
}

func TestAFastFlickDropsTheCardWhereTheButtonIsReleased(t *testing.T) {
	m := mouseModel(t)
	y := firstCardY(m)
	m, _ = update(m, mousePress(5, y))
	m, cmd := update(m, mouseRelease(45, y))
	if cmd == nil || m.col != 1 || m.busy["c0-t0"].column != "c1" {
		t.Fatalf("release without motion: cmd nil %v col %d busy %+v", cmd == nil, m.col, m.busy["c0-t0"])
	}

	m = mouseModel(t)
	m, _ = update(m, mousePress(5, y))
	m, _ = update(m, mouseMotion(10, y))
	m, cmd = update(m, mouseRelease(45, y))
	if cmd == nil || m.col != 1 || m.busy["c0-t0"].column != "c1" {
		t.Fatalf("release after stale motion: cmd nil %v col %d busy %+v", cmd == nil, m.col, m.busy["c0-t0"])
	}
}

func TestReleasingADividerAppliesTheFinalPosition(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := mouseModel(t)
	l := m.layout()
	m.drag = dragState{kind: dragPreview}
	y := l.bodyY + l.boardH/2
	m, _ = update(m, mouseMotion(5, y+3))
	got := m.prefs.PreviewHeight
	m, _ = update(m, mouseRelease(5, y))
	if m.prefs.PreviewHeight == got || m.prefs.PreviewHeight != clamp(l.bodyY+l.bodyH-y, minPreviewHeight, l.bodyH-minBoardHeight) {
		t.Errorf("PreviewHeight = %d after a release at %d, was %d", m.prefs.PreviewHeight, y, got)
	}
}

// clickedTopOfScrolledColumn scrolls the first column of a tall board and
// clicks the top card in view, returning the model and that card's position.
func clickedTopOfScrolledColumn(t *testing.T) (Model, int) {
	t.Helper()
	m := mouseModelWith(t, 30)
	for range m.layout().cols[0].slots + 2 {
		m, _ = update(m, key("j"))
	}
	first := m.layout().firstShown(0)
	if first == 0 {
		t.Fatal("the fixture's column doesn't scroll")
	}
	return click(m, colX0, firstCardY(m)), first
}

func TestClickingACardInAScrolledColumnKeepsItsScroll(t *testing.T) {
	m, first := clickedTopOfScrolledColumn(t)
	top := fmt.Sprintf("c0-t%d", first)
	if got := m.layout().firstShown(0); got != first || m.selected["c0"] != top {
		t.Fatalf("after a click on the top card the column shows from %d with %s selected, want %d and %s", got, m.selected["c0"], first, top)
	}
	m, _ = update(m, mousePress(colX0, firstCardY(m)))
	if m.busy[top].label != "starting agent" {
		t.Errorf("a double click on the top card started %v, want %s", m.busy, top)
	}
}

func TestMovingAboveAScrolledColumnsTopScrollsByOne(t *testing.T) {
	m, first := clickedTopOfScrolledColumn(t)
	m, _ = update(m, key("k"))
	if got := m.layout().firstShown(0); got != first-1 {
		t.Errorf("moving up past the top shows from %d, want %d", got, first-1)
	}
}
