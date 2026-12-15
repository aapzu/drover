package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/config"
)

const newModelKey = "K"

var modelSuggestions = []string{"opus", "sonnet", "haiku", config.DefaultAgentModel}

func newModelInput() textinput.Model {
	in := textinput.New()
	in.Placeholder = "opus, sonnet, haiku or a model id (tab completes)"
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
		model := strings.TrimSpace(m.modelInput.Value())
		if model == "" {
			m.setFlash("Type a model, or esc to cancel")
			return m, nil
		}
		m.mode = modeBoard
		return m, m.startSession(model)
	}
	var cmd tea.Cmd
	m.modelInput, cmd = m.modelInput.Update(msg)
	return m, cmd
}

// startSession starts a new card in the first column, on model when it is set
// and on the columns' models otherwise.
func (m *Model) startSession(model string) tea.Cmd {
	flash := "Starting a new session…"
	if model != "" {
		flash = "Starting a new session on " + model + "…"
	}
	m.setFlash(flash)
	eng := m.eng
	return func() tea.Msg {
		t, err := eng.NewSessionWithModel(model)
		return sessionStartedMsg{task: t, err: err, snap: eng.Snapshot()}
	}
}
