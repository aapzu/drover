// Package claude launches Claude Code and reads what it records beyond the
// hook events every harness shares: transcripts, background tasks, schedules
// and usage.
package claude

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aapzu/drover/internal/agent"
)

type Launch struct {
	SettingsPath   string
	SessionID      string
	Resume         bool
	PermissionMode string
	Model          string
	Effort         string
	SystemPrompt   string
	Prompt         string
}

func (l Launch) Argv() []string {
	argv := []string{"claude", "--settings", l.SettingsPath}
	if l.Resume {
		argv = append(argv, "--resume", l.SessionID)
	} else {
		argv = append(argv, "--session-id", l.SessionID)
	}
	if l.PermissionMode != "" {
		argv = append(argv, "--permission-mode", l.PermissionMode)
	}
	if l.Model != "" {
		argv = append(argv, "--model", l.Model)
	}
	if l.Effort != "" {
		argv = append(argv, "--effort", l.Effort)
	}
	if l.SystemPrompt != "" {
		argv = append(argv, "--append-system-prompt", l.SystemPrompt)
	}
	if l.Prompt != "" && !l.Resume {
		argv = append(argv, "--", l.Prompt)
	}
	return argv
}

var hookEvents = []string{
	"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure",
	"Notification", "PermissionRequest", "Stop", "StopFailure",
}

// WriteSettings writes a settings file whose hooks append every event to
// eventsPath through `<exe> hook`, and hold the agent after ExitPlanMode while
// the plan gate exists. Claude merges it with the user's settings.
func WriteSettings(settingsPath, exe, eventsPath string) error {
	command := agent.HookCommand(exe, "hook "+agent.ShellQuote(eventsPath))
	hook := []map[string]any{{"type": "command", "command": command, "timeout": 10}}
	gate := agent.HookCommand(exe, "hook-gate "+agent.ShellQuote(agent.PlanGatePath(eventsPath)))
	hooks := map[string]any{}
	for _, name := range hookEvents {
		entry := map[string]any{"hooks": hook}
		if name == "PreToolUse" || name == "PostToolUse" || name == "PostToolUseFailure" || name == "PermissionRequest" {
			entry["matcher"] = "*"
		}
		entries := []any{entry}
		if name == "PostToolUse" {
			entries = append(entries, map[string]any{
				"matcher": "ExitPlanMode",
				"hooks":   []map[string]any{{"type": "command", "command": gate, "timeout": int(agent.PlanGateTimeout / time.Second)}},
			})
		}
		hooks[name] = entries
	}
	settings := map[string]any{
		"hooks":            hooks,
		"permissions":      map[string]any{"allow": []string{"EnterWorktree"}},
		"disableAgentView": true,
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(settingsPath, data, 0o644)
}

// RunningBackgrounds returns the ids of the background tasks a Stop payload
// lists as running. It reports false when the payload omits the list.
func RunningBackgrounds(e agent.Event) ([]string, bool) {
	if e.BackgroundTasks == nil {
		return nil, false
	}
	var ids []string
	for _, t := range e.BackgroundTasks {
		if t.Status == "running" && t.ID != "" {
			ids = append(ids, t.ID)
		}
	}
	return ids, true
}

// BackgroundAgent returns the tool use id of an Agent call that started its
// agent in the background, which keeps working after the turn ends.
func BackgroundAgent(e agent.Event) (string, bool) {
	if e.ToolName != "Agent" {
		return "", false
	}
	var res struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(e.ToolResponse, &res) != nil || res.Status != "async_launched" {
		return "", false
	}
	return e.ToolUseID, true
}

var modeIndicators = []struct{ text, mode string }{
	{"plan mode", "plan"},
	{"accept edits", "acceptEdits"},
	{"auto mode", "auto"},
	{"bypass permissions", "bypassPermissions"},
	{"don't ask", "dontAsk"},
	{"manual mode", "default"},
}

// PermissionModes are the values --permission-mode takes.
func PermissionModes() []string {
	modes := make([]string, len(modeIndicators))
	for i, m := range modeIndicators {
		modes[i] = m.mode
	}
	return modes
}

// Efforts are the values --effort takes.
var Efforts = []string{"low", "medium", "high", "xhigh", "max"}

// ScreenMode returns the permission mode shown at the bottom of a plain
// Claude Code screen, or "" when none is shown.
func ScreenMode(screen string) string {
	lines := strings.Split(strings.TrimRight(screen, "\n "), "\n")
	for i := len(lines) - 1; i >= max(0, len(lines)-6); i-- {
		for _, m := range modeIndicators {
			if strings.Contains(lines[i], m.text) {
				return m.mode
			}
		}
	}
	return ""
}

// TranscriptPRs returns the pull requests Claude Code recorded as created in
// the transcript after offset, and the new offset.
func TranscriptPRs(path string, offset int64) ([]string, int64, error) {
	var urls []string
	offset, err := agent.ReadLines(path, offset, func(line []byte) {
		if !bytes.Contains(line, []byte(`"gitOperation"`)) {
			return
		}
		var entry struct {
			ToolUseResult struct {
				GitOperation struct {
					PR struct {
						URL    string `json:"url"`
						Action string `json:"action"`
					} `json:"pr"`
				} `json:"gitOperation"`
			} `json:"toolUseResult"`
		}
		if json.Unmarshal(line, &entry) != nil {
			return
		}
		pr := entry.ToolUseResult.GitOperation.PR
		if pr.Action == "created" && pr.URL != "" && !slices.Contains(urls, pr.URL) {
			urls = append(urls, pr.URL)
		}
	})
	return urls, offset, err
}

var taskNoticeID = regexp.MustCompile(`<(?:tool-use-id|task-id)>([^<]+)</(?:tool-use-id|task-id)>`)

// BackgroundDone returns the tool use and task ids of background tasks whose
// completion notice was written after offset, and the new offset.
func BackgroundDone(path string, offset int64) ([]string, int64, error) {
	var ids []string
	offset, err := agent.ReadLines(path, offset, func(line []byte) {
		if !bytes.Contains(line, []byte("<task-notification>")) {
			return
		}
		for _, m := range taskNoticeID.FindAllSubmatch(line, -1) {
			ids = append(ids, string(m[1]))
		}
	})
	return ids, offset, err
}

func LastAssistantText(transcriptPath string) string {
	if transcriptPath == "" {
		return ""
	}
	data, err := os.ReadFile(transcriptPath)
	if err != nil {
		return ""
	}
	lines := bytes.Split(data, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var entry struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(lines[i], &entry) != nil || entry.Type != "assistant" {
			continue
		}
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(entry.Message.Content, &blocks) != nil {
			continue
		}
		var texts []string
		for _, b := range blocks {
			if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
				texts = append(texts, b.Text)
			}
		}
		if len(texts) > 0 {
			return strings.Join(texts, "\n")
		}
	}
	return ""
}

// Ask runs prompt through a one-shot, read-only Claude call on model in dir
// and returns its trimmed answer.
func Ask(ctx context.Context, dir, model, prompt string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "-p", "--no-session-persistence", "--model", cmp.Or(model, "haiku"), "--permission-mode", "plan", prompt)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Interrupted reports whether the transcript's last conversation entry is the
// record of you interrupting a turn after the given time, which Claude Code
// leaves without firing a Stop hook. The time keeps an earlier turn's
// interrupt from counting while the next prompt is not recorded yet.
func Interrupted(transcriptPath string, after time.Time) bool {
	const tail = 32 << 10
	marker := []byte("[Request interrupted by user")
	f, err := os.Open(transcriptPath)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false
	}
	start := max(0, info.Size()-tail)
	data := make([]byte, info.Size()-start)
	if _, err := f.ReadAt(data, start); err != nil && err != io.EOF {
		return false
	}
	// A line still being written is unsettled; the next poll sees it whole.
	if !bytes.Contains(data, marker) || !bytes.HasSuffix(data, []byte("\n")) {
		return false
	}
	data = bytes.TrimSuffix(data, []byte("\n"))
	for len(data) > 0 {
		var line []byte
		if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
			line, data = data[i+1:], data[:i]
		} else {
			line, data = data, nil
		}
		var entry struct {
			Type        string          `json:"type"`
			IsSidechain bool            `json:"isSidechain"`
			Timestamp   string          `json:"timestamp"`
			Message     json.RawMessage `json:"message"`
		}
		if json.Unmarshal(line, &entry) != nil || entry.IsSidechain || (entry.Type != "user" && entry.Type != "assistant") {
			continue
		}
		if entry.Type == "assistant" {
			return false
		}
		if text, _ := promptText(entry.Message); !bytes.HasPrefix([]byte(text), marker) {
			return false
		}
		at, err := time.Parse(time.RFC3339, entry.Timestamp)
		return err != nil || at.After(after)
	}
	return false
}
