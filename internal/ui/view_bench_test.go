package ui

import (
	"fmt"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/store"
)

// benchModel is a board with a busy column of grouped cards and a live
// preview, the shape of a real project.
func benchModel(b *testing.B) Model {
	b.Helper()
	return benchBoard(b, testModel(200, 50, 5, 40))
}

// largeBenchModel is a board of 500 cards in 8 columns, most with an open PR
// and some of those in stacks that span columns.
func largeBenchModel(b *testing.B) Model {
	b.Helper()
	src := testModel(200, 50, 8, 0)
	board := src.snap.Board
	board.DefaultBaseBranch = "main"
	board.Columns[7].Role = "done"
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 500 {
		t := &store.Task{
			ID:        fmt.Sprintf("t%d", i),
			Number:    i + 1,
			ColumnID:  board.Columns[i%8].ID,
			Pinned:    i%50 == 7,
			UpdatedAt: at.Add(time.Duration(i*37%500) * time.Minute),
		}
		if i%5 < 3 {
			t.PR = &store.PR{Number: 1000 + i, State: "OPEN", Branch: fmt.Sprintf("feat-%d", i), Base: "main"}
			if i%3 == 0 {
				t.PR.ReviewDecision = "APPROVED"
			}
		}
		src.snap.Tasks = append(src.snap.Tasks, t)
	}
	for stack := range 10 {
		base := "main"
		for j := range 4 {
			pr := src.snap.Tasks[stack*45+j*5].PR
			pr.Branch, pr.Base = fmt.Sprintf("stack-%d-%d", stack, j), base
			base = pr.Branch
		}
	}
	return benchBoard(b, src)
}

func benchBoard(b *testing.B, src Model) Model {
	b.Helper()
	m := realModel(b)
	m, _ = update(m, tea.WindowSizeMsg{Width: 200, Height: 50})
	m.snap = src.snap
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

var benchBoards = []struct {
	name  string
	model func(*testing.B) Model
}{
	{"small", benchModel},
	{"large", largeBenchModel},
}

func BenchmarkView(b *testing.B) {
	for _, board := range benchBoards {
		b.Run(board.name, func(b *testing.B) {
			m := board.model(b)
			b.ResetTimer()
			for range b.N {
				_ = m.View()
			}
		})
	}
}

func BenchmarkMoveSelectionAndView(b *testing.B) {
	for _, board := range benchBoards {
		b.Run(board.name, func(b *testing.B) {
			m := board.model(b)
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
		})
	}
}
