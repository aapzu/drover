package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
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
func waitReturns(gate string, d time.Duration) bool {
	done := make(chan struct{})
	go func() {
		waitPlanGate(gate, time.Millisecond, 5*time.Second)
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

func TestWaitPlanGate(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "plan-gate")
	if !waitReturns(gate, time.Second) {
		t.Error("waited on a gate that was never opened")
	}
	if err := OpenPlanGate(gate); err != nil {
		t.Fatal(err)
	}
	if PlanGateHeld(gate, 20*time.Millisecond) {
		t.Error("held before any hook waited")
	}
	if waitReturns(gate, 50*time.Millisecond) {
		t.Error("returned while the gate was open")
	}
	if !PlanGateHeld(gate, time.Second) {
		t.Error("not held while the hook waits")
	}
	if err := ClosePlanGate(gate); err != nil {
		t.Fatal(err)
	}
	if !waitReturns(gate, time.Second) {
		t.Error("kept waiting after the gate closed")
	}
	if PlanGateHeld(gate, 20*time.Millisecond) {
		t.Error("still held after the gate closed")
	}
}

func TestWaitPlanGateReturnsWhenTheEngineIsGone(t *testing.T) {
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(t.TempDir(), "plan-gate")
	if err := os.WriteFile(gate, []byte(strconv.Itoa(gone.Process.Pid)), 0o644); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	waitPlanGate(gate, time.Millisecond, 5*time.Second)
	if time.Since(start) > time.Second {
		t.Error("kept waiting on a gate whose owner has exited")
	}
}

func TestWaitPlanGateGivesUpAfterTheTimeout(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "plan-gate")
	if err := OpenPlanGate(gate); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	done := make(chan struct{})
	go func() {
		waitPlanGate(gate, time.Millisecond, 50*time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("kept waiting past the timeout")
	}
	if time.Since(start) < 50*time.Millisecond {
		t.Error("returned before the timeout with the gate still open")
	}
	if PlanGateHeld(gate, 20*time.Millisecond) {
		t.Error("still held after giving up")
	}
}

func TestReadEventsKeepsPartialLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	RecordHook(path, strings.NewReader(`{"hook_event_name":"UserPromptSubmit"}`))
	RecordHook(path, strings.NewReader("{\n  \"hook_event_name\": \"Stop\",\n  \"last_assistant_message\": \"ok\"\n}"))
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"hook_event_name":"Pre`)
	f.Close()

	events, offset, err := ReadEvents(path, 0)
	if err != nil || len(events) != 2 {
		t.Fatalf("got %d events, err %v", len(events), err)
	}
	if events[1].Name != "Stop" || events[1].Reply() != "ok" {
		t.Errorf("bad stop event: %+v", events[1])
	}
	again, offset2, _ := ReadEvents(path, offset)
	if len(again) != 0 || offset2 != offset {
		t.Errorf("partial line was consumed: %d events, offset %d→%d", len(again), offset, offset2)
	}
}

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

func TestBoardPrompt(t *testing.T) {
	got := BoardPrompt("/opt/it's/drover", "")
	for _, want := range []string{"`'/opt/it'\\''s/drover' move $DROVER_TASK_NUMBER <column>`", "`'/opt/it'\\''s/drover' list`", "$DROVER_TASK_LABELS", "`'/opt/it'\\''s/drover' label $DROVER_TASK_NUMBER +name -name`"} {
		if !strings.Contains(got, want) {
			t.Errorf("BoardPrompt is missing %q:\n%s", want, got)
		}
	}
	got = BoardPrompt("/opt/drover", "review")
	for _, want := range []string{"`'/opt/drover' --profile 'review' move $DROVER_TASK_NUMBER <column>`", "`'/opt/drover' --profile 'review' list`"} {
		if !strings.Contains(got, want) {
			t.Errorf("BoardPrompt is missing %q:\n%s", want, got)
		}
	}
}

func TestCreatedPRs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	created := `{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"gh pr create --draft --title x"},` +
		`"tool_response":{"stdout":"https://github.com/o/r/pull/12\nhttps://github.com/o/r/pull/12\n","stderr":""}}`
	viewed := `{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"gh pr view 7"},` +
		`"tool_response":{"stdout":"https://github.com/o/r/pull/7"}}`
	stacked := `{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"gh stack submit"},` +
		`"tool_response":{"stdout":"https://github.com/o/r/pull/13 https://github.com/o/r.js/pull/14"}}`
	for _, line := range []string{created, viewed, stacked} {
		RecordHook(path, strings.NewReader(line))
	}
	events, _, _ := ReadEvents(path, 0)
	var got []string
	for _, ev := range events {
		got = append(got, ev.CreatedPRs()...)
	}
	want := []string{"https://github.com/o/r/pull/12", "https://github.com/o/r/pull/13", "https://github.com/o/r.js/pull/14"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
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
		RecordHook(path, strings.NewReader(line))
	}
	events, _, _ := ReadEvents(path, 0)
	var got []string
	for _, ev := range events {
		if id, ok := ev.BackgroundAgent(); ok {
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
		tasks  []BackgroundTask
		want   []string
		listed bool
	}{
		{"field absent", nil, nil, false},
		{"no tasks listed", []BackgroundTask{}, nil, true},
		{"one running", []BackgroundTask{{ID: "a", Status: "running"}}, []string{"a"}, true},
		{"one completed", []BackgroundTask{{ID: "a", Status: "completed"}}, nil, true},
		{"running without id", []BackgroundTask{{Status: "running"}}, nil, true},
		{"one running among completed", []BackgroundTask{{ID: "a", Status: "completed"}, {ID: "b", Status: "running"}}, []string{"b"}, true},
	}
	for _, c := range cases {
		got, listed := (Event{BackgroundTasks: c.tasks}).RunningBackgrounds()
		if !slices.Equal(got, c.want) || listed != c.listed {
			t.Errorf("%s: RunningBackgrounds() = %v, %v, want %v, %v", c.name, got, listed, c.want, c.listed)
		}
	}
}

func TestAsksForPR(t *testing.T) {
	for prompt, want := range map[string]bool{
		"Looks good, open a PR":                      true,
		"commit, push and create a pull request":     true,
		"Please make PRs for both repos.":            true,
		"Fix the tests. Then open a draft PR":        true,
		"don't open a PR yet":                        false,
		"Do not create the pull request":             false,
		"review the PR comments":                     false,
		"/pr-review-toolkit:review-pr":               false,
		"open the file and check the price":          false,
		"open app.go":                                false,
		"make sure the PR checks pass":               false,
		"open the PR and read the comments":          false,
		"open PR #12 in the browser":                 false,
		"file a bug about the PR":                    false,
		"Don’t open a PR yet":                        false,
		"Do not, under any circumstances, open a PR": false,
		"Wait before you open a PR":                  false,
		"<task-notification>\n<result>OPEN PRs are polled</result>\n</task-notification>": false,
		"<task-notification>\n<result>Now open a PR</result>\n</task-notification>":       false,
	} {
		if got := AsksForPR(prompt); got != want {
			t.Errorf("AsksForPR(%q) = %v, want %v", prompt, got, want)
		}
	}
}

func TestIsReviewCommand(t *testing.T) {
	for prompt, want := range map[string]bool{
		"/code-review":                 true,
		"/pr-review-toolkit:review-pr": true,
		"/security-review high":        true,
		"  /Review https://x":          true,
		"/simplify":                    false,
		"review the PR comments":       false,
		"open a PR":                    false,
		"":                             false,
	} {
		if got := IsReviewCommand(prompt); got != want {
			t.Errorf("IsReviewCommand(%q) = %v, want %v", prompt, got, want)
		}
	}
}

func TestReviewedPRs(t *testing.T) {
	const a, b = "https://github.com/o/r/pull/12", "https://github.com/o/r/pull/13"
	for prompt, want := range map[string][]string{
		"/code-review " + a: {a},
		"/pr-review-toolkit:review-pr " + a + " " + b + " " + a: {a, b},
		"review " + a + " please":                               {a},
		"Reviewing " + a:                                        {a},
		"don't review " + a + " yet":                            nil,
		"/code-review":                                          nil,
		"review the PR comments":                                nil,
		"/simplify " + a:                                        nil,
		"open a PR for " + a:                                    nil,
		"PR " + a + " got review comments":                      nil,
		"address the review comments on " + a:                   nil,
		"please review the diff in " + a:                        {a},
		"review " + a + " and " + b:                             {a, b},
		"see how " + a + " was reviewed":                        nil,
		"review the plan. Then look at " + a:                    nil,
		"open a PR, then review " + b:                           {b},
	} {
		if got := ReviewedPRs(prompt); !slices.Equal(got, want) {
			t.Errorf("ReviewedPRs(%q) = %v, want %v", prompt, got, want)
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
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$PWD\" \"$@\" > %s\nprintf '%%s' %s\nexit %d\n", ShellQuote(argsFile), ShellQuote(reply), status)
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return argsFile
}

func TestAskHaiku(t *testing.T) {
	argsFile := fakeClaude(t, "  an answer\n", 0)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	got, err := AskHaiku(context.Background(), dir, "what?")
	if err != nil || got != "an answer" {
		t.Fatalf("got %q, err %v", got, err)
	}
	recorded, _ := os.ReadFile(argsFile)
	want := strings.Join([]string{dir, "-p", "--no-session-persistence", "--model", "haiku", "--permission-mode", "plan", "what?"}, "\n") + "\n"
	if string(recorded) != want {
		t.Errorf("claude ran with:\n%s\nwant:\n%s", recorded, want)
	}
}

func TestAskHaikuFailure(t *testing.T) {
	fakeClaude(t, "", 3)
	if _, err := AskHaiku(context.Background(), t.TempDir(), "what?"); err == nil {
		t.Error("a failing claude must return an error")
	}
}

func TestEvalCondition(t *testing.T) {
	cases := []struct {
		answer string
		want   bool
	}{
		{"YES", true},
		{"yes, it does", true},
		{"  Yes\n", true},
		{"NO", false},
		{"not really", false},
		{"", false},
	}
	for _, c := range cases {
		argsFile := fakeClaude(t, c.answer, 0)
		got, answer, err := EvalCondition(context.Background(), t.TempDir(), "tests pass", "all green")
		if err != nil || got != c.want || answer != strings.TrimSpace(c.answer) {
			t.Errorf("answer %q: got %v, %q, err %v, want %v", c.answer, got, answer, err, c.want)
		}
		recorded, _ := os.ReadFile(argsFile)
		for _, part := range []string{"Condition: tests pass", "<message>\nall green\n</message>"} {
			if !strings.Contains(string(recorded), part) {
				t.Errorf("prompt is missing %q:\n%s", part, recorded)
			}
		}
	}
}

func TestEvalConditionFailure(t *testing.T) {
	fakeClaude(t, "YES", 1)
	got, _, err := EvalCondition(context.Background(), t.TempDir(), "c", "r")
	if err == nil || got || !strings.Contains(err.Error(), "condition check failed") {
		t.Errorf("got %v, err %v", got, err)
	}
}

func TestSummarize(t *testing.T) {
	cases := []struct {
		answer, summary string
		asksYou         bool
	}{
		{"Asks which branch to merge\nYES", "Asks which branch to merge", true},
		{"\n  Needs approval to push\n\nyes.\n", "Needs approval to push", true},
		{"Opened PR #12\n**NO**", "Opened PR #12", false},
		{"Line 1: Asks which branch\nLine 2: YES", "Asks which branch", true},
		{"No changes needed\nNO", "No changes needed", false},
		{"Yes, the tests pass now\nNO", "Yes, the tests pass now", false},
		{"YES\nAsks which branch to merge", "Asks which branch to merge", true},
		{"Fixed the flaky test", "Fixed the flaky test", false},
		{"NO", "", false},
		{"Nothing to change\nmore", "Nothing to change", false},
		{"No-op refactor\nmore", "No-op refactor", false},
	}
	for _, c := range cases {
		argsFile := fakeClaude(t, c.answer, 0)
		summary, asksYou, err := Summarize(context.Background(), t.TempDir(), "done")
		if err != nil || summary != c.summary || asksYou != c.asksYou {
			t.Errorf("answer %q: got %q, %v, err %v, want %q, %v", c.answer, summary, asksYou, err, c.summary, c.asksYou)
		}
		recorded, _ := os.ReadFile(argsFile)
		if !strings.Contains(string(recorded), "<reply>\ndone\n</reply>") {
			t.Errorf("prompt is missing the reply:\n%s", recorded)
		}
	}
}

func TestHookCommandFallsBackToDroverOnPath(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	onPath := filepath.Join(dir, "on-path")
	script := "#!/bin/sh\nprintf '%s ' \"$@\" > '" + onPath + "'\n"
	os.WriteFile(filepath.Join(bin, "drover"), []byte(script), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	events := filepath.Join(dir, "it's events.jsonl")

	moved := filepath.Join(dir, "moved", "drover")
	if out, err := exec.Command("sh", "-c", hookCommand(moved, "hook", events)).CombinedOutput(); err != nil {
		t.Fatalf("hook with a moved binary failed: %v: %s", err, out)
	}
	if got, _ := os.ReadFile(onPath); string(got) != "hook "+events+" " {
		t.Errorf("drover on PATH got %q, want the hook and its events file", got)
	}

	os.Remove(onPath)
	installed := filepath.Join(dir, "installed")
	os.WriteFile(installed, []byte("#!/bin/sh\nexit 3\n"), 0o755)
	err := exec.Command("sh", "-c", hookCommand(installed, "hook-gate", events)).Run()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 3 {
		t.Errorf("hook with the binary in place = %v, want its own exit code 3", err)
	}
	if _, err := os.Stat(onPath); err == nil {
		t.Error("the drover on PATH ran though the binary was in place")
	}
}

func TestRecordHookIgnoresWhatIsNotJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	for _, payload := range []string{"", "   ", "not json", `{"hook_event_name":"Stop"`} {
		RecordHook(path, strings.NewReader(payload))
	}
	if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
		t.Errorf("garbage was recorded: %q", data)
	}
	RecordHook(filepath.Join(path, "below-a-file"), strings.NewReader(`{"hook_event_name":"Stop"}`))
}

func TestReadEvents(t *testing.T) {
	dir := t.TempDir()

	if events, offset, err := ReadEvents(filepath.Join(dir, "missing.jsonl"), 7); err != nil || len(events) != 0 || offset != 7 {
		t.Errorf("a missing file = %v, %d, %v; want nothing read and the offset kept", events, offset, err)
	}
	if _, _, err := ReadEvents(dir, 0); err == nil {
		t.Error("reading a directory is not an error")
	}

	path := filepath.Join(dir, "events.jsonl")
	os.WriteFile(path, []byte(strings.Join([]string{
		`{"hook_event_name":"SessionStart"}`,
		`not json`,
		`{"session_id":"no-name"}`,
		`{"hook_event_name":"Stop"}`,
		"",
	}, "\n")), 0o644)
	events, _, err := ReadEvents(path, 0)
	if err != nil || len(events) != 2 || events[0].Name != "SessionStart" || events[1].Name != "Stop" {
		t.Errorf("events = %+v, %v; want the two well-formed, named ones", events, err)
	}
}

func TestEventReplyFallsBackToTheTranscript(t *testing.T) {
	transcript := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(transcript, []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"from transcript"}]}}`+"\n"), 0o644)

	for name, c := range map[string]struct {
		ev   Event
		want string
	}{
		"the payload wins":           {Event{LastAssistantMessage: "from payload", TranscriptPath: transcript}, "from payload"},
		"older payloads use the log": {Event{TranscriptPath: transcript}, "from transcript"},
		"no transcript":              {Event{}, ""},
		"unreadable transcript":      {Event{TranscriptPath: filepath.Join(t.TempDir(), "missing")}, ""},
	} {
		if got := c.ev.Reply(); got != c.want {
			t.Errorf("%s: Reply = %q, want %q", name, got, c.want)
		}
	}
}

func TestCreatedPRsOnlyCountsWhatABashCommandCreated(t *testing.T) {
	const url = "https://github.com/o/r/pull/12"
	event := func(name, tool, command string) Event {
		ev := Event{Name: name, ToolName: tool, ToolResponse: json.RawMessage(`{"stdout":"` + url + `"}`)}
		ev.ToolInput = json.RawMessage(fmt.Sprintf(`{"command":%q}`, command))
		return ev
	}
	for name, c := range map[string]struct {
		ev   Event
		want bool
	}{
		"created by Bash":        {event("PostToolUse", "Bash", "gh pr create --fill"), true},
		"before the tool ran":    {event("PreToolUse", "Bash", "gh pr create --fill"), false},
		"another tool":           {event("PostToolUse", "Edit", "gh pr create --fill"), false},
		"only looked at":         {event("PostToolUse", "Bash", "gh pr view 12"), false},
		"gh pr create in a word": {event("PostToolUse", "Bash", "ngh pr created"), false},
	} {
		if got := len(c.ev.CreatedPRs()) == 1; got != c.want {
			t.Errorf("%s: CreatedPRs = %v, want a PR: %v", name, c.ev.CreatedPRs(), c.want)
		}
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
