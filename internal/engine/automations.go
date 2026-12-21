package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/aapzu/drover/internal/agent"
	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/store"
)

type groupContext struct {
	from, to config.Column
	trigger  string
	reply    string
}

func rowName(row config.Automation) string {
	if row.Name != "" {
		return row.Name
	}
	return row.Type
}

// runEnterGroup runs the column's enter group top to bottom. A failing row is
// logged and never stops the rest of the group or the move.
func (e *Engine) runEnterGroup(t *store.Task, rows []config.Automation, gc groupContext) {
	if len(rows) == 0 {
		return
	}
	gc.trigger = "enter"
	e.mu.Lock()
	gc.reply = ""
	if s := e.owner(t).Sessions[store.MainSession]; s != nil {
		gc.reply = s.LastReply
	}
	e.mu.Unlock()

	for _, row := range rows {
		if row.Type == "move_to_column" {
			e.logf(t, "Automation %q skipped: move_to_column only runs on turn end", rowName(row))
			continue
		}
		if e.shouldRun(t, row, gc) {
			e.execute(t, row, gc)
		}
	}
}

// withoutAgent drops the rows that need an agent, for a column that runs none.
func (e *Engine) withoutAgent(t *store.Task, rows []config.Automation) []config.Automation {
	var kept []config.Automation
	for _, row := range rows {
		if row.Type == "send_message" {
			e.logf(t, "Automation %q skipped: no agent runs in this column", rowName(row))
			continue
		}
		kept = append(kept, row)
	}
	return kept
}

// runTurnEnd runs the column's turn-end group after the agent finishes a turn
// that started during the current visit, then delivers queued messages. The
// group is that of the card the agent works for, so a move_to_column moves
// only that card.
func (e *Engine) runTurnEnd(taskID, sessKey string, visit int, reply string) {
	unlock := e.lockTask(taskID)
	defer unlock()
	e.mu.Lock()
	owner := e.find(taskID)
	if owner == nil || owner.Visit != visit {
		e.mu.Unlock()
		return
	}
	t := store.Driver(e.state.Tasks, owner)
	col, idx, _ := e.board.Column(t.ColumnID)
	board := e.board
	fixing := t.PR != nil && t.PR.FixFrom != ""
	e.mu.Unlock()

	if sessKey == store.MainSession {
		gc := groupContext{from: col, to: col, trigger: "turn_end", reply: reply}
		skip := e.takeTurnEndRow(owner, sessKey)
		for _, row := range col.Automations.OnTurnEnd {
			if skip != "" && rowName(row) == skip {
				e.logf(t, "Automation %q skipped: this turn answered its own message", rowName(row))
				continue
			}
			if !e.shouldRun(t, row, gc) {
				continue
			}
			if row.Type != "move_to_column" {
				e.execute(t, row, gc)
				continue
			}
			if fixing {
				e.logf(t, "Automation %q skipped: fixing review comments", rowName(row))
				continue
			}
			target, ok := moveTarget(board, row.TargetColumn, idx)
			if !ok {
				e.logf(t, "Automation %q: no column %q", rowName(row), row.TargetColumn)
				continue
			}
			gc.to = target
			message := e.render(t, row.Message, gc, false)
			e.logf(t, "Automation %q: moving to %s", rowName(row), target.Name)
			err := e.moveLocked(t.ID, target.ID, MoveOptions{Message: message})
			if err == nil {
				e.shipOpenedPR(owner)
				e.flushPending(owner, sessKey)
				return
			}
			e.logf(t, "Automation %q: move to %s failed: %v", rowName(row), target.Name, err)
			e.flushPending(owner, sessKey)
			return
		}
	}
	if e.shipOpenedPR(owner) {
		return
	}
	e.flushPending(owner, sessKey)
}

// takeTurnEndRow returns the turn-end row whose message started the turn that
// just ended, and forgets it.
func (e *Engine) takeTurnEndRow(owner *store.Task, sessKey string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := owner.Sessions[sessKey]
	if s == nil {
		return ""
	}
	row := s.TurnEndRow
	s.TurnEndRow = ""
	e.touch()
	return row
}

// truncateReply caps reply at about 4000 runes like truncatePrompt, but keeps
// its end, where a question for you usually is.
func truncateReply(reply string) string {
	const head, tail = 1000, 3000
	if runes := []rune(reply); len(runes) > head+tail {
		return string(runes[:head]) + "\n…\n" + string(runes[len(runes)-tail:])
	}
	return reply
}

// truncatePrompt caps prompt at 4000 runes so the Haiku calls stay small.
func truncatePrompt(prompt string) string {
	if runes := []rune(prompt); len(runes) > 4000 {
		return string(runes[:4000])
	}
	return prompt
}

func moveTarget(board *config.Board, ref string, currentIdx int) (config.Column, bool) {
	if ref == "" {
		if currentIdx+1 < len(board.Columns) {
			return board.Columns[currentIdx+1], true
		}
		return config.Column{}, false
	}
	if currentIdx >= 0 && currentIdx < len(board.Columns) {
		return board.FindFrom(ref, board.Columns[currentIdx])
	}
	return board.Find(ref)
}

// shouldRun checks the row's conditions, if any.
func (e *Engine) shouldRun(t *store.Task, row config.Automation, gc groupContext) bool {
	if row.ConditionScript != "" {
		if err := e.runShellRow(t, row, row.ConditionScript, gc); err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() >= 1 && exit.ExitCode() < 126 {
				e.logf(t, "Automation %q skipped: condition script not met (exit %d)", rowName(row), exit.ExitCode())
				return false
			}
			e.skipErrored(t, row, "condition script", err)
			return false
		}
	}
	if row.Condition != "" {
		e.mu.Lock()
		dir := e.owner(t).WorktreePath
		e.mu.Unlock()
		if dir == "" {
			dir = e.Root
		}
		ok, answer, err := agent.EvalCondition(e.stopping, e.ask, dir, row.Condition, gc.reply)
		if err != nil {
			e.skipErrored(t, row, "condition", err)
			return false
		}
		if !ok {
			e.logf(t, "Automation %q skipped: condition not met (answered %q)", rowName(row), answer)
			return false
		}
	}
	return true
}

// skipErrored logs a condition that couldn't be evaluated, unless the engine
// is stopping and the error is only that.
func (e *Engine) skipErrored(t *store.Task, row config.Automation, what string, err error) {
	if e.stopping.Err() != nil {
		return
	}
	e.logf(t, "Automation %q skipped: %s errored: %v", rowName(row), what, err)
	if row.Type == "move_to_column" {
		e.notify("#%d needs you: the %s of %s errored, see the card log", t.Number, what, rowName(row))
	}
}

func (e *Engine) execute(t *store.Task, row config.Automation, gc groupContext) {
	var err error
	switch row.Type {
	case "send_message":
		e.mu.Lock()
		owner := e.owner(t)
		e.mu.Unlock()
		p := store.Pending{Text: e.render(t, row.Message, gc, false)}
		if gc.trigger == "turn_end" {
			p.Row = rowName(row)
		}
		e.sendPending(owner, store.MainSession, p)
	case "run_script":
		err = e.runShellRow(t, row, row.Script, gc)
	case "notify":
		title, body := row.Title, row.Body
		if title == "" {
			title = "{{title}}"
		}
		if body == "" {
			body = "{{toColumn}}"
		}
		desktopNotify(e.render(t, title, gc, false), e.render(t, body, gc, false))
		e.notify("%s", e.render(t, title+": "+body, gc, false))
	default:
		err = fmt.Errorf("unsupported automation type %q", row.Type)
	}
	e.with(func() {
		if err != nil {
			t.AddLog(fmt.Sprintf("Automation %q failed: %v", rowName(row), err))
			return
		}
		t.AddLog(fmt.Sprintf("Automation %q ran", rowName(row)))
	})
}

func (e *Engine) flushPending(t *store.Task, key string) {
	e.mu.Lock()
	s := t.Sessions[key]
	if s == nil || s.Status != store.StatusRunning || s.Activity != store.ActivityIdle || len(s.Pending) == 0 {
		e.mu.Unlock()
		return
	}
	next := s.Pending[0]
	s.Pending = s.Pending[1:]
	e.touch()
	e.mu.Unlock()
	e.sendPending(t, key, next)
}

func (e *Engine) vars(t *store.Task, gc groupContext) map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	owner := e.owner(t)
	worktree := owner.WorktreePath
	if worktree == "" {
		worktree = e.Root
	}
	branch := owner.Branch
	var prURL, prNumber, prTitle, prBranch, prReviewedSHA string
	if t.PR != nil {
		prURL, prNumber, prTitle, prBranch = t.PR.URL, fmt.Sprint(t.PR.Number), t.PR.Title, t.PR.Branch
		prReviewedSHA = t.PR.ReviewedSHA
		if prBranch != "" {
			branch = prBranch
		}
	}
	base := owner.BaseBranch
	if base == "" {
		base = e.board.DefaultBaseBranch
	}
	if base == "" {
		base = "main"
	}
	var issueKey, issueURL string
	if t.Issue != nil {
		issueKey, issueURL = t.Issue.Key, t.Issue.URL
	}
	return map[string]string{
		"issueKey":      issueKey,
		"issueUrl":      issueURL,
		"title":         t.Title,
		"description":   t.Prompt,
		"taskId":        t.ID,
		"taskNumber":    fmt.Sprint(t.Number),
		"projectPath":   e.Root,
		"projectName":   e.ProjectName,
		"worktreePath":  worktree,
		"branchName":    branch,
		"prUrl":         prURL,
		"prNumber":      prNumber,
		"prTitle":       prTitle,
		"prBranch":      prBranch,
		"prReviewedSha": prReviewedSHA,
		"baseBranch":    base,
		"column":        gc.to.Name,
		"fromColumn":    gc.from.Name,
		"toColumn":      gc.to.Name,
		"trigger":       gc.trigger,
		"agentReply":    gc.reply,
	}
}

var placeholder = regexp.MustCompile(`\{\{\s*([a-zA-Z_]+)\s*\}\}`)

// render fills {{placeholders}}; unknown ones are left as written. shell
// quotes each value for sh.
func (e *Engine) render(t *store.Task, tpl string, gc groupContext, shell bool) string {
	vars := e.vars(t, gc)
	return placeholder.ReplaceAllStringFunc(tpl, func(m string) string {
		name := placeholder.FindStringSubmatch(m)[1]
		v, ok := vars[name]
		if !ok {
			return m
		}
		if shell {
			return agent.ShellQuote(v)
		}
		return v
	})
}

// runShellRow runs script with sh -c in the worktree of the card's session, or
// the project root without one.
func (e *Engine) runShellRow(t *store.Task, row config.Automation, script string, gc groupContext) error {
	vars := e.vars(t, gc)
	var env []string
	for k, v := range vars {
		env = append(env, "DROVER_"+strings.ToUpper(k)+"="+v)
	}
	return runShell(e.stopping, vars["worktreePath"], e.render(t, script, gc, true), env, shellTimeout(row.TimeoutMinutes), shellWaitDelay)
}

// shellTimeout is how long a script row may run: 10 minutes unless the row
// says, capped at 2 hours.
func shellTimeout(minutes int) time.Duration {
	if minutes == 0 {
		return 10 * time.Minute
	}
	return time.Duration(max(1, min(minutes, 120))) * time.Minute
}

// shellWaitDelay is how long runShell waits for output to close after the
// script exits, so a background child holding the pipe cannot hang it.
const shellWaitDelay = 5 * time.Second

// runShell runs script with sh -c in dir, killing it after timeout. Its error
// ends with the last of the script's output.
func runShell(ctx context.Context, dir, script string, env []string, timeout, waitDelay time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = waitDelay
	out, err := cmd.CombinedOutput()
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("timed out after %s: %w", timeout, err)
	}
	tail := strings.TrimSpace(string(out))
	if len(tail) > 300 {
		tail = "…" + tail[len(tail)-300:]
	}
	if tail != "" {
		err = fmt.Errorf("%w: %s", err, tail)
	}
	return err
}

// summarize sets the card's one-line summary of a finished reply. A summary
// that finishes after the session replied again is dropped.
func (e *Engine) summarize(taskID, key, reply string, turn int) {
	if strings.TrimSpace(reply) == "" {
		return
	}
	summary, asksYou, err := agent.Summarize(e.stopping, e.ask, e.Root, truncateReply(reply))
	if err == nil && summary == "" {
		err = errors.New("empty answer")
	}
	if err != nil {
		if e.stopping.Err() == nil {
			e.with(func() {
				if t := e.find(taskID); t != nil {
					t.AddLog(fmt.Sprintf("Summary failed: %v", err))
				}
			})
		}
		return
	}
	e.with(func() {
		if t := e.find(taskID); t != nil && t.Sessions[key] != nil && t.Sessions[key].LastReply == reply {
			s := t.Sessions[key]
			s.Summary = summary
			s.AsksYou = asksYou && s.ReplyTurn == turn
		}
	})
}

// ask runs prompt through the board's helper harness and model.
func (e *Engine) ask(ctx context.Context, dir, prompt string) (string, error) {
	h := config.HelperOf(e.board.Helper, e.board.AgentName(), "haiku")
	return harness.For(h.Agent).Ask(ctx, dir, h.Model, prompt)
}

// SuggestTitle asks the helper for a short title for a task with the given prompt,
// or returns "" if it can't.
func (e *Engine) SuggestTitle(prompt string) string {
	answer, err := e.ask(e.stopping, e.Root,
		"Write a title of at most six words for this coding task. Reply with the title only.\n\n<task>\n"+truncatePrompt(prompt)+"\n</task>")
	if err != nil {
		return ""
	}
	return strings.TrimRight(strings.Trim(agent.FirstLine(answer), "\"'` *"), ".")
}

// autoName replaces the placeholder title of a new session's card with a
// short summary of your first message, unless the title changed meanwhile.
func (e *Engine) autoName(taskID, prompt, placeholder string) {
	title := e.SuggestTitle(prompt)
	if title == "" {
		return
	}
	e.with(func() {
		if t := e.find(taskID); t != nil && t.Title == placeholder {
			t.Title = title
		}
	})
}
