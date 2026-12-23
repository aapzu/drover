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

	"github.com/aapzu/drover/internal/agent"
	"github.com/aapzu/drover/internal/claude"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/store"
)

const codexID = "01a2842d-6a7a-7643-a093-3b2462db746e"

// codexTerminal records a Codex session in root and has ps list a live process
// that runs `codex <args>`. It returns the process and the session's rollout.
func codexTerminal(t *testing.T, root, args string) (*exec.Cmd, string) {
	t.Helper()
	dir := filepath.Join(os.Getenv("CODEX_HOME"), "sessions", "2026", "12", "17")
	os.MkdirAll(dir, 0o755)
	rollout := filepath.Join(dir, "rollout-2026-12-17T10-00-00-"+codexID+".jsonl")
	lines := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q,"source":"cli"}}
{"type":"event_msg","payload":{"type":"task_started"}}
{"type":"event_msg","payload":{"type":"user_message","message":"Try Codex"}}
`, codexID, root)
	if err := os.WriteFile(rollout, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	proc := exec.Command("sleep", "60")
	proc.Dir = root
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { proc.Process.Kill(); proc.Wait() })
	pid := proc.Process.Pid
	bin, _, _ := strings.Cut(os.Getenv("PATH"), string(os.PathListSeparator))
	ps := fmt.Sprintf("#!/bin/sh\nkill -0 %d 2>/dev/null && echo '%d 10:00 codex %s'\nexit 0\n", pid, pid, args)
	if err := os.WriteFile(filepath.Join(bin, "ps"), []byte(ps), 0o755); err != nil {
		t.Fatal(err)
	}
	return proc, rollout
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
	proc, rollout := codexTerminal(t, root, "resume "+codexID)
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

	proc.Process.Kill()
	proc.Wait()
	waitFor(t, e, "the card's release", func(t *store.Task) bool {
		return t.Sessions[store.MainSession].Status == store.StatusSuspended
	})
}

func TestTakeOverCodexNeedsACertainTerminal(t *testing.T) {
	for _, tt := range []struct {
		name string
		args func() string
		dies bool
	}{
		{"resumed by id", func() string { return "resume " + codexID }, true},
		{"matches no session", func() string { return "resume 01a2842d-0000-7643-a093-3b2462db746e" }, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root, _ := setupProject(t)
			t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
			proc, rollout := codexTerminal(t, root, tt.args())
			e, err := New(root)
			if err != nil {
				t.Fatal(err)
			}
			e.ImportSessions([]claude.Found{{
				Agent: harness.Codex, SessionID: codexID, Cwd: root, Title: "t",
				TranscriptPath: rollout, Running: true, PID: proc.Process.Pid,
			}})
			owner := e.taskByID(e.Snapshot().Tasks[0].ID)
			_, err = e.takeable(owner)
			if tt.dies != (err == nil) {
				t.Fatalf("takeable error = %v, want certain %v", err, tt.dies)
			}
			if !tt.dies {
				if err := e.TakeOver(owner.ID); err == nil || !strings.Contains(err.Error(), "quit it there") {
					t.Errorf("TakeOver = %v", err)
				}
				if !agent.ProcessAlive(proc.Process.Pid) {
					t.Error("TakeOver stopped a terminal that may run something else")
				}
			}
		})
	}
}

func TestDiscoverSessionsMixesAgents(t *testing.T) {
	root, _ := setupProject(t)
	claudeDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	_, rollout := codexTerminal(t, root, "")
	os.WriteFile(filepath.Join(filepath.SplitList(os.Getenv("PATH"))[0], "ps"), []byte("#!/bin/sh\n"), 0o755)
	os.Chtimes(rollout, time.Now(), time.Now())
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
