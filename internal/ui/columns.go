package ui

import (
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/aapzu/drover/internal/claude"
	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/harness"
)

// columnOption is a setting of a column the columns view can change.
type columnOption struct {
	name     string
	key      []string
	kind     optKind
	required bool
	values   []string
	get      func(config.Column) any
}

var columnOptions = slices.Concat(baseColumnOptions, columnHarnessOptions(), workflowColumnOptions)

var baseColumnOptions = []columnOption{
	{name: "Name", key: []string{"name"}, kind: optText, required: true,
		get: func(c config.Column) any { return c.Name }},
	{name: "Color", key: []string{"color"}, kind: optText,
		get: func(c config.Column) any { return c.Color }},
	{name: "Permission mode", key: []string{"permissionMode"}, kind: optText, values: claude.PermissionModes(),
		get: func(c config.Column) any { return c.PermissionMode }},
	{name: "Model", key: []string{"modelOverride"}, kind: optText,
		get: func(c config.Column) any { return c.ModelOverride }},
	{name: "Effort", key: []string{"effortOverride"}, kind: optText, values: claude.Efforts,
		get: func(c config.Column) any { return c.EffortOverride }},
}

// columnHarnessOptions are the model and effort for cards on each harness but
// Claude Code, which modelOverride and effortOverride are for.
func columnHarnessOptions() []columnOption {
	var opts []columnOption
	for _, name := range harness.Names[1:] {
		title := harness.For(name).Title()
		opts = append(opts,
			columnOption{name: title + " model", key: []string{"agentOverrides", name, "model"}, kind: optText,
				get: func(c config.Column) any { return c.AgentOverrides[name].Model }},
			columnOption{name: title + " effort", key: []string{"agentOverrides", name, "effort"}, kind: optText,
				get: func(c config.Column) any { return c.AgentOverrides[name].Effort }})
	}
	return opts
}

var workflowColumnOptions = []columnOption{
	{name: "Role", key: []string{"role"}, kind: optChoice, values: []string{"", "done"},
		get: func(c config.Column) any { return c.Role }},
	{name: "Lane", key: []string{"lane"}, kind: optChoice, values: []string{"", config.LaneReview},
		get: func(c config.Column) any { return c.Lane }},
	{name: "Run an agent", key: []string{"autoSpawn"}, kind: optToggle,
		get: func(c config.Column) any { return c.AutoSpawn }},
	{name: "Keep the agent running", key: []string{"keepAgent"}, kind: optToggle,
		get: func(c config.Column) any { return c.KeepAgent }},
	{name: "Opening prompt", key: []string{"automations", "onEnter"}, kind: optPrompt,
		get: func(c config.Column) any { text, _ := openingPrompt(c); return text }},
	{name: "Plan exit target", key: []string{"planExitTarget"}, kind: optColumn,
		get: func(c config.Column) any { return c.PlanExitTarget }},
	{name: "Skip the worktree", key: []string{"noWorktree"}, kind: optToggle,
		get: func(c config.Column) any { return c.NoWorktree }},
}

// path is where the option lives in the column's JSON.
func (o columnOption) path(id string) []string {
	return config.ColumnPath(id, o.key...)
}

// openingPrompt is the message a fresh agent in the column starts with: the
// first onEnter row, when it is an unconditional send_message.
func openingPrompt(c config.Column) (string, bool) {
	rows := c.Automations.OnEnter
	if len(rows) == 0 || !rows[0].OpensAgent() {
		return "", false
	}
	return rows[0].Message, true
}

const openingPromptHint = "Sent to the agent when a card enters this column; a fresh agent starts with it instead of the task prompt"

// columnSourceLayer is the config that holds the columns, and whether it sets
// the option.
func columnSourceLayer(root, id string, opt columnOption) (config.Layer, bool) {
	layer := config.ColumnLayer(root)
	return layer, config.Sets(root, layer, opt.path(id))
}

// columnSources labels where each of the column's settings comes from.
func columnSources(root, id string) []string {
	sources := make([]string, len(columnOptions))
	layer := config.ColumnLayer(root)
	for i, opt := range columnOptions {
		sources[i] = sourceLabel(layer, config.Sets(root, layer, opt.path(id)))
	}
	return sources
}

func (m Model) openColumns() Model {
	cols := m.snap.Board.Columns
	if len(cols) == 0 {
		m.setFlash("No columns to edit")
		return m
	}
	m.columnsFrom, m.mode = m.mode, modeColumns
	m.columnOpen = false
	m.columnEditing = false
	m.columnSel = clamp(m.col, 0, len(cols)-1)
	return m
}

func (m Model) selectedColumn() (config.Column, bool) {
	if m.columnOpen {
		c, _, ok := m.snap.Board.Column(m.columnID)
		return c, ok
	}
	cols := m.snap.Board.Columns
	if m.columnSel < 0 || m.columnSel >= len(cols) {
		return config.Column{}, false
	}
	return cols[m.columnSel], true
}

func (m Model) updateColumns(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	col, ok := m.selectedColumn()
	if !ok {
		if m.columnOpen {
			m.setFlash("The column was removed from the board")
		}
		m.mode = m.columnsFrom
		return m, nil
	}
	if m.columnOpen && !m.columnEditing {
		m.columnSrc = columnSources(m.eng.Root, col.ID)
	}
	if m.columnEditing {
		return m.updateColumnInput(msg, col)
	}
	if !m.columnOpen {
		switch msg.String() {
		case "esc", "q", "O":
			m.mode = m.columnsFrom
		case "up", "k":
			m.columnSel = max(0, m.columnSel-1)
		case "down", "j":
			m.columnSel = min(len(m.snap.Board.Columns)-1, m.columnSel+1)
		case "enter", "right", "l":
			m.columnOpen, m.columnID, m.columnOptSel = true, col.ID, 0
			m.columnSrc = columnSources(m.eng.Root, col.ID)
		}
		return m, nil
	}
	switch msg.String() {
	case "esc", "q", "left", "h":
		m.columnOpen = false
	case "up", "k":
		m.columnOptSel = max(0, m.columnOptSel-1)
	case "down", "j":
		m.columnOptSel = min(len(columnOptions)-1, m.columnOptSel+1)
	case "enter":
		return m.beginColumnEdit(col)
	case "x":
		m, _ = m.resetColumn(col)
	}
	return m, nil
}

func (m Model) beginColumnEdit(col config.Column) (tea.Model, tea.Cmd) {
	opt := columnOptions[m.columnOptSel]
	if opt.kind == optToggle {
		on, _ := opt.get(col).(bool)
		m, _ = m.saveColumn(col, opt, config.ColumnLayer(m.eng.Root), !on)
		return m, nil
	}
	if opt.kind == optChoice {
		current, _ := opt.get(col).(string)
		m, _ = m.saveColumn(col, opt, config.ColumnLayer(m.eng.Root), nextChoice(opt.values, current))
		return m, nil
	}
	m.columnEditing = true
	m.configLayer = config.ColumnLayer(m.eng.Root)
	cmd := m.focusSetting(opt.kind, opt.get(col), openingPromptHint)
	return m, cmd
}

func (m Model) updateColumnInput(msg tea.KeyMsg, col config.Column) (tea.Model, tea.Cmd) {
	opt := columnOptions[m.columnOptSel]
	action, cmd := m.typeSetting(opt.kind, msg)
	switch action {
	case editCancel:
		return m.closeColumnEdit(), nil
	case editSave:
		var saved bool
		if m, saved = m.commitColumn(col, opt); saved {
			m = m.closeColumnEdit()
		}
	}
	return m, cmd
}

func (m Model) closeColumnEdit() Model {
	m.columnEditing = false
	m.blurSetting()
	return m
}

// saveOpeningPrompt sets, adds or, for empty text, removes the column's
// opening prompt row, leaving the other onEnter rows alone.
func (m Model) saveOpeningPrompt(col config.Column, opt columnOption, text string) (Model, bool) {
	rows := slices.Clone(col.Automations.OnEnter)
	_, has := openingPrompt(col)
	switch {
	case text == "" && !has:
		m.setFlash(opt.name + " is not set")
		return m, false
	case text == "":
		rows = rows[1:]
	case has:
		rows[0].Message = text
	default:
		rows = slices.Insert(rows, 0, config.Automation{Name: "Opening prompt", Type: "send_message", Message: text})
	}
	var value any
	if len(rows) > 0 {
		value = rows
	}
	return m.writeColumn(col, opt, config.ColumnLayer(m.eng.Root), value, text == "")
}

// commitColumn saves the typed value and reports whether it was written.
func (m Model) commitColumn(col config.Column, opt columnOption) (Model, bool) {
	text := m.settingText(opt.kind)
	switch {
	case opt.kind == optPrompt:
		return m.saveOpeningPrompt(col, opt, text)
	case text == "" && opt.required:
		m.setFlash(opt.name + " can't be empty")
	case text == "":
		if !config.Sets(m.eng.Root, m.configLayer, opt.path(col.ID)) {
			m.setFlash(fmt.Sprintf("%s is not set in the %s config", opt.name, m.configLayer))
			break
		}
		return m.saveColumn(col, opt, m.configLayer, nil)
	case opt.values != nil && !slices.Contains(opt.values, text):
		m.setFlash(fmt.Sprintf("%s is one of %s", opt.name, strings.Join(opt.values, ", ")))
	default:
		value, err := parseSetting(opt.kind, text, 0)
		if err != nil {
			m.setFlash(opt.name + " " + err.Error())
			break
		}
		return m.saveColumn(col, opt, m.configLayer, value)
	}
	return m, false
}

// resetColumn removes the override the list shows for the selected setting.
func (m Model) resetColumn(col config.Column) (Model, bool) {
	opt := columnOptions[m.columnOptSel]
	if opt.kind == optPrompt {
		return m.saveOpeningPrompt(col, opt, "")
	}
	layer, ok := columnSourceLayer(m.eng.Root, col.ID, opt)
	switch {
	case opt.required:
		m.setFlash(opt.name + " can't be reset")
		return m, false
	case !ok:
		m.setFlash(opt.name + " is already the default")
		return m, false
	}
	return m.saveColumn(col, opt, layer, nil)
}

// saveColumn writes value to the layer, or removes the key when value is nil
// or a zero one, then reloads the board. It reports whether the file changed.
func (m Model) saveColumn(col config.Column, opt columnOption, layer config.Layer, value any) (Model, bool) {
	if value == false || value == "" {
		value = nil
	}
	return m.writeColumn(col, opt, layer, value, value == nil)
}

func (m Model) writeColumn(col config.Column, opt columnOption, layer config.Layer, value any, reset bool) (Model, bool) {
	m, err := m.writeSetting(layer, opt.path(col.ID), value)
	if err != nil {
		m.setFlash("Error: " + err.Error())
		return m, false
	}
	m.columnSrc = columnSources(m.eng.Root, col.ID)
	done := "Saved %s of %s to the %s config"
	if reset {
		done = "Reset %s of %s in the %s config"
	}
	msg := fmt.Sprintf(done, opt.name, col.Name, layer)
	if opt.key[0] == "name" && namedByTargets(m.snap.Board, col.Name) {
		msg += fmt.Sprintf("; planExitTarget or automations still name %q", col.Name)
	}
	m.setFlash(msg)
	return m, true
}

func namedByTargets(b *config.Board, name string) bool {
	if _, ok := b.Find(name); ok {
		return false
	}
	for _, c := range b.Columns {
		targets := []string{c.PlanExitTarget}
		for _, a := range slices.Concat(c.Automations.OnEnter, c.Automations.OnTurnEnd) {
			targets = append(targets, a.TargetColumn)
		}
		if slices.ContainsFunc(targets, func(t string) bool { return strings.EqualFold(t, name) }) {
			return true
		}
	}
	return false
}

func (m Model) columnsHint() string {
	switch {
	case m.columnEditing:
		return editHint(columnOptions[m.columnOptSel].kind, false)
	case m.columnOpen:
		return "↑↓ select  enter change  x reset  esc back"
	}
	return "↑↓ select  enter open  esc close"
}

func (m Model) renderColumns() string {
	width := min(76, m.width-4)
	cols := m.snap.Board.Columns
	if !m.columnOpen {
		lines := []string{bold.Render("Columns"), ""}
		for i, c := range cols {
			prefix, name := "  ", fmt.Sprintf("%-20s", c.Name)
			if i == m.columnSel {
				prefix, name = "▸ ", bold.Render(name)
			}
			lines = append(lines, prefix+name+dim.Render(columnSummary(c)))
		}
		return modalStyle.Width(width).Render(strings.Join(lines, "\n"))
	}
	col, ok := m.selectedColumn()
	if !ok {
		return ""
	}
	var rows []string
	selectedRow := 0
	for i, opt := range columnOptions {
		selected := i == m.columnOptSel
		prefix, name := "  ", fmt.Sprintf("%-26s", opt.name)
		if selected {
			prefix, name = "▸ ", bold.Render(name)
			selectedRow = len(rows)
		}
		value, note := fmt.Sprintf("%-26s", settingValue(opt.kind, opt.get(col), m.snap.Board)), dim.Render(m.columnSrc[i])
		if _, set := openingPrompt(col); !set && opt.kind == optPrompt {
			note = dim.Render(sourceLabel(0, false))
		}
		if selected && m.columnEditing {
			value = m.settingInput(opt.kind)
			note = dim.Render("→ " + m.configLayer.String())
		}
		rows = append(rows, ansi.Truncate(prefix+name+value+"  "+note, width-4, "…"))
		if selected && m.columnEditing {
			rows = append(rows, m.settingBox(opt.kind)...)
		}
	}
	lines := append([]string{bold.Render("Columns › " + col.Name), ""}, m.scrollRows(rows, selectedRow, 3)...)
	lines = append(lines, "", dim.Render("Flows and automations live in the config that holds the columns."))
	return modalStyle.Width(width).Render(strings.Join(lines, "\n"))
}
