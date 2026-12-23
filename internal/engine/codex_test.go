package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aapzu/drover/internal/agent"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/store"
	"github.com/aapzu/drover/internal/tmux"
)

// fakeCodex records its argv like fakeClaude and reports through the events
// file in $DROVER_EVENTS, naming its own session as Codex does. Like Codex, its
// permission_mode is only ever default or bypassPermissions.
const fakeCodex = `#!/bin/sh
for a in "$@"; do printf '%s\n' "$a"; done >> "$FAKE_LOG"
echo "---" >> "$FAKE_LOG"
pm=default
case " $* " in *" never "*|*" --dangerously-bypass-approvals-and-sandbox "*) pm=bypassPermissions;; esac
emit() { printf '%s\n' "$1" >> "$DROVER_EVENTS"; }
turn() {
  emit "{\"hook_event_name\":\"UserPromptSubmit\",\"permission_mode\":\"$pm\"}"
  sleep 0.2
  printf '%s\n' '{"type":"turn_context","payload":{"model":"gpt-5.6-sol"}}' '{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":1000},"model_context_window":4000}}}' >> "$rollout"
  emit "{\"hook_event_name\":\"Stop\",\"permission_mode\":\"$pm\",\"last_assistant_message\":\"Codex did it.\"}"
}
source=startup; sid=cx-1; prompt=""
rollout="$(dirname "$FAKE_LOG")/rollout-cx-1.jsonl"
[ "$1" = resume ] && source=resume
while [ $# -gt 0 ]; do
  case "$1" in
    --) prompt=$2; shift 2;;
    *) last=$1; shift;;
  esac
done
[ "$source" = resume ] && sid=$last
gate="$(dirname "$FAKE_LOG")/codex-gate"
if [ -e "$gate.on" ]; then while [ ! -e "$gate" ]; do sleep 0.05; done; fi
emit "{\"hook_event_name\":\"SessionStart\",\"source\":\"$source\",\"session_id\":\"$sid\",\"transcript_path\":\"$rollout\",\"permission_mode\":\"$pm\"}"
stty -icanon
[ -n "$prompt" ] && turn "$prompt"
while IFS= read -r line; do
  echo "typed:$line" >> "$FAKE_LOG"
  turn "$line"
done
`

func TestCodexCardStartsAndResumesOnCodex(t *testing.T) {
	root, log := setupProject(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(log), "bin", "codex"), []byte(fakeCodex), 0o755); err != nil {
		t.Fatal(err)
	}
	writeBoard(root, []byte(`{"agents":{"codex":{"model":"gpt-5.6-sol"}},"columns":[
	  {"id":"planning","name":"Planning","autoSpawn":true,"permissionMode":"plan"},
	  {"id":"exec","name":"Executing","autoSpawn":true,"permissionMode":"acceptEdits","agentOverrides":{"codex":{"effort":"high"}}},
	  {"id":"done","name":"Done","role":"done"}]}`))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)

	task, err := e.NewSessionWith(NewOptions{Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "Codex to report its session", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s != nil && s.AgentSessionID == "cx-1"
	})
	first := readFile(log)
	for _, want := range []string{"-s\nread-only\n", "-m\ngpt-5.6-sol\n", "developer_instructions=", "hook-env"} {
		if !strings.Contains(first, want) {
			t.Errorf("first launch lacks %q:\n%s", want, first)
		}
	}
	if strings.Contains(first, "resume\n") || strings.Contains(first, "--settings") {
		t.Errorf("a fresh Codex launch neither resumes nor takes Claude's settings:\n%s", first)
	}
	if s := e.Snapshot().Tasks[0].Sessions[store.MainSession]; s.Agent != "codex" {
		t.Errorf("session agent %q, want codex", s.Agent)
	}

	if err := e.Send(task.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "the turn to end with Codex's reply", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s.Started && s.Activity == store.ActivityIdle && s.LastReply == "Codex did it."
	})
	waitFor(t, e, "the turn's usage", func(t *store.Task) bool {
		return t.Sessions[store.MainSession].Usage == agent.Usage{Model: "gpt-5.6-sol", Context: 1000, Window: 4000}
	})

	if err := e.Move(task.ID, "exec", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	waitForAll(t, e, "Codex to resume in the new column", func([]*store.Task) bool {
		return strings.Count(readFile(log), "---") >= 2
	})
	resumed := strings.Split(readFile(log), "---")[1]
	for _, want := range []string{"\nresume\n", "-s\nworkspace-write\n", "-a\non-request\n", `model_reasoning_effort="high"`, "\ncx-1\n"} {
		if !strings.Contains(resumed, want) {
			t.Errorf("resume lacks %q:\n%s", want, resumed)
		}
	}
}

func TestCodexAgentWithoutSessionAlerts(t *testing.T) {
	old := sessionStartWait
	sessionStartWait = 100 * time.Millisecond
	t.Cleanup(func() { sessionStartWait = old })
	root, log := setupProject(t)
	silent := "#!/bin/sh\nsleep 30\n"
	if err := os.WriteFile(filepath.Join(filepath.Dir(log), "bin", "codex"), []byte(silent), 0o755); err != nil {
		t.Fatal(err)
	}
	writeBoard(root, []byte(`{"defaultAgent":"codex","columns":[
	  {"id":"planning","name":"Planning","autoSpawn":true},
	  {"id":"done","name":"Done","role":"done"}]}`))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)
	if _, err := e.NewSession(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "the trust hint", func(t *store.Task) bool {
		for _, l := range t.Log {
			if strings.Contains(l.Text, "may be asking you something") {
				return true
			}
		}
		return false
	})
}

func TestSessionAgent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		card  store.Task
		s     *store.Session
		fresh bool
		want  string
	}{
		{"new card saved before harnesses runs Claude", store.Task{}, nil, true, ""},
		{"new card on its own harness", store.Task{Agent: "claude"}, nil, true, "claude"},
		{"saved before harnesses resumes on Claude", store.Task{}, &store.Session{}, false, ""},
		{"codex session resumes on codex", store.Task{Agent: "claude"}, &store.Session{Agent: "codex"}, false, "codex"},
		{"a fresh conversation follows the card", store.Task{Agent: "claude"}, &store.Session{Agent: "codex"}, true, "claude"},
	} {
		if got := sessionAgent(&tc.card, tc.s, tc.fresh); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// codexBoard starts a Codex card in the first of columns with the given
// modes and waits for its first turn to end.
func codexBoard(t *testing.T, modes ...string) (*Engine, *store.Task, string) {
	t.Helper()
	root, log := setupProject(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(log), "bin", "codex"), []byte(fakeCodex), 0o755); err != nil {
		t.Fatal(err)
	}
	var cols []string
	for i, m := range modes {
		mode := ""
		if m != "" {
			mode = fmt.Sprintf(`,"permissionMode":%q`, m)
		}
		cols = append(cols, fmt.Sprintf(`{"id":"c%d","name":"C%d","autoSpawn":true%s}`, i, i, mode))
	}
	writeBoard(root, []byte(`{"defaultAgent":"codex","columns":[`+strings.Join(cols, ",")+`,{"id":"done","name":"Done","role":"done"}]}`))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)
	task, err := e.NewSessionWith(NewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "Codex to report its session", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s != nil && s.AgentSessionID == "cx-1"
	})
	if err := e.Send(task.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "the first turn to end", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s.Started && s.Activity == store.ActivityIdle && s.LastReply != ""
	})
	return e, task, log
}

// launches are the agent launches in log, leaving out drover's own codex exec
// calls, which take no system prompt.
func launches(log string) []string {
	parts := strings.Split(readFile(log), "---")
	return slices.DeleteFunc(parts[:len(parts)-1], func(p string) bool { return !strings.Contains(p, "developer_instructions=") })
}

func TestCodexKeepsItsSandboxInAColumnWithoutAMode(t *testing.T) {
	e, task, log := codexBoard(t, "dontAsk", "")
	if err := e.Move(task.ID, "c1", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	waitForAll(t, e, "Codex to resume in the column without a mode", func([]*store.Task) bool { return len(launches(log)) >= 2 })
	resumed := launches(log)[1]
	if strings.Contains(resumed, "--dangerously-bypass-approvals-and-sandbox") || strings.Contains(resumed, "-a\nnever\n") {
		t.Errorf("a column without a mode resumed Codex on what its hooks reported:\n%s", resumed)
	}
}

func TestCodexLeavesPlanForColumnWithoutMode(t *testing.T) {
	e, task, log := codexBoard(t, "plan", "")
	if err := e.Move(task.ID, "c1", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	waitForAll(t, e, "Codex to leave plan", func([]*store.Task) bool { return len(launches(log)) >= 2 })
	resumed := launches(log)[1]
	for _, want := range []string{"\nresume\n", "-s\nworkspace-write\n", "-a\non-request\n", "\ncx-1\n"} {
		if !strings.Contains(resumed, want) {
			t.Errorf("resume lacks %q:\n%s", want, resumed)
		}
	}
}

func TestCodexRelaunchesReadOnlyForPlan(t *testing.T) {
	e, task, log := codexBoard(t, "acceptEdits", "plan")
	if err := e.Move(task.ID, "c1", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	waitForAll(t, e, "Codex to resume for plan", func([]*store.Task) bool { return len(launches(log)) >= 2 })
	if resumed := launches(log)[1]; !strings.Contains(resumed, "-s\nread-only\n") {
		t.Errorf("plan resumed Codex without the read-only sandbox:\n%s", resumed)
	}
	if strings.Contains(readFile(log), "typed:/plan") {
		t.Error("drover typed /plan into Codex")
	}
}

func TestCodexStaysUpAcrossColumnsWithTheSameMode(t *testing.T) {
	e, task, log := codexBoard(t, "plan", "plan")
	if err := e.Move(task.ID, "c1", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if n := len(launches(log)); n != 1 {
		t.Errorf("Codex launched %d times; a move to a column with the same settings keeps it running", n)
	}
}

func TestCodexSessionResumesOnCodexAfterARestart(t *testing.T) {
	root, log := setupProject(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(log), "bin", "codex"), []byte(fakeCodex), 0o755); err != nil {
		t.Fatal(err)
	}
	writeBoard(root, []byte(`{"columns":[{"id":"planning","name":"Planning"},{"id":"done","name":"Done","role":"done"}]}`))
	state, err := store.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	state.NextNumber = 2
	state.Tasks = append(state.Tasks, &store.Task{ID: "a1b2c3d4-0000-0000-0000-000000000000", Number: 1, Title: "Saved", ColumnID: "planning", Agent: "codex",
		Sessions: map[string]*store.Session{store.MainSession: {
			Key: store.MainSession, Agent: "codex", AgentSessionID: "cx-1", Status: store.StatusSuspended, Started: true,
		}}})
	if err := state.Save(root); err != nil {
		t.Fatal(err)
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	e.with(func() {
		task := e.state.Tasks[0]
		task.Sessions[store.MainSession].Tmux = e.tmuxName(task)
	})
	runEngine(t, e)
	if err := e.Start("a1b2c3d4-0000-0000-0000-000000000000"); err != nil {
		t.Fatal(err)
	}
	waitForAll(t, e, "the saved session to resume", func([]*store.Task) bool { return len(launches(log)) >= 1 })
	if got := launches(log)[0]; !strings.HasPrefix(got, "resume\n") || !strings.HasSuffix(strings.TrimSpace(got), "cx-1") {
		t.Errorf("a saved Codex session didn't resume as codex resume cx-1:\n%s", got)
	}
}

func TestNewCardsTakeTheBoardsAgent(t *testing.T) {
	root, _ := setupProject(t)
	writeBoard(root, []byte(`{"defaultAgent":"codex","columns":[{"id":"planning","name":"Planning"},{"id":"done","name":"Done","role":"done"}]}`))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.CreateTask("Fix", "").Agent; got != "codex" {
		t.Errorf("new card's agent %q, want the board's codex fixed at creation", got)
	}
}

func TestCodexMovedWhileStartingSwitchesBeforeItsFirstTurn(t *testing.T) {
	root, log := setupProject(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(log), "bin", "codex"), []byte(fakeCodex), 0o755); err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(filepath.Dir(log), "codex-gate")
	os.WriteFile(gate+".on", nil, 0o644)
	writeBoard(root, []byte(`{"defaultAgent":"codex","columns":[
	  {"id":"c0","name":"C0","autoSpawn":true,"permissionMode":"acceptEdits"},
	  {"id":"c1","name":"C1","autoSpawn":true,"permissionMode":"plan"},
	  {"id":"done","name":"Done","role":"done"}]}`))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)
	task, err := e.NewSessionWith(NewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitForAll(t, e, "Codex to launch", func([]*store.Task) bool { return len(launches(log)) == 1 })
	if err := e.Move(task.ID, "c1", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(gate, nil, 0o644)
	waitForAll(t, e, "Codex to relaunch for plan once it reports", func([]*store.Task) bool { return len(launches(log)) >= 2 })
	if got := launches(log)[1]; !strings.Contains(got, "-s\nread-only\n") || !strings.Contains(got, "\ncx-1\n") {
		t.Errorf("the switch to plan didn't resume cx-1 read-only:\n%s", got)
	}
}

func TestStartTmuxRefusesAnUnknownAgent(t *testing.T) {
	root, _ := setupProject(t)
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	task := e.CreateTask("Saved by a newer drover", "")
	e.with(func() {
		task.Sessions = map[string]*store.Session{store.MainSession: {Key: store.MainSession, Agent: "gemini", Tmux: e.tmuxName(task), Status: store.StatusQueued}}
	})
	dir := t.TempDir()
	err = e.startTmux(task, store.MainSession, root, harness.Launch{Exe: e.exe, Dir: dir, Events: filepath.Join(dir, "events.jsonl")})
	if err == nil || !strings.Contains(err.Error(), "gemini") {
		t.Errorf("startTmux = %v, want it to refuse the unknown agent", err)
	}
	if s := e.Snapshot().Tasks[0].Sessions[store.MainSession]; s.Status != store.StatusExited || tmux.Has(s.Tmux) {
		t.Errorf("status %s, pane up %t; want no agent and an exited session", s.Status, tmux.Has(s.Tmux))
	}
}

// gatedCodex is a Codex board whose agent holds SessionStart until the gate
// file returned exists.
func gatedCodex(t *testing.T) (*Engine, string, string) {
	t.Helper()
	root, log := setupProject(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(log), "bin", "codex"), []byte(fakeCodex), 0o755); err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(filepath.Dir(log), "codex-gate")
	os.WriteFile(gate+".on", nil, 0o644)
	writeBoard(root, []byte(`{"defaultAgent":"codex","columns":[
	  {"id":"c0","name":"C0","autoSpawn":true,"permissionMode":"acceptEdits"},
	  {"id":"c1","name":"C1","autoSpawn":true,"permissionMode":"plan"},
	  {"id":"done","name":"Done","role":"done"}]}`))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)
	return e, log, gate
}

func TestPromptedCodexMovedWhileStartingRunsItsFirstTurnInTheNewColumn(t *testing.T) {
	e, log, gate := gatedCodex(t)
	task := e.CreateTask("Look around", "look around")
	if err := e.Start(task.ID); err != nil {
		t.Fatal(err)
	}
	waitForAll(t, e, "Codex to launch", func([]*store.Task) bool { return len(launches(log)) == 1 })
	if err := e.Move(task.ID, "c1", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(gate, nil, 0o644)
	waitForAll(t, e, "the prompt to be typed", func([]*store.Task) bool { return strings.Contains(readFile(log), "typed:look around") })
	got := readFile(log)
	if strings.Contains(got, "--\nlook around\n") {
		t.Errorf("the prompt went into argv, so the first turn ran before the switch:\n%s", got)
	}
	runs := launches(log)
	if len(runs) != 2 || !strings.Contains(runs[1], "-s\nread-only\n") || strings.Index(got, "typed:look around") < strings.Index(got, runs[1]) {
		t.Errorf("want the first turn typed into the read-only relaunch:\n%s", got)
	}
}

func TestCodexMovedBackWhileStartingTypesWhatIsQueued(t *testing.T) {
	e, log, gate := gatedCodex(t)
	task, err := e.NewSessionWith(NewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitForAll(t, e, "Codex to launch", func([]*store.Task) bool { return len(launches(log)) == 1 })
	for _, col := range []string{"c1", "c0"} {
		if err := e.Move(task.ID, col, MoveOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Send(task.ID, "queued while starting"); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(gate, nil, 0o644)
	waitForAll(t, e, "the queued message to be typed", func([]*store.Task) bool {
		return strings.Contains(readFile(log), "typed:queued while starting")
	})
}

func TestPromptedCodexStartedAgainAfterExitingEarlyTypesItsPromptOnce(t *testing.T) {
	e, log, gate := gatedCodex(t)
	task := e.CreateTask("Look around", "look around")
	if err := e.Start(task.ID); err != nil {
		t.Fatal(err)
	}
	waitForAll(t, e, "Codex to launch", func([]*store.Task) bool { return len(launches(log)) == 1 })
	tmux.Kill(e.Snapshot().Tasks[0].Sessions[store.MainSession].Tmux)
	waitFor(t, e, "the agent to exit", func(t *store.Task) bool { return t.Sessions[store.MainSession].Status == store.StatusExited })
	if err := e.Start(task.ID); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(gate, nil, 0o644)
	waitFor(t, e, "the first turn to end", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return strings.Contains(readFile(log), "typed:look around") && s.Activity == store.ActivityIdle && len(s.Pending) == 0
	})
	time.Sleep(500 * time.Millisecond)
	if n := strings.Count(readFile(log), "typed:look around"); n != 1 {
		t.Errorf("the prompt was typed %d times:\n%s", n, readFile(log))
	}
}

// trustingCodex asks to trust the repository and then to trust its hooks, as
// Codex does on a first run, before it runs fakeCodex.
const trustingCodex = `#!/bin/sh
root=$(cd "$(git rev-parse --git-common-dir)/.." && pwd -P)
clear
printf '  Folder access\n\n  %s\n\n  Trusting will apply to the repository root:\n  %s\n\n  Trust this folder?\n› 1. Trust and continue\n' "$(pwd -P)" "$root"
read answer
echo "trust:$answer" >> "$FAKE_LOG"
clear
printf '  Hooks need review\n  6 hooks are new or changed.\n› 1. Review hooks\n  2. Trust all and continue\n'
read answer
echo "hooks:$answer" >> "$FAKE_LOG"
clear
exec "$(dirname "$0")/codex-real" "$@"
`

// startTrustingCodex starts a card on trustingCodex, which then runs real,
// and waits for the folder question. It returns the board's directory.
func startTrustingCodex(t *testing.T, real string) (*Engine, string, string) {
	t.Helper()
	old := startScreenPoll
	startScreenPoll = 50 * time.Millisecond
	t.Cleanup(func() { startScreenPoll = old })
	root, log := setupProject(t)
	bin := filepath.Join(filepath.Dir(log), "bin")
	for name, script := range map[string]string{"codex": trustingCodex, "codex-real": real} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeBoard(root, []byte(`{"defaultAgent":"codex","columns":[
	  {"id":"planning","name":"Planning","autoSpawn":true},
	  {"id":"done","name":"Done","role":"done"}]}`))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)
	if _, err := e.NewSession(); err != nil {
		t.Fatal(err)
	}
	board, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "the folder question", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s != nil && s.Blocked == harness.TrustFolder && s.BlockedRoot == board
	})
	return e, board, log
}

// trustHooks waits for the hooks question and picks Trust all.
func trustHooks(t *testing.T, e *Engine) {
	t.Helper()
	task := waitFor(t, e, "the hooks question", func(t *store.Task) bool {
		return t.Sessions[store.MainSession].Blocked == harness.TrustHooks
	})
	for _, k := range []string{"2", "Enter"} {
		if err := tmux.SendKey(task.Sessions[store.MainSession].Tmux, k); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCodexTrustScreensShowOnTheCard(t *testing.T) {
	e, board, log := startTrustingCodex(t, fakeCodex)
	if err := e.TrustFolder("/somewhere/else"); err == nil {
		t.Error("TrustFolder answered a question about another directory")
	}
	if err := e.TrustFolder(board); err != nil {
		t.Fatal(err)
	}
	trustHooks(t, e)
	if got := readFile(log); !strings.Contains(got, "trust:1\n") {
		t.Errorf("the folder question wasn't answered with 1:\n%s", got)
	}
	task := waitFor(t, e, "the session to start", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s.AgentSessionID == "cx-1" && s.Blocked == "" && s.BlockedRoot == ""
	})
	for _, l := range task.Log {
		if strings.Contains(l.Text, "hasn't reported anything") {
			t.Errorf("a known question still got the generic hint: %q", l.Text)
		}
	}
	if err := e.TrustFolder(board); err == nil {
		t.Error("TrustFolder reported success with no agent asking")
	}
}

func TestCodexSilentAfterItsQuestionsGetsTheHint(t *testing.T) {
	old := sessionStartWait
	sessionStartWait = 500 * time.Millisecond
	t.Cleanup(func() { sessionStartWait = old })
	e, board, _ := startTrustingCodex(t, "#!/bin/sh\nsleep 30\n")
	if err := e.TrustFolder(board); err != nil {
		t.Fatal(err)
	}
	trustHooks(t, e)
	waitFor(t, e, "the hint once the agent stays silent", func(t *store.Task) bool {
		return t.Sessions[store.MainSession].Blocked == "" && slices.ContainsFunc(t.Log, func(l store.LogEntry) bool {
			return strings.Contains(l.Text, "hasn't reported anything")
		})
	})
}
