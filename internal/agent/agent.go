// Package agent holds what every harness drover runs shares: the hook payloads
// and their recording, the plan gate, the prompts drover gives an agent and the
// checks it makes on the prompts and replies.
package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Command is the shell command that runs the drover binary at exe on the
// board of profile, "" for the main board.
func Command(exe, profile string) string {
	if profile == "" {
		return ShellQuote(exe)
	}
	return ShellQuote(exe) + " --profile " + ShellQuote(profile)
}

// The Intros open the instructions drover gives its own agents, which is how it
// recognizes a session one of its boards started.
const (
	boardIntro     = "You are running as an agent on a drover kanban board"
	quickIntro     = "You are running as a quick task in drover"
	AssistantIntro = "You are the assistant of a drover kanban board"
)

var Intros = []string{boardIntro, quickIntro, AssistantIntro}

// BoardPrompt is the system prompt that tells an agent it runs on a drover
// board and how to move its own card with the drover binary at exe, on the
// board of profile. The card's number comes from $DROVER_TASK_NUMBER, which
// Engine.startTmux sets in the agent's environment.
func BoardPrompt(exe, profile string) string {
	cmd := Command(exe, profile)
	return boardIntro + ". Your task is a card on that board, numbered in $DROVER_TASK_NUMBER.\n" +
		"To move your card, for example when the user asks you to, run `" + cmd + " move $DROVER_TASK_NUMBER <column>`. Columns are ids or names; an unknown one is refused with the list of valid ones. " +
		"A move can change your model or permission mode, and into a column that runs no agent it stops you; both apply once your turn ends and your background tasks finish. " +
		"Moving to Done refuses while the worktree has uncommitted changes; tell the user instead of passing --force.\n" +
		"`" + cmd + " list` shows every card and its column. Move a card only when asked, or when the board's own instructions say so.\n" +
		"`" + cmd + " add` defaults to your agent ($DROVER_TASK_AGENT) unless you pass --agent. " +
		"Your card's labels, such as the kind of task it is, are in $DROVER_TASK_LABELS, comma-separated, as they were when you started. " +
		"`" + cmd + " label $DROVER_TASK_NUMBER` prints the current ones, and `" + cmd + " label $DROVER_TASK_NUMBER +name -name` adds and removes them. Change labels only when asked, or when the board's own instructions say so."
}

const QuickPrompt = quickIntro + ": a session with no kanban card, no columns and no lifecycle. " +
	"Don't open a pull request and don't run `drover move`; the user decides what happens to your changes."

// ContinuePrompt resumes an agent whose turn was cut off when its terminal
// closed.
const ContinuePrompt = "Your previous turn was cut off when your terminal closed (a restart or crash). " +
	"Check where you got to, rerun anything that was interrupted, and continue."

// planGateName is the file next to a session's events. While it exists, the
// ExitPlanMode hook holds the agent until the engine has moved it to its
// worktree.
const planGateName = "plan-gate"

// PlanGateTimeout is how long a held agent waits for the engine before it
// carries on, in case drover is stuck.
const PlanGateTimeout = 10 * time.Minute

// PlanGatePath returns the plan gate file for the session whose events are at
// eventsPath.
func PlanGatePath(eventsPath string) string {
	return filepath.Join(filepath.Dir(eventsPath), planGateName)
}

// HookCommand runs exe with args, already shell-quoted, or the drover on PATH
// once exe is gone, so a running agent keeps reporting after the binary is
// moved.
func HookCommand(exe, args string) string {
	return fmt.Sprintf("if [ -x %[1]s ]; then exec %[1]s %[2]s; else exec drover %[2]s; fi", ShellQuote(exe), args)
}

// ShellQuote single-quotes s for a POSIX shell.
func ShellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// RecordHook is the body of `drover hook <file>`: it appends the hook
// payload from stdin as one JSON line. It never blocks the agent on failure.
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
// PlanGateTimeout. It returns at once if the gate never existed.
func WaitPlanGate(path string) { waitPlanGate(path, 100*time.Millisecond, PlanGateTimeout) }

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
		if pid, err := strconv.Atoi(string(owner)); err == nil && !ProcessAlive(pid) {
			return
		}
		if !held {
			held = os.WriteFile(heldPath(path), nil, 0o644) == nil
		}
		time.Sleep(every)
	}
}

// ProcessAlive reports whether pid exists, even when owned by another user.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// Terminate asks pid to exit and kills it if it is still alive after 2s.
func Terminate(pid int) error {
	exited := func(tries int) bool {
		for i := 0; i < tries && ProcessAlive(pid); i++ {
			time.Sleep(100 * time.Millisecond)
		}
		return !ProcessAlive(pid)
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if err := syscall.Kill(pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		if exited(20) {
			return nil
		}
	}
	return fmt.Errorf("pid %d did not exit", pid)
}

// ShortID is the first 8 characters of a session id, for display.
func ShortID(id string) string { return id[:min(8, len(id))] }

// Within reports whether path is root or inside it.
func Within(root, path string) bool {
	return path == root || strings.HasPrefix(path, root+string(filepath.Separator))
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

// ReadEvents returns complete event lines after offset and the new offset.
// A trailing partial line is left for the next read.
func ReadEvents(path string, offset int64) ([]Event, int64, error) {
	var events []Event
	offset, err := ReadLines(path, offset, func(line []byte) {
		var ev Event
		if json.Unmarshal(line, &ev) == nil && ev.Name != "" {
			events = append(events, ev)
		}
	})
	return events, offset, err
}

// ReadLines calls fn with each complete line after offset and returns the
// new offset. A trailing partial line is left for the next read.
func ReadLines(path string, offset int64, fn func([]byte)) (int64, error) {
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

// Asker answers a one-shot prompt in dir with its trimmed answer.
type Asker func(ctx context.Context, dir, prompt string) (string, error)

// EvalCondition asks ask whether condition holds for the agent's reply and
// returns the answer it got.
func EvalCondition(ctx context.Context, ask Asker, dir, condition, reply string) (bool, string, error) {
	prompt := fmt.Sprintf("You judge automation conditions. Answer with exactly YES or NO.\n\nCondition: %s\n\nAgent's final message:\n<message>\n%s\n</message>", condition, reply)
	answer, err := ask(ctx, dir, prompt)
	if err != nil {
		return false, "", fmt.Errorf("condition check failed: %w", err)
	}
	return strings.HasPrefix(strings.ToUpper(answer), "YES"), answer, nil
}

// Summarize asks ask for a short summary of the agent's reply and whether
// the agent is blocked on you: it ends by asking a question, asking you to
// choose, or asking you to approve something before it carries on. The verdict
// comes after the summary so the model reads the reply before judging it.
func Summarize(ctx context.Context, ask Asker, dir, reply string) (string, bool, error) {
	answer, err := ask(ctx, dir, "Answer on two lines about this coding agent's final reply to its user.\n"+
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

func FirstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(line); len(r) > 80 {
		line = string(r[:77]) + "…"
	}
	return line
}
