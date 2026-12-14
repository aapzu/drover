package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/gh"
	"github.com/aapzu/drover/internal/store"
)

func tallMouseModel(t *testing.T) Model { return mouseModelWith(t, 4) }

// cardY is a row inside the j-th card of a column.
func cardY(m Model, j int) int {
	return firstCardY(m) + j*m.prefs.Density.cardHeight()
}

const (
	colX0 = 5
	colX1 = 45
	colX2 = 85
)

func withMods(msg tea.MouseMsg, ctrl, shift bool) tea.MouseMsg {
	msg.Ctrl, msg.Shift = ctrl, shift
	return msg
}

func clickCard(m Model, x, y int, ctrl, shift bool) Model {
	m, _ = update(m, withMods(mousePress(x, y), ctrl, shift))
	m, _ = update(m, withMods(mouseRelease(x, y), ctrl, shift))
	return m
}

func wantMarked(t *testing.T, m Model, want ...string) {
	t.Helper()
	if got := ids(m.markedTasks()); got != strings.Join(want, " ") {
		t.Errorf("marked = %q, want %q", got, strings.Join(want, " "))
	}
}

func TestCtrlClickTogglesCardsAcrossColumns(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m = clickCard(m, colX1, cardY(m, 1), true, false)
	wantMarked(t, m, "c0-t0", "c1-t1")

	m = clickCard(m, colX0, cardY(m, 0), true, false)
	wantMarked(t, m, "c1-t1")
}

func TestCtrlClickAddsToTheClickedCard(t *testing.T) {
	m := tallMouseModel(t)
	m = click(m, colX0, cardY(m, 1))
	m = clickCard(m, colX1, cardY(m, 0), true, false)
	wantMarked(t, m, "c0-t1", "c1-t0")

	m = clickCard(m, colX1, cardY(m, 2), true, false)
	wantMarked(t, m, "c0-t1", "c1-t0", "c1-t2")
}

func TestCtrlClickOnTheCursorsCardMarksOnlyIt(t *testing.T) {
	m := tallMouseModel(t)
	m = click(m, colX0, cardY(m, 1))
	m = clickCard(m, colX0, cardY(m, 1), true, false)
	wantMarked(t, m, "c0-t1")
}

func TestCtrlClickDoesNotBringBackACardItUnmarked(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 1), true, false)
	m = clickCard(m, colX0, cardY(m, 1), true, false)
	m = clickCard(m, colX1, cardY(m, 0), true, false)
	wantMarked(t, m, "c1-t0")
}

func TestShiftClickMarksTheCardsBetween(t *testing.T) {
	m := tallMouseModel(t)
	m = click(m, colX0, cardY(m, 0))
	m = clickCard(m, colX0, cardY(m, 2), false, true)
	wantMarked(t, m, "c0-t0", "c0-t1", "c0-t2")

	m = clickCard(m, colX1, cardY(m, 1), false, true)
	wantMarked(t, m, "c0-t0", "c0-t1", "c0-t2", "c1-t1", "c1-t2")
}

func dropTasks(m *Model, ids ...string) {
	m.snap.Tasks = slices.DeleteFunc(m.snap.Tasks, func(t *store.Task) bool { return slices.Contains(ids, t.ID) })
}

func TestShiftClickMarksTheBlockBackwards(t *testing.T) {
	m := tallMouseModel(t)
	m = click(m, colX1, cardY(m, 2))
	m = clickCard(m, colX0, cardY(m, 0), false, true)
	wantMarked(t, m, "c0-t0", "c0-t1", "c0-t2", "c1-t0", "c1-t1", "c1-t2")
}

func TestShiftClickMarksEveryColumnBetween(t *testing.T) {
	m := tallMouseModel(t)
	m = click(m, colX0, cardY(m, 1))
	m = clickCard(m, colX2, cardY(m, 2), false, true)
	wantMarked(t, m, "c0-t1", "c0-t2", "c1-t1", "c1-t2", "c2-t1", "c2-t2")
}

func TestShiftClickAcrossColumnsStopsAtAShorterColumn(t *testing.T) {
	m := tallMouseModel(t)
	dropTasks(&m, "c1-t2", "c1-t3")
	m = click(m, colX0, cardY(m, 0))
	m = clickCard(m, colX2, cardY(m, 2), false, true)
	wantMarked(t, m, "c0-t0", "c0-t1", "c0-t2", "c1-t0", "c1-t1", "c2-t0", "c2-t1", "c2-t2")
}

func TestShiftClickAcrossColumnsSkipsAColumnTooShortForTheRows(t *testing.T) {
	m := tallMouseModel(t)
	dropTasks(&m, "c1-t2", "c1-t3")
	m = click(m, colX0, cardY(m, 2))
	m = clickCard(m, colX2, cardY(m, 2), false, true)
	wantMarked(t, m, "c0-t2", "c2-t2")
}

func TestShiftClickAcrossColumnsUsesTheRowsOnScreen(t *testing.T) {
	m := tallMouseModel(t)
	for range 3 {
		m, _ = update(m, key("j"))
	}
	if first := m.layout().firstShown(0); first != 1 {
		t.Fatalf("cursor column scrolled by %d, want 1", first)
	}
	m = clickCard(m, colX1, cardY(m, 0), false, true)
	wantMarked(t, m, "c0-t1", "c0-t2", "c0-t3", "c1-t0", "c1-t1", "c1-t2")
}

func TestShiftClickFromAnotherLaneMarksOnlyTheClickedCard(t *testing.T) {
	m := laneModel(t)
	m.snap.Tasks = []*store.Task{
		{ID: "m0", Number: 1, Title: "m0", ColumnID: "c0"},
		{ID: "m1", Number: 2, Title: "m1", ColumnID: "c1"},
		{ID: "r0", Number: 3, Title: "r0", ColumnID: "c2"},
		{ID: "r1", Number: 4, Title: "r1", ColumnID: "c3"},
	}
	m.markRange(m.layout(), 0, m.task("m0"), 3, "r1")
	wantMarked(t, m, "r1")

	m.clearMarks()
	m.markRange(m.layout(), 2, m.task("r0"), 3, "r1")
	wantMarked(t, m, "r0", "r1")
}

func TestShiftClickAcrossColumnsFromAHiddenCardMarksOnlyTheClickedOne(t *testing.T) {
	m := tallMouseModel(t)
	m = click(m, colX0, cardY(m, 0))
	m.filter = "#6"
	m = clickCard(m, colX1, cardY(m, 0), false, true)
	wantMarked(t, m, "c1-t1")
}

func TestShiftClickAddsToCtrlClickedCards(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 2), true, false)
	m = clickCard(m, colX1, cardY(m, 0), true, false)
	m = clickCard(m, colX1, cardY(m, 1), false, true)
	wantMarked(t, m, "c0-t2", "c1-t0", "c1-t1")
}

func TestPlainClickOnAnUnmarkedCardClearsTheMarks(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m = clickCard(m, colX0, cardY(m, 1), true, false)
	m = click(m, colX1, cardY(m, 0))
	wantMarked(t, m)
}

func TestPlainClickOnAMarkedCardKeepsTheMarksUntilItIsReleased(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m = clickCard(m, colX0, cardY(m, 1), true, false)

	m, _ = update(m, mousePress(colX0, cardY(m, 0)))
	wantMarked(t, m, "c0-t0", "c0-t1")
	m, _ = update(m, mouseRelease(colX0, cardY(m, 0)))
	wantMarked(t, m)
}

func TestDraggingAMarkedCardMovesEveryMarkedCard(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m = clickCard(m, colX0, cardY(m, 1), true, false)
	m = clickCard(m, colX1, cardY(m, 0), true, false)

	m, _ = update(m, mousePress(colX0, cardY(m, 0)))
	m, _ = update(m, mouseMotion(colX2, cardY(m, 0)))
	if got := m.dropTarget(m.layout()); got != 2 {
		t.Fatalf("drop target = %d, want 2", got)
	}
	if !m.isDragged("c0-t1") || !m.isDragged("c1-t0") || m.isDragged("c0-t2") {
		t.Errorf("dragged: c0-t1 %v c1-t0 %v c0-t2 %v", m.isDragged("c0-t1"), m.isDragged("c1-t0"), m.isDragged("c0-t2"))
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "+2") {
		t.Errorf("the dragged card doesn't say how many follow it:\n%s", view)
	}

	m, cmd := update(m, mouseRelease(colX2, cardY(m, 0)))
	if cmd == nil {
		t.Fatal("release returned no command")
	}
	for _, id := range []string{"c0-t0", "c0-t1", "c1-t0"} {
		if got := m.busy[id]; got.label != "moving" || got.column != "c2" {
			t.Errorf("%s busy = %+v, want moving to c2", id, got)
		}
	}
	if _, moving := m.busy["c0-t2"]; moving {
		t.Error("an unmarked card moved")
	}
	if len(m.marked) != 3 {
		t.Errorf("marked = %v, want the three cards to stay selected", m.marked)
	}
}

func TestDraggingAMarkedCardSkipsCardsAlreadyInTheTarget(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m = clickCard(m, colX1, cardY(m, 0), true, false)

	m, _ = update(m, mousePress(colX0, cardY(m, 0)))
	m, _ = update(m, mouseMotion(colX1, cardY(m, 3)))
	m, _ = update(m, mouseRelease(colX1, cardY(m, 3)))
	if _, moving := m.busy["c1-t0"]; moving {
		t.Error("a card already in the target moved")
	}
	if got := m.busy["c0-t0"]; got.column != "c1" {
		t.Errorf("c0-t0 busy = %+v, want moving to c1", got)
	}
}

func TestDraggingAnUnmarkedCardMovesOnlyThatCard(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)

	m, _ = update(m, mousePress(colX0, cardY(m, 2)))
	m, _ = update(m, mouseMotion(colX1, cardY(m, 0)))
	m, _ = update(m, mouseRelease(colX1, cardY(m, 0)))
	if len(m.busy) != 1 || m.busy["c0-t2"].column != "c1" {
		t.Errorf("busy = %+v, want only c0-t2 moving", m.busy)
	}
	wantMarked(t, m)
}

func TestReleasingMarkedCardsOnTheirOwnColumnMovesNothing(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m = clickCard(m, colX0, cardY(m, 1), true, false)

	m, _ = update(m, mousePress(colX0, cardY(m, 0)))
	m, _ = update(m, mouseMotion(colX0, cardY(m, 3)))
	m, cmd := update(m, mouseRelease(colX0, cardY(m, 3)))
	if cmd != nil || len(m.busy) != 0 {
		t.Errorf("cmd nil %v, busy %+v", cmd == nil, m.busy)
	}
}

func TestMarkedCardsTheBoardNoLongerShowsAreForgotten(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m = clickCard(m, colX0, cardY(m, 1), true, false)

	snap := m.snap
	snap.At = snap.At.Add(1)
	snap.Tasks = snap.Tasks[1:]
	m.applySnap(snap)
	wantMarked(t, m, "c0-t1")
}

func TestKeysMarkAndClearCards(t *testing.T) {
	m := tallMouseModel(t)
	m, _ = update(m, key(" "))
	wantMarked(t, m, "c0-t0")

	m, _ = update(m, tea.KeyMsg{Type: tea.KeyShiftDown})
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyShiftDown})
	wantMarked(t, m, "c0-t0", "c0-t1", "c0-t2")
	if got := m.current().ID; got != "c0-t2" {
		t.Errorf("cursor on %s, want c0-t2", got)
	}

	m, _ = update(m, tea.KeyMsg{Type: tea.KeyShiftUp})
	wantMarked(t, m, "c0-t0", "c0-t1")

	m, _ = update(m, key(" "))
	wantMarked(t, m, "c0-t0")

	m.filter = "t"
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyEsc})
	if len(m.marked) != 0 || m.filter != "t" {
		t.Errorf("esc: marked %v, filter %q; it clears the marks first", m.marked, m.filter)
	}
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.filter != "" {
		t.Errorf("a second esc left the filter %q", m.filter)
	}
}

func TestMovingKeysActOnTheMarkedCards(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m = clickCard(m, colX1, cardY(m, 1), true, false)

	m, cmd := update(m, key("L"))
	if cmd == nil {
		t.Fatal("L returned no command")
	}
	if got := m.busy["c0-t0"]; got.column != "c1" {
		t.Errorf("c0-t0 busy = %+v, want moving to c1", got)
	}
	if got := m.busy["c1-t1"]; got.column != "c2" {
		t.Errorf("c1-t1 busy = %+v, want moving to c2", got)
	}

	b := m.busy["c0-t0"].batch
	if b == nil || b.target != "" {
		t.Fatalf("batch = %+v, want one with no single target", b)
	}
	m, _ = update(m, actionDoneMsg{id: "c0-t0", snap: m.snap, batch: b})
	m, _ = update(m, actionDoneMsg{id: "c1-t1", snap: m.snap, batch: b})
	if m.flash != "Moved 2 cards" {
		t.Errorf("flash = %q, want the summary without a column", m.flash)
	}
}

func TestThePickerNamesTheMarkedCardsNotTheCursorsCard(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m = clickCard(m, colX0, cardY(m, 1), true, false)
	m.col = 1
	m.selected["c1"] = "c1-t2"

	m, _ = update(m, key("m"))
	view := ansi.Strip(m.renderMovePicker())
	if !strings.Contains(view, "Move 2 cards to…") || strings.Contains(view, "(current)") {
		t.Errorf("picker:\n%s", view)
	}

	m, _ = update(m, key("3"))
	if m.col != 1 {
		t.Errorf("focus moved to column %d though the cursor's card stayed", m.col)
	}
}

func TestTheMovePickerMovesTheMarkedCards(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m = clickCard(m, colX0, cardY(m, 1), true, false)

	m, _ = update(m, key("m"))
	m, cmd := update(m, key("3"))
	if cmd == nil || m.busy["c0-t0"].column != "c2" || m.busy["c0-t1"].column != "c2" {
		t.Errorf("busy = %+v", m.busy)
	}
}

func TestMarkedCardsAreCountedAndDrawnAtTheSameHeight(t *testing.T) {
	m := tallMouseModel(t)
	card := m.task("c0-t0")
	plain := lipgloss.Height(m.renderCard(card, 30, false, false, 0))
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m = clickCard(m, colX1, cardY(m, 0), true, false)
	if got := lipgloss.Height(m.renderCard(card, 30, false, false, 0)); got != plain {
		t.Errorf("a marked card is %d rows tall, want %d", got, plain)
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "2 selected") {
		t.Errorf("the footer doesn't count the marks:\n%s", view)
	}
}

func TestABatchFlashesOnceWhenItsLastCardSettles(t *testing.T) {
	m := tallMouseModel(t)
	b := &batch{verb: "Moved", target: "c1", pending: 2}
	m, _ = update(m, actionDoneMsg{id: "c0-t0", snap: m.snap, batch: b, done: "Moved #1 to c1"})
	if m.flash != "" {
		t.Errorf("flash after the first card = %q", m.flash)
	}
	m, _ = update(m, actionDoneMsg{id: "c0-t1", snap: m.snap, batch: b, err: errors.New("boom")})
	if want := "Moved 1 card to c1; 1 failed: boom"; m.flash != want {
		t.Errorf("flash = %q, want %q", m.flash, want)
	}
}

func TestSettlingABatch(t *testing.T) {
	b := &batch{verb: "Moved", target: "Done", pending: 3, skipped: 1}
	if msg, done := b.settle(nil, ""); done || msg != "" {
		t.Fatalf("first card: %q %v", msg, done)
	}
	b.settle(errors.New("boom"), "")
	msg, done := b.settle(nil, "")
	if !done || msg != "Moved 2 cards to Done; 1 failed: boom; 1 busy, skipped" {
		t.Errorf("summary = %q, done %v", msg, done)
	}

	one := &batch{verb: "Moved", pending: 1}
	if msg, _ := one.settle(nil, ""); msg != "Moved 1 card" {
		t.Errorf("mixed targets: %q", msg)
	}
}

func twoImportedReviews(t *testing.T) Model {
	t.Helper()
	m := importOn(t)
	m.eng.ImportReviews([]engine.ReviewPR{
		{Found: gh.Found{Number: 7, Title: "One", URL: "https://github.com/o/r/pull/7"}},
		{Found: gh.Found{Number: 8, Title: "Two", URL: "https://github.com/o/r/pull/8"}},
	})
	m.snap = m.eng.Snapshot()
	m.mode = modeBoard
	for _, task := range m.snap.Tasks {
		m.setMarked(task.ID, true)
	}
	m.selectTask(m.snap.Tasks[0])
	return m
}

func TestMarkedReviewsAskForTheirLevelsInTurn(t *testing.T) {
	m := twoImportedReviews(t)
	m, _ = boardPress(t, m, "L")
	if m.mode != modeReviewLevel || len(m.levelQueue) != 1 {
		t.Fatalf("mode %v, queue %d; want the picker open with one card waiting", m.mode, len(m.levelQueue))
	}
	first := m.level.task

	next, cmd := m.updateReviewLevel(key("enter"))
	m = next.(Model)
	if cmd == nil || m.mode != modeReviewLevel || m.level.task == first || len(m.levelQueue) != 0 {
		t.Fatalf("after the first: cmd nil %v, mode %v, asking %q, queue %d", cmd == nil, m.mode, m.level.task, len(m.levelQueue))
	}

	next, cmd = m.updateReviewLevel(key("enter"))
	m = next.(Model)
	if cmd == nil || m.mode != modeBoard {
		t.Errorf("after the second: cmd nil %v, mode %v", cmd == nil, m.mode)
	}
	if len(m.busy) != 2 {
		t.Errorf("busy = %+v, want both cards moving", m.busy)
	}
}

func TestEscSkipsEveryCardStillWaitingForItsLevel(t *testing.T) {
	m := twoImportedReviews(t)
	m, _ = boardPress(t, m, "L")

	next, cmd := m.updateReviewLevel(key("esc"))
	m = next.(Model)
	if cmd != nil || m.mode != modeBoard || len(m.levelQueue) != 0 || len(m.busy) != 0 {
		t.Errorf("cmd nil %v, mode %v, queue %d, busy %+v", cmd == nil, m.mode, len(m.levelQueue), m.busy)
	}
	if !strings.Contains(m.flash, "Moved 0 cards") {
		t.Errorf("flash = %q", m.flash)
	}
}

func TestAModifierClickDoesNotStartADoubleClick(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m, _ = update(m, mousePress(colX0, cardY(m, 0)))
	if m.drag.kind != dragPending {
		t.Errorf("a plain click right after ctrl+click on the same card acted on it twice: drag %v", m.drag.kind)
	}
}

func TestThePickerKeepsTheCursorsCardWhereItIsWhenItIsNotMarked(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m = clickCard(m, colX0, cardY(m, 1), true, false)
	m.col = 1
	m.selected["c1"] = "c1-t2"

	m, _ = update(m, key("m"))
	m, _ = update(m, key("3"))
	if m.busy["c0-t0"].column != "c2" || m.busy["c0-t1"].column != "c2" || len(m.busy) != 2 {
		t.Errorf("busy = %+v, want only the two marked cards moving", m.busy)
	}
	if got := m.selected["c2"]; got == "c1-t2" {
		t.Errorf("c2's selection points at c1-t2, which didn't move")
	}
}

func TestBusyCardsAreLeftOutOfABatch(t *testing.T) {
	m := tallMouseModel(t)
	for j := 0; j < 3; j++ {
		m = clickCard(m, colX0, cardY(m, j), true, false)
	}
	m.busy["c0-t1"] = op{label: "committing"}

	m, cmd := update(m, key("L"))
	if cmd == nil {
		t.Fatal("L returned no command")
	}
	if got := m.busy["c0-t1"]; got.label != "committing" {
		t.Errorf("the busy card was moved: %+v", got)
	}
	if m.busy["c0-t0"].column != "c1" || m.busy["c0-t2"].column != "c1" {
		t.Errorf("busy = %+v, want the other two moving", m.busy)
	}
}

func TestABatchOfOnlyBusyCardsSaysSo(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m = clickCard(m, colX0, cardY(m, 1), true, false)
	m.busy["c0-t0"], m.busy["c0-t1"] = op{label: "committing"}, op{label: "committing"}

	m, cmd := update(m, key("L"))
	if cmd != nil || m.flash != "Moved 0 cards to Col 1; 2 busy, skipped" {
		t.Errorf("cmd nil %v, flash %q", cmd == nil, m.flash)
	}
}

func TestABatchMemberThatTurnedBusyStillSettlesTheBatch(t *testing.T) {
	m := tallMouseModel(t)
	b := &batch{verb: "Moved", target: "c1", pending: 1}
	m.busy["c0-t0"] = op{label: "committing", at: time.Now()}
	msg := moveTo(fakeFor(m, nil), m.busy, "c0-t0", 1, m.columns()[1], b)().(actionDoneMsg)
	if msg.batch != b || !errors.Is(msg.err, errBusy) {
		t.Fatalf("msg = %+v, want the batch carried with errBusy", msg)
	}
	m, _ = update(m, msg)
	if m.flash != "Moved 0 cards to c1; 1 busy, skipped" {
		t.Errorf("flash = %q", m.flash)
	}
	if m.busy["c0-t0"].label != "committing" {
		t.Error("the other action's busy entry was cleared")
	}
}

func TestABatchCardsResultJoinsTheBatchSummary(t *testing.T) {
	m := tallMouseModel(t)
	b := &batch{verb: "Moved", target: "c1", pending: 2}
	msg := moveTo(fakeFor(m, errors.New("boom")), m.busy, "c0-t0", 1, m.columns()[1], b)().(actionDoneMsg)
	if msg.batch != b || msg.err == nil || !strings.HasPrefix(msg.err.Error(), "#1: ") {
		t.Fatalf("msg = %+v, want the batch and an error naming the card", msg)
	}
	m, _ = update(m, msg)
	if m.flash != "" {
		t.Errorf("flash after the first of two cards = %q", m.flash)
	}
	m, _ = update(m, moveTo(fakeFor(m, nil), m.busy, "c0-t1", 2, m.columns()[1], b)().(actionDoneMsg))
	if want := "Moved 1 card to c1; 1 failed: #1: boom"; m.flash != want {
		t.Errorf("flash = %q, want %q", m.flash, want)
	}
}

func TestTheSummaryIsKeptWhenTheLastCardNeedsATakeOver(t *testing.T) {
	m := tallMouseModel(t)
	b := &batch{verb: "Moved", target: "c1", pending: 2}
	m, _ = update(m, actionDoneMsg{id: "c0-t0", batch: b, snap: m.snap})
	ext := &engine.ExternalError{ID: "c0-t1", Number: 2, PID: 99}
	m, _ = update(m, actionDoneMsg{id: "c0-t1", batch: b, snap: m.snap, err: fmt.Errorf("#2: %w", ext)})
	if m.mode != modeConfirm {
		t.Errorf("mode = %v, want the take-over prompt", m.mode)
	}
	if !strings.HasPrefix(m.flash, "Moved 1 card to c1; 1 failed") {
		t.Errorf("flash = %q, want the batch summary", m.flash)
	}
}

func TestATakeOverNeverReplacesAnOpenLevelPicker(t *testing.T) {
	m := twoImportedReviews(t)
	m, _ = boardPress(t, m, "L")
	b := m.level.batch
	ext := &engine.ExternalError{ID: "x", Number: 3, PID: 99}
	m, _ = update(m, actionDoneMsg{id: "x", batch: b, snap: m.snap, err: fmt.Errorf("#3: %w", ext)})
	if m.mode != modeReviewLevel {
		t.Errorf("mode = %v, want the picker still open", m.mode)
	}
}

func TestAConfirmNeverReplacesAnOpenLevelPicker(t *testing.T) {
	m := twoImportedReviews(t)
	m, _ = boardPress(t, m, "L")
	asked := m.level.task

	m, _ = update(m, actionDoneMsg{id: "x", snap: m.snap, confirm: func() tea.Cmd { return nil }, confirmText: "Archive?"})
	if m.mode != modeReviewLevel || m.level.task != asked || len(m.levelQueue) != 1 || m.level.batch == nil {
		t.Errorf("mode %v, asking %q, queue %d, batch %v; want the picker and its queue untouched", m.mode, m.level.task, len(m.levelQueue), m.level.batch)
	}

	m, _ = update(m, externalAttachMsg{id: "x", number: 3, pid: 99})
	if m.mode != modeReviewLevel || len(m.levelQueue) != 1 {
		t.Errorf("after an external attach: mode %v, queue %d", m.mode, len(m.levelQueue))
	}
}

func TestAFailedLevelOpensTheNextCardsPicker(t *testing.T) {
	m := twoImportedReviews(t)
	m, _ = boardPress(t, m, "L")
	b, first := m.level.batch, m.level.task
	if err := m.eng.SetReviewLevel(first, "high"); err != nil {
		t.Fatal(err)
	}

	next, _ := m.updateReviewLevel(key("enter"))
	m = next.(Model)
	if m.mode != modeReviewLevel || m.level.task == first || len(m.levelQueue) != 0 {
		t.Fatalf("mode %v, asking %q, queue %d; want the second card's picker", m.mode, m.level.task, len(m.levelQueue))
	}

	second := m.level.task
	next, _ = m.updateReviewLevel(key("enter"))
	m = next.(Model)
	m, _ = update(m, actionDoneMsg{id: second, snap: m.snap, batch: b})
	if want := "Moved 1 card to "; !strings.HasPrefix(m.flash, want) || !strings.Contains(m.flash, "; 1 failed: #") {
		t.Errorf("flash = %q, want %q… 1 failed: #N: …", m.flash, want)
	}
}

func TestQueuedCardsThatNeedNoLevelAnymoreStartAtOnce(t *testing.T) {
	for name, change := range map[string]func(m *Model, id string){
		"already has a level": func(m *Model, id string) {
			if err := m.eng.SetReviewLevel(id, "high"); err != nil {
				t.Fatal(err)
			}
			m.snap = m.eng.Snapshot()
		},
		"is gone": func(m *Model, id string) {
			if err := m.eng.DeleteTask(id); err != nil {
				t.Fatal(err)
			}
			m.snap = m.eng.Snapshot()
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := twoImportedReviews(t)
			m, _ = boardPress(t, m, "L")
			queued := m.levelQueue[0].id
			change(&m, queued)

			next, cmd := m.updateReviewLevel(key("enter"))
			m = next.(Model)
			if cmd == nil || m.mode != modeBoard || len(m.levelQueue) != 0 {
				t.Errorf("cmd nil %v, mode %v, queue %d; want the queued card started without a picker", cmd == nil, m.mode, len(m.levelQueue))
			}
			if _, ok := m.busy[queued]; !ok {
				t.Errorf("busy = %+v, want %s moving", m.busy, queued)
			}
		})
	}
}

func TestCancelledCardsAreCountedInTheSummary(t *testing.T) {
	b := &batch{verb: "Moved", target: "Done", pending: 2, done: 1}
	b.settle(errCancelled, "")
	msg, done := b.settle(errCancelled, "")
	if !done || msg != "Moved 1 card to Done; 2 cancelled" {
		t.Errorf("summary = %q, done %v", msg, done)
	}
}

func TestMarksOnCardsTheBoardHidesAreForgotten(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX0, cardY(m, 0), true, false)
	m = clickCard(m, colX0, cardY(m, 1), true, false)
	m = clickCard(m, colX0, cardY(m, 2), true, false)

	snap := m.snap
	snap.At = snap.At.Add(1)
	var hidden, quick *store.Task
	for _, task := range snap.Tasks {
		switch task.ID {
		case "c0-t0":
			hidden = task
		case "c0-t1":
			quick = task
		}
	}
	hidden.Hidden, quick.Quick = true, true
	m.applySnap(snap)
	wantMarked(t, m, "c0-t2")
}

func TestCtrlATogglesEveryCardInTheColumn(t *testing.T) {
	m := tallMouseModel(t)
	m = clickCard(m, colX1, cardY(m, 0), true, false)
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyLeft})
	m, _ = update(m, key(" "))
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyCtrlA})
	wantMarked(t, m, "c0-t0", "c0-t1", "c0-t2", "c0-t3", "c1-t0")

	m, _ = update(m, tea.KeyMsg{Type: tea.KeyCtrlA})
	wantMarked(t, m, "c1-t0")
}

func TestShiftWheelExtendsTheSelection(t *testing.T) {
	for _, tt := range []struct {
		name     string
		down, up tea.MouseButton
	}{
		{"vertical", tea.MouseButtonWheelDown, tea.MouseButtonWheelUp},
		{"horizontal", tea.MouseButtonWheelRight, tea.MouseButtonWheelLeft},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := tallMouseModel(t)
			y := cardY(m, 0)
			wheel := func(m Model, b tea.MouseButton) Model {
				m, _ = update(m, withMods(mouse(tea.MouseActionPress, b, colX0, y), false, true))
				return m
			}
			m = wheel(m, tt.down)
			m = wheel(m, tt.down)
			wantMarked(t, m, "c0-t0", "c0-t1", "c0-t2")

			m = wheel(m, tt.up)
			wantMarked(t, m, "c0-t0", "c0-t1")
		})
	}
}

func TestWheelWithoutShiftLeavesTheSelectionAlone(t *testing.T) {
	m := tallMouseModel(t)
	y := cardY(m, 0)
	m, _ = update(m, wheelDown(colX0, y))
	m, _ = update(m, mouse(tea.MouseActionPress, tea.MouseButtonWheelRight, colX0, y))
	wantMarked(t, m)
	if got := m.current().ID; got != "c0-t1" {
		t.Errorf("cursor on %s, want c0-t1", got)
	}
}

func TestShiftWheelOverAnotherColumnExtendsFromItsCard(t *testing.T) {
	m := tallMouseModel(t)
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyRight})
	m, _ = update(m, withMods(wheelDown(colX0, cardY(m, 0)), false, true))
	wantMarked(t, m, "c0-t0", "c0-t1")
	if m.col != 0 {
		t.Errorf("cursor in column %d, want 0", m.col)
	}
}
