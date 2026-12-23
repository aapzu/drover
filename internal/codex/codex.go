// Package codex launches OpenAI's Codex CLI and reads what its sessions
// record. Codex's hooks send the same payload as Claude Code's, so their
// events go through the agent package's reader.
package codex

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/aapzu/drover/internal/agent"
)

// EventsVar names the file a session's hooks append to. The hook command
// reads it from the environment so it stays the same for every session, and
// Codex asks you to trust it only once.
const EventsVar = "DROVER_EVENTS"

var hookEvents = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "PostToolUse", "Stop", "SubagentStart", "SubagentStop"}

type Launch struct {
	Exe            string
	SessionID      string
	Resume         bool
	PermissionMode string
	Model          string
	Effort         string
	SystemPrompt   string
	Prompt         string
}

func (l Launch) Argv() []string {
	argv := []string{"codex"}
	if l.Resume {
		argv = append(argv, "resume")
	}
	argv = append(argv, HookArgs(l.Exe)...)
	argv = append(argv, "--disable", "tui_workspace")
	argv = append(argv, modeArgs(l.PermissionMode)...)
	if l.Model != "" {
		argv = append(argv, "-m", l.Model)
	}
	if l.Effort != "" {
		argv = append(argv, "-c", "model_reasoning_effort="+tomlString(l.Effort))
	}
	if l.SystemPrompt != "" {
		argv = append(argv, "-c", "developer_instructions="+tomlString(l.SystemPrompt))
	}
	if l.Resume {
		// Resume where drover starts it, such as the card's new worktree,
		// without asking whether to go back to the session's directory.
		return append(argv, "-c", `tui.resume_cwd="current"`, l.SessionID)
	}
	if l.Prompt != "" {
		argv = append(argv, "--", l.Prompt)
	}
	return argv
}

// HookArgs are the -c overrides that send every hook event to `<exe>
// hook-env`, which appends it to the file in $DROVER_EVENTS, and hold an
// approved plan in `<exe> hook-gate-env` until its worktree is ready.
func HookArgs(exe string) []string { return hookArgs(exe, hookEvents) }

func hookArgs(exe string, events []string) []string {
	command := tomlString(agent.HookCommand(exe, "hook-env"))
	gate := fmt.Sprintf(`,{hooks=[{type="command",command=%s,timeout=%d}]}`,
		tomlString(agent.HookCommand(exe, "hook-gate-env")), int((agent.PlanGateTimeout+time.Minute)/time.Second))
	var args []string
	for _, name := range events {
		matcher := ""
		if name == "PreToolUse" || name == "PostToolUse" || name == "PermissionRequest" {
			matcher = `matcher="*",`
		}
		extra := ""
		if name == "UserPromptSubmit" {
			extra = gate
		}
		args = append(args, "-c", fmt.Sprintf(`hooks.%s=[{%shooks=[{type="command",command=%s,timeout=10}]}%s]`, name, matcher, command, extra))
	}
	return args
}

// modeArgs maps drover's permission modes, which are Claude Code's, onto
// Codex's sandbox and approval policy. Codex has no plan launch mode, so plan
// runs read-only, and no policy between asking on request and never, so
// default is acceptEdits. Both name the reviewer because your config.toml may
// leave approvals to the auto-reviewer.
func modeArgs(mode string) []string {
	switch mode {
	case "plan":
		return []string{"-s", "read-only", "-a", "on-request"}
	case "default", "acceptEdits":
		return []string{"-s", "workspace-write", "-a", "on-request", "-c", `approvals_reviewer="user"`}
	case "auto":
		return []string{"-s", "workspace-write", "-a", "on-request", "-c", `approvals_reviewer="auto_review"`}
	case "dontAsk":
		return []string{"-s", "workspace-write", "-a", "never"}
	case "bypassPermissions":
		return []string{"--dangerously-bypass-approvals-and-sandbox"}
	case "":
		return nil
	}
	// A mode this mapping doesn't know gets the strictest sandbox rather than
	// whatever your config.toml allows.
	return []string{"-s", "read-only", "-a", "on-request", "-c", `approvals_reviewer="user"`}
}

// Efforts are the values model_reasoning_effort takes; not every model takes
// all of them.
var Efforts = []string{"low", "medium", "high", "xhigh", "max", "ultra"}

// tomlString quotes s as a TOML basic string. JSON's escapes are a subset of
// TOML's once HTML escaping is off.
func tomlString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.Encode(s)
	// TOML, unlike JSON, doesn't allow a raw DEL in a string.
	return strings.ReplaceAll(strings.TrimSuffix(buf.String(), "\n"), "\x7f", `\u007F`)
}

// RecordEnvHook is the body of `drover hook-env`: RecordHook into the file
// $DROVER_EVENTS names, or nothing when it is unset.
func RecordEnvHook(stdin io.Reader) {
	if path := os.Getenv(EventsVar); path != "" {
		agent.RecordHook(path, stdin)
	}
}

// PlanCommand puts Codex in Plan mode, which no launch flag can.
const PlanCommand = "/plan"

// ImplementsPlan reports whether prompt is what Codex submits when you approve
// a plan: in the same conversation, or handed to a fresh one.
func ImplementsPlan(prompt string) bool {
	return prompt == "Implement the plan." || strings.HasPrefix(prompt, "Read the approved plan at ")
}

// WaitPlanGateHook is the body of `drover hook-gate-env`, a UserPromptSubmit
// hook: it holds a prompt approving a plan at the plan gate next to the file
// $DROVER_EVENTS names.
func WaitPlanGateHook(stdin io.Reader) {
	events := os.Getenv(EventsVar)
	var ev agent.Event
	if events == "" || json.NewDecoder(stdin).Decode(&ev) != nil || !ImplementsPlan(ev.Prompt) {
		return
	}
	agent.WaitPlanGate(agent.PlanGatePath(events))
}

// Composing reports whether screen shows Codex waiting at an empty composer,
// not a trust prompt or a picker.
func Composing(screen string) bool { return strings.Contains(screen, "? for shortcuts") }

// Planning reports whether screen shows Codex in Plan mode.
func Planning(screen string) bool { return strings.Contains(screen, "Plan mode (") }

// rolloutLine is one line of a Codex session's rollout file.
type rolloutLine struct {
	Type    string `json:"type"`
	Payload struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Message string `json:"message"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Item struct {
			Type          string `json:"type"`
			Kind          string `json:"kind"`
			AgentThreadID string `json:"agent_thread_id"`
			Content       []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"item"`
	} `json:"payload"`
}

// LastAssistantText returns the agent's last message in the rollout at path.
func LastAssistantText(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := bytes.Split(data, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var l rolloutLine
		if json.Unmarshal(lines[i], &l) != nil {
			continue
		}
		if l.Type == "event_msg" && l.Payload.Type == "agent_message" && strings.TrimSpace(l.Payload.Message) != "" {
			return l.Payload.Message
		}
		if l.Type != "response_item" || l.Payload.Type != "message" || l.Payload.Role != "assistant" {
			continue
		}
		var texts []string
		for _, c := range l.Payload.Content {
			if strings.TrimSpace(c.Text) != "" {
				texts = append(texts, c.Text)
			}
		}
		if len(texts) > 0 {
			return strings.Join(texts, "\n")
		}
	}
	return ""
}

// rolloutTail is how much of the rollout's end Interrupted, midTurn and
// ProposedPlan read; the last turn's events are near it.
const rolloutTail = 64 << 10

// tail returns the complete lines in the last size bytes of path. partial
// reports that there is more to it: the file is longer, can't be read or has a
// last line still being written.
func tail(path string, size int64) (lines [][]byte, partial bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, true
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, true
	}
	start := max(0, info.Size()-size)
	data := make([]byte, info.Size()-start)
	if _, err := f.ReadAt(data, start); err != nil && err != io.EOF {
		return nil, true
	}
	if !bytes.HasSuffix(data, []byte("\n")) {
		return nil, true
	}
	return bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n")), start > 0
}

// ProposedPlan reports whether the last turn in the rollout at path ended with
// a plan for you to approve. Codex leaves the Stop hook's last message empty
// for it.
func ProposedPlan(path string) bool {
	lines, _ := tail(path, rolloutTail)
	for i := len(lines) - 1; i >= 0; i-- {
		if !bytes.Contains(lines[i], []byte(`"event_msg"`)) {
			continue
		}
		var l rolloutLine
		if json.Unmarshal(lines[i], &l) != nil {
			continue
		}
		switch {
		case l.Type == "event_msg" && l.Payload.Type == "item_completed" && l.Payload.Item.Type == "Plan":
			return true
		case l.Type == "event_msg" && (l.Payload.Type == "task_started" || l.Payload.Type == "user_message"):
			return false
		}
	}
	return false
}

// Interrupted reports whether the rollout's last turn event is an abort
// recorded after the given time. Codex fires no Stop hook for it.
func Interrupted(path string, after time.Time) bool {
	lines, _ := tail(path, rolloutTail)
	turn := lastTurn(lines, "")
	return turn.State == TurnAborted && turn.At.After(after)
}

// BackgroundDone returns the ids of the subagents the rollout recorded as
// finished after offset, and the new offset. An interrupted subagent fires no
// SubagentStop, so this is how drover learns it ended.
func BackgroundDone(path string, offset int64) ([]string, int64, error) {
	var ids []string
	offset, err := agent.ReadLines(path, offset, func(line []byte) {
		if !bytes.Contains(line, []byte(`"SubAgentActivity"`)) {
			return
		}
		var l rolloutLine
		if json.Unmarshal(line, &l) != nil || l.Payload.Type != "item_completed" {
			return
		}
		if it := l.Payload.Item; it.Type == "SubAgentActivity" && it.Kind != "started" && it.AgentThreadID != "" {
			ids = append(ids, it.AgentThreadID)
		}
	})
	return ids, offset, err
}

// midTurn reports whether the agent is working. A turn's end is the last thing
// written, so a long rollout without a turn event near its end is in one, and
// so is one with a line half written.
func midTurn(path string) bool {
	lines, partial := tail(path, rolloutTail)
	state := lastTurn(lines, "").State
	return state == TurnStarted || state == TurnUnknown && partial
}

func lastLine(s string) string { return s[strings.LastIndexByte(s, '\n')+1:] }

// Ask runs prompt through a one-shot, read-only Codex call in dir and returns
// its trimmed answer.
func Ask(ctx context.Context, dir, model, prompt string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	out, err := os.CreateTemp("", "drover-codex-*.txt")
	if err != nil {
		return "", err
	}
	out.Close()
	defer os.Remove(out.Name())
	args := []string{"exec", "--ephemeral", "--skip-git-repo-check", "-s", "read-only", "-o", out.Name()}
	if model != "" {
		args = append(args, "-m", model)
	}
	cmd := exec.CommandContext(ctx, "codex", append(args, "--", prompt)...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("%w: %s", err, agent.FirstLine(lastLine(msg)))
		}
		return "", err
	}
	answer, err := os.ReadFile(out.Name())
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(answer)), nil
}

// WithOwnInstructions is prompt after the developer_instructions in your
// config.toml, which passing prompt with -c would otherwise replace.
func WithOwnInstructions(prompt string) string {
	return joinInstructions(loadConfig().DeveloperInstructions, prompt)
}

func joinInstructions(own, prompt string) string {
	own = strings.TrimSpace(own)
	if own == "" || prompt == "" {
		return cmp.Or(prompt, own)
	}
	return own + "\n\n" + prompt
}

// home is $CODEX_HOME, or ~/.codex.
func home() string {
	if h := os.Getenv("CODEX_HOME"); h != "" {
		return h
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, ".codex")
}

type userConfig struct {
	DeveloperInstructions string         `toml:"developer_instructions"`
	MCPServers            map[string]any `toml:"mcp_servers"`
}

// loadConfig reads your config.toml. A config Codex can't read fails its own
// launch, which says why, so here it reads as empty.
func loadConfig() userConfig {
	var config userConfig
	if h := home(); h != "" {
		toml.DecodeFile(filepath.Join(h, "config.toml"), &config)
	}
	return config
}

// Models are the models Codex lists in its picker, as its catalog orders them.
func Models(ctx context.Context) ([]string, error) {
	out, err := exec.CommandContext(ctx, "codex", "debug", "models").Output()
	if err != nil {
		return nil, fmt.Errorf("codex debug models: %w", err)
	}
	var catalog struct {
		Models []struct {
			Slug       string `json:"slug"`
			Visibility string `json:"visibility"`
		} `json:"models"`
	}
	if err := json.Unmarshal(out, &catalog); err != nil {
		return nil, fmt.Errorf("codex debug models: %w", err)
	}
	var models []string
	for _, m := range catalog.Models {
		if m.Visibility == "list" && m.Slug != "" {
			models = append(models, m.Slug)
		}
	}
	return models, nil
}

// What StartScreen finds Codex asking before its first hook event.
const (
	ScreenFolder = "folder"
	ScreenHooks  = "hooks"
)

// StartScreen reports which question Codex's screen asks before the session
// starts: whether to trust the folder, with the directory it would trust, or
// whether to trust new hooks. Wrapped lines are joined, and ~ is expanded.
func StartScreen(screen string) (kind, root string) {
	var lines []string
	for line := range strings.Lines(screen) {
		lines = append(lines, strings.TrimSpace(line))
	}
	joined := strings.Join(lines, "")
	for _, question := range folderQuestions {
		m := question.FindStringSubmatch(joined)
		if m == nil {
			continue
		}
		root = m[1]
		if rest, ok := strings.CutPrefix(root, "~/"); ok {
			if home, err := os.UserHomeDir(); err == nil {
				root = filepath.Join(home, rest)
			}
		}
		return ScreenFolder, root
	}
	if strings.Contains(joined, "Hooks need review") {
		return ScreenHooks, ""
	}
	return "", ""
}

// folderQuestions find the folder Codex asks to trust: the repository root
// after its note, or else the folder itself.
var folderQuestions = []*regexp.Regexp{
	regexp.MustCompile(`repository ?root:(.*?)Trust ?this ?folder\?`),
	regexp.MustCompile(`Folder ?access(.*?)(?:Note:.*?)?Trust ?this ?folder\?`),
}
