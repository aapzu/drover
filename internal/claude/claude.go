// Package claude launches Claude Code and turns its hook events into session
// activity.
package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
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

// Command is the shell command that runs the drover binary at exe on the
// board of profile, "" for the main board.
func Command(exe, profile string) string {
	if profile == "" {
		return ShellQuote(exe)
	}
	return ShellQuote(exe) + " --profile " + ShellQuote(profile)
}

// BoardPrompt is the text passed through --append-system-prompt that tells an
// agent it runs on a drover board and how to move its own card with the drover
// binary at exe, on the board of profile. The card's number comes from
// $DROVER_TASK_NUMBER and its labels from $DROVER_TASK_LABELS, which
// Engine.startTmux sets in the agent's environment.
func BoardPrompt(exe, profile string) string {
	cmd := Command(exe, profile)
	return "You are running as an agent on a drover kanban board. Your task is a card on that board, numbered in $DROVER_TASK_NUMBER.\n" +
		"To move your card, for example when the user asks you to, run `" + cmd + " move $DROVER_TASK_NUMBER <column>`. Columns are ids or names; an unknown one is refused with the list of valid ones. " +
		"A move can change your model or permission mode, and into a column that runs no agent it stops you; both apply once your turn ends and your background tasks finish. " +
		"Moving to Done refuses while the worktree has uncommitted changes; tell the user instead of passing --force.\n" +
		"`" + cmd + " list` shows every card and its column. Move a card only when asked, or when the board's own instructions say so.\n" +
		"Your card's labels, such as the kind of task it is, are in $DROVER_TASK_LABELS, comma-separated, as they were when you started. " +
		"`" + cmd + " label $DROVER_TASK_NUMBER` prints the current ones, and `" + cmd + " label $DROVER_TASK_NUMBER +name -name` adds and removes them. Change labels only when asked, or when the board's own instructions say so."
}

const QuickPrompt = "You are running as a quick task in drover: a session with no kanban card, no columns and no lifecycle. " +
	"Don't open a pull request and don't run `drover move`; the user decides what happens to your changes."

// ContinuePrompt resumes an agent whose turn was cut off when its terminal
// closed.
const ContinuePrompt = "Your previous turn was cut off when your terminal closed (a restart or crash). " +
	"Check where you got to, rerun anything that was interrupted, and continue."

var hookEvents = []string{
	"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure",
	"Notification", "PermissionRequest", "Stop", "StopFailure",
}

// planGateName is the file next to a session's events. While it exists, the
// ExitPlanMode hook holds the agent until the engine has moved it to its
// worktree.
const planGateName = "plan-gate"

// planGateTimeout is how long a held agent waits for the engine before it
// carries on, in case drover is stuck.
const planGateTimeout = 10 * time.Minute

// PlanGatePath returns the plan gate file for the session whose events are at
// eventsPath.
func PlanGatePath(eventsPath string) string {
	return filepath.Join(filepath.Dir(eventsPath), planGateName)
}

// WriteSettings writes a settings file whose hooks append every event to
// eventsPath through `<exe> hook`, and hold the agent after ExitPlanMode while
// the plan gate exists. Claude merges it with the user's settings.
func WriteSettings(settingsPath, exe, eventsPath string) error {
	command := hookCommand(exe, "hook", eventsPath)
	hook := []map[string]any{{"type": "command", "command": command, "timeout": 10}}
	gate := hookCommand(exe, "hook-gate", PlanGatePath(eventsPath))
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
				"hooks":   []map[string]any{{"type": "command", "command": gate, "timeout": int(planGateTimeout / time.Second)}},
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

// hookCommand runs exe with args, or the drover on PATH once exe is gone, so a
// running agent keeps reporting after the binary is moved.
func hookCommand(exe, sub, file string) string {
	args := sub + " " + ShellQuote(file)
	return fmt.Sprintf("if [ -x %[1]s ]; then exec %[1]s %[2]s; else exec drover %[2]s; fi", ShellQuote(exe), args)
}

// ShellQuote single-quotes s for a POSIX shell.
func ShellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// RecordHook is the body of `drover hook <file>`: it appends the hook
// payload from stdin as one JSON line. It never blocks Claude on failure.
func RecordHook(eventsPath string, stdin io.Reader) {
	raw, err := io.ReadAll(stdin)
	if err != nil {
		return
	}
	var line bytes.Buffer
	if json.Compact(&line, raw) != nil {
		return
	}
	line.WriteByte('\n')
	f, err := os.OpenFile(eventsPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(line.Bytes())
}

// OpenPlanGate creates the plan gate at path, so the agent's next ExitPlanMode
// hook waits in WaitPlanGate for as long as this process runs.
func OpenPlanGate(path string) error {
	os.Remove(heldPath(path))
	return os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0o644)
}

// ClosePlanGate releases an agent held in WaitPlanGate.
func ClosePlanGate(path string) error {
	os.Remove(heldPath(path))
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// heldPath is the file WaitPlanGate keeps while it holds an agent. The gate
// alone doesn't prove it: the agent may predate the hook or have timed out.
func heldPath(gate string) string { return gate + ".held" }

// PlanGateHeld reports whether an agent is held by the plan gate at path,
// waiting up to wait for its hook to start.
func PlanGateHeld(path string, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		if _, err := os.Stat(path); err != nil {
			return false
		}
		if _, err := os.Stat(heldPath(path)); err == nil {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// WaitPlanGate is the body of `drover hook-gate <file>`: it returns once the
// plan gate at path is gone or the process that opened it has exited, or after
// planGateTimeout. It returns at once if the gate never existed.
func WaitPlanGate(path string) { waitPlanGate(path, 100*time.Millisecond, planGateTimeout) }

func waitPlanGate(path string, every, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	held := false
	defer func() {
		if held {
			os.Remove(heldPath(path))
		}
	}()
	for time.Now().Before(deadline) {
		owner, err := os.ReadFile(path)
		if err != nil {
			return
		}
		if pid, err := strconv.Atoi(string(owner)); err == nil && !processAlive(pid) {
			return
		}
		if !held {
			held = os.WriteFile(heldPath(path), nil, 0o644) == nil
		}
		time.Sleep(every)
	}
}

type Event struct {
	Name                 string `json:"hook_event_name"`
	SessionID            string `json:"session_id"`
	Source               string `json:"source"`
	ToolName             string `json:"tool_name"`
	ToolUseID            string `json:"tool_use_id"`
	NotificationType     string `json:"notification_type"`
	Message              string `json:"message"`
	Prompt               string `json:"prompt"`
	TranscriptPath       string `json:"transcript_path"`
	LastAssistantMessage string `json:"last_assistant_message"`
	StopHookActive       bool   `json:"stop_hook_active"`
	IsInterrupt          bool   `json:"is_interrupt"`
	PermissionMode       string `json:"permission_mode"`
	Error                string `json:"error"`
	// ToolInput stays raw: other tools put any type in the fields a typed struct
	// would name, and ReadEvents drops an event that fails to decode.
	ToolInput       json.RawMessage  `json:"tool_input"`
	ToolResponse    json.RawMessage  `json:"tool_response"`
	BackgroundTasks []BackgroundTask `json:"background_tasks"`
}

// Command returns the shell command of a Bash call.
func (e Event) Command() string {
	var in struct {
		Command string `json:"command"`
	}
	json.Unmarshal(e.ToolInput, &in)
	return in.Command
}

// BackgroundTask is an agent or shell Claude Code lists in a Stop payload.
type BackgroundTask struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// RunningBackgrounds returns the ids of the background tasks a Stop payload
// lists as running. It reports false when the payload omits the list.
func (e Event) RunningBackgrounds() ([]string, bool) {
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

var (
	prCommand = regexp.MustCompile(`\bgh\s+(pr\s+create|stack)\b`)
	prURL     = regexp.MustCompile(`https://github\.com/[\w.-]+/[\w.-]+/pull/\d+`)
	verdict   = regexp.MustCompile(`(?i)^\W*(?:line\s*\d\W*)?(yes|no)\W*$`)
	lineLabel = regexp.MustCompile(`(?i)^line\s*\d\s*:\s*`)
	prAsk     = regexp.MustCompile(`(?i)\b(open|create|raise|submit|put up|make)\s+(((a|an|new|draft)\s+)+(pr|pull request)s?|prs|pull requests)\b`)
	prReview  = regexp.MustCompile(`(?i)\breview(?:ing)?\b(\s+(?:comments?|feedback|changes|threads?)\b)?`)
	prNegated = regexp.MustCompile(`(?i)\b(don['’]?t|do not|not|never|no need to|without|before|until)\b[^.?!\n]{0,30}$`)
)

// AsksForPR reports whether a prompt asks the agent to open a pull request,
// like "open a PR" or "create pull requests". Slash commands and background
// agent notifications never count.
func AsksForPR(prompt string) bool {
	prompt = strings.TrimSpace(prompt)
	if strings.HasPrefix(prompt, "/") || strings.HasPrefix(prompt, "<task-notification>") {
		return false
	}
	for _, m := range prAsk.FindAllStringIndex(prompt, -1) {
		if !negatedBefore(prompt, m[0]) {
			return true
		}
	}
	return false
}

// negatedBefore reports whether the words just before at are a negation, like
// "don't" or "before".
func negatedBefore(prompt string, at int) bool {
	return prNegated.MatchString(prompt[max(0, at-64):at])
}

// IsReviewCommand reports whether the prompt is a slash command with "review"
// in its name, like `/code-review` or `/pr-review-toolkit:review-pr`.
func IsReviewCommand(prompt string) bool {
	command, _, _ := strings.Cut(strings.TrimSpace(prompt), " ")
	return strings.HasPrefix(command, "/") && strings.Contains(strings.ToLower(command), "review")
}

// ReviewedPRs returns the pull request URLs in a prompt that asks for a
// review: any URL after a slash command with "review" in its name, like
// `/code-review`, or a URL that follows the word "review" or "reviewing"
// closely, in the same sentence. "Review comments" and "review feedback" don't
// count, nor does a negated "don't review".
func ReviewedPRs(prompt string) []string {
	prompt = strings.TrimSpace(prompt)
	locs := prURL.FindAllStringIndex(prompt, -1)
	if len(locs) == 0 {
		return nil
	}
	slash := strings.HasPrefix(prompt, "/")
	if slash && !IsReviewCommand(prompt) {
		return nil
	}
	var anchors []int
	if !slash {
		for _, m := range prReview.FindAllStringSubmatchIndex(prompt, -1) {
			if m[2] == -1 && !negatedBefore(prompt, m[0]) {
				anchors = append(anchors, m[1])
			}
		}
	}
	var urls []string
	for _, loc := range locs {
		url := prompt[loc[0]:loc[1]]
		if slices.Contains(urls, url) {
			continue
		}
		if slash || slices.ContainsFunc(anchors, func(end int) bool {
			if end > loc[0] {
				return false
			}
			between := prompt[end:loc[0]]
			return len(between) <= reviewReach && !strings.ContainsAny(between, ".?!\n")
		}) {
			urls = append(urls, url)
			anchors = append(anchors, loc[1])
		}
	}
	return urls
}

// reviewReach is how far past "review" a PR URL may be and still be the thing
// reviewed.
const reviewReach = 40

// BackgroundAgent returns the tool use id of an Agent call that started its
// agent in the background, which keeps working after the turn ends.
func (e Event) BackgroundAgent() (string, bool) {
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

// CreatedPRs returns the pull request URLs a Bash `gh pr create` or
// `gh stack` call printed. Other commands are ignored so PRs the agent only
// looked at never count as its own.
func (e Event) CreatedPRs() []string {
	if e.Name != "PostToolUse" || e.ToolName != "Bash" || !prCommand.MatchString(e.Command()) {
		return nil
	}
	var urls []string
	for _, u := range prURL.FindAllString(string(e.ToolResponse), -1) {
		if !slices.Contains(urls, u) {
			urls = append(urls, u)
		}
	}
	return urls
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

// ReadEvents returns complete event lines after offset and the new offset.
// A trailing partial line is left for the next read.
func ReadEvents(path string, offset int64) ([]Event, int64, error) {
	var events []Event
	offset, err := readLines(path, offset, func(line []byte) {
		var ev Event
		if json.Unmarshal(line, &ev) == nil && ev.Name != "" {
			events = append(events, ev)
		}
	})
	return events, offset, err
}

// TranscriptPRs returns the pull requests Claude Code recorded as created in
// the transcript after offset, and the new offset.
func TranscriptPRs(path string, offset int64) ([]string, int64, error) {
	var urls []string
	offset, err := readLines(path, offset, func(line []byte) {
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
	offset, err := readLines(path, offset, func(line []byte) {
		if !bytes.Contains(line, []byte("<task-notification>")) {
			return
		}
		for _, m := range taskNoticeID.FindAllSubmatch(line, -1) {
			ids = append(ids, string(m[1]))
		}
	})
	return ids, offset, err
}

// readLines calls fn with each complete line after offset and returns the
// new offset. A trailing partial line is left for the next read.
func readLines(path string, offset int64, fn func([]byte)) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return offset, nil
		}
		return offset, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return offset, err
	}
	reader := bufio.NewReader(f)
	for {
		line, err := reader.ReadBytes('\n')
		if err == io.EOF {
			return offset, nil
		}
		if err != nil {
			return offset, err
		}
		offset += int64(len(line))
		fn(line)
	}
}

// Reply returns the agent's final message for a Stop event, falling back to
// the transcript on Claude versions that do not include it in the payload.
func (e Event) Reply() string {
	if e.LastAssistantMessage != "" {
		return e.LastAssistantMessage
	}
	return LastAssistantText(e.TranscriptPath)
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

// AskHaiku runs prompt through a small read-only Claude call in dir and
// returns its trimmed answer.
func AskHaiku(ctx context.Context, dir, prompt string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "-p", "--no-session-persistence", "--model", "haiku", "--permission-mode", "plan", prompt)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// EvalCondition asks AskHaiku whether condition holds for the agent's reply and
// returns the answer it got.
func EvalCondition(ctx context.Context, dir, condition, reply string) (bool, string, error) {
	prompt := fmt.Sprintf("You judge automation conditions. Answer with exactly YES or NO.\n\nCondition: %s\n\nAgent's final message:\n<message>\n%s\n</message>", condition, reply)
	answer, err := AskHaiku(ctx, dir, prompt)
	if err != nil {
		return false, "", fmt.Errorf("condition check failed: %w", err)
	}
	return strings.HasPrefix(strings.ToUpper(answer), "YES"), answer, nil
}

// Summarize asks AskHaiku for a short summary of the agent's reply and whether
// the agent is blocked on you: it ends by asking a question, asking you to
// choose, or asking you to approve something before it carries on. The verdict
// comes after the summary so Haiku reads the reply before judging it.
func Summarize(ctx context.Context, dir, reply string) (string, bool, error) {
	answer, err := AskHaiku(ctx, dir, "Answer on two lines about this coding agent's final reply to its user.\n"+
		"Line 1: the reply summarized in at most 15 words: what it did, or what it asks the user.\n"+
		"Line 2: YES or NO. YES only if the agent is blocked on the user: the reply ends by asking the user a question, "+
		"asking them to choose between options, or asking them to approve or confirm something before the agent does it. "+
		"NO if the reply reports finished work or findings, mentions steps left for the user or someone else to do on their own "+
		"(an apply, someone's approval, CI still running), or ends with an optional offer such as \"let me know if…\" or \"if you want X, say so\".\n\n"+
		"<reply>\n"+reply+"\n</reply>")
	if err != nil {
		return "", false, err
	}
	summary, asksYou := parseSummary(answer)
	return summary, asksYou, nil
}

// parseSummary reads Summarize's answer: the summary, then a YES or NO line.
// A verdict on the first line instead is accepted too; an answer without a
// verdict line is taken as the summary alone.
func parseSummary(answer string) (string, bool) {
	var lines []string
	for line := range strings.Lines(answer) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return "", false
	}
	asksYou := false
	for _, i := range []int{len(lines) - 1, 0} {
		if m := verdict.FindStringSubmatch(lines[i]); m != nil {
			asksYou = strings.EqualFold(m[1], "yes")
			lines = slices.Delete(lines, i, i+1)
			break
		}
	}
	if len(lines) == 0 {
		return "", asksYou
	}
	return FirstLine(lineLabel.ReplaceAllString(lines[0], "")), asksYou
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
