package ui

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/aapzu/drover/internal/claude"
	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/store"
)

var (
	accent     = lipgloss.Color("#8b5cf6")
	dim        = lipgloss.NewStyle().Foreground(lipgloss.Color("#6b7280"))
	bold       = lipgloss.NewStyle().Bold(true)
	activeText = bold.Underline(true)
	thinking   = lipgloss.NewStyle().Foreground(lipgloss.Color("#f59e0b"))
	needsYou   = lipgloss.NewStyle().Foreground(lipgloss.Color("#ef4444")).Bold(true)
	alert      = lipgloss.NewStyle().Foreground(lipgloss.Color("#ef4444"))
	idle       = lipgloss.NewStyle().Foreground(lipgloss.Color("#10b981"))
	muted      = lipgloss.NewStyle().Foreground(lipgloss.Color("#9ca3af"))
	headerBar  = lipgloss.NewStyle().Background(lipgloss.Color("#1f2937")).Foreground(lipgloss.Color("#e5e7eb"))
	cardStyle  = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("#374151")).Padding(0, 1)
	cardActive = cardStyle.Border(lipgloss.DoubleBorder()).BorderForeground(lipgloss.Color("#f9fafb"))
	panelStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("#374151"))
	modalStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accent).Padding(1, 2)
	spinner    = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
)

func (m Model) View() string {
	if m.width == 0 {
		return ""
	}
	m.memo = &frameMemo{groups: map[string]*cardGroup{}}
	m.cards = &boardCache{}
	header := m.renderHeader()
	footer := m.renderFooter()
	bodyHeight := m.height - lipgloss.Height(header) - lipgloss.Height(footer)

	var body string
	switch m.mode {
	case modeForm:
		body = m.place(bodyHeight, m.renderForm())
	case modeHelp:
		body = m.place(bodyHeight, m.renderHelp())
	case modeImport:
		body = m.place(bodyHeight, m.renderImport(bodyHeight))
	case modeDetail, modeUsage, modeChangelog:
		body = panelStyle.Width(m.width - 2).Height(bodyHeight - 2).Render(m.detail.View())
	case modeSchedules:
		body = panelStyle.Width(m.width-2).Height(bodyHeight-2).Padding(0, 1).Render(m.renderSchedules(m.width-6, bodyHeight-2))
	default:
		l := m.layout()
		body = m.renderMain(l)
		if m.drag.kind == dragCard {
			if t := m.task(m.drag.task); t != nil {
				w := min(36, m.width)
				ghost := m.renderCard(t, w, true, false, 0)
				x, y := clamp(m.drag.x-w/2, 0, m.width-w), clamp(m.drag.y-l.bodyY-1, 0, max(0, l.bodyH-1))
				body = overlay(body, ghost, x, y)
				if n := len(m.marked); n > 1 && m.marked[m.drag.task] {
					badge := lipgloss.NewStyle().Foreground(accent).Bold(true).Render(fmt.Sprintf(" +%d ", n-1))
					body = overlay(body, badge, x+w-lipgloss.Width(badge)-2, y)
				}
			}
		}
		switch m.mode {
		case modeMove:
			body = m.place(bodyHeight, m.renderMovePicker())
		case modeLabels:
			body = m.place(bodyHeight, m.renderLabelPicker())
		case modeNewModel:
			body = m.place(bodyHeight, m.renderNewCard())
		case modePalette:
			body = m.place(bodyHeight, m.renderPalette(bodyHeight))
		case modeConfig:
			body = m.place(bodyHeight, m.renderConfig())
		case modeLabelSettings:
			body = m.place(bodyHeight, m.renderLabelSettings())
		case modeColumns:
			body = m.place(bodyHeight, m.renderColumns())
		case modeConfirm:
			body = m.place(bodyHeight, modalStyle.Width(min(70, m.width-4)).Render(m.confirmText))
		case modeReviewLevel:
			body = m.place(bodyHeight, m.renderReviewLevel())
		}
	}
	return lipgloss.JoinVertical(lipgloss.Left, header, body, footer)
}

func (m Model) place(height int, content string) string {
	return lipgloss.Place(m.width, height, lipgloss.Center, lipgloss.Center, content)
}

func (m Model) renderHeader() string {
	var working, waiting, polling, attention, queued int
	for _, t := range m.snap.Tasks {
		for _, s := range t.Sessions {
			if s.Status == store.StatusQueued {
				queued++
			}
			if s.Status != store.StatusRunning && s.Status != store.StatusExternal {
				continue
			}
			switch {
			case s.Activity == store.ActivityPermission || startBlock(s) != "" || s.WaitingForYou():
				attention++
			case s.Activity == store.ActivityIdle && !s.HasBackground():
				if s.Polling() {
					polling++
				} else {
					waiting++
				}
			default:
				working++
			}
		}
	}
	left := bold.Render(" ▦ drover") + "  " + m.eng.ProjectName
	if p := store.Profile(); p != "" {
		left += dim.Render(" · ") + lipgloss.NewStyle().Foreground(accent).Bold(true).Render(p)
	}
	if m.branch != "" {
		left += dim.Render(" on ") + m.branch
	}
	var stats []string
	if working > 0 {
		stats = append(stats, thinking.Render(fmt.Sprintf("%s %d working", spinner[m.frame%len(spinner)], working)))
	}
	if waiting > 0 {
		stats = append(stats, idle.Render(fmt.Sprintf("● %d idle", waiting)))
	}
	if polling > 0 {
		stats = append(stats, idle.Render(fmt.Sprintf("⏲ %d polling", polling)))
	}
	if attention > 0 {
		stats = append(stats, needsYou.Render(fmt.Sprintf("◆ %d need you", attention)))
	}
	if queued > 0 {
		stats = append(stats, muted.Render(fmt.Sprintf("◷ %d queued · %d/%d slots", queued, m.snap.Running, m.snap.MaxConcurrent)))
	}
	if !m.reviewLaneShown() {
		if n := m.laneCards(true); n > 0 {
			stats = append(stats, muted.Render(fmt.Sprintf("◫ %d in review lane (R)", n)))
		}
	}
	if m.mainLaneHidden() {
		if n := m.laneCards(false); n > 0 {
			stats = append(stats, muted.Render(fmt.Sprintf("▤ %d in main lane (X)", n)))
		}
	}
	if m.filter != "" {
		stats = append(stats, bold.Render("filter: "+m.filter)+dim.Render(" (esc clears)"))
	}
	right := strings.Join(stats, "  ") + " "
	gap := max(1, m.width-lipgloss.Width(left)-lipgloss.Width(right))
	// layout assumes a one-row header.
	return headerBar.Width(m.width).Render(ansi.Truncate(left+strings.Repeat(" ", gap)+right, m.width, "…"))
}

func (m Model) renderFooter() string {
	if m.mode == modeSend {
		label := "Send"
		t := m.task(m.modalTask)
		switch targets := m.sendTargets(t); {
		case len(targets) > 1:
			label = fmt.Sprintf("Send to %d agents", len(targets))
		case len(targets) == 1 && m.sendsElsewhere(t):
			label = fmt.Sprintf("Send to #%d", targets[0].Number)
		}
		return " " + bold.Render(label+" ›") + " " + m.sendInput.View()
	}
	if m.mode == modeRename {
		return " " + bold.Render("Rename ›") + " " + m.renameInput.View()
	}
	if m.mode == modeFilter {
		return " " + bold.Render("Filter ›") + " " + m.filterInput.View()
	}
	if m.mode == modeConfig && m.configFilterInput.Focused() {
		return " " + bold.Render("Search ›") + " " + m.configFilterInput.View()
	}
	if m.flash != "" {
		return " " + muted.Render(ansi.Truncate(m.flash, m.width-2, "…"))
	}
	if m.mode == modeBoard {
		return m.boardFooter()
	}
	hints := map[mode]string{
		modePalette:     "↑↓ select  enter run  esc cancel",
		modeLive:        "LIVE: ctrl+q back to board  ctrl+k commands",
		modeAssistant:   "ASSISTANT: ctrl+q hide panel  ctrl+k commands",
		modeQuick:       "QUICK TASKS: ↑↓ select  enter attach  n new  x close  w hide panel  esc back to board",
		modeForm:        "tab switch field  ctrl+s save  esc cancel",
		modeMove:        "↑↓ select  enter move  1-9 jump  any other key cancels",
		modeLabels:      "↑↓ select  type to filter or name a label  enter add or remove  esc done",
		modeConfirm:     "y confirm  any other key cancels",
		modeReviewLevel: "↑↓ select  enter start  1-5 pick  esc cancel",
		modeDetail:      "↑↓ scroll  esc close",
		modeUsage:       "↑↓ scroll  esc close",
		modeChangelog:   "↑↓ scroll  esc close",
		modeSchedules:   "↑↓ select  ←→ window  enter go to card  esc close",
		modeHelp:        "any key closes",
		modeConfig:      "↑↓ select  enter change/open  / search  x reset  c columns  l labels  esc close",
	}
	if m.configEditing {
		hints[modeConfig] = editHint(configOptions[m.configSel].kind, true)
	}
	hints[modeColumns] = m.columnsHint()
	hints[modeLabelSettings] = m.labelSettingsHint()
	hints[modeNewModel] = m.newCardHint()
	if m.assist.full {
		hints[modeAssistant] = "ASSISTANT: ctrl+q exit fullscreen  ctrl+k commands"
	}
	return " " + dim.Render(ansi.Truncate(hints[m.mode], m.width-2, "…"))
}

// boardFooter describes the selected card and its agent's settings, with what
// the merge key would do and the two keys that lead to every other command.
func (m Model) boardFooter() string {
	t := m.current()
	right := m.footerRight(t)
	var parts []string
	if n := len(m.marked); n > 0 {
		parts = append(parts, lipgloss.NewStyle().Foreground(accent).Bold(true).Render(fmt.Sprintf("%d selected", n)))
	}
	if t != nil {
		parts = append(parts, bold.Render(fmt.Sprintf("#%d", t.Number)))
		if s := m.sessionFor(t); s != nil {
			perm := s.PermissionMode
			if s.ModeInherited {
				perm = ""
			}
			agent := harness.For(s.Agent).Name()
			if agent == m.snap.Board.AgentName() {
				agent = ""
			}
			for _, p := range []string{agent, s.Model, s.Effort, perm} {
				if p != "" {
					parts = append(parts, muted.Render(p))
				}
			}
		}
		if ref := m.cardRef(t); ref != "" {
			parts = append(parts, ref)
		}
	}
	left := " " + strings.Join(parts, dim.Render(" · "))
	room := max(0, m.width-lipgloss.Width(right)-1)
	left = ansi.Truncate(left, room, "…")
	gap := max(1, m.width-lipgloss.Width(left)-lipgloss.Width(right))
	return left + strings.Repeat(" ", gap) + right
}

// mergeChip is the hint for the merge key on t, or "" when it does nothing.
func mergeChip(t *store.Task) string {
	if t == nil || t.PR == nil || t.PR.MergeAction.Label() == "" {
		return ""
	}
	return bold.Render(mergeKey) + " " + muted.Render(t.PR.MergeAction.Label())
}

// footerRight is the right end of the board footer for the selected card t.
func (m Model) footerRight(t *store.Task) string {
	right := dim.Render("ctrl+k search · ? help") + " "
	if m.updating {
		right = bold.Render("updating drover…") + dim.Render(" · ") + right
	} else if m.updateTag != "" {
		right = bold.Render(m.updateTag+" available: U") + dim.Render(" · ") + right
	}
	if chip := mergeChip(t); chip != "" {
		right = chip + dim.Render(" · ") + right
	}
	return right
}

// mergeChipSpan is the footer columns, from x up to but not including end,
// that the merge chip fills. ok is false when the chip isn't shown, which
// includes a flash covering the footer and any mode but the board.
func (m Model) mergeChipSpan() (x, end int, ok bool) {
	t := m.current()
	chip := mergeChip(t)
	if chip == "" || m.mode != modeBoard || m.flash != "" {
		return 0, 0, false
	}
	x = m.width - lipgloss.Width(m.footerRight(t))
	return x, x + lipgloss.Width(chip), x >= 0
}

func (m Model) renderMain(l layout) string {
	if l.assistantFull {
		return m.renderAssistant(l.assistantW, l.bodyH)
	}
	main := m.renderBoard(l)
	if l.quickW > 0 {
		main = lipgloss.JoinHorizontal(lipgloss.Top, main, m.renderQuick(l.quickW, l.boardH))
	}
	if l.previewH > 0 {
		main = lipgloss.JoinVertical(lipgloss.Left, main, m.renderPreview(l.previewH))
	}
	if l.assistantW == 0 {
		return main
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, main, m.renderAssistant(l.assistantW, l.bodyH))
}

func (m Model) renderBoard(l layout) string {
	drop := m.dropTarget(l)
	var rows []string
	for k, boxes := range l.rows {
		if k > 0 && l.laneH > 0 {
			rows = append(rows, m.renderLaneDivider(l.columnsW))
		}
		var cols []string
		for _, c := range boxes {
			cols = append(cols, m.renderColumn(c, c.height, c.index == drop))
		}
		row := lipgloss.JoinHorizontal(lipgloss.Top, cols...)
		rows = append(rows, lipgloss.PlaceHorizontal(l.columnsW, lipgloss.Left, row))
	}
	return lipgloss.JoinVertical(lipgloss.Left, rows...)
}

func (m Model) renderLaneDivider(width int) string {
	label := "── review lane "
	style := dim
	if m.drag.kind == dragLane {
		style = lipgloss.NewStyle().Foreground(accent)
	}
	return style.Render(ansi.Truncate(label+strings.Repeat("─", width), width, ""))
}

func columnSummary(c config.Column) string {
	switch {
	case c.IsDone():
		return "finished · archive removes worktree"
	case c.KeepAgent:
		return "agent kept running"
	case !c.AutoSpawn:
		return "agent paused"
	}
	model := c.ModelOverride
	if model == config.DefaultAgentModel {
		model = ""
	}
	parts := []string{}
	for _, p := range []string{c.PermissionMode, model, c.EffortOverride} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if n := len(c.Automations.OnEnter) + len(c.Automations.OnTurnEnd); n > 0 {
		parts = append(parts, fmt.Sprintf("⚡%d", n))
	}
	if len(parts) == 0 {
		return "agent"
	}
	return strings.Join(parts, " · ")
}

func (m Model) renderColumn(box colBox, height int, dropping bool) string {
	i, width := box.index, box.width
	col := m.columns()[i]
	tasks, folded := m.columnCards(i)
	selected := i == m.col
	color := lipgloss.Color(col.Color)
	if col.Color == "" {
		color = lipgloss.Color("#9ca3af")
	}

	inner := width - 2
	nameStyle := lipgloss.NewStyle().Foreground(color).Bold(true).Underline(selected)
	count := fmt.Sprintf(" %d", len(tasks))
	off := m.offBoardIn(col.ID)
	for _, n := range folded {
		off += n
	}
	if off > 0 {
		count += fmt.Sprintf(" +%d", off)
	}
	name := ansi.Truncate(fmt.Sprintf("%d %s", i+1, col.Name), inner-1-len(count), "…")
	note := ""
	if m.prefs.ShowSettings {
		note = columnSummary(col)
	}
	summary := dim.Render(ansi.Truncate(note, inner-1, "…"))
	if dropping {
		nameStyle = nameStyle.Reverse(true)
		summary = lipgloss.NewStyle().Foreground(accent).Bold(true).Render(ansi.Truncate("⤓ drop to move here", inner-1, "…"))
	}
	lines := []string{
		" " + nameStyle.Render(name) + dim.Render(count),
		" " + summary,
	}

	sel := -1
	if selected {
		sel = m.selectedIndex()
	}
	links := m.stackLinks()
	railed := hasStack(tasks, links)
	cardW := inner
	if railed {
		cardW--
	}
	for j := box.first; j < len(tasks) && j < box.first+box.slots; j++ {
		dragged := m.isDragged(tasks[j].ID)
		card := m.renderCard(tasks[j], cardW, selected && j == sel, dragged, folded[tasks[j].ID])
		if railed {
			card = m.railed(card, tasks, j, links)
		}
		lines = append(lines, card)
	}
	if hidden := len(tasks) - (box.first + box.slots); hidden > 0 {
		lines = append(lines, dim.Render(fmt.Sprintf("  +%d more", hidden)))
	}
	return lipgloss.NewStyle().Width(width).Height(height).MaxHeight(height).Padding(0, 1, 0, 0).Render(strings.Join(lines, "\n"))
}

// sessionFor returns the session a card shows: its own, or for a card split
// off a session that opened several PRs, the one its group shares.
func (m Model) sessionFor(t *store.Task) *store.Session {
	return store.Owner(m.snap.Tasks, t).AgentSession()
}

func (m Model) status(t *store.Task) string {
	// The engine's step is more specific than the board's own label.
	what := m.snap.Busy[t.ID]
	if what == "" {
		what = m.busy[t.ID].label
	}
	if what != "" {
		return thinking.Render(spinner[m.frame%len(spinner)] + " " + what + "…")
	}
	s := m.sessionFor(t)
	if s == nil {
		if col, _, _ := m.snap.Board.Column(t.ColumnID); col.IsAgent() {
			return dim.Render("○ not started")
		}
		return ""
	}
	// A group card the agent isn't working for doesn't show the agent's activity
	// unless it sits in an agent column or a keepAgent column.
	driver := store.Driver(m.snap.Tasks, store.Owner(m.snap.Tasks, t))
	if col, _, _ := m.snap.Board.Column(t.ColumnID); driver != t && !col.AutoSpawn && !col.KeepAgent {
		return ""
	}
	switch s.Status {
	case store.StatusQueued:
		return muted.Render(fmt.Sprintf("◷ queued (%d/%d slots busy)", m.snap.Running, m.snap.MaxConcurrent))
	case store.StatusSuspended:
		return dim.Render("⏸ suspended")
	case store.StatusExited:
		return dim.Render("■ exited")
	case store.StatusExternal:
		if s.Activity == store.ActivityThinking {
			return thinking.Render(spinner[m.frame%len(spinner)] + " working elsewhere")
		}
		return idle.Render("↗ idle elsewhere")
	}
	pending := ""
	if len(s.Pending) > 0 {
		pending = dim.Render(fmt.Sprintf(" +%d queued", len(s.Pending)))
	}
	if col, _, ok := m.snap.Board.Column(driver.ColumnID); ok && s.RespawnPending {
		pending += dim.Render(" → " + cmp.Or(m.snap.Board.PermissionMode(col), "default") + " next turn")
	}
	if s.StopPending {
		pending += dim.Render(" → stops after turn")
	}
	if block := startBlock(s); block != "" {
		return needsYou.Render("◆ "+block) + pending
	}
	switch s.Activity {
	case store.ActivityPermission:
		return needsYou.Render("◆ needs you") + pending
	case store.ActivityIdle:
		if s.HasBackground() {
			return thinking.Render("◌ background tasks") + pending
		}
		if s.Polling() {
			return idle.Render(m.pollingLabel(s)) + pending
		}
		if s.WaitingForYou() {
			return needsYou.Render("◆ waiting for you") + pending
		}
		return idle.Render("● idle") + pending
	case store.ActivityStarting:
		return thinking.Render(spinner[m.frame%len(spinner)]+" starting") + pending
	default:
		return thinking.Render(spinner[m.frame%len(spinner)]+" working") + pending
	}
}

// startBlock says what keeps an agent from starting: a question its screen
// asks, or, when it never reported SessionStart, usually a prompt such as the
// folder-trust dialog waiting in its terminal. It is "" for an agent that
// isn't held up.
func startBlock(s *store.Session) string {
	switch {
	case s.Blocked == harness.TrustFolder:
		return "trust folder"
	case s.Blocked == harness.TrustHooks:
		return "trust hooks"
	case s.Status == store.StatusRunning && s.Activity == store.ActivityStarting && time.Since(s.UpdatedAt) > 10*time.Second:
		return "waiting to start"
	}
	return ""
}

// renderCard draws a card exactly Density.cardHeight() rows tall. A dragged
// card is drawn faint where it came from. folded is how many collapsed
// siblings the card stands for.
func (m Model) renderCard(t *store.Task, width int, active, dragged bool, folded int) string {
	content := width - 4
	name := linkPRs(taskTitle(t), m.snap.RepoURL, t.PR)
	title := fmt.Sprintf("#%d %s", t.Number, name)
	if t.Issue != nil {
		title = fmt.Sprintf("#%d %s %s", t.Number, t.Issue.Key, name)
	}
	g := m.groupOf(t)
	sibling := m.isSibling(g, t)
	style := cardStyle
	switch {
	case active:
		style = cardActive
	case sibling:
		style = style.Border(lipgloss.ThickBorder()).BorderForeground(g.color)
	case g != nil:
		style = style.BorderForeground(g.color)
	}
	if m.marked[t.ID] {
		style = style.BorderForeground(accent)
	}
	if dragged {
		style = style.Faint(true).BorderForeground(lipgloss.Color("#1f2937"))
	} else if t.Archived || t.Hidden {
		style = style.Faint(true)
	}
	group := groupMarker(g, t, sibling, folded)
	if t.Pinned {
		group = strings.TrimSpace(muted.Render("⚑") + " " + group)
	}
	if m.prefs.Density == densityCompact {
		status := joinNonEmpty(group, m.status(t), m.labelDots(t.Labels))
		line := ansi.Truncate(title, max(1, content-lipgloss.Width(status)-1), "…")
		if active {
			line = renderAroundLinks(activeText, line)
		}
		if status != "" {
			line += strings.Repeat(" ", max(1, content-lipgloss.Width(line)-lipgloss.Width(status))) + status
		}
		return style.Width(width - 2).Render(ansi.Truncate(line, content, "…"))
	}
	wrapped := strings.Split(ansi.Wordwrap(title, content, " -"), "\n")
	line1 := ansi.Truncate(wrapped[0], content, "…")
	line2 := ""
	if len(wrapped) > 1 {
		line2 = ansi.Truncate(strings.Join(wrapped[1:], " "), content, "…")
	}
	if active {
		line1, line2 = renderAroundLinks(activeText, line1), renderAroundLinks(activeText, line2)
	}
	metaLine := ansi.Truncate(joinNonEmpty(group, m.status(t), m.cardRef(t)), content, "…")
	owner := store.Owner(m.snap.Tasks, t)
	s := owner.AgentSession()
	ctx := contextLabel(s)
	labels := []string{ctx}
	if m.prefs.ShowCost {
		labels = []string{strings.TrimSpace(costLabel(taskCost(owner)) + " " + ctx), ctx}
	}
	for _, u := range labels {
		if u != "" && lipgloss.Width(metaLine)+lipgloss.Width(u)+1 <= content {
			metaLine += strings.Repeat(" ", content-lipgloss.Width(metaLine)-lipgloss.Width(u)) + dim.Render(u)
			break
		}
	}
	lines := []string{line1, line2, metaLine}
	if len(t.Labels) > 0 {
		chips := ansi.Truncate(m.labelChips(t.Labels), content, "…")
		if line2 == "" {
			lines[1] = chips
		} else {
			lines = append(lines, chips)
		}
	}
	lines = append(lines, summaryLine(s, content))
	if m.prefs.Density == densityTall {
		lines = append(lines, replyLines(s, content, 2)...)
	}
	lines = lines[:m.prefs.Density.cardHeight()-2]
	// Width excludes the border, which adds one cell on each side.
	return style.Width(width - 2).Render(strings.Join(lines, "\n"))
}

// joinNonEmpty joins the parts that aren't empty with spaces.
func joinNonEmpty(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), " ")
}

// contextLabel is how full the session's context is, like "42%".
func contextLabel(s *store.Session) string {
	if s == nil {
		return ""
	}
	window := cmp.Or(s.Usage.Window, claude.ContextWindow(s.Usage.Model))
	if window <= 0 || s.Usage.Context <= 0 {
		return ""
	}
	return fmt.Sprintf("%d%%", s.Usage.Context*100/window)
}

var groupColors = []lipgloss.Color{"#22d3ee", "#f472b6", "#a3e635", "#fb923c", "#c084fc", "#facc15"}

// cardGroup is the set of cards that share one agent session.
type cardGroup struct {
	members []*store.Task
	color   lipgloss.Color
}

// frameMemo holds what one View computes repeatedly for every card.
type frameMemo struct {
	current *store.Task
	haveCur bool
	groups  map[string]*cardGroup
}

// groupOf returns the group t belongs to, or nil for a card of its own.
func (m Model) groupOf(t *store.Task) *cardGroup {
	owner := store.Owner(m.snap.Tasks, t)
	if m.memo == nil {
		return m.buildGroup(owner)
	}
	g, ok := m.memo.groups[owner.ID]
	if !ok {
		g = m.buildGroup(owner)
		m.memo.groups[owner.ID] = g
	}
	return g
}

func (m Model) buildGroup(owner *store.Task) *cardGroup {
	members := store.Members(m.snap.Tasks, owner)
	if len(members) < 2 {
		return nil
	}
	var before []string
	for _, task := range m.snap.Tasks {
		if task.GroupID == owner.ID {
			break
		}
		if task.GroupID != "" && !slices.Contains(before, task.GroupID) {
			before = append(before, task.GroupID)
		}
	}
	return &cardGroup{members: members, color: groupColors[len(before)%len(groupColors)]}
}

// groupMarker shows "⧉ 2/3" on cards that share one agent session, in the
// group's color; bold on the siblings of the selected card. A card standing in
// for folded siblings adds "+2".
func groupMarker(g *cardGroup, t *store.Task, sibling bool, folded int) string {
	if g == nil {
		return ""
	}
	pos := slices.Index(g.members, t) + 1
	text := fmt.Sprintf("⧉ %d/%d", pos, len(g.members))
	if folded > 0 {
		text += fmt.Sprintf(" +%d", folded)
	}
	return lipgloss.NewStyle().Foreground(g.color).Bold(sibling).Render(text)
}

// isSibling reports whether t shares a session with the selected card.
func (m Model) isSibling(g *cardGroup, t *store.Task) bool {
	if g == nil {
		return false
	}
	cur := m.frameCurrent()
	return cur != nil && cur != t && slices.Contains(g.members, cur)
}

// frameCurrent is current(), computed once per View.
func (m Model) frameCurrent() *store.Task {
	if m.memo == nil {
		return m.current()
	}
	if !m.memo.haveCur {
		m.memo.current, m.memo.haveCur = m.current(), true
	}
	return m.memo.current
}

var titlePR = regexp.MustCompile(`(?i)\bPR[ -]?(#?(\d+))\b`)

// linkPRs links the PR numbers a title mentions, like "PR 21" or "PR #21", to
// the pull request in the repo at repoURL, or to pr when it has that number.
func linkPRs(title, repoURL string, pr *store.PR) string {
	var b strings.Builder
	end := 0
	for _, loc := range titlePR.FindAllStringSubmatchIndex(title, -1) {
		number := title[loc[4]:loc[5]]
		url := ""
		switch {
		case pr != nil && pr.URL != "" && strconv.Itoa(pr.Number) == number:
			url = pr.URL
		case repoURL != "":
			url = repoURL + "/pull/" + number
		default:
			continue
		}
		b.WriteString(title[end:loc[2]] + ansi.SetHyperlink(url) + title[loc[2]:loc[3]] + ansi.ResetHyperlink())
		end = loc[3]
	}
	return b.String() + title[end:]
}

var hyperlink = regexp.MustCompile("\x1b\\]8;[^\x07\x1b]*(?:\x07|\x1b\\\\)")

// renderAroundLinks renders s in style without splitting its hyperlinks, which
// lipgloss does when it underlines text rune by rune.
func renderAroundLinks(style lipgloss.Style, s string) string {
	var b strings.Builder
	end := 0
	for _, loc := range hyperlink.FindAllStringIndex(s, -1) {
		b.WriteString(style.Render(s[end:loc[0]]) + s[loc[0]:loc[1]])
		end = loc[1]
	}
	return b.String() + style.Render(s[end:])
}

// cardRef is the card's PR, or the branch its agent works on.
func (m Model) cardRef(t *store.Task) string {
	if t.PR != nil {
		ref := fmt.Sprintf("PR #%d", t.PR.Number)
		if t.PR.URL != "" {
			ref = ansi.SetHyperlink(t.PR.URL) + ref + ansi.ResetHyperlink()
		}
		if t.PR.IsReview() {
			ref = "review " + ref
			if t.PR.Author != "" {
				ref += " @" + t.PR.Author
			}
		}
		switch {
		case t.PR.Released:
			ref += " released"
		case t.PR.State != "" && t.PR.State != "OPEN":
			ref += " " + strings.ToLower(t.PR.State)
		}
		if t.PR.Branch != "" {
			ref += " " + t.PR.Branch
		}
		badge := ""
		switch {
		case t.PR.Error != "":
			badge = alert.Render("⚠ gh") + " "
		case t.PR.State != "OPEN":
		case t.PR.Review:
			badge = reviewBadge(t.PR)
		case t.PR.Mergeable == "CONFLICTING":
			badge = conflictsBadge()
		case t.PR.InMergeQueue:
			badge = thinking.Render("⇉ queued") + " "
		case t.PR.AutoMerge:
			badge = thinking.Render("⇢ auto-merge") + " "
		case t.PR.ReviewDecision == "APPROVED":
			badge = idle.Render("✓ approved") + " "
		case t.PR.ReviewDecision == "CHANGES_REQUESTED":
			badge = alert.Render("✗ changes") + " "
		}
		return badge + dim.Render(ref)
	}
	if branch := store.Owner(m.snap.Tasks, t).Branch; branch != "" {
		return dim.Render(branch)
	}
	return ""
}

// reviewBadge shows where your review of a PR stands.
func reviewBadge(pr *store.PR) string {
	switch {
	case pr.ReviewedSHA != "" && pr.HeadSHA != pr.ReviewedSHA:
		return alert.Render("↻ new commits") + " "
	case pr.MyReview == "DISMISSED":
		return alert.Render("✗ approval dismissed") + " "
	case pr.MyReview == "APPROVED" && pr.Mergeable == "CONFLICTING":
		return conflictsBadge()
	case pr.MyReview == "APPROVED":
		return idle.Render("✓ you approved") + " "
	case pr.MyReview == "CHANGES_REQUESTED":
		return alert.Render("✗ you requested changes") + " "
	case pr.MyReview != "":
		return idle.Render("✓ you reviewed") + " "
	}
	return ""
}

func conflictsBadge() string { return alert.Render("⚠ conflicts") + " " }

// summaryLine is the session's one-line summary, or a blank row until it has one.
func summaryLine(s *store.Session, width int) string {
	if s == nil || s.Summary == "" {
		return ""
	}
	return muted.Render(ansi.Truncate(s.Summary, width, "…"))
}

// replyLines is the start of the agent's last reply, padded to n lines.
func replyLines(s *store.Session, width, n int) []string {
	var lines []string
	if s != nil && s.LastReply != "" {
		flat := strings.Join(strings.Fields(ansi.Strip(s.LastReply)), " ")
		lines = strings.Split(ansi.Wordwrap(flat, width, " -"), "\n")
	}
	out := make([]string, n)
	for i := range out {
		if i < len(lines) {
			out[i] = muted.Render(ansi.Truncate(lines[i], width, "…"))
		}
	}
	return out
}

func (m Model) renderPreview(height int) string {
	t := m.current()
	title := " no task selected "
	body := ""
	if t != nil {
		title = fmt.Sprintf(" #%d %s ", t.Number, taskTitle(t))
		txt, scroll := m.previewText(height - 2)
		capture := m.showsCapture(t)
		if capture && m.mode == modeLive {
			txt = paintCursor(txt, m.previewCursor)
		}
		body = selPane{txt: txt, scroll: scroll, sel: m.sel}.body(height - 2)
		if capture {
			if m.previewScroll > 0 {
				title += thinking.Render(fmt.Sprintf("· ↑ %d lines up, scroll down to return ", m.previewScroll))
			} else if m.mode != modeLive {
				title += dim.Render("· tab to type here, enter for full screen ")
			}
		}
	}
	style := panelStyle
	if m.mode == modeLive {
		style = style.BorderForeground(accent)
		title = lipgloss.NewStyle().Foreground(accent).Bold(true).Render(" ● LIVE") + title + dim.Render("· ctrl+q back to board ")
	} else if m.drag.kind == dragPreview {
		style = style.BorderForeground(accent)
	}
	return titledBox(style, title, body, m.boardWidth(), height)
}

// showsCapture reports whether the preview shows t's agent's latest capture.
func (m Model) showsCapture(t *store.Task) bool {
	if s := m.sessionFor(t); s != nil && s.Status == store.StatusExternal {
		return false
	}
	_, ok := m.liveSession(t.ID)
	return ok && m.previewFor == t.ID
}

func titledBox(style lipgloss.Style, title, body string, width, height int) string {
	inner, rows := width-2, max(0, height-2)
	lines := strings.Split(body, "\n")
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, inner, "")
	}
	if len(lines) > rows {
		lines = lines[len(lines)-rows:]
	}
	box := style.Width(inner).Height(rows).Render(strings.Join(lines, "\n"))
	// Draw the title into the top border.
	top, rest, _ := strings.Cut(box, "\n")
	label := ansi.Truncate(title, inner-2, "…")
	top = ansi.Truncate(top, 2, "") + label + ansi.TruncateLeft(top, 2+lipgloss.Width(label), "")
	return top + "\n" + rest
}

// splitCache holds the last two captures split, the preview's and the
// assistant's, which are both drawn on every frame.
var splitCache struct {
	sync.Mutex
	src   [2]string
	lines [2][]string
	next  int
}

// captureLines splits a pane capture into lines, dropping trailing blank ones.
// The result is shared, so callers must not modify it.
func captureLines(s string) []string {
	splitCache.Lock()
	defer splitCache.Unlock()
	if len(s) > 0 {
		for i := range splitCache.src {
			if s == splitCache.src[i] {
				return splitCache.lines[i]
			}
		}
	}
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for len(lines) > 0 && strings.TrimSpace(ansi.Strip(lines[len(lines)-1])) == "" {
		lines = lines[:len(lines)-1]
	}
	i := splitCache.next
	splitCache.src[i], splitCache.lines[i], splitCache.next = s, lines, 1-i
	return lines
}

// previewWindow shows n lines ending scroll lines above the last line with content.
func previewWindow(s string, n, scroll int) string {
	lines := captureLines(s)
	start, end := previewBounds(len(lines), n, scroll)
	return strings.Join(lines[start:end], "\n")
}

// previewBounds is the range of a capture's lines the preview window shows.
func previewBounds(lines, n, scroll int) (int, int) {
	end := clamp(lines-scroll, min(n, lines), lines)
	return max(0, end-n), end
}

// previewText is the text the preview lists for the selected card and how far
// it is scrolled up: the agent's capture, or the note shown when there is
// none, cut to its last n lines like the preview window.
func (m Model) previewText(n int) (string, int) {
	t := m.current()
	if t == nil {
		return "", 0
	}
	if m.showsCapture(t) {
		return m.previewTxt, m.previewScroll
	}
	lines := strings.Split(m.previewNote(t), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n"), 0
}

// expandTabs spells tabs as the four spaces lipgloss draws, so the cells of
// the note match what is on screen.
func expandTabs(s string) string { return strings.ReplaceAll(s, "\t", "    ") }

// previewNote is what the preview says about a card without a capture to show.
func (m Model) previewNote(t *store.Task) string {
	s := m.sessionFor(t)
	if s != nil && s.Status == store.StatusExternal {
		return dim.Render(fmt.Sprintf("Running in another terminal (pid %d); press enter to open it or take it over. Its latest reply:", s.PID)) + "\n\n" + expandTabs(s.LastReply)
	}
	if _, ok := m.liveSession(t.ID); ok {
		return ""
	}
	note := dim.Render("No running agent. Move the card into an agent column, or press r to resume.")
	if s != nil && s.LastReply != "" {
		note += "\n\n" + muted.Render("Last reply:") + "\n" + expandTabs(s.LastReply)
	}
	return note
}

func (m Model) renderForm() string {
	return modalStyle.Width(min(104, m.width-4)).Render(strings.Join([]string{
		bold.Render("Edit task"),
		"",
		muted.Render("Title"),
		m.titleInput.View(),
		"",
		muted.Render("Prompt"),
		m.promptInput.View(),
		"",
		dim.Render("tab: switch field · ctrl+s: save · esc: cancel"),
	}, "\n"))
}

func (m Model) renderMovePicker() string {
	t := m.task(m.modalTask)
	if t == nil {
		return ""
	}
	title, cur := fmt.Sprintf("Move #%d to…", t.Number), m.columnOf(t)
	if len(m.marked) > 0 {
		title, cur = fmt.Sprintf("Move %s to…", countCards(len(m.markedTasks()))), ""
	}
	lines := []string{bold.Render(title), ""}
	for i, c := range m.moveColumns() {
		marker := "  "
		if i == m.moveSel {
			marker = "▸ "
		}
		current := ""
		if c.ID == cur {
			current = dim.Render(" (current)")
		}
		lines = append(lines, fmt.Sprintf("%s%s  %s%s  %s", marker, bold.Render(fmt.Sprint(i+1)), c.Name, current, dim.Render(columnSummary(c))))
	}
	return modalStyle.Render(strings.Join(lines, "\n"))
}

var helpKeys = [][2]string{
	{"ctrl+k", "search cards and run a command"},
	{"←→ / h l", "select column"},
	{"↑↓ / j k, g G", "select card"},
	{"H / L, shift+←→", "move card (or the selected cards) to previous / next column"},
	{"m", "move card (or the selected cards) to a column (↑↓ and enter, or 1-9)"},
	{"space", "select or unselect the card, to act on several cards together"},
	{"shift+↑↓", "extend the selection while moving the cursor"},
	{"ctrl+a", "select every card in the column, or unselect them if all are"},
	{"esc", "clear the selection, or the filter"},
	{"n", "new card with an agent in the first column"},
	{newModelKey, "new card with options: its agent, a model it keeps in every column, and labels (tab switches field)"},
	{newReviewKey, "new card with an agent in the review lane"},
	{"e", "edit title and prompt"},
	{"E", "rename card; suggests a title unless you type"},
	{"x / D", "delete task (branch is kept); acts on all selected cards"},
	{"enter / a", "attach to the agent's terminal, starting it if needed (Ctrl-q returns)"},
	{"tab", "type into the agent from the preview (Ctrl-q returns)"},
	{"s", "send a message to the agent, or to the agent of every selected card"},
	{"r", "start or resume the agent in place; acts on all selected cards"},
	{"S", "suspend the agent (resume later with r); acts on all selected cards"},
	{"c", "open a shell in the card's worktree (Ctrl-q returns)"},
	{quickKey, "show the quick tasks panel and select it; there n starts a quick task, enter attaches, x closes it, w hides the panel"},
	{":", "open and type into the assistant panel (Ctrl-q returns to the board and hides it)"},
	{"N", "start a new assistant conversation"},
	{"Z", "show the assistant panel fullscreen (Ctrl-q or a click on its top border leaves it)"},
	{"/", "filter cards by number, title, branch, label, issue, PR link, author or state (esc clears)"},
	{"u", "update the worktree from its base branch; acts on all selected cards"},
	{mergeKey, "merge the selected cards' PRs, turn auto merge on or off, or approve PRs you review (asks first; the footer says which)"},
	{openPRKey, "open the card's PR in the browser; acts on all selected cards"},
	{"p", "toggle live preview"},
	{"+ / -", "taller / shorter preview"},
	{"< / >", "narrower / wider column"},
	{"[ / ]", "shorter / taller review lane"},
	{"z", "card size: normal, compact, tall with last reply"},
	{"0", "reset layout"},
	{"drag", "select text in the preview or assistant and copy it (double click a word, triple click a line)"},
	{"opt/shift+drag", "select text anywhere (opt on macOS, shift elsewhere)"},
	{"M", "toggle mouse (off lets the terminal select text)"},
	{"i", "task details and automation log"},
	{"$", "usage and cost"},
	{"d", "show or hide each card's estimated cost"},
	{"T", "timeline of the runs agents have scheduled (/loop, ScheduleWakeup, CronCreate)"},
	{"I", "import running Claude Code agents, past sessions, Linear or GitHub issues or PRs to review"},
	{"b", "hide or unhide a card in any column (its worktree and agent are untouched); acts on all selected cards"},
	{"B", "show or hide hidden cards"},
	{"P", "pin or unpin a card to the top of its column; acts on all selected cards"},
	{labelKey, "add or remove labels; acts on all selected cards"},
	{"A", "archive or restore a card in Done; acts on all selected cards"},
	{"C", "archive every card in Done"},
	{"v", "show or hide archived cards"},
	{"f", "fold or unfold this column to one card per session"},
	{"R", "show or hide the review lane (columns with lane \"review\")"},
	{"X", "show only the review lane, or bring the main columns back"},
	{"t", "show or hide column settings under column names"},
	{"o", "change settings in the global and project config (press / there to search)"},
	{"O", "change column settings in the config that holds the columns"},
	{"V", "check GitHub for a newer drover release"},
	{"U", "look up the newest release and install it"},
	{"W", "write the default board to the project config"},
	{"q", "quit (agents keep running in tmux)"},
	{"Q", "suspend every agent and quit, printing claude --resume commands"},
}

var helpMouse = [][2]string{
	{"drag a card", "move it to another column"},
	{"ctrl+click", "select cards to drag together"},
	{"shift+click", "select the block of cards up to it"},
	{"shift+scroll", "extend the selection while moving the cursor"},
	{"double-click", "attach"},
	{"drag column edge", "resize the column"},
	{"drag preview top", "resize the preview"},
	{"drag lane divider", "resize the review lane"},
	{"drag assistant edge", "resize the assistant"},
	{"click preview", "type into the agent"},
	{"click assistant", "type into the assistant"},
}

var helpLive = [][2]string{
	{"ctrl+q", "back to board"},
	{"ctrl+k", "search and run a command"},
	{"mouse wheel", "scroll the agent's history, or page it"},
	{"click", "goes to agents that track the mouse"},
	{"typing", "jumps back to the bottom"},
	{"anything else", "goes to the agent"},
}

// HelpText is the keyboard, mouse and live-mode reference of the help screen as
// plain text.
func HelpText() string {
	var b strings.Builder
	for _, t := range []struct {
		title string
		rows  [][2]string
	}{{"Keys", helpKeys}, {"Mouse", helpMouse}, {"Live mode", helpLive}} {
		fmt.Fprintf(&b, "## %s\n\n", t.title)
		for _, r := range t.rows {
			fmt.Fprintf(&b, "- `%s`: %s\n", r[0], r[1])
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

func (m Model) renderHelp() string {
	section := func(title string, rows [][2]string) string {
		lines := []string{bold.Render(title), ""}
		for _, r := range rows {
			lines = append(lines, fmt.Sprintf("%-18s %s", r[0], muted.Render(r[1])))
		}
		return strings.Join(lines, "\n")
	}
	right := section("Mouse", helpMouse) + "\n\n" + section("Live mode", helpLive)
	body := lipgloss.JoinHorizontal(lipgloss.Top, section("Keys", helpKeys), "    ", right)
	if lipgloss.Width(body)+8 > m.width {
		body = section("Keys", helpKeys) + "\n\n" + right
	}
	footer := dim.Render("Moving a card into an agent column creates its worktree (unless the column has noWorktree)\n" +
		"and starts Claude with that column's permission mode, model and effort, then runs its automations.")
	return modalStyle.Render(body + "\n\n" + footer)
}

// taskTitle stands in for a session that has not been sent a message yet.
func taskTitle(t *store.Task) string {
	if t.Title == "" {
		return "New session"
	}
	return t.Title
}

func (m Model) renderDetail(t *store.Task) string {
	col, _, _ := m.snap.Board.Column(m.columnOf(t))
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", bold.Render(fmt.Sprintf("#%d %s", t.Number, taskTitle(t))))
	field := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s %s\n", muted.Render(fmt.Sprintf("%-10s", k)), v)
		}
	}
	field("Column", col.Name)
	field("Labels", m.labelChips(t.Labels))
	if t.Quick {
		field("Kind", "quick task")
	}
	if t.Issue != nil {
		field("Issue", fmt.Sprintf("%s  %s  %s", t.Issue.Key, t.Issue.State, t.Issue.URL))
	}
	if t.PR != nil {
		field("PR", strings.TrimSpace(fmt.Sprintf("#%d  %s  %s  %s", t.PR.Number, t.PR.State, t.PR.Branch, t.PR.URL)))
		if t.PR.Review && t.PR.Author != "" {
			field("Reviewing", "@"+t.PR.Author)
		}
		if t.PR.AutoMerge {
			field("Auto merge", "on")
		}
	}
	owner := store.Owner(m.snap.Tasks, t)
	field("Branch", owner.Branch)
	field("Base", owner.BaseBranch)
	field("Worktree", owner.WorktreePath)
	field("Created", t.CreatedAt.Format(time.DateTime))
	if t.Prompt != "" {
		fmt.Fprintf(&b, "\n%s\n%s\n", muted.Render("Prompt"), t.Prompt)
	}
	if members := store.Members(m.snap.Tasks, owner); len(members) > 1 {
		fmt.Fprintf(&b, "\n%s\n", muted.Render("Shares its agent with"))
		for _, other := range members {
			if other != t {
				c, _, _ := m.snap.Board.Column(other.ColumnID)
				fmt.Fprintf(&b, "  #%d %s  %s\n", other.Number, other.Title, dim.Render(c.Name))
			}
		}
	}
	if len(owner.Sessions) > 0 {
		fmt.Fprintf(&b, "\n%s\n", muted.Render("Sessions"))
		for key, s := range owner.Sessions {
			fmt.Fprintf(&b, "  %s  %s/%s  %s  tmux:%s\n", key, s.Status, s.Activity, dim.Render(s.AgentSessionID), s.Tmux)
		}
	}
	if runs := m.runsOf(t); len(runs) > 0 {
		fmt.Fprintf(&b, "\n%s\n", muted.Render("Schedules"))
		for _, sc := range runs {
			fmt.Fprintf(&b, "  %s\n", m.scheduleLine(sc, m.width-10))
		}
	}
	if s := m.sessionFor(t); s != nil && s.LastReply != "" {
		fmt.Fprintf(&b, "\n%s\n%s\n", muted.Render("Last reply"), s.LastReply)
	}
	fmt.Fprintf(&b, "\n%s\n", muted.Render("Activity"))
	for i := len(t.Log) - 1; i >= 0; i-- {
		fmt.Fprintf(&b, "  %s  %s\n", dim.Render(t.Log[i].At.Format("01-02 15:04:05")), t.Log[i].Text)
	}
	return lipgloss.NewStyle().Width(m.width - 6).Render(b.String())
}
