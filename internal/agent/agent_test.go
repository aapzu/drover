package agent

import (
	"context"
	"encoding/json"
	"errors"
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
	if events[1].Name != "Stop" || events[1].LastAssistantMessage != "ok" {
		t.Errorf("bad stop event: %+v", events[1])
	}
	again, offset2, _ := ReadEvents(path, offset)
	if len(again) != 0 || offset2 != offset {
		t.Errorf("partial line was consumed: %d events, offset %d→%d", len(again), offset, offset2)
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

// answering is an Asker that answers every prompt with answer, or fails with
// err, and keeps the last prompt in *prompt.
func answering(answer string, err error, prompt *string) Asker {
	return func(_ context.Context, _, p string) (string, error) {
		*prompt = p
		return strings.TrimSpace(answer), err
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
		var prompt string
		got, answer, err := EvalCondition(context.Background(), answering(c.answer, nil, &prompt), t.TempDir(), "tests pass", "all green")
		if err != nil || got != c.want || answer != strings.TrimSpace(c.answer) {
			t.Errorf("answer %q: got %v, %q, err %v, want %v", c.answer, got, answer, err, c.want)
		}
		for _, part := range []string{"Condition: tests pass", "<message>\nall green\n</message>"} {
			if !strings.Contains(prompt, part) {
				t.Errorf("prompt is missing %q:\n%s", part, prompt)
			}
		}
	}
}

func TestEvalConditionFailure(t *testing.T) {
	var prompt string
	got, _, err := EvalCondition(context.Background(), answering("YES", errors.New("exit status 1"), &prompt), t.TempDir(), "c", "r")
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
		var prompt string
		summary, asksYou, err := Summarize(context.Background(), answering(c.answer, nil, &prompt), t.TempDir(), "done")
		if err != nil || summary != c.summary || asksYou != c.asksYou {
			t.Errorf("answer %q: got %q, %v, err %v, want %q, %v", c.answer, summary, asksYou, err, c.summary, c.asksYou)
		}
		if !strings.Contains(prompt, "<reply>\ndone\n</reply>") {
			t.Errorf("prompt is missing the reply:\n%s", prompt)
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
	if out, err := exec.Command("sh", "-c", HookCommand(moved, "hook "+ShellQuote(events))).CombinedOutput(); err != nil {
		t.Fatalf("hook with a moved binary failed: %v: %s", err, out)
	}
	if got, _ := os.ReadFile(onPath); string(got) != "hook "+events+" " {
		t.Errorf("drover on PATH got %q, want the hook and its events file", got)
	}

	os.Remove(onPath)
	installed := filepath.Join(dir, "installed")
	os.WriteFile(installed, []byte("#!/bin/sh\nexit 3\n"), 0o755)
	err := exec.Command("sh", "-c", HookCommand(installed, "hook-gate "+ShellQuote(events))).Run()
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

func TestFirstLine(t *testing.T) {
	long := strings.Repeat("x", 100)
	cases := []struct{ name, in, want string }{
		{"single line", "hello", "hello"},
		{"takes the first line", "one\ntwo", "one"},
		{"trims first", "\n  one\ntwo\n", "one"},
		{"exactly 80", long[:80], long[:80]},
		{"truncates", long, long[:77] + "…"},
		{"truncates whole characters", strings.Repeat("ä", 100), strings.Repeat("ä", 77) + "…"},
		{"empty", "", ""},
	}
	for _, c := range cases {
		if got := FirstLine(c.in); got != c.want {
			t.Errorf("%s: FirstLine = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestProcessAliveAndTerminate(t *testing.T) {
	if ProcessAlive(0) || ProcessAlive(-1) {
		t.Error("a non-positive pid is not alive")
	}
	if !ProcessAlive(os.Getpid()) {
		t.Error("the test process is alive")
	}

	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reaped := make(chan struct{})
	go func() { cmd.Wait(); close(reaped) }()
	t.Cleanup(func() { cmd.Process.Kill() })

	if !ProcessAlive(cmd.Process.Pid) {
		t.Fatal("the sleep process is not alive")
	}
	if err := Terminate(cmd.Process.Pid); err != nil {
		t.Fatal(err)
	}
	<-reaped
	if ProcessAlive(cmd.Process.Pid) {
		t.Error("the process survived Terminate")
	}
	if err := Terminate(cmd.Process.Pid); err != nil {
		t.Errorf("terminating a gone process: %v", err)
	}
}

func TestEventsWithOddToolInputsAreStillRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	lines := `{"hook_event_name":"PostToolUse","tool_name":"mcp__x__y","tool_input":{"id":123,"prompt":{"a":1},"reason":[1],"delaySeconds":"soon"}}` + "\n" +
		`{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"gh pr create"},"tool_response":"https://github.com/a/b/pull/1"}` + "\n"
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	events, _, err := ReadEvents(path, 0)
	if err != nil || len(events) != 2 {
		t.Fatalf("read %d events, %v; want both", len(events), err)
	}
	if got := events[1].CreatedPRs(); len(got) != 1 {
		t.Errorf("created PRs = %v", got)
	}
}

func TestWithin(t *testing.T) {
	cases := []struct {
		root, path string
		want       bool
	}{
		{"/a/b", "/a/b", true},
		{"/a/b", "/a/b/c", true},
		{"/a/b", "/a/b/c/d", true},
		{"/a/b", "/a/bc", false},
		{"/a/b", "/a", false},
		{"/a/b", "/x/a/b", false},
	}
	for _, c := range cases {
		if got := Within(c.root, c.path); got != c.want {
			t.Errorf("Within(%q, %q) = %v, want %v", c.root, c.path, got, c.want)
		}
	}
}

func TestShortID(t *testing.T) {
	for in, want := range map[string]string{
		"11111111-2222-3333": "11111111",
		"12345678":           "12345678",
		"abc":                "abc",
		"":                   "",
	} {
		if got := ShortID(in); got != want {
			t.Errorf("ShortID(%q) = %q, want %q", in, got, want)
		}
	}
}
