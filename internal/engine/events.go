package engine

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aapzu/drover/internal/agent"
	"github.com/aapzu/drover/internal/claude"
	"github.com/aapzu/drover/internal/codex"
	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/inbox"
	"github.com/aapzu/drover/internal/store"
	"github.com/aapzu/drover/internal/tmux"
)

const hookLoopStops = 3

// eventPoll is how often the engine reads the agents' hook events.
const eventPoll = 400 * time.Millisecond

// Run polls hook events and tmux, and applies the CLI's requests, until ctx is
// done, then waits for the work it started. Automations only run while the
// TUI is open; agents keep working in tmux when it is closed.
func (e *Engine) Run(ctx context.Context) {
	held := e.InboxHeld
	if !held {
		if release, ok := inbox.Hold(e.Root); ok {
			defer release()
			held = true
		}
	}
	if held {
		inbox.Recover(e.Root)
		go e.serveInbox(ctx)
	} else {
		e.notify("Another drover is open for this project and applies the CLI's changes")
	}
	ticker := time.NewTicker(eventPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			e.stop()
			e.work.Wait()
			e.with(func() {})
			return
		case <-ticker.C:
			e.Tick()
		}
	}
}

// exitReasons says how each dead agent ended, as ": <how>". It runs tmux, so
// call it without the lock.
func exitReasons(dead map[string]bool) map[string]string {
	reasons := map[string]string{}
	for name := range dead {
		if exit, ok := tmux.Died(name); ok {
			reasons[name] = ": " + exit.String()
		}
	}
	return reasons
}

func (e *Engine) Tick() {
	e.reloadBoard()
	live, dead := tmux.Panes()
	reasons := exitReasons(dead)
	var followUps []func()

	e.track(func() {
		running := map[string]bool{}
		for _, t := range e.state.Tasks {
			if t.PRMovePending && !agentRunning(t) {
				followUps = append(followUps, func() { e.shipTask(t) })
			}
			for key, s := range t.Sessions {
				if s.Status != store.StatusRunning {
					continue
				}
				running[s.Tmux] = true
				followUps = append(followUps, e.consumeEvents(t, key, s)...)
				if _, launching := e.launching.Load(s.Tmux); launching {
					continue
				}
				if !live[s.Tmux] && time.Since(s.UpdatedAt) > 3*time.Second && !tmux.Has(s.Tmux) {
					s.Status = store.StatusExited
					s.Activity = store.ActivityIdle
					e.touch()
					reason := reasons[s.Tmux]
					t.AddLog("Agent exited" + reason)
					e.alert(t, alertExited, "agent exited"+reason)
					tmux.Kill(s.Tmux)
				}
			}
		}
		for name := range dead {
			if !running[name] {
				tmux.Kill(name)
			}
		}
		e.expireSchedules(time.Now())
		followUps = append(followUps, e.idleTimeouts()...)
		followUps = append(followUps, e.checkInterrupted()...)
		followUps = append(followUps, e.backgroundScans()...)
		followUps = append(followUps, e.scheduleScans()...)
		followUps = append(followUps, e.dequeue()...)
		if time.Since(e.lastPoll) > 1500*time.Millisecond {
			e.lastPoll = time.Now()
			followUps = append(followUps, e.pollExternal()...)
			followUps = append(followUps, e.reconcileActivity(time.Now())...)
		}
		followUps = append(followUps, e.pollPRs()...)
		if fn := e.archiveStale(time.Now()); fn != nil {
			followUps = append(followUps, fn)
		}
	})

	for _, fn := range followUps {
		e.work.Go(fn)
	}
}

// consumeEvents applies new hook events to the session's activity and returns
// work to run outside the state lock. Called with mu held.
func (e *Engine) consumeEvents(t *store.Task, key string, s *store.Session) []func() {
	events, offset, err := agent.ReadEvents(filepath.Join(e.sessionDir(t, key), "events.jsonl"), s.EventsOffset)
	if err != nil {
		return nil
	}
	e.touch()
	s.EventsOffset = offset
	// A tool you interrupt fails with is_interrupt; checkInterrupted finds the
	// interrupt only while UpdatedAt predates it.
	events = slices.DeleteFunc(events, func(ev agent.Event) bool { return ev.IsInterrupt })
	if len(events) == 0 {
		return nil
	}
	s.Blocked, s.BlockedRoot = "", ""
	s.UpdatedAt = time.Now()
	taskID, visit := t.ID, t.Visit
	var out []func()
	h := harness.For(s.Agent)
	for _, ev := range events {
		if ev.PermissionMode != "" && h.ReportsMode() {
			s.PermissionMode = ev.PermissionMode
		}
		if s.AgentSessionID == "" && ev.SessionID != "" {
			s.AgentSessionID = ev.SessionID
		}
		switch {
		case s.AskingAgent == "":
		case ev.AgentID == "":
			s.AskingAgent = ""
		case ev.AgentID == s.AskingAgent && ev.Name != "PermissionRequest":
			s.Activity, s.AskingAgent = store.ActivityIdle, ""
		}
		// A subagent that works on after its parent's turn ended doesn't make the
		// agent busy, nor answers the plan it asks you to approve.
		working := ev.AgentID == "" || s.Activity != store.ActivityIdle && s.AskingAgent == "" && !s.PlanReview
		switch ev.Name {
		case "SessionStart":
			if ev.Source == "startup" && s.Started && ev.SessionID != s.AgentSessionID {
				// A blank conversation opened in the pane after the agent was
				// sent to the background; follow the background session.
				if s.Forked {
					return append(out, e.followBackground(t, s))
				}
				continue
			}
			s.Forked = ev.Source == "fork"
			if ev.Source == "startup" || ev.Source == "resume" {
				s.Resumed = ev.Source == "resume"
			}
			// The finish of a task started before /clear is recorded in the old
			// transcript, which the background scan no longer reads.
			if ev.Source == "startup" || ev.Source == "resume" || ev.Source == "clear" {
				s.ForgetBackground()
			}
			// /clear, /compact and forks continue under a new id; resume that one.
			if ev.SessionID != "" && ev.SessionID != s.AgentSessionID {
				s.AgentSessionID = ev.SessionID
				s.PRScan = 0
			}
			// /clear starts a new conversation without a Stop event. Codex
			// also starts one to implement a plan you approved, which
			// leaves the plan's prompt.
			if s.Activity == store.ActivityStarting || ev.Source == "clear" && !s.PlanReview {
				out = append(out, e.ready(taskID, key, s))
			}
		case "UserPromptSubmit":
			s.PlanReview = false
			s.HookStops = 0
			s.Submits++
			s.RunSchedules(ev.Prompt, time.Now())
			s.Forked = false
			s.Activity = store.ActivityThinking
			s.ClearAsksYou()
			firstTurn := !s.Started
			s.Started = true
			s.TurnInVisit = true
			prompt := strings.TrimSpace(ev.Prompt)
			typed := prompt != "" && !strings.HasPrefix(prompt, "/")
			if t.Title == "" && typed {
				t.Title, t.Prompt = agent.FirstLine(prompt), prompt
				if e.board.AutoName {
					placeholder := t.Title
					out = append(out, func() { e.autoName(taskID, prompt, placeholder) })
				}
			}
			if !t.Quick {
				if f := e.board.PRFlow; f != nil && f.Requested != "" && agent.AsksForPR(ev.Prompt) {
					out = append(out, func() { e.prRequested(taskID, visit) })
				}
				if urls := agent.ReviewedPRs(ev.Prompt); len(urls) > 0 {
					e.addPRs(t, urls, true)
				} else if firstTurn && agent.IsReviewCommand(ev.Prompt) {
					out = append(out, func() { e.reviewRequested(taskID, visit) })
				}
			}
		case "PreToolUse":
			if working {
				s.HookStops = 0
				s.Activity = store.ActivityThinking
			}
		case "PostToolUse":
			if working {
				s.Activity = store.ActivityThinking
			}
			if c, ok := claude.Schedule(ev, time.Now()); ok {
				s.ApplySchedule(c)
			}
			if id, ok := claude.BackgroundAgent(ev); ok {
				s.Background = append(s.Background, id)
			}
			if urls := ev.CreatedPRs(); len(urls) > 0 && !t.Quick {
				e.addPRs(t, urls, false)
			}
		case "PermissionRequest":
			if !working && !s.PlanReview {
				s.AskingAgent = ev.AgentID
			}
			s.Activity = store.ActivityPermission
			if h.PlanReady(ev) {
				out = append(out, e.planReady(t)...)
			} else {
				e.alert(t, alertNeedsYou, "needs you: permission requested")
			}
		case "PostToolUseFailure":
			if working {
				s.Activity = store.ActivityThinking
			}
		case "SubagentStart":
			if ev.AgentID != "" && !slices.Contains(s.Background, ev.AgentID) {
				s.Background = append(s.Background, ev.AgentID)
			}
		case "SubagentStop":
			s.EndBackground(ev.AgentID)
		case "Notification":
			// One after Stop, such as the auto-mode setup proposal, blocks nothing.
			if ev.NotificationType == "permission_prompt" && s.Activity == store.ActivityThinking {
				s.Activity = store.ActivityPermission
			}
		case "StopFailure":
			s.HookStops = 0
			s.Activity = store.ActivityIdle
			s.ClearAsksYou()
			s.Started = true
			s.TurnInVisit = false
			s.TurnEndRow = ""
			reason := cmp.Or(ev.Error, "unknown error")
			msg := "Turn failed: " + reason
			if n := len(s.Pending); n > 0 {
				msg += fmt.Sprintf("; %d queued message(s) held", n)
			}
			t.AddLog(msg)
			e.alert(t, alertNeedsYou, "turn failed: "+reason)
			if s.RespawnPending || s.StopPending {
				out = append(out, func() { e.turnEnded(taskID, key) })
			}
		case "Stop":
			out = append(out, e.stopTurn(t, key, s, ev)...)
		}
		if h.PlanApproved(ev) {
			approval := ev.Prompt
			out = append(out, func() { e.planExit(taskID, visit, approval) })
		}
		// Claude moves the transcript when the agent enters a worktree, so follow
		// the path of the latest event. A Codex subagent's events name its own.
		if ev.TranscriptPath != "" && ev.AgentID == "" {
			s.TranscriptPath = ev.TranscriptPath
		}
	}
	return out
}

// ready marks s idle at the start of a conversation and returns the work that
// types in what waits for it. Called with mu held.
func (e *Engine) ready(taskID, key string, s *store.Session) func() {
	s.Activity = store.ActivityIdle
	s.ClearAsksYou()
	s.TurnInVisit = false
	s.TurnEndRow = ""
	// A card moved while the agent started switches before its first turn;
	// flushPending waits until it is running and idle.
	respawn := s.RespawnPending
	return func() {
		if respawn {
			e.turnEnded(taskID, key)
		}
		e.flushPending(e.taskByID(taskID), key)
	}
}

// planReady alerts you to t's plan and returns the work that readies its
// approval. Called with mu held.
func (e *Engine) planReady(t *store.Task) []func() {
	taskID, visit := t.ID, t.Visit
	e.alert(t, alertPlanReady, "has a plan ready for review")
	return []func(){func() {
		e.gatePlanExit(taskID, visit)
		e.prebuildWorktree(taskID, visit)
	}}
}

// stopTurn applies a Stop event: the agent finished its turn with ev's reply.
// It returns work to run outside the state lock. Called with mu held.
func (e *Engine) stopTurn(t *store.Task, key string, s *store.Session, ev agent.Event) []func() {
	taskID, visit := t.ID, t.Visit
	s.Activity = store.ActivityIdle
	s.Started = true
	if ids, ok := claude.RunningBackgrounds(ev); ok {
		s.Background = ids
	}
	reply := ev.LastAssistantMessage
	if reply == "" {
		reply = harness.For(s.Agent).LastAssistantText(ev.TranscriptPath)
	}
	s.LastReply = reply
	s.Summary = ""
	s.ClearAsksYou()
	if harness.For(s.Agent).PlanReady(ev) {
		// Codex asks whether to implement the plan once the turn ends; nothing
		// is typed in until you answer.
		s.Activity = store.ActivityPermission
		s.PlanReview = true
		out := e.planReady(t)
		if s.RespawnPending || s.StopPending {
			out = append(out, func() { e.turnEnded(taskID, key) })
		}
		return out
	}
	if ev.StopHookActive {
		s.HookStops++
	} else {
		s.HookStops = 0
	}
	looping := s.HookStops == hookLoopStops
	if s.HookStops > 1 && !looping {
		return nil
	}
	if looping {
		t.AddLog("Agent can't stop: a Stop hook (e.g. /goal) keeps sending it back; /goal clear releases it")
		e.alert(t, alertNeedsYou, "can't stop: a Stop hook keeps sending it back")
		s.TurnInVisit = true
	}
	out := []func(){
		func() { e.lookupBranchPR(taskID) },
		func() { e.scanUsage(taskID, key) },
	}
	turn := s.ReplyTurn
	out = append(out, func() { e.summarize(taskID, key, reply, turn) })
	next := func() {
		if owner := e.taskByID(taskID); !e.shipTask(owner) {
			e.flushPending(owner, key)
		}
	}
	if s.TurnInVisit {
		s.TurnInVisit = false
		next = func() { e.runTurnEnd(taskID, key, visit, reply) }
	}
	if s.RespawnPending || s.StopPending {
		then := next
		next = func() { e.turnEnded(taskID, key); then() }
	}
	return append(out, func() { next(); e.alertTurnDone(taskID, key, reply) })
}

// expireSchedules drops the schedules of agents that stopped running, which
// lose them, and ends those that missed their run. Called with mu held.
func (e *Engine) expireSchedules(now time.Time) {
	for _, t := range e.state.Tasks {
		for _, s := range t.Sessions {
			if s.Status == store.StatusRunning {
				if s.ExpireSchedules(now) {
					e.touch()
				}
			} else if s.Polling() {
				s.ClearSchedules()
				e.touch()
			}
		}
	}
}

// backgroundScans returns follow-ups that read the transcripts of sessions with
// background tasks for the completion notices of those tasks. Called with mu
// held.
func (e *Engine) backgroundScans() []func() {
	var out []func()
	for _, t := range e.state.Tasks {
		for key, s := range t.Sessions {
			if s.Status != store.StatusRunning || !s.HasBackground() {
				continue
			}
			path := e.transcriptOf(t, s)
			if path == "" {
				continue
			}
			if _, scanning := e.backgroundScanning.LoadOrStore(s, true); scanning {
				continue
			}
			taskID, offset, h := t.ID, s.BackgroundScan, harness.For(s.Agent)
			if s.BackgroundScanPath != path {
				offset = 0
			}
			out = append(out, func() {
				defer e.backgroundScanning.Delete(s)
				done, next, err := h.BackgroundDone(path, offset)
				if err != nil {
					return
				}
				e.mu.Lock()
				defer e.mu.Unlock()
				if task := e.find(taskID); task != nil && task.Sessions[key] == s {
					running := len(s.Background)
					s.EndBackground(done...)
					// Only a finished task is worth a save; the offset can wait for one.
					if len(s.Background) != running {
						e.touch()
					}
					s.BackgroundScanPath, s.BackgroundScan = path, next
				}
			})
		}
	}
	return out
}

// scheduleScans returns follow-ups that read the schedule calls running
// sessions made, which finds those hooks didn't report, like a cron set up
// before drover was watching.
func (e *Engine) scheduleScans() []func() {
	var out []func()
	for _, t := range e.state.Tasks {
		for key, s := range t.Sessions {
			if s.Status != store.StatusRunning || !harness.For(s.Agent).Schedules() {
				continue
			}
			path := e.transcriptOf(t, s)
			if path == "" {
				continue
			}
			if _, scanning := e.scheduleScanning.LoadOrStore(s, true); scanning {
				continue
			}
			taskID, offset := t.ID, s.ScheduleScan
			if s.ScheduleScanPath != path {
				offset = 0
			}
			out = append(out, func() {
				defer e.scheduleScanning.Delete(s)
				if info, err := os.Stat(path); err != nil || info.Size() == offset {
					return
				}
				calls, next, err := claude.TranscriptSchedules(path, offset)
				if err != nil || (len(calls) == 0 && next == offset) {
					return
				}
				e.mu.Lock()
				defer e.mu.Unlock()
				task := e.find(taskID)
				if task == nil || task.Sessions[key] != s || e.transcriptOf(task, s) != path {
					return
				}
				changed := false
				for _, c := range calls {
					changed = s.ApplyScanned(c, time.Now()) || changed
				}
				s.ScheduleScanPath, s.ScheduleScan = path, next
				// The offset follows a busy agent's transcript, so only a change
				// to the schedules is worth a save.
				if changed {
					e.touch()
				} else {
					e.version.Add(1)
				}
			})
		}
	}
	return out
}

// checkInterrupted returns follow-ups that find working sessions whose turn
// you interrupted.
func (e *Engine) checkInterrupted() []func() {
	var out []func()
	for _, t := range e.state.Tasks {
		for key, s := range t.Sessions {
			if s.Status != store.StatusRunning || !s.MidTurn() {
				continue
			}
			path := e.transcriptOf(t, s)
			if path == "" {
				continue
			}
			taskID, name, offset, since, h := t.ID, s.Tmux, s.EventsOffset, s.UpdatedAt, harness.For(s.Agent)
			out = append(out, func() {
				if !h.Interrupted(path, since) {
					return
				}
				var task *store.Task
				e.with(func() {
					task = e.find(taskID)
					if task == nil || task.Sessions[key] != s || s.Status != store.StatusRunning || s.EventsOffset != offset {
						task = nil
						return
					}
					if e.typingInto(name) {
						task = nil
						return
					}
					s.Activity = store.ActivityIdle
					s.TurnInVisit = false
					s.TurnEndRow = ""
					task.AddLog("Turn interrupted")
				})
				if task != nil {
					e.turnEnded(taskID, key)
					e.flushPending(task, key)
				}
			})
		}
	}
	return out
}

// reconcileGrace is how long an agent's hooks stay quiet, and Claude Code's own
// status unchanged, before reconcileActivity trusts that status over the
// hooks. It outlasts the hooks' 10s timeout.
var reconcileGrace = 15 * time.Second

// reconcileActivity corrects the activity of agents whose hook events went
// missing, for example because the binary their hooks run was moved, from the
// status Claude Code keeps in its registry of running sessions, or for a
// harness without one from its transcript and screen. Without it a card keeps
// whatever its last event said, such as "waiting for you" while the agent
// works. Called with mu held; reading a transcript is returned as a follow-up.
func (e *Engine) reconcileActivity(now time.Time) []func() {
	var live map[string]claude.Live
	var out []func()
	for _, t := range e.state.Tasks {
		for key, s := range t.Sessions {
			if s.Status != store.StatusRunning || s.Activity == store.ActivityStarting {
				continue
			}
			if _, launching := e.launching.Load(s.Tmux); launching {
				continue
			}
			h := harness.For(s.Agent)
			if !h.ListsRunning() {
				if fn := e.reconcileTurn(t, key, s, now); fn != nil {
					out = append(out, fn)
				}
				continue
			}
			if now.Sub(s.UpdatedAt) < reconcileGrace {
				continue
			}
			if live == nil {
				live = h.Running()
			}
			l, ok := live[s.AgentSessionID]
			if !ok || now.Sub(time.UnixMilli(l.StatusUpdatedAt)) < reconcileGrace {
				continue
			}
			switch {
			case l.Status == "busy" && s.Activity == store.ActivityIdle && !s.HasBackground():
				s.TurnInVisit = true
				e.reconciled(t, s, store.ActivityThinking, "working")
			case l.Status == "waiting" && s.Activity != store.ActivityPermission:
				e.reconciled(t, s, store.ActivityPermission, "waiting for you")
			case l.Status == "idle" && s.Activity != store.ActivityIdle:
				out = append(out, e.reconcileStop(t, key, s))
			}
		}
	}
	return out
}

// reconcileTurn returns the follow-up that corrects the mode and activity of
// an agent whose harness keeps no registry, from the last turn in its
// transcript and, for a question the transcript leaves out, its screen.
// Called with mu held.
func (e *Engine) reconcileTurn(t *store.Task, key string, s *store.Session, now time.Time) func() {
	path := e.transcriptOf(t, s)
	if path == "" {
		return nil
	}
	taskID, name, offset, activity, mode, h := t.ID, s.Tmux, s.EventsOffset, s.Activity, s.PermissionMode, harness.For(s.Agent)
	quiet := now.Sub(s.UpdatedAt) >= reconcileGrace
	return func() {
		turn := h.LastTurn(path, mode)
		asks := false
		if quiet && activity == store.ActivityThinking && turn.State != codex.TurnComplete && turn.State != codex.TurnAborted {
			if screen, err := tmux.Screen(name); err == nil {
				asks = h.ScreenAsks(screen)
			}
		}
		var stop func()
		e.track(func() {
			task := e.find(taskID)
			if task == nil || task.Sessions[key] != s || s.Status != store.StatusRunning || s.EventsOffset != offset || s.Activity != activity {
				return
			}
			if e.typingInto(name) {
				return
			}
			if turn.Mode != "" && turn.Mode != mode && s.PermissionMode == mode && turn.ModeAt.After(s.ModeSetAt) {
				s.PermissionMode = turn.Mode
				e.touch()
			}
			missed := turn.At.After(s.UpdatedAt) && now.Sub(turn.At) >= reconcileGrace
			switch {
			case !quiet:
			case s.PlanReview:
				if turn.State == codex.TurnStarted && missed {
					s.PlanReview = false
					s.TurnInVisit = true
					e.reconciled(task, s, store.ActivityThinking, "working")
				}
			case asks:
				e.reconciled(task, s, store.ActivityPermission, "waiting for you")
			case turn.State == codex.TurnStarted && missed && activity == store.ActivityIdle && !s.HasBackground():
				s.TurnInVisit = true
				e.reconciled(task, s, store.ActivityThinking, "working")
			case turn.State == codex.TurnComplete && missed && s.MidTurn():
				stop = e.reconcileStop(task, key, s)
			}
		})
		if stop != nil {
			stop()
		}
	}
}

// reconciled sets the activity s's harness reports and logs that no hook event
// said so. Called with mu held.
func (e *Engine) reconciled(t *store.Task, s *store.Session, activity store.Activity, what string) {
	s.Activity = activity
	s.ClearAsksYou()
	s.UpdatedAt = time.Now()
	e.touch()
	t.AddLog(fmt.Sprintf("%s reports the agent %s, but no hook event said so; its hooks may be failing", harness.For(s.Agent).Title(), what))
}

// reconcileStop returns the follow-up that ends the turn of an agent its
// harness reports idle while drover still has it working, as its Stop event
// would have, with the last reply in its transcript. Called with mu held.
func (e *Engine) reconcileStop(t *store.Task, key string, s *store.Session) func() {
	taskID, path, name, offset, activity, h := t.ID, e.transcriptOf(t, s), s.Tmux, s.EventsOffset, s.Activity, harness.For(s.Agent)
	return func() {
		ev := agent.Event{Name: "Stop", TranscriptPath: path}
		// A Stop with a plan to approve carries no message.
		if !h.PlanReady(ev) {
			ev.LastAssistantMessage = h.LastAssistantText(path)
		}
		var next []func()
		e.with(func() {
			task := e.find(taskID)
			if task == nil || task.Sessions[key] != s || s.Status != store.StatusRunning || s.EventsOffset != offset || s.Activity != activity {
				return
			}
			if e.typingInto(name) {
				return
			}
			task.AddLog(h.Title() + " reports the agent idle, but no hook event ended its turn; its hooks may be failing")
			next = e.stopTurn(task, key, s, ev)
			s.UpdatedAt = time.Now()
		})
		for _, fn := range next {
			e.work.Go(fn)
		}
	}
}

// followBackground hands a session that moved to a background Claude Code
// process over to pollExternal, which mirrors it until it exits, and returns
// the follow-up that stops the blank pane left behind. Called with mu held.
func (e *Engine) followBackground(t *store.Task, s *store.Session) func() {
	s.Forked = false
	s.Imported = true
	s.Status = store.StatusExternal
	s.Activity = store.ActivityIdle
	s.Pending = nil
	s.ForgetBackground()
	s.PID = 0
	if l, ok := claude.Running()[s.AgentSessionID]; ok {
		s.PID = l.PID
	}
	t.AddLog(fmt.Sprintf("Conversation moved to background session %s", agent.ShortID(s.AgentSessionID)))
	name := s.Tmux
	return func() { tmux.Stop(name) }
}

func (e *Engine) taskByID(id string) *store.Task {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t := e.find(id); t != nil {
		return t
	}
	return &store.Task{}
}

// planTarget returns the card and the planExitTarget column of the plan-mode
// column the task's card is in, if it is in one and visit is still current.
func (e *Engine) planTarget(taskID string, visit int) (t, card *store.Task, target config.Column, ok bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t = e.find(taskID)
	if t == nil || t.Visit != visit {
		return nil, nil, config.Column{}, false
	}
	card = store.Driver(e.state.Tasks, t)
	col, _, _ := e.board.Column(card.ColumnID)
	target, found := e.board.Find(col.PlanExitTarget)
	ok = e.board.PermissionMode(col) == "plan" && col.PlanExitTarget != "" && found
	return t, card, target, ok
}

// planGateHeldWait is how long planExit gives the agent's hook to start holding
// at an open gate before it interrupts the agent instead.
const planGateHeldWait = 2 * time.Second

// rootAgent returns the tmux session of t's agent if it is running in the
// project root of a repository and target wants its own worktree.
func (e *Engine) rootAgent(t *store.Task, target config.Column) string {
	var name string
	e.with(func() {
		s := t.Sessions[store.MainSession]
		if s != nil && s.Status == store.StatusRunning && s.Cwd == e.Root && !target.NoWorktree && e.isRepo {
			name = s.Tmux
		}
	})
	return name
}

// heldAgent returns the tmux session of t's agent if it has to be held when it
// leaves plan mode for target: it moves into its worktree, or it restarts to
// leave plan mode at all.
func (e *Engine) heldAgent(t *store.Task, target config.Column) string {
	if name := e.rootAgent(t, target); name != "" {
		return name
	}
	var name string
	e.with(func() {
		if s := t.Sessions[store.MainSession]; s != nil && s.Status == store.StatusRunning && !harness.For(s.Agent).SwitchesMidTurn() {
			name = s.Tmux
		}
	})
	return name
}

// planGate returns the plan gate file next to the events file of t's agent.
func (e *Engine) planGate(t *store.Task) string {
	var dir string
	e.with(func() { dir = e.sessionDir(t, store.MainSession) })
	return agent.PlanGatePath(filepath.Join(dir, "events.jsonl"))
}

// gatePlanExit opens the plan gate when the plan is ready for review, so an
// agent heldAgent names is held in its hook after you approve, until planExit
// has moved it.
func (e *Engine) gatePlanExit(taskID string, visit int) {
	t, _, target, ok := e.planTarget(taskID, visit)
	if !ok || e.heldAgent(t, target) == "" {
		return
	}
	if err := agent.OpenPlanGate(e.planGate(t)); err != nil {
		e.logf(t, "Couldn't hold the agent for the plan exit, it is interrupted instead: %v", err)
	}
}

// prebuildWorktree builds the worktree the agent moves into once the plan is
// approved while you review the plan.
func (e *Engine) prebuildWorktree(taskID string, visit int) {
	unlock := e.lockTask(taskID)
	defer unlock()
	t, card, target, ok := e.planTarget(taskID, visit)
	if !ok || target.NoWorktree || !e.isRepo {
		return
	}
	defer e.setBusy(card.ID, "")
	if _, err := e.ensureWorktree(t, target, card.ID); err != nil {
		e.logf(card, "Prebuilding the worktree failed, it is built again if the plan is approved: %v", err)
	}
}

// planExit moves the card the agent works for out of a plan-mode column once
// the agent leaves plan mode, to the column's planExitTarget.
func (e *Engine) planExit(taskID string, visit int, approval string) {
	gate := e.planGate(e.taskByID(taskID))
	defer func() {
		if err := agent.ClosePlanGate(gate); err != nil {
			e.logf(e.taskByID(taskID), "Couldn't release the agent held for the plan exit, it carries on by itself soon: %v", err)
		}
	}()
	t, _, target, ok := e.planTarget(taskID, visit)
	if !ok {
		return
	}
	name := e.heldAgent(t, target)
	gated := name != "" && agent.PlanGateHeld(gate, planGateHeldWait)
	interrupted := name != "" && !gated
	if interrupted {
		if err := e.interrupt(name); err != nil {
			e.logf(t, "Couldn't interrupt the agent before creating its worktree: %v", err)
			interrupted = false
		}
	}
	// Releasing a held agent lets it carry on in the project root.
	stop := func() {
		if !gated {
			return
		}
		if err := e.interrupt(name); err != nil {
			e.logf(t, "Couldn't interrupt the agent held for the plan exit: %v", err)
		}
	}
	unlock := e.lockTask(taskID)
	defer unlock()
	_, card, target, ok := e.planTarget(taskID, visit)
	if !ok {
		stop()
		if interrupted || gated {
			e.logf(t, "Interrupted the agent for the plan exit, but the card moved before it could follow")
		}
		return
	}
	e.logf(card, "Plan approved, moving to %s", target.Name)
	if err := e.moveLocked(card.ID, target.ID, MoveOptions{}); err != nil {
		stop()
		e.logf(card, "Plan-exit move failed: %v", err)
		return
	}
	// The agent keeps working in the same turn after leaving plan mode, now
	// with the target's permissions, so that turn belongs to the new visit.
	var dir string
	moved, restart := false, false
	e.with(func() {
		s := t.Sessions[store.MainSession]
		if s == nil || s.Status != store.StatusRunning {
			return
		}
		restart = !harness.For(s.Agent).SwitchesMidTurn()
		s.TurnInVisit = true
		if mode := e.board.PermissionMode(target); mode != "" {
			s.SetMode(mode)
		} else {
			s.ModeInherited = true
		}
		s.RespawnPending = false
		if dir = e.dirOf(t); s.MovedFrom(dir) {
			moved, name = true, s.Tmux
		}
	})
	if moved || restart {
		if !interrupted && !gated {
			if err := e.interrupt(name); err != nil {
				e.logf(t, "Couldn't interrupt the agent to switch it to %s's settings: %v", target.Name, err)
			}
		}
		if err := e.restartAgent(t, store.MainSession, target, dir); err != nil {
			e.logf(t, "Switching the agent to %s's settings failed: %v", target.Name, err)
			e.notify("#%d: switching the agent to %s's settings failed: %v", card.Number, target.Name, err)
			return
		}
	}
	switch {
	case restart && gated && approval != "":
		// The agent was stopped while its hook held your approval, which
		// never reached it.
		e.sendMessage(t, store.MainSession, approval)
	case moved:
		e.sendMessage(t, store.MainSession, "The plan is approved. Continue implementing it in your new worktree.")
	case interrupted || restart:
		e.sendMessage(t, store.MainSession, "The plan is approved. Continue implementing it.")
	}
}

// shipTask runs shipOpenedPR under the task lock, if a move is pending.
func (e *Engine) shipTask(t *store.Task) bool {
	e.mu.Lock()
	pending := t.PRMovePending
	e.mu.Unlock()
	if !pending {
		return false
	}
	unlock := e.lockTask(t.ID)
	defer unlock()
	return e.shipOpenedPR(t)
}

// shipOpenedPR moves the card that took its session's first PR to the
// prFlow's opened column once the agent is idle, unless you moved it first.
// A PR you review goes to the reviewFlow's started column instead, once gh has
// confirmed it isn't yours, also from the column imported reviews land in. A
// card whose agent runs outside drover never moves.
// It reports whether it moved the card. The caller holds the task lock.
func (e *Engine) shipOpenedPR(t *store.Task) bool {
	e.mu.Lock()
	pending := t.PRMovePending
	e.mu.Unlock()
	if !pending {
		return false
	}
	var target config.Column
	reason := "PR opened"
	e.with(func() {
		col, _, _ := e.board.Column(t.ColumnID)
		review := t.PR.IsReview()
		if hasExternal(t) || !agentIdle(t) {
			return
		}
		if review && t.PR.State == "" {
			// gh hasn't said yet whether the PR is yours. A card in Done is
			// no longer polled, so it never will.
			if col.IsDone() {
				t.PRMovePending = false
			}
			return
		}
		t.PRMovePending = false
		if review {
			reason = "Review started"
		}
		target = e.flowColumn(e.startRef(review))
		switch {
		case target.ID == "" || target.ID == col.ID:
			target = config.Column{}
		case !isAgentColumn(col) && !(review && col.ID == e.board.ReviewImport(false).ID):
			t.AddLog(fmt.Sprintf("%s, not moving to %s: the card is in %s", reason, target.Name, col.Name))
			target = config.Column{}
		}
	})
	if target.ID == "" {
		return false
	}
	e.logf(t, "%s, moving to %s", reason, target.Name)
	if err := e.moveLocked(t.ID, target.ID, MoveOptions{}); err != nil {
		e.logf(t, "%s move failed: %v", reason, err)
		e.notify("#%d: moving to %s failed: %v", t.Number, target.Name, err)
		return false
	}
	return true
}

// prRequested moves the card the agent works for to the prFlow's requested
// column when you ask the agent to open a PR from an earlier agent column.
func (e *Engine) prRequested(taskID string, visit int) {
	unlock := e.lockTask(taskID)
	defer unlock()
	e.mu.Lock()
	t := e.find(taskID)
	if t == nil || t.Visit != visit || e.board.PRFlow == nil {
		e.mu.Unlock()
		return
	}
	card := store.Driver(e.state.Tasks, t)
	col, idx, _ := e.board.Column(card.ColumnID)
	target, ok := e.board.Find(e.board.PRFlow.Requested)
	_, targetIdx, _ := e.board.Column(target.ID)
	e.mu.Unlock()
	if !ok || !isAgentColumn(col) || idx >= targetIdx {
		return
	}
	e.logf(card, "PR requested, moving to %s", target.Name)
	if err := e.moveLocked(card.ID, target.ID, MoveOptions{skipEnter: true}); err != nil {
		e.logf(card, "PR-request move failed: %v", err)
		return
	}
	e.claimTurn(t, taskID)
}

// reviewRequested moves a card still in the first column to the review lane
// when its agent's first prompt tells it to review with a command that names
// no PR: to the reviewFlow's started column, else the lane's first column.
func (e *Engine) reviewRequested(taskID string, visit int) {
	unlock := e.lockTask(taskID)
	defer unlock()
	e.mu.Lock()
	t := e.find(taskID)
	if t == nil || t.Visit != visit {
		e.mu.Unlock()
		return
	}
	card := store.Driver(e.state.Tasks, t)
	var target config.Column
	found := false
	if f := e.board.ReviewFlow; f != nil {
		target, found = e.board.Find(f.Started)
	}
	if !found {
		for _, c := range e.board.Columns {
			if c.InReviewLane() {
				target, found = c, true
				break
			}
		}
	}
	col, _, _ := e.board.Column(card.ColumnID)
	first := card.ColumnID == e.board.FirstColumn().ID
	e.mu.Unlock()
	if !found || !first || card.PR != nil || !isAgentColumn(col) || target.ID == card.ColumnID {
		return
	}
	e.logf(card, "Review requested, moving to %s", target.Name)
	if err := e.moveLocked(card.ID, target.ID, MoveOptions{skipEnter: true}); err != nil {
		e.logf(card, "Review-request move failed: %v", err)
		return
	}
	e.claimTurn(t, taskID)
}

// claimTurn makes the agent's current turn count for the visit a move just
// started. A turn that already ended had its turn end dropped as belonging to
// the previous visit, so it is run for this one; a turn still in progress is
// marked as part of the new visit. Does nothing unless the main session runs.
func (e *Engine) claimTurn(t *store.Task, taskID string) {
	e.with(func() {
		s := t.Sessions[store.MainSession]
		if s == nil || s.Status != store.StatusRunning {
			return
		}
		if s.Activity == store.ActivityIdle {
			visit, reply := t.Visit, s.LastReply
			e.work.Go(func() { e.runTurnEnd(taskID, store.MainSession, visit, reply) })
		} else {
			s.TurnInVisit = true
		}
	})
}

// turnEnded applies a deferred stop, or failing that a deferred settings
// switch, once the agent's turn ends.
func (e *Engine) turnEnded(taskID, key string) {
	if !e.stopPending(taskID, key) {
		e.respawnPending(taskID, key)
	}
}

// stopPending stops an agent whose card moved mid-turn into a column that runs
// no agent. It reports whether the agent was stopped.
func (e *Engine) stopPending(taskID, key string) bool {
	unlock := e.lockTask(taskID)
	defer unlock()
	e.mu.Lock()
	t := e.find(taskID)
	var s *store.Session
	due := false
	if t != nil {
		s = t.Sessions[key]
		col := e.sessionColumn(t)
		due = s != nil && s.StopPending && s.Status == store.StatusRunning &&
			key == store.MainSession && !isAgentColumn(col) && !col.KeepAgent
	}
	if due && s.HasBackground() {
		e.mu.Unlock()
		return false
	}
	if s != nil {
		s.StopPending = false
		e.touch()
	}
	e.mu.Unlock()
	if !due {
		return false
	}
	e.stopSessions(t, "", store.StatusSuspended)
	return true
}

// respawnPending switches an agent whose card moved mid-turn into a column
// with other settings or another directory, in place or by resuming its
// conversation. A keepAgent column drops a pending settings switch and keeps
// the agent's settings.
func (e *Engine) respawnPending(taskID, key string) {
	unlock := e.lockTask(taskID)
	defer unlock()
	e.respawnLocked(taskID, key)
}

// respawnLocked is respawnPending for a caller that holds lockTask(taskID).
func (e *Engine) respawnLocked(taskID, key string) {
	e.mu.Lock()
	t := e.find(taskID)
	var s *store.Session
	var col config.Column
	if t != nil {
		s = t.Sessions[key]
		col = e.sessionColumn(t)
	}
	mode := e.board.PermissionMode(col)
	worktree := e.Root
	if t != nil {
		worktree = e.dirOf(t)
	}
	due := s != nil && s.RespawnPending && s.Status == store.StatusRunning &&
		key == store.MainSession && !col.KeepAgent && settingsDiffer(s, e.agentSettings(t, col, s.Agent), mode, worktree)
	if due && waitsForBackground(s, mode) {
		e.mu.Unlock()
		return
	}
	if s != nil {
		s.RespawnPending = false
		e.touch()
	}
	e.mu.Unlock()
	if !due {
		return
	}
	if err := e.switchSettings(t, key, col, worktree); err != nil {
		e.logf(t, "Respawn failed: %v", err)
		e.notify("#%d: respawning the agent failed: %v", t.Number, err)
	}
}

// waitsForBackground reports whether a due switch to mode must wait for s's
// background agents, which a restart would kill.
func waitsForBackground(s *store.Session, mode string) bool {
	return s.HasBackground() && (mode != "plan" || s.PermissionMode == "plan")
}

// dequeue starts queued sessions while there are free slots. Called with mu held.
func (e *Engine) dequeue() []func() {
	free := e.limit() - e.runningCount()
	var out []func()
	for _, t := range e.state.Tasks {
		for key, s := range t.Sessions {
			if free <= 0 {
				return out
			}
			if s.Status != store.StatusQueued {
				continue
			}
			free--
			s.Status = store.StatusRunning
			s.Activity = store.ActivityStarting
			s.UpdatedAt = time.Now()
			e.touch()
			e.launching.Store(s.Tmux, true)
			taskID, key, name := t.ID, key, s.Tmux
			out = append(out, func() {
				defer e.launching.Delete(name)
				e.startQueued(taskID, key)
			})
		}
	}
	return out
}

func (e *Engine) startQueued(taskID, key string) {
	unlock := e.lockTask(taskID)
	defer unlock()
	e.setBusy(taskID, "starting agent")
	defer e.setBusy(taskID, "")
	e.mu.Lock()
	t := e.find(taskID)
	e.mu.Unlock()
	if t != nil {
		e.launchQueued(t, key)
	}
}

// launchQueued starts a dequeued session in tmux. The caller holds the task lock.
func (e *Engine) launchQueued(t *store.Task, key string) {
	e.mu.Lock()
	s := t.Sessions[key]
	if s == nil {
		e.mu.Unlock()
		return
	}
	col := e.sessionColumn(t)
	// The task may have moved or been stopped while waiting for its lock.
	if s.Status != store.StatusRunning || s.Activity != store.ActivityStarting || key != store.MainSession {
		e.mu.Unlock()
		return
	}
	dir := e.sessionDir(t, key)
	want := e.board.PermissionMode(col)
	settings := e.agentSettings(t, col, s.Agent)
	launch := harness.Launch{
		Exe:            e.exe,
		Dir:            dir,
		Events:         filepath.Join(dir, "events.jsonl"),
		SessionID:      s.AgentSessionID,
		Resume:         s.Started && s.AgentSessionID != "",
		PermissionMode: resumeMode(want, s, !s.Started),
		Model:          settings.Model,
		Effort:         settings.Effort,
	}
	s.Model, s.Effort = launch.Model, launch.Effort
	s.SetMode(want)
	e.touch()
	e.mu.Unlock()
	worktree, err := e.ensureWorktree(t, col, t.ID)
	if err != nil {
		e.with(func() {
			s.Status = store.StatusExited
			s.Activity = store.ActivityIdle
			t.AddLog(fmt.Sprintf("Worktree failed: %v", err))
		})
		e.notify("#%d: %v", t.Number, err)
		return
	}
	if launch.Resume && worktree != e.Root {
		e.carryTranscript(t, key, worktree)
	}
	e.with(func() { s.UpdatedAt = time.Now() })
	e.startTmux(t, key, worktree, launch)
}
