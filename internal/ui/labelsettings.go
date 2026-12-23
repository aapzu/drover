package ui

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/store"
)

const (
	labelFieldName = iota
	labelFieldSwatch
	labelFieldCustom
	labelFieldCount
)

type labelSettings struct {
	from mode
	// sel is the selected label's name, so a snapshot that reorders the list
	// keeps the same label selected.
	sel     string
	sources map[string]string

	editing bool
	// label is the one being edited, or "" while adding.
	label       string
	name, color textinput.Model
	field       int
	layer       config.Layer
	pinned      bool

	// confirm is the question a y answers yes to, with the action it runs.
	confirm   string
	onConfirm func(Model) Model
}

func (m Model) openLabelSettings() Model {
	from := modeBoard
	if m.mode == modeConfig {
		from = modeConfig
	}
	m.mode = modeLabelSettings
	m.labelSet = labelSettings{from: from, sources: m.labelSources()}
	return m
}

func labelLayer(root, label string) (config.Layer, bool) {
	for _, layer := range []config.Layer{config.Project, config.Global} {
		if config.SetsLabel(root, layer, label) {
			return layer, true
		}
	}
	return config.Global, false
}

// labelSources says which config pins each label's color. It runs when the view
// opens and after each save, so rendering doesn't read the files.
func (m Model) labelSources() map[string]string {
	sources := map[string]string{}
	for _, l := range m.boardLabels() {
		if layer, ok := labelLayer(m.eng.Root, l); ok {
			sources[strings.ToLower(l)] = layer.String()
		}
	}
	return sources
}

func (m Model) labelUse(label string) (cards, archived int) {
	for _, t := range m.snap.Tasks {
		if !store.HasLabel(t.Labels, label) {
			continue
		}
		cards++
		if t.Archived {
			archived++
		}
	}
	return cards, archived
}

// labelUseText is like "4 cards (1 archived)", or "" for a label on no card.
func (m Model) labelUseText(label string) string {
	cards, archived := m.labelUse(label)
	switch {
	case cards == 0:
		return ""
	case archived == 0:
		return countCards(cards)
	}
	return fmt.Sprintf("%s (%d archived)", countCards(cards), archived)
}

// sharedLabelNote warns that other repos see a change to a globally set label.
func (m Model) sharedLabelNote(label string) string {
	if label == "" || !config.SetsLabel(m.eng.Root, config.Global, label) {
		return ""
	}
	return " It is in the global config, which other repos use too; their cards aren't changed."
}

func (m Model) labelSettingsCursor(labels []string) int {
	return max(slices.Index(labels, m.labelSet.sel), 0)
}

func (m Model) updateLabelSettings(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := &m.labelSet
	if s.confirm != "" {
		action := s.onConfirm
		s.confirm, s.onConfirm = "", nil
		if k := msg.String(); k == "y" || k == "Y" {
			return action(m), nil
		}
		return m, nil
	}
	if s.editing {
		return m.updateLabelForm(msg)
	}
	labels := m.boardLabels()
	cur := m.labelSettingsCursor(labels)
	switch msg.String() {
	case "esc", "q":
		m.mode = s.from
		return m, nil
	case "a":
		return m.editLabel("")
	}
	if len(labels) == 0 {
		return m, nil
	}
	switch msg.String() {
	case "up", "k":
		s.sel = labels[max(cur-1, 0)]
	case "down", "j":
		s.sel = labels[min(cur+1, len(labels)-1)]
	case "enter":
		s.sel = labels[cur]
		return m.editLabel(labels[cur])
	case "x":
		m.askRemoveLabel(labels[cur])
	}
	return m, nil
}

// editLabel opens the form for label, or for a new one when it is "".
func (m Model) editLabel(label string) (tea.Model, tea.Cmd) {
	s := &m.labelSet
	s.editing, s.label, s.field = true, label, labelFieldName
	s.layer, s.pinned = labelLayer(m.eng.Root, label)
	s.name, s.color = textinput.New(), textinput.New()
	s.name.Prompt, s.color.Prompt = "", ""
	s.name.CharLimit, s.color.CharLimit = 50, 20
	s.name.Width, s.color.Width = 40, 20
	s.name.SetValue(label)
	color := m.snap.Board.LabelColor(label)
	if label == "" {
		color = string(labelSwatches[0])
	} else {
		s.color.Placeholder = "automatic"
	}
	s.color.SetValue(color)
	return m, s.name.Focus()
}

func (m Model) updateLabelForm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := &m.labelSet
	switch msg.String() {
	case "esc":
		s.editing = false
		return m, nil
	case "up":
		return m, s.focusField(s.field - 1)
	case "down":
		return m, s.focusField(s.field + 1)
	case "tab":
		if !s.pinned {
			s.layer = otherLayer(s.layer)
		}
		return m, nil
	case "enter":
		return m.submitLabel(), nil
	}
	var cmd tea.Cmd
	switch s.field {
	case labelFieldName:
		s.name, cmd = s.name.Update(msg)
	case labelFieldSwatch:
		switch msg.String() {
		case "left", "h":
			s.pickSwatch(-1)
		case "right", "l":
			s.pickSwatch(1)
		}
	case labelFieldCustom:
		s.color, cmd = s.color.Update(msg)
	}
	return m, cmd
}

func (s *labelSettings) focusField(field int) tea.Cmd {
	s.field = clamp(field, 0, labelFieldCount-1)
	s.name.Blur()
	s.color.Blur()
	switch s.field {
	case labelFieldName:
		return s.name.Focus()
	case labelFieldCustom:
		return s.color.Focus()
	}
	return nil
}

// swatch is the index of the swatch with the form's color, or -1.
func (s *labelSettings) swatch() int {
	color, _ := parseLabelColor(s.color.Value())
	return slices.IndexFunc(labelSwatches, func(c lipgloss.Color) bool { return strings.EqualFold(string(c), color) })
}

func (s *labelSettings) pickSwatch(by int) {
	next := 0
	if i := s.swatch(); i >= 0 {
		next = (i + by + len(labelSwatches)) % len(labelSwatches)
	}
	s.color.SetValue(string(labelSwatches[next]))
	s.color.CursorEnd()
}

// parseLabelColor reads a color typed as #rrggbb, #rgb, r,g,b or an ANSI
// number, and returns it as the config stores it.
func parseLabelColor(text string) (string, error) {
	text = strings.TrimSpace(text)
	if config.ValidColor(text) {
		return text, nil
	}
	errColor := errors.New("Color must be #rrggbb, #rgb, r,g,b or a number 0-255")
	parts := strings.Split(text, ",")
	if len(parts) != 3 {
		return "", errColor
	}
	hex := "#"
	for _, p := range parts {
		n, err := strconv.ParseUint(strings.TrimSpace(p), 10, 8)
		if err != nil {
			return "", errColor
		}
		hex += fmt.Sprintf("%02x", n)
	}
	return hex, nil
}

// submitLabel saves the form, asking first when it renames a label in use.
func (m Model) submitLabel() Model {
	s := &m.labelSet
	name := strings.Join(store.NormalizeLabels([]string{s.name.Value()}), "")
	if name == "" {
		m.setFlash("The label needs a name")
		return m
	}
	if store.HasLabel(m.boardLabels(), name) && !strings.EqualFold(name, s.label) {
		m.setFlash(fmt.Sprintf("There is already a label %s", name))
		return m
	}
	var color string
	// A label without a pinned color can stay that way.
	if s.color.Value() != "" || s.label == "" || s.pinned {
		var err error
		if color, err = parseLabelColor(s.color.Value()); err != nil {
			m.setFlash(err.Error())
			return m
		}
	}
	if use := m.labelUseText(s.label); s.label != "" && name != s.label && use != "" {
		s.confirm = fmt.Sprintf("⚠ Rename %s to %s on %s?%s", s.label, name, use, m.sharedLabelNote(s.label))
		s.onConfirm = func(m Model) Model { return m.saveLabel(name, color) }
		return m
	}
	return m.saveLabel(name, color)
}

// saveLabel writes the form's label to the config, then to the cards, so a
// config that can't be written leaves the cards alone.
func (m Model) saveLabel(name, color string) Model {
	s := &m.labelSet
	label := s.label
	if label == "" {
		label = name
	}
	if color != "" && color != m.snap.Board.LabelColor(label) {
		if err := config.SetLabelColor(m.eng.Root, s.layer, label, color); err != nil {
			m.setFlash("Error: " + err.Error())
			return m
		}
	}
	if name != label {
		if err := config.RenameLabel(m.eng.Root, label, name); err != nil {
			m.reloadLabels()
			m.setFlash("Error: " + err.Error())
			return m
		}
		m.eng.RenameLabel(label, name)
	}
	s.editing, s.sel = false, name
	m.reloadLabels()
	m.setFlash("Saved label " + name)
	return m
}

func (m *Model) askRemoveLabel(label string) {
	s := &m.labelSet
	s.sel = label
	s.confirm = fmt.Sprintf("Remove %s?", label)
	if use := m.labelUseText(label); use != "" {
		s.confirm = fmt.Sprintf("⚠ %s is in use on %s. Remove it from all of them?", label, use)
	}
	s.confirm += m.sharedLabelNote(label)
	s.onConfirm = func(m Model) Model { return m.removeLabel(label) }
}

func (m Model) removeLabel(label string) Model {
	if err := config.RemoveLabel(m.eng.Root, label); err != nil {
		m.reloadLabels()
		m.setFlash("Error: " + err.Error())
		return m
	}
	m.eng.RemoveLabel(label)
	labels := m.boardLabels()
	if i := slices.Index(labels, label); i+1 < len(labels) {
		m.labelSet.sel = labels[i+1]
	} else if i > 0 {
		m.labelSet.sel = labels[i-1]
	}
	m.reloadLabels()
	m.setFlash("Removed label " + label)
	return m
}

func (m *Model) reloadLabels() {
	m.eng.ReloadBoard()
	m.applySnap(m.eng.Snapshot())
	m.labelSet.sources = m.labelSources()
}

func (m Model) labelSettingsHint() string {
	s := m.labelSet
	switch {
	case s.confirm != "":
		return "y confirm  any other key cancels"
	case s.editing && s.pinned:
		return "↑↓ field  ←→ pick color  enter save  esc cancel"
	case s.editing:
		return "↑↓ field  ←→ pick color  tab global / project  enter save  esc cancel"
	}
	return "↑↓ select  a add  enter edit  x remove  esc close"
}

func (m Model) renderLabelSettings() string {
	s := m.labelSet
	width := min(76, m.width-4)
	box := modalStyle.Width(width)
	if s.confirm != "" {
		return box.Render(s.confirm + " (y/N)")
	}
	if s.editing {
		return box.Render(m.renderLabelForm(width - 4))
	}
	labels := m.boardLabels()
	cur := m.labelSettingsCursor(labels)
	var rows []string
	for i, l := range labels {
		prefix := "  "
		if i == cur {
			prefix = "▸ "
		}
		source, ok := s.sources[strings.ToLower(l)]
		if !ok {
			source = "automatic"
		}
		color := m.labelColor(l)
		chip := labelChip(ansi.Truncate(l, 26, "…"), color)
		chip += strings.Repeat(" ", max(0, 30-lipgloss.Width(chip)))
		cards, _ := m.labelUse(l)
		row := fmt.Sprintf("%s%s%-9s %s", prefix, chip, string(color), dim.Render(fmt.Sprintf("%-10s %s", source, countCards(cards))))
		rows = append(rows, ansi.Truncate(row, width-4, "…"))
	}
	if len(rows) == 0 {
		rows = []string{dim.Render("No labels yet: press a to add one")}
	}
	lines := append([]string{bold.Render("Labels"), ""}, m.scrollRows(rows, cur, 2)...)
	return box.Render(strings.Join(lines, "\n"))
}

func (m Model) renderLabelForm(width int) string {
	s := m.labelSet
	title, name := "Labels › new", strings.TrimSpace(s.name.Value())
	if s.label != "" {
		title = "Labels › " + s.label
	}
	lines := []string{bold.Render(ansi.Truncate(title, width, "…")), ""}
	if use := m.labelUseText(s.label); s.label != "" && use != "" {
		warning := fmt.Sprintf("⚠ In use on %s. Changes apply to all of them.", use)
		if s.sources[strings.ToLower(s.label)] == config.Global.String() {
			warning += " Other repos use its global color too."
		}
		lines = append(lines, lipgloss.NewStyle().Foreground(lipgloss.Color("#fbbf24")).Width(width).Render(warning), "")
	}
	field := func(i int, name, value string) {
		prefix, name := "  ", fmt.Sprintf("%-9s", name)
		if i == s.field {
			prefix, name = "▸ ", bold.Render(name)
		}
		lines = append(lines, ansi.Truncate(prefix+name+value, width, "…"))
	}
	var swatches strings.Builder
	picked := s.swatch()
	for i, c := range labelSwatches {
		block := lipgloss.NewStyle().Foreground(c).Render("■")
		if i == picked {
			swatches.WriteString("[" + block + "]")
		} else {
			swatches.WriteString(" " + block + " ")
		}
	}
	field(labelFieldName, "Name", s.name.View())
	field(labelFieldSwatch, "Color", swatches.String())
	field(labelFieldCustom, "Custom", s.color.View())
	lines = append(lines, dim.Render("           #rrggbb, #rgb, r,g,b or 0-255"), "")
	preview := dim.Render("not a color")
	switch color, err := parseLabelColor(s.color.Value()); {
	case err == nil:
		preview = labelChip(name, lipgloss.Color(color)) + "  " + dim.Render("→ "+s.layer.String())
	case s.color.Value() == "" && !s.pinned && s.label != "":
		preview = labelChip(name, m.labelColor(name)) + "  " + dim.Render("automatic")
	}
	field(-1, "Preview", preview)
	return strings.Join(lines, "\n")
}
