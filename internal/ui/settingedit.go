package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/aapzu/drover/internal/config"
)

type optKind int

const (
	optToggle optKind = iota
	optText
	optNumber
	optChoice
	// optPrompt is a column's opening prompt, which lives in its onEnter rows.
	optPrompt
	// optMultiline is text edited in a box.
	optMultiline
	// optLines is a list edited in a box, one entry per line.
	optLines
	// optColumn is a reference to a column, saved as its id.
	optColumn
)

// boxed kinds are edited in the multi-line box, the rest on their own row.
func (k optKind) boxed() bool { return k == optPrompt || k == optMultiline || k == optLines }

type editAction int

const (
	editContinue editAction = iota
	editSave
	editCancel
)

func newConfigBox() textarea.Model {
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.SetHeight(6)
	return ta
}

// focusSetting starts editing v in the input its kind uses.
func (m *Model) focusSetting(kind optKind, v any, placeholder string) tea.Cmd {
	switch {
	case kind.boxed():
		m.configBox.Placeholder = placeholder
		m.configBox.SetValue(configText(v))
		return m.configBox.Focus()
	case kind == optColumn:
		m.configTarget = configText(v)
		if c, ok := m.snap.Board.Find(m.configTarget); ok {
			m.configTarget = c.ID
		}
		return nil
	}
	m.configInput.SetValue(configText(v))
	m.configInput.CursorEnd()
	return m.configInput.Focus()
}

func (m *Model) blurSetting() {
	m.configInput.Blur()
	m.configBox.Blur()
}

// typeSetting passes a key to the input of the setting being edited.
func (m *Model) typeSetting(kind optKind, msg tea.KeyMsg) (editAction, tea.Cmd) {
	save := "enter"
	if kind.boxed() {
		save = "ctrl+s"
	}
	switch msg.String() {
	case "esc":
		return editCancel, nil
	case save:
		return editSave, nil
	}
	var cmd tea.Cmd
	switch {
	case kind.boxed():
		m.configBox, cmd = m.configBox.Update(msg)
	case kind == optColumn:
		switch msg.String() {
		case "left", "h":
			m.stepTarget(-1)
		case "right", "l":
			m.stepTarget(1)
		}
	default:
		m.configInput, cmd = m.configInput.Update(msg)
	}
	return editContinue, cmd
}

// stepTarget picks the next column, or none, for the setting being edited.
func (m *Model) stepTarget(by int) {
	ids := []string{""}
	for _, c := range m.snap.Board.Columns {
		ids = append(ids, c.ID)
	}
	i := max(slices.Index(ids, m.configTarget), 0)
	m.configTarget = ids[(i+by+len(ids))%len(ids)]
}

// settingText is what the input of the setting being edited holds.
func (m Model) settingText(kind optKind) string {
	switch {
	case kind.boxed():
		return strings.TrimSpace(m.configBox.Value())
	case kind == optColumn:
		return m.configTarget
	}
	return strings.TrimSpace(m.configInput.Value())
}

// settingInput is the input as shown on the row of the setting being edited.
func (m Model) settingInput(kind optKind) string {
	switch {
	case kind.boxed():
		return ""
	case kind == optColumn:
		return "‹ " + settingValue(optColumn, m.configTarget, m.snap.Board) + " ›"
	}
	return m.configInput.View()
}

// settingBox is the lines shown under the row of the setting being edited.
func (m Model) settingBox(kind optKind) []string {
	if !kind.boxed() {
		return nil
	}
	return strings.Split("  "+strings.ReplaceAll(m.configBox.View(), "\n", "\n  "), "\n")
}

// editHint names the keys that edit a setting. layers says whether tab picks
// the config to save to.
func editHint(kind optKind, layers bool) string {
	hint := "enter save"
	switch {
	case kind == optLines:
		hint = "one per line  ctrl+s save"
	case kind.boxed():
		hint = "ctrl+s save"
	case kind == optColumn:
		hint = "←→ pick a column  enter save"
	}
	if layers {
		hint += "  tab global / project"
	}
	return hint + "  esc cancel"
}

// nextChoice is the choice after current, or the first one.
func nextChoice(choices []string, current string) string {
	return choices[(slices.Index(choices, current)+1)%len(choices)]
}

// parseSetting is the value of a setting typed as text.
func parseSetting(kind optKind, text string, least int) (any, error) {
	switch kind {
	case optNumber:
		n, err := strconv.Atoi(text)
		if err != nil || n < least {
			return nil, fmt.Errorf("needs a whole number of at least %d", least)
		}
		return n, nil
	case optLines:
		return splitLines(text), nil
	}
	return text, nil
}

// splitLines is the entries of a list typed one per line.
func splitLines(text string) []string {
	var entries []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			entries = append(entries, line)
		}
	}
	return entries
}

// settingValue is a value as shown in a list of settings.
func settingValue(kind optKind, v any, b *config.Board) string {
	switch v := v.(type) {
	case bool:
		if v {
			return "on"
		}
		return "off"
	case []string:
		switch len(v) {
		case 0:
			return "—"
		case 1:
			return ansi.Truncate(v[0], 26, "…")
		}
		return ansi.Truncate(v[0], 18, "…") + " +" + configText(len(v)-1)
	case string:
		if v == "" {
			return "—"
		}
		if c, ok := b.Find(v); ok && kind == optColumn {
			return columnLabel(c)
		}
		if kind.boxed() {
			return firstLine(v, 26)
		}
	}
	return configText(v)
}

// firstLine is the first line of text, marked when there is more of it.
func firstLine(text string, width int) string {
	first, rest, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if rest != "" {
		first += " …"
	}
	return ansi.Truncate(first, width, "…")
}

// columnLabel names a column, telling apart the ones both lanes have, like Done.
func columnLabel(c config.Column) string {
	if c.InReviewLane() {
		return c.Name + " (review)"
	}
	return c.Name
}
