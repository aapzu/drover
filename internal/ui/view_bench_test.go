package ui

import (
	"fmt"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// benchModel is a board with a busy column of grouped cards and a live
// preview, the shape of a real project.
func benchModel(b *testing.B) Model {
	b.Helper()
	m := realModel(b)
	m, _ = update(m, tea.WindowSizeMsg{Width: 200, Height: 50})
	m.snap = testModel(200, 50, 5, 40).snap
	for i, t := range m.snap.Tasks {
		t.Title = fmt.Sprintf("Fix the flaky thing number %d in the billing service", i)
		if i%4 == 1 {
			t.GroupID = m.snap.Tasks[i-1].ID
		}
	}
	id := m.current().ID
	m.snap.Live = map[string]string{id: "sess"}
	m.previewFor, m.previewTxt = id, "agent output\n"
	for range 45 {
		m.previewTxt += "\x1b[32m> reading internal/ui/view.go and thinking about the board\x1b[0m\n"
	}
	return m
}

func BenchmarkView(b *testing.B) {
	m := benchModel(b)
	b.ResetTimer()
	for range b.N {
		_ = m.View()
	}
}

func BenchmarkMoveSelectionAndView(b *testing.B) {
	m := benchModel(b)
	b.ResetTimer()
	for i := range b.N {
		k := tea.KeyDown
		if i%2 == 1 {
			k = tea.KeyUp
		}
		next, _ := m.Update(tea.KeyMsg{Type: k})
		m = next.(Model)
		_ = m.View()
	}
}
