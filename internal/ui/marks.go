package ui

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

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

// toggleMarks marks cards, or unmarks them when all are marked already.
func (m *Model) toggleMarks(cards []*store.Task) {
	all := !slices.ContainsFunc(cards, func(t *store.Task) bool { return !m.marked[t.ID] })
	m.editMarks(func(set map[string]bool) {
		for _, t := range cards {
			if all {
				delete(set, t.ID)
			} else {
				set[t.ID] = true
			}
		}
	})
}

// markRange marks the block of cards shown between prev in column fromCol and
// id in column toCol: every column of their lane from one to the other, in the
// rows on screen from prev's to id's. l is the layout the click was made on,
// since only the cursor's column scrolls. It marks just id when prev is not
// shown in fromCol or sits in another lane.
func (m *Model) markRange(l layout, fromCol int, prev *store.Task, toCol int, id string) {
	var lane []int
	for _, row := range m.lanes() {
		if slices.Contains(row, toCol) {
			lane = row
		}
	}
	from := -1
	if prev != nil && slices.Contains(lane, fromCol) {
		from = slices.IndexFunc(m.tasksForColumn(fromCol), func(t *store.Task) bool { return t.ID == prev.ID })
	}
	to := slices.IndexFunc(m.tasksForColumn(toCol), func(t *store.Task) bool { return t.ID == id })
	if from < 0 || to < 0 {
		m.setMarked(id, true)
		return
	}
	from, to = from-l.firstShown(fromCol), to-l.firstShown(toCol)
	top, bottom := min(from, to), max(from, to)
	m.editMarks(func(set map[string]bool) {
		for _, col := range lane {
			if col < min(fromCol, toCol) || col > max(fromCol, toCol) {
				continue
			}
			cards := m.tasksForColumn(col)
			first := l.firstShown(col)
			for _, t := range cards[min(top+first, len(cards)):min(bottom+first+1, len(cards))] {
				set[t.ID] = true
			}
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

// actOn are the cards a command acts on: the marked ones, else t. A quick task
// is never marked, so it acts alone.
func (m Model) actOn(t *store.Task) []*store.Task {
	if t != nil && t.Quick {
		return []*store.Task{t}
	}
	if cards := m.markedTasks(); len(cards) > 0 {
		return cards
	}
	if t == nil {
		return nil
	}
	return []*store.Task{t}
}

// shownTargets is actOn for the commands that destroy or hide cards: it leaves
// out marked cards a filter, fold or hidden lane keeps off the screen, and says
// how many it left out. When
// every marked card is hidden it flashes that and returns none.
func (m *Model) shownTargets(t *store.Task) ([]*store.Task, int) {
	all := m.actOn(t)
	if len(m.marked) == 0 || (t != nil && t.Quick) {
		return all, 0
	}
	shown := map[string]bool{}
	for i := range m.columns() {
		if !m.visibleColumn(i) {
			continue
		}
		for _, c := range m.tasksForColumn(i) {
			shown[c.ID] = true
		}
	}
	cards := slices.DeleteFunc(slices.Clone(all), func(c *store.Task) bool { return !shown[c.ID] })
	hidden := len(all) - len(cards)
	if len(cards) == 0 && hidden > 0 {
		m.setFlash(fmt.Sprintf("The %s selected are hidden; esc clears the selection", countCards(hidden)))
	}
	return cards, hidden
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

// batch tallies one command run on several cards so the board reports it
// once, when the last card is settled. verb opens the summary ("Moved", "Sent
// to") and target, when set, closes it as " to target".
type batch struct {
	verb      string
	target    string
	pending   int
	done      int
	skipped   int
	cancelled int
	aside     map[string]int
	errs      []string
}

var errCancelled = errors.New("cancelled")

// settle records one card's outcome: done when err is nil, else failed. A card
// that succeeded without doing the verb counts under aside ("up to date"). A
// card that turned busy meanwhile counts as skipped, one whose review level
// prompt was dismissed as cancelled. It returns the summary to flash once no
// card is pending.
func (b *batch) settle(err error, aside string) (string, bool) {
	b.pending--
	switch {
	case err == nil && aside != "":
		if b.aside == nil {
			b.aside = map[string]int{}
		}
		b.aside[aside]++
	case err == nil:
		b.done++
	case errors.Is(err, errBusy):
		b.skipped++
	case errors.Is(err, errCancelled):
		b.cancelled++
	default:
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

func (b *batch) summary() string {
	msg := b.verb + " " + countCards(b.done)
	if b.target != "" {
		msg += " to " + b.target
	}
	for _, label := range slices.Sorted(maps.Keys(b.aside)) {
		msg += fmt.Sprintf("; %d %s", b.aside[label], label)
	}
	if n := len(b.errs); n > 0 {
		msg += fmt.Sprintf("; %d failed: %s", n, b.errs[0])
		if n > 1 {
			others := make([]string, 0, n-1)
			for _, e := range b.errs[1:] {
				number, _, _ := strings.Cut(e, ":")
				others = append(others, number)
			}
			msg += " (also " + strings.Join(others, ", ") + ")"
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

// levelAsk is a card waiting for its review level before its agent starts.
type levelAsk struct {
	id     string
	number int
	start  func() tea.Cmd
	batch  *batch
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
func (m *Model) moveEach(moves []cardMove) tea.Cmd {
	moves = slices.DeleteFunc(moves, func(mv cardMove) bool { return m.columnOf(mv.task) == mv.target.ID })
	if len(moves) == 0 {
		return nil
	}
	name := moves[0].target.Name
	jobs := make([]cardJob, 0, len(moves))
	eng, busy := m.eng, m.busy
	for _, mv := range moves {
		if mv.target.Name != name {
			name = ""
		}
		id, number, target := mv.task.ID, mv.task.Number, mv.target
		jobs = append(jobs, cardJob{task: mv.task, level: target.IsAgent(), run: func(b *batch) tea.Cmd {
			return moveTo(eng, busy, id, number, target, b)
		}})
	}
	return m.runJobs("Moved", name, jobs)
}

// cardJob is one card's share of a command that acts on several cards. level
// is set when starting the card's agent may first ask for a review level.
type cardJob struct {
	task  *store.Task
	level bool
	run   func(b *batch) tea.Cmd
}

// cardRun does a command's work on card t, as one of the cards of batch b or,
// when b is nil, alone. It must return a Cmd that yields exactly one
// actionDoneMsg carrying b. It gets the engine and busy map to capture, as a
// job can outlive the Model it was made from.
type cardRun func(eng *engine.Engine, busy map[string]op, t *store.Task, b *batch) tea.Cmd

// runJobs runs each job. One card runs on its own and reports as usual; several
// share one summary flash, skip busy cards and ask for review levels one at a
// time. A job can run after the Model has moved on (from the level picker), so
// it must capture the engine and busy map, not the Model.
func (m *Model) runJobs(verb, target string, jobs []cardJob) tea.Cmd {
	switch len(jobs) {
	case 0:
		return nil
	case 1:
		job := jobs[0]
		run := func() tea.Cmd { return job.run(nil) }
		if job.level && m.askReviewLevel(job.task, run, nil) {
			return nil
		}
		return run()
	}
	b := &batch{verb: verb, target: target}
	var cmds []tea.Cmd
	for _, job := range jobs {
		if _, working := m.busy[job.task.ID]; working {
			b.skipped++
			continue
		}
		b.pending++
		run := func() tea.Cmd { return job.run(b) }
		if job.level && engine.UnleveledReview(job.task) {
			m.levelQueue = append(m.levelQueue, levelAsk{id: job.task.ID, number: job.task.Number, start: run, batch: b})
			continue
		}
		cmds = append(cmds, run())
	}
	if b.pending == 0 {
		m.setFlash(b.summary())
		return nil
	}
	cmds = append(cmds, m.nextLevel())
	return tea.Batch(cmds...)
}

// runEach runs run on each card as one command named by verb. level, if set,
// says which cards may ask for a review level before their agent starts.
func (m *Model) runEach(verb string, cards []*store.Task, level func(*store.Task) bool, run cardRun) tea.Cmd {
	eng, busy := m.eng, m.busy
	jobs := make([]cardJob, 0, len(cards))
	for _, t := range cards {
		jobs = append(jobs, cardJob{task: t, level: level != nil && level(t), run: func(b *batch) tea.Cmd { return run(eng, busy, t, b) }})
	}
	return m.runJobs(verb, "", jobs)
}

// toggleEach sets a flag on the cards, or clears it when every card has it, and
// leaves cards already in that state alone. setVerb and clearVerb open the
// summary.
func (m *Model) toggleEach(setVerb, clearVerb string, cards []*store.Task, has func(*store.Task) bool, run func(eng *engine.Engine, busy map[string]op, t *store.Task, set bool, b *batch) tea.Cmd) tea.Cmd {
	set := slices.ContainsFunc(cards, func(t *store.Task) bool { return !has(t) })
	cards = slices.DeleteFunc(slices.Clone(cards), func(t *store.Task) bool { return has(t) == set })
	verb := clearVerb
	if set {
		verb = setVerb
	}
	return m.runEach(verb, cards, nil, func(eng *engine.Engine, busy map[string]op, t *store.Task, b *batch) tea.Cmd {
		return run(eng, busy, t, set, b)
	})
}

// byAgent drops the cards that share an agent with an earlier one, so that
// agent is acted on once.
func (m Model) byAgent(cards []*store.Task) []*store.Task {
	seen := map[string]bool{}
	return slices.DeleteFunc(slices.Clone(cards), func(t *store.Task) bool {
		owner := store.Owner(m.snap.Tasks, t).ID
		dup := seen[owner]
		seen[owner] = true
		return dup
	})
}

// runningAgents are the cards whose agent runs or waits for a slot, one per
// agent: the ones suspending does something to.
func (m Model) runningAgents(cards []*store.Task) []*store.Task {
	return m.byAgent(slices.DeleteFunc(slices.Clone(cards), func(t *store.Task) bool {
		for _, s := range store.Owner(m.snap.Tasks, t).Sessions {
			if s.Status == store.StatusRunning || s.Status == store.StatusQueued {
				return false
			}
		}
		return true
	}))
}

// sendTargets are the cards with a running or suspended agent that a message
// goes to: the marked cards, else t. Cards sharing an agent count once.
func (m Model) sendTargets(t *store.Task) []*store.Task {
	return m.byAgent(slices.DeleteFunc(slices.Clone(m.actOn(t)), func(c *store.Task) bool {
		return !m.hasLiveSession(c.ID) && !m.resumable(c)
	}))
}

// resumable is whether t's agent is suspended outside Done, where only r
// resumes it.
func (m Model) resumable(t *store.Task) bool {
	owner := store.Owner(m.snap.Tasks, t)
	s := owner.Sessions[store.MainSession]
	col, _, _ := m.snap.Board.Column(store.Driver(m.snap.Tasks, owner).ColumnID)
	return s != nil && s.Status == store.StatusSuspended && !col.IsDone()
}

// sendsElsewhere is whether a message from t's card goes to anything but t's
// own agent, so the prompt must say where.
func (m Model) sendsElsewhere(t *store.Task) bool {
	if t == nil {
		return false
	}
	cards := m.actOn(t)
	return len(cards) != 1 || cards[0].ID != t.ID
}

// deleteText is the confirm prompt for deleting cards: what is stopped,
// removed and kept. hidden counts the marked cards a filter or fold hides,
// which stay.
func (m Model) deleteText(cards []*store.Task, hidden int) string {
	var text string
	if len(cards) == 1 {
		t := cards[0]
		what := fmt.Sprintf("#%d %q", t.Number, taskTitle(t))
		switch {
		case len(store.Members(m.snap.Tasks, store.Owner(m.snap.Tasks, t))) > 1:
			text = fmt.Sprintf("Delete %s? Only this card goes; its agent keeps working for the other cards.", what)
		case t.Quick && m.snap.Board.QuickDir() == config.QuickRoot:
			text = fmt.Sprintf("Delete quick task %s? Its agent is stopped; the main checkout is left as it is.", what)
		case t.Quick:
			text = fmt.Sprintf("Delete quick task %s? Its agent is stopped and its worktree removed with any uncommitted changes; the branch is kept.", what)
		default:
			text = fmt.Sprintf("Delete %s? Its agent is stopped and worktree removed; the branch is kept.", what)
		}
	} else {
		text = fmt.Sprintf("Delete %s? Their agents are stopped and worktrees removed; the branches are kept.", countCards(len(cards)))
		picked := map[string]bool{}
		for _, t := range cards {
			picked[t.ID] = true
		}
		shared := slices.ContainsFunc(cards, func(t *store.Task) bool {
			members := store.Members(m.snap.Tasks, store.Owner(m.snap.Tasks, t))
			return slices.ContainsFunc(members, func(member *store.Task) bool { return !picked[member.ID] })
		})
		if shared {
			text += " An agent shared with other cards keeps working for them."
		}
	}
	if hidden > 0 {
		text += fmt.Sprintf(" The %s selected that are hidden stay.", countCards(hidden))
	}
	return text + " (y/N)"
}

// nextLevel opens the level picker for the next queued card that needs one, and
// starts the queued cards before it that no longer do.
func (m *Model) nextLevel() tea.Cmd {
	var cmds []tea.Cmd
	for len(m.levelQueue) > 0 {
		a := m.levelQueue[0]
		m.levelQueue = m.levelQueue[1:]
		if t := m.task(a.id); t != nil && m.askReviewLevel(t, a.start, a.batch) {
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
	cancel := func(b *batch) {
		if b != nil {
			m.flashIfDone(b.settle(errCancelled, ""))
		}
	}
	cancel(m.level.batch)
	m.level.batch = nil
	for _, a := range asks {
		cancel(a.batch)
	}
}
