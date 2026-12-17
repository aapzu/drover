package ui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/aapzu/drover/internal/harness"
)

func TestNewCardStartsOnTheDefaults(t *testing.T) {
	m := realModel(t, "a")
	m, _ = update(m, key(newModelKey))
	if m.mode != modeNewModel || m.newCard.agent != "claude" {
		t.Fatalf("mode %v agent %q, want the dialog on the board's agent", m.mode, m.newCard.agent)
	}
	models, _ := harness.For("claude").Models(context.Background())
	m, _ = update(m, agentModelsMsg{agent: "claude", models: models})
	view := ansi.Strip(m.renderNewCard())
	for _, want := range []string{"claude  board default", "codex", "default  the column's model", "opus"} {
		if !strings.Contains(view, want) {
			t.Errorf("dialog lacks %q:\n%s", want, view)
		}
	}
	m, cmd := update(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.mode != modeBoard || cmd == nil || m.flash != "Starting a new session on claude…" {
		t.Errorf("mode %v flash %q cmd nil %v", m.mode, m.flash, cmd == nil)
	}
}

func TestNewCardPicksAgentModelAndLabels(t *testing.T) {
	m := realModel(t, "a")
	if _, err := m.eng.SetLabels(m.current().ID, []string{"bug"}, nil); err != nil {
		t.Fatal(err)
	}
	m, _ = update(m, snapMsg(m.eng.Snapshot()))
	m, _ = update(m, key(newModelKey))
	m, cmd := update(m, tea.KeyMsg{Type: tea.KeyDown})
	if m.newCard.agent != "codex" || cmd == nil || !strings.Contains(ansi.Strip(m.renderNewCard()), "loading codex's models") {
		t.Fatalf("agent %q, want codex with its models loading", m.newCard.agent)
	}
	m, _ = update(m, agentModelsMsg{agent: "codex", models: []string{"gpt-x", "gpt-y"}})
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyTab})
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyDown})
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyDown})
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyTab})
	m, _ = update(m, key("bu"))
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = update(m, key("later,oops"))
	m, _ = update(m, key(","))
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyBackspace})
	if strings.Join(m.newCard.labels, ",") != "bug,later" {
		t.Fatalf("labels %q, want bug completed, later added and oops removed", m.newCard.labels)
	}
	m, cmd = update(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.mode != modeBoard || cmd == nil || m.flash != "Starting a new session on codex gpt-y labelled bug, later…" {
		t.Errorf("mode %v flash %q cmd nil %v", m.mode, m.flash, cmd == nil)
	}
}

func TestNewCardTakesATypedModel(t *testing.T) {
	m := realModel(t, "a")
	m, _ = update(m, key(newModelKey))
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyTab})
	m, _ = update(m, key("claude-opus-9"))
	if view := ansi.Strip(m.renderNewCard()); !strings.Contains(view, "claude-opus-9  other") {
		t.Errorf("the typed model isn't offered:\n%s", view)
	}
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.flash != "Starting a new session on claude claude-opus-9…" {
		t.Errorf("flash %q", m.flash)
	}
}

func TestNewCardEscCancels(t *testing.T) {
	m := realModel(t, "a")
	m, _ = update(m, key(newModelKey))
	m, cmd := update(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.mode != modeBoard || cmd != nil {
		t.Errorf("mode %v cmd nil %v, want the board and nothing started", m.mode, cmd == nil)
	}
}
