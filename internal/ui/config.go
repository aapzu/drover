package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/harness"
)

// configOption is a setting the config view can change. A board option lives
// in the config that defines the columns; the others go in the config that
// already sets them, else the global one, or the project one if they are per repo.
type configOption struct {
	name    string
	path    []string
	kind    optKind
	board   bool
	project bool
	min     int
	choices []string
	get     func(*config.Board) any
}

var configOptions = slices.Concat(generalOptions, harnessOptions(), repoOptions, prFlowOptions, reviewFlowOptions)

var generalOptions = []configOption{
	{name: "Auto-name cards", path: []string{"autoName"}, kind: optToggle,
		get: func(b *config.Board) any { return b.AutoName }},
	{name: "Split PRs into cards", path: []string{"splitByPR"}, kind: optToggle,
		get: func(b *config.Board) any { return b.SplitByPR }},
	{name: "Issue tracker", path: []string{"issueTracker"}, kind: optChoice, project: true,
		choices: []string{config.TrackerLinear, config.TrackerGitHub},
		get:     func(b *config.Board) any { return b.Tracker() }},
	{name: "Quick tasks run in", path: []string{"quickWorkdir"}, kind: optChoice, project: true,
		choices: []string{config.QuickWorktree, config.QuickRoot},
		get:     func(b *config.Board) any { return b.QuickDir() }},
	{name: "Include team review requests", path: []string{"teamReviewRequests"}, kind: optToggle,
		get: func(b *config.Board) any { return b.TeamReviewRequests }},
	{name: "Disable update check", path: []string{"disableUpdateCheck"}, kind: optToggle,
		get: func(b *config.Board) any { return b.DisableUpdateCheck }},
	{name: "Max concurrent agents", path: []string{"maxConcurrent"}, kind: optNumber, min: 1,
		get: func(b *config.Board) any { return b.Limit() }},
	{name: "Idle timeout (minutes)", path: []string{"idleTimeoutMinutes"}, kind: optNumber,
		get: func(b *config.Board) any { return b.IdleTimeoutMinutes }},
	{name: "Default base branch", path: []string{"defaultBaseBranch"}, kind: optText, project: true,
		get: func(b *config.Board) any { return b.DefaultBaseBranch }},
	{name: "Worktrees directory", path: []string{"worktreesDir"}, kind: optText, project: true,
		get: func(b *config.Board) any { return b.WorktreesDir }},
	{name: "Notify when a turn ends", path: []string{"notifications", "turnDone"}, kind: optToggle,
		get: func(b *config.Board) any { return b.Notifications.TurnDone }},
	{name: "Notify when an agent needs you", path: []string{"notifications", "needsYou"}, kind: optToggle,
		get: func(b *config.Board) any { return b.Notifications.NeedsYou }},
	{name: "Notify when a plan is ready", path: []string{"notifications", "planReady"}, kind: optToggle,
		get: func(b *config.Board) any { return b.Notifications.PlanReady }},
	{name: "Notify when an agent exits", path: []string{"notifications", "exited"}, kind: optToggle,
		get: func(b *config.Board) any { return b.Notifications.Exited }},
	{name: "Notification cooldown (seconds)", path: []string{"notifications", "cooldownSeconds"}, kind: optNumber,
		get: func(b *config.Board) any { return b.Notifications.CooldownSeconds }},
	{name: "Default permission mode", path: []string{"defaultPermissionMode"}, kind: optText,
		get: func(b *config.Board) any { return b.DefaultPermissionMode }},
	{name: "Default model", path: []string{"defaultModel"}, kind: optText,
		get: func(b *config.Board) any { return b.DefaultModel }},
	{name: "Default agent", path: []string{"defaultAgent"}, kind: optChoice, choices: harness.Names,
		get: func(b *config.Board) any { return b.AgentName() }},
	{name: "Helper agent (titles, checks)", path: []string{"helper", "agent"}, kind: optChoice, choices: harness.Names,
		get: func(b *config.Board) any { return config.HelperOf(b.Helper, b.AgentName(), "").Agent }},
	{name: "Helper model", path: []string{"helper", "model"}, kind: optText,
		get: func(b *config.Board) any { return config.HelperOf(b.Helper, b.AgentName(), "").Model }},
	{name: "Assistant agent", path: []string{"assistant", "agent"}, kind: optChoice, choices: harness.Names,
		get: func(b *config.Board) any { return config.HelperOf(b.Assistant, b.AgentName(), "").Agent }},
	{name: "Assistant model", path: []string{"assistant", "model"}, kind: optText,
		get: func(b *config.Board) any { return config.HelperOf(b.Assistant, b.AgentName(), "").Model }},
}

// harnessOptions are the default model and effort of each harness but Claude
// Code, whose model is defaultModel.
func harnessOptions() []configOption {
	var opts []configOption
	for _, name := range harness.Names[1:] {
		title := harness.For(name).Title()
		opts = append(opts,
			configOption{name: title + " default model", path: []string{"agents", name, "model"}, kind: optText,
				get: func(b *config.Board) any { return b.Agents[name].Model }},
			configOption{name: title + " default effort", path: []string{"agents", name, "effort"}, kind: optText,
				get: func(b *config.Board) any { return b.Agents[name].Effort }})
	}
	return opts
}

var repoOptions = []configOption{
	{name: "Archive Done after", path: []string{"archiveDoneAfter"}, kind: optText,
		get: func(b *config.Board) any { return b.ArchiveDoneAfter }},
	{name: "Init script", path: []string{"initScript"}, kind: optText, project: true,
		get: func(b *config.Board) any { return b.InitScript }},
	{name: "Symlink untracked files", path: []string{"linkUntracked"}, kind: optToggle, project: true,
		get: func(b *config.Board) any { return b.LinkUntracked }},
	{name: "Link only these files", path: []string{"linkFiles"}, kind: optLines, project: true,
		get: func(b *config.Board) any { return b.LinkFiles }},
	{name: "Never link these files", path: []string{"linkExclude"}, kind: optLines, project: true,
		get: func(b *config.Board) any { return b.LinkExclude }},
	{name: "More repos to review", path: []string{"reviewRepos"}, kind: optLines,
		get: func(b *config.Board) any { return b.ReviewRepos }},
	{name: "Assistant plugins", path: []string{"assistantPlugins"}, kind: optLines,
		get: func(b *config.Board) any { return b.AssistantPlugins }},
	{name: "Assistant tools", path: []string{"assistantTools"}, kind: optLines,
		get: func(b *config.Board) any { return b.AssistantTools }},
}

var prFlowOptions = []configOption{
	{name: "Agent asked to open a PR", path: []string{"prFlow", "requested"}, kind: optColumn, board: true,
		get: prFlowText(func(f config.PRFlow) string { return f.Requested })},
	{name: "PR opened", path: []string{"prFlow", "opened"}, kind: optColumn, board: true,
		get: prFlowText(func(f config.PRFlow) string { return f.Opened })},
	{name: "Changes requested", path: []string{"prFlow", "changesRequested"}, kind: optColumn, board: true,
		get: prFlowText(func(f config.PRFlow) string { return f.ChangesRequested })},
	{name: "PR review fix mode", path: []string{"prFlow", "changesRequestedMode"}, kind: optChoice, board: true,
		choices: []string{config.ChangesModePropose, config.ChangesModeFix, config.ChangesModeOff},
		get: func(b *config.Board) any {
			switch {
			case b.PRFlow.Off():
				return config.ChangesModeOff
			case b.PRFlow.Proposes():
				return config.ChangesModePropose
			}
			return config.ChangesModeFix
		}},
	{name: "Changes requested message", path: []string{"prFlow", "changesRequestedMessage"}, kind: optMultiline, board: true,
		get: prFlowText(func(f config.PRFlow) string { return f.ChangesRequestedMessage })},
	{name: "PR merged", path: []string{"prFlow", "merged"}, kind: optColumn, board: true,
		get: prFlowText(func(f config.PRFlow) string { return f.Merged })},
	{name: "PR released", path: []string{"prFlow", "released"}, kind: optColumn, board: true,
		get: prFlowText(func(f config.PRFlow) string { return f.Released })},
	{name: "Release branch", path: []string{"prFlow", "releaseBranch"}, kind: optText, board: true,
		get: prFlowText(func(f config.PRFlow) string { return f.ReleaseBranch })},
}

var reviewFlowOptions = []configOption{
	{name: "Your review requested", path: []string{"reviewFlow", "requested"}, kind: optColumn, board: true,
		get: reviewFlowText(func(f config.ReviewFlow) string { return f.Requested })},
	{name: "Agent's first review done", path: []string{"reviewFlow", "started"}, kind: optColumn, board: true,
		get: reviewFlowText(func(f config.ReviewFlow) string { return f.Started })},
	{name: "You reviewed it", path: []string{"reviewFlow", "reviewed"}, kind: optColumn, board: true,
		get: reviewFlowText(func(f config.ReviewFlow) string { return f.Reviewed })},
	{name: "You approved it", path: []string{"reviewFlow", "approved"}, kind: optColumn, board: true,
		get: reviewFlowText(func(f config.ReviewFlow) string { return f.Approved })},
	{name: "Author pushed after your review", path: []string{"reviewFlow", "updated"}, kind: optColumn, board: true,
		get: reviewFlowText(func(f config.ReviewFlow) string { return f.Updated })},
	{name: "Reviewed PR merged or closed", path: []string{"reviewFlow", "done"}, kind: optColumn, board: true,
		get: reviewFlowText(func(f config.ReviewFlow) string { return f.Done })},
}

// flowHeadings title the options of each flow.
var flowHeadings = map[string]string{
	"prFlow":     "Your PRs",
	"reviewFlow": "PRs you review",
}

func prFlowText(get func(config.PRFlow) string) func(*config.Board) any {
	return func(b *config.Board) any {
		if b.PRFlow == nil {
			return ""
		}
		return get(*b.PRFlow)
	}
}

func reviewFlowText(get func(config.ReviewFlow) string) func(*config.Board) any {
	return func(b *config.Board) any {
		if b.ReviewFlow == nil {
			return ""
		}
		return get(*b.ReviewFlow)
	}
}

func defaultConfigLayer(root string, opt configOption) config.Layer {
	if opt.board {
		if config.Sets(root, config.Project, opt.path[:1]) {
			return config.Project
		}
		return config.ColumnLayer(root)
	}
	if layer, ok := sourceLayer(root, opt); ok {
		return layer
	}
	if opt.project {
		return config.Project
	}
	return config.Global
}

// configText is the value as typed into the prompt.
func configText(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case int:
		return strconv.Itoa(v)
	case []string:
		return strings.Join(v, "\n")
	}
	return ""
}

// configValue is the value as shown in the list.
func configValue(opt configOption, b *config.Board) string {
	return settingValue(opt.kind, opt.get(b), b)
}

// effectiveLayer is the layer whose value of opt counts; false when neither has
// one. A flow comes whole from one layer, even for the keys it leaves out.
func effectiveLayer(root string, opt configOption) (config.Layer, bool) {
	path := opt.path
	if opt.board {
		path = path[:1]
	}
	return firstLayer(func(layer config.Layer) bool { return config.Sets(root, layer, path) })
}

// sourceLayer is the layer that sets opt's value; false when it is the default.
func sourceLayer(root string, opt configOption) (config.Layer, bool) {
	layer, ok := effectiveLayer(root, opt)
	return layer, ok && config.Sets(root, layer, opt.path)
}

// firstLayer is the winning layer among those that set a value; Global and
// false when none does.
func firstLayer(sets func(config.Layer) bool) (config.Layer, bool) {
	for _, layer := range []config.Layer{config.Project, config.Global} {
		if sets(layer) {
			return layer, true
		}
	}
	return config.Global, false
}

// configSource labels where opt's value comes from: project, global or default.
func configSource(root string, opt configOption) string {
	return sourceLabel(sourceLayer(root, opt))
}

func sourceLabel(layer config.Layer, ok bool) string {
	if !ok {
		return "default"
	}
	return layer.String()
}

// configQuery is the committed or in-progress search.
func (m Model) configQuery() string {
	return strings.TrimSpace(m.configFilterInput.Value())
}

// configVisible lists the indices of the options that match the search.
func (m Model) configVisible() []int {
	var visible []int
	for i, opt := range configOptions {
		if containsAllWords(opt.name+" "+strings.Join(opt.path, "."), m.configQuery()) {
			visible = append(visible, i)
		}
	}
	return visible
}

// configStops lists what the selection can rest on: the visible options, then
// the "Columns…" and "Labels…" links unless a search is narrowing the list.
func (m Model) configStops() []int {
	stops := m.configVisible()
	if m.configQuery() == "" {
		stops = append(stops, len(configOptions), len(configOptions)+1)
	}
	return stops
}

// moveConfigSel moves the selection by delta among the stops. A selection that
// isn't one moves to the first stop, so a delta of 0 re-validates it.
func (m Model) moveConfigSel(delta int) Model {
	visible := m.configStops()
	if len(visible) == 0 {
		return m
	}
	pos := slices.Index(visible, m.configSel)
	if pos < 0 {
		m.configSel = visible[0]
		return m
	}
	m.configSel = visible[clamp(pos+delta, 0, len(visible)-1)]
	return m
}

// openConfig shows the settings list with no search.
func (m Model) openConfig() Model {
	m.mode = modeConfig
	m.configSel = 0
	m.configFilterInput.SetValue("")
	m.configFilterInput.Blur()
	m.configSrc = configSources(m.eng.Root)
	return m
}

// configSelVisible reports whether the selected option matches the search. It is
// false when nothing matches, because the selection then stays on a hidden row.
func (m Model) configSelVisible() bool {
	return slices.Contains(m.configVisible(), m.configSel)
}

func (m Model) updateConfig(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.configEditing {
		return m.updateConfigInput(msg)
	}
	if m.configFilterInput.Focused() {
		return m.updateConfigFilter(msg)
	}
	switch msg.String() {
	case "esc":
		if m.configQuery() != "" {
			m.configFilterInput.SetValue("")
			break
		}
		m.mode = modeBoard
	case "q", "o":
		m.mode = modeBoard
	case "/":
		m.configFilterInput.CursorEnd()
		return m, tea.Batch(m.configFilterInput.Focus(), textinput.Blink)
	case "up", "k":
		return m.moveConfigSel(-1), nil
	case "down", "j":
		return m.moveConfigSel(1), nil
	case "enter":
		if m.onColumnsRow() {
			return m.openColumns(), nil
		}
		if m.onLabelsRow() {
			return m.openLabelSettings(), nil
		}
		if m.configSelVisible() {
			return m.beginConfigEdit()
		}
	case "x":
		if !m.onColumnsRow() && m.configSelVisible() {
			return m.resetConfig(), nil
		}
	case "c":
		return m.openColumns(), nil
	case "l":
		return m.openLabelSettings(), nil
	}
	return m, nil
}

// updateConfigFilter narrows the settings as you type. Up and down move
// through the matches, enter keeps the search, esc clears it.
func (m Model) updateConfigFilter(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up":
		return m.moveConfigSel(-1), nil
	case "down":
		return m.moveConfigSel(1), nil
	case "esc":
		m.configFilterInput.SetValue("")
		m.configFilterInput.Blur()
		return m, nil
	case "enter":
		m.configFilterInput.Blur()
		return m, nil
	}
	var cmd tea.Cmd
	m.configFilterInput, cmd = m.configFilterInput.Update(msg)
	return m.moveConfigSel(0), cmd
}

// onColumnsRow reports whether the selection is the "Columns…" link below the
// options, which a search hides.
func (m Model) onColumnsRow() bool {
	return m.configSel == len(configOptions) && m.configQuery() == ""
}

// onLabelsRow is onColumnsRow for the "Labels…" link.
func (m Model) onLabelsRow() bool {
	return m.configSel == len(configOptions)+1 && m.configQuery() == ""
}

func (m Model) beginConfigEdit() (tea.Model, tea.Cmd) {
	opt := configOptions[m.configSel]
	switch opt.kind {
	case optToggle:
		on, _ := opt.get(m.snap.Board).(bool)
		return m.saveConfig(defaultConfigLayer(m.eng.Root, opt), opt, !on), nil
	case optChoice:
		current, _ := opt.get(m.snap.Board).(string)
		return m.saveConfig(defaultConfigLayer(m.eng.Root, opt), opt, nextChoice(opt.choices, current)), nil
	}
	m.configEditing = true
	m.configLayer = defaultConfigLayer(m.eng.Root, opt)
	cmd := m.focusSetting(opt.kind, opt.get(m.snap.Board), "")
	return m, cmd
}

func (m Model) updateConfigInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	opt := configOptions[m.configSel]
	if msg.String() == "tab" {
		m.configLayer = otherLayer(m.configLayer)
		return m, nil
	}
	action, cmd := m.typeSetting(opt.kind, msg)
	switch action {
	case editCancel:
		m.configEditing = false
	case editSave:
		var done bool
		m, done = m.commitConfig(opt)
		m.configEditing = !done
	}
	if !m.configEditing {
		m.blurSetting()
	}
	return m, cmd
}

// commitConfig saves the typed value. An empty prompt removes the key from the
// chosen layer, or says it isn't set there.
func (m Model) commitConfig(opt configOption) (Model, bool) {
	text := m.settingText(opt.kind)
	var value any
	switch {
	case opt.kind == optColumn:
		value = text
	case text == "" && opt.kind == optLines && m.configLayer == config.Project && config.Sets(m.eng.Root, config.Global, opt.path):
		value = []string{}
	case text == "":
		if !config.Sets(m.eng.Root, m.configLayer, opt.path) {
			m.setFlash(fmt.Sprintf("%s is not set in the %s config", opt.name, m.configLayer))
			return m, true
		}
	default:
		var err error
		if value, err = parseSetting(opt.kind, text, opt.min); err != nil {
			m.setFlash(opt.name + " " + err.Error())
			return m, false
		}
	}
	return m.trySaveConfig(m.configLayer, opt, value)
}

// resetConfig removes the override the list shows for the selected option.
func (m Model) resetConfig() Model {
	opt := configOptions[m.configSel]
	layer, ok := sourceLayer(m.eng.Root, opt)
	if !ok {
		m.setFlash(opt.name + " is already the default")
		return m
	}
	return m.saveConfig(layer, opt, nil)
}

// saveConfig writes value to the layer, or removes the key when value is nil,
// then reloads the board and the source labels.
func (m Model) saveConfig(layer config.Layer, opt configOption, value any) Model {
	m, _ = m.trySaveConfig(layer, opt, value)
	return m
}

// trySaveConfig is saveConfig, and reports whether the value was written.
func (m Model) trySaveConfig(layer config.Layer, opt configOption, value any) (Model, bool) {
	m, err := m.writeSetting(layer, opt.path, value)
	if err != nil {
		m.setFlash("Error: " + err.Error())
		return m, false
	}
	m.configSrc = configSources(m.eng.Root)
	done := "Saved %s to the %s config"
	if value == nil {
		done = "Reset %s in the %s config"
	}
	msg := fmt.Sprintf(done, opt.name, layer)
	if src, ok := effectiveLayer(m.eng.Root, opt); value != nil && ok && src != layer {
		msg += fmt.Sprintf(" (overridden by %s)", src)
	}
	m.setFlash(msg)
	return m, true
}

// writeSetting writes value at path in the layer, or removes the key when value
// is nil, then reloads the board.
func (m Model) writeSetting(layer config.Layer, path []string, value any) (Model, error) {
	var err error
	if value == nil {
		err = config.Unset(m.eng.Root, layer, path)
	} else {
		err = config.Set(m.eng.Root, layer, path, value)
	}
	if err != nil {
		return m, err
	}
	m.eng.ReloadBoard()
	m.snap.Board = m.eng.Board()
	return m, nil
}

func otherLayer(layer config.Layer) config.Layer {
	if layer == config.Project {
		return config.Global
	}
	return config.Project
}

// configSources labels where each option's value comes from. It runs when the
// view opens and after each save, so rendering doesn't read the files.
func configSources(root string) []string {
	sources := make([]string, len(configOptions))
	for i, opt := range configOptions {
		sources[i] = configSource(root, opt)
	}
	return sources
}

func (m Model) renderConfig() string {
	width := min(76, m.width-4)
	head := []string{bold.Render("Settings"), ""}
	if query := m.configQuery(); query != "" && !m.configFilterInput.Focused() {
		head = append(head, dim.Render("search: "+query+" (esc clears)"), "")
	}
	var rows []string
	selectedRow := 0
	visible := m.configVisible()
	if len(visible) == 0 {
		rows = append(rows, dim.Render("No matching settings"))
	}
	for n, i := range visible {
		opt := configOptions[i]
		if opt.board && (n == 0 || configOptions[visible[n-1]].path[0] != opt.path[0]) {
			rows = append(rows, "", dim.Render(flowHeadings[opt.path[0]]+", in the config that holds the columns"))
		}
		selected := i == m.configSel
		prefix, name := "  ", fmt.Sprintf("%-32s", opt.name)
		if selected {
			prefix, name = "▸ ", bold.Render(name)
			selectedRow = len(rows)
		}
		value, note := fmt.Sprintf("%-26s", configValue(opt, m.snap.Board)), dim.Render(m.configSrc[i])
		if selected && m.configEditing {
			value = m.settingInput(opt.kind)
			note = dim.Render("→ " + m.configLayer.String())
		}
		rows = append(rows, ansi.Truncate(prefix+name+value+"  "+note, width-4, "…"))
		if selected && m.configEditing {
			rows = append(rows, m.settingBox(opt.kind)...)
		}
	}
	if m.configQuery() == "" {
		link := func(name string, selected bool, n int, noun string) {
			prefix, name := "  ", fmt.Sprintf("%-32s", name)
			if selected {
				prefix, name = "▸ ", bold.Render(name)
				selectedRow = len(rows)
			}
			if n != 1 {
				noun += "s"
			}
			rows = append(rows, prefix+name+fmt.Sprintf("%-26s", fmt.Sprintf("%d %s", n, noun))+"  "+dim.Render("enter"))
		}
		rows = append(rows, "")
		link("Columns…", m.onColumnsRow(), len(m.snap.Board.Columns), "column")
		link("Labels…", m.onLabelsRow(), len(m.boardLabels()), "label")
	}
	foot := dim.Width(width - 4).Render("Flows and automations live in the config that holds the columns.")
	rows = m.scrollRows(rows, selectedRow, len(head)+lipgloss.Height(foot))
	lines := append(head, rows...)
	lines = append(lines, "", foot)
	return modalStyle.Width(width).Render(strings.Join(lines, "\n"))
}

// scrollRows cuts rows to what fits in a modal next to other lines, keeping the
// selected row in view.
func (m Model) scrollRows(rows []string, selected, other int) []string {
	room := max(m.height-7-other, 3)
	if m.height <= 0 || len(rows) <= room {
		return rows
	}
	start := clamp(selected-room/2, 0, len(rows)-room)
	return rows[start : start+room]
}
