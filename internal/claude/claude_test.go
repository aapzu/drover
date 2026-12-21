package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aapzu/drover/internal/agent"
)

func TestWriteSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "settings.json")
	if err := WriteSettings(path, "/bin/it's drover", "/state/main/events.jsonl"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	type hook struct {
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	var got struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []hook `json:"hooks"`
		} `json:"hooks"`
		Permissions struct {
			Allow []string `json:"allow"`
		} `json:"permissions"`
		DisableAgentView bool `json:"disableAgentView"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}

	const recorder = `if [ -x '/bin/it'\''s drover' ]; then exec '/bin/it'\''s drover' hook '/state/main/events.jsonl'; else exec drover hook '/state/main/events.jsonl'; fi`
	for _, event := range []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure", "Notification", "PermissionRequest", "Stop", "StopFailure"} {
		var recorders int
		for _, entry := range got.Hooks[event] {
			for _, h := range entry.Hooks {
				if h.Command != recorder {
					continue
				}
				recorders++
				if event == "PostToolUse" && entry.Matcher != "*" {
					t.Errorf("PostToolUse recorder matcher = %q, want * so every tool is recorded", entry.Matcher)
				}
			}
		}
		if recorders != 1 {
			t.Errorf("%s has %d recorders, want exactly 1 (hooks: %+v)", event, recorders, got.Hooks[event])
		}
	}

	var gates int
	for _, entry := range got.Hooks["PostToolUse"] {
		for _, h := range entry.Hooks {
			if !strings.Contains(h.Command, " hook-gate ") {
				continue
			}
			gates++
			if entry.Matcher != "ExitPlanMode" || !strings.Contains(h.Command, " hook-gate '/state/main/plan-gate';") || h.Timeout <= 10 {
				t.Errorf("gate hook = matcher %q, %+v; it must run only after ExitPlanMode and outlast the recorder's 10s timeout", entry.Matcher, h)
			}
		}
	}
	if gates != 1 {
		t.Errorf("%d gate hooks, want 1", gates)
	}

	if !slices.Contains(got.Permissions.Allow, "EnterWorktree") {
		t.Errorf("allow = %v, want EnterWorktree", got.Permissions.Allow)
	}
	if !got.DisableAgentView {
		t.Error("disableAgentView is off: ← on an empty prompt would leave the card's session for agent view")
	}
}

// waitReturns reports whether waitPlanGate on gate returns within d.
func TestLastAssistantText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(path, []byte(strings.Join([]string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"first"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"final answer"},{"type":"tool_use"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use"}]}}`,
		`{"type":"user","message":{"content":"hi"}}`,
	}, "\n")), 0o644)
	if got := LastAssistantText(path); got != "final answer" {
		t.Errorf("got %q", got)
	}
}

func TestArgv(t *testing.T) {
	fresh := Launch{SettingsPath: "s.json", SessionID: "id", PermissionMode: "plan", Model: "opus", Effort: "xhigh", Prompt: "-do it"}.Argv()
	want := []string{"claude", "--settings", "s.json", "--session-id", "id", "--permission-mode", "plan", "--model", "opus", "--effort", "xhigh", "--", "-do it"}
	if !slices.Equal(fresh, want) {
		t.Errorf("fresh argv = %v", fresh)
	}
	resume := Launch{SettingsPath: "s.json", SessionID: "id", Resume: true, Prompt: "ignored"}.Argv()
	if !slices.Equal(resume, []string{"claude", "--settings", "s.json", "--resume", "id"}) {
		t.Errorf("resume argv = %v", resume)
	}
	system := Launch{SettingsPath: "s.json", SessionID: "id", Resume: true, SystemPrompt: "ctx"}.Argv()
	if !slices.Equal(system, []string{"claude", "--settings", "s.json", "--resume", "id", "--append-system-prompt", "ctx"}) {
		t.Errorf("system prompt argv = %v", system)
	}
	both := Launch{SettingsPath: "s.json", SessionID: "id", SystemPrompt: "ctx", Prompt: "do it"}.Argv()
	if !slices.Equal(both, []string{"claude", "--settings", "s.json", "--session-id", "id", "--append-system-prompt", "ctx", "--", "do it"}) {
		t.Errorf("system prompt should precede the task prompt: %v", both)
	}
}

func TestTranscriptPRs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	pr := func(n int, action string) string {
		return fmt.Sprintf(`{"type":"user","toolUseResult":{"stdout":"","gitOperation":{"pr":{"number":%d,"url":"https://github.com/o/r/pull/%d","action":%q}}}}`, n, n, action)
	}
	os.WriteFile(path, []byte(strings.Join([]string{
		pr(1, "created"),
		`{"type":"user","toolUseResult":"plain text"}`,
		pr(2, "viewed"),
		pr(1, "created"),
		"",
	}, "\n")+pr(3, "created")), 0o644)

	urls, offset, err := TranscriptPRs(path, 0)
	if err != nil || !slices.Equal(urls, []string{"https://github.com/o/r/pull/1"}) {
		t.Fatalf("got %v, err %v", urls, err)
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("\n")
	f.Close()
	urls, _, _ = TranscriptPRs(path, offset)
	if !slices.Equal(urls, []string{"https://github.com/o/r/pull/3"}) {
		t.Errorf("after offset got %v", urls)
	}
}

func TestBackgroundAgentAndDone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	background := `{"hook_event_name":"PostToolUse","tool_name":"Agent","tool_use_id":"toolu_1",` +
		`"tool_response":{"isAsync":true,"status":"async_launched","agentId":"a1"}}`
	foreground := `{"hook_event_name":"PostToolUse","tool_name":"Agent","tool_use_id":"toolu_2",` +
		`"tool_response":{"status":"completed","content":[]}}`
	for _, line := range []string{background, foreground} {
		agent.RecordHook(path, strings.NewReader(line))
	}
	events, _, _ := agent.ReadEvents(path, 0)
	var got []string
	for _, ev := range events {
		if id, ok := BackgroundAgent(ev); ok {
			got = append(got, id)
		}
	}
	if !slices.Equal(got, []string{"toolu_1"}) {
		t.Fatalf("background agents %v, want [toolu_1]", got)
	}

	transcript := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(transcript, []byte(strings.Join([]string{
		`{"type":"user","message":{"content":"hi"}}`,
		`{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>a1</task-id>\n<tool-use-id>toolu_1</tool-use-id>\n</task-notification>"}`,
		`{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>b1</task-id>\n</task-notification>"}`,
		"",
	}, "\n")), 0o644)
	ids, offset, err := BackgroundDone(transcript, 0)
	if err != nil || !slices.Equal(ids, []string{"a1", "toolu_1", "b1"}) {
		t.Fatalf("done %v, err %v", ids, err)
	}
	ids, _, _ = BackgroundDone(transcript, offset)
	if len(ids) != 0 {
		t.Errorf("after offset got %v", ids)
	}
}

func TestRunningBackgrounds(t *testing.T) {
	cases := []struct {
		name   string
		tasks  []agent.BackgroundTask
		want   []string
		listed bool
	}{
		{"field absent", nil, nil, false},
		{"no tasks listed", []agent.BackgroundTask{}, nil, true},
		{"one running", []agent.BackgroundTask{{ID: "a", Status: "running"}}, []string{"a"}, true},
		{"one completed", []agent.BackgroundTask{{ID: "a", Status: "completed"}}, nil, true},
		{"running without id", []agent.BackgroundTask{{Status: "running"}}, nil, true},
		{"one running among completed", []agent.BackgroundTask{{ID: "a", Status: "completed"}, {ID: "b", Status: "running"}}, []string{"b"}, true},
	}
	for _, c := range cases {
		got, listed := RunningBackgrounds(agent.Event{BackgroundTasks: c.tasks})
		if !slices.Equal(got, c.want) || listed != c.listed {
			t.Errorf("%s: RunningBackgrounds() = %v, %v, want %v, %v", c.name, got, listed, c.want, c.listed)
		}
	}
}

func TestScreenMode(t *testing.T) {
	footer := func(status string) string {
		return "────\n> \n────\n  " + status + " (shift+tab to cycle)\n\n"
	}
	byMode := map[string]string{
		"plan":              footer("⏸ plan mode on"),
		"acceptEdits":       footer("⏵⏵ accept edits on"),
		"auto":              footer("⏵⏵ auto mode on"),
		"bypassPermissions": footer("⏵⏵ bypass permissions on"),
		"dontAsk":           footer("⏵⏵ don't ask on"),
		"default":           footer("⏸ manual mode on"),
	}
	for _, mode := range PermissionModes() {
		if screen, ok := byMode[mode]; !ok {
			t.Errorf("no screen for permission mode %q: add one so ScreenMode is checked against it", mode)
		} else if got := ScreenMode(screen); got != mode {
			t.Errorf("ScreenMode(%q) = %q, want %q", screen, got, mode)
		}
	}

	history := "we discussed auto mode earlier\n" + strings.Repeat("line\n", 10)
	for name, c := range map[string]struct{ screen, want string }{
		"a mention far above the footer is not the mode": {history + "────\n> \n────\n  ? for shortcuts", ""},
		"a mention near the footer is not skipped":       {"> fix it\n\n  plan mode is great\n" + footer("⏸ manual mode on"), "default"},
		"the footer wins over earlier text":              {"auto mode\n" + footer("⏸ plan mode on"), "plan"},
		"an empty screen":                                {"", ""},
	} {
		if got := ScreenMode(c.screen); got != c.want {
			t.Errorf("%s: ScreenMode = %q, want %q", name, got, c.want)
		}
	}
}

func TestInterrupted(t *testing.T) {
	turnStart := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)
	interrupt := func(at string) string {
		return `{"type":"user","timestamp":"` + at + `","message":{"content":[{"type":"text","text":"[Request interrupted by user]"}]}}`
	}
	fresh, stale := interrupt("2026-10-19T12:00:05.000Z"), interrupt("2026-10-19T11:59:00.000Z")
	cases := []struct {
		name    string
		lines   []string
		partial string
		want    bool
	}{
		{"interrupted", []string{`{"type":"assistant","message":{"content":[]}}`, fresh, `{"type":"file-history-snapshot"}`, `{"type":"last-prompt"}`}, "", true},
		{"tool use", []string{`{"type":"user","message":{"content":[{"type":"tool_result","content":"x"},{"type":"text","text":"[Request interrupted by user for tool use]"}]}}`}, "", true},
		{"no timestamp", []string{`{"type":"user","message":{"content":"[Request interrupted by user]"}}`}, "", true},
		{"left over from an earlier turn", []string{stale}, "", false},
		{"new prompt", []string{fresh, `{"type":"user","message":{"content":"go on"}}`}, "", false},
		{"new reply", []string{fresh, `{"type":"assistant","message":{"content":[]}}`}, "", false},
		{"tool result", []string{fresh, `{"type":"user","message":{"content":[{"type":"tool_result","content":"ok"}]}}`}, "", false},
		{"sidechain", []string{fresh, `{"type":"assistant","isSidechain":true,"message":{"content":[]}}`}, "", true},
		{"reply being written", []string{fresh}, `{"type":"assistant","mess`, false},
		{"empty", nil, "", false},
	}
	for _, c := range cases {
		path := filepath.Join(t.TempDir(), "t.jsonl")
		data := strings.Join(c.lines, "\n")
		if len(c.lines) > 0 {
			data += "\n"
		}
		if err := os.WriteFile(path, []byte(data+c.partial), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := Interrupted(path, turnStart); got != c.want {
			t.Errorf("%s: Interrupted = %v, want %v", c.name, got, c.want)
		}
	}
	if Interrupted(filepath.Join(t.TempDir(), "missing.jsonl"), turnStart) {
		t.Error("a missing transcript is not interrupted")
	}
}

// fakeClaude puts a `claude` executable on PATH that records its arguments and
// working directory and answers with reply, exiting with status.
func fakeClaude(t *testing.T, reply string, status int) (argsFile string) {
	t.Helper()
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$PWD\" \"$@\" > %s\nprintf '%%s' %s\nexit %d\n", agent.ShellQuote(argsFile), agent.ShellQuote(reply), status)
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return argsFile
}

func TestAsk(t *testing.T) {
	argsFile := fakeClaude(t, "  an answer\n", 0)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	got, err := Ask(context.Background(), dir, "", "what?")
	if err != nil || got != "an answer" {
		t.Fatalf("got %q, err %v", got, err)
	}
	recorded, _ := os.ReadFile(argsFile)
	want := strings.Join([]string{dir, "-p", "--no-session-persistence", "--model", "haiku", "--permission-mode", "plan", "what?"}, "\n") + "\n"
	if string(recorded) != want {
		t.Errorf("claude ran with:\n%s\nwant:\n%s", recorded, want)
	}
}

func TestAskModel(t *testing.T) {
	argsFile := fakeClaude(t, "ok", 0)
	if _, err := Ask(context.Background(), t.TempDir(), "sonnet", "what?"); err != nil {
		t.Fatal(err)
	}
	recorded, _ := os.ReadFile(argsFile)
	if !strings.Contains(string(recorded), "--model\nsonnet\n") {
		t.Errorf("claude ran with:\n%s", recorded)
	}
}

func TestAskFailure(t *testing.T) {
	fakeClaude(t, "", 3)
	if _, err := Ask(context.Background(), t.TempDir(), "", "what?"); err == nil {
		t.Error("a failing claude must return an error")
	}
}

func TestLastAssistantTextSkipsUnusableEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(path, []byte(strings.Join([]string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"the answer"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"  \n"}]}}`,
		`{"type":"assistant","message":{"content":"a plain string, not blocks"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"one"},{"type":"text","text":"two"}]}`,
		`{"truncated`,
	}, "\n")), 0o644)
	if got := LastAssistantText(path); got != "the answer" {
		t.Errorf("LastAssistantText = %q; blank, malformed and non-block entries should be skipped", got)
	}
	if got := LastAssistantText(""); got != "" {
		t.Errorf("empty path = %q", got)
	}
}
