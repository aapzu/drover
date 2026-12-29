// Package ui is the Bubble Tea board: columns of task cards, a live preview
// of the selected agent, and keys to move cards and talk to agents.
package ui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"

	"github.com/aapzu/drover/internal/assistant"
	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/gitx"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/store"
	"github.com/aapzu/drover/internal/tmux"
)

type mode int

const (
	modeBoard mode = iota
	modeForm
	modeSend
	modeRename
	modeMove
	modeConfirm
	modeDetail
	modeUsage
	modeChangelog
	modeHelp
	modeImport
	modeLive
	modeFilter
	modePalette
	modeAssistant
	modeConfig
	modeColumns
	modeSchedules
	modeReviewLevel
	modeQuick
	modeNewModel
	modeLabels
	modeLabelSettings
)

type tickMsg time.Time
type previewMsg struct {
	taskID, content string
	history         int
	mouse           bool
	cursor          tmux.Cursor
	complete        bool
	at              time.Time
}
type noticeMsg string

// titleSuggestedMsg carries a title for the rename prompt of card id, which
// opened showing original.
type titleSuggestedMsg struct{ id, original, title string }
type snapMsg engine.Snapshot
type actionDoneMsg struct {
	id          string
	at          time.Time
	err         error
	done        string
	aside       string
	snap        engine.Snapshot
	confirmText string
	confirm     func() tea.Cmd
	// confirmExact accepts only a lowercase y, so a held Y can't answer it.
	confirmExact bool
	attach       bool
	batch        *batch
}
type attachDoneMsg struct {
	id       string
	agent    bool
	paneGone bool
	err      error
}
type takeOverDoneMsg struct {
	taskID string
	err    error
	snap   engine.Snapshot
}
type externalAttachMsg struct {
	cmd         *exec.Cmd
	id          string
	number, pid int
}
type suspendAllMsg struct{}

type sessionStartedMsg struct {
	task   *store.Task
	err    error
	snap   engine.Snapshot
	review bool
	quick  bool
}

type Model struct {
	eng       *engine.Engine
	snap      engine.Snapshot
	focused   string
	attached  string
	branch    string
	snapBusy  bool
	snapAsked time.Time

	startingReview bool
	startingQuick  bool

	quickSel  string
	liveQuick bool

	// busy holds the actions the board started and is waiting on, one per
	// card, unlike snap.Busy, which holds the engine's own steps. The map is
	// shared by every copy of the Model and only written in Update.
	busy map[string]op

	width, height int
	mode          mode
	frame         int
	memo          *frameMemo
	cards         *boardCache

	col         int
	selected    map[string]string // column id -> selected task id
	marked      map[string]bool   // cards picked to act on together; replaced, never mutated, since Model is copied by value
	levelQueue  []levelAsk
	previewFor  string
	previewTxt  string
	previewAt   time.Time
	follow      string
	followUntil time.Time

	boardFirstCol string
	boardFirst    int

	// previewScroll is how many lines above the bottom the preview shows.
	previewScroll              int
	previewHistory             int
	previewMouse               bool
	previewCursor              tmux.Cursor
	previewLines               int
	previewComplete            bool
	previewBusy, previewWanted bool
	previewSame                bool
	previewSent                <-chan struct{}
	sel                        selection
	selClick                   selClick

	prefs   prefs
	drag    dragState
	frag    mouseFrag
	keys    *keySender
	liveGen int

	flash   string
	flashAt time.Time

	version, updateTag string
	changelog          string
	installedTag       string
	updating           bool

	// form
	editingID   string
	titleInput  textinput.Model
	promptInput textarea.Model
	formFocus   int

	sendInput   textinput.Model
	renameInput textinput.Model
	newCard     newCard
	labelInput  textinput.Model
	labelCur    string
	filter      string
	filterInput textinput.Model

	paletteInput textinput.Model
	paletteSel   int

	configSel     int
	configEditing bool
	configLayer   config.Layer
	configInput   textinput.Model
	configBox     textarea.Model
	configTarget  string
	configSrc     []string

	configFilterInput textinput.Model

	labelSet labelSettings

	columnSel     int
	columnOpen    bool
	columnID      string
	columnOptSel  int
	columnEditing bool
	columnsFrom   mode
	columnSrc     []string

	// modalTask is the task the move picker or send prompt was opened for.
	modalTask string
	moveSel   int

	confirmText   string
	confirmAction func(m *Model) tea.Cmd
	confirmExact  bool
	// confirmShown is when a prompt that opened on its own, from a command's
	// result, appeared. Keys within confirmGrace of it are ignored, so a key
	// meant for the board, like y, can't answer it.
	confirmShown time.Time
	askedTrust   map[string]bool

	level reviewLevelState

	suspendAll bool
	restart    bool

	detail viewport.Model

	scheduleSel, scheduleWindow int

	assist assistantPane

	imp importState
}

func New(eng *engine.Engine) Model {
	ti := textinput.New()
	ti.Placeholder = "Short title"
	ti.CharLimit = 200
	ta := textarea.New()
	ta.Placeholder = "What should the agent do? (optional)"
	ta.ShowLineNumbers = false
	ta.SetHeight(8)
	si := textinput.New()
	si.Placeholder = "Message for the agent"
	si.Prompt = ""
	ri := textinput.New()
	ri.Placeholder = "Short title"
	ri.CharLimit = 200
	ri.Prompt = ""
	fi := textinput.New()
	fi.Placeholder = "Words to match"
	fi.Prompt = ""
	m := Model{
		eng:         eng,
		snap:        eng.Snapshot(),
		branch:      gitx.CurrentBranch(eng.Root),
		selected:    map[string]string{},
		busy:        map[string]op{},
		prefs:       loadPrefs(eng.Root),
		keys:        newKeySender(),
		titleInput:  ti,
		promptInput: ta,
		sendInput:   si,
		renameInput: ri,
		newCard:     newNewCard(),
		labelInput:  newLabelInput(),
		filterInput: fi,
		detail:      viewport.New(80, 20),
		imp:         newImportState(),

		paletteInput: newPaletteInput(),
		configInput:  textinput.New(),

		configFilterInput: textinput.New(),
		configBox:         newConfigBox(),
	}
	m.configFilterInput.Placeholder = "Words to match"
	if !m.snap.BoardFound {
		m.setFlash("No board configured, using the default (press W to write it to the project config)")
	}
	m.offerRestore(eng.Lost())
	return m
}

// offerRestore asks to resume the agents that were running when the board
// last closed and whose terminals are gone, as after a restart.
func (m *Model) offerRestore(lost []engine.LostAgent) {
	var cards []*store.Task
	midTurn := map[string]bool{}
	for _, l := range lost {
		t := m.task(l.ID)
		if t == nil || t.Archived {
			continue
		}
		cards = append(cards, t)
		if l.MidTurn {
			midTurn[t.ID] = true
		}
	}
	what, them := fmt.Sprintf("%d agents", len(cards)), "them"
	switch len(cards) {
	case 0:
		return
	case 1:
		what, them = "1 agent", "it"
	}
	text := fmt.Sprintf("%s stopped while the board was closed (restart or crash). Restore %s?", what, them)
	switch n := len(midTurn); {
	case n == 1 && len(cards) == 1:
		text += " It was mid-turn, so it gets a message telling it to continue its work."
	case n == 1:
		text += " 1 was mid-turn, so it gets a message telling it to continue its work."
	case n > 1:
		text += fmt.Sprintf(" %d were mid-turn, so they get a message telling them to continue their work.", n)
	}
	m.mode = modeConfirm
	m.confirmText = text + " (y/N)"
	m.confirmAction = func(m *Model) tea.Cmd {
		return m.runEach("Restored", m.byAgent(cards), nil, func(eng *engine.Engine, busy map[string]op, c *store.Task, b *batch) tea.Cmd {
			restore := func(id string) error { return eng.Restore(id, midTurn[id]) }
			return startCard(eng, restore, busy, c, false, b)
		})
	}
}

func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{tick(), m.waitNotice(), enableExtendedKeys, m.checkUpdateCmd()}
	if !m.prefs.NoMouse {
		cmds = append(cmds, tea.EnableMouseCellMotion)
	}
	return tea.Batch(cmds...)
}

func (m *Model) savePrefs() {
	if err := m.prefs.save(m.eng.Root); err != nil {
		m.setFlash("Could not save layout: " + err.Error())
	}
}

func tick() tea.Cmd {
	return tea.Tick(300*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) waitNotice() tea.Cmd {
	ch := m.eng.Notices()
	return func() tea.Msg { return noticeMsg(<-ch) }
}

func (m *Model) setFlash(s string) {
	m.flash = s
	m.flashAt = time.Now()
}

func (m Model) columns() []config.Column { return m.snap.Board.Columns }

// hasReviewLane reports whether the board has columns in the review lane.
func (m Model) hasReviewLane() bool {
	return slices.ContainsFunc(m.columns(), config.Column.InReviewLane)
}

// laneCards counts the cards in the columns of the review lane, or of the main
// lane when review is false, not counting archived or hidden ones.
func (m Model) laneCards(review bool) int {
	n := 0
	for _, t := range m.snap.Tasks {
		if col, _, ok := m.snap.Board.Column(m.columnOf(t)); ok && col.InReviewLane() == review && !m.offBoard(t, m.hidesArchived(col.ID)) {
			n++
		}
	}
	return n
}

// mainLaneHidden reports whether only the review lane is drawn. A board with
// no review lane always draws its main columns.
func (m Model) mainLaneHidden() bool {
	return m.prefs.HideMainLane && m.hasReviewLane()
}

// reviewLaneShown reports whether the review lane is drawn: always while the
// main lane is hidden, else per the ReviewLane pref, and with none set, while
// the lane holds cards. It is also drawn while ctrl+n starts a review, so the
// new card shows even when the lane was hidden. A filter matching only the
// lane's cards shows it too, for as long as the filter is set.
func (m Model) reviewLaneShown() bool {
	if m.startingReview {
		return true
	}
	if m.mainLaneHidden() {
		return true
	}
	if shown := m.prefs.ReviewLane; shown != nil {
		return *shown && m.hasReviewLane() || m.filterMatchesOnlyReviewLane()
	}
	return m.laneCards(true) > 0 || m.filterMatchesOnlyReviewLane()
}

// lanes is the indexes of the columns on each row of the board: the main
// columns, then the review lane's, each while it is shown.
func (m Model) lanes() [][]int {
	var main, review []int
	for i, c := range m.columns() {
		switch {
		case !m.visibleColumn(i):
		case c.InReviewLane():
			review = append(review, i)
		default:
			main = append(main, i)
		}
	}
	var rows [][]int
	for _, row := range [][]int{main, review} {
		if len(row) > 0 {
			rows = append(rows, row)
		}
	}
	return rows
}

// visibleColumn reports whether the board draws column i.
func (m Model) visibleColumn(i int) bool {
	if m.columns()[i].InReviewLane() {
		return m.reviewLaneShown()
	}
	return !m.mainLaneHidden()
}

// stepColumn is the nearest column from i in direction dir (-1 or 1) that the
// board draws, or i when there is none.
func (m Model) stepColumn(i, dir int) int {
	for j := i + dir; j >= 0 && j < len(m.columns()); j += dir {
		if m.visibleColumn(j) {
			return j
		}
	}
	return i
}

// stepFocus is the nearest column from i in direction dir that the board draws
// and holds cards, or i when there is none.
func (m Model) stepFocus(i, dir int) int {
	for j := i; ; {
		next := m.stepColumn(j, dir)
		switch {
		case next == j:
			return i
		case len(m.tasksForColumn(next)) > 0:
			return next
		}
		j = next
	}
}

// shownColumn is col if the board draws it, else the nearest one before it, or
// after it when none before it is drawn.
func (m Model) shownColumn(col int) int {
	col = clamp(col, 0, len(m.columns())-1)
	if m.visibleColumn(col) {
		return col
	}
	if prev := m.stepColumn(col, -1); prev != col {
		return prev
	}
	return m.stepColumn(col, 1)
}

func (m Model) sortTasksIn(colID string, links map[string]stackLink) []*store.Task {
	var out []*store.Task
	hides := m.hidesArchived(colID)
	for _, t := range m.snap.Tasks {
		if m.columnOf(t) == colID && !m.offBoard(t, hides) {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		return m.updatedAt(out[i]).After(m.updatedAt(out[j]))
	})
	return orderStacks(out, links)
}

func pluralCards(n int) string {
	if n == 1 {
		return "the card"
	}
	return fmt.Sprintf("all %d cards", n)
}

// hidesArchived is whether a column hides its archived cards: only Done
// columns do, so a card is never lost if its column stops being Done.
func (m Model) hidesArchived(colID string) bool {
	col, _, _ := m.snap.Board.Column(colID)
	return col.IsDone() && !m.prefs.ShowArchived
}

// offBoard is whether the board hides a card: an archived one when its column
// hides archived cards, or a hidden one unless hidden cards are shown.
func (m Model) offBoard(t *store.Task, hidesArchived bool) bool {
	return t.Archived && hidesArchived || t.Hidden && !m.prefs.ShowHidden
}

// offBoardIn counts the cards the board hides in a column.
func (m Model) offBoardIn(colID string) int {
	hides := m.hidesArchived(colID)
	if !hides && m.prefs.ShowHidden {
		return 0
	}
	n := 0
	for _, t := range m.snap.Tasks {
		if m.columnOf(t) == colID && m.offBoard(t, hides) {
			n++
		}
	}
	return n
}

// op is an action running on a card. A move also sets column, so the card
// jumps there at once instead of waiting for the engine.
type op struct {
	label, column string
	number        int
	at            time.Time
	batch         *batch
}

// columnOf is the column the card is shown in: the one it is being moved to,
// else the one it is in.
func (m Model) columnOf(t *store.Task) string {
	if o := m.busy[t.ID]; o.column != "" {
		return o.column
	}
	return t.ColumnID
}

// updatedAt puts a card being moved at the top of its new column, where the
// engine puts it.
func (m Model) updatedAt(t *store.Task) time.Time {
	if o := m.busy[t.ID]; o.column != "" {
		return o.at
	}
	return t.UpdatedAt
}

func (m Model) tasksForColumn(i int) []*store.Task {
	tasks, _ := m.columnCards(i)
	return tasks
}

// columnCards is the cards shown in column i, and how many cards each one
// stands for beyond itself when the column is folded to one card per session.
// Orphans are tasks whose column no longer exists in the config; they are
// shown in the first column so they can be moved somewhere valid.
func (m Model) columnCards(i int) ([]*store.Task, map[string]int) {
	col := m.columns()[i]
	tasks := m.tasksIn(col.ID)
	if i == 0 {
		for _, t := range m.snap.Tasks {
			if _, _, ok := m.snap.Board.Column(m.columnOf(t)); !ok && !t.Quick {
				tasks = append(tasks, t)
			}
		}
	}
	if m.filter != "" {
		tasks = filterCards(tasks, m.filter)
	}
	if m.prefs.CollapsedColumns[col.ID] {
		return m.collapseGroups(tasks, m.selected[col.ID])
	}
	return tasks, nil
}

// collapseGroups keeps one card per session: the selected one, else a pinned
// one, else the owner, else the first in tasks. folded counts the cards
// dropped, by the kept card's ID.
func (m Model) collapseGroups(tasks []*store.Task, selectedID string) ([]*store.Task, map[string]int) {
	owners := make([]*store.Task, len(tasks))
	kept := map[string]*store.Task{}
	rank := func(t, owner *store.Task) (r int) {
		if t == owner {
			r++
		}
		if t.Pinned {
			r += 2
		}
		if t.ID == selectedID {
			r += 4
		}
		return r
	}
	for i, t := range tasks {
		owner := store.Owner(m.snap.Tasks, t)
		owners[i] = owner
		if k := kept[owner.ID]; k == nil || rank(t, owner) > rank(k, owner) {
			kept[owner.ID] = t
		}
	}
	var shown []*store.Task
	folded := map[string]int{}
	for i, t := range tasks {
		if k := kept[owners[i].ID]; k == t {
			shown = append(shown, t)
		} else {
			folded[k.ID]++
		}
	}
	return shown, folded
}

// filterCards is the cards that match the search, the one the / filter and the
// palette share.
func filterCards(tasks []*store.Task, search string) []*store.Task {
	return slices.DeleteFunc(slices.Clone(tasks), func(t *store.Task) bool { return !matches(t, search) })
}

// matches reports whether the card's number, title, branch, labels, issue or
// PR (link, author, state) contains every word of filter, ignoring case.
func matches(t *store.Task, filter string) bool {
	fields := append([]string{fmt.Sprintf("#%d", t.Number), t.Title, t.Branch, t.BaseBranch}, t.Labels...)
	if t.Issue != nil {
		fields = append(fields, t.Issue.Key, t.Issue.URL, t.Issue.State)
	}
	if t.PR != nil {
		fields = append(fields, fmt.Sprintf("#%d", t.PR.Number),
			t.PR.URL, t.PR.Title, t.PR.Branch, t.PR.State, t.PR.ReviewDecision)
		if t.PR.Author != "" {
			fields = append(fields, "@"+t.PR.Author)
		}
	}
	return containsAllWords(strings.Join(fields, " "), filter)
}

// containsAllWords reports whether text contains every word of words, ignoring case.
func containsAllWords(text, words string) bool {
	text = strings.ToLower(text)
	for _, word := range strings.Fields(strings.ToLower(words)) {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}

func (m Model) current() *store.Task {
	if m.mode == modeQuick || m.mode == modeLive && m.liveQuick {
		return m.quickCurrent()
	}
	return m.boardCurrent()
}

// boardCurrent is the card selected in the board's current column.
func (m Model) boardCurrent() *store.Task {
	if m.col >= len(m.columns()) {
		return nil
	}
	tasks := m.tasksForColumn(m.col)
	if len(tasks) == 0 {
		return nil
	}
	id := m.selected[m.columns()[m.col].ID]
	for _, t := range tasks {
		if t.ID == id {
			return t
		}
	}
	return tasks[0]
}

func (m Model) task(id string) *store.Task {
	for _, t := range m.snap.Tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (m Model) selectedIndex() int {
	cur := m.boardCurrent()
	for i, t := range m.tasksForColumn(m.col) {
		if cur != nil && t.ID == cur.ID {
			return i
		}
	}
	return 0
}

// revealColumn makes the board draw column i by showing its lane.
func (m *Model) revealColumn(i int) {
	if m.visibleColumn(i) {
		return
	}
	if m.columns()[i].InReviewLane() {
		shown := true
		m.prefs.ReviewLane = &shown
	} else {
		m.prefs.HideMainLane = false
	}
	m.savePrefs()
}

func (m *Model) selectTask(t *store.Task) {
	if t == nil {
		return
	}
	for i, c := range m.columns() {
		if c.ID == m.columnOf(t) {
			m.col = m.shownColumn(i)
			m.selected[c.ID] = t.ID
		}
	}
}

// keepNearby moves the selection, when its card left the current column, to
// the card that took its place: the one after the nearest card above it that
// is still shown, or the last card when none follows. A filter is left alone,
// so clearing it brings the selected card back.
func (m *Model) keepNearby(prev Model) {
	if m.snap.Board == nil || prev.snap.Board == nil || m.filter != prev.filter {
		return
	}
	cols := m.columns()
	if m.col >= len(cols) || prev.col >= len(prev.columns()) || prev.columns()[prev.col].ID != cols[m.col].ID {
		return
	}
	colID, sel := cols[m.col].ID, m.selected[cols[m.col].ID]
	if cur := m.boardCurrent(); cur == nil || cur.ID == sel {
		return
	}
	before := prev.tasksForColumn(prev.col)
	i := slices.IndexFunc(before, func(t *store.Task) bool { return t.ID == sel })
	if i < 0 {
		return
	}
	now := m.tasksForColumn(m.col)
	pos := map[string]int{}
	for j, t := range now {
		pos[t.ID] = j
	}
	next := 0
	for _, t := range slices.Backward(before[:i]) {
		if j, ok := pos[t.ID]; ok {
			next = j + 1
			break
		}
	}
	m.selected[colID] = now[min(next, len(now)-1)].ID
}

func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.cards = &boardCache{}
	next, cmd := m.dispatch(msg)
	nm := next.(Model)
	nm.keepBoardScroll()
	nm.cards = nil
	return nm, cmd
}

func (m Model) dispatch(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		return m.updateAndFollowSelection(msg)
	case tea.MouseMsg:
		if msg.Action != tea.MouseActionMotion {
			return m.updateAndFollowSelection(msg)
		}
	}
	return m.handleKeepingNearby(msg)
}

func (m Model) handleKeepingNearby(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.handle(msg)
	if nm, ok := next.(Model); ok {
		nm.keepNearby(m)
		return nm, cmd
	}
	return next, cmd
}

// keepBoardScroll remembers where the cursor's column is scrolled to, so the
// next layout starts from what is on screen now.
func (m *Model) keepBoardScroll() {
	if m.snap.Board == nil {
		return
	}
	if cols := m.columns(); m.col < len(cols) {
		m.boardFirstCol, m.boardFirst = cols[m.col].ID, m.layout().firstShown(m.col)
	}
}

// updateAndFollowSelection captures the agent of a card that a key or the
// mouse just selected now, instead of at the next tick, which could be most
// of a second away.
func (m Model) updateAndFollowSelection(msg tea.Msg) (tea.Model, tea.Cmd) {
	before := m.selectedID()
	next, cmd := m.handleKeepingNearby(msg)
	nm, ok := next.(Model)
	if !ok || nm.mode == modeLive || nm.prefs.HidePreview {
		return next, cmd
	}
	if after := nm.selectedID(); after == before || after == "" {
		return next, cmd
	}
	capture := nm.requestPreview(nil)
	return nm, tea.Batch(cmd, capture)
}

func (m Model) selectedID() string {
	if t := m.current(); t != nil {
		return t.ID
	}
	return ""
}

func (m Model) handle(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.promptInput.SetWidth(min(100, m.width-8))
		m.configBox.SetWidth(min(72, m.width-10))
		m.titleInput.Width = min(100, m.width-8)
		m.sendInput.Width = max(20, m.width-14)
		m.renameInput.Width = max(20, m.width-14)
		m.newCard.model.Width = 36
		m.newCard.labelInput.Width = 24
		m.labelInput.Width = 40
		m.filterInput.Width = max(20, m.width-14)
		m.configFilterInput.Width = max(20, m.width-14)
		m.paletteInput.Width = max(20, m.paletteWidth()-10)
		m.detail.Width, m.detail.Height = m.width-4, m.height-4
		if m.assist.full && m.assistantFits() == 0 {
			m.assist.full = false
		}
		if m.mode == modeQuick && m.quickWidth() == 0 {
			m.mode = modeBoard
		}
		if m.mode == modeAssistant && m.assistantFits() == 0 {
			m.mode = modeBoard
			m.setFlash(tooSmallForAssistant)
		}
		return m, nil
	case tickMsg:
		m.frame++
		m.syncFocus()
		if m.flash != "" && time.Since(m.flashAt) > 6*time.Second {
			m.flash = ""
		}
		select {
		case err := <-m.keys.errs:
			target := "the agent"
			if m.mode == modeAssistant {
				target = "the assistant"
			}
			m.setFlash("Sending input to " + target + " failed: " + err.Error())
		default:
		}
		cmds := []tea.Cmd{tick()}
		now := time.Now()
		switch {
		case m.snapBusy:
		case m.eng != nil && m.eng.Version() == m.snap.Version && now.Sub(m.snapAsked) < snapBackstop:
			m.snap.At = now
		default:
			m.snapBusy, m.snapAsked = true, now
			cmds = append(cmds, m.snapshot())
		}
		dragging := m.drag.kind == dragCard
		if !m.prefs.HidePreview && m.mode != modeLive && m.frame%2 == 0 && !dragging {
			cmds = append(cmds, m.requestPreview(nil))
		}
		if m.assistantCapturing() && m.mode != modeAssistant && m.frame%2 == 0 && !dragging {
			cmds = append(cmds, m.captureAssistantCmd())
		}
		switch {
		case m.follow == "":
		case m.snap.Busy[m.follow] == "":
			if cmd, ok := m.attach(m.follow); ok {
				cmds = append(cmds, cmd)
			}
			m.follow = ""
		case time.Now().After(m.followUntil):
			m.follow = ""
		}
		return m, tea.Batch(cmds...)
	case snapMsg:
		m.snapBusy = false
		m.applySnap(engine.Snapshot(msg))
		return m, nil
	case previewMsg:
		m.previewBusy = false
		var again tea.Cmd
		if m.previewWanted {
			m.previewWanted = false
			again = m.requestPreview(m.previewSent)
			m.previewSent = nil
		}
		if msg.at.Before(m.previewAt) {
			return m, again
		}
		if msg.taskID != m.previewFor {
			m.previewScroll, m.sel = 0, selection{}
		} else {
			d := msg.history - m.previewHistory
			if m.previewScroll > 0 {
				m.previewScroll += d
			}
			m.sel.shift(d)
		}
		m.previewScroll = clamp(m.previewScroll, 0, msg.history)
		m.previewSame = msg.taskID == m.previewFor && msg.content == m.previewTxt
		m.previewFor, m.previewTxt, m.previewAt, m.previewHistory = msg.taskID, msg.content, msg.at, msg.history
		m.previewMouse, m.previewCursor = msg.mouse, msg.cursor
		m.previewLines, m.previewComplete = len(captureLines(msg.content)), msg.complete
		return m, again
	case liveTickMsg:
		if m.mode != modeLive || msg.gen != m.liveGen {
			return m, nil
		}
		if t := m.current(); t == nil || !m.hasLiveSession(t.ID) {
			m.mode = modeBoard
			m.setFlash("The agent is no longer running; back on the board.")
			return m, nil
		}
		var cmd tea.Cmd
		if m.previewScroll == 0 {
			cmd = m.requestPreview(nil)
		}
		every := liveTickFast
		if m.previewSame {
			every = liveTickSlow
		}
		return m, tea.Batch(liveTick(m.liveGen, every), cmd)
	case tea.MouseMsg:
		return m.updateMouse(msg)
	case copiedMsg:
		m.setFlash(msg.flash())
		return m, nil
	case prsOpenedMsg:
		m.setFlash(msg.flash())
		return m, nil
	case sessionsLoadedMsg, issuesLoadedMsg, reviewsLoadedMsg:
		return m.updateImportLoaded(msg), nil
	case assistantStartedMsg:
		cmd := m.finishAssistantStart(msg)
		return m, cmd
	case assistantFrameMsg:
		m.applyAssistantFrame(msg)
		return m, nil
	case assistantTickMsg:
		if m.mode != modeAssistant || msg.gen != m.assist.tickGen {
			return m, nil
		}
		next := assistantTick(m.assist.tickGen)
		if !m.assistantCapturing() {
			return m, next
		}
		return m, tea.Batch(next, m.captureAssistantCmd())
	case titleSuggestedMsg:
		if m.mode == modeRename && m.modalTask == msg.id && m.renameInput.Value() == msg.original && msg.title != "" {
			m.renameInput.SetValue(msg.title)
			m.renameInput.CursorEnd()
		}
		return m, nil
	case noticeMsg:
		m.setFlash(string(msg))
		return m, m.waitNotice()
	case actionDoneMsg:
		if m.busy[msg.id].at.Equal(msg.at) {
			delete(m.busy, msg.id)
		}
		m.applySnap(msg.snap)
		if msg.batch != nil {
			m.flashIfDone(msg.batch.settle(msg.err, msg.aside))
		}
		prompting := m.mode == modeReviewLevel || m.mode == modeConfirm
		if msg.confirm != nil && msg.err == nil && prompting {
			m.setFlash("Answer the open question first, then try again")
			return m, nil
		}
		if msg.confirm != nil && !prompting {
			confirm := msg.confirm
			m.askOnItsOwn(msg.confirmText, msg.confirmExact, func(*Model) tea.Cmd { return confirm() })
			return m, nil
		}
		var ext *engine.ExternalError
		if errors.As(msg.err, &ext) && !prompting {
			m.confirmTakeOver(ext.ID, ext.Number, ext.PID)
			return m, nil
		}
		switch {
		case msg.batch != nil:
		case msg.err != nil:
			m.setFlash("Error: " + msg.err.Error())
		case msg.done != "":
			m.setFlash(msg.done)
		}
		if msg.err == nil && msg.attach && (m.mode == modeBoard || m.mode == modeQuick) {
			if cmd, ok := m.attach(msg.id); ok {
				return m, cmd
			}
		}
		return m, nil
	case mergePlansMsg:
		for _, p := range msg.plans {
			if m.busy[p.id].at.Equal(msg.at) {
				delete(m.busy, p.id)
			}
		}
		m.applySnap(msg.snap)
		m.confirmMerges(msg)
		return m, nil
	case takeOverDoneMsg:
		m.applySnap(msg.snap)
		if msg.err != nil {
			m.setFlash("Error: " + msg.err.Error())
			return m, nil
		}
		if cmd, ok := m.attach(msg.taskID); ok {
			return m, cmd
		}
		m.setFlash("Stopped the other terminal's agent; it resumes here once a slot frees up")
		return m, nil
	case externalAttachMsg:
		if msg.cmd != nil {
			return m, attachExternal(msg.cmd)
		}
		if m.mode == modeReviewLevel {
			m.setFlash(fmt.Sprintf("#%d runs in another terminal (pid %d); attach again to take it over", msg.number, msg.pid))
			return m, nil
		}
		m.confirmTakeOver(msg.id, msg.number, msg.pid)
		return m, nil
	case suspendAllMsg:
		m.suspendAll = true
		return m, tea.Quit
	case restartMsg:
		m.restart = true
		return m, tea.Quit
	case updateAvailableMsg:
		m.updateTag = string(msg)
		return m, nil
	case latestReleaseMsg:
		return m.latestReleaseFound(msg), nil
	case updatingMsg:
		m.updating = true
		m.flash = ""
		return m, nil
	case updateDoneMsg:
		return m.updateFinished(msg), nil
	case agentModelsMsg:
		return m.agentModelsLoaded(msg), nil
	case sessionStartedMsg:
		if msg.review {
			m.startingReview = false
		}
		if msg.quick {
			m.startingQuick = false
		}
		m.applySnap(msg.snap)
		if msg.err != nil {
			m.setFlash("Error: " + msg.err.Error())
			return m, nil
		}
		if msg.task.Quick {
			m.quickSel = msg.task.ID
			if m.mode == modeBoard {
				m.openQuick()
			}
			m.setFlash("")
			if cmd, ok := m.attach(msg.task.ID); ok {
				return m, cmd
			}
			return m, nil
		}
		if col, _, ok := m.snap.Board.Column(m.columnOf(msg.task)); ok && col.InReviewLane() && !m.reviewLaneShown() {
			shown := true
			m.prefs.ReviewLane = &shown
			m.savePrefs()
		}
		m.selectTask(msg.task)
		if cmd, ok := m.attach(msg.task.ID); ok {
			m.setFlash("")
			return m, cmd
		}
		return m, nil
	case attachDoneMsg:
		if msg.err != nil {
			m.setFlash("Attach failed: " + msg.err.Error())
		}
		m.attached = ""
		m.syncFocus()
		m.applySnap(m.eng.Snapshot())
		var cmds []tea.Cmd
		if msg.agent {
			if cmd := m.discardSilent(msg.id); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		cmds = append(cmds, enableExtendedKeys)
		// Bubbletea disables the mouse for ExecProcess and doesn't turn it back on.
		if !m.prefs.NoMouse {
			cmds = append(cmds, tea.EnableMouseCellMotion)
		}
		if msg.paneGone && m.snap.Busy[msg.id] != "" {
			m.follow, m.followUntil = msg.id, time.Now().Add(time.Minute)
		}
		return m, tea.Batch(cmds...)
	case tea.KeyMsg:
		m.sel, m.assist.sel = selection{}, selection{}
		switch m.mode {
		case modeForm:
			return m.updateForm(msg)
		case modeSend:
			return m.updateSend(msg)
		case modeRename:
			return m.updateRename(msg)
		case modeNewModel:
			return m.updateNewModel(msg)
		case modeLabels:
			return m.updateLabels(msg)
		case modeMove:
			return m.updateMove(msg)
		case modeConfirm:
			return m.updateConfirm(msg)
		case modeReviewLevel:
			return m.updateReviewLevel(msg)
		case modeDetail, modeUsage, modeChangelog:
			return m.updateDetail(msg)
		case modeConfig:
			return m.updateConfig(msg)
		case modeLabelSettings:
			return m.updateLabelSettings(msg)
		case modeColumns:
			return m.updateColumns(msg)
		case modeSchedules:
			return m.updateSchedules(msg)
		case modeHelp:
			m.mode = modeBoard
			return m, nil
		case modeImport:
			return m.updateImport(msg)
		case modeLive:
			return m.updateLive(msg)
		case modeFilter:
			return m.updateFilter(msg)
		case modePalette:
			return m.updatePalette(msg)
		case modeAssistant:
			return m.updateAssistant(msg)
		case modeQuick:
			return m.updateQuick(msg)
		}
		return m.updateBoard(msg)
	}
	return m, nil
}

// snapBackstop bounds how long the board can show a snapshot that a missed
// Version bump left out of date.
const snapBackstop = 10 * time.Second

func (m Model) snapshot() tea.Cmd {
	eng := m.eng
	return func() tea.Msg { return snapMsg(eng.Snapshot()) }
}

// applySnap drops a snapshot older than the one shown: ticks and actions take
// theirs on separate goroutines, so they can arrive out of order. An empty one
// comes from an op that never ran.
func (m *Model) applySnap(snap engine.Snapshot) {
	if snap.Board == nil || snap.At.Before(m.snap.At) {
		return
	}
	var curID, curCol string
	if cur := m.current(); cur != nil {
		curID, curCol = cur.ID, m.columnOf(cur)
	}
	m.snap = snap
	m.col = m.shownColumn(m.col)
	m.moveSel = min(m.moveSel, len(m.moveColumns())-1)
	if t := m.task(curID); t != nil && m.columnOf(t) != curCol {
		m.selectTask(t)
	}
	if (m.mode == modeMove || m.mode == modeSend || m.mode == modeRename || m.mode == modeLabels) && m.task(m.modalTask) == nil {
		m.mode = modeBoard
	}
	m.pruneMarks()
	m.askTrust()
}

// askTrust offers, once for each folder, to answer the agents that ask to
// trust it before they start.
func (m *Model) askTrust() {
	if m.mode != modeBoard {
		return
	}
	for _, t := range m.snap.Tasks {
		for _, s := range t.Sessions {
			root := s.BlockedRoot
			if s.Status != store.StatusRunning || s.Blocked != harness.TrustFolder || root == "" || m.askedTrust[root] {
				continue
			}
			if m.askedTrust == nil {
				m.askedTrust = map[string]bool{}
			}
			m.askedTrust[root] = true
			name := harness.For(s.Agent).Name()
			name = strings.ToUpper(name[:1]) + name[1:]
			eng := m.eng
			m.askOnItsOwn(fmt.Sprintf("#%d: %s asks to trust %s before it starts. Trust it for every card here? (y/N)", t.Number, name, root), true, func(m *Model) tea.Cmd {
				return taskOp(eng, m.busy, t, "trusting", nil, func() error { return eng.TrustFolder(root) })
			})
			return
		}
	}
}

// scrollbackFor asks for extra history so the anchored view can grow before the
// next capture.
func scrollbackFor(scroll, h int) int {
	if scroll <= 0 {
		return 0
	}
	return scroll + 5*h
}

func (m Model) capturePreview() tea.Cmd {
	t := m.current()
	if t == nil {
		return func() tea.Msg { return previewMsg{} }
	}
	id := t.ID
	name, ok := m.liveSession(id)
	l := m.layout()
	w, h := l.boardW-2, l.previewH-2
	scrollback := scrollbackFor(m.previewScroll, h)
	return func() tea.Msg {
		msg := previewMsg{taskID: id, at: time.Now()}
		if ok {
			capture := tmux.Capture
			if l.previewH > 0 {
				capture = func(name string, scrollback int) (string, int, bool, tmux.Cursor, error) {
					return tmux.CaptureSized(name, w, h, scrollback)
				}
			}
			if out, history, mouse, cur, err := capture(name, scrollback); err == nil {
				msg.content, msg.history, msg.mouse, msg.cursor = out, history, mouse, cur
				msg.complete = scrollback >= history
			}
		}
		return msg
	}
}

// requestPreview starts a capture unless one is running, in which case it
// asks for another once that lands. A capture started for keys sent to the
// agent waits for sent to close.
func (m *Model) requestPreview(sent <-chan struct{}) tea.Cmd {
	if m.previewBusy {
		m.previewWanted = true
		if sent != nil {
			m.previewSent = sent
		}
		return nil
	}
	m.previewBusy = true
	return afterSent(sent, m.capturePreview())
}

// scrollPreview moves the view within the last capture, and only captures
// again when it runs past the lines that capture holds.
func (m Model) scrollPreview(lines int) (tea.Model, tea.Cmd) {
	scroll := clamp(m.previewScroll+lines, 0, m.previewHistory)
	if scroll == m.previewScroll {
		return m, nil
	}
	m.previewScroll = scroll
	h := m.layout().previewH - 2
	if scroll+h <= m.previewLines || m.previewComplete {
		return m, nil
	}
	cmd := m.requestPreview(nil)
	return m, cmd
}

// mouseSession is the selected task's session when its agent reads SGR mouse
// reports. previewFor guards against flags left over from the previously
// selected task.
func (m Model) mouseSession() (string, bool) {
	t := m.current()
	if t == nil || m.previewFor != t.ID || !m.previewMouse {
		return "", false
	}
	return m.liveSession(t.ID)
}

// wheelTarget is the session that should get wheel events: tmux has no
// history for the preview to scroll.
func (m Model) wheelTarget() (string, bool) {
	if m.previewHistory != 0 {
		return "", false
	}
	return m.mouseSession()
}

// pagerTarget is the live session that should get PgUp/PgDn for the wheel:
// tmux has no history and the agent doesn't read mouse reports, as when
// claude runs full-screen with its mouse support disabled.
func (m Model) pagerTarget() (string, bool) {
	t := m.current()
	if m.mode != modeLive || t == nil || m.previewFor != t.ID || m.previewHistory != 0 || m.previewMouse {
		return "", false
	}
	return m.liveSession(t.ID)
}

// clickTarget is the session that should get clicks.
func (m Model) clickTarget() (string, bool) {
	if m.mode != modeLive || m.previewScroll != 0 {
		return "", false
	}
	return m.mouseSession()
}

// assistantClickTarget is the assistant's session when it has focus and its
// claude reads mouse reports, so clicks go to it instead of focusing the panel.
func (m Model) assistantClickTarget() (string, bool) {
	if m.mode != modeAssistant || !m.assist.running() || !m.assist.mouse || m.assist.history != 0 {
		return "", false
	}
	return assistant.SessionName(m.eng.Root), true
}

// liveSession reads the snapshot instead of the engine, which Tick can keep
// locked for long enough to freeze drawing.
func (m Model) liveSession(id string) (string, bool) {
	name, ok := m.snap.Live[id]
	return name, ok
}

func (m Model) hasLiveSession(id string) bool {
	_, ok := m.liveSession(id)
	return ok
}

type snapshotter interface {
	Snapshot() engine.Snapshot
}

type mover interface {
	snapshotter
	Move(id, targetID string, opts engine.MoveOptions) error
}

var errBusy = errors.New("that card is still busy")

// taskOp runs fn off the UI thread and marks card t busy until it returns. t
// may be one of several cards in batch b.
func taskOp(eng snapshotter, busy map[string]op, t *store.Task, label string, b *batch, fn func() error) tea.Cmd {
	return runOp(eng, busy, t.ID, op{label: label, number: t.Number, batch: b}, func() actionDoneMsg {
		return actionDoneMsg{err: fn()}
	})
}

// discardSilent asks the engine to drop the card if it is still untitled.
func (m Model) discardSilent(id string) tea.Cmd {
	t := m.task(id)
	if t == nil || t.Title != "" {
		return nil
	}
	eng := m.eng
	return taskOp(eng, m.busy, t, "discarding", nil, func() error { return eng.DiscardSilent(id) })
}

// runOp marks the card busy, runs work off the UI thread and returns its
// result with the board as it stands afterwards. A card runs one op at a time.
// An error from a card in a batch is prefixed with its number.
func runOp(eng snapshotter, busy map[string]op, id string, o op, work func() actionDoneMsg) tea.Cmd {
	if _, working := busy[id]; working {
		return func() tea.Msg { return actionDoneMsg{id: id, err: errBusy, batch: o.batch} }
	}
	o.at = time.Now()
	busy[id] = o
	return func() tea.Msg {
		msg := work()
		if msg.err != nil && o.batch != nil {
			msg.err = fmt.Errorf("#%d: %w", o.number, msg.err)
		}
		msg.id, msg.at, msg.snap, msg.batch = id, o.at, eng.Snapshot(), o.batch
		return msg
	}
}

// attach opens the task's live agent terminal; Ctrl-q returns to the board.
func (m *Model) attach(id string) (tea.Cmd, bool) {
	name, ok := m.liveSession(id)
	if !ok {
		return nil, false
	}
	m.attached = id
	m.syncFocus()
	return execProcess(tmux.AttachCommand(name, m.filter), func(err error) tea.Msg {
		tmux.Detached(name)
		return attachDoneMsg{id: id, agent: true, paneGone: !tmux.Has(name), err: err}
	}), true
}

// askOnItsOwn opens a prompt that a command's result brings up rather than a
// key, so keys within confirmGrace of it are ignored.
func (m *Model) askOnItsOwn(text string, exact bool, action func(*Model) tea.Cmd) {
	m.mode = modeConfirm
	m.confirmText = text
	m.confirmAction = action
	m.confirmExact = exact
	m.confirmShown = time.Now()
}

// confirmTakeOver asks to stop the task's agent in its other terminal, resume
// it on the board and attach to it.
func (m *Model) confirmTakeOver(id string, number, pid int) {
	m.mode = modeConfirm
	m.confirmText = fmt.Sprintf("#%d runs in another terminal (pid %d). Stop it there and resume it here? (y/N)", number, pid)
	m.confirmShown = time.Now()
	eng := m.eng
	m.confirmAction = func(*Model) tea.Cmd {
		return func() tea.Msg {
			err := eng.TakeOver(id)
			return takeOverDoneMsg{taskID: id, err: err, snap: eng.Snapshot()}
		}
	}
}

// attachExternal opens an agent that runs outside the board.
func attachExternal(cmd *exec.Cmd) tea.Cmd {
	return execProcess(cmd, func(err error) tea.Msg { return attachDoneMsg{err: err} })
}

// execProcess runs cmd on the terminal. Bubble Tea would otherwise hand the
// child the mouse-safe input reader, which is a pipe for the child, not the tty.
func execProcess(cmd *exec.Cmd, fn tea.ExecCallback) tea.Cmd {
	useTerminalStdin(cmd, os.Stdin)
	return tea.ExecProcess(cmd, fn)
}

func useTerminalStdin(cmd *exec.Cmd, in *os.File) {
	if cmd.Stdin == nil && term.IsTerminal(in.Fd()) {
		cmd.Stdin = in
	}
}

// moveTo shows the card in the target column straight away while the engine
// works. A move that fails puts the card back. b is the batch the card is one
// of, whose summary its result joins.
func moveTo(eng mover, busy map[string]op, id string, number int, target config.Column, b *batch) tea.Cmd {
	return runOp(eng, busy, id, op{label: "moving", column: target.ID, number: number, batch: b}, func() actionDoneMsg {
		msg := actionDoneMsg{err: eng.Move(id, target.ID, engine.MoveOptions{})}
		if msg.err == nil {
			msg.done = fmt.Sprintf("Moved #%d to %s", number, target.Name)
		}
		return msg
	})
}

// startCard starts c's agent. Starting one that already runs does nothing, so
// a card in a batch that was running counts as such, not as started.
func startCard(eng snapshotter, start func(id string) error, busy map[string]op, c *store.Task, running bool, b *batch) tea.Cmd {
	return runOp(eng, busy, c.ID, op{label: "starting agent", number: c.Number, batch: b}, func() actionDoneMsg {
		msg := actionDoneMsg{err: start(c.ID)}
		if msg.err == nil && running {
			msg.aside = "already running"
		}
		return msg
	})
}

type archiver interface {
	snapshotter
	ArchiveTask(id string, archived, force bool) error
}

// archiveCard archives or restores a card off the UI thread. A worktree with
// uncommitted changes asks first, then retries with force. A card in batch b
// doesn't ask: its dirty worktree counts as a failure in b's summary.
func archiveCard(eng archiver, busy map[string]op, id string, number int, archive, force bool, b *batch) tea.Cmd {
	return runOp(eng, busy, id, op{label: "archiving", number: number, batch: b}, func() actionDoneMsg {
		err := eng.ArchiveTask(id, archive, force)
		msg := actionDoneMsg{err: err}
		switch {
		case err == nil && archive:
			msg.done = fmt.Sprintf("Archived #%d. v shows archived cards.", number)
		case err == nil:
			msg.done = fmt.Sprintf("Restored #%d", number)
		case errors.Is(err, engine.ErrDirty) && b != nil:
			msg.err = fmt.Errorf("%w; archive it alone to force", err)
		case errors.Is(err, engine.ErrDirty):
			msg.confirmText = fmt.Sprintf("#%d's worktree has uncommitted changes. Archive and delete the worktree anyway? (y/N)", number)
			msg.confirm = func() tea.Cmd { return archiveCard(eng, busy, id, number, archive, true, nil) }
		}
		return msg
	})
}

type merger interface {
	snapshotter
	PlanMerge(id string) (engine.MergePlan, error)
	MergePR(id string, plan engine.MergePlan) error
}

// mergeCard looks at the card's PR as GitHub has it now and asks before
// merging it, enabling auto-merge or cancelling it, whichever fits.
func mergeCard(eng merger, busy map[string]op, id string) tea.Cmd {
	return runOp(eng, busy, id, op{label: "checking the PR"}, func() actionDoneMsg {
		plan, err := eng.PlanMerge(id)
		if err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{
			confirmText: mergePrompt(plan),
			confirm:     func() tea.Cmd { return runMerge(eng, busy, id, 0, plan, nil) },
			// Y starts the merge, so a repeated Y mustn't also confirm it.
			confirmExact: true,
		}
	})
}

// runMerge carries out plan on card id, which may be card number of batch b.
func runMerge(eng merger, busy map[string]op, id string, number int, plan engine.MergePlan, b *batch) tea.Cmd {
	return runOp(eng, busy, id, op{label: plan.Action.Busy(), number: number, batch: b}, func() actionDoneMsg {
		if err := eng.MergePR(id, plan); err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{done: plan.Action.Done(plan.Number)}
	})
}

func hideCard(eng *engine.Engine, busy map[string]op, id string, number int, hide bool, b *batch) tea.Cmd {
	return runOp(eng, busy, id, op{label: "hiding", number: number, batch: b}, func() actionDoneMsg {
		err := eng.HideTask(id, hide)
		msg := actionDoneMsg{err: err}
		switch {
		case err == nil && hide:
			msg.done = fmt.Sprintf("Hid #%d. B shows hidden cards.", number)
		case err == nil:
			msg.done = fmt.Sprintf("Unhid #%d", number)
		}
		return msg
	})
}

func pinCard(eng *engine.Engine, busy map[string]op, id string, number int, pin bool, b *batch) tea.Cmd {
	return runOp(eng, busy, id, op{label: "pinning", number: number, batch: b}, func() actionDoneMsg {
		err := eng.PinTask(id, pin)
		msg := actionDoneMsg{err: err}
		switch {
		case err == nil && pin:
			msg.done = fmt.Sprintf("Pinned #%d to the top of its column", number)
		case err == nil:
			msg.done = fmt.Sprintf("Unpinned #%d", number)
		}
		return msg
	})
}

func (m Model) updateBoard(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	cols := m.columns()
	t := m.current()
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "Q":
		n := 0
		for _, task := range m.snap.Tasks {
			for _, s := range task.Sessions {
				if s.Status == store.StatusRunning || s.Status == store.StatusQueued {
					n++
				}
			}
		}
		if n == 0 {
			m.setFlash("No agents running. Press q to quit.")
			break
		}
		m.mode = modeConfirm
		m.confirmText = fmt.Sprintf("Suspend all %d agents and quit? You can continue them with claude --resume. (y/N)", n)
		m.confirmAction = func(*Model) tea.Cmd { return func() tea.Msg { return suspendAllMsg{} } }
	case "?":
		m.mode = modeHelp
	case paletteKey:
		return m, m.openPalette()
	case quickKey:
		m.openQuick()
	case askKey:
		cmd := m.openAssistant(false)
		return m, cmd
	case newAskKey:
		cmd := m.openAssistant(true)
		return m, cmd
	case zoomKey:
		cmd := m.zoomAssistant()
		return m, cmd
	case liveExitKey:
		m.assist.open, m.assist.full = false, false
	case "left", "h":
		m.col = m.stepFocus(m.col, -1)
	case "right", "l":
		m.col = m.stepFocus(m.col, 1)
	case "up", "k", "down", "j", "shift+up", "shift+down":
		tasks := m.tasksForColumn(m.col)
		if len(tasks) == 0 {
			break
		}
		i := m.selectedIndex()
		from := tasks[i]
		k := msg.String()
		if k == "up" || k == "k" || k == "shift+up" {
			i = max(0, i-1)
		} else {
			i = min(len(tasks)-1, i+1)
		}
		if strings.HasPrefix(k, "shift+") && tasks[i] != from {
			m.stepMark(from, tasks[i])
		}
		m.selected[cols[m.col].ID] = tasks[i].ID
	case " ":
		if t != nil {
			m.toggleMark(t.ID)
		}
	case "ctrl+a":
		m.toggleMarks(m.tasksForColumn(m.col))
	case "g":
		if tasks := m.tasksForColumn(m.col); len(tasks) > 0 {
			m.selected[cols[m.col].ID] = tasks[0].ID
		}
	case "G":
		if tasks := m.tasksForColumn(m.col); len(tasks) > 0 {
			m.selected[cols[m.col].ID] = tasks[len(tasks)-1].ID
		}
	case "H", "shift+left", "L", "shift+right":
		dir := 1
		if msg.String() == "H" || msg.String() == "shift+left" {
			dir = -1
		}
		var moves []cardMove
		for _, c := range m.actOn(t) {
			_, idx, ok := m.snap.Board.Column(m.columnOf(c))
			if !ok {
				idx = 0
			}
			next := m.stepColumn(idx, dir)
			if next == idx || cols[next].InReviewLane() != cols[idx].InReviewLane() {
				continue
			}
			moves = append(moves, cardMove{c, cols[next]})
			if c == t {
				m.col = next
				m.selected[cols[next].ID] = t.ID
			}
		}
		cmd := m.moveEach(moves)
		return m, cmd
	case "m":
		if t != nil {
			m.mode = modeMove
			m.modalTask = t.ID
			cur := m.columnOf(t)
			m.moveSel = 0
			if _, _, ok := m.snap.Board.Column(cur); ok {
				m.moveSel = slices.IndexFunc(m.moveColumns(), func(c config.Column) bool { return c.ID == cur })
			}
		}
	case "n":
		return m, m.startSession(engine.NewOptions{})
	case newModelKey:
		return m, m.openNewModel()
	case newReviewKey:
		if !m.hasReviewLane() {
			m.setFlash(noReviewLane)
			break
		}
		if m.startingReview {
			m.setFlash("Already starting a review")
			break
		}
		m.startingReview = true
		m.setFlash("Starting a new review…")
		eng := m.eng
		return m, func() tea.Msg {
			t, err := eng.NewReviewSession()
			return sessionStartedMsg{task: t, err: err, snap: eng.Snapshot(), review: true}
		}
	case "e":
		if t != nil {
			m.openForm(t)
			return m, textinput.Blink
		}
	case "E":
		if t != nil {
			return m, m.openRename(t)
		}
	case "x", "D", "delete":
		cards, hidden := m.shownTargets(t)
		if len(cards) == 0 {
			break
		}
		m.mode = modeConfirm
		m.confirmText = m.deleteText(cards, hidden)
		m.confirmAction = func(m *Model) tea.Cmd {
			return m.runEach("Deleted", cards, nil, func(eng *engine.Engine, busy map[string]op, c *store.Task, b *batch) tea.Cmd {
				return taskOp(eng, busy, c, "deleting", b, func() error { return eng.DeleteTask(c.ID) })
			})
		}
	case "enter", "a":
		if t == nil {
			break
		}
		cmd, ok := m.attach(t.ID)
		if s := m.sessionFor(t); !ok && s != nil && s.Status == store.StatusExternal {
			id, number, pid, eng := t.ID, t.Number, s.PID, m.eng
			return m, func() tea.Msg {
				cmd, _ := eng.ExternalAttach(id)
				return externalAttachMsg{cmd: cmd, id: id, number: number, pid: pid}
			}
		}
		if !ok {
			id, eng, busy := t.ID, m.eng, m.busy
			start := func() tea.Cmd {
				return runOp(eng, busy, id, op{label: "starting agent"}, func() actionDoneMsg {
					return actionDoneMsg{err: eng.Start(id), attach: true}
				})
			}
			if m.askReviewLevel(t, start, nil) {
				return m, nil
			}
			return m, start()
		}
		return m, cmd
	case "s":
		if t == nil {
			break
		}
		if len(m.sendTargets(t)) == 0 {
			what := "this task"
			if m.sendsElsewhere(t) {
				what = "the selected cards"
			}
			m.setFlash("No running agent for " + what)
			break
		}
		m.mode = modeSend
		m.modalTask = t.ID
		m.sendInput.Reset()
		m.sendInput.Focus()
		return m, textinput.Blink
	case "r":
		cards := m.byAgent(m.actOn(t))
		running := map[string]bool{}
		for _, c := range m.runningAgents(cards) {
			running[c.ID] = true
		}
		cmd := m.runEach("Started", cards, engine.UnleveledReview, func(eng *engine.Engine, busy map[string]op, c *store.Task, b *batch) tea.Cmd {
			return startCard(eng, eng.Start, busy, c, running[c.ID], b)
		})
		return m, cmd
	case "/":
		m.mode = modeFilter
		m.filterInput.SetValue(m.filter)
		m.filterInput.CursorEnd()
		m.filterInput.Focus()
		return m, textinput.Blink
	case "esc":
		if len(m.marked) > 0 {
			m.clearMarks()
			break
		}
		m.filter = ""
		m.col = m.shownColumn(m.col)
	case "c":
		if t != nil {
			name, err := m.eng.Shell(t.ID)
			if err != nil {
				m.setFlash("Error: " + err.Error())
				return m, nil
			}
			id := t.ID
			return m, execProcess(tmux.AttachCommand(name, m.filter), func(err error) tea.Msg {
				tmux.Detached(name)
				return attachDoneMsg{id: id, err: err}
			})
		}
	case "u":
		cmd := m.runEach("Updated", m.byAgent(m.actOn(t)), nil, func(eng *engine.Engine, busy map[string]op, c *store.Task, b *batch) tea.Cmd {
			return runOp(eng, busy, c.ID, op{label: "updating from base", number: c.Number, batch: b}, func() actionDoneMsg {
				done, outcome, err := eng.UpdateFromBaseOutcome(c.ID)
				msg := actionDoneMsg{err: err, done: done}
				switch outcome {
				case engine.BaseUpToDate:
					msg.aside = "up to date"
				case engine.BaseMergeAsked:
					msg.aside = "asked to merge"
				}
				return msg
			})
		})
		return m, cmd
	case openPRKey:
		return m, openPRs(m.actOn(t))
	case mergeKey:
		if cards, hidden := m.shownTargets(t); len(cards) > 0 {
			return m, m.mergeCards(cards, hidden)
		}
	case "S":
		cards := m.byAgent(m.actOn(t))
		running := map[string]bool{}
		for _, c := range m.runningAgents(cards) {
			running[c.ID] = true
		}
		cmd := m.runEach("Suspended", cards, nil, func(eng *engine.Engine, busy map[string]op, c *store.Task, b *batch) tea.Cmd {
			return runOp(eng, busy, c.ID, op{label: "suspending", number: c.Number, batch: b}, func() actionDoneMsg {
				eng.Suspend(c.ID)
				msg := actionDoneMsg{}
				if !running[c.ID] {
					msg.aside = "had no running agent"
				}
				return msg
			})
		})
		return m, cmd
	case "p":
		m.prefs.HidePreview = !m.prefs.HidePreview
		m.savePrefs()
	case "tab":
		return m.startLive()
	case "pgup", "pgdown":
		page := max(1, m.layout().previewH-3)
		if msg.String() == "pgdown" {
			page = -page
		}
		return m.scrollPreview(page)
	case "+", "=", "-", "_":
		l := m.layout()
		if l.previewH == 0 {
			break
		}
		step := 2
		if s := msg.String(); s == "-" || s == "_" {
			step = -2
		}
		m.prefs.PreviewHeight = clamp(l.previewH+step, minPreviewHeight, l.bodyH-minBoardHeight)
		m.savePrefs()
	case "<", ">":
		for _, c := range m.layout().cols {
			if c.index != m.col {
				continue
			}
			step := 4
			if msg.String() == "<" {
				step = -4
			}
			m.prefs.ColumnWidths[cols[m.col].ID] = clamp(c.width+step, minResizedWidth, m.columnsWidth())
			m.savePrefs()
		}
	case "[", "]":
		if !m.hasReviewLane() {
			m.setFlash(noReviewLane)
			break
		}
		l := m.layout()
		if l.laneH == 0 {
			m.setFlash(oneLaneShown)
			break
		}
		lo, hi := laneBounds(l.boardH)
		if lo > hi {
			break
		}
		step := 2
		if msg.String() == "[" {
			step = -2
		}
		m.prefs.ReviewLaneHeight = clamp(l.laneH+step, lo, hi)
		m.savePrefs()
	case "0":
		m.prefs.PreviewHeight, m.prefs.AssistantWidth, m.prefs.ColumnWidths, m.prefs.Density = 0, 0, map[string]int{}, densityNormal
		m.prefs.ReviewLaneHeight = 0
		m.savePrefs()
	case "z":
		m.prefs.Density = (m.prefs.Density + 1) % 3
		m.savePrefs()
	case "M":
		m.prefs.NoMouse = !m.prefs.NoMouse
		m.savePrefs()
		if m.prefs.NoMouse {
			m.setFlash("Mouse off: the terminal selects text again. M turns it back on.")
			return m, tea.DisableMouse
		}
		m.setFlash("Mouse on: drag cards, column edges and the preview border.")
		return m, tea.EnableMouseCellMotion
	case "i":
		if t != nil {
			m.mode = modeDetail
			m.detail.SetContent(m.renderDetail(t))
			m.detail.GotoTop()
		}
	case "$":
		m.mode = modeUsage
		m.detail.SetContent(m.renderUsage())
		m.detail.GotoTop()
	case scheduleKey:
		m.openSchedules()
	case "I":
		cmd := m.openImport(sourceSessions)
		return m, cmd
	case "A":
		cards, _ := m.shownTargets(t)
		cmd := m.toggleEach("Archived", "Restored", cards, func(c *store.Task) bool { return c.Archived }, func(eng *engine.Engine, busy map[string]op, c *store.Task, on bool, b *batch) tea.Cmd {
			return archiveCard(eng, busy, c.ID, c.Number, on, false, b)
		})
		return m, cmd
	case "C":
		if !cols[m.col].IsDone() {
			m.setFlash("Only the Done column can be archived")
			break
		}
		n := 0
		for _, task := range m.tasksIn(cols[m.col].ID) {
			if !task.Archived && !task.Hidden {
				n++
			}
		}
		if n == 0 {
			m.setFlash("Nothing to archive")
			break
		}
		eng, colID := m.eng, cols[m.col].ID
		m.mode = modeConfirm
		m.confirmText = fmt.Sprintf("Archive %s in %s? They are hidden and their worktrees removed unless dirty; v shows them. (y/N)", pluralCards(n), cols[m.col].Name)
		m.confirmAction = func(*Model) tea.Cmd {
			return func() tea.Msg {
				eng.ArchiveColumn(colID)
				return snapMsg(eng.Snapshot())
			}
		}
	case "b":
		cards, _ := m.shownTargets(t)
		cmd := m.toggleEach("Hid", "Unhid", cards, func(c *store.Task) bool { return c.Hidden }, func(eng *engine.Engine, busy map[string]op, c *store.Task, on bool, b *batch) tea.Cmd {
			return hideCard(eng, busy, c.ID, c.Number, on, b)
		})
		return m, cmd
	case labelKey:
		if t != nil && !t.Quick {
			return m, m.openLabels(t)
		}
	case "P":
		cmd := m.toggleEach("Pinned", "Unpinned", m.actOn(t), func(c *store.Task) bool { return c.Pinned }, func(eng *engine.Engine, busy map[string]op, c *store.Task, on bool, b *batch) tea.Cmd {
			return pinCard(eng, busy, c.ID, c.Number, on, b)
		})
		return m, cmd
	case "B":
		m.prefs.ShowHidden = !m.prefs.ShowHidden
		m.savePrefs()
	case "v":
		m.prefs.ShowArchived = !m.prefs.ShowArchived
		m.savePrefs()
	case "d":
		m.prefs.ShowCost = !m.prefs.ShowCost
		m.savePrefs()
	case "f":
		id := cols[m.col].ID
		if m.prefs.CollapsedColumns[id] {
			delete(m.prefs.CollapsedColumns, id)
		} else {
			if m.prefs.CollapsedColumns == nil {
				m.prefs.CollapsedColumns = map[string]bool{}
			}
			m.prefs.CollapsedColumns[id] = true
		}
		m.savePrefs()
	case "t":
		m.prefs.ShowSettings = !m.prefs.ShowSettings
		m.savePrefs()
	case "R":
		if !m.hasReviewLane() {
			m.setFlash(noReviewLane)
			break
		}
		shown := !m.reviewLaneShown()
		m.prefs.ReviewLane = &shown
		if !shown {
			m.prefs.HideMainLane = false
		}
		m.col = m.shownColumn(m.col)
		m.savePrefs()
	case "X":
		if !m.hasReviewLane() {
			m.setFlash(noReviewLane)
			break
		}
		m.prefs.HideMainLane = !m.prefs.HideMainLane
		m.col = m.shownColumn(m.col)
		m.savePrefs()
	case "o":
		m = m.openConfig()
	case "O":
		return m.openColumns(), nil
	case "U":
		cmd := m.lookUpLatest(true)
		return m, cmd
	case "V":
		cmd := m.lookUpLatest(false)
		return m, cmd
	case "W":
		if err := m.eng.WriteDefaultBoard(); err != nil {
			m.setFlash("Error: " + err.Error())
		} else {
			m.snap = m.eng.Snapshot()
			m.setFlash("Wrote the default board to the project config")
		}
	}
	return m, nil
}

func (m *Model) openForm(t *store.Task) {
	m.mode = modeForm
	m.formFocus = 0
	m.editingID = t.ID
	m.titleInput.SetValue(t.Title)
	m.promptInput.SetValue(t.Prompt)
	m.titleInput.Focus()
	m.promptInput.Blur()
}

func (m Model) updateForm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeBoard
		return m, nil
	case "tab", "shift+tab":
		m.formFocus = 1 - m.formFocus
		if m.formFocus == 0 {
			m.promptInput.Blur()
			cmd := m.titleInput.Focus()
			return m, cmd
		}
		m.titleInput.Blur()
		cmd := m.promptInput.Focus()
		return m, cmd
	case "enter":
		if m.formFocus == 0 {
			m.formFocus = 1
			m.titleInput.Blur()
			cmd := m.promptInput.Focus()
			return m, cmd
		}
	case "ctrl+s":
		title := strings.TrimSpace(m.titleInput.Value())
		if title == "" {
			m.setFlash("A task needs a title")
			return m, nil
		}
		m.eng.EditTask(m.editingID, title, strings.TrimSpace(m.promptInput.Value()))
		m.snap = m.eng.Snapshot()
		m.mode = modeBoard
		return m, nil
	}
	var cmd tea.Cmd
	if m.formFocus == 0 {
		m.titleInput, cmd = m.titleInput.Update(msg)
	} else {
		m.promptInput, cmd = m.promptInput.Update(msg)
	}
	return m, cmd
}

// updateFilter narrows the board as you type. Up and down move through the
// matches, enter keeps the filter, esc clears it.
func (m Model) updateFilter(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "down":
		return m.updateBoard(msg)
	case "esc":
		m.filter = ""
		m.col = m.shownColumn(m.col)
		m.mode = modeBoard
		return m, nil
	case "enter":
		m.mode = modeBoard
		return m, nil
	}
	var cmd tea.Cmd
	m.filterInput, cmd = m.filterInput.Update(msg)
	m.filter = strings.TrimSpace(m.filterInput.Value())
	if m.filterMatchesOnlyReviewLane() {
		if cards, _ := m.columnCards(m.col); len(cards) == 0 {
			for i := range m.columns() {
				if cards, _ := m.columnCards(i); len(cards) > 0 {
					m.col = i
					break
				}
			}
		}
	}
	m.col = m.shownColumn(m.col)
	return m, cmd
}

// filterMatchesOnlyReviewLane reports whether the filter has matches, and all
// of them are in the review lane's columns.
func (m Model) filterMatchesOnlyReviewLane() bool {
	if m.filter == "" {
		return false
	}
	found := false
	for i, c := range m.columns() {
		if cards, _ := m.columnCards(i); len(cards) > 0 {
			if !c.InReviewLane() {
				return false
			}
			found = true
		}
	}
	return found
}

// openRename opens the rename prompt with the card's title and asks for a
// suggested one to replace it, unless you've started typing by then.
func (m *Model) openRename(t *store.Task) tea.Cmd {
	m.mode = modeRename
	m.modalTask = t.ID
	m.renameInput.SetValue(t.Title)
	m.renameInput.CursorEnd()
	cmds := []tea.Cmd{m.renameInput.Focus(), textinput.Blink}
	if t.Prompt != "" {
		eng, id, original, prompt := m.eng, t.ID, t.Title, t.Prompt
		cmds = append(cmds, func() tea.Msg {
			return titleSuggestedMsg{id: id, original: original, title: eng.SuggestTitle(prompt)}
		})
	}
	return tea.Batch(cmds...)
}

func (m Model) updateRename(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeBoard
		return m, nil
	case "enter":
		title := strings.TrimSpace(m.renameInput.Value())
		if title == "" {
			m.setFlash("A task needs a title")
			return m, nil
		}
		m.mode = modeBoard
		if t := m.task(m.modalTask); t != nil {
			m.eng.RenameTask(t.ID, title)
			m.snap = m.eng.Snapshot()
		}
		return m, nil
	}
	var cmd tea.Cmd
	m.renameInput, cmd = m.renameInput.Update(msg)
	return m, cmd
}

func (m Model) updateSend(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeBoard
		return m, nil
	case "enter":
		text := strings.TrimSpace(m.sendInput.Value())
		m.mode = modeBoard
		t := m.task(m.modalTask)
		cards := m.sendTargets(t)
		if text == "" || t == nil {
			return m, nil
		}
		if len(cards) == 0 {
			m.setFlash("No running agent any more; the message was not sent")
			return m, nil
		}
		if len(cards) == 1 {
			m.setFlash(fmt.Sprintf("Sent to #%d", cards[0].Number))
		}
		cmd := m.runEach("Sent to", cards, nil, func(eng *engine.Engine, busy map[string]op, c *store.Task, b *batch) tea.Cmd {
			return taskOp(eng, busy, c, "sending", b, func() error { return eng.Send(c.ID, text) })
		})
		return m, cmd
	}
	var cmd tea.Cmd
	m.sendInput, cmd = m.sendInput.Update(msg)
	return m, cmd
}

const maxMoveColumns = 9

// moveColumns are the columns the move picker lists: the lane of the card it
// was opened for first, then those of the other lane whose names aren't listed
// yet, so a name both lanes share, like "Done", means the card's own lane.
func (m Model) moveColumns() []config.Column {
	cols := m.columns()
	var lane string
	if t := m.task(m.modalTask); t != nil {
		from, _, _ := m.snap.Board.Column(m.columnOf(t))
		lane = from.Lane
	}
	out := make([]config.Column, 0, len(cols))
	for _, c := range cols {
		if c.Lane == lane {
			out = append(out, c)
		}
	}
	for _, c := range cols {
		if c.Lane != lane && !slices.ContainsFunc(out, func(o config.Column) bool { return strings.EqualFold(o.Name, c.Name) }) {
			out = append(out, c)
		}
	}
	return out[:min(len(out), maxMoveColumns)]
}

func (m Model) updateMove(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	cols := m.moveColumns()
	n := len(cols)
	i := -1
	switch key := msg.String(); {
	case key == "up" || key == "k":
		m.moveSel = clamp(m.moveSel-1, 0, n-1)
		return m, nil
	case key == "down" || key == "j":
		m.moveSel = clamp(m.moveSel+1, 0, n-1)
		return m, nil
	case key == "enter":
		i = m.moveSel
	case len(key) == 1 && key[0] >= '1' && key[0] <= '9':
		i = int(key[0] - '1')
	}
	m.mode = modeBoard
	t := m.task(m.modalTask)
	if t == nil || i < 0 || i >= n {
		return m, nil
	}
	target := cols[i]
	cards := m.actOn(t)
	if !m.anyOutside(cards, target.ID) {
		return m, nil
	}
	if slices.Contains(cards, t) {
		_, idx, _ := m.snap.Board.Column(target.ID)
		m.col = m.shownColumn(idx)
		m.selected[target.ID] = t.ID
	}
	cmd := m.moveCards(cards, target)
	return m, cmd
}

// SuspendAllRequested reports whether the board quit with Q, asking main to
// suspend every agent.
func (m Model) SuspendAllRequested() bool { return m.suspendAll }

// RestartRequested reports whether the board quit after installing an update,
// asking main to start the new binary in its place.
func (m Model) RestartRequested() bool { return m.restart }

var confirmGrace = 300 * time.Millisecond

func (m Model) updateConfirm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if time.Since(m.confirmShown) < confirmGrace {
		return m, nil
	}
	k := msg.String()
	if k == "Y" && m.confirmExact {
		m.setFlash("Press a lowercase y to confirm")
		return m, nil
	}
	m.mode = modeBoard
	exact := m.confirmExact
	m.confirmExact = false
	if k == "y" || k == "Y" {
		cmd := m.confirmAction(&m)
		return m, cmd
	}
	if exact {
		m.setFlash("Cancelled")
	}
	return m, nil
}

func (m Model) updateDetail(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q", "i", "$":
		m.mode = modeBoard
		return m, nil
	}
	var cmd tea.Cmd
	m.detail, cmd = m.detail.Update(msg)
	return m, cmd
}
