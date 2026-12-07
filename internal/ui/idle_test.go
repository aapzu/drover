package ui

import (
	"fmt"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/store"
)

// idleModel is a board of 240 finished cards, 200 of them archived, with
// 28 log lines each: the shape of a long-used project.
func idleModel(tb testing.TB) Model {
	tb.Helper()
	tb.Setenv("XDG_STATE_HOME", tb.TempDir())
	tb.Setenv("XDG_CONFIG_HOME", tb.TempDir())
	root := tb.TempDir()
	state := &store.State{NextNumber: 241}
	for i := range 240 {
		t := &store.Task{ID: fmt.Sprint("t", i), Number: i + 1, Title: fmt.Sprint("card ", i), ColumnID: "done", Archived: i < 200,
			Sessions: map[string]*store.Session{store.MainSession: {Key: store.MainSession, Status: store.StatusExited}}}
		for range 28 {
			t.AddLog("something happened")
		}
		state.Tasks = append(state.Tasks, t)
	}
	if err := state.Save(root); err != nil {
		tb.Fatal(err)
	}
	eng, err := engine.New(root)
	if err != nil {
		tb.Fatal(err)
	}
	m := New(eng)
	m, _ = update(m, tea.WindowSizeMsg{Width: 200, Height: 50})
	return m
}

// idleTick is one tick of the board, with the snapshot it asked for applied.
func idleTick(m Model) Model {
	m, _ = update(m, tickMsg(time.Now()))
	if m.snapBusy {
		m, _ = update(m, snapMsg(m.eng.Snapshot()))
	}
	return m
}

func TestAnIdleTickKeepsTheSnapshot(t *testing.T) {
	m := idleTick(idleModel(t))
	tasks, at := m.snap.Tasks, m.snap.At

	m, _ = update(m, tickMsg(time.Now()))
	if m.snapBusy {
		t.Fatal("an idle tick asked for a snapshot")
	}
	if &m.snap.Tasks[0] != &tasks[0] {
		t.Error("an idle tick replaced the cards")
	}
	if !m.snap.At.After(at) {
		t.Error("an idle tick should move the snapshot's time on, for countdowns")
	}

	m.eng.RenameTask(tasks[239].ID, "renamed")
	m = idleTick(m)
	if got := m.task(tasks[239].ID).Title; got != "renamed" {
		t.Errorf("title = %q after a change, want renamed", got)
	}

	m.snapAsked = time.Now().Add(-snapBackstop)
	if m, _ = update(m, tickMsg(time.Now())); !m.snapBusy {
		t.Error("a tick past the backstop should ask for a snapshot")
	}
}

func BenchmarkIdleTick(b *testing.B) {
	m := idleTick(idleModel(b))
	b.ReportAllocs()
	for b.Loop() {
		m = idleTick(m)
	}
}
