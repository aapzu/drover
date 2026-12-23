package ui

import (
	"fmt"
	"hash/fnv"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/store"
)

const labelKey = "#"

var labelColors = []lipgloss.Color{"#60a5fa", "#34d399", "#f87171", "#a78bfa", "#fbbf24", "#2dd4bf", "#e879f9", "#94a3b8"}

// labelSwatches are the colors the label settings offer. The extra ones stay out
// of labelColors, whose length decides every label's automatic color.
var labelSwatches = slices.Concat(labelColors, []lipgloss.Color{"#fb923c", "#f472b6"})

// labelColor is the color labelColors in the config pins for label, or one
// picked from its name.
func (m Model) labelColor(label string) lipgloss.Color {
	if c := m.snap.Board.LabelColor(label); c != "" {
		return lipgloss.Color(c)
	}
	h := fnv.New32a()
	h.Write([]byte(strings.ToLower(label)))
	return labelColors[h.Sum32()%uint32(len(labelColors))]
}

func labelChip(label string, color lipgloss.Color) string {
	return lipgloss.NewStyle().Background(color).Foreground(lipgloss.Color("#111827")).Render(" " + label + " ")
}

func (m Model) labelChips(labels []string) string {
	chips := make([]string, len(labels))
	for i, l := range labels {
		chips[i] = labelChip(l, m.labelColor(l))
	}
	return strings.Join(chips, " ")
}

// labelDots is a "●" in each label's color, for cards too small for chips.
func (m Model) labelDots(labels []string) string {
	dots := make([]string, len(labels))
	for i, l := range labels {
		dots[i] = lipgloss.NewStyle().Foreground(m.labelColor(l)).Render("●")
	}
	return strings.Join(dots, "")
}

// boardLabels are the labels on any card and those the config colors, sorted
// and without case duplicates.
func (m Model) boardLabels() []string {
	var all []string
	for _, t := range m.snap.Tasks {
		all = append(all, t.Labels...)
	}
	for name := range m.snap.Board.LabelColors {
		all = append(all, name)
	}
	all = store.NormalizeLabels(all)
	slices.SortFunc(all, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return all
}

func newLabelInput() textinput.Model {
	in := textinput.New()
	in.Placeholder = "type to filter or name a new label"
	in.CharLimit = 50
	in.Prompt = ""
	return in
}

// labelRows are the labels the picker lists for its filter, followed by the
// filter itself when no label has that name.
func (m Model) labelRows() []string {
	query := strings.Join(store.NormalizeLabels([]string{m.labelInput.Value()}), "")
	var rows []string
	for _, l := range m.boardLabels() {
		if containsAllWords(l, query) {
			rows = append(rows, l)
		}
	}
	if query != "" && !store.HasLabel(rows, query) {
		rows = append(rows, query)
	}
	return rows
}

func (m *Model) openLabels(t *store.Task) tea.Cmd {
	m.mode = modeLabels
	m.modalTask = t.ID
	m.labelCur = ""
	m.labelInput.SetValue("")
	return tea.Batch(m.labelInput.Focus(), textinput.Blink)
}

func (m Model) updateLabels(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeBoard
		m.labelInput.Blur()
		return m, nil
	case "up", "ctrl+p":
		m.moveLabelCur(-1)
		return m, nil
	case "down", "ctrl+n":
		m.moveLabelCur(1)
		return m, nil
	case "enter":
		t := m.task(m.modalTask)
		label, ok := m.labelAtCursor()
		if t == nil || !ok {
			return m, nil
		}
		m.labelInput.SetValue("")
		m.labelCur = ""
		cmd := m.toggleEach("Added "+label+" to", "Removed "+label+" from", m.actOn(t), func(c *store.Task) bool {
			return store.HasLabel(c.Labels, label)
		}, func(eng *engine.Engine, busy map[string]op, c *store.Task, on bool, b *batch) tea.Cmd {
			return labelCard(eng, busy, c.ID, c.Number, label, on, b)
		})
		return m, cmd
	}
	var cmd tea.Cmd
	m.labelInput, cmd = m.labelInput.Update(msg)
	return m, cmd
}

// labelCursor is the row of the highlighted label, the first row when it is
// no longer listed, or -1 when the picker lists none. It follows the name, so
// a snapshot that reorders the rows keeps the same label highlighted.
func (m Model) labelCursor(rows []string) int {
	if len(rows) == 0 {
		return -1
	}
	return max(slices.IndexFunc(rows, func(l string) bool { return l == m.labelCur }), 0)
}

func (m Model) labelAtCursor() (string, bool) {
	rows := m.labelRows()
	if i := m.labelCursor(rows); i >= 0 {
		return rows[i], true
	}
	return "", false
}

func (m *Model) moveLabelCur(by int) {
	rows := m.labelRows()
	if i := m.labelCursor(rows); i >= 0 {
		m.labelCur = rows[clamp(i+by, 0, len(rows)-1)]
	}
}

func labelCard(eng *engine.Engine, busy map[string]op, id string, number int, label string, on bool, b *batch) tea.Cmd {
	return runOp(eng, busy, id, op{label: "labelling", number: number, batch: b}, func() actionDoneMsg {
		var err error
		if on {
			_, err = eng.SetLabels(id, []string{label}, nil)
		} else {
			_, err = eng.SetLabels(id, nil, []string{label})
		}
		msg := actionDoneMsg{err: err}
		switch {
		case err == nil && on:
			msg.done = fmt.Sprintf("Added %s to #%d", label, number)
		case err == nil:
			msg.done = fmt.Sprintf("Removed %s from #%d", label, number)
		}
		return msg
	})
}

func (m Model) renderLabelPicker() string {
	t := m.task(m.modalTask)
	if t == nil {
		return ""
	}
	cards := m.actOn(t)
	title := fmt.Sprintf("Labels of #%d", t.Number)
	if len(cards) > 1 {
		title = "Labels of " + countCards(len(cards))
	}
	lines := []string{bold.Render(title), "", "› " + m.labelInput.View(), ""}
	rows := m.labelRows()
	create := len(rows) > 0 && !store.HasLabel(m.boardLabels(), rows[len(rows)-1])
	cur := m.labelCursor(rows)
	if len(rows) == 0 {
		lines = append(lines, dim.Render("No labels yet: type a name and press enter"))
	}
	for i, l := range rows {
		marker := "  "
		if i == cur {
			marker = "▸ "
		}
		n := 0
		for _, c := range cards {
			if store.HasLabel(c.Labels, l) {
				n++
			}
		}
		box := "[ ]"
		switch {
		case n == len(cards):
			box = "[x]"
		case n > 0:
			box = "[-]"
		}
		name := m.labelChips([]string{l})
		if create && i == len(rows)-1 {
			box, name = "[+]", name+dim.Render(" new")
		}
		lines = append(lines, marker+box+" "+name)
	}
	return modalStyle.Render(strings.Join(lines, "\n"))
}
