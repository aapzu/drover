package codex

import (
	"bufio"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Assistant is the board's assistant on Codex. Its sandbox may read anything
// but write only StateDir and the temp directories, and reach only Hosts.
type Assistant struct {
	Exe          string
	Dir          string
	StateDir     string
	Hosts        []string
	Tools        []string
	Model        string
	SystemPrompt string
}

const assistantProfile = "drover-assistant"

// offFeatures are the Codex tools the assistant has no use for.
var offFeatures = []string{"apps", "plugins", "browser_use", "computer_use", "image_generation", "memories", "goals"}

// PanelArgv runs the assistant's TUI. It passes only the SessionStart hook,
// which tells drover the panel's conversation.
func (a Assistant) PanelArgv(id string, resume bool) []string {
	argv := []string{"codex"}
	if resume {
		argv = append(argv, "resume")
	}
	argv = append(argv, hookArgs(a.Exe, []string{"SessionStart"})...)
	argv = append(argv, "--disable", "tui_workspace")
	argv = append(argv, a.args(`"on-request"`)...)
	if resume {
		argv = append(argv, id)
	}
	return argv
}

// ExecArgv answers the prompt on stdin, writing the answer to out. A new
// conversation also prints its events, thread.started among them, to stdout.
func (a Assistant) ExecArgv(id string, resume bool, out string) []string {
	argv := []string{"codex", "exec"}
	if resume {
		argv = append(argv, "resume")
	}
	if !resume {
		argv = append(argv, "--json")
	}
	argv = append(argv, "-o", out)
	argv = append(argv, a.args(`"never"`)...)
	if resume {
		argv = append(argv, id)
	}
	return append(argv, "-")
}

func (a Assistant) args(approval string) []string {
	var args []string
	for _, f := range offFeatures {
		args = append(args, "--disable", f)
	}
	if len(a.Hosts) > 0 {
		args = append(args, "--enable", "network_proxy")
	}
	if a.Model != "" {
		args = append(args, "-m", a.Model)
	}
	writable := map[string]string{":root": "read", ":tmpdir": "write", ":slash_tmp": "write", a.StateDir: "write"}
	domains := make(map[string]string, len(a.Hosts))
	for _, h := range a.Hosts {
		domains[h] = "allow"
	}
	profile := "permissions." + assistantProfile
	args = append(args,
		"-c", "default_permissions="+tomlString(assistantProfile),
		"-c", profile+".filesystem="+inlineTable(writable),
		"-c", profile+".network="+fmt.Sprintf(`{enabled=%t,mode="full",domains=%s}`, len(a.Hosts) > 0, inlineTable(domains)),
		"-c", "approval_policy="+approval,
		"-c", `approvals_reviewer="user"`,
		"-c", `web_search="disabled"`,
		"-c", `shell_environment_policy.set.GIT_OPTIONAL_LOCKS="0"`,
	)
	config := loadConfig()
	args = append(args, mcpArgs(a.mcpServers(config), a.Tools)...)
	if prompt := joinInstructions(config.DeveloperInstructions, a.SystemPrompt); prompt != "" {
		args = append(args, "-c", "developer_instructions="+tomlString(prompt))
	}
	return args
}

// mcpServers are the servers of your config.toml and of the repo's
// .codex/config.toml, which Codex loads in a trusted project.
func (a Assistant) mcpServers(config userConfig) []string {
	var project userConfig
	if a.Dir != "" {
		toml.DecodeFile(filepath.Join(a.Dir, ".codex", "config.toml"), &project)
	}
	names := slices.Concat(slices.Collect(maps.Keys(config.MCPServers)), slices.Collect(maps.Keys(project.MCPServers)))
	slices.Sort(names)
	return slices.Compact(names)
}

func inlineTable(m map[string]string) string {
	entries := make([]string, 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		entries = append(entries, tomlString(k)+"="+tomlString(m[k]))
	}
	return "{" + strings.Join(entries, ",") + "}"
}

// mcpArgs keeps the MCP servers of your config.toml to the tools in tools,
// mcp__<server>__<tool> patterns as Claude Code names them, and turns off
// the servers they don't name. mcp__<server>__* or mcp__<server> keeps all
// of a server's tools.
func mcpArgs(servers, tools []string) []string {
	allowed := map[string][]string{}
	whole := map[string]bool{}
	for _, t := range tools {
		server, tool := SplitTool(t)
		if tool == "" {
			whole[server] = true
		} else {
			allowed[server] = append(allowed[server], tool)
		}
	}
	var args []string
	for _, s := range servers {
		switch {
		case whole[s]:
		case len(allowed[s]) > 0:
			quoted := make([]string, len(allowed[s]))
			for i, tool := range allowed[s] {
				quoted[i] = tomlString(tool)
			}
			args = append(args, "-c", "mcp_servers."+s+".enabled_tools=["+strings.Join(quoted, ",")+"]")
		default:
			args = append(args, "-c", "mcp_servers."+s+".enabled=false")
		}
	}
	return args
}

// SplitTool splits an mcp__<server>__<tool> pattern; tool is "" for all of
// the server's tools.
func SplitTool(pattern string) (server, tool string) {
	server, tool, _ = strings.Cut(strings.TrimPrefix(pattern, "mcp__"), "__")
	if tool == "*" {
		tool = ""
	}
	return server, tool
}

// ThreadID is the conversation id in the events `codex exec --json` printed.
func ThreadID(events string) string {
	sc := bufio.NewScanner(strings.NewReader(events))
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		var ev struct {
			Type     string `json:"type"`
			ThreadID string `json:"thread_id"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Type == "thread.started" && ev.ThreadID != "" {
			return ev.ThreadID
		}
	}
	return ""
}

// RolloutPath is the rollout file of the session id, or "" when Codex has
// none.
func RolloutPath(id string) string {
	h := home()
	if h == "" || id == "" || strings.ContainsAny(id, `*?[\/`) {
		return ""
	}
	matches, _ := filepath.Glob(filepath.Join(h, "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl"))
	if len(matches) == 0 {
		return ""
	}
	return matches[0]
}
