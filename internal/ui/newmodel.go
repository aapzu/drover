package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/store"
)

const newModelKey = "K"

var modelSuggestions = []string{"opus", "sonnet", "haiku", config.DefaultAgentModel, harness.Codex, harness.Codex + ":", harness.Claude + ":"}

func newModelInput() textinput.Model {
	in := textinput.New()
	in.Placeholder = "the columns' (opus, sonnet, haiku or an id), codex or codex:<model>"
	in.CharLimit = 100
	in.Prompt = ""
	in.ShowSuggestions = true
	in.SetSuggestions(modelSuggestions)
	return in
}

func newLabelsInput() textinput.Model {
	in := textinput.New()
	in.Placeholder = "none (comma-separated)"
	in.CharLimit = 200
	in.Prompt = ""
	in.ShowSuggestions = true
	return in
}

// openNewModel asks for the model and labels of a new card in the first column.
func (m *Model) openNewModel() tea.Cmd {
	m.mode = modeNewModel
	m.modelInput.SetValue("")
	m.newLabels.SetValue("")
	m.labelsFocus = false
	m.newLabels.Blur()
	m.suggestLabels()
	return tea.Batch(m.modelInput.Focus(), textinput.Blink)
}

// newInput is the field of the new card prompt that has the focus.
func (m *Model) newInput() *textinput.Model {
	if m.labelsFocus {
		return &m.newLabels
	}
	return &m.modelInput
}

func (m Model) updateNewModel(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeBoard
		return m, nil
	case "tab", "shift+tab":
		in := m.newInput()
		if s := in.CurrentSuggestion(); msg.String() == "tab" && s != "" && s != in.Value() {
			break
		}
		in.Blur()
		m.labelsFocus = !m.labelsFocus
		return m, m.newInput().Focus()
	case "enter":
		agent, model := parseAgentModel(m.modelInput.Value())
		opts := engine.NewOptions{
			Agent:  agent,
			Model:  model,
			Labels: store.NormalizeLabels(strings.Split(m.newLabels.Value(), ",")),
		}
		if opts.Agent == "" && opts.Model == "" && len(opts.Labels) == 0 {
			m.setFlash("Type a model or labels, or esc to cancel")
			return m, nil
		}
		m.mode = modeBoard
		return m, m.startSession(opts)
	}
	in := m.newInput()
	var cmd tea.Cmd
	*in, cmd = in.Update(msg)
	if m.labelsFocus {
		m.suggestLabels()
	}
	return m, cmd
}

// parseAgentModel reads the K prompt: a harness name, a model, or
// harness:model.
func parseAgentModel(s string) (agent, model string) {
	s = strings.TrimSpace(s)
	if s != "" && harness.Valid(s) {
		return s, ""
	}
	if a, m, ok := strings.Cut(s, ":"); ok && a != "" && harness.Valid(a) {
		return a, strings.TrimSpace(m)
	}
	return "", s
}

// suggestLabels offers the board's labels to complete the last one typed.
func (m *Model) suggestLabels() {
	value := m.newLabels.Value()
	head := ""
	if i := strings.LastIndex(value, ","); i >= 0 {
		rest := value[i+1:]
		head = value[:i+1] + rest[:len(rest)-len(strings.TrimLeft(rest, " "))]
		if rest == "" {
			head += " "
		}
	}
	typed := strings.Split(value, ",")
	done := store.NormalizeLabels(typed[:len(typed)-1])
	var suggestions []string
	for _, l := range m.boardLabels() {
		if !store.HasLabel(done, l) {
			suggestions = append(suggestions, head+l)
		}
	}
	m.newLabels.SetSuggestions(suggestions)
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
