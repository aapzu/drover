package codex

import (
	"context"
	"encoding/json"
	"github.com/BurntSushi/toml"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aapzu/drover/internal/agent"
	"github.com/aapzu/drover/internal/claude"
)

func TestArgvFresh(t *testing.T) {
	argv := Launch{Exe: "/bin/drover", PermissionMode: "acceptEdits", Model: "gpt-5.6-sol", Effort: "high", SystemPrompt: `say "hi"`, Prompt: "fix it"}.Argv()
	got := strings.Join(argv, " ")
	for _, want := range []string{
		"-s workspace-write -a on-request",
		"-m gpt-5.6-sol",
		`-c model_reasoning_effort="high"`,
		`-c developer_instructions="say \"hi\""`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("argv lacks %q:\n%s", want, got)
		}
	}
	if argv[0] != "codex" || argv[1] == "resume" {
		t.Errorf("a fresh launch runs codex itself: %v", argv[:2])
	}
	if !slices.Equal(argv[len(argv)-2:], []string{"--", "fix it"}) {
		t.Errorf("the prompt comes last: %v", argv)
	}
}

func TestArgvResume(t *testing.T) {
	argv := Launch{Exe: "/bin/drover", SessionID: "abc", Resume: true, Prompt: "ignored"}.Argv()
	if argv[1] != "resume" || argv[len(argv)-1] != "abc" || slices.Contains(argv, "ignored") {
		t.Errorf("resume argv %v", argv)
	}
	if !slices.Contains(argv, `tui.resume_cwd="current"`) {
		t.Errorf("a resume in a new worktree would ask which directory to use: %v", argv)
	}
}

func TestModeArgs(t *testing.T) {
	want := map[string][]string{
		"plan":              {"-s", "read-only", "-a", "on-request"},
		"default":           {"-s", "workspace-write", "-a", "on-request", "-c", `approvals_reviewer="user"`},
		"acceptEdits":       {"-s", "workspace-write", "-a", "on-request", "-c", `approvals_reviewer="user"`},
		"auto":              {"-s", "workspace-write", "-a", "on-request", "-c", `approvals_reviewer="auto_review"`},
		"dontAsk":           {"-s", "workspace-write", "-a", "never"},
		"bypassPermissions": {"--dangerously-bypass-approvals-and-sandbox"},
	}
	for _, mode := range claude.PermissionModes() {
		got := modeArgs(mode)
		if got == nil {
			t.Errorf("mode %q has no mapping, so Codex would run on your config.toml", mode)
		} else if !slices.Equal(got, want[mode]) {
			t.Errorf("mode %q: got %q, want %q", mode, got, want[mode])
		}
	}
	if modeArgs("") != nil {
		t.Error("no mode leaves Codex's own config")
	}
	if got := modeArgs("someNewMode"); !slices.Equal(got, []string{"-s", "read-only", "-a", "on-request", "-c", `approvals_reviewer="user"`}) {
		t.Errorf("an unknown mode gets %q, want the strictest sandbox", got)
	}
}

func TestHookCommandSurvivesQuoting(t *testing.T) {
	exe := "/Users/me/Application Support/it's/drover"
	arg := HookArgs(exe)[1]
	_, raw, _ := strings.Cut(arg, "command=")
	raw, _, _ = strings.Cut(raw, ",timeout=")
	var command string
	if err := json.Unmarshal([]byte(raw), &command); err != nil {
		t.Fatalf("command isn't a TOML basic string: %s", raw)
	}
	quoted := `'/Users/me/Application Support/it'\''s/drover'`
	if want := "if [ -x " + quoted + " ]; then exec " + quoted + " hook-env; else exec drover hook-env; fi"; command != want {
		t.Errorf("command\n%s\nwant\n%s", command, want)
	}
}

func TestSystemPromptSurvivesQuoting(t *testing.T) {
	prompt := "Line \"one\"\nLine `two` with $VAR & <tags>"
	argv := Launch{SystemPrompt: prompt}.Argv()
	for _, a := range argv {
		if raw, ok := strings.CutPrefix(a, "developer_instructions="); ok {
			var got string
			if err := json.Unmarshal([]byte(raw), &got); err != nil || got != prompt {
				t.Errorf("got %q, %v", got, err)
			}
			return
		}
	}
	t.Error("no developer_instructions")
}

func TestHookArgsStaySameAcrossSessions(t *testing.T) {
	a, b := HookArgs("/bin/drover"), HookArgs("/bin/drover")
	if !slices.Equal(a, b) {
		t.Fatal("hook args differ between launches")
	}
	joined := strings.Join(a, "\n")
	for _, name := range hookEvents {
		if !strings.Contains(joined, "hooks."+name+"=") {
			t.Errorf("no hook for %s", name)
		}
	}
	if !strings.Contains(joined, "hook-env") {
		t.Errorf("hooks don't run hook-env:\n%s", joined)
	}
}

func TestRecordEnvHook(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	t.Setenv(EventsVar, path)
	RecordEnvHook(strings.NewReader("{\n \"hook_event_name\": \"Stop\"\n}"))
	data, _ := os.ReadFile(path)
	if string(data) != `{"hook_event_name":"Stop"}`+"\n" {
		t.Errorf("recorded %q", data)
	}
	t.Setenv(EventsVar, "")
	RecordEnvHook(strings.NewReader(`{"hook_event_name":"Stop"}`))
}

func writeRollout(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLastAssistantText(t *testing.T) {
	path := writeRollout(t,
		`{"type":"session_meta","payload":{"id":"x"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"first"}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"again"}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"second"}]}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"shell"}}`,
	)
	if got := LastAssistantText(path); got != "second" {
		t.Errorf("got %q", got)
	}
	events := writeRollout(t,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"older"}]}}`,
		`{"type":"event_msg","payload":{"type":"agent_message","message":"latest"}}`,
	)
	if got := LastAssistantText(events); got != "latest" {
		t.Errorf("agent_message: got %q", got)
	}
	blank := writeRollout(t,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"older"}]}}`,
		`{"type":"event_msg","payload":{"type":"agent_message","message":"  "}}`,
	)
	if got := LastAssistantText(blank); got != "older" {
		t.Errorf("blank agent_message: got %q", got)
	}
}

func TestInterrupted(t *testing.T) {
	before := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	aborted := writeRollout(t,
		`{"timestamp":"2026-01-01T00:00:05Z","type":"event_msg","payload":{"type":"task_started"}}`,
		`{"timestamp":"2026-01-01T00:00:09Z","type":"event_msg","payload":{"type":"turn_aborted"}}`,
	)
	if !Interrupted(aborted, before) {
		t.Error("an abort after the time is an interrupt")
	}
	if Interrupted(aborted, before.Add(time.Minute)) {
		t.Error("an abort before the time is an earlier turn's")
	}
	working := writeRollout(t,
		`{"timestamp":"2026-01-01T00:00:09Z","type":"event_msg","payload":{"type":"turn_aborted"}}`,
		`{"timestamp":"2026-01-01T00:00:10Z","type":"event_msg","payload":{"type":"user_message"}}`,
	)
	if Interrupted(working, before) {
		t.Error("a new prompt after the abort starts another turn")
	}
}

func TestBackgroundDone(t *testing.T) {
	activity := func(kind, id string) string {
		return `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"SubAgentActivity","kind":"` + kind + `","agent_thread_id":"` + id + `","agent_path":"/root/x"}}}`
	}
	path := writeRollout(t,
		activity("started", "a1"),
		activity("started", "a2"),
		activity("completed", "a1"),
		`{"type":"event_msg","payload":{"type":"agent_message","message":"SubAgentActivity"}}`,
	)
	done, offset, err := BackgroundDone(path, 0)
	if err != nil || !slices.Equal(done, []string{"a1"}) || offset == 0 {
		t.Fatalf("BackgroundDone = %v, %d, %v; want [a1]", done, offset, err)
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(activity("interrupted", "a2") + "\n")
	f.Close()
	if done, _, _ := BackgroundDone(path, offset); !slices.Equal(done, []string{"a2"}) {
		t.Errorf("after the offset: %v, want the interrupted [a2]", done)
	}
}

func TestAsk(t *testing.T) {
	bin := t.TempDir()
	args := filepath.Join(bin, "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + args + "'\nwhile [ $# -gt 0 ]; do if [ \"$1\" = -o ]; then printf '  an answer\\n' > \"$2\"; fi; shift; done\n"
	os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	got, err := Ask(context.Background(), t.TempDir(), "gpt-5.6-luna", "what?")
	if err != nil || got != "an answer" {
		t.Fatalf("got %q, err %v", got, err)
	}
	recorded, _ := os.ReadFile(args)
	for _, want := range []string{"exec\n", "--ephemeral\n", "-s\nread-only\n", "-m\ngpt-5.6-luna\n", "--\nwhat?\n"} {
		if !strings.Contains(string(recorded), want) {
			t.Errorf("codex ran without %q:\n%s", want, recorded)
		}
	}
}

func TestWithOwnInstructions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	if got := WithOwnInstructions("board"); got != "board" {
		t.Errorf("without a config.toml: %q", got)
	}
	os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"x\"\ndeveloper_instructions = \"\"\"\nBe terse.\n\"\"\"\n"), 0o644)
	if got := WithOwnInstructions("board"); got != "Be terse.\n\nboard" {
		t.Errorf("your instructions come first: %q", got)
	}
	if got := WithOwnInstructions(""); got != "Be terse." {
		t.Errorf("no board prompt: %q", got)
	}
	os.WriteFile(filepath.Join(home, "config.toml"), []byte("not = = toml"), 0o644)
	if got := WithOwnInstructions("board"); got != "board" {
		t.Errorf("an unreadable config: %q", got)
	}
}

func TestModels(t *testing.T) {
	bin := t.TempDir()
	catalog := `{"models":[{"slug":"gpt-b","visibility":"list"},{"slug":"hidden","visibility":"hide"},{"slug":"gpt-a","visibility":"list"}]}`
	os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\n[ \"$1 $2\" = \"debug models\" ] && echo '"+catalog+"'\n"), 0o755)
	t.Setenv("PATH", bin)
	got, err := Models(context.Background())
	if err != nil || !slices.Equal(got, []string{"gpt-b", "gpt-a"}) {
		t.Errorf("Models = %q, %v; want the listed ones in catalog order", got, err)
	}
}

func TestArgvTurnsOffTheWorkspace(t *testing.T) {
	for _, l := range []Launch{{Exe: "/d"}, {Exe: "/d", Resume: true, SessionID: "cx-1"}} {
		argv := strings.Join(l.Argv(), " ")
		if !strings.Contains(argv+" ", " --disable tui_workspace ") {
			t.Errorf("resume %t leaves the workspace on: %s", l.Resume, argv)
		}
	}
}

func TestTomlStringParsesBack(t *testing.T) {
	for _, s := range []string{"plain", "quote \" and \\ back", "line\nbreak\ttab", "del\x7f", "<html> & ünïcode"} {
		var got struct{ V string }
		if _, err := toml.Decode("v = "+tomlString(s), &got); err != nil || got.V != s {
			t.Errorf("tomlString(%q) = %s: decoded %q, %v", s, tomlString(s), got.V, err)
		}
	}
}

func TestStartScreen(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, screen, kind, root string
	}{
		{"worktree", `
  Folder access

  /private/tmp/trust/wt

  Note: You’re in a subdirectory of a Git project. Trusting will apply to the repository root:
  /private/tmp/trust/repo

  Trust this folder? Codex can read, edit, and run files here, subject to your permission settings.

› 1. Trust and continue
  2. Back to Agent Command Center
`, ScreenFolder, "/private/tmp/trust/repo"},
		{"wrapped", `
  Folder access
  /private/tmp/trust/wt
  Note: You’re in a subdirectory of a Git project. Trusting will apply to the
  repository root:
  /private/tmp/claude-502/s/813421136285/scratchpad/trust/a-very-long-reposit
  ory-name
  Trust this folder? Codex can read, edit, and run files here, subject to your
`, ScreenFolder, "/private/tmp/claude-502/s/813421136285/scratchpad/trust/a-very-long-repository-name"},
		{"repo root", `
  Folder access
  /Users/me/repo
  Trust this folder? Codex can read, edit, and run files here.
› 1. Trust and continue
`, ScreenFolder, "/Users/me/repo"},
		{"note without a root", `
  Folder access
  /Users/me/repo/sub
  Note: Codex says something new here.
  Trust this folder?
`, ScreenFolder, "/Users/me/repo/sub"},
		{"spaces", `
  Folder access
  /Users/me/my repo
  Trust this folder?
`, ScreenFolder, "/Users/me/my repo"},
		{"home", `
  Folder access
  ~/repo
  Trust this folder?
`, ScreenFolder, home + "/repo"},
		{"hooks", `
  Hooks need review
  2 hooks are new or changed.
  Hooks can run outside the sandbox after you trust them.
› 1. Review hooks
  2. Trust all and continue
`, ScreenHooks, ""},
		{"main screen", `
  >_ OpenAI Codex (v0.178.0)
     /Users/me/repo
› Ask Codex to do anything
`, "", ""},
	}
	for _, c := range cases {
		if kind, root := StartScreen(c.screen); kind != c.kind || root != c.root {
			t.Errorf("%s: got %q %q, want %q %q", c.name, kind, root, c.kind, c.root)
		}
	}
}

func TestHookArgsHoldPlanApprovals(t *testing.T) {
	var prompt string
	for _, arg := range HookArgs("/bin/drover") {
		if strings.HasPrefix(arg, "hooks.UserPromptSubmit=") {
			prompt = arg
		}
	}
	if !strings.Contains(prompt, "hook-gate-env") || !strings.Contains(prompt, "timeout=660") {
		t.Errorf("UserPromptSubmit doesn't hold approvals past the gate's own timeout: %s", prompt)
	}
	if r := strings.Index(prompt, "hook-env"); r < 0 || r > strings.Index(prompt, "hook-gate-env") {
		t.Errorf("the prompt must be recorded before it is held, or nothing opens the gate: %s", prompt)
	}
	var hooks map[string]any
	if _, err := toml.Decode(strings.TrimPrefix(prompt, "hooks."), &hooks); err != nil {
		t.Errorf("the hook isn't TOML: %v", err)
	}
}

func TestImplementsPlan(t *testing.T) {
	for prompt, want := range map[string]bool{
		"Implement the plan.": true,
		"Read the approved plan at /home/me/.codex/attachments/x/approved-plan.md and implement it.": true,
		"Implement the plan, but skip step 2.":                                                       false,
		"":                                                                                           false,
	} {
		if got := ImplementsPlan(prompt); got != want {
			t.Errorf("ImplementsPlan(%q) = %v", prompt, got)
		}
	}
}

func TestWaitPlanGateHook(t *testing.T) {
	events := filepath.Join(t.TempDir(), "events.jsonl")
	t.Setenv(EventsVar, events)
	gate := agent.PlanGatePath(events)
	if err := agent.OpenPlanGate(gate); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		WaitPlanGateHook(strings.NewReader(`{"prompt":"Implement the plan."}`))
		close(done)
	}()
	if !agent.PlanGateHeld(gate, 2*time.Second) {
		t.Fatal("an approval isn't held at an open gate")
	}
	other := make(chan struct{})
	go func() {
		WaitPlanGateHook(strings.NewReader(`{"prompt":"change step 2"}`))
		close(other)
	}()
	select {
	case <-other:
	case <-time.After(2 * time.Second):
		t.Error("a revision is held at the gate")
	}
	agent.ClosePlanGate(gate)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Error("closing the gate doesn't release the approval")
	}
}

func TestProposedPlan(t *testing.T) {
	plan := []string{
		`{"type":"event_msg","payload":{"type":"task_started"}}`,
		`{"type":"event_msg","payload":{"type":"user_message","message":"plan it"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"Plan","text":"## Steps"}}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"<proposed_plan>\n## Steps\n</proposed_plan>"}]}}`,
		`{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":null}}`,
	}
	if !ProposedPlan(writeRollout(t, plan...)) {
		t.Error("a turn ending in a plan proposes it")
	}
	next := append(slices.Clone(plan),
		`{"type":"event_msg","payload":{"type":"task_started"}}`,
		`{"type":"event_msg","payload":{"type":"user_message","message":"Implement the plan."}}`,
		`{"type":"event_msg","payload":{"type":"task_complete"}}`,
	)
	if ProposedPlan(writeRollout(t, next...)) {
		t.Error("an earlier turn's plan is proposed again")
	}
	plain := writeRollout(t,
		`{"type":"event_msg","payload":{"type":"task_started"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage"}}}`,
		`{"type":"event_msg","payload":{"type":"task_complete"}}`,
	)
	if ProposedPlan(plain) || ProposedPlan(filepath.Join(t.TempDir(), "missing.jsonl")) {
		t.Error("a turn without a plan proposes one")
	}
}

func TestReadsTheScreen(t *testing.T) {
	composer := "› Ask Codex to do anything\n  GPT-6.3-Astra low · ~/repo\n  ← for agents · ? for shortcuts      ⚠ 2 warnings · f2 to view"
	planning := "› Ask Codex to do anything\n  ← for agents · ? for shortcuts      Plan mode (⇧tab to cycle) · ⚠ 2 warnings"
	trust := "  Trust this folder?\n› 1. Trust and continue\n  2. Back to Agent Command Center\n  enter continue · esc back · ⌃c quit"
	if !Composing(composer) || Planning(composer) {
		t.Error("the default composer")
	}
	if !Composing(planning) || !Planning(planning) {
		t.Error("the Plan mode composer")
	}
	if Composing(trust) {
		t.Error("a trust question isn't the composer")
	}
}
