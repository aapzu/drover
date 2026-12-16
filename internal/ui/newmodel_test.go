package ui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestNewModelKeyStartsACardOnTheTypedModel(t *testing.T) {
	m := realModel(t, "a")
	m, _ = update(m, key(newModelKey))
	if m.mode != modeNewModel {
		t.Fatalf("mode %v, want the model prompt", m.mode)
	}
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.mode != modeNewModel {
		t.Error("an empty model closed the prompt")
	}
	m, _ = update(m, key("haiku"))
	m, cmd := update(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.mode != modeBoard || cmd == nil || m.flash != "Starting a new session on haiku…" {
		t.Errorf("mode %v flash %q cmd nil %v, want a session starting on haiku", m.mode, m.flash, cmd == nil)
	}
}

func TestNewModelPromptEscCancels(t *testing.T) {
	m := realModel(t, "a")
	m, _ = update(m, key(newModelKey))
	m, _ = update(m, key("opus"))
	m, cmd := update(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.mode != modeBoard || cmd != nil {
		t.Errorf("mode %v cmd nil %v, want the board and nothing started", m.mode, cmd == nil)
	}
}

func TestParseAgentModel(t *testing.T) {
	for in, want := range map[string][2]string{
		"haiku":              {"", "haiku"},
		"codex":              {"codex", ""},
		" codex:gpt-5.6-sol": {"codex", "gpt-5.6-sol"},
		"claude:opus":        {"claude", "opus"},
		"us.anthropic:x":     {"", "us.anthropic:x"},
	} {
		if agent, model := parseAgentModel(in); agent != want[0] || model != want[1] {
			t.Errorf("parseAgentModel(%q) = %q, %q, want %q, %q", in, agent, model, want[0], want[1])
		}
	}
}
