package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aapzu/drover/internal/store"
)

func init() { checkTouched = true }

func statePath(e *Engine) string { return filepath.Join(store.Dir(e.Root), "state.json") }

// idleBoard is a bareEngine with n cards whose agents have stopped, and their
// state saved.
func idleBoard(t testing.TB, n int) *Engine {
	e := bareEngine(t)
	for i := range n {
		card := &store.Task{ID: fmt.Sprint("t", i), Number: i + 1, Title: "card", ColumnID: e.board.FirstColumn().ID, Sessions: map[string]*store.Session{
			store.MainSession: {Key: store.MainSession, Status: store.StatusExited, Tmux: fmt.Sprint("repo-", i)},
		}}
		for range 30 {
			card.AddLog("something happened")
		}
		e.state.Tasks = append(e.state.Tasks, card)
	}
	e.with(func() {})
	return e
}

func TestAnIdleTickDoesNotSave(t *testing.T) {
	e := idleBoard(t, 3)
	os.Remove(statePath(e))

	e.Tick()
	e.work.Wait()
	if exists(statePath(e)) {
		t.Fatal("a tick that changed nothing saved the state")
	}

	e.lastSave = time.Now().Add(-saveBackstop)
	e.Tick()
	e.work.Wait()
	if !exists(statePath(e)) {
		t.Fatal("a tick past the backstop didn't save the state")
	}
}

func TestATickThatChangesTheStateSaves(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	e := idleBoard(t, 1)
	os.Remove(statePath(e))
	s := e.state.Tasks[0].Sessions[store.MainSession]
	s.Status, s.Activity, s.UpdatedAt = store.StatusRunning, store.ActivityThinking, time.Now().Add(-time.Minute)

	e.Tick()
	e.work.Wait()
	saved, err := store.Load(e.Root)
	if err != nil || len(saved.Tasks) != 1 {
		t.Fatalf("state not saved: %v", err)
	}
	if got := saved.Tasks[0].Sessions[store.MainSession].Status; got != store.StatusExited {
		t.Errorf("saved status = %s, want exited", got)
	}
}

func TestAFailedSaveIsRetried(t *testing.T) {
	e := idleBoard(t, 1)
	blocker := filepath.Join(t.TempDir(), "file")
	os.WriteFile(blocker, nil, 0o644)
	state := os.Getenv("XDG_STATE_HOME")
	t.Setenv("XDG_STATE_HOME", blocker)

	e.with(func() { e.state.Tasks[0].Title = "renamed" })
	if n := notice(e); n == "" {
		t.Fatal("no notice for the failed save")
	}

	t.Setenv("XDG_STATE_HOME", state)
	e.track(func() {})
	saved, err := store.Load(e.Root)
	if err != nil || saved.Tasks[0].Title != "renamed" {
		t.Fatalf("the change wasn't saved once saving worked again: %v", err)
	}
}

func TestTrackCatchesAChangeWithoutTouch(t *testing.T) {
	e := idleBoard(t, 1)
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	e.track(func() { e.state.Tasks[0].Title = "renamed" })
}

func TestQuittingSavesChangesMadeAfterTheLastTick(t *testing.T) {
	e := idleBoard(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e.mu.Lock()
	e.state.Tasks[0].Sessions[store.MainSession].Pending = []store.Pending{{Text: "later"}}
	e.touch()
	e.mu.Unlock()

	e.Run(ctx)
	saved, err := store.Load(e.Root)
	if err != nil || len(saved.Tasks[0].Sessions[store.MainSession].Pending) != 1 {
		t.Fatalf("the change was lost on quit: %v", err)
	}
}

func TestABackgroundScanThatFindsNothingDoesNotSave(t *testing.T) {
	e := idleBoard(t, 1)
	transcript := filepath.Join(t.TempDir(), "sid.jsonl")
	os.WriteFile(transcript, []byte(`{"type":"user","message":"still working"}`+"\n"), 0o644)
	s := e.state.Tasks[0].Sessions[store.MainSession]
	s.Status, s.AgentSessionID, s.TranscriptPath, s.Background = store.StatusRunning, "sid", transcript, []string{"b1"}
	e.with(func() {})
	os.Remove(statePath(e))

	scans := e.backgroundScans()
	if len(scans) != 1 {
		t.Fatalf("%d scans, want 1", len(scans))
	}
	scans[0]()
	e.track(func() {})
	if s.BackgroundScan == 0 {
		t.Error("the scan offset didn't move")
	}
	if exists(statePath(e)) {
		t.Error("a scan that found no finished task saved the state")
	}
}

func BenchmarkIdleTick(b *testing.B) {
	checkTouched = false
	b.Cleanup(func() { checkTouched = true })
	e := idleBoard(b, 240)
	b.ResetTimer()
	for b.Loop() {
		e.Tick()
		e.work.Wait()
	}
}

func TestPRChecksLeaveTheSaveToTheNextTick(t *testing.T) {
	mergeGh(t, prView("OPEN", "CLEAN", ""), squashOnly)
	e := boardEngine(t, prFlowBoard)
	card := prCard(e)
	e.with(func() {})
	os.Remove(statePath(e))

	e.refreshPR(card.ID)
	if exists(statePath(e)) {
		t.Fatal("a PR check saved instead of leaving it to the tick")
	}
	e.track(func() {})
	saved, err := store.Load(e.Root)
	if err != nil || saved.Tasks[0].PR.State != "OPEN" {
		t.Fatalf("the PR check's change wasn't saved on the next tick: %v", err)
	}
}
