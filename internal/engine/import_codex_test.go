package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aapzu/drover/internal/claude"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/store"
)

const codexID = "01a2842d-6a7a-7643-a093-3b2462db746e"

// codexTerminal records a Codex session in root and has ps list a live process
// that runs `codex <args>`. It returns the process, a channel closed once it
// exits and the session's rollout.
func codexTerminal(t *testing.T, root, args string) (proc *os.Process, exited chan struct{}, rollout string) {
	t.Helper()
	dir := filepath.Join(os.Getenv("CODEX_HOME"), "sessions", "2026", "12", "17")
	os.MkdirAll(dir, 0o755)
	rollout = filepath.Join(dir, "rollout-2026-12-17T10-00-00-"+codexID+".jsonl")
	lines := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q,"source":"cli"}}
{"type":"event_msg","payload":{"type":"task_started"}}
{"type":"event_msg","payload":{"type":"user_message","message":"Try Codex"}}
`, codexID, root)
	if err := os.WriteFile(rollout, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sleep", "60")
	cmd.Dir = root
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited = make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	t.Cleanup(func() { cmd.Process.Kill(); <-exited })
	pid := cmd.Process.Pid
	fakePS(t, fmt.Sprintf("kill -0 %d 2>/dev/null && echo '%d 10:00 codex %s'", pid, pid, args))
	return cmd.Process, exited, rollout
}

// fakePS makes ps run script.
func fakePS(t *testing.T, script string) {
	t.Helper()
	bin := filepath.SplitList(os.Getenv("PATH"))[0]
	if err := os.WriteFile(filepath.Join(bin, "ps"), []byte("#!/bin/sh\n"+script+"\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func appendTo(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

func TestImportRunningCodexSessionLifecycle(t *testing.T) {
	root, _ := setupProject(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	proc, exited, rollout := codexTerminal(t, root, "resume "+codexID)
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)

	found, _ := e.DiscoverSessions(40)
	if len(found) != 1 || !found[0].Running || found[0].Agent != harness.Codex {
		t.Fatalf("discover = %+v", found)
	}
	e.ImportSessions(found)
	task := e.Snapshot().Tasks[0]
	s := task.Sessions[store.MainSession]
	if task.Agent != harness.Codex || s.Agent != harness.Codex || s.Status != store.StatusExternal || s.Activity != store.ActivityThinking {
		t.Fatalf("imported card: agent %q, session %+v", task.Agent, s)
	}
	if e.Start(task.ID) == nil {
		t.Fatal("started a second copy of a running Codex session")
	}

	appendTo(t, rollout, `{"type":"event_msg","payload":{"type":"agent_message","message":"All done"}}`)
	appendTo(t, rollout, `{"type":"event_msg","payload":{"type":"task_complete"}}`)
	waitFor(t, e, "the finished turn", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s.Activity == store.ActivityIdle && s.LastReply == "All done"
	})

	proc.Kill()
	<-exited
	waitFor(t, e, "the card's release", func(t *store.Task) bool {
		return t.Sessions[store.MainSession].Status == store.StatusSuspended
	})
}

// importCodex imports the session codexTerminal recorded, running as pid.
func importCodex(t *testing.T, e *Engine, root, rollout string, pid int) *store.Task {
	t.Helper()
	e.ImportSessions([]claude.Found{{
		Agent: harness.Codex, SessionID: codexID, Cwd: root, Title: "t",
		TranscriptPath: rollout, Running: true, PID: pid,
	}})
	return e.taskByID(e.Snapshot().Tasks[0].ID)
}

func TestTakeOverCodexNeedsACertainTerminal(t *testing.T) {
	for _, tt := range []struct {
		name, args string
		stops      bool
	}{
		{"resumed by id", "resume " + codexID, true},
		{"a guess", "resume", false},
		{"no match", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root, _ := setupProject(t)
			t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
			// lsof reports the resolved directory, which the guess matches on.
			root, err := filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatal(err)
			}
			bin := filepath.SplitList(os.Getenv("PATH"))[0]
			if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nsleep 60\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			proc, exited, rollout := codexTerminal(t, root, tt.args)
			if tt.name == "no match" {
				beforeIt := time.Now().Add(-time.Hour)
				os.Chtimes(rollout, beforeIt, beforeIt)
			}
			e, err := New(root)
			if err != nil {
				t.Fatal(err)
			}
			task := importCodex(t, e, root, rollout, proc.Pid)
			if l, ok := e.externalLive(task); ok != (tt.name != "no match") || l.Guess != (tt.name == "a guess") {
				t.Fatalf("externalLive = %+v, %v", l, ok)
			}
			if _, ok := e.ExternalAttach(task.ID); ok {
				t.Error("attached to a terminal outside tmux")
			}

			err = e.TakeOver(task.ID)
			if tt.stops {
				if err != nil {
					t.Fatalf("TakeOver = %v", err)
				}
				select {
				case <-exited:
				case <-time.After(5 * time.Second):
					t.Error("TakeOver left the session's terminal running")
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "quit it there") {
				t.Errorf("TakeOver = %v", err)
			}
			select {
			case <-exited:
				t.Error("TakeOver stopped a terminal that may run something else")
			default:
			}
		})
	}
}

func TestGuessDoesNotHoldASuspendedCodexCard(t *testing.T) {
	root, _ := setupProject(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	proc, _, rollout := codexTerminal(t, root, "resume")
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	task := importCodex(t, e, root, rollout, proc.Pid)
	if e.externalCheck(task) == nil {
		t.Fatal("a session imported while running isn't guarded")
	}
	e.with(func() { task.Sessions[store.MainSession].Status = store.StatusSuspended })
	if err := e.externalCheck(task); err != nil {
		t.Errorf("a guess holds a session that exited: %v", err)
	}
}

func TestReusedPIDReleasesACodexCard(t *testing.T) {
	root, _ := setupProject(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	proc, _, rollout := codexTerminal(t, root, "resume "+codexID)
	fakePS(t, "")
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	importCodex(t, e, root, rollout, proc.Pid)
	for _, fn := range func() []func() { e.mu.Lock(); defer e.mu.Unlock(); return e.pollExternal() }() {
		fn()
	}
	if s := e.Snapshot().Tasks[0].Sessions[store.MainSession]; s.Status != store.StatusSuspended {
		t.Errorf("status = %s; the pid belongs to a process that isn't Codex", s.Status)
	}
}

func TestMirrorExternalFollowsANewConversation(t *testing.T) {
	const nextID = "01a2842d-6a7a-7643-a093-000000000002"
	for _, guess := range []bool{false, true} {
		root, _ := setupProject(t)
		t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
		_, _, rollout := codexTerminal(t, root, "")
		next := strings.Replace(rollout, codexID, nextID, 1)
		if err := os.WriteFile(next, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		e, err := New(root)
		if err != nil {
			t.Fatal(err)
		}
		s := importCodex(t, e, root, rollout, 101).Sessions[store.MainSession]
		e.with(func() {
			e.mirrorExternal(harness.Codex, map[string]claude.Live{nextID: {PID: 101, SessionID: nextID, Cwd: root, Guess: guess}}, func(int) bool { return true })
		})
		wantID, wantPath := nextID, next
		if guess {
			wantID, wantPath = codexID, rollout
		}
		if s.AgentSessionID != wantID || s.TranscriptPath != wantPath {
			t.Errorf("guess %v: session %s at %s, want %s", guess, s.AgentSessionID, s.TranscriptPath, wantID)
		}
	}
}

func TestDiscoverSessionsMixesAgents(t *testing.T) {
	root, _ := setupProject(t)
	claudeDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	codexTerminal(t, root, "")
	fakePS(t, "")
	os.MkdirAll(filepath.Join(claudeDir, "sessions"), 0o755)
	entry, _ := json.Marshal(claude.Live{PID: os.Getpid(), SessionID: "abcdef12-live", Cwd: root})
	os.WriteFile(filepath.Join(claudeDir, "sessions", "1.json"), entry, 0o644)
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	found, _ := e.DiscoverSessions(40)
	if len(found) != 2 || found[0].Agent != harness.Claude || !found[0].Running || found[1].Agent != harness.Codex || found[1].Running {
		t.Fatalf("discover = %+v; want the running Claude session, then the past Codex one", found)
	}
}

func TestMirrorExternalGuess(t *testing.T) {
	root, _ := setupProject(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	s := importCodex(t, e, root, "", 101).Sessions[store.MainSession]
	live := map[string]claude.Live{codexID: {PID: 202, SessionID: codexID, Status: "busy", Guess: true}}

	e.mirrorExternal(harness.Codex, live, func(int) bool { return true })
	if s.PID != 101 || s.Status != store.StatusExternal || s.Activity != store.ActivityThinking {
		t.Fatalf("a guess moved the session off its live terminal: %+v", s)
	}
	e.mirrorExternal(harness.Codex, live, func(pid int) bool { return pid != 101 })
	if s.Status != store.StatusSuspended {
		t.Fatalf("status = %s; a guess at another terminal keeps the card external after its own quit", s.Status)
	}
}
