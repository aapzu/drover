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

// markedBoard is a board of three cards in the first column with the first
// two marked, and all three cards.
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
		{"u", "updating from base", "Updated from base:"},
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

	if text := m.deleteText([]*store.Task{cards[0], cards[1]}); !strings.Contains(text, "shared with other cards") {
		t.Errorf("text = %q, want the shared agent warning", text)
	}
	if text := m.deleteText([]*store.Task{cards[0], cards[1], other}); strings.Contains(text, "shared") {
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

func TestSendingNeedsOneRunningAgentAmongTheMarkedCards(t *testing.T) {
	m, _ := markedBoard(t)
	m, _ = boardPress(t, m, "s")
	if m.mode != modeBoard || m.flash != "No running agent for these cards" {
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
	want := "Archived 0 cards; 2 failed: #1: worktree has uncommitted changes; archive it alone to force (+1 more)"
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
	if text := m.deleteText([]*store.Task{card}); !strings.HasPrefix(text, "Delete quick task #") {
		t.Errorf("quick task: %q", text)
	}
	cards[1].GroupID = card.ID
	if text := m.deleteText([]*store.Task{card}); !strings.Contains(text, "Only this card goes") {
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
