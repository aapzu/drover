package engine

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aapzu/drover/internal/agent"
	"github.com/aapzu/drover/internal/claude"
	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/store"
	"github.com/aapzu/drover/internal/tmux"
)

// consume writes hook event lines for a session and applies them on e,
// returning the follow-ups consumeEvents asks for.
func consume(t *testing.T, e *Engine, task *store.Task, s *store.Session, lines ...string) []func() {
	t.Helper()
	s.Dir = t.TempDir()
	path := filepath.Join(s.Dir, "events.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if events, _, _ := agent.ReadEvents(path, 0); len(events) != len(lines) {
		t.Fatalf("parsed %d of %d event lines", len(events), len(lines))
	}
	task.Sessions = map[string]*store.Session{store.MainSession: s}
	return e.consumeEvents(task, store.MainSession, s)
}

func consumeLines(t *testing.T, s *store.Session, lines ...string) {
	t.Helper()
	consume(t, &Engine{}, &store.Task{ID: "t1"}, s, lines...)
}

func TestStopHookLoopMovesToWaiting(t *testing.T) {
	const hookStop = `{"hook_event_name":"Stop","stop_hook_active":true,"last_assistant_message":"Still waiting on you."}`
	const tool = `{"hook_event_name":"PreToolUse","tool_name":"Bash"}`
	const prompt = `{"hook_event_name":"UserPromptSubmit","prompt":"hi"}`
	const failure = `{"hook_event_name":"StopFailure","error":"server_error"}`
	const turnEnd = 4
	for name, tc := range map[string]struct {
		lines     []string
		hookStops int
		followUps int
		logged    int
	}{
		"a Stop forced by a hook ends the turn": {[]string{hookStop}, 1, turnEnd, 0},
		"the second forced Stop is skipped":     {[]string{hookStop, hookStop}, 2, turnEnd, 0},
		"the loop is detected":                  {[]string{hookStop, hookStop, hookStop}, 3, 2 * turnEnd, 1},
		"the loop is reported once":             {[]string{hookStop, hookStop, hookStop, hookStop, hookStop}, 5, 2 * turnEnd, 1},
		"a tool call breaks the run":            {[]string{hookStop, hookStop, tool, hookStop}, 1, 2 * turnEnd, 0},
		"a prompt breaks the run":               {[]string{hookStop, hookStop, prompt, hookStop}, 1, 2 * turnEnd, 0},
		"a failed turn breaks the run":          {[]string{hookStop, hookStop, failure, hookStop}, 1, 2 * turnEnd, 0},
		"a normal Stop ends the run":            {[]string{hookStop, hookStop, `{"hook_event_name":"Stop"}`}, 0, 2 * turnEnd, 0},
	} {
		t.Run(name, func(t *testing.T) {
			e := &Engine{board: &config.Board{}}
			task := &store.Task{ID: "t1"}
			e.state = &store.State{Tasks: []*store.Task{task}}
			s := &store.Session{Activity: store.ActivityThinking}
			followUps := consume(t, e, task, s, tc.lines...)
			if s.HookStops != tc.hookStops || len(followUps) != tc.followUps {
				t.Errorf("%d hook stops with %d follow-ups, want %d with %d", s.HookStops, len(followUps), tc.hookStops, tc.followUps)
			}
			logged := 0
			for _, l := range task.Log {
				if strings.Contains(l.Text, "can't stop") {
					logged++
				}
			}
			if logged != tc.logged {
				t.Errorf("logged the loop %d times, want %d", logged, tc.logged)
			}
		})
	}
}

func TestStopTracksRunningBackgroundTasks(t *testing.T) {
	for _, c := range []struct {
		name string
		stop string
		want []string
	}{
		{"no tasks listed", `{"hook_event_name":"Stop","background_tasks":[]}`, nil},
		{"none running", `{"hook_event_name":"Stop","background_tasks":[{"id":"a1","status":"completed"}]}`, nil},
		{"shell running", `{"hook_event_name":"Stop","background_tasks":[{"id":"b1","type":"shell","status":"running"},{"id":"a1","status":"completed"}]}`, []string{"b1"}},
		{"agent still running", `{"hook_event_name":"Stop","background_tasks":[{"id":"a1","status":"running"}]}`, []string{"a1"}},
		{"field absent", `{"hook_event_name":"Stop"}`, []string{"toolu_1"}},
	} {
		s := &store.Session{Background: []string{"toolu_1"}}
		consumeLines(t, s, c.stop)
		if !slices.Equal(s.Background, c.want) {
			t.Errorf("%s: background %v, want %v", c.name, s.Background, c.want)
		}
	}
}

func TestSubagentEventsKeepThePlanReview(t *testing.T) {
	task := &store.Task{ID: "t1"}
	e := &Engine{state: &store.State{Tasks: []*store.Task{task}}, board: &config.Board{}}
	s := &store.Session{Agent: harness.Codex, Activity: store.ActivityPermission, PlanReview: true, Background: []string{"a1"}}
	for _, line := range []string{
		`{"hook_event_name":"PreToolUse","agent_id":"a1"}`,
		`{"hook_event_name":"PermissionRequest","agent_id":"a1"}`,
		`{"hook_event_name":"PostToolUse","agent_id":"a1"}`,
		`{"hook_event_name":"SubagentStop","agent_id":"a1"}`,
	} {
		s.EventsOffset = 0
		consume(t, e, task, s, line)
		if s.Activity != store.ActivityPermission || !s.PlanReview {
			t.Errorf("after %s: activity %q, plan review %v", line, s.Activity, s.PlanReview)
		}
	}
	if s.HasBackground() {
		t.Errorf("background %v, want none", s.Background)
	}
}

func TestSubagentHooksTrackBackgroundTasks(t *testing.T) {
	const parent = "/rollouts/parent.jsonl"
	s := &store.Session{Agent: harness.Codex, Activity: store.ActivityThinking, TranscriptPath: parent}
	consumeLines(t, s,
		`{"hook_event_name":"SubagentStart","agent_id":"a1","transcript_path":"/rollouts/a1.jsonl"}`,
		`{"hook_event_name":"SubagentStart","agent_id":"a2","transcript_path":"/rollouts/a2.jsonl"}`,
		`{"hook_event_name":"SubagentStart","agent_id":"a1","transcript_path":"/rollouts/a1.jsonl"}`,
		`{"hook_event_name":"Stop","transcript_path":"/rollouts/parent.jsonl","last_assistant_message":"spawned"}`,
		`{"hook_event_name":"PreToolUse","agent_id":"a1","tool_name":"Bash","transcript_path":"/rollouts/a1.jsonl"}`,
		`{"hook_event_name":"PostToolUse","agent_id":"a1","tool_name":"Bash","transcript_path":"/rollouts/a1.jsonl"}`,
		`{"hook_event_name":"SubagentStop","agent_id":"a1","transcript_path":"/rollouts/parent.jsonl","stop_hook_active":true,"last_assistant_message":"child done"}`,
	)
	if !slices.Equal(s.Background, []string{"a2"}) {
		t.Errorf("background = %v, want [a2]", s.Background)
	}
	if s.Activity != store.ActivityIdle || s.LastReply != "spawned" || s.HookStops != 0 || s.TranscriptPath != parent {
		t.Errorf("the subagent changed its idle parent: %+v", s)
	}
}

func TestAnIdleAgentWaitsOnlyWhileItsSubagentAsks(t *testing.T) {
	const ask = `{"hook_event_name":"PermissionRequest","agent_id":"a1","tool_name":"Bash"}`
	for name, tc := range map[string]struct {
		lines []string
		want  store.Activity
	}{
		"asking":                       {[]string{ask}, store.ActivityPermission},
		"another subagent works":       {[]string{ask, `{"hook_event_name":"PostToolUse","agent_id":"a2","tool_name":"Bash"}`}, store.ActivityPermission},
		"the asking subagent moves on": {[]string{ask, `{"hook_event_name":"PostToolUse","agent_id":"a1","tool_name":"Bash"}`}, store.ActivityIdle},
		"the asking subagent stops":    {[]string{ask, `{"hook_event_name":"SubagentStop","agent_id":"a1"}`}, store.ActivityIdle},
		"you prompt the agent":         {[]string{ask, `{"hook_event_name":"UserPromptSubmit","prompt":"go"}`}, store.ActivityThinking},
	} {
		t.Run(name, func(t *testing.T) {
			e := &Engine{board: &config.Board{}}
			task := &store.Task{ID: "t1"}
			e.state = &store.State{Tasks: []*store.Task{task}}
			s := &store.Session{Agent: harness.Codex, Activity: store.ActivityIdle, Background: []string{"a1", "a2"}}
			consume(t, e, task, s, tc.lines...)
			if s.Activity != tc.want {
				t.Errorf("activity = %q, want %q", s.Activity, tc.want)
			}
		})
	}
}

func TestClearForgetsBackgroundTasks(t *testing.T) {
	s := &store.Session{Agent: harness.Codex, Activity: store.ActivityIdle, AgentSessionID: "old", Background: []string{"a1"}}
	consumeLines(t, s, `{"hook_event_name":"SessionStart","source":"clear","session_id":"new"}`)
	if s.Background != nil {
		t.Errorf("background = %v after /clear", s.Background)
	}
}

func TestASubagentKeepsABusyParentBusy(t *testing.T) {
	s := &store.Session{Agent: harness.Codex, Activity: store.ActivityPermission}
	consumeLines(t, s, `{"hook_event_name":"PreToolUse","agent_id":"a1","tool_name":"Bash"}`)
	if s.Activity != store.ActivityThinking {
		t.Errorf("activity = %q, want thinking after the subagent's approved call", s.Activity)
	}
}

func TestRespawnWaitsForBackgroundAgents(t *testing.T) {
	s := &store.Session{Status: store.StatusRunning, RespawnPending: true, Background: []string{"toolu_1"}}
	task := &store.Task{ID: "t1", Sessions: map[string]*store.Session{store.MainSession: s}}
	e := &Engine{state: &store.State{Tasks: []*store.Task{task}}, board: &config.Board{}}
	e.respawnPending("t1", store.MainSession)
	if !s.RespawnPending {
		t.Error("respawn ran while a background agent was still running")
	}
}

func TestWaitsForBackgroundExceptWhenEnteringPlan(t *testing.T) {
	for _, c := range []struct {
		name       string
		background []string
		current    string
		mode       string
		want       bool
	}{
		{"model change in plan mode", []string{"toolu_1"}, "plan", "plan", true},
		{"other mode", []string{"toolu_1"}, "plan", "acceptEdits", true},
		{"entering plan", []string{"toolu_1"}, "acceptEdits", "plan", false},
		{"nothing running", nil, "plan", "plan", false},
	} {
		s := &store.Session{Background: c.background, PermissionMode: c.current}
		if got := waitsForBackground(s, c.mode); got != c.want {
			t.Errorf("%s: waits %v, want %v", c.name, got, c.want)
		}
	}
}

func TestEventsFollowTheMovedTranscript(t *testing.T) {
	s := &store.Session{TranscriptPath: "/old/a.jsonl"}
	consumeLines(t, s, `{"hook_event_name":"PostToolUse","tool_name":"Bash","transcript_path":"/new/a.jsonl"}`)
	if s.TranscriptPath != "/new/a.jsonl" {
		t.Errorf("transcript %q, want /new/a.jsonl", s.TranscriptPath)
	}
}

func TestConsumeEventsTracksTheAgentsActivity(t *testing.T) {
	for name, tc := range map[string]struct {
		session  *store.Session
		title    string
		line     string
		activity store.Activity
		check    func(t *testing.T, task *store.Task, s *store.Session)
	}{
		"startup ends starting": {
			session: &store.Session{Activity: store.ActivityStarting}, line: `{"hook_event_name":"SessionStart","source":"startup"}`,
			activity: store.ActivityIdle,
		},
		"clear starts a new conversation": {
			session: &store.Session{Activity: store.ActivityThinking, TurnInVisit: true, TurnEndRow: "Row", AsksYou: true}, line: `{"hook_event_name":"SessionStart","source":"clear"}`,
			activity: store.ActivityIdle,
			check: func(t *testing.T, _ *store.Task, s *store.Session) {
				if s.TurnInVisit || s.TurnEndRow != "" || s.AsksYou || s.ReplyTurn != 1 {
					t.Errorf("clear kept the old turn: %+v", s)
				}
			},
		},
		"resume under a new id": {
			session: &store.Session{Activity: store.ActivityIdle, AgentSessionID: "old", PRScan: 5, Background: []string{"b1"}},
			line:    `{"hook_event_name":"SessionStart","source":"resume","session_id":"new"}`, activity: store.ActivityIdle,
			check: func(t *testing.T, _ *store.Task, s *store.Session) {
				if s.AgentSessionID != "new" || s.PRScan != 0 || s.Background != nil {
					t.Errorf("session after resume = %+v", s)
				}
			},
		},
		"a blank startup in a started pane is ignored": {
			session: &store.Session{Activity: store.ActivityThinking, Started: true, AgentSessionID: "old"},
			line:    `{"hook_event_name":"SessionStart","source":"startup","session_id":"other"}`, activity: store.ActivityThinking,
			check: func(t *testing.T, _ *store.Task, s *store.Session) {
				if s.AgentSessionID != "old" {
					t.Errorf("followed the blank conversation: %q", s.AgentSessionID)
				}
			},
		},
		"a prompt starts a turn and names the card": {
			session: &store.Session{Activity: store.ActivityIdle}, line: `{"hook_event_name":"UserPromptSubmit","prompt":"Fix the typo\nin the readme"}`,
			activity: store.ActivityThinking,
			check: func(t *testing.T, task *store.Task, s *store.Session) {
				if !s.Started || !s.TurnInVisit || task.Title != "Fix the typo" || task.Prompt != "Fix the typo\nin the readme" {
					t.Errorf("after the prompt: session %+v, title %q, prompt %q", s, task.Title, task.Prompt)
				}
			},
		},
		"a slash command does not name the card": {
			session: &store.Session{Activity: store.ActivityIdle}, line: `{"hook_event_name":"UserPromptSubmit","prompt":"/review"}`,
			activity: store.ActivityThinking,
			check: func(t *testing.T, task *store.Task, _ *store.Session) {
				if task.Title != "" {
					t.Errorf("title = %q", task.Title)
				}
			},
		},
		"a titled card keeps its title": {
			session: &store.Session{Activity: store.ActivityIdle}, title: "Mine", line: `{"hook_event_name":"UserPromptSubmit","prompt":"something else"}`,
			activity: store.ActivityThinking,
			check: func(t *testing.T, task *store.Task, _ *store.Session) {
				if task.Title != "Mine" {
					t.Errorf("title = %q", task.Title)
				}
			},
		},
		"a tool call": {
			session: &store.Session{Activity: store.ActivityIdle}, line: `{"hook_event_name":"PreToolUse","tool_name":"Bash"}`, activity: store.ActivityThinking,
		},
		"a background agent launches": {
			session: &store.Session{Activity: store.ActivityIdle}, activity: store.ActivityThinking,
			line: `{"hook_event_name":"PostToolUse","tool_name":"Agent","tool_use_id":"toolu_9","tool_response":{"status":"async_launched"}}`,
			check: func(t *testing.T, _ *store.Task, s *store.Session) {
				if !slices.Equal(s.Background, []string{"toolu_9"}) {
					t.Errorf("background = %v", s.Background)
				}
			},
		},
		"the plan is approved": {
			session: &store.Session{Activity: store.ActivityIdle}, line: `{"hook_event_name":"PostToolUse","tool_name":"ExitPlanMode"}`,
			activity: store.ActivityThinking,
		},
		"a permission request": {
			session: &store.Session{Activity: store.ActivityThinking}, line: `{"hook_event_name":"PermissionRequest","tool_name":"Bash"}`, activity: store.ActivityPermission,
		},
		"a plan ready for review": {
			session: &store.Session{Activity: store.ActivityThinking}, line: `{"hook_event_name":"PermissionRequest","tool_name":"ExitPlanMode"}`, activity: store.ActivityPermission,
		},
		"Codex hands an approved plan to a fresh conversation": {
			session: &store.Session{Agent: "codex", Activity: store.ActivityPermission, PlanReview: true}, line: `{"hook_event_name":"SessionStart","source":"clear","session_id":"cx-2"}`,
			activity: store.ActivityPermission,
		},
		"Claude clears its context at a permission prompt": {
			session: &store.Session{Activity: store.ActivityPermission}, line: `{"hook_event_name":"SessionStart","source":"clear","session_id":"c-2"}`,
			activity: store.ActivityIdle,
		},
		"a permission notification": {
			session: &store.Session{Activity: store.ActivityThinking}, line: `{"hook_event_name":"Notification","notification_type":"permission_prompt"}`, activity: store.ActivityPermission,
		},
		"a permission notification after the turn ended": {
			session: &store.Session{Activity: store.ActivityIdle}, line: `{"hook_event_name":"Notification","notification_type":"permission_prompt","message":"Auto-mode setup proposal is ready for review"}`, activity: store.ActivityIdle,
		},
		"a tool fails after its permission request": {
			session: &store.Session{Activity: store.ActivityPermission}, line: `{"hook_event_name":"PostToolUseFailure","tool_name":"Bash"}`, activity: store.ActivityThinking,
		},
		"another notification": {
			session: &store.Session{Activity: store.ActivityThinking}, line: `{"hook_event_name":"Notification","notification_type":"idle_prompt"}`, activity: store.ActivityThinking,
		},
		"the turn ends": {
			session: &store.Session{Activity: store.ActivityThinking, Summary: "old", AsksYou: true}, line: `{"hook_event_name":"Stop","last_assistant_message":"All done."}`,
			activity: store.ActivityIdle,
			check: func(t *testing.T, _ *store.Task, s *store.Session) {
				if !s.Started || s.LastReply != "All done." || s.Summary != "" || s.AsksYou {
					t.Errorf("after the stop: %+v", s)
				}
			},
		},
		"your answer clears waiting for you": {
			session: &store.Session{Activity: store.ActivityIdle, AsksYou: true}, line: `{"hook_event_name":"UserPromptSubmit","prompt":"go"}`,
			activity: store.ActivityThinking,
			check: func(t *testing.T, _ *store.Task, s *store.Session) {
				if s.AsksYou {
					t.Error("still waiting for you after your answer")
				}
			},
		},
		"the turn of a visit ends": {
			session: &store.Session{Activity: store.ActivityThinking, TurnInVisit: true}, line: `{"hook_event_name":"Stop"}`,
			activity: store.ActivityIdle,
			check: func(t *testing.T, _ *store.Task, s *store.Session) {
				if s.TurnInVisit {
					t.Error("the turn still counts as in the visit")
				}
			},
		},
		"a failed turn goes idle and holds the queue": {
			session: &store.Session{Activity: store.ActivityThinking, TurnInVisit: true, TurnEndRow: "Row", AsksYou: true, Pending: []store.Pending{{Text: "next"}}},
			line:    `{"hook_event_name":"StopFailure","error":"rate_limit"}`, activity: store.ActivityIdle,
			check: func(t *testing.T, task *store.Task, s *store.Session) {
				if !s.Started || s.TurnInVisit || s.TurnEndRow != "" || s.AsksYou || s.ReplyTurn != 1 || len(s.Pending) != 1 || !hasLog(task, "Turn failed: rate_limit; 1 queued message(s) held") {
					t.Errorf("after the failure: %+v, log %v", s, task.Log)
				}
			},
		},
		"the permission mode follows the agent": {
			session: &store.Session{Activity: store.ActivityThinking, PermissionMode: "plan"}, line: `{"hook_event_name":"PreToolUse","permission_mode":"acceptEdits"}`,
			activity: store.ActivityThinking,
			check: func(t *testing.T, _ *store.Task, s *store.Session) {
				if s.PermissionMode != "acceptEdits" {
					t.Errorf("permission mode = %q", s.PermissionMode)
				}
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := &Engine{board: &config.Board{AutoName: true}}
			task := &store.Task{ID: "t1", Title: tc.title}
			e.state = &store.State{Tasks: []*store.Task{task}}
			before := time.Now()
			consume(t, e, task, tc.session, tc.line)
			if tc.session.Activity != tc.activity {
				t.Errorf("activity = %q, want %q", tc.session.Activity, tc.activity)
			}
			if tc.session.UpdatedAt.Before(before) || tc.session.EventsOffset == 0 {
				t.Errorf("the session was not marked as updated: %+v", tc.session)
			}
			if tc.check != nil {
				tc.check(t, task, tc.session)
			}
		})
	}
}

func TestBackgroundScansDropFinishedTasks(t *testing.T) {
	dir := t.TempDir()
	transcript := filepath.Join(dir, "sid.jsonl")
	os.WriteFile(transcript, []byte(`{"type":"user","message":"<task-notification><task-id>b1</task-id></task-notification>"}`+"\n"), 0o644)
	running := func() *store.Session {
		return &store.Session{Status: store.StatusRunning, AgentSessionID: "sid", TranscriptPath: filepath.Join(dir, "other.jsonl"), Background: []string{"b1", "b2"}}
	}
	s := running()
	skipped := []*store.Session{
		{Status: store.StatusSuspended, AgentSessionID: "sid", TranscriptPath: transcript, Background: []string{"b1"}},
		{Status: store.StatusRunning, AgentSessionID: "sid", TranscriptPath: transcript},
		{Status: store.StatusRunning, Background: []string{"b1"}},
	}
	card := &store.Task{ID: "a", Sessions: map[string]*store.Session{store.MainSession: s}}
	others := &store.Task{ID: "b", Sessions: map[string]*store.Session{"1": skipped[0], "2": skipped[1], "3": skipped[2]}}
	e := bareEngine(t)
	e.state.Tasks = []*store.Task{card, others}

	scans := e.backgroundScans()
	if len(scans) != 1 {
		t.Fatalf("%d scans, want one for the running session with background tasks", len(scans))
	}
	if again := e.backgroundScans(); len(again) != 0 {
		t.Errorf("a session already being scanned got %d more scans", len(again))
	}
	scans[0]()
	if !slices.Equal(s.Background, []string{"b2"}) || s.BackgroundScanPath != transcript || s.BackgroundScan == 0 {
		t.Errorf("after the scan: background %v, scanned %q to %d", s.Background, s.BackgroundScanPath, s.BackgroundScan)
	}
	if again := e.backgroundScans(); len(again) != 1 {
		t.Errorf("the finished scan was not released: %d scans", len(again))
	}
}

func TestBackgroundScansReadCodexRollouts(t *testing.T) {
	rollout := filepath.Join(t.TempDir(), "rollout.jsonl")
	os.WriteFile(rollout, []byte(`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"SubAgentActivity","kind":"interrupted","agent_thread_id":"a1"}}}`+"\n"), 0o644)
	s := &store.Session{Agent: harness.Codex, Status: store.StatusRunning, AgentSessionID: "sid", TranscriptPath: rollout, Background: []string{"a1", "a2"}}
	e := bareEngine(t)
	e.state.Tasks = []*store.Task{{ID: "a", Sessions: map[string]*store.Session{store.MainSession: s}}}

	scans := e.backgroundScans()
	if len(scans) != 1 {
		t.Fatalf("%d scans, want 1", len(scans))
	}
	scans[0]()
	if !slices.Equal(s.Background, []string{"a2"}) {
		t.Errorf("background = %v, want the interrupted subagent dropped", s.Background)
	}
}

func TestTickMarksAnAgentWhoseTmuxSessionIsGoneAsExited(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	for name, tc := range map[string]struct {
		quietFor     time.Duration
		launching    bool
		want         store.SessionStatus
		wantActivity store.Activity
	}{
		"gone for a while":     {time.Minute, false, store.StatusExited, store.ActivityIdle},
		"just updated":         {0, false, store.StatusRunning, store.ActivityThinking},
		"still being launched": {time.Minute, true, store.StatusRunning, store.ActivityThinking},
	} {
		t.Run(name, func(t *testing.T) {
			e := bareEngine(t)
			card := &store.Task{ID: "t1", Number: 51, Title: "Vanishing agent " + name, ColumnID: e.board.FirstColumn().ID, Sessions: map[string]*store.Session{
				store.MainSession: {Key: store.MainSession, Status: store.StatusRunning, Activity: store.ActivityThinking, Started: true,
					Tmux: "repo-51-gone", UpdatedAt: time.Now().Add(-tc.quietFor)},
			}}
			e.state.Tasks = []*store.Task{card}
			if tc.launching {
				e.launching.Store("repo-51-gone", true)
			}

			e.Tick()
			e.work.Wait()

			s := card.Sessions[store.MainSession]
			if s.Status != tc.want {
				t.Fatalf("status = %s, want %s", s.Status, tc.want)
			}
			exited := tc.want == store.StatusExited
			if hasLog(card, "Agent exited") != exited || s.Activity != tc.wantActivity {
				t.Errorf("activity %s, log %v", s.Activity, card.Log)
			}
			if got := desktopNotified("#51 " + card.Title + ":"); exited != (len(got) == 1 && strings.HasSuffix(got[0], "agent exited")) {
				t.Errorf("notifications = %q", got)
			}
		})
	}
}

// crashedAgent starts an agent session that prints a line and is then killed,
// and waits until tmux has kept its dead pane.
func crashedAgent(t *testing.T, e *Engine, name string) {
	t.Helper()
	if err := tmux.NewAgentSession(name, e.Root, []string{"sh", "-c", "echo worker crashed; sleep 0.3; kill -9 $$"}, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tmux.Kill(name) })
	for range 100 {
		if _, dead := tmux.Panes(); dead[name] {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s never died", name)
}

func TestTickSaysHowACrashedAgentDied(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	for name, tc := range map[string]struct {
		quietFor  time.Duration
		launching bool
		reaped    bool
	}{
		"quiet for a while":    {time.Minute, false, true},
		"just updated":         {0, false, false},
		"still being launched": {time.Minute, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			e := bareEngine(t)
			tmuxName := "repo-52-crashed"
			crashedAgent(t, e, tmuxName)
			card := &store.Task{ID: "t1", Number: 52, Title: "Crashing agent " + name, ColumnID: e.board.FirstColumn().ID, Sessions: map[string]*store.Session{
				store.MainSession: {Key: store.MainSession, Status: store.StatusRunning, Started: true, Tmux: tmuxName, UpdatedAt: time.Now().Add(-tc.quietFor)},
			}}
			e.state.Tasks = []*store.Task{card}
			if tc.launching {
				e.launching.Store(tmuxName, true)
			}

			e.Tick()
			e.work.Wait()

			s := card.Sessions[store.MainSession]
			if exited := s.Status == store.StatusExited; exited != tc.reaped {
				t.Errorf("status = %s", s.Status)
			}
			if _, kept := tmux.Died(tmuxName); kept == tc.reaped {
				t.Errorf("dead session kept = %v", kept)
			}
			if !tc.reaped {
				if len(card.Log) != 0 {
					t.Errorf("log = %v", card.Log)
				}
				return
			}
			if !hasLog(card, "Agent exited: killed by SIGKILL, last output: worker crashed") {
				t.Errorf("log = %v", card.Log)
			}
			if got := desktopNotified("#52 " + card.Title + ":"); len(got) != 1 || !strings.Contains(got[0], "agent exited: killed by SIGKILL") {
				t.Errorf("notifications = %q", got)
			}
		})
	}
}

func TestTickRemovesDeadSessionsOfCardsThatAreNotRunning(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	e := bareEngine(t)
	crashedAgent(t, e, "repo-53-orphan")
	card := &store.Task{ID: "t1", Number: 53, ColumnID: e.board.FirstColumn().ID, Sessions: map[string]*store.Session{
		store.MainSession: {Key: store.MainSession, Status: store.StatusExited, Tmux: "repo-53-orphan"},
	}}
	e.state.Tasks = []*store.Task{card}

	e.Tick()
	e.work.Wait()

	if _, kept := tmux.Died("repo-53-orphan"); kept {
		t.Error("the dead session was kept")
	}
	if len(card.Log) != 0 {
		t.Errorf("log = %v", card.Log)
	}
}

func TestReconcileSaysHowACrashedAgentDiedAndRemovesItsSession(t *testing.T) {
	e := bareEngine(t)
	crashedAgent(t, e, "repo-54-crashed")
	crashed := &store.Session{Status: store.StatusRunning, Tmux: "repo-54-crashed"}
	live := "repo-55-live"
	if err := tmux.NewAgentSession(live, e.Root, []string{"cat"}, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tmux.Kill(live) })
	running := &store.Session{Status: store.StatusRunning, Tmux: live}
	card := &store.Task{ID: "a", Sessions: map[string]*store.Session{store.MainSession: crashed}}
	other := &store.Task{ID: "b", Sessions: map[string]*store.Session{store.MainSession: running}}
	e.state.Tasks = []*store.Task{card, other}

	e.reconcile()

	if crashed.Status != store.StatusExited || running.Status != store.StatusRunning {
		t.Errorf("crashed %s, running %s", crashed.Status, running.Status)
	}
	if !hasLog(card, "Agent exited: killed by SIGKILL, last output: worker crashed") || len(other.Log) != 0 {
		t.Errorf("logs = %v, %v", card.Log, other.Log)
	}
	if _, kept := tmux.Died("repo-54-crashed"); kept || !tmux.Has(live) {
		t.Errorf("dead session kept = %v, live session running = %v", kept, tmux.Has(live))
	}
}

func TestReconcileMarksVanishedAgentsExitedSoTheyCanResume(t *testing.T) {
	e := bareEngine(t)
	running := &store.Session{Status: store.StatusRunning, Activity: store.ActivityThinking, Tmux: "repo-1-gone"}
	suspended := &store.Session{Status: store.StatusSuspended, Tmux: "repo-2-gone"}
	e.state.Tasks = []*store.Task{
		{ID: "a", Sessions: map[string]*store.Session{store.MainSession: running}},
		{ID: "b", Sessions: map[string]*store.Session{store.MainSession: suspended}},
	}
	e.reconcile()
	if running.Status != store.StatusExited || running.Activity != store.ActivityIdle || suspended.Status != store.StatusSuspended {
		t.Errorf("running %s/%s, suspended %s", running.Status, running.Activity, suspended.Status)
	}
}

func TestReconcileListsLostAgentsOnceAndWhichWereMidTurn(t *testing.T) {
	e := bareEngine(t)
	working := &store.Session{Status: store.StatusRunning, Activity: store.ActivityThinking, Started: true, Tmux: "repo-1-gone"}
	idle := &store.Session{Status: store.StatusRunning, Activity: store.ActivityIdle, Started: true, Tmux: "repo-2-gone"}
	exited := &store.Session{Status: store.StatusExited, Tmux: "repo-3-gone"}
	asking := &store.Session{Status: store.StatusRunning, Activity: store.ActivityPermission, Started: true, Tmux: "repo-4-gone"}
	unstarted := &store.Session{Status: store.StatusRunning, Activity: store.ActivityThinking, Tmux: "repo-5-gone"}
	owner := &store.Task{ID: "a", ActiveCard: "a2", Sessions: map[string]*store.Session{store.MainSession: working}}
	e.state.Tasks = []*store.Task{
		owner,
		{ID: "a2", GroupID: "a"},
		{ID: "b", Sessions: map[string]*store.Session{store.MainSession: idle}},
		{ID: "c", Sessions: map[string]*store.Session{store.MainSession: exited}},
		{ID: "d", Sessions: map[string]*store.Session{store.MainSession: asking}},
		{ID: "e", Sessions: map[string]*store.Session{store.MainSession: unstarted}},
	}
	e.reconcile()

	want := []LostAgent{{ID: "a2", MidTurn: true}, {ID: "b"}, {ID: "d", MidTurn: true}, {ID: "e"}}
	if got := e.Lost(); !slices.Equal(got, want) {
		t.Errorf("Lost() = %v, want %v", got, want)
	}
	if got := e.Lost(); len(got) != 0 {
		t.Errorf("second Lost() = %v, want none", got)
	}
}

func TestBlankPaneAfterABackgroundForkHandsTheConversationToPollExternal(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	e := bareEngine(t)
	task := &store.Task{ID: "t1", Number: 1}
	e.state.Tasks = []*store.Task{task}
	s := &store.Session{Status: store.StatusRunning, Activity: store.ActivityIdle, Started: true, Forked: true, AgentSessionID: "bg-conversation",
		Tmux: "repo-1-gone", Pending: []store.Pending{{Text: "queued"}}, Background: []string{"toolu_1"}}

	consume(t, e, task, s, `{"hook_event_name":"SessionStart","source":"startup","session_id":"blank"}`)

	if s.Status != store.StatusExternal || !s.Imported || s.Forked || s.Pending != nil || s.Background != nil || s.AgentSessionID != "bg-conversation" {
		t.Errorf("session after the fork moved to the background: %+v", s)
	}
	if !hasLog(task, "Conversation moved to background session") {
		t.Errorf("log = %v", task.Log)
	}
}

func TestClaimTurn(t *testing.T) {
	const move = `{"name":"Go","type":"move_to_column","targetColumn":"Review"}`
	for name, tc := range map[string]struct {
		status     store.SessionStatus
		activity   store.Activity
		noSession  bool
		wantColumn string
		wantTurn   bool
	}{
		"a turn in progress joins the visit":          {store.StatusRunning, store.ActivityThinking, false, "exec", true},
		"a turn that already ended runs its turn end": {store.StatusRunning, store.ActivityIdle, false, "review", false},
		"a suspended agent is left alone":             {store.StatusSuspended, store.ActivityThinking, false, "exec", false},
		"no session":                                  {noSession: true, wantColumn: "exec"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
			e, card := turnEndEngine(t, move)
			s := card.Sessions[store.MainSession]
			s.Status, s.Activity = tc.status, tc.activity
			if tc.noSession {
				card.Sessions = nil
			}

			e.claimTurn(card, card.ID)
			e.work.Wait()

			if card.ColumnID != tc.wantColumn || s.TurnInVisit != tc.wantTurn {
				t.Errorf("column %q, turn in visit %v; want %q, %v", card.ColumnID, s.TurnInVisit, tc.wantColumn, tc.wantTurn)
			}
		})
	}
}

func TestQueuedSessionWhoseWorktreeFailsExitsAndTellsYou(t *testing.T) {
	e := bareEngine(t)
	e.isRepo = true
	card := &store.Task{ID: "t1", Number: 3, Title: "Queued", ColumnID: "exec", Sessions: map[string]*store.Session{
		store.MainSession: {Key: store.MainSession, Status: store.StatusRunning, Activity: store.ActivityStarting, Tmux: "repo-3-gone"},
	}}
	e.state.Tasks = []*store.Task{card}
	e.board = &config.Board{Columns: []config.Column{{ID: "exec", Name: "Executing", AutoSpawn: true}}}

	e.launchQueued(card, store.MainSession)

	if s := card.Sessions[store.MainSession]; s.Status != store.StatusExited || s.Activity != store.ActivityIdle || !hasLog(card, "Worktree failed") {
		t.Errorf("session %+v, log %v", s, card.Log)
	}
	if got := notice(e); !strings.HasPrefix(got, "#3: ") {
		t.Errorf("notice = %q", got)
	}
}

func TestQueuedSessionLaunchesOnTheCardsModel(t *testing.T) {
	e := bareEngine(t)
	e.isRepo = true
	card := &store.Task{ID: "t1", Number: 3, ColumnID: "exec", Model: "haiku", Sessions: map[string]*store.Session{
		store.MainSession: {Key: store.MainSession, Status: store.StatusRunning, Activity: store.ActivityStarting, Tmux: "repo-3-gone"},
	}}
	e.state.Tasks = []*store.Task{card}
	e.board = &config.Board{Columns: []config.Column{{ID: "exec", Name: "Executing", AutoSpawn: true, ModelOverride: "sonnet"}}}

	e.launchQueued(card, store.MainSession)

	if m := card.Sessions[store.MainSession].Model; m != "haiku" {
		t.Errorf("queued launch on %q, want haiku", m)
	}
}

func TestReviewPromptNominatesTheCardsOwnPR(t *testing.T) {
	e := bareEngine(t)
	task := &store.Task{ID: "t1", Number: 1, Title: "Review it", ColumnID: e.board.FirstColumn().ID}
	e.state.Tasks = []*store.Task{task}

	consume(t, e, task, &store.Session{Activity: store.ActivityIdle},
		`{"hook_event_name":"UserPromptSubmit","prompt":"/code-review https://github.com/o/r/pull/7"}`)

	if task.PR == nil || task.PR.Number != 7 || !task.PR.Review || !hasLog(task, "Reviewing PR #7") {
		t.Errorf("PR = %+v, log %v", task.PR, task.Log)
	}
}

func TestPRCreatedByTheAgentIsTrackedWhenTheToolFinishes(t *testing.T) {
	e := bareEngine(t)
	task := &store.Task{ID: "t1", Number: 1, Title: "Ship it", ColumnID: "exec"}
	e.state.Tasks = []*store.Task{task}

	consume(t, e, task, &store.Session{Activity: store.ActivityThinking},
		`{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"gh pr create --fill"},"tool_response":{"stdout":"https://github.com/o/r/pull/12\n"}}`)

	if task.PR == nil || task.PR.Number != 12 || task.PR.Review {
		t.Errorf("PR = %+v, log %v", task.PR, task.Log)
	}
}

func TestStopPendingGuards(t *testing.T) {
	for _, c := range []struct {
		name   string
		col    config.Column
		status store.SessionStatus
		key    string
		want   bool
	}{
		{"column without an agent", config.Column{ID: "c"}, store.StatusRunning, store.MainSession, true},
		{"agent column", config.Column{ID: "c", AutoSpawn: true}, store.StatusRunning, store.MainSession, false},
		{"keepAgent column", config.Column{ID: "c", KeepAgent: true}, store.StatusRunning, store.MainSession, false},
		{"already suspended", config.Column{ID: "c"}, store.StatusSuspended, store.MainSession, false},
		{"other session", config.Column{ID: "c"}, store.StatusRunning, "other", false},
	} {
		s := &store.Session{Status: c.status, StopPending: true}
		task := &store.Task{ID: "t1", ColumnID: "c", Sessions: map[string]*store.Session{c.key: s}}
		e := &Engine{Root: t.TempDir(), state: &store.State{Tasks: []*store.Task{task}}, board: &config.Board{Columns: []config.Column{c.col}}}
		if got := e.stopPending("t1", c.key); got != c.want {
			t.Errorf("%s: stopped=%v, want %v", c.name, got, c.want)
		}
		if s.StopPending {
			t.Errorf("%s: the flag should be consumed", c.name)
		}
		if stopped := s.Status == store.StatusSuspended; c.want && !stopped {
			t.Errorf("%s: the session should be suspended, status %s", c.name, s.Status)
		}
	}
}

func TestStopPendingWaitsForBackgroundTasks(t *testing.T) {
	s := &store.Session{Status: store.StatusRunning, StopPending: true, Background: []string{"bg1"}}
	task := &store.Task{ID: "t1", ColumnID: "c", Sessions: map[string]*store.Session{store.MainSession: s}}
	e := &Engine{Root: t.TempDir(), state: &store.State{Tasks: []*store.Task{task}}, board: &config.Board{Columns: []config.Column{{ID: "c"}}}}
	if e.stopPending("t1", store.MainSession) || !s.StopPending || s.Status != store.StatusRunning {
		t.Fatalf("stopped with a background task running: stopPending=%v status=%s", s.StopPending, s.Status)
	}
	s.Background = nil
	if !e.stopPending("t1", store.MainSession) || s.Status != store.StatusSuspended {
		t.Errorf("not stopped once the background task finished: status=%s", s.Status)
	}
}

func TestScheduleToolsFillTheSessionsSchedules(t *testing.T) {
	s := &store.Session{}
	consumeLines(t, s,
		`{"hook_event_name":"PostToolUse","tool_name":"ScheduleWakeup","tool_use_id":"tu1","tool_input":{"delaySeconds":600,"prompt":"check"},"tool_response":{"scheduledFor":4102444800000}}`,
		`{"hook_event_name":"PostToolUse","tool_name":"CronCreate","tool_input":{"cron":"*/3 * * * *","prompt":"poll"},"tool_response":{"id":"c1","recurring":true,"nextFireAt":4102444900000}}`,
	)
	if len(s.Schedules) != 2 || !s.Polling() {
		t.Fatalf("schedules = %+v", s.Schedules)
	}
	s.EventsOffset = 0
	consumeLines(t, s, `{"hook_event_name":"PostToolUse","tool_name":"CronDelete","tool_input":{"id":"c1"},"tool_response":{"id":"c1"}}`)
	if len(s.Schedules) != 1 || s.Schedules[0].ID != "tu1" {
		t.Errorf("schedules after the delete = %+v", s.Schedules)
	}
}

func TestExpireSchedulesClearsStoppedAgents(t *testing.T) {
	e := bareEngine(t)
	now := time.Now()
	sessions := map[string]*store.Session{}
	for _, status := range []store.SessionStatus{store.StatusRunning, store.StatusSuspended, store.StatusExited, store.StatusQueued, store.StatusExternal} {
		s := &store.Session{Status: status}
		s.ApplySchedule(claude.ScheduleCall{Wakeup: true, ID: "w", Prompt: "p", NextAt: now.Add(time.Hour)})
		sessions[string(status)] = s
	}
	e.state.Tasks = []*store.Task{{ID: "t1", Sessions: sessions}}
	e.expireSchedules(now)
	for status, s := range sessions {
		if want := status == string(store.StatusRunning); s.Polling() != want {
			t.Errorf("%s agent polls %v, want %v", status, s.Polling(), want)
		}
	}
}

func TestAScheduledPromptRunsItsSchedule(t *testing.T) {
	s := &store.Session{}
	e, task := bareEngine(t), &store.Task{ID: "t1", Title: "loop"}
	feed := func(lines ...string) {
		s.EventsOffset = 0
		consume(t, e, task, s, lines...)
	}
	soon := time.Now().Add(time.Second).UnixMilli()
	call := func(id string) string {
		return fmt.Sprintf(`{"hook_event_name":"PostToolUse","tool_name":"ScheduleWakeup","tool_use_id":%q,"tool_input":{"delaySeconds":1,"prompt":"check the build"},"tool_response":{"scheduledFor":%d}}`, id, soon)
	}
	cron := fmt.Sprintf(`{"hook_event_name":"PostToolUse","tool_name":"CronCreate","tool_input":{"cron":"*/5 * * * *","prompt":"poll"},"tool_response":{"id":"c1","recurring":true,"nextFireAt":%d}}`, soon)
	feed(call("tu1"), cron)

	feed(`{"hook_event_name":"UserPromptSubmit","prompt":"something typed"}`)
	if len(s.Schedules) != 2 {
		t.Fatalf("an unrelated prompt ran a schedule: %+v", s.Schedules)
	}

	feed(`{"hook_event_name":"UserPromptSubmit","prompt":"check the build"}`, call("tu2"))
	if len(s.Schedules) != 2 {
		t.Fatalf("schedules = %+v, want the cron and one wakeup", s.Schedules)
	}
	for _, sc := range s.Schedules {
		if sc.ID == "tu1" {
			t.Error("the wakeup that ran is still scheduled")
		}
	}

	feed(`{"hook_event_name":"UserPromptSubmit","prompt":"poll"}`)
	for _, sc := range s.Schedules {
		if sc.ID == "c1" && (sc.Runs != 1 || !sc.NextAt.After(time.Now())) {
			t.Errorf("cron after its run = %+v, want 1 run and a later time", sc)
		}
	}
}

func pollingPair(e *Engine) (polling, plain *store.Session) {
	long := time.Now().Add(-time.Hour)
	polling = &store.Session{Status: store.StatusRunning, Activity: store.ActivityIdle, Started: true, UpdatedAt: long, Tmux: "polling"}
	polling.ApplySchedule(claude.ScheduleCall{Wakeup: true, ID: "w", Prompt: "p", NextAt: time.Now().Add(time.Hour)})
	plain = &store.Session{Status: store.StatusRunning, Activity: store.ActivityIdle, Started: true, UpdatedAt: long, Tmux: "plain"}
	e.state.Tasks = []*store.Task{
		{ID: "polling", Sessions: map[string]*store.Session{store.MainSession: polling}},
		{ID: "plain", Sessions: map[string]*store.Session{store.MainSession: plain}},
	}
	return polling, plain
}

func TestPollingAgentsAreNotSuspendedForIdleness(t *testing.T) {
	e := bareEngine(t)
	e.board.IdleTimeoutMinutes = 1
	pollingPair(e)
	if got := len(e.idleTimeouts()); got != 1 {
		t.Errorf("%d agents to suspend, want only the one that doesn't poll", got)
	}
}

func TestPollingAgentsAreNotEvictedForASlot(t *testing.T) {
	e := bareEngine(t)
	polling, _ := pollingPair(e)
	if victim := e.freeSlot(&store.Task{ID: "new"}); victim != "plain" || polling.Status != store.StatusRunning {
		t.Errorf("freeSlot suspended %q, want only the agent that doesn't poll", victim)
	}
}

func TestScheduleScansFindSchedulesHooksMissed(t *testing.T) {
	dir := t.TempDir()
	transcript := filepath.Join(dir, "sid.jsonl")
	next := time.Now().Add(time.Hour).UnixMilli()
	os.WriteFile(transcript, []byte(
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"u1","name":"CronCreate","input":{"cron":"*/3 * * * *","prompt":"poll"}}]}}`+"\n"+
			fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"u1","content":"ok"}]},"toolUseResult":{"id":"c1","recurring":true,"nextFireAt":%d}}`, next)+"\n"), 0o644)
	s := &store.Session{Status: store.StatusRunning, AgentSessionID: "sid", TranscriptPath: transcript}
	idle := &store.Session{Status: store.StatusSuspended, AgentSessionID: "sid", TranscriptPath: transcript}
	e := bareEngine(t)
	e.state.Tasks = []*store.Task{{ID: "a", Sessions: map[string]*store.Session{store.MainSession: s, "2": idle}}}

	scans := e.scheduleScans()
	if len(scans) != 1 {
		t.Fatalf("%d scans, want one for the running session", len(scans))
	}
	scans[0]()
	if !s.Polling() || s.Schedules[0].ID != "c1" || s.ScheduleScanPath != transcript || s.ScheduleScan == 0 {
		t.Fatalf("after the scan: %+v, scanned %q to %d", s.Schedules, s.ScheduleScanPath, s.ScheduleScan)
	}
	if idle.Polling() {
		t.Errorf("a session that isn't running got schedules: %+v", idle.Schedules)
	}

	s.Schedules[0].Runs = 4
	e.scheduleScans()[0]()
	if len(s.Schedules) != 1 || s.Schedules[0].Runs != 4 {
		t.Errorf("a second scan changed the schedules: %+v", s.Schedules)
	}
}

func TestScheduleScansSkipCodex(t *testing.T) {
	transcript, _ := writeOldCron(t, "rollout")
	s := &store.Session{Status: store.StatusRunning, Agent: "codex", AgentSessionID: "cx-1", TranscriptPath: transcript}
	e := bareEngine(t)
	e.state.Tasks = []*store.Task{{ID: "a", Sessions: map[string]*store.Session{store.MainSession: s}}}
	if scans := e.scheduleScans(); len(scans) != 0 {
		t.Errorf("%d scans of a Codex rollout, want none", len(scans))
	}
}

// writeOldCron writes a transcript holding a cron made an hour ago, and returns
// its path and length.
func writeOldCron(t *testing.T, name string) (string, int64) {
	t.Helper()
	transcript := filepath.Join(t.TempDir(), name+".jsonl")
	made := time.Now().Add(-time.Hour)
	data := []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"u1","name":"CronCreate","input":{"cron":"*/5 * * * *","prompt":"poll"}}]}}` + "\n" +
		fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"content":[{"type":"tool_result","tool_use_id":"u1","content":"ok"}]},"toolUseResult":{"id":"c1","recurring":true,"nextFireAt":%d}}`, made.UTC().Format(time.RFC3339), made.Add(time.Minute).UnixMilli()) + "\n")
	if err := os.WriteFile(transcript, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return transcript, int64(len(data))
}

func TestScheduleScansFindTheCronsOfAResumedConversation(t *testing.T) {
	transcript, _ := writeOldCron(t, "resumed")
	e := bareEngine(t)
	task := &store.Task{ID: "q", Quick: true}
	s := &store.Session{Status: store.StatusRunning, AgentSessionID: "pane", Started: true, SpawnedAt: time.Now().Add(-time.Minute)}
	consume(t, e, task, s, fmt.Sprintf(`{"hook_event_name":"SessionStart","source":"resume","session_id":"resumed","transcript_path":%q}`, transcript))
	e.state.Tasks = []*store.Task{task}

	e.scheduleScans()[0]()
	if !s.Polling() || s.Schedules[0].ID != "c1" {
		t.Fatalf("schedules = %+v, want the cron the resume restored", s.Schedules)
	}
	if !s.Schedules[0].NextAt.After(time.Now()) {
		t.Errorf("the restored cron runs at %v, in the past", s.Schedules[0].NextAt)
	}
}

func TestRestartingAnAgentRescansItsTranscript(t *testing.T) {
	orig := newAgentSession
	t.Cleanup(func() { newAgentSession = orig })
	newAgentSession = func(string, string, []string, map[string]string) error { return nil }
	for _, resume := range []bool{true, false} {
		t.Run(fmt.Sprintf("resume=%v", resume), func(t *testing.T) {
			transcript, size := writeOldCron(t, "sid")
			e := bareEngine(t)
			s := &store.Session{Status: store.StatusRunning, Tmux: "drover-test-rescan", AgentSessionID: "sid", TranscriptPath: transcript,
				ScheduleScan: size, ScheduleScanPath: transcript, Resumed: !resume}
			task := &store.Task{ID: "a", Sessions: map[string]*store.Session{store.MainSession: s}}
			e.state.Tasks = []*store.Task{task}

			if err := e.startTmux(task, store.MainSession, filepath.Dir(transcript), harness.Launch{Dir: t.TempDir(), SessionID: "sid", Resume: resume}); err != nil {
				t.Fatal(err)
			}
			e.scheduleScans()[0]()
			if s.Resumed != resume || s.Polling() != resume {
				t.Errorf("resumed = %v, schedules = %+v; want the old cron only after a resume", s.Resumed, s.Schedules)
			}
		})
	}
}

// registerAgent puts sessionID in the Claude Code registry under
// CLAUDE_CONFIG_DIR as a live process with status, set age ago.
func registerAgent(t *testing.T, sessionID, status string, age time.Duration) {
	t.Helper()
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	entry, _ := json.Marshal(claude.Live{PID: os.Getpid(), SessionID: sessionID, Status: status, StatusUpdatedAt: time.Now().Add(-age).UnixMilli()})
	os.MkdirAll(filepath.Join(dir, "sessions"), 0o755)
	if err := os.WriteFile(filepath.Join(dir, "sessions", fmt.Sprintf("%d.json", os.Getpid())), entry, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileActivity(t *testing.T) {
	quiet := time.Now().Add(-time.Minute)
	for name, tc := range map[string]struct {
		registered, status string
		statusAge          time.Duration
		session            store.Session
		want               store.Activity
		turnEnd            bool
	}{
		"a busy agent shown as waiting for you is working": {
			status: "busy", session: store.Session{Activity: store.ActivityIdle, AsksYou: true, UpdatedAt: quiet}, want: store.ActivityThinking},
		"a prompt no hook reported needs you": {
			status: "waiting", session: store.Session{Activity: store.ActivityThinking, UpdatedAt: quiet}, want: store.ActivityPermission},
		"an idle agent still shown working ends its turn": {
			status: "idle", session: store.Session{Activity: store.ActivityThinking, UpdatedAt: quiet}, want: store.ActivityThinking, turnEnd: true},
		"hooks reported recently": {
			status: "busy", session: store.Session{Activity: store.ActivityIdle, AsksYou: true, UpdatedAt: time.Now()}, want: store.ActivityIdle},
		"the status just changed": {
			status: "busy", statusAge: time.Second, session: store.Session{Activity: store.ActivityIdle, AsksYou: true, UpdatedAt: quiet}, want: store.ActivityIdle},
		"background tasks keep a finished turn idle": {
			status: "busy", session: store.Session{Activity: store.ActivityIdle, Background: []string{"a1"}, UpdatedAt: quiet}, want: store.ActivityIdle},
		"another conversation's status": {
			registered: "other", status: "busy", session: store.Session{Activity: store.ActivityIdle, AsksYou: true, UpdatedAt: quiet}, want: store.ActivityIdle},
		"a Claude Code without statuses": {
			session: store.Session{Activity: store.ActivityThinking, UpdatedAt: quiet}, want: store.ActivityThinking},
		"a starting agent": {
			status: "idle", session: store.Session{Activity: store.ActivityStarting, UpdatedAt: quiet}, want: store.ActivityStarting},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
			registered := cmp.Or(tc.registered, "sid")
			registerAgent(t, registered, tc.status, cmp.Or(tc.statusAge, time.Minute))
			s := tc.session
			s.Status, s.AgentSessionID, s.Tmux = store.StatusRunning, "sid", "agent"
			task := &store.Task{ID: "t1", Sessions: map[string]*store.Session{store.MainSession: &s}}
			e := &Engine{state: &store.State{Tasks: []*store.Task{task}}}
			out := e.reconcileActivity(time.Now())
			if s.Activity != tc.want || len(out) != map[bool]int{true: 1}[tc.turnEnd] {
				t.Fatalf("activity %s with %d follow-ups, want %s with a turn end %v", s.Activity, len(out), tc.want, tc.turnEnd)
			}
			if changed := s.Activity != tc.session.Activity; changed && (s.WaitingForYou() || len(task.Log) != 1) {
				t.Errorf("a corrected agent should drop waiting for you and log once: asks %v, log %v", s.AsksYou, task.Log)
			} else if !changed && !tc.turnEnd && (s.AsksYou != tc.session.AsksYou || len(task.Log) != 0) {
				t.Errorf("an agent left alone changed: asks %v, log %v", s.AsksYou, task.Log)
			}
		})
	}
}

func TestReconcileEndsATurnNoHookEnded(t *testing.T) {
	root, _ := setupProject(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	grace := reconcileGrace
	reconcileGrace = 300 * time.Millisecond
	t.Cleanup(func() { reconcileGrace = grace })
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)

	if _, err := e.NewSession(); err != nil {
		t.Fatal(err)
	}
	ready := waitFor(t, e, "the new session to start", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s != nil && s.Activity == store.ActivityIdle
	})
	sid := ready.Sessions[store.MainSession].AgentSessionID
	transcript := claude.TranscriptPath(sid, ready.WorktreePath)
	os.MkdirAll(filepath.Dir(transcript), 0o755)
	os.WriteFile(transcript, []byte(`{"type":"user","message":{"content":"/compact"}}`+"\n"+
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Compacted, carry on?"}]}}`+"\n"), 0o644)

	// The prompt's hook arrives, but the Stop hook never does.
	events, err := os.OpenFile(filepath.Join(e.sessionDir(ready, store.MainSession), "events.jsonl"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer events.Close()
	registerAgent(t, sid, "busy", time.Minute)
	events.WriteString(`{"hook_event_name":"UserPromptSubmit","prompt":"/compact"}` + "\n")
	waitFor(t, e, "turn to start", func(t *store.Task) bool {
		return t.Sessions[store.MainSession].Activity == store.ActivityThinking
	})
	registerAgent(t, sid, "idle", time.Minute)
	task := waitFor(t, e, "the turn to end from Claude Code's status", func(t *store.Task) bool {
		return t.Sessions[store.MainSession].Activity == store.ActivityIdle
	})
	if got := task.Sessions[store.MainSession].LastReply; got != "Compacted, carry on?" {
		t.Errorf("last reply = %q, want the transcript's", got)
	}
	if logs := task.Log; !slices.ContainsFunc(logs, func(l store.LogEntry) bool { return strings.Contains(l.Text, "no hook event ended its turn") }) {
		t.Errorf("the log should say the hooks missed the turn end: %v", logs)
	}
}
