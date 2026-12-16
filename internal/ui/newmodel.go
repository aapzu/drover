package ui

import (
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/harness"
)

const newModelKey = "K"

var modelSuggestions = []string{"opus", "sonnet", "haiku", config.DefaultAgentModel, harness.Codex, harness.Codex + ":", harness.Claude + ":"}

func newModelInput() textinput.Model {
	in := textinput.New()
	in.Placeholder = "opus, sonnet, haiku, a model id, codex or codex:<model> (tab completes)"
	in.CharLimit = 100
	in.Prompt = ""
	in.ShowSuggestions = true
	in.SetSuggestions(modelSuggestions)
	return in
}

// openNewModel asks for the model of a new card in the first column.
func (m *Model) openNewModel() tea.Cmd {
	m.mode = modeNewModel
	m.modelInput.SetValue("")
	return tea.Batch(m.modelInput.Focus(), textinput.Blink)
}

func (m Model) updateNewModel(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeBoard
		return m, nil
	case "enter":
		agent, model := parseAgentModel(m.modelInput.Value())
		if agent == "" && model == "" {
			m.setFlash("Type a model, or esc to cancel")
			return m, nil
		}
		m.mode = modeBoard
		return m, m.startSessionOn(agent, model)
	}
	var cmd tea.Cmd
	m.modelInput, cmd = m.modelInput.Update(msg)
	return m, cmd
}

// parseAgentModel reads the K prompt: a harness name, a model, or
// harness:model.
func parseAgentModel(s string) (agent, model string) {
	s = strings.TrimSpace(s)
	if slices.Contains(harness.Names, s) {
		return s, ""
	}
	if a, m, ok := strings.Cut(s, ":"); ok && slices.Contains(harness.Names, a) {
		return a, strings.TrimSpace(m)
	}
	return "", s
}

// startSession starts a new card in the first column, on model when it is set
// and on the columns' models otherwise.
func (m *Model) startSession(model string) tea.Cmd { return m.startSessionOn("", model) }

// startSessionOn is startSession on harness agent, or the board's default.
func (m *Model) startSessionOn(agent, model string) tea.Cmd {
	on := strings.Trim(agent+" "+model, " ")
	flash := "Starting a new session…"
	if on != "" {
		flash = "Starting a new session on " + on + "…"
	}
	m.setFlash(flash)
	eng := m.eng
	return func() tea.Msg {
		t, err := eng.NewSessionOn(agent, model)
		return sessionStartedMsg{task: t, err: err, snap: eng.Snapshot()}
	}
}
