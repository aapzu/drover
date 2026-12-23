package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/aapzu/drover/internal/agent"
	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/store"
	"github.com/aapzu/drover/internal/tmux"
)

func testModel(width, height, columns int, tasksPerColumn int) Model {
	board := &config.Board{}
	var tasks []*store.Task
	for i := range columns {
		id := fmt.Sprintf("c%d", i)
		board.Columns = append(board.Columns, config.Column{ID: id, Name: fmt.Sprintf("Col %d", i)})
		for j := range tasksPerColumn {
			tasks = append(tasks, &store.Task{ID: fmt.Sprintf("%s-t%d", id, j), Number: len(tasks) + 1, Title: "task", ColumnID: id})
		}
	}
	return Model{
		snap:     engine.Snapshot{Board: board, Tasks: tasks},
		width:    width,
		height:   height,
		selected: map[string]string{},
		busy:     map[string]op{},
		prefs:    prefs{ColumnWidths: map[string]int{}},
	}
}

func sum(ws []int) int {
	total := 0
	for _, w := range ws {
		total += w
	}
	return total
}

func TestColumnWindowFillsWidth(t *testing.T) {
	m := testModel(120, 40, 4, 0)
	start, widths := m.columnWindow(m.lanes()[0])
	if start != 0 || len(widths) != 4 || sum(widths) != 120 {
		t.Fatalf("got start %d widths %v", start, widths)
	}
}

func TestColumnWindowKeepsResizedWidth(t *testing.T) {
	m := testModel(120, 40, 4, 0)
	m.prefs.ColumnWidths["c1"] = 50
	_, widths := m.columnWindow(m.lanes()[0])
	if widths[1] != 50 || sum(widths) != 120 {
		t.Fatalf("got widths %v", widths)
	}
}

func TestColumnWindowLeavesRoomEmptyWhenEveryColumnIsResized(t *testing.T) {
	m := testModel(120, 40, 4, 0)
	for _, id := range []string{"c0", "c1", "c2", "c3"} {
		m.prefs.ColumnWidths[id] = 20
	}
	_, widths := m.columnWindow(m.lanes()[0])
	if !slices.Equal(widths, []int{20, 20, 20, 20}) {
		t.Fatalf("got widths %v", widths)
	}
}

func TestColumnWindowScrollsToSelection(t *testing.T) {
	m := testModel(60, 40, 6, 0)
	m.col = 5
	start, widths := m.columnWindow(m.lanes()[0])
	if start+len(widths) != 6 || sum(widths) != 60 {
		t.Fatalf("got start %d widths %v", start, widths)
	}
}

func TestLayoutPreviewHeightIsClamped(t *testing.T) {
	m := testModel(120, 40, 3, 0)
	m.prefs.PreviewHeight = 100
	l := m.layout()
	if l.boardH != minBoardHeight || l.previewY != l.bodyY+minBoardHeight {
		t.Fatalf("got board %d preview %d", l.boardH, l.previewH)
	}
	m.prefs.HidePreview = true
	if l := m.layout(); l.previewH != 0 || l.boardH != l.bodyH {
		t.Fatalf("hidden preview still takes %d rows", l.previewH)
	}
}

func TestHitTestMatchesRenderedBoard(t *testing.T) {
	for _, d := range []density{densityNormal, densityCompact, densityTall} {
		m := testModel(120, 50, 3, 3)
		m.prefs.Density = d
		l := m.layout()
		lines := strings.Split(m.renderBoard(l), "\n")
		for _, c := range l.cols {
			for k, task := range m.tasksForColumn(c.index) {
				y := l.bodyY + columnHeaderHeight + k*d.cardHeight() + 1
				h := l.hitTest(m, c.x+3, y)
				if h.kind != hitCard || h.task.ID != task.ID {
					t.Fatalf("density %d: hit at %d,%d = %+v, want %s", d, c.x+3, y, h, task.ID)
				}
				row := ansi.Strip(lines[y-l.bodyY])
				if !strings.Contains(ansi.Cut(row, c.x, c.x+c.width), fmt.Sprintf("#%d", task.Number)) {
					t.Fatalf("density %d: row %d %q has no #%d in column %d", d, y, row, task.Number, c.index)
				}
			}
			if h := l.hitTest(m, c.x+c.width-1, l.bodyY+3); h.kind != hitColumnEdge || h.col != c.index {
				t.Fatalf("edge of column %d: %+v", c.index, h)
			}
		}
		if h := l.hitTest(m, 5, l.previewY); h.kind != hitPreviewEdge {
			t.Fatalf("preview border: %+v", h)
		}
		if h := l.hitTest(m, 5, l.previewY+2); h.kind != hitPreview {
			t.Fatalf("preview body: %+v", h)
		}
	}
}

func TestCardHeightMatchesDensity(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	task := m.snap.Tasks[0]
	task.Title = strings.Repeat("long title ", 10)
	for _, d := range []density{densityNormal, densityCompact, densityTall} {
		m.prefs.Density = d
		if got := lipgloss.Height(m.renderCard(task, 30, false, false, 0)); got != d.cardHeight() {
			t.Fatalf("density %d: card is %d rows, want %d", d, got, d.cardHeight())
		}
	}
}

func TestCardLabelsGetTheirOwnRow(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	task := m.snap.Tasks[0]
	task.Labels = []string{"urgent", "bug"}
	task.PR = &store.PR{Number: 1234, State: "OPEN", Branch: "aapeli/a-very-long-branch-name-that-fills-the-meta-line"}
	rows := func() []string {
		return strings.Split(ansi.Strip(m.renderCard(task, 40, false, false, 0)), "\n")
	}
	for _, tc := range []struct {
		density density
		title   string
		row     int
	}{
		{densityNormal, "short", 2},
		{densityNormal, strings.Repeat("long title ", 10), 4},
		{densityTall, "short", 2},
		{densityTall, strings.Repeat("long title ", 10), 4},
	} {
		m.prefs.Density, task.Title = tc.density, tc.title
		got := rows()
		if len(got) != tc.density.cardHeight() {
			t.Fatalf("density %d title %q: %d rows, want %d", tc.density, tc.title, len(got), tc.density.cardHeight())
		}
		if !strings.Contains(got[tc.row], " urgent ") || !strings.Contains(got[tc.row], " bug ") {
			t.Fatalf("density %d title %q: labels not on row %d:\n%s", tc.density, tc.title, tc.row, strings.Join(got, "\n"))
		}
	}
	m.prefs.Density, task.Title = densityCompact, "short"
	if got := rows(); len(got) != 3 || strings.Count(got[1], "●") != 2 {
		t.Fatalf("compact card should show a dot per label:\n%s", strings.Join(got, "\n"))
	}
}

func TestOverlay(t *testing.T) {
	got := overlay("aaaaaa\nbbbbbb\ncccccc", "XY\nZW", 2, 1)
	want := "aaaaaa\nbbXYbb\nccZWcc"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got := overlay("ab", "XY", 4, 0); got != "ab  XY" {
		t.Fatalf("past line end: got %q", got)
	}
}

func TestPreviewWindow(t *testing.T) {
	text := "1\n2\n3\n4\n5\n6\n"
	cases := []struct {
		scroll int
		want   string
	}{
		{0, "4\n5\n6"},
		{2, "2\n3\n4"},
		{3, "1\n2\n3"},
		{50, "1\n2\n3"},
	}
	for _, c := range cases {
		if got := previewWindow(text, 3, c.scroll); got != c.want {
			t.Errorf("scroll %d: got %q want %q", c.scroll, got, c.want)
		}
	}
}

func TestPreviewWindowIgnoresTrailingBlankLines(t *testing.T) {
	text := "1\n2\n3\n4\n\n  \n"
	if got := previewWindow(text, 3, 0); got != "2\n3\n4" {
		t.Fatalf("scroll 0: got %q", got)
	}
	if got := previewWindow(text, 3, 1); got != "1\n2\n3" {
		t.Fatalf("scroll 1: got %q", got)
	}
	styled := "1\n2\n3\n4\n\x1b[0m\n"
	if got := previewWindow(styled, 3, 0); got != "2\n3\n4" {
		t.Fatalf("styled blank line: got %q", got)
	}
	if got := previewWindow("\n  \n", 3, 0); got != "" {
		t.Fatalf("all blank: got %q", got)
	}
}

func TestStalePreviewCaptureIsIgnored(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	id := m.snap.Tasks[0].ID
	at := time.Now()
	next, _ := m.Update(previewMsg{taskID: id, content: "new", history: 10, at: at.Add(time.Second)})
	m = next.(Model)
	m.previewScroll = 4
	next, _ = m.Update(previewMsg{taskID: id, content: "old", history: 50, at: at})
	got := next.(Model)
	if got.previewTxt != "new" || got.previewScroll != 4 || got.previewHistory != 10 {
		t.Fatalf("stale capture changed the preview: text %q scroll %d history %d", got.previewTxt, got.previewScroll, got.previewHistory)
	}
}

func TestPreviewScrollStaysAnchored(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	id := m.snap.Tasks[0].ID
	next, _ := m.Update(previewMsg{taskID: id, history: 100, at: time.Now()})
	m = next.(Model)
	m.previewScroll = 10
	next, _ = m.Update(previewMsg{taskID: id, history: 104, at: time.Now()})
	if got := next.(Model).previewScroll; got != 14 {
		t.Fatalf("scroll is %d after 4 new lines, want 14", got)
	}
	next, _ = next.(Model).Update(previewMsg{taskID: "other", history: 104, at: time.Now()})
	if got := next.(Model).previewScroll; got != 0 {
		t.Fatalf("scroll is %d after switching task, want 0", got)
	}
}

func TestScrollPreviewCapturesOnlyWhenOutOfLines(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	m.previewHistory = 500
	h := m.layout().previewH - 2

	m.previewLines = h + 10
	next, cmd := m.scrollPreview(3)
	if cmd != nil || next.(Model).previewScroll != 3 || next.(Model).previewBusy {
		t.Fatalf("scrolling within the capture: cmd %v scroll %d", cmd != nil, next.(Model).previewScroll)
	}

	next, cmd = m.scrollPreview(20)
	if cmd == nil || !next.(Model).previewBusy {
		t.Fatal("scrolling past the capture did not start one")
	}

	m.previewLines = h + 4
	if _, cmd := m.scrollPreview(4); cmd != nil {
		t.Error("captured although the window still fits the capture")
	}
	if _, cmd := m.scrollPreview(5); cmd == nil {
		t.Error("did not capture although the window runs one line past the capture")
	}
}

func TestScrollingAnswersFromTheCaptureUntilItRunsOut(t *testing.T) {
	deliver := func(complete bool) Model {
		m := testModel(120, 40, 1, 1)
		next, _ := m.Update(previewMsg{taskID: m.snap.Tasks[0].ID, content: "a\nb\nc\n\n", history: 500, complete: complete, at: time.Now()})
		return next.(Model)
	}
	h := deliver(false).layout().previewH - 2
	if h <= 3 {
		t.Fatalf("preview shows %d rows, the test needs it taller than the 3 captured lines", h)
	}

	if _, cmd := deliver(false).scrollPreview(1); cmd == nil {
		t.Error("scrolling past a 3 line capture of a 500 line history captured nothing")
	}
	if _, cmd := deliver(true).scrollPreview(1); cmd != nil {
		t.Error("captured again although the capture holds all of the history")
	}
}

func TestStalePreviewCaptureStillReleasesAndRepeats(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	id := m.snap.Tasks[0].ID
	m.previewAt = time.Now()
	m.previewBusy, m.previewWanted = true, true
	next, again := m.Update(previewMsg{taskID: id, at: m.previewAt.Add(-time.Second)})
	got := next.(Model)
	if again == nil || !got.previewBusy || got.previewWanted {
		t.Fatalf("follow-up %v busy %v wanted %v", again != nil, got.previewBusy, got.previewWanted)
	}
}

func TestPreviewCapturesDoNotStack(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	m.previewHistory = 500
	id := m.snap.Tasks[0].ID

	next, first := m.scrollPreview(3)
	if first == nil {
		t.Fatal("first scroll started no capture")
	}
	next, second := next.(Model).scrollPreview(3)
	m = next.(Model)
	if second != nil || !m.previewWanted {
		t.Fatalf("second scroll while capturing: cmd %v wanted %v", second != nil, m.previewWanted)
	}

	next, again := m.Update(previewMsg{taskID: id, history: 500, at: time.Now()})
	m = next.(Model)
	if again == nil || !m.previewBusy || m.previewWanted {
		t.Fatalf("landed capture: follow-up %v busy %v wanted %v", again != nil, m.previewBusy, m.previewWanted)
	}

	next, none := m.Update(previewMsg{taskID: id, history: 500, at: time.Now()})
	if none != nil || next.(Model).previewBusy {
		t.Fatal("capture with nothing wanted left the preview busy or started another")
	}
}

func TestClicksGoToTheAgentOnlyWhileItsCaptureSaysItTracksTheMouse(t *testing.T) {
	m := liveModel()
	id := m.snap.Tasks[0].ID
	next, _ := m.Update(previewMsg{taskID: id, mouse: true, at: time.Now()})
	if name, ok := next.(Model).clickTarget(); !ok || name != "sess" {
		t.Fatalf("click target %q, %v after a capture from an agent that tracks the mouse", name, ok)
	}
	next, _ = next.(Model).Update(previewMsg{taskID: id, at: time.Now()})
	if name, ok := next.(Model).clickTarget(); ok {
		t.Errorf("click target %q after the agent stopped tracking the mouse", name)
	}
}

func TestTmuxKey(t *testing.T) {
	cases := []struct {
		msg          tea.KeyMsg
		literal, key string
	}{
		{tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("hé")}, "hé", ""},
		{tea.KeyMsg{Type: tea.KeySpace}, " ", ""},
		{tea.KeyMsg{Type: tea.KeyEnter}, "", "Enter"},
		{tea.KeyMsg{Type: tea.KeyTab}, "", "Tab"},
		{tea.KeyMsg{Type: tea.KeyDelete}, "", "DC"},
		{tea.KeyMsg{Type: tea.KeyF10}, "", "F10"},
		{tea.KeyMsg{Type: tea.KeyF12}, "", "F12"},
		{tea.KeyMsg{Type: tea.KeySpace, Alt: true}, "", "M-Space"},
		{tea.KeyMsg{Type: tea.KeyCtrlUp, Alt: true}, "", "M-C-Up"},
		{tea.KeyMsg{Type: tea.KeyEsc}, "", "Escape"},
		{tea.KeyMsg{Type: tea.KeyBackspace}, "", "BSpace"},
		{tea.KeyMsg{Type: tea.KeyShiftTab}, "", "BTab"},
		{tea.KeyMsg{Type: tea.KeyCtrlC}, "", "C-c"},
		{tea.KeyMsg{Type: tea.KeyCtrlUp}, "", "C-Up"},
		{tea.KeyMsg{Type: tea.KeyShiftLeft}, "", "S-Left"},
		{tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p"), Alt: true}, "", "M-p"},
		{tea.KeyMsg{Type: tea.KeyEnter, Alt: true}, "", "M-Enter"},
		{tea.KeyMsg{Type: tea.KeyF5}, "", "F5"},
		{tea.KeyMsg{Type: tea.KeyPgDown}, "", "NPage"},
		{tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("ab"), Alt: true}, "", ""},
	}
	for _, c := range cases {
		literal, key := tmuxKey(c.msg)
		if literal != c.literal || key != c.key {
			t.Errorf("%q: got (%q, %q) want (%q, %q)", c.msg.String(), literal, key, c.literal, c.key)
		}
	}
}

func TestIdleCardWithBackgroundTasksIsNotIdle(t *testing.T) {
	m := testModel(120, 40, 2, 0)
	m.snap.Board.Columns[0].AutoSpawn = true
	task := &store.Task{ID: "t", Number: 1, Title: "Build", ColumnID: "c0",
		Sessions: map[string]*store.Session{store.MainSession: {Status: store.StatusRunning, Activity: store.ActivityIdle, Background: []string{"b1"}}}}
	m.snap.Tasks = []*store.Task{task}
	card := ansi.Strip(m.renderCard(task, 60, false, false, 0))
	if !strings.Contains(card, "◌ background tasks") || strings.Contains(card, "● idle") {
		t.Errorf("card:\n%s", card)
	}
}

func TestGroupCardsShareSessionAndShowMarker(t *testing.T) {
	m := testModel(120, 40, 2, 0)
	m.snap.Board.Columns[0].AutoSpawn = true
	owner := &store.Task{ID: "owner", Number: 1, Title: "Refactor", ColumnID: "c1", ActiveCard: "split",
		Branch: "refactor-1", PR: &store.PR{Number: 10, State: "OPEN", ReviewDecision: "APPROVED"},
		Sessions: map[string]*store.Session{store.MainSession: {Status: store.StatusRunning, Activity: store.ActivityIdle}}}
	split := &store.Task{ID: "split", Number: 2, Title: "PR two", ColumnID: "c0", GroupID: "owner",
		PR: &store.PR{Number: 11, Branch: "two", State: "MERGED"}}
	m.snap.Tasks = []*store.Task{owner, split}

	if m.sessionFor(split) != owner.Sessions[store.MainSession] {
		t.Fatal("split card doesn't resolve its group's session")
	}
	splitCard := ansi.Strip(m.renderCard(split, 60, false, false, 0))
	for _, want := range []string{"⧉ 2/2", "● idle", "PR #11 merged two"} {
		if !strings.Contains(splitCard, want) {
			t.Errorf("split card misses %q:\n%s", want, splitCard)
		}
	}
	// The owner sits in a plain column while the agent works for the split
	// card, so it doesn't show the agent's activity.
	ownerCard := ansi.Strip(m.renderCard(owner, 60, false, false, 0))
	if !strings.Contains(ownerCard, "⧉ 1/2") || strings.Contains(ownerCard, "idle") || !strings.Contains(ownerCard, "✓ approved PR #10") {
		t.Errorf("owner card:\n%s", ownerCard)
	}
	for pr, want := range map[store.PR]string{
		{Number: 12, State: "OPEN", ReviewDecision: "CHANGES_REQUESTED"}:                  "✗ changes PR #12",
		{Number: 15, State: "OPEN", ReviewDecision: "APPROVED", InMergeQueue: true}:       "⇉ queued PR #15",
		{Number: 13, State: "MERGED", Released: true}:                                     "PR #13 released",
		{Number: 14, State: "OPEN", Error: "gh pr view: timed out"}:                       "⚠ gh PR #14",
		{Number: 16, State: "OPEN", Mergeable: "CONFLICTING", ReviewDecision: "APPROVED"}: "⚠ conflicts PR #16",
	} {
		card := &store.Task{ID: "pr", Number: 3, Title: "PR", ColumnID: "c0", PR: &pr}
		if got := ansi.Strip(m.renderCard(card, 60, false, false, 0)); !strings.Contains(got, want) {
			t.Errorf("card misses %q:\n%s", want, got)
		}
	}
}

func TestReviewCardsShowYourReview(t *testing.T) {
	m := testModel(120, 40, 1, 0)
	review := func(pr store.PR) store.PR {
		pr.Number, pr.Review, pr.State = 7, true, "OPEN"
		return pr
	}
	for _, tc := range []struct {
		pr           store.PR
		want, absent []string
	}{
		{review(store.PR{}), []string{"review PR #7"}, []string{"@", "you"}},
		{review(store.PR{Author: "them"}), []string{"review PR #7 @them"}, nil},
		{review(store.PR{Author: "them", MyReview: "APPROVED", HeadSHA: "a", ReviewedSHA: "a"}), []string{"✓ you approved"}, []string{"new commits"}},
		{review(store.PR{Author: "them", MyReview: "CHANGES_REQUESTED", HeadSHA: "a", ReviewedSHA: "a"}), []string{"✗ you requested changes"}, nil},
		{review(store.PR{Author: "them", MyReview: "COMMENTED", HeadSHA: "a", ReviewedSHA: "a"}), []string{"✓ you reviewed"}, nil},
		{review(store.PR{Author: "them", MyReview: "APPROVED", HeadSHA: "b", ReviewedSHA: "a"}), []string{"↻ new commits"}, []string{"you approved"}},
		{review(store.PR{Author: "them", ReviewDecision: "APPROVED"}), nil, []string{"✓ approved"}},
		{review(store.PR{Author: "them", Error: "gh pr view: timed out"}), []string{"⚠ gh"}, nil},
	} {
		card := &store.Task{ID: "pr", Number: 3, Title: "Review", ColumnID: "c0", PR: &tc.pr}
		got := ansi.Strip(m.renderCard(card, 80, false, false, 0))
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Errorf("%+v misses %q:\n%s", tc.pr, want, got)
			}
		}
		for _, absent := range tc.absent {
			if strings.Contains(got, absent) {
				t.Errorf("%+v shows %q:\n%s", tc.pr, absent, got)
			}
		}
	}
}

func TestSiblingsOfSelectedCardStandOut(t *testing.T) {
	m := testModel(120, 40, 2, 0)
	owner := &store.Task{ID: "owner", Number: 1, Title: "Refactor", ColumnID: "c1"}
	split := &store.Task{ID: "split", Number: 2, Title: "PR two", ColumnID: "c0", GroupID: "owner"}
	other := &store.Task{ID: "other", Number: 3, Title: "Other", ColumnID: "c0"}
	m.snap.Tasks = []*store.Task{owner, split, other}
	m.selectTask(owner)

	if got := ansi.Strip(m.renderCard(split, 30, false, false, 0)); !strings.HasPrefix(got, "┏") {
		t.Errorf("sibling of the selected card isn't thick:\n%s", got)
	}
	if got := ansi.Strip(m.renderCard(other, 30, false, false, 0)); !strings.HasPrefix(got, "╭") {
		t.Errorf("ungrouped card changed border:\n%s", got)
	}
	m.selectTask(other)
	if got := ansi.Strip(m.renderCard(split, 30, false, false, 0)); !strings.HasPrefix(got, "╭") {
		t.Errorf("group card is thick without a selected sibling:\n%s", got)
	}
}

func TestSelectedCardHasDoubleBorder(t *testing.T) {
	m := testModel(120, 40, 1, 0)
	task := &store.Task{ID: "t", Number: 1, Title: "Task", ColumnID: "c0"}
	m.snap.Tasks = []*store.Task{task}

	if got := ansi.Strip(m.renderCard(task, 30, true, false, 0)); !strings.HasPrefix(got, "╔") {
		t.Errorf("selected card isn't double-bordered:\n%s", got)
	}
	if got := ansi.Strip(m.renderCard(task, 30, false, false, 0)); !strings.HasPrefix(got, "╭") {
		t.Errorf("unselected card changed border:\n%s", got)
	}
}

func TestGroupsGetDistinctColors(t *testing.T) {
	m := testModel(120, 40, 1, 0)
	var owners, splits []*store.Task
	for i := range len(groupColors) {
		id := fmt.Sprintf("o%d", i)
		owners = append(owners, &store.Task{ID: id, ColumnID: "c0"})
		splits = append(splits, &store.Task{ID: id + "-a", ColumnID: "c0", GroupID: id}, &store.Task{ID: id + "-b", ColumnID: "c0", GroupID: id})
	}
	slices.Reverse(splits[:4])
	m.snap.Tasks = append(owners, splits...)
	seen := map[lipgloss.Color]string{}
	for _, owner := range owners {
		c := m.groupOf(owner).color
		if other, ok := seen[c]; ok {
			t.Fatalf("groups %s and %s share color %s", other, owner.ID, c)
		}
		seen[c] = owner.ID
	}
	for _, split := range splits {
		if got, want := m.groupOf(split).color, m.groupOf(m.task(split.GroupID)).color; got != want {
			t.Errorf("%s is %s, its owner %s", split.ID, got, want)
		}
	}
}

func TestContextLabel(t *testing.T) {
	for _, c := range []struct {
		usage agent.Usage
		want  string
	}{
		{agent.Usage{}, ""},
		{agent.Usage{Model: "claude-opus-5-5", Context: 420_000, Cost: 1.2}, "42%"},
		{agent.Usage{Model: "gpt-5.6-sol", Context: 129_200, Window: 258_400}, "50%"},
		{agent.Usage{Model: "claude-mystery", Context: 5000, Cost: 0.001}, ""},
	} {
		if got := contextLabel(&store.Session{Usage: c.usage}); got != c.want {
			t.Errorf("contextLabel(%+v) = %q, want %q", c.usage, got, c.want)
		}
	}
}

func TestFilterNarrowsColumnsUntilCleared(t *testing.T) {
	m := testModel(120, 40, 2, 0)
	m.filterInput = textinput.New()
	m.snap.Tasks = []*store.Task{
		{ID: "a", Number: 1, Title: "Fix the login bug", ColumnID: "c0"},
		{ID: "b", Number: 2, Title: "Dark mode", Branch: "dark-mode-1234", ColumnID: "c0"},
		{ID: "c", Number: 3, Title: "Review", ColumnID: "c1", PR: &store.PR{Number: 42, Title: "Login page"}},
	}
	ids := func() string {
		var out []string
		for i := range m.columns() {
			for _, t := range m.tasksForColumn(i) {
				out = append(out, t.ID)
			}
		}
		return strings.Join(out, ",")
	}

	next, _ := m.updateBoard(key("/"))
	m = next.(Model)
	next, _ = m.updateFilter(key("LOGIN"))
	m = next.(Model)
	if got := ids(); got != "a,c" {
		t.Errorf("filter LOGIN shows %s, want a,c", got)
	}
	m.filterInput.SetValue("")
	next, _ = m.updateFilter(key("dark 1234"))
	m = next.(Model)
	next, _ = m.updateFilter(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	if got := ids(); m.mode != modeBoard || got != "b" {
		t.Errorf("after enter: mode %v, cards %s, want the board showing b", m.mode, got)
	}
	next, _ = m.updateBoard(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(Model)
	if got := ids(); got != "a,b,c" {
		t.Errorf("esc left %s", got)
	}
}

func TestFilterModeKeepsCardsNavigable(t *testing.T) {
	m := testModel(120, 40, 1, 0)
	m.filterInput = textinput.New()
	m.snap.Tasks = []*store.Task{
		{ID: "a", Number: 1, Title: "Login one", ColumnID: "c0"},
		{ID: "b", Number: 2, Title: "Login two", ColumnID: "c0"},
		{ID: "c", Number: 3, Title: "Other", ColumnID: "c0"},
	}
	next, _ := m.updateBoard(key("/"))
	m = next.(Model)
	next, _ = m.updateFilter(key("login"))
	m = next.(Model)

	next, _ = m.updateFilter(tea.KeyMsg{Type: tea.KeyDown})
	m = next.(Model)
	if m.mode != modeFilter || m.current().ID != "b" {
		t.Fatalf("down: mode %v, selected %s, want filter mode on b", m.mode, m.current().ID)
	}

	l := m.layout()
	x, y := l.cols[0].x+3, l.bodyY+columnHeaderHeight+1
	if h := l.hitTest(m, x, y); h.kind != hitCard || h.task.ID != "a" {
		t.Fatalf("hit at %d,%d = %+v, want card a", x, y, h)
	}
	next, _ = m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: x, Y: y})
	m = next.(Model)
	if m.mode != modeBoard || m.current().ID != "a" || m.filter != "login" {
		t.Errorf("click: mode %v, selected %s, filter %q, want board on a keeping the filter", m.mode, m.current().ID, m.filter)
	}
}

func TestCardLinksPRsInItsTitle(t *testing.T) {
	m := testModel(120, 40, 1, 0)
	m.snap.RepoURL = "https://github.com/acme/app"
	other := "https://github.com/acme/infra/pull/7"
	link := func(url, text string) string { return ansi.SetHyperlink(url) + text + ansi.ResetHyperlink() }
	for _, tc := range []struct {
		title string
		pr    *store.PR
		want  []string
	}{
		{"Review PR 21 ADR", nil, []string{link(m.snap.RepoURL+"/pull/21", "21")}},
		{"Rebase pr #21 and PR-22", nil, []string{link(m.snap.RepoURL+"/pull/21", "#21"), link(m.snap.RepoURL+"/pull/22", "22")}},
		{"Review PR 7", &store.PR{Number: 7, URL: other}, []string{link(other, "7")}},
		{"Ship it by APR 21, see #21", nil, nil},
	} {
		card := &store.Task{ID: "t", Number: 3, Title: tc.title, ColumnID: "c0"}
		plain := m.renderCard(card, 60, false, false, 0)
		card.PR = tc.pr
		for _, density := range []density{densityNormal, densityCompact} {
			m.prefs.Density = density
			got := m.renderCard(card, 60, true, false, 0)
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("%q, density %v: missing %q in:\n%q", tc.title, density, want, got)
				}
			}
			if links := strings.Count(strings.SplitN(got, "\n", 3)[1], "\x1b]8;;h"); links != len(tc.want) {
				t.Errorf("%q, density %v: %d title links, want %d:\n%q", tc.title, density, links, len(tc.want), got)
			}
		}
		m.prefs.Density = densityNormal
		if tc.pr == nil && ansi.Strip(m.renderCard(card, 60, false, false, 0)) != ansi.Strip(plain) {
			t.Errorf("%q: the links change the visible card", tc.title)
		}
	}
	m.snap.RepoURL = ""
	card := &store.Task{ID: "t", Number: 3, Title: "Review PR 21", ColumnID: "c0"}
	if got := m.renderCard(card, 60, false, false, 0); strings.Contains(got, "\x1b]8") {
		t.Errorf("card links a PR without a repo URL:\n%q", got)
	}
}

func TestSelectedCardKeepsTitleLinks(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	m := testModel(120, 40, 1, 0)
	m.snap.RepoURL = "https://github.com/acme/app"
	url := m.snap.RepoURL + "/pull/92994"
	card := &store.Task{ID: "t", Number: 80, Title: "Audit PR 92994 key usage", ColumnID: "c0"}
	for _, density := range []density{densityNormal, densityCompact} {
		m.prefs.Density = density
		got := m.renderCard(card, 50, true, false, 0)
		if !strings.Contains(got, ansi.SetHyperlink(url)) || !strings.Contains(got, ansi.ResetHyperlink()) {
			t.Errorf("density %v: link broken:\n%q", density, got)
		}
		if !strings.Contains(ansi.Strip(got), card.Title) {
			t.Errorf("density %v: title text lost:\n%q", density, got)
		}
		for _, line := range strings.Split(got, "\n") {
			if w := ansi.StringWidth(line); w != 50 {
				t.Errorf("density %v: line %d wide, want 50:\n%q", density, w, line)
			}
		}
	}
}

func TestCardLinksItsPR(t *testing.T) {
	m := testModel(120, 40, 1, 0)
	url := "https://github.com/acme/app/pull/21"
	card := &store.Task{ID: "pr", Number: 3, Title: "PR", ColumnID: "c0",
		PR: &store.PR{Number: 21, URL: url, State: "OPEN", Branch: "a-long-branch-name"}}
	for _, width := range []int{60, 18} {
		got := m.renderCard(card, width, false, false, 0)
		if open := strings.Count(got, ansi.SetHyperlink(url)); open != 1 {
			t.Errorf("width %d: %d hyperlinks opened:\n%q", width, open, got)
		}
		if closed := strings.Count(got, ansi.ResetHyperlink()); closed != 1 {
			t.Errorf("width %d: %d hyperlinks closed:\n%q", width, closed, got)
		}
	}
	linked := m.renderCard(card, 60, false, false, 0)
	if !strings.Contains(linked, ansi.SetHyperlink(url)+"PR #21"+ansi.ResetHyperlink()) {
		t.Errorf("link doesn't wrap exactly the PR number:\n%q", linked)
	}
	card.PR.URL = ""
	plain := m.renderCard(card, 60, false, false, 0)
	if strings.Contains(plain, "\x1b]8") {
		t.Errorf("card links a PR without a URL:\n%q", plain)
	}
	if ansi.Strip(linked) != ansi.Strip(plain) {
		t.Errorf("the link changes the visible card:\n%s\nvs\n%s", ansi.Strip(linked), ansi.Strip(plain))
	}
}

func TestFilterMatchesTheIssueKeyAndThePRBranch(t *testing.T) {
	tasks := []*store.Task{
		{ID: "a", Number: 1, Title: "one", ColumnID: "c0", Issue: &store.Issue{Key: "DX-77"}},
		{ID: "b", Number: 2, Title: "two", ColumnID: "c0", PR: &store.PR{Number: 5, Branch: "feature/login"}},
		{ID: "c", Number: 3, Title: "three", ColumnID: "c0"},
	}
	for filter, want := range map[string]string{"dx-77": "a", "FEATURE/login": "b", "#5": "b", "dx-77 login": ""} {
		m := testModel(120, 40, 1, 0)
		m.snap.Tasks = tasks
		m.filter = filter
		if got := ids(m.tasksForColumn(0)); got != want {
			t.Errorf("filter %q shows %q, want %q", filter, got, want)
		}
	}
}

func TestFilterThatHidesTheSelectedCardMovesTheCursorToAMatch(t *testing.T) {
	m := testModel(120, 40, 1, 0)
	m.snap.Tasks = []*store.Task{
		{ID: "a", Number: 1, Title: "login one", ColumnID: "c0"},
		{ID: "b", Number: 2, Title: "login two", ColumnID: "c0"},
		{ID: "c", Number: 3, Title: "other", ColumnID: "c0"},
	}
	m.selected["c0"] = "c"
	m.filter = "login"
	if got := m.current(); got == nil || got.ID != "a" {
		t.Fatalf("cursor on %v, want the first card that matches", got)
	}
	m, _ = update(m, key("j"))
	if got := m.current(); got == nil || got.ID != "b" {
		t.Errorf("j moved the cursor to %v, want the next match", got)
	}

	m.filter = "nothing like this"
	if got := m.current(); got != nil {
		t.Errorf("cursor on %v with no match", got.ID)
	}
	if _, cmd := update(m, key("r")); cmd != nil {
		t.Error("a card action ran with no card selected")
	}
}

func TestPreviewNeedsRoomBesideTheBoard(t *testing.T) {
	for height, want := range map[int]bool{15: false, 16: true, 40: true} {
		m := testModel(120, height, 3, 0)
		l := m.layout()
		if got := l.previewH > 0; got != want {
			t.Errorf("height %d: preview rows = %d, want a preview = %v", height, l.previewH, want)
		}
		if l.boardH+l.previewH != l.bodyH {
			t.Errorf("height %d: board %d + preview %d rows don't fill the body's %d", height, l.boardH, l.previewH, l.bodyH)
		}
	}
}

func TestColumnsThatDoNotFitStayWithinTheBoard(t *testing.T) {
	tests := []struct {
		name        string
		width, cols int
	}{
		{"all fit", 120, 4},
		{"too many for the width", 60, 6},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := testModel(tt.width, 40, tt.cols, 1)
			l := m.layout()
			if w := lipgloss.Width(m.renderBoard(l)); w > l.boardW {
				t.Errorf("board is %d wide, only %d fit", w, l.boardW)
			}
		})
	}
}

func TestFrameMemoDoesNotChangeWhatIsDrawn(t *testing.T) {
	m := testModel(120, 30, 2, 3)
	m.snap.Tasks[1].GroupID = m.snap.Tasks[0].ID
	m.snap.Tasks[2].GroupID = m.snap.Tasks[0].ID
	m.eng = &engine.Engine{Root: t.TempDir()}
	l := m.layout()

	plain := m.renderMain(l)
	memoed := m
	memoed.memo = &frameMemo{groups: map[string]*cardGroup{}}
	if got := memoed.renderMain(l); got != plain {
		t.Errorf("memoised board differs:\n%s\nwant\n%s", got, plain)
	}
	if m.View() != m.View() {
		t.Error("View is not repeatable")
	}
	if m.memo != nil {
		t.Error("View left its memo on the model")
	}
	owner := m.snap.Tasks[0]
	if g := memoed.groupOf(owner); g == nil || memoed.groupOf(m.snap.Tasks[1]) != g {
		t.Error("cards of one group don't share their group")
	}
	if memoed.groupOf(m.snap.Tasks[3]) != nil || !hasGroup(memoed.memo, m.snap.Tasks[3].ID) {
		t.Error("a card of its own isn't remembered as such")
	}
}

func TestTicksDoNotCaptureWhileACardIsDragged(t *testing.T) {
	captures := func(m Model) bool {
		_, cmd := update(m, tickMsg{})
		return hasMsg(msgTypes(cmd), "previewMsg")
	}
	m := liveCard(t, "a")
	m.mode, m.frame = modeBoard, 1
	if !captures(m) {
		t.Fatal("a tick on the board didn't capture")
	}
	m.drag = dragState{kind: dragCard, task: m.current().ID}
	if captures(m) {
		t.Error("a tick captured during a card drag")
	}
}

func hasGroup(memo *frameMemo, id string) bool {
	_, ok := memo.groups[id]
	return ok
}

func TestLiveViewShowsTheAgentCursorOnlyWhileLive(t *testing.T) {
	forceColor(t)
	m := testModel(120, 40, 1, 1)
	id := m.snap.Tasks[0].ID
	m.snap.Live = map[string]string{id: "sess"}
	frame := func(cur tmux.Cursor) {
		next, _ := m.Update(previewMsg{taskID: id, content: "❯ hi\n", cursor: cur, at: time.Now().Add(time.Second)})
		m = next.(Model)
	}
	painted := selStyle.Render("h")

	frame(tmux.Cursor{X: 2, Line: 0, Visible: true})
	m.mode = modeLive
	if !strings.Contains(m.renderPreview(m.layout().previewH), painted) {
		t.Error("live view has no cursor on the 'h'")
	}
	m.mode = modeBoard
	if strings.Contains(m.renderPreview(m.layout().previewH), painted) {
		t.Error("the board preview shows a cursor")
	}
	frame(tmux.Cursor{X: 2, Line: 0})
	m.mode = modeLive
	if strings.Contains(m.renderPreview(m.layout().previewH), painted) {
		t.Error("a hidden cursor is painted")
	}

	// Each of these must render exactly as it does with the cursor hidden.
	unpainted := func(what string) {
		t.Helper()
		with := m.renderPreview(m.layout().previewH)
		m.previewCursor = tmux.Cursor{}
		if without := m.renderPreview(m.layout().previewH); with != without {
			t.Errorf("%s: the cursor changed the preview:\n%s\nwant\n%s", what, with, without)
		}
	}

	frame(tmux.Cursor{X: 2, Line: 0, Visible: true})
	m.snap.Live = nil
	unpainted("a card without a running agent")

	m.snap.Live = map[string]string{id: "sess"}
	frame(tmux.Cursor{X: 2, Line: 0, Visible: true})
	m.snap.Tasks[0].Sessions = map[string]*store.Session{store.MainSession: {Status: store.StatusExternal, PID: 4242, LastReply: "hello"}}
	unpainted("an external session's note")

	m.snap.Tasks[0].Sessions = nil
	var lines []string
	for i := range 100 {
		lines = append(lines, fmt.Sprintf("l%02d", i))
	}
	next, _ := m.Update(previewMsg{taskID: id, content: strings.Join(lines, "\n"), history: 200, cursor: tmux.Cursor{X: 0, Line: 99, Visible: true}, at: time.Now().Add(2 * time.Second)})
	m = next.(Model)
	m.previewScroll = 50
	unpainted("a cursor scrolled out of the window")
}
