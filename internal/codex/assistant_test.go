package codex

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// overrides decodes argv's -c values as the TOML lines Codex reads them as.
func overrides(t *testing.T, argv []string) map[string]any {
	t.Helper()
	var lines []string
	for i, a := range argv {
		if a == "-c" && i+1 < len(argv) {
			lines = append(lines, argv[i+1])
		}
	}
	got := map[string]any{}
	if _, err := toml.Decode(strings.Join(lines, "\n"), &got); err != nil {
		t.Fatalf("the -c overrides aren't TOML: %v\n%s", err, strings.Join(lines, "\n"))
	}
	return got
}

func dig(m map[string]any, path ...string) any {
	var v any = m
	for _, p := range path {
		mm, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = mm[p]
	}
	return v
}

func testAssistant(t *testing.T) Assistant {
	t.Helper()
	t.Setenv("CODEX_HOME", t.TempDir())
	return Assistant{
		Exe:          "/bin/drover",
		StateDir:     "/state/it's here",
		Hosts:        []string{"github.com", "*.githubusercontent.com"},
		Model:        "gpt-5.6-sol",
		SystemPrompt: "be the assistant",
	}
}

func TestAssistantSandbox(t *testing.T) {
	a := testAssistant(t)
	for name, argv := range map[string][]string{"panel": a.PanelArgv("", false), "exec": a.ExecArgv("", false, "/out")} {
		c := overrides(t, argv)
		if c["default_permissions"] != assistantProfile {
			t.Errorf("%s: default_permissions = %v", name, c["default_permissions"])
		}
		fs, _ := dig(c, "permissions", assistantProfile, "filesystem").(map[string]any)
		want := map[string]any{":root": "read", ":tmpdir": "write", ":slash_tmp": "write", a.StateDir: "write"}
		if len(fs) != len(want) {
			t.Errorf("%s: filesystem = %v, want %v", name, fs, want)
		}
		for k, v := range want {
			if fs[k] != v {
				t.Errorf("%s: filesystem[%q] = %v, want %v", name, k, fs[k], v)
			}
		}
		net, _ := dig(c, "permissions", assistantProfile, "network").(map[string]any)
		domains, _ := net["domains"].(map[string]any)
		if net["enabled"] != true || len(domains) != 2 || domains["github.com"] != "allow" || domains["*.githubusercontent.com"] != "allow" {
			t.Errorf("%s: network = %v", name, net)
		}
		if !strings.Contains(strings.Join(argv, " "), "--enable network_proxy") {
			t.Errorf("%s: domains need the network proxy: %v", name, argv)
		}
		if c["approvals_reviewer"] != "user" || c["web_search"] != "disabled" || dig(c, "shell_environment_policy", "set", "GIT_OPTIONAL_LOCKS") != "0" {
			t.Errorf("%s: overrides %v", name, c)
		}
		if c["developer_instructions"] != "be the assistant" || flagAfter(argv, "-m") != "gpt-5.6-sol" {
			t.Errorf("%s: instructions %v, model %q", name, c["developer_instructions"], flagAfter(argv, "-m"))
		}
		for _, f := range offFeatures {
			if !strings.Contains(strings.Join(argv, " "), "--disable "+f) {
				t.Errorf("%s: %s stays on", name, f)
			}
		}
	}
}

func flagAfter(argv []string, flag string) string {
	if i := slices.Index(argv, flag); i >= 0 && i+1 < len(argv) {
		return argv[i+1]
	}
	return ""
}

func TestAssistantPanelArgv(t *testing.T) {
	a := testAssistant(t)
	fresh := a.PanelArgv("", false)
	c := overrides(t, fresh)
	if fresh[0] != "codex" || fresh[1] == "resume" || c["approval_policy"] != "on-request" {
		t.Errorf("fresh panel %v", fresh)
	}
	hooks, _ := c["hooks"].(map[string]any)
	if _, ok := hooks["SessionStart"]; !ok || len(hooks) != 1 {
		t.Errorf("the panel needs only SessionStart: %v", hooks)
	}
	if !strings.Contains(strings.Join(fresh, " ")+" ", " --disable tui_workspace ") {
		t.Errorf("the workspace stays on: %v", fresh)
	}
	resumed := a.PanelArgv("cx-1", true)
	if resumed[1] != "resume" || resumed[len(resumed)-1] != "cx-1" {
		t.Errorf("resumed panel %v", resumed)
	}
}

func TestAssistantExecArgv(t *testing.T) {
	a := testAssistant(t)
	fresh := a.ExecArgv("", false, "/out.txt")
	if !slices.Equal(fresh[:5], []string{"codex", "exec", "--json", "-o", "/out.txt"}) || fresh[len(fresh)-1] != "-" {
		t.Errorf("fresh exec %v", fresh)
	}
	if c := overrides(t, fresh); c["approval_policy"] != "never" || c["hooks"] != nil {
		t.Errorf("exec must never ask and needs no hooks: %v", c)
	}
	resumed := a.ExecArgv("cx-1", true, "/out.txt")
	if resumed[2] != "resume" || slices.Contains(resumed, "--json") || !slices.Equal(resumed[len(resumed)-2:], []string{"cx-1", "-"}) {
		t.Errorf("resumed exec %v", resumed)
	}
}

func TestAssistantMCPServers(t *testing.T) {
	a := testAssistant(t)
	a.Tools = []string{"mcp__slack__read_channel", "mcp__slack__search", "mcp__github__*", "mcp__docs"}
	config := "[mcp_servers.slack]\ncommand = \"s\"\n[mcp_servers.github]\ncommand = \"g\"\n[mcp_servers.linear]\ncommand = \"l\"\n[mcp_servers.docs]\nurl = \"https://d\"\n"
	if err := os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	a.Dir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(a.Dir, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.Dir, ".codex", "config.toml"), []byte("[mcp_servers.repo_only]\ncommand = \"r\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	servers, _ := overrides(t, a.PanelArgv("", false))["mcp_servers"].(map[string]any)
	if got := dig(servers, "slack", "enabled_tools"); !slices.Equal(anyStrings(got), []string{"read_channel", "search"}) {
		t.Errorf("slack tools %v", got)
	}
	if dig(servers, "linear", "enabled") != false {
		t.Errorf("a server assistantTools doesn't name stays on: %v", servers["linear"])
	}
	if dig(servers, "repo_only", "enabled") != false {
		t.Errorf("the repo's own server stays on: %v", servers["repo_only"])
	}
	for _, s := range []string{"github", "docs"} {
		if servers[s] != nil {
			t.Errorf("%s is allowed whole but got %v", s, servers[s])
		}
	}
}

func anyStrings(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, x := range list {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

func TestThreadID(t *testing.T) {
	out := `{"type":"turn.started"}
not json
{"type":"thread.started","thread_id":"cx-9"}
{"type":"thread.started","thread_id":"later"}
`
	if got := ThreadID(out); got != "cx-9" {
		t.Errorf("ThreadID = %q", got)
	}
	if got := ThreadID(`{"type":"turn.completed"}`); got != "" {
		t.Errorf("no thread.started: %q", got)
	}
}

func TestRolloutPath(t *testing.T) {
	h := t.TempDir()
	t.Setenv("CODEX_HOME", h)
	dir := filepath.Join(h, "sessions", "2026", "12", "21")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-2026-12-21T10-00-00-cx-1.jsonl")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := RolloutPath("cx-1"); got != path {
		t.Errorf("RolloutPath = %q, want %q", got, path)
	}
	for _, id := range []string{"cx-2", "", "*"} {
		if got := RolloutPath(id); got != "" {
			t.Errorf("RolloutPath(%q) = %q", id, got)
		}
	}
}
