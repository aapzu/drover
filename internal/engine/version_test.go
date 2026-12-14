package engine

import (
	"testing"
)

func TestVersionChangesOnlyWithTheSnapshot(t *testing.T) {
	e := idleBoard(t, 3)
	e.Tick()
	e.work.Wait()

	v := e.Version()
	if got := e.Snapshot().Version; got != v {
		t.Fatalf("snapshot version = %d, want %d", got, v)
	}
	e.Tick()
	e.work.Wait()
	if e.Version() != v {
		t.Fatal("an idle tick changed the version")
	}

	changes := []struct {
		name string
		fn   func()
	}{
		{"a state change", func() { e.with(func() { e.state.Tasks[0].Title = "renamed" }) }},
		{"a busy step", func() { e.setBusy(e.state.Tasks[0].ID, "creating worktree") }},
		{"a finished busy step", func() { e.setBusy(e.state.Tasks[0].ID, "") }},
		{"a board edit", func() {
			writeBoard(e.Root, []byte(`{"columns":[{"id":"inbox","name":"Inbox"},{"id":"done","name":"Done","role":"done"}]}`))
			e.ReloadBoard()
		}},
	}
	for _, c := range changes {
		v := e.Version()
		c.fn()
		if e.Version() == v {
			t.Errorf("%s didn't change the version", c.name)
		}
	}
}

func TestSnapshotCatchesAChangeWithoutAVersionBump(t *testing.T) {
	e := idleBoard(t, 1)
	e.Snapshot()
	e.mu.Lock()
	e.state.Tasks[0].Title = "renamed"
	e.mu.Unlock()
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	e.Snapshot()
}
