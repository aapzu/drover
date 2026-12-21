package harness

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aapzu/drover/internal/codex"
)

func TestFor(t *testing.T) {
	for name, want := range map[string]string{"": Claude, Claude: Claude, Codex: Codex, "gemini": "gemini"} {
		if got := For(name).Name(); got != want {
			t.Errorf("For(%q) = %s, want %s", name, got, want)
		}
	}
	unknown := For("gemini")
	if err := unknown.Prepare(Launch{Dir: t.TempDir()}); err == nil || unknown.Argv(Launch{SessionID: "cx-1", Resume: true}) != nil {
		t.Error("an unknown harness must refuse to run, not resume its id on another CLI")
	}
	if !Valid("") || !Valid(Codex) || Valid("other") {
		t.Error("Valid takes the harness names and the default")
	}
	if !For(Claude).Schedules() || For(Codex).Schedules() || unknown.Schedules() {
		t.Error("only Claude Code schedules its own runs")
	}
}

func TestClaudeTranscriptFollowsTheReportedFolder(t *testing.T) {
	got := For(Claude).Transcript("/p/old.jsonl", "id", "/repo")
	if got != "/p/id.jsonl" {
		t.Errorf("got %q", got)
	}
}

func TestLastAssistantTextReadsEachFormat(t *testing.T) {
	dir := t.TempDir()
	claudeLog := filepath.Join(dir, "claude.jsonl")
	os.WriteFile(claudeLog, []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"from claude"}]}}`+"\n"), 0o644)
	codexLog := filepath.Join(dir, "codex.jsonl")
	os.WriteFile(codexLog, []byte(`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"from codex"}]}}`+"\n"), 0o644)
	if got := For(Claude).LastAssistantText(claudeLog); got != "from claude" {
		t.Errorf("claude: %q", got)
	}
	if got := For(Codex).LastAssistantText(codexLog); got != "from codex" {
		t.Errorf("codex: %q", got)
	}
}

func TestPrepare(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "session")
	l := Launch{Exe: "/bin/drover", Dir: dir, Events: filepath.Join(dir, "events.jsonl")}
	if err := For(Codex).Prepare(l); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Error("Codex's hooks need the events folder")
	}
	if got := For(Codex).Env(l)[codex.EventsVar]; got != l.Events {
		t.Errorf("events var %q", got)
	}
	if err := For(Claude).Prepare(l); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "settings.json")); err != nil {
		t.Error("Claude Code reads its hooks from settings.json")
	}
}
