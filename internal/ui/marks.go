package ui

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/store"
)

// editMarks applies edit to a copy of the marks, so a Model that still holds
// the old set keeps it.
func (m *Model) editMarks(edit func(set map[string]bool)) {
	next := maps.Clone(m.marked)
	if next == nil {
		next = map[string]bool{}
	}
	edit(next)
	m.marked = next
}

func (m *Model) setMarked(id string, on bool) {
	m.editMarks(func(set map[string]bool) {
		if on {
			set[id] = true
		} else {
			delete(set, id)
		}
	})
}

func (m *Model) clearMarks() { m.marked = nil }

func (m *Model) toggleMark(id string) { m.setMarked(id, !m.marked[id]) }

// markRange marks the cards shown in column col from prev to id, or just id
// when prev is not in that column.
func (m *Model) markRange(col int, prev *store.Task, id string) {
	cards := m.tasksForColumn(col)
	from := -1
	if prev != nil {
		from = slices.IndexFunc(cards, func(t *store.Task) bool { return t.ID == prev.ID })
	}
	to := slices.IndexFunc(cards, func(t *store.Task) bool { return t.ID == id })
	if from < 0 || to < 0 {
		m.setMarked(id, true)
		return
	}
	m.editMarks(func(set map[string]bool) {
		for _, t := range cards[min(from, to) : max(from, to)+1] {
			set[t.ID] = true
		}
	})
}

// markedTasks are the marked cards in board order: by column, then as the
// column shows them. Marked cards a fold or filter hides come last.
func (m Model) markedTasks() []*store.Task {
	if len(m.marked) == 0 {
		return nil
	}
	var out []*store.Task
	seen := map[string]bool{}
	for i := range m.columns() {
		for _, t := range m.tasksForColumn(i) {
			if m.marked[t.ID] {
				out = append(out, t)
				seen[t.ID] = true
			}
		}
	}
	for _, t := range m.snap.Tasks {
		if m.marked[t.ID] && !seen[t.ID] {
			out = append(out, t)
		}
	}
	return out
}

// pruneMarks forgets marked cards that are gone, quick, or hidden off the board.
func (m *Model) pruneMarks() {
	if len(m.marked) == 0 {
		return
	}
	keep := map[string]bool{}
	for _, t := range m.snap.Tasks {
		if m.marked[t.ID] && !t.Quick && !m.offBoard(t, m.hidesArchived(m.columnOf(t))) {
			keep[t.ID] = true
		}
	}
	if len(keep) != len(m.marked) {
		m.marked = keep
	}
}

// actOn are the cards a command acts on: the marked ones, else t.
func (m Model) actOn(t *store.Task) []*store.Task {
	if cards := m.markedTasks(); len(cards) > 0 {
		return cards
	}
	if t == nil {
		return nil
	}
	return []*store.Task{t}
}

// carried are the cards a drag that started on card id carries, in no
// particular order: every marked card when id is marked, else id alone.
func (m Model) carried(id string) []*store.Task {
	if !m.marked[id] {
		if t := m.task(id); t != nil {
			return []*store.Task{t}
		}
		return nil
	}
	var out []*store.Task
	for marked := range m.marked {
		if t := m.task(marked); t != nil {
			out = append(out, t)
		}
	}
	return out
}

// dragTasksFor is carried in board order.
func (m Model) dragTasksFor(id string) []*store.Task {
	if m.marked[id] {
		return m.markedTasks()
	}
	return m.carried(id)
}

// anyOutside is whether some card is not in column colID.
func (m Model) anyOutside(cards []*store.Task, colID string) bool {
	return slices.ContainsFunc(cards, func(t *store.Task) bool { return m.columnOf(t) != colID })
}

// stepMark applies shift+up/down as the cursor moves from cur to next: it marks
// both, or unmarks cur only when both are already marked (moving back over the
// marks).
func (m *Model) stepMark(cur, next *store.Task) {
	m.editMarks(func(set map[string]bool) {
		if set[cur.ID] && set[next.ID] {
			delete(set, cur.ID)
			return
		}
		set[cur.ID], set[next.ID] = true, true
	})
}

func (m *Model) flashIfDone(summary string, done bool) {
	if done {
		m.setFlash(summary)
	}
}

type cardMove struct {
	task   *store.Task
	target config.Column
}

// batchMove tallies a move of several cards so the board reports it once, when
// the last card is settled.
type batchMove struct {
	target    string
	pending   int
	moved     int
	skipped   int
	cancelled int
	errs      []string
}

var errCancelled = errors.New("cancelled")

// settle records one card's outcome: moved when err is nil, else failed. A
// card that turned busy meanwhile counts as skipped, one whose review level
// prompt was dismissed as cancelled. It returns the summary to flash once no
// card is pending.
func (b *batchMove) settle(err error) (string, bool) {
	b.pending--
	switch {
	case err == nil:
		b.moved++
	case errors.Is(err, errBusy):
		b.skipped++
	case errors.Is(err, errCancelled):
		b.cancelled++
	case err != nil:
		b.errs = append(b.errs, err.Error())
	}
	if b.pending > 0 {
		return "", false
	}
	return b.summary(), true
}

func countCards(n int) string {
	if n == 1 {
		return "1 card"
	}
	return fmt.Sprintf("%d cards", n)
}

func (b *batchMove) summary() string {
	msg := "Moved " + countCards(b.moved)
	if b.target != "" {
		msg += " to " + b.target
	}
	if n := len(b.errs); n > 0 {
		msg += fmt.Sprintf("; %d failed: %s", n, b.errs[0])
		if n > 1 {
			msg += fmt.Sprintf(" (+%d more)", n-1)
		}
	}
	if b.skipped > 0 {
		msg += fmt.Sprintf("; %d busy, skipped", b.skipped)
	}
	if b.cancelled > 0 {
		msg += fmt.Sprintf("; %d cancelled", b.cancelled)
	}
	return msg
}

// levelAsk is a card waiting for its review level before it moves.
type levelAsk struct {
	id     string
	number int
	start  func() tea.Cmd
	batch  *batchMove
}

// moveCards moves each card in tasks to target, skipping those already there.
func (m *Model) moveCards(tasks []*store.Task, target config.Column) tea.Cmd {
	moves := make([]cardMove, 0, len(tasks))
	for _, t := range tasks {
		moves = append(moves, cardMove{t, target})
	}
	return m.moveEach(moves)
}

// moveEach moves each card to its own target, dropping those already there.
// One card goes through moveCmd; several share one summary flash, skip busy
// cards and ask for review levels one at a time.
func (m *Model) moveEach(moves []cardMove) tea.Cmd {
	moves = slices.DeleteFunc(moves, func(mv cardMove) bool { return m.columnOf(mv.task) == mv.target.ID })
	switch len(moves) {
	case 0:
		return nil
	case 1:
		return m.moveCmd(moves[0].task, moves[0].target)
	}
	b := &batchMove{target: moves[0].target.Name}
	var cmds []tea.Cmd
	for _, mv := range moves {
		if mv.target.Name != b.target {
			b.target = ""
		}
		if _, working := m.busy[mv.task.ID]; working {
			b.skipped++
			continue
		}
		b.pending++
		id, number, target, eng, busy := mv.task.ID, mv.task.Number, mv.target, m.eng, m.busy
		start := func() tea.Cmd { return moveInBatch(eng, busy, id, number, target, b) }
		if target.IsAgent() && engine.UnleveledReview(mv.task) {
			m.levelQueue = append(m.levelQueue, levelAsk{id, number, start, b})
			continue
		}
		cmds = append(cmds, start())
	}
	if b.pending == 0 {
		m.setFlash(b.summary())
		return nil
	}
	cmds = append(cmds, m.nextLevel())
	return tea.Batch(cmds...)
}

// nextLevel opens the level picker for the next queued card that needs one, and
// starts the queued cards before it that no longer do.
func (m *Model) nextLevel() tea.Cmd {
	var cmds []tea.Cmd
	for len(m.levelQueue) > 0 {
		a := m.levelQueue[0]
		m.levelQueue = m.levelQueue[1:]
		if t := m.task(a.id); t != nil && m.askReviewLevel(t, a.start) {
			m.level.batch = a.batch
			break
		}
		cmds = append(cmds, a.start())
	}
	return tea.Batch(cmds...)
}

// cancelLevels gives up on the card being asked about and every queued one.
func (m *Model) cancelLevels() {
	asks := m.levelQueue
	m.levelQueue = nil
	cancel := func(b *batchMove) {
		if b != nil {
			m.flashIfDone(b.settle(errCancelled))
		}
	}
	cancel(m.level.batch)
	m.level.batch = nil
	for _, a := range asks {
		cancel(a.batch)
	}
}
