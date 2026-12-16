// Package codex launches OpenAI's Codex CLI and reads what its sessions
// record. Codex's hooks send the same payload as Claude Code's, so their
// events go through the claude package's reader.
package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/aapzu/drover/internal/claude"
)

// EventsVar names the file a session's hooks append to. The hook command
// reads it from the environment so it stays the same for every session, and
// Codex asks you to trust it only once.
const EventsVar = "DROVER_EVENTS"

var hookEvents = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "PostToolUse", "Stop"}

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
		return append(argv, l.SessionID)
	}
	if l.Prompt != "" {
		argv = append(argv, "--", l.Prompt)
	}
	return argv
}

// HookArgs are the -c overrides that send every hook event to `<exe>
// hook-env`, which appends it to the file in $DROVER_EVENTS.
func HookArgs(exe string) []string {
	command := tomlString(fmt.Sprintf("if [ -x %[1]s ]; then exec %[1]s hook-env; else exec drover hook-env; fi", claude.ShellQuote(exe)))
	var args []string
	for _, name := range hookEvents {
		matcher := ""
		if name == "PreToolUse" || name == "PostToolUse" || name == "PermissionRequest" {
			matcher = `matcher="*",`
		}
		args = append(args, "-c", fmt.Sprintf(`hooks.%s=[{%shooks=[{type="command",command=%s,timeout=10}]}]`, name, matcher, command))
	}
	return args
}

// modeArgs maps drover's permission modes, which are Claude Code's, onto
// Codex's sandbox and approval policy. Codex has no plan launch mode, so plan
// runs read-only.
func modeArgs(mode string) []string {
	switch mode {
	case "plan":
		return []string{"-s", "read-only", "-a", "on-request"}
	case "default":
		return []string{"-s", "workspace-write", "-a", "untrusted"}
	case "acceptEdits":
		return []string{"-s", "workspace-write", "-a", "on-request"}
	case "auto":
		return []string{"-s", "workspace-write", "-a", "on-request", "-c", `approvals_reviewer="auto_review"`}
	case "dontAsk":
		return []string{"-s", "workspace-write", "-a", "never"}
	case "bypassPermissions":
		return []string{"--dangerously-bypass-approvals-and-sandbox"}
	}
	return nil
}

// PermissionModes are the drover modes modeArgs maps.
func PermissionModes() []string {
	return []string{"plan", "default", "acceptEdits", "auto", "dontAsk", "bypassPermissions"}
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
	return strings.TrimSuffix(buf.String(), "\n")
}

// RecordEnvHook is the body of `drover hook-env`: RecordHook into the file
// $DROVER_EVENTS names, or nothing when it is unset.
func RecordEnvHook(stdin io.Reader) {
	if path := os.Getenv(EventsVar); path != "" {
		claude.RecordHook(path, stdin)
	}
}

// rolloutLine is one line of a Codex session's rollout file.
type rolloutLine struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Message string `json:"message"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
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

// Interrupted reports whether the rollout's last turn event is an abort
// recorded after the given time. Codex fires no Stop hook for it.
func Interrupted(path string, after time.Time) bool {
	data, err := os.ReadFile(path)
	if err != nil || !bytes.HasSuffix(data, []byte("\n")) {
		return false
	}
	lines := bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var l rolloutLine
		if json.Unmarshal(lines[i], &l) != nil || l.Type != "event_msg" {
			continue
		}
		switch l.Payload.Type {
		case "turn_aborted":
			at, err := time.Parse(time.RFC3339, l.Timestamp)
			return err != nil || at.After(after)
		case "task_started", "task_complete", "user_message", "agent_message":
			return false
		}
	}
	return false
}

// Home is where Codex keeps its state, honouring CODEX_HOME.
func Home() string {
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

// RolloutPath finds the rollout file of session id, or "" if there is none.
func RolloutPath(id string) string {
	if id == "" {
		return ""
	}
	matches, _ := filepath.Glob(filepath.Join(Home(), "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl"))
	if len(matches) == 0 {
		return ""
	}
	return matches[len(matches)-1]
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
			return "", fmt.Errorf("%w: %s", err, claude.FirstLine(lastLine(msg)))
		}
		return "", err
	}
	answer, err := os.ReadFile(out.Name())
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(answer)), nil
}
