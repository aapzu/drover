package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/store"
)

const newModelKey = "K"

// The fields of the new card dialog, in tab order.
const (
	fieldAgent = iota
	fieldModel
	fieldLabels
	newCardFields
)

// newCardRows is how many choices a list of the dialog shows at once.
const newCardRows = 6

// newCard is the state of the dialog K opens.
type newCard struct {
	field      int
	agent      string
	model      textinput.Model
	modelCur   string
	labels     []string
	labelInput textinput.Model
	labelCur   string
	// models are each harness's models, once loaded; loading marks those
	// being asked for.
	models  map[string][]string
	loading map[string]bool
}

type agentModelsMsg struct {
	agent  string
	models []string
	err    error
}

func newNewCard() newCard {
	model := textinput.New()
	model.Placeholder = "type to filter or name another model"
	model.CharLimit = 100
	model.Prompt = ""
	labels := textinput.New()
	labels.Placeholder = "type to add a label"
	labels.CharLimit = 50
	labels.Prompt = ""
	return newCard{model: model, labelInput: labels, models: map[string][]string{}, loading: map[string]bool{}}
}

// openNewModel opens the dialog for a new card in the first column.
func (m *Model) openNewModel() tea.Cmd {
	m.mode = modeNewModel
	m.newCard.field = fieldAgent
	m.newCard.labels = nil
	m.newCard.labelInput.SetValue("")
	m.newCard.labelCur = ""
	return m.pickAgent(m.snap.Board.AgentName())
}

// pickAgent selects agent and offers its models, loading them the first time.
func (m *Model) pickAgent(agent string) tea.Cmd {
	c := &m.newCard
	c.agent = agent
	c.model.SetValue("")
	c.modelCur = ""
	cmds := []tea.Cmd{m.focusNewCard()}
	if _, ok := c.models[agent]; !ok && !c.loading[agent] {
		c.loading[agent] = true
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			models, err := harness.For(agent).Models(ctx)
			return agentModelsMsg{agent: agent, models: models, err: err}
		})
	}
	return tea.Batch(cmds...)
}

func (m Model) agentModelsLoaded(msg agentModelsMsg) Model {
	delete(m.newCard.loading, msg.agent)
	// A failed load still lists the board's models; you can type any other.
	m.newCard.models[msg.agent] = msg.models
	return m
}

func (m *Model) focusNewCard() tea.Cmd {
	c := &m.newCard
	c.model.Blur()
	c.labelInput.Blur()
	switch c.field {
	case fieldModel:
		return tea.Batch(c.model.Focus(), textinput.Blink)
	case fieldLabels:
		return tea.Batch(c.labelInput.Focus(), textinput.Blink)
	}
	return nil
}

// agentRows are the harnesses, the board's default first.
func (m Model) agentRows() []string {
	def := m.snap.Board.AgentName()
	return append([]string{def}, slices.DeleteFunc(slices.Clone(harness.Names), func(n string) bool { return n == def })...)
}

// modelRows are the models the dialog offers for the agent and its filter:
// "" for the columns' own, the ones the board names, the agent's, and what
// you typed when it names none of them.
func (m Model) modelRows() []string {
	c := m.newCard
	query := strings.TrimSpace(c.model.Value())
	var rows []string
	if query == "" {
		rows = append(rows, "")
	}
	seen := map[string]bool{}
	for _, model := range append(boardModels(m.snap.Board, c.agent), c.models[c.agent]...) {
		if seen[model] {
			continue
		}
		seen[model] = true
		if containsAllWords(model, query) {
			rows = append(rows, model)
		}
	}
	if query != "" && !slices.Contains(rows, query) {
		rows = append(rows, query)
	}
	return rows
}

// boardModels are the models the board's settings give cards on agent.
func boardModels(b *config.Board, agent string) []string {
	var models []string
	if agent == harness.Claude {
		models = append(models, b.DefaultModel)
		for _, col := range b.Columns {
			models = append(models, col.ModelOverride)
		}
	} else {
		models = append(models, b.Agents[agent].Model)
		for _, col := range b.Columns {
			models = append(models, col.AgentOverrides[agent].Model)
		}
	}
	return slices.DeleteFunc(models, func(s string) bool { return s == "" || s == config.DefaultAgentModel })
}

// labelSuggestions are the board's labels the card doesn't have yet that
// match what you typed, then what you typed when no label has that name.
func (m Model) labelSuggestions() []string {
	c := m.newCard
	query := strings.Join(store.NormalizeLabels([]string{c.labelInput.Value()}), "")
	var rows []string
	for _, l := range m.boardLabels() {
		if !store.HasLabel(c.labels, l) && containsAllWords(l, query) {
			rows = append(rows, l)
		}
	}
	if query != "" && !store.HasLabel(rows, query) && !store.HasLabel(c.labels, query) {
		rows = append(rows, query)
	}
	return rows
}

// modelCursor is the row of the highlighted model, the first when it is no
// longer listed.
func (m Model) modelCursor(rows []string) int {
	return max(slices.Index(rows, m.newCard.modelCur), 0)
}

// suggestionCursor is the highlighted label suggestion: the one you moved to,
// else the first once you type, else none (-1), so enter starts the card.
func (m Model) suggestionCursor(rows []string) int {
	c := m.newCard
	if i := slices.Index(rows, c.labelCur); c.labelCur != "" && i >= 0 {
		return i
	}
	if strings.TrimSpace(c.labelInput.Value()) != "" && len(rows) > 0 {
		return 0
	}
	return -1
}

func (m Model) updateNewModel(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	c := &m.newCard
	switch msg.String() {
	case "esc":
		m.mode = modeBoard
		c.model.Blur()
		c.labelInput.Blur()
		return m, nil
	case "tab", "shift+tab":
		by := 1
		if msg.String() == "shift+tab" {
			by = newCardFields - 1
		}
		c.field = (c.field + by) % newCardFields
		return m, m.focusNewCard()
	case "up", "ctrl+p", "down", "ctrl+n":
		by := 1
		if msg.String() == "up" || msg.String() == "ctrl+p" {
			by = -1
		}
		return m, m.moveNewCard(by)
	case "enter":
		if c.field == fieldLabels {
			rows := m.labelSuggestions()
			if i := m.suggestionCursor(rows); i >= 0 {
				c.labels = append(c.labels, rows[i])
				c.labelInput.SetValue("")
				c.labelCur = ""
				return m, nil
			}
		}
		return m, m.submitNewCard()
	case "backspace":
		if c.field == fieldLabels && c.labelInput.Value() == "" && len(c.labels) > 0 {
			c.labels = c.labels[:len(c.labels)-1]
			return m, nil
		}
	}
	var cmd tea.Cmd
	switch c.field {
	case fieldModel:
		c.model, cmd = c.model.Update(msg)
	case fieldLabels:
		c.labelInput, cmd = c.labelInput.Update(msg)
		// A comma, typed or pasted, ends a label.
		if parts := strings.Split(c.labelInput.Value(), ","); len(parts) > 1 {
			for _, l := range store.NormalizeLabels(parts[:len(parts)-1]) {
				if !store.HasLabel(c.labels, l) {
					c.labels = append(c.labels, l)
				}
			}
			c.labelInput.SetValue(strings.TrimLeft(parts[len(parts)-1], " "))
			c.labelCur = ""
		}
	}
	return m, cmd
}

// moveNewCard moves the focused field's highlight by rows.
func (m *Model) moveNewCard(by int) tea.Cmd {
	c := &m.newCard
	switch c.field {
	case fieldAgent:
		rows := m.agentRows()
		i := clamp(slices.Index(rows, c.agent)+by, 0, len(rows)-1)
		if rows[i] != c.agent {
			return m.pickAgent(rows[i])
		}
	case fieldModel:
		rows := m.modelRows()
		c.modelCur = rows[clamp(m.modelCursor(rows)+by, 0, len(rows)-1)]
	case fieldLabels:
		rows := m.labelSuggestions()
		if len(rows) > 0 {
			c.labelCur = rows[clamp(m.suggestionCursor(rows)+by, 0, len(rows)-1)]
		}
	}
	return nil
}

func (m *Model) submitNewCard() tea.Cmd {
	c := &m.newCard
	rows := m.modelRows()
	opts := engine.NewOptions{Agent: c.agent, Model: rows[m.modelCursor(rows)], Labels: slices.Clone(c.labels)}
	m.mode = modeBoard
	c.model.Blur()
	c.labelInput.Blur()
	return m.startSession(opts)
}

func (m Model) renderNewCard() string {
	c := m.newCard
	heading := func(field int, name string) string {
		if c.field == field {
			return bold.Render(name)
		}
		return muted.Render(name)
	}
	pointer := func(field int, on bool) string {
		if on && c.field == field {
			return "▸ "
		}
		return "  "
	}
	lines := []string{bold.Render("New card"), "", heading(fieldAgent, "Agent")}
	for _, a := range m.agentRows() {
		name := a
		if a == m.snap.Board.AgentName() {
			name += dim.Render("  board default")
		}
		lines = append(lines, pointer(fieldAgent, a == c.agent)+radio(a == c.agent)+" "+name)
	}

	lines = append(lines, "", heading(fieldModel, "Model")+"  › "+c.model.View())
	rows := m.modelRows()
	cur := m.modelCursor(rows)
	first := clamp(cur-newCardRows+1, 0, max(0, len(rows)-newCardRows))
	for i := first; i < min(len(rows), first+newCardRows); i++ {
		name := rows[i]
		switch {
		case name == "":
			name = "default" + dim.Render("  the column's model")
		case !slices.Contains(c.models[c.agent], name) && !slices.Contains(boardModels(m.snap.Board, c.agent), name):
			name += dim.Render("  other")
		}
		lines = append(lines, pointer(fieldModel, i == cur)+radio(i == cur)+" "+name)
	}
	if c.loading[c.agent] {
		lines = append(lines, dim.Render("    loading "+c.agent+"'s models…"))
	} else if n := len(rows) - newCardRows; n > 0 {
		lines = append(lines, dim.Render(fmt.Sprintf("    %d more: type to filter", n)))
	}

	tags := ""
	if len(c.labels) > 0 {
		tags = m.labelChips(c.labels) + " "
	}
	lines = append(lines, "", heading(fieldLabels, "Labels")+"  "+tags+"› "+c.labelInput.View())
	if c.field == fieldLabels {
		suggestions := m.labelSuggestions()
		cur := m.suggestionCursor(suggestions)
		first := clamp(cur-newCardRows+1, 0, max(0, len(suggestions)-newCardRows))
		for i := first; i < min(len(suggestions), first+newCardRows); i++ {
			name := m.labelChips([]string{suggestions[i]})
			if !store.HasLabel(m.boardLabels(), suggestions[i]) {
				name += dim.Render(" new")
			}
			lines = append(lines, pointer(fieldLabels, i == cur)+name)
		}
	}
	return modalStyle.Width(min(64, m.width-4)).Render(strings.Join(lines, "\n"))
}

func radio(on bool) string {
	if on {
		return "●"
	}
	return dim.Render("○")
}

// newCardHint is the footer of the dialog for the focused field.
func (m Model) newCardHint() string {
	switch m.newCard.field {
	case fieldAgent:
		return "↑↓ agent  tab model  enter start  esc cancel"
	case fieldModel:
		return "↑↓ model  type to filter or name one  tab labels  enter start  esc cancel"
	}
	if m.suggestionCursor(m.labelSuggestions()) >= 0 {
		return "↑↓ select  enter or , add  ⌫ remove last  tab agent  esc cancel"
	}
	return "type or ↓ to add a label  ⌫ remove last  enter start  esc cancel"
}

// startSession starts a new card in the first column with opts.
func (m *Model) startSession(opts engine.NewOptions) tea.Cmd {
	flash := "Starting a new session"
	if on := strings.Trim(opts.Agent+" "+opts.Model, " "); on != "" {
		flash += " on " + on
	}
	if len(opts.Labels) > 0 {
		flash += " labelled " + strings.Join(opts.Labels, ", ")
	}
	m.setFlash(flash + "…")
	eng := m.eng
	return func() tea.Msg {
		t, err := eng.NewSessionWith(opts)
		return sessionStartedMsg{task: t, err: err, snap: eng.Snapshot()}
	}
}
