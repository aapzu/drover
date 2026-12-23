package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/inbox"
	"github.com/aapzu/drover/internal/store"
)

// serveInbox applies the requests the drover CLI queued, one after another.
// Requests still queued when the board quits wait for the next one.
func (e *Engine) serveInbox(ctx context.Context) {
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	lastErr := ""
	for {
		for ctx.Err() == nil {
			p, ok, err := inbox.Next(e.Root)
			if err != nil {
				if msg := err.Error(); msg != lastErr {
					lastErr = msg
					e.notify("inbox: %v", err)
				}
				break
			}
			lastErr = ""
			if !ok {
				break
			}
			e.answer(p)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (e *Engine) answer(p inbox.Pending) {
	res := e.applyRequest(p)
	op := cmp.Or(p.Request.Op, "request")
	switch {
	case res.Error != "":
		e.notify("drover %s: %s", op, res.Error)
	case p.Request.Op == inbox.OpAdd:
		e.notify("Added #%d %s", res.Number, res.Title)
	}
	if err := inbox.Reply(e.Root, p.ID, res); err != nil {
		e.notify("drover %s: could not answer the CLI: %v", op, err)
	}
	inbox.Finish(e.Root, p.ID)
}

func (e *Engine) applyRequest(p inbox.Pending) (res inbox.Result) {
	defer func() {
		if r := recover(); r != nil {
			res = inbox.Result{Error: fmt.Sprintf("internal error: %v", r)}
		}
	}()
	if p.Err != nil {
		return inbox.Result{Error: fmt.Sprintf("unreadable request: %v", p.Err)}
	}
	r := p.Request
	var err error
	switch r.Op {
	case inbox.OpAdd:
		res, err = e.inboxAdd(r)
	case inbox.OpMove:
		res, err = e.inboxMove(r)
	case inbox.OpEdit:
		res, err = e.inboxEdit(r)
	case inbox.OpRemove:
		res, err = e.inboxRemove(r)
	case inbox.OpSuspend:
		res, err = e.inboxSuspend(r)
	case inbox.OpResume:
		res, err = e.inboxResume(r)
	case inbox.OpLabel:
		res, err = e.inboxLabel(r)
	default:
		err = fmt.Errorf("unknown request %q", r.Op)
	}
	if err != nil {
		res.Error = err.Error()
	}
	return res
}

// taskID returns the id of card #number.
func (e *Engine) taskID(number int) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.byNumber(number)
	if t == nil {
		return "", fmt.Errorf("no card #%d", number)
	}
	return t.ID, nil
}

func (e *Engine) findColumn(ref string) (config.Column, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	col, ok := e.board.Find(ref)
	if !ok {
		return col, fmt.Errorf("unknown column %q", ref)
	}
	return col, nil
}

func (e *Engine) inboxAdd(r inbox.Request) (inbox.Result, error) {
	if !harness.Valid(r.Agent) {
		return inbox.Result{}, fmt.Errorf("unknown agent %q", r.Agent)
	}
	first := e.firstColumn()
	col := first
	if r.Column != "" {
		var err error
		if col, err = e.findColumn(r.Column); err != nil {
			return inbox.Result{}, err
		}
	}
	if r.Linear != "" {
		return e.inboxImport(r.Linear, deref(r.Model), r.Agent, r.Labels, first, col)
	}
	title := strings.TrimSpace(deref(r.Title))
	if title == "" {
		return inbox.Result{}, errors.New("a card needs a title")
	}
	task := e.addTask(&store.Task{Title: title, Prompt: deref(r.Prompt), ColumnID: col.ID, Model: deref(r.Model), Agent: r.Agent, Labels: store.NormalizeLabels(r.Labels)})
	res := inbox.Result{Number: task.Number, Title: task.Title, Column: col.Name, Labels: task.Labels}
	switch {
	case col.ID == first.ID:
	case col.IsAgent():
		if _, err := e.startCard(task, col, true, "card"); err != nil {
			if _, left := e.taskID(task.Number); left == nil {
				err = fmt.Errorf("#%d is still on the board in %s: %w", task.Number, col.Name, err)
			}
			return inbox.Result{}, err
		}
	case !col.IsDone():
		_, _, unlock := e.lockGroup(task.ID)
		defer unlock()
		e.runEnterGroup(task, e.withoutAgent(task, col.Automations.OnEnter), groupContext{from: col, to: col})
	}
	return res, nil
}

// inboxImport imports the Linear issue into the first column and moves it to
// col. The card stays in the first column when the move fails, because a card
// that holds an issue is never discarded.
func (e *Engine) inboxImport(ref, model, agent string, labels []string, first, col config.Column) (inbox.Result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	issue, err := e.LinearIssue(ctx, ref)
	if err != nil {
		return inbox.Result{}, err
	}
	issue.Labels = append(issue.Labels, labels...)
	added := e.ImportIssues([]Issue{issue})
	if len(added) == 0 {
		return inbox.Result{}, fmt.Errorf("%s is already on the board", issue.Key)
	}
	task := added[0]
	e.with(func() {
		task.Agent = agent
		if model != "" {
			task.Model = model
			logModel(task)
		}
	})
	res := inbox.Result{Number: task.Number, Title: task.Title, Column: first.Name, Labels: task.Labels}
	if col.ID == first.ID {
		return res, nil
	}
	if err := e.Move(task.ID, col.ID, MoveOptions{}); err != nil {
		return res, fmt.Errorf("added #%d to %s, but moving it to %s failed: %w", res.Number, first.Name, col.Name, err)
	}
	res.Column = col.Name
	return res, nil
}

func (e *Engine) inboxLabel(r inbox.Request) (inbox.Result, error) {
	res := inbox.Result{Number: r.Number}
	id, err := e.taskID(r.Number)
	if err != nil {
		return res, err
	}
	res.Labels, err = e.SetLabels(id, r.Labels, r.Unlabels)
	return res, err
}

func (e *Engine) inboxMove(r inbox.Request) (inbox.Result, error) {
	res := inbox.Result{Number: r.Number}
	e.mu.Lock()
	t := e.byNumber(r.Number)
	var id string
	var col config.Column
	found := false
	if t != nil {
		id = t.ID
		from, _, _ := e.board.Column(t.ColumnID)
		col, found = e.board.FindFrom(r.Column, from)
	}
	e.mu.Unlock()
	switch {
	case t == nil:
		return res, fmt.Errorf("no card #%d", r.Number)
	case !found:
		return res, fmt.Errorf("unknown column %q", r.Column)
	}
	if err := e.Move(id, col.ID, MoveOptions{}); err != nil {
		return res, err
	}
	res.Column = col.Name
	return res, nil
}

func (e *Engine) inboxEdit(r inbox.Request) (res inbox.Result, err error) {
	res.Number = r.Number
	switchNow := ""
	e.with(func() {
		t := e.byNumber(r.Number)
		if t == nil {
			err = fmt.Errorf("no card #%d", r.Number)
			return
		}
		if r.Title != nil {
			title := strings.TrimSpace(*r.Title)
			if title == "" {
				err = errors.New("a card needs a title")
				return
			}
			t.Title = title
		}
		if r.Prompt != nil {
			t.Prompt = *r.Prompt
		}
		if r.Model != nil {
			switchNow = e.setModel(t, strings.TrimSpace(*r.Model))
		}
	})
	if switchNow != "" {
		e.respawnPending(switchNow, store.MainSession)
	}
	return res, err
}

// setModel gives t's group its own model, or with "" hands it back to the
// columns. A running agent switches to it once it is idle; setModel returns
// the owner's id when that is now. Called with mu held.
func (e *Engine) setModel(t *store.Task, model string) string {
	owner := e.owner(t)
	if owner.Model == model {
		return ""
	}
	owner.Model = model
	logModel(owner)
	s := owner.Sessions[store.MainSession]
	if s == nil || s.Status != store.StatusRunning {
		return ""
	}
	s.RespawnPending = true
	if s.Activity != store.ActivityIdle {
		return ""
	}
	return owner.ID
}

func logModel(t *store.Task) {
	if t.Model == "" {
		t.AddLog("Model cleared: the agent follows its columns' models")
		return
	}
	t.AddLog("Runs on model " + t.Model + " in every column")
}

func (e *Engine) inboxRemove(r inbox.Request) (inbox.Result, error) {
	res := inbox.Result{Number: r.Number}
	id, err := e.taskID(r.Number)
	if err != nil {
		return res, err
	}
	e.mu.Lock()
	alone := len(store.Members(e.state.Tasks, e.owner(e.find(id)))) == 1
	e.mu.Unlock()
	if alone && !r.Force && e.WorktreeDirty(id) {
		return res, fmt.Errorf("#%d's worktree has uncommitted changes; use --force to delete it", r.Number)
	}
	return res, e.DeleteTask(id)
}

func (e *Engine) inboxSuspend(r inbox.Request) (inbox.Result, error) {
	res := inbox.Result{Number: r.Number}
	id, err := e.taskID(r.Number)
	if err != nil {
		return res, err
	}
	return res, e.suspend(id)
}

func (e *Engine) inboxResume(r inbox.Request) (inbox.Result, error) {
	res := inbox.Result{Number: r.Number}
	id, err := e.taskID(r.Number)
	if err != nil {
		return res, err
	}
	if err := e.Start(id); err != nil {
		return res, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.find(id)
	if t == nil {
		return res, fmt.Errorf("no card #%d", r.Number)
	}
	col, _, _ := e.board.Column(t.ColumnID)
	res.Column = col.Name
	if s := e.owner(t).AgentSession(); s != nil && s.Status == store.StatusQueued {
		res.Queued = true
	}
	return res, nil
}

func (e *Engine) firstColumn() config.Column {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.board.FirstColumn()
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
