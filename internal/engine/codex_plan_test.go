package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aapzu/drover/internal/store"
	"github.com/aapzu/drover/internal/tmux"
)

// fakeCodexTUI is fakeCodex as Codex's TUI behaves: it shows its prompt's
// footer, takes /plan, reports its session only with its first prompt, ends a
// Plan mode turn with a plan in its rollout, and holds an approval while the
// plan gate is open, as `drover hook-gate-env` does.
const fakeCodexTUI = `#!/bin/sh
for a in "$@"; do printf '%s\n' "$a"; done >> "$FAKE_LOG"
echo "---" >> "$FAKE_LOG"
emit() { printf '%s\n' "$1" >> "$DROVER_EVENTS"; }
source=startup; sid=cx-1
if [ "$1" = resume ]; then source=resume; for a in "$@"; do sid=$a; done; fi
rollout="$(dirname "$FAKE_LOG")/rollout-$sid.jsonl"
gate="$(dirname "$DROVER_EVENTS")/plan-gate"
plan=""; started=""
footer() { if [ -n "$plan" ]; then echo "? for shortcuts  Plan mode (shift+tab to cycle)"; else echo "? for shortcuts"; fi; }
footer
stty -icanon
while IFS= read -r line; do
  echo "typed:$line" >> "$FAKE_LOG"
  if [ "$line" = /plan ]; then plan=1; footer; continue; fi
  if [ -z "$started" ]; then
    emit "{\"hook_event_name\":\"SessionStart\",\"source\":\"$source\",\"session_id\":\"$sid\",\"transcript_path\":\"$rollout\"}"
    started=1
  fi
  emit "{\"hook_event_name\":\"UserPromptSubmit\",\"session_id\":\"$sid\",\"transcript_path\":\"$rollout\",\"prompt\":\"$line\"}"
  echo '{"type":"event_msg","payload":{"type":"task_started"}}' >> "$rollout"
  if [ "$line" = "Implement the plan." ]; then
    plan=""
    if [ -e "$gate" ]; then echo held >> "$FAKE_LOG"; touch "$gate.held"; while [ -e "$gate" ]; do sleep 0.05; done; fi
  fi
  [ -n "$plan" ] && echo '{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"Plan"}}}' >> "$rollout"
  sleep 0.2
  emit "{\"hook_event_name\":\"Stop\",\"session_id\":\"$sid\",\"transcript_path\":\"$rollout\",\"last_assistant_message\":null}"
  footer
done
`

func codexPlanBoard(t *testing.T) (*Engine, *store.Task, string) {
	t.Helper()
	return startCodexCard(t, fakeCodexTUI, "plan a subtract function", `{"defaultAgent":"codex","columns":[
	  {"id":"planning","name":"Planning","autoSpawn":true,"permissionMode":"plan","planExitTarget":"Executing","noWorktree":true},
	  {"id":"exec","name":"Executing","autoSpawn":true,"permissionMode":"acceptEdits"},
	  {"id":"done","name":"Done","role":"done"}]}`)
}

// startCodexCard starts a card with prompt on board, whose codex is the script
// fake.
func startCodexCard(t *testing.T, fake, prompt, board string) (*Engine, *store.Task, string) {
	t.Helper()
	old := promptSettle
	promptSettle = 300 * time.Millisecond
	t.Cleanup(func() { promptSettle = old })
	root, log := setupProject(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(log), "bin", "codex"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	writeBoard(root, []byte(board))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)
	task := e.CreateTask(prompt, prompt)
	if err := e.Start(task.ID); err != nil {
		t.Fatal(err)
	}
	return e, task, log
}

func TestCodexPlansAndMovesIntoItsWorktreeOnApproval(t *testing.T) {
	e, task, log := codexPlanBoard(t)
	waitFor(t, e, "the plan to be ready", func(t *store.Task) bool {
		return t.Sessions[store.MainSession].Activity == store.ActivityPermission
	})
	got := readFile(log)
	if p, prompt := strings.Index(got, "typed:/plan\n"), strings.Index(got, "typed:plan a subtract function"); p < 0 || prompt < p {
		t.Fatalf("want /plan typed before the prompt:\n%s", got)
	}
	gate := e.planGate(task)
	waitFor(t, e, "the plan gate to open", func(*store.Task) bool {
		_, err := os.Stat(gate)
		return err == nil
	})

	name := e.Snapshot().Tasks[0].Sessions[store.MainSession].Tmux
	if err := tmux.SendText(name, "Implement the plan."); err != nil {
		t.Fatal(err)
	}
	moved := waitFor(t, e, "the agent to continue in Executing", func(t *store.Task) bool {
		return t.ColumnID == "exec" && strings.Count(readFile(log), "typed:Implement the plan.") == 2
	})
	if !strings.Contains(readFile(log), "\nheld\n") {
		t.Errorf("the approval wasn't held at the plan gate:\n%s", readFile(log))
	}
	runs := launches(log)
	if len(runs) != 2 {
		t.Fatalf("want one resume, got %d launches:\n%s", len(runs), readFile(log))
	}
	for _, want := range []string{"\nresume\n", "-s\nworkspace-write\n", "\ncx-1\n"} {
		if !strings.Contains(runs[1], want) {
			t.Errorf("the resume lacks %q:\n%s", want, runs[1])
		}
	}
	if s := moved.Sessions[store.MainSession]; moved.WorktreePath == "" || s.Cwd != moved.WorktreePath {
		t.Errorf("the agent runs in %q, want its worktree %q", s.Cwd, moved.WorktreePath)
	}
	if strings.Count(readFile(log), "typed:/plan\n") != 1 {
		t.Errorf("/plan was typed into the resumed agent:\n%s", readFile(log))
	}
}

func TestCodexPlanRevisionStaysInPlanning(t *testing.T) {
	e, task, log := codexPlanBoard(t)
	waitFor(t, e, "the plan to be ready", func(t *store.Task) bool {
		return t.Sessions[store.MainSession].Activity == store.ActivityPermission
	})
	if err := e.Send(task.ID, "queued during review"); err != nil {
		t.Fatal(err)
	}
	name := e.Snapshot().Tasks[0].Sessions[store.MainSession].Tmux
	if err := tmux.SendText(name, "make it shorter"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "the revised plan", func(t *store.Task) bool {
		return strings.Contains(readFile(log), "typed:make it shorter") && t.Sessions[store.MainSession].Activity == store.ActivityPermission
	})
	got := readFile(log)
	if strings.Contains(got, "typed:queued during review") {
		t.Errorf("a message was typed in while the plan waited for you:\n%s", got)
	}
	if c := e.Snapshot().Tasks[0].ColumnID; c != "planning" || len(launches(log)) != 1 {
		t.Errorf("a revision moved the card to %s or restarted the agent:\n%s", c, got)
	}
}
