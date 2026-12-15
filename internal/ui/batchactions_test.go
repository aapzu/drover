package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/store"
)

// markedBoard is a board of three cards in the first column, the first two
// marked, with the cursor on the first. It returns the model and the cards.
func markedBoard(t *testing.T) (Model, []*store.Task) {
	t.Helper()
	m := realModel(t, "a", "b", "c")
	cards := m.tasksIn(m.columns()[0].ID)
	m.setMarked(cards[0].ID, true)
	m.setMarked(cards[1].ID, true)
	return m, cards
}

func settle(m Model, b *batch, cards ...*store.Task) Model {
	for _, c := range cards {
		m, _ = update(m, actionDoneMsg{id: c.ID, snap: m.snap, batch: b})
	}
	return m
}

func TestCardKeysActOnEveryMarkedCard(t *testing.T) {
	for _, tt := range []struct{ key, label, verb string }{
		{"S", "suspending", "Suspended"},
		{"r", "starting agent", "Started"},
		{"u", "updating from base", "Updated"},
		{"A", "archiving", "Archived"},
		{"b", "hiding", "Hid"},
		{"P", "pinning", "Pinned"},
	} {
		t.Run(tt.key, func(t *testing.T) {
			m, cards := markedBoard(t)
			m, started := boardPress(t, m, tt.key)
			if !started {
				t.Fatal("no command")
			}
			b := m.busy[cards[0].ID].batch
			if b == nil || b.verb != tt.verb || m.busy[cards[1].ID].batch != b {
				t.Fatalf("busy = %+v, want both cards in one %q batch", m.busy, tt.verb)
			}
			if m.busy[cards[0].ID].label != tt.label || m.busy[cards[1].ID].label != tt.label {
				t.Errorf("busy = %+v, want %q", m.busy, tt.label)
			}
			if _, busy := m.busy[cards[2].ID]; busy {
				t.Error("the unmarked card was acted on")
			}

			m = settle(m, b, cards[0])
			if m.flash != "" {
				t.Errorf("flash %q after the first of two cards", m.flash)
			}
			m = settle(m, b, cards[1])
			if want := tt.verb + " 2 cards"; m.flash != want {
				t.Errorf("flash = %q, want %q", m.flash, want)
			}
		})
	}
}

func TestCardKeysStillActOnTheCursorCardWhenNothingIsMarked(t *testing.T) {
	m := realModel(t, "a", "b")
	cur := m.current()
	m, started := boardPress(t, m, "S")
	if !started || len(m.busy) != 1 || m.busy[cur.ID].label != "suspending" || m.busy[cur.ID].batch != nil {
		t.Errorf("busy = %+v, want only the cursor card, outside any batch", m.busy)
	}
}

func TestABatchActionSkipsABusyCard(t *testing.T) {
	m, cards := markedBoard(t)
	m.busy[cards[1].ID] = op{label: "committing"}
	m, _ = boardPress(t, m, "S")
	if m.busy[cards[1].ID].label != "committing" || m.busy[cards[0].ID].label != "suspending" {
		t.Fatalf("busy = %+v", m.busy)
	}
	m = settle(m, m.busy[cards[0].ID].batch, cards[0])
	if want := "Suspended 1 card; 1 busy, skipped"; m.flash != want {
		t.Errorf("flash = %q, want %q", m.flash, want)
	}
}

func TestAnErrorInABatchActionNamesTheCard(t *testing.T) {
	m, cards := markedBoard(t)
	b := &batch{verb: "Hid", pending: 2}
	msg := taskOp(m.eng, m.busy, cards[0], "hiding", b, func() error { return errors.New("boom") })().(actionDoneMsg)
	if want := fmt.Sprintf("#%d: boom", cards[0].Number); msg.err == nil || msg.err.Error() != want {
		t.Errorf("err = %v, want %q", msg.err, want)
	}
	alone := taskOp(m.eng, m.busy, cards[1], "hiding", nil, func() error { return errors.New("boom") })().(actionDoneMsg)
	if alone.err == nil || alone.err.Error() != "boom" {
		t.Errorf("a card outside a batch got err %v, want it unchanged", alone.err)
	}
}

func TestTogglingSeveralCardsSetsThemUnlessAllHaveTheFlag(t *testing.T) {
	m, cards := markedBoard(t)
	cards[0].Pinned = true

	m, _ = boardPress(t, m, "P")
	if _, busy := m.busy[cards[0].ID]; busy || m.busy[cards[1].ID].label != "pinning" {
		t.Fatalf("busy = %+v, want only the unpinned card pinned", m.busy)
	}

	m, cards = markedBoard(t)
	cards[0].Pinned, cards[1].Pinned = true, true
	m, _ = boardPress(t, m, "P")
	b := m.busy[cards[0].ID].batch
	if b == nil || b.verb != "Unpinned" || m.busy[cards[1].ID].batch != b {
		t.Errorf("busy = %+v, want both cards unpinned in one batch", m.busy)
	}
}

func TestDeletingSeveralCardsAsksOnce(t *testing.T) {
	m, cards := markedBoard(t)
	m, started := boardPress(t, m, "x")
	if m.mode != modeConfirm || started || !strings.Contains(m.confirmText, "Delete 2 cards?") {
		t.Fatalf("mode %v, text %q", m.mode, m.confirmText)
	}
	if len(m.busy) != 0 {
		t.Fatalf("busy = %+v before the answer", m.busy)
	}

	no, _ := update(m, key("n"))
	if len(no.busy) != 0 {
		t.Errorf("n deleted: %+v", no.busy)
	}

	yes, cmd := update(m, key("y"))
	if cmd == nil {
		t.Fatal("y returned no command")
	}
	b := yes.busy[cards[0].ID].batch
	if yes.busy[cards[0].ID].label != "deleting" || b == nil || b.verb != "Deleted" || yes.busy[cards[1].ID].batch != b {
		t.Errorf("busy = %+v, want both cards deleting in one batch", yes.busy)
	}
}

func TestDeletingSeveralCardsWarnsAboutASharedAgent(t *testing.T) {
	m, cards := markedBoard(t)
	other := m.tasksIn(m.columns()[0].ID)[2]
	cards[1].GroupID, other.GroupID = cards[0].ID, cards[0].ID

	if text := m.deleteText([]*store.Task{cards[0], cards[1]}, 0); !strings.Contains(text, "shared with other cards") {
		t.Errorf("text = %q, want the shared agent warning", text)
	}
	if text := m.deleteText([]*store.Task{cards[0], cards[1], other}, 0); strings.Contains(text, "shared") {
		t.Errorf("text = %q, want no warning when the whole group goes", text)
	}
}

func TestSendingToSeveralCards(t *testing.T) {
	m, cards := markedBoard(t)
	m.setMarked(cards[2].ID, true)
	m.snap.Live = map[string]string{cards[0].ID: "s0", cards[1].ID: "s1"}

	m, _ = boardPress(t, m, "s")
	if m.mode != modeSend {
		t.Fatalf("mode = %v", m.mode)
	}
	if footer := ansi.Strip(m.renderFooter()); !strings.Contains(footer, "Send to 2 agents ›") {
		t.Errorf("footer = %q", footer)
	}
	m, _ = update(m, key("hello"))
	m, cmd := update(m, special(tea.KeyEnter))
	if cmd == nil || m.mode != modeBoard {
		t.Fatalf("cmd nil %v, mode %v", cmd == nil, m.mode)
	}
	b := m.busy[cards[0].ID].batch
	if m.busy[cards[0].ID].label != "sending" || b == nil || b.verb != "Sent to" || m.busy[cards[1].ID].batch != b {
		t.Errorf("busy = %+v, want both live cards sending in one batch", m.busy)
	}
	if _, busy := m.busy[cards[2].ID]; busy {
		t.Error("the card without an agent was sent to")
	}
	m = settle(m, b, cards[0], cards[1])
	if want := "Sent to 2 cards"; m.flash != want {
		t.Errorf("flash = %q, want %q", m.flash, want)
	}
}

func TestSendingIncludesSuspendedAgents(t *testing.T) {
	m, cards := markedBoard(t)
	m.snap.Live = map[string]string{cards[0].ID: "s0"}
	suspended := func() map[string]*store.Session {
		return map[string]*store.Session{store.MainSession: {Key: store.MainSession, Status: store.StatusSuspended}}
	}
	cards[1].Sessions = suspended()
	cards[2].Sessions = suspended()
	for _, c := range m.columns() {
		if c.IsDone() {
			cards[2].ColumnID = c.ID
		}
	}
	m.setMarked(cards[2].ID, true)

	if got := m.sendTargets(m.current()); len(got) != 2 || got[0] != cards[0] || got[1] != cards[1] {
		t.Fatalf("targets = %v, want the live and the suspended card but not the one in Done", got)
	}
	m.clearMarks()
	m.selected[m.columns()[0].ID] = cards[1].ID
	m, _ = boardPress(t, m, "s")
	if m.mode != modeSend || m.modalTask != cards[1].ID {
		t.Errorf("mode %v modal task %q, want the send prompt for the suspended card", m.mode, m.modalTask)
	}
}

func TestSendingNeedsOneRunningAgentAmongTheMarkedCards(t *testing.T) {
	m, _ := markedBoard(t)
	m, _ = boardPress(t, m, "s")
	if m.mode != modeBoard || m.flash != "No running agent for the selected cards" {
		t.Errorf("mode %v, flash %q", m.mode, m.flash)
	}
}

func TestACardsGroupIsSentToOnce(t *testing.T) {
	m, cards := markedBoard(t)
	cards[1].GroupID = cards[0].ID
	m.snap.Live = map[string]string{cards[0].ID: "s", cards[1].ID: "s"}

	m, _ = boardPress(t, m, "s")
	m, _ = update(m, key("hi"))
	m, _ = update(m, special(tea.KeyEnter))
	if len(m.busy) != 1 || m.busy[cards[0].ID].label != "sending" {
		t.Errorf("busy = %+v, want one send to the shared agent", m.busy)
	}
	if want := fmt.Sprintf("Sent to #%d", cards[0].Number); m.flash != want {
		t.Errorf("flash = %q, want %q", m.flash, want)
	}
}

func TestMarkedReviewsAskForTheirLevelsWhenResumed(t *testing.T) {
	m := twoImportedReviews(t)
	m, _ = boardPress(t, m, "r")
	if m.mode != modeReviewLevel || len(m.levelQueue) != 1 {
		t.Fatalf("mode %v, queue %d; want the picker open with one card waiting", m.mode, len(m.levelQueue))
	}
	next, _ := m.updateReviewLevel(key("enter"))
	next, cmd := next.(Model).updateReviewLevel(key("enter"))
	m = next.(Model)
	if cmd == nil || m.mode != modeBoard || len(m.busy) != 2 {
		t.Errorf("cmd nil %v, mode %v, busy %+v", cmd == nil, m.mode, m.busy)
	}
}

func TestAQuickTaskActsAloneWhateverIsMarked(t *testing.T) {
	m, cards := markedBoard(t)
	cards[2].Quick = true
	if got := m.actOn(cards[2]); len(got) != 1 || got[0] != cards[2] {
		t.Errorf("actOn = %v, want just the quick task", ids(got))
	}
}

func TestArchivingADirtyWorktreeInABatchFailsWithoutAsking(t *testing.T) {
	m := testModel(120, 40, 1, 2)
	eng := &fakeArchiver{err: engine.ErrDirty}
	b := &batch{verb: "Archived", pending: 2}
	for i, id := range []string{"c0-t0", "c0-t1"} {
		msg := archiveCard(eng, m.busy, id, i+1, true, false, b)().(actionDoneMsg)
		if msg.confirm != nil || !errors.Is(msg.err, engine.ErrDirty) {
			t.Fatalf("msg = %+v, want a failure that doesn't ask", msg)
		}
		m, _ = update(m, msg)
		if m.mode == modeConfirm {
			t.Fatal("a card of a batch opened the confirm")
		}
	}
	want := "Archived 0 cards; 2 failed: #1: worktree has uncommitted changes; archive it alone to force (also #2)"
	if m.flash != want {
		t.Errorf("flash = %q, want %q", m.flash, want)
	}
}

func TestDeletingCardsThatAllTurnedBusyBeforeTheAnswerSaysSo(t *testing.T) {
	m, cards := markedBoard(t)
	m, _ = boardPress(t, m, "x")
	m.busy[cards[0].ID], m.busy[cards[1].ID] = op{label: "committing"}, op{label: "committing"}

	m, cmd := update(m, key("y"))
	if cmd != nil || m.mode != modeBoard || m.flash != "Deleted 0 cards; 2 busy, skipped" {
		t.Errorf("cmd nil %v, mode %v, flash %q", cmd == nil, m.mode, m.flash)
	}
}

func TestEscCancelsEveryMarkedReviewWaitingToBeStarted(t *testing.T) {
	m := twoImportedReviews(t)
	m, _ = boardPress(t, m, "r")
	next, cmd := m.updateReviewLevel(key("esc"))
	m = next.(Model)
	if cmd != nil || m.mode != modeBoard || len(m.busy) != 0 || m.flash != "Started 0 cards; 2 cancelled" {
		t.Errorf("cmd nil %v, mode %v, busy %+v, flash %q", cmd == nil, m.mode, m.busy, m.flash)
	}
}

func TestACardsGroupIsStartedAndUpdatedOnce(t *testing.T) {
	for _, k := range []string{"r", "u"} {
		m, cards := markedBoard(t)
		cards[1].GroupID = cards[0].ID
		m, _ = boardPress(t, m, k)
		if len(m.busy) != 1 {
			t.Errorf("%s: busy = %+v, want the shared agent's card once", k, m.busy)
		}
	}
}

func TestSendingToAnAgentThatDiedWhileTypingSaysSo(t *testing.T) {
	m := liveCard(t, "a")
	m, _ = update(m, key("s"))
	m, _ = update(m, key("hi"))
	m.snap.Live = nil
	m, cmd := update(m, special(tea.KeyEnter))
	if cmd != nil || m.mode != modeBoard || !strings.Contains(m.flash, "not sent") {
		t.Errorf("cmd nil %v, mode %v, flash %q", cmd == nil, m.mode, m.flash)
	}
}

func TestTheDeletePromptForOneCardKeepsItsVariants(t *testing.T) {
	m, cards := markedBoard(t)
	card := cards[0]
	card.Quick = true
	if text := m.deleteText([]*store.Task{card}, 0); !strings.HasPrefix(text, "Delete quick task #") {
		t.Errorf("quick task: %q", text)
	}
	cards[1].GroupID = card.ID
	if text := m.deleteText([]*store.Task{card}, 0); !strings.Contains(text, "Only this card goes") {
		t.Errorf("a card sharing an agent: %q", text)
	}
}

func TestASecondTakeOverDoesNotReplaceAnOpenPrompt(t *testing.T) {
	m, cards := markedBoard(t)
	m.mode, m.confirmText = modeConfirm, "Delete 2 cards? (y/N)"
	b := &batch{verb: "Started", pending: 1}
	ext := &engine.ExternalError{ID: cards[0].ID, Number: cards[0].Number, PID: 99}
	m, _ = update(m, actionDoneMsg{id: cards[0].ID, batch: b, snap: m.snap, err: fmt.Errorf("#%d: %w", cards[0].Number, ext)})
	if m.confirmText != "Delete 2 cards? (y/N)" {
		t.Errorf("confirmText = %q, want the open prompt kept", m.confirmText)
	}
}

// cursorOffMarks is markedBoard with the cursor moved to the unmarked card.
func cursorOffMarks(t *testing.T) (Model, []*store.Task) {
	t.Helper()
	m, cards := markedBoard(t)
	m.selected[m.columns()[0].ID] = cards[2].ID
	if m.current().ID != cards[2].ID {
		t.Fatal("the cursor did not move to the unmarked card")
	}
	return m, cards
}

func TestDestructiveKeysWithTheCursorOffTheMarksActOnTheMarkedCardsOnly(t *testing.T) {
	for _, tt := range []struct{ key, label string }{
		{"A", "archiving"},
		{"b", "hiding"},
		{"S", "suspending"},
	} {
		t.Run(tt.key, func(t *testing.T) {
			m, cards := cursorOffMarks(t)
			m, _ = boardPress(t, m, tt.key)
			if m.busy[cards[0].ID].label != tt.label || m.busy[cards[1].ID].label != tt.label {
				t.Errorf("busy = %+v, want both marked cards %s", m.busy, tt.label)
			}
			if _, busy := m.busy[cards[2].ID]; busy {
				t.Error("the card under the cursor was acted on")
			}
		})
	}

	m, cards := cursorOffMarks(t)
	m, _ = boardPress(t, m, "x")
	if !strings.Contains(m.confirmText, "Delete 2 cards?") {
		t.Fatalf("text = %q", m.confirmText)
	}
	m, _ = update(m, key("y"))
	if m.busy[cards[0].ID].label != "deleting" || m.busy[cards[1].ID].label != "deleting" {
		t.Errorf("busy = %+v, want both marked cards deleting", m.busy)
	}
	if _, busy := m.busy[cards[2].ID]; busy {
		t.Error("the card under the cursor was deleted")
	}
}

func TestSendingFromACursorOffTheMarksSaysWhereItGoes(t *testing.T) {
	m, cards := cursorOffMarks(t)
	m.snap.Live = map[string]string{cards[0].ID: "s0", cards[2].ID: "s2"}
	m, _ = boardPress(t, m, "s")
	want := fmt.Sprintf("Send to #%d ›", cards[0].Number)
	if footer := ansi.Strip(m.renderFooter()); !strings.Contains(footer, want) {
		t.Errorf("footer = %q, want %q", footer, want)
	}

	m, _ = boardPress(t, realModelWithLive(t), "s")
	if footer := ansi.Strip(m.renderFooter()); strings.Contains(footer, "Send to") {
		t.Errorf("footer = %q, want plain Send when it goes to the cursor card", footer)
	}
}

func realModelWithLive(t *testing.T) Model {
	t.Helper()
	return liveCard(t, "a", "b")
}

func TestSendingWithNoLiveMarkedCardNamesTheSelection(t *testing.T) {
	m, cards := cursorOffMarks(t)
	m.snap.Live = map[string]string{cards[2].ID: "s2"}
	m, _ = boardPress(t, m, "s")
	if m.mode != modeBoard || m.flash != "No running agent for the selected cards" {
		t.Errorf("mode %v, flash %q", m.mode, m.flash)
	}
}

func hiddenBoard(t *testing.T) (Model, []*store.Task) {
	t.Helper()
	m := realModel(t, "a", "b", "c")
	cards := m.tasksIn(m.columns()[0].ID)
	for _, c := range cards {
		m.setMarked(c.ID, true)
	}
	m.filter = fmt.Sprintf("#%d", cards[0].Number)
	m.selected[m.columns()[0].ID] = cards[0].ID
	return m, cards
}

func TestDeletingLeavesOutMarkedCardsTheFilterHides(t *testing.T) {
	m, cards := hiddenBoard(t)
	m, _ = boardPress(t, m, "x")
	if !strings.Contains(m.confirmText, "Delete #") || !strings.Contains(m.confirmText, "2 cards selected that are hidden stay") {
		t.Fatalf("text = %q", m.confirmText)
	}
	m, _ = update(m, key("y"))
	if m.busy[cards[0].ID].label != "deleting" || len(m.busy) != 1 {
		t.Errorf("busy = %+v, want only the card the filter shows", m.busy)
	}
}

func TestArchivingAndHidingLeaveOutMarkedCardsTheFilterHides(t *testing.T) {
	for _, k := range []string{"A", "b"} {
		m, cards := hiddenBoard(t)
		m, _ = boardPress(t, m, k)
		if _, busy := m.busy[cards[0].ID]; !busy || len(m.busy) != 1 {
			t.Errorf("%s: busy = %+v, want only the card the filter shows", k, m.busy)
		}
	}
}

func TestDestructiveKeysSayWhenEveryMarkedCardIsHidden(t *testing.T) {
	for _, k := range []string{"x", "A", "b"} {
		m, cards := hiddenBoard(t)
		m.setMarked(cards[0].ID, false)
		m, started := boardPress(t, m, k)
		if started || m.mode != modeBoard || len(m.busy) != 0 || !strings.Contains(m.flash, "are hidden") {
			t.Errorf("%s: mode %v, busy %+v, flash %q", k, m.mode, m.busy, m.flash)
		}
	}
}

func TestSuspendingCountsCardsWithoutARunningAgentSeparately(t *testing.T) {
	m, cards := markedBoard(t)
	cards[0].Sessions = map[string]*store.Session{store.MainSession: {Status: store.StatusRunning}}
	m, cmd := update(m, key("S"))
	for _, msg := range runCmds(cmd) {
		m, _ = update(m, msg)
	}
	if want := "Suspended 1 card; 1 had no running agent"; m.flash != want {
		t.Errorf("flash = %q, want %q", m.flash, want)
	}
}

func TestABatchSummaryCountsCardsThatNeededNothingApart(t *testing.T) {
	b := &batch{verb: "Updated", pending: 4}
	b.settle(nil, "up to date")
	b.settle(nil, "up to date")
	b.settle(nil, "asked to merge")
	msg, _ := b.settle(nil, "")
	if want := "Updated 1 card; 1 asked to merge; 2 up to date"; msg != want {
		t.Errorf("summary = %q, want %q", msg, want)
	}
}

func TestADirtyArchiveConfirmDoesNotReplaceAnOpenPrompt(t *testing.T) {
	m, cards := markedBoard(t)
	m, _ = boardPress(t, m, "x")
	text := m.confirmText
	m, _ = update(m, actionDoneMsg{
		id: cards[2].ID, snap: m.snap, err: engine.ErrDirty,
		confirmText: "#3's worktree has uncommitted changes. Archive and delete the worktree anyway? (y/N)",
		confirm:     func() tea.Cmd { t.Error("the archive prompt ran"); return nil },
	})
	if m.mode != modeConfirm || m.confirmText != text {
		t.Errorf("mode %v, text %q, want the delete prompt kept", m.mode, m.confirmText)
	}
	if !strings.Contains(m.flash, "uncommitted changes") {
		t.Errorf("flash = %q, want the dirty error", m.flash)
	}
}

func TestDestructiveKeysLeaveOutMarkedCardsInAHiddenLane(t *testing.T) {
	for _, hide := range []string{"R", "X"} {
		for _, k := range []string{"x", "A", "b"} {
			m := laneModel(t)
			m.setMarked("main", true)
			m.setMarked("rev", true)
			m, _ = update(m, key(hide))
			shown, offscreen := "main", "rev"
			if hide == "X" {
				shown, offscreen = "rev", "main"
			}
			if got := m.current(); got == nil || got.ID != shown {
				t.Fatalf("%s: cursor on %v, want %s", hide, got, shown)
			}
			m, _ = boardPress(t, m, k)
			if k == "x" {
				if !strings.Contains(m.confirmText, "Delete #") || !strings.Contains(m.confirmText, "1 card selected that are hidden stay") {
					t.Fatalf("%s x: text %q", hide, m.confirmText)
				}
				m, _ = update(m, key("y"))
			}
			if _, busy := m.busy[offscreen]; busy || len(m.busy) != 1 {
				t.Errorf("%s %s: busy = %+v, want only %s", hide, k, m.busy, shown)
			}
		}
	}
}

func TestDestructiveKeysSayWhenTheMarkedCardsAreInAHiddenLane(t *testing.T) {
	m := laneModel(t)
	m.setMarked("rev", true)
	m, _ = update(m, key("R"))
	m, _ = boardPress(t, m, "x")
	if m.mode != modeBoard || len(m.busy) != 0 || !strings.Contains(m.flash, "are hidden") {
		t.Errorf("mode %v, busy %+v, flash %q", m.mode, m.busy, m.flash)
	}
}

func TestStartingCountsAgentsThatAlreadyRunApart(t *testing.T) {
	m, cards := markedBoard(t)
	b := &batch{verb: "Started", pending: 2}
	start := func(string) error { return nil }
	for i, c := range cards[:2] {
		msg := startCard(m.eng, start, m.busy, c, i == 0, b)().(actionDoneMsg)
		m, _ = update(m, msg)
	}
	if want := "Started 1 card; 1 already running"; m.flash != want {
		t.Errorf("flash = %q, want %q", m.flash, want)
	}
}
