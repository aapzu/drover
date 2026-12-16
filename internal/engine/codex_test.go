package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aapzu/drover/internal/store"
)

// fakeCodex records its argv like fakeClaude and reports through the events
// file in $DROVER_EVENTS, naming its own session as Codex does.
const fakeCodex = `#!/bin/sh
for a in "$@"; do printf '%s\n' "$a"; done >> "$FAKE_LOG"
echo "---" >> "$FAKE_LOG"
emit() { printf '%s\n' "$1" >> "$DROVER_EVENTS"; }
turn() {
  emit '{"hook_event_name":"UserPromptSubmit"}'
  sleep 0.2
  emit '{"hook_event_name":"Stop","last_assistant_message":"Codex did it."}'
}
source=startup; sid=cx-1; prompt=""
[ "$1" = resume ] && source=resume
while [ $# -gt 0 ]; do
  case "$1" in
    --) prompt=$2; shift 2;;
    *) last=$1; shift;;
  esac
done
[ "$source" = resume ] && sid=$last
emit "{\"hook_event_name\":\"SessionStart\",\"source\":\"$source\",\"session_id\":\"$sid\"}"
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

	if err := e.Move(task.ID, "exec", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	waitForAll(t, e, "Codex to resume in the new column", func([]*store.Task) bool {
		return strings.Count(readFile(log), "---") >= 2
	})
	resumed := strings.Split(readFile(log), "---")[1]
	for _, want := range []string{"\nresume\n", "-a\non-request\n", `model_reasoning_effort="high"`, "\ncx-1\n"} {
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
			if strings.Contains(l.Text, "trust this directory or drover's hooks") {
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
		{"new card on the board default", store.Task{}, nil, true, "codex"},
		{"new card on its own harness", store.Task{Agent: "claude"}, nil, true, "claude"},
		{"saved before harnesses resumes on Claude", store.Task{}, &store.Session{}, false, ""},
		{"codex session resumes on codex", store.Task{Agent: "claude"}, &store.Session{Agent: "codex"}, false, "codex"},
		{"a fresh conversation follows the card", store.Task{Agent: "claude"}, &store.Session{Agent: "codex"}, true, "claude"},
	} {
		if got := sessionAgent(&tc.card, tc.s, tc.fresh, "codex"); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
