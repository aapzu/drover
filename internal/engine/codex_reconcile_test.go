package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/store"
	"github.com/aapzu/drover/internal/tmux"
)

func rolloutEvent(age time.Duration, kind string) string {
	return fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":%q}}`, time.Now().Add(-age).Format(time.RFC3339Nano), kind)
}

// rolloutAuto records that the session was set to hand approvals to the
// auto-reviewer age ago.
func rolloutAuto(age time.Duration) string {
	return fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"approval_policy":"on-request","approvals_reviewer":"auto_review","permission_profile":{"type":"managed","file_system":{"entries":[{"access":"write"}]}}}}}`,
		time.Now().Add(-age).Format(time.RFC3339Nano))
}

func TestReconcileCodex(t *testing.T) {
	quiet := time.Now().Add(-time.Minute)
	reply := `{"type":"event_msg","payload":{"type":"agent_message","message":"All done."}}`
	plan := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"Plan"}}}`
	for name, tc := range map[string]struct {
		rollout []string
		session store.Session
		want    store.Activity
		mode    string
		check   func(*store.Session) bool
	}{
		"a missed prompt": {
			rollout: []string{rolloutEvent(30*time.Second, "task_started")},
			session: store.Session{Activity: store.ActivityIdle, AsksYou: true, UpdatedAt: quiet}, want: store.ActivityThinking},
		"a prompt whose hook may still come": {
			rollout: []string{rolloutEvent(time.Second, "task_started")},
			session: store.Session{Activity: store.ActivityIdle, UpdatedAt: quiet}, want: store.ActivityIdle},
		"background tasks keep a finished turn idle": {
			rollout: []string{rolloutEvent(30*time.Second, "task_started")},
			session: store.Session{Activity: store.ActivityIdle, Background: []string{"a1"}, UpdatedAt: quiet}, want: store.ActivityIdle},
		"a missed turn end": {
			rollout: []string{rolloutEvent(40*time.Second, "task_started"), reply, rolloutEvent(30*time.Second, "task_complete")},
			session: store.Session{Activity: store.ActivityThinking, UpdatedAt: quiet}, want: store.ActivityIdle,
			check: func(s *store.Session) bool { return s.LastReply == "All done." }},
		"a missed turn end after a permission prompt": {
			rollout: []string{rolloutEvent(30*time.Second, "task_complete")},
			session: store.Session{Activity: store.ActivityPermission, UpdatedAt: quiet}, want: store.ActivityIdle},
		"a missed plan": {
			rollout: []string{rolloutEvent(40*time.Second, "task_started"), plan, rolloutEvent(30*time.Second, "task_complete")},
			session: store.Session{Activity: store.ActivityThinking, UpdatedAt: quiet}, want: store.ActivityPermission,
			check: func(s *store.Session) bool { return s.PlanReview }},
		"a plan waiting for you": {
			rollout: []string{plan, rolloutEvent(30*time.Second, "task_complete")},
			session: store.Session{Activity: store.ActivityPermission, PlanReview: true, UpdatedAt: quiet}, want: store.ActivityPermission,
			check: func(s *store.Session) bool { return s.PlanReview }},
		"a plan whose answer went missing": {
			rollout: []string{plan, rolloutEvent(40*time.Second, "task_complete"), rolloutEvent(30*time.Second, "task_started")},
			session: store.Session{Activity: store.ActivityPermission, PlanReview: true, UpdatedAt: quiet}, want: store.ActivityThinking,
			check: func(s *store.Session) bool { return !s.PlanReview }},
		"a subagent asking after the turn ended": {
			rollout: []string{rolloutEvent(2*time.Minute, "task_complete")},
			session: store.Session{Activity: store.ActivityPermission, AskingAgent: "a1", Background: []string{"a1"}, UpdatedAt: quiet}, want: store.ActivityPermission,
			check: func(s *store.Session) bool { return s.AskingAgent == "a1" }},
		"an earlier turn's end": {
			rollout: []string{rolloutEvent(2*time.Minute, "task_complete")},
			session: store.Session{Activity: store.ActivityThinking, UpdatedAt: quiet}, want: store.ActivityThinking},
		"hooks reported recently": {
			rollout: []string{rolloutEvent(30*time.Second, "task_complete")},
			session: store.Session{Activity: store.ActivityThinking, UpdatedAt: time.Now()}, want: store.ActivityThinking},
		"an interrupt is left to checkInterrupted": {
			rollout: []string{rolloutEvent(30*time.Second, "turn_aborted")},
			session: store.Session{Activity: store.ActivityThinking, UpdatedAt: quiet}, want: store.ActivityThinking},
		"a mode you picked": {
			rollout: []string{rolloutAuto(time.Second)},
			session: store.Session{Activity: store.ActivityIdle, PermissionMode: "acceptEdits", ModeSetAt: quiet, UpdatedAt: time.Now()},
			want:    store.ActivityIdle, mode: "auto"},
		"a mode from before drover's switch": {
			rollout: []string{rolloutAuto(2 * time.Minute)},
			session: store.Session{Activity: store.ActivityIdle, PermissionMode: "acceptEdits", ModeSetAt: quiet, UpdatedAt: quiet},
			want:    store.ActivityIdle, mode: "acceptEdits"},
	} {
		t.Run(name, func(t *testing.T) {
			e, s := codexSession(t, tc.session, tc.rollout...)
			for _, fn := range e.reconcileActivity(time.Now()) {
				fn()
			}
			e.work.Wait()
			e.mu.Lock()
			defer e.mu.Unlock()
			if s.Activity != tc.want || s.PermissionMode != tc.mode || tc.check != nil && !tc.check(s) {
				t.Errorf("activity %s, mode %q, reply %q, plan review %v; want %s, %q", s.Activity, s.PermissionMode, s.LastReply, s.PlanReview, tc.want, tc.mode)
			}
			log := e.state.Tasks[0].Log
			if tc.want != tc.session.Activity && (len(log) == 0 || !strings.HasPrefix(log[0].Text, "Codex reports the agent ")) {
				t.Errorf("the log should say Codex corrected the card: %v", log)
			}
		})
	}
}

// codexSession is a bareEngine with one running Codex session, as s with the
// given rollout.
func codexSession(t *testing.T, s store.Session, rollout ...string) (*Engine, *store.Session) {
	t.Helper()
	e := bareEngine(t)
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(rollout, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.Agent, s.Status, s.AgentSessionID, s.TranscriptPath = harness.Codex, store.StatusRunning, "cx-1", path
	s.Tmux = "drover-test-codex-reconcile"
	e.state.Tasks = []*store.Task{{ID: "a", Title: "a", Sessions: map[string]*store.Session{store.MainSession: &s}}}
	return e, &s
}

func TestReconcileCodexLeavesAChangedSessionAlone(t *testing.T) {
	for name, change := range map[string]func(*Engine, *store.Session){
		"a hook reported meanwhile": func(_ *Engine, s *store.Session) { s.EventsOffset++ },
		"the agent stopped":         func(_ *Engine, s *store.Session) { s.Status = store.StatusSuspended },
		"its activity changed":      func(_ *Engine, s *store.Session) { s.Activity = store.ActivityPermission },
		"drover is typing":          func(e *Engine, s *store.Session) { e.lockTyping(s.Tmux) },
	} {
		t.Run(name, func(t *testing.T) {
			quiet := time.Now().Add(-time.Minute)
			e, s := codexSession(t, store.Session{Activity: store.ActivityIdle, PermissionMode: "acceptEdits", UpdatedAt: quiet},
				rolloutAuto(40*time.Second), rolloutEvent(30*time.Second, "task_started"))
			fns := e.reconcileActivity(time.Now())
			change(e, s)
			activity := s.Activity
			for _, fn := range fns {
				fn()
			}
			if len(fns) != 1 || s.Activity != activity || s.PermissionMode != "acceptEdits" {
				t.Errorf("%d follow-ups; activity %s, mode %s, want them left alone", len(fns), s.Activity, s.PermissionMode)
			}
		})
	}
}

func TestReconcileFindsCodexAskingYou(t *testing.T) {
	setupProject(t)
	const asking = "Would you like to run the following command?\\n  1. Yes, proceed (y)\\n  Press enter to confirm or esc to cancel"
	for name, tc := range map[string]struct {
		screen, event string
		want          store.Activity
	}{
		"asking": {asking, "task_started", store.ActivityPermission},
		"asking in a turn that started too far back": {asking, "token_count", store.ActivityPermission},
		"working": {"Working (30s)", "task_started", store.ActivityThinking},
	} {
		t.Run(name, func(t *testing.T) {
			e, s := codexSession(t, store.Session{Activity: store.ActivityThinking, UpdatedAt: time.Now().Add(-20 * time.Second)}, rolloutEvent(time.Minute, tc.event))
			if err := tmux.NewSession(s.Tmux, t.TempDir(), []string{"sh", "-c", "printf '" + tc.screen + "'; sleep 30"}, nil); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { tmux.Kill(s.Tmux) })
			if err := tmux.WaitStable(s.Tmux, 5*time.Second); err != nil {
				t.Fatal(err)
			}
			for _, fn := range e.reconcileActivity(time.Now()) {
				fn()
			}
			if s.Activity != tc.want {
				t.Errorf("activity %s, want %s", s.Activity, tc.want)
			}
		})
	}
}

func TestCodexResumeMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		s    store.Session
		want string
		mode string
	}{
		{"the column's mode", store.Session{Agent: "codex", PermissionMode: "dontAsk"}, "plan", "plan"},
		{"a mode left behind", store.Session{Agent: "codex", PermissionMode: "bypassPermissions"}, "", ""},
		{"a mode you picked", store.Session{Agent: "codex", PermissionMode: "auto", ModeInherited: true}, "", "auto"},
		{"Plan mode you entered", store.Session{Agent: "codex", PermissionMode: "plan", ModeInherited: true}, "", "default"},
		{"Claude Code's transcript restores its mode", store.Session{PermissionMode: "auto"}, "", "auto"},
	} {
		if got := resumeMode(tc.want, &tc.s, false); got != tc.mode {
			t.Errorf("%s: launches with %q, want %q", tc.name, got, tc.mode)
		}
	}
}

func TestCodexRestarts(t *testing.T) {
	e := bareEngine(t)
	for _, tc := range []struct {
		name, mode string
		s          store.Session
		want       bool
	}{
		{"a preset", "auto", store.Session{}, false},
		{"no preset", "dontAsk", store.Session{}, true},
		{"your config's mode", "", store.Session{}, true},
		{"another model", "auto", store.Session{Model: "other"}, true},
		{"still starting", "auto", store.Session{Activity: store.ActivityStarting}, true},
		{"a plan on its screen", "auto", store.Session{PlanReview: true}, true},
	} {
		tc.s.Agent = harness.Codex
		if got := e.restarts(&tc.s, &store.Task{Agent: harness.Codex}, config.Column{}, tc.mode, ""); got != tc.want {
			t.Errorf("%s: restarts %v, want %v", tc.name, got, tc.want)
		}
	}
}

// fakeCodexMenu is a Codex whose /permissions menu starts on Ask for approval
// and takes a row's number, asking again before Full Access. With $FAKE_LOG.nomenu
// it has no such menu.
const fakeCodexMenu = `#!/bin/sh
for a in "$@"; do printf '%s\n' "$a"; done >> "$FAKE_LOG"
echo "---" >> "$FAKE_LOG"
emit() { printf '%s\n' "$1" >> "$DROVER_EVENTS"; }
key() { dd bs=1 count=1 2>/dev/null; }
row() { if [ "$cur" = "$1" ]; then echo "› $1. $2 (current)  About it"; else echo "  $1. $2  About it"; fi; }
clear='\033[2J\033[H'
prompt() { printf "$clear"; [ -n "$plan" ] && echo "Plan mode (shift+tab to cycle)"; echo "? for shortcuts"; }
source=startup; cur=1; plan=""
[ "$1" = resume ] && source=resume
prompt
stty -icanon
while :; do
  k=$(key)
  if [ "$k" = "$(printf '\033')" ]; then key >/dev/null; key >/dev/null; plan=""; echo "shift+tab" >> "$FAKE_LOG"; prompt; continue; fi
  IFS= read -r line || exit
  line="$k$line"
  echo "typed:$line" >> "$FAKE_LOG"
  case "$line" in
  /plan) plan=1; prompt; continue;;
  /permissions)
    [ -e "$FAKE_LOG.nomenu" ] && { prompt; continue; }
    printf "$clear"; echo "Update Model Permissions"
    row 1 "Ask for approval"; row 2 "Approve for me"; row 3 "Full Access"; row 4 "Read Only"
    k=$(key)
    if [ "$k" = 3 ]; then printf "$clear"; echo "› 1. Yes, continue anyway  Apply"; k=$(key); [ "$k" = 1 ] && k=3; fi
    case "$k" in [1-4]) cur=$k; echo "picked:$k" >> "$FAKE_LOG";; esac
    prompt; continue;;
  esac
  emit "{\"hook_event_name\":\"SessionStart\",\"source\":\"$source\",\"session_id\":\"cx-1\"}"
  emit "{\"hook_event_name\":\"UserPromptSubmit\",\"session_id\":\"cx-1\"}"
  sleep 0.2
  emit "{\"hook_event_name\":\"Stop\",\"session_id\":\"cx-1\",\"last_assistant_message\":\"Codex did it.\"}"
  prompt
done
`

func codexMenuCard(t *testing.T) (*Engine, *store.Task, string) {
	t.Helper()
	e, task, log := startCodexCard(t, fakeCodexMenu, "hello", `{"defaultAgent":"codex","columns":[
	  {"id":"edits","name":"Edits","autoSpawn":true,"permissionMode":"acceptEdits"},
	  {"id":"bypass","name":"Bypass","autoSpawn":true,"permissionMode":"bypassPermissions"},
	  {"id":"plan","name":"Plan","autoSpawn":true,"permissionMode":"plan"},
	  {"id":"dontask","name":"Dontask","autoSpawn":true,"permissionMode":"dontAsk"},
	  {"id":"done","name":"Done","role":"done"}]}`)
	waitFor(t, e, "the first turn to end", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s != nil && s.Started && s.Activity == store.ActivityIdle
	})
	return e, task, log
}

func TestCodexSwitchesModeInPlace(t *testing.T) {
	e, task, log := codexMenuCard(t)
	for _, step := range []struct{ column, mode, logged string }{
		{"bypass", "bypassPermissions", "picked:3\n"},
		{"plan", "plan", "picked:4\ntyped:/permissions\ntyped:/plan\n"},
		{"edits", "acceptEdits", "picked:1\ntyped:/permissions\nshift+tab\n"},
	} {
		if err := e.Move(task.ID, step.column, MoveOptions{}); err != nil {
			t.Fatal(err)
		}
		if s := e.Snapshot().Tasks[0].Sessions[store.MainSession]; s.PermissionMode != step.mode {
			t.Errorf("mode %q in %s", s.PermissionMode, step.column)
		}
		if got := readFile(log); !strings.Contains(got, step.logged) || len(launches(log)) != 1 {
			t.Fatalf("want %q and no restart:\n%s", step.logged, got)
		}
	}
	if err := e.Move(task.ID, "dontask", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	waitForAll(t, e, "a restart into a mode without a preset", func([]*store.Task) bool { return len(launches(log)) == 2 })
	if got := launches(log)[1]; !strings.Contains(got, "\nresume\n") || !strings.Contains(got, "-a\nnever\n") {
		t.Errorf("the restart should resume without approvals:\n%s", got)
	}
}

func TestCodexRestartsWhenItsMenuFails(t *testing.T) {
	e, task, log := codexMenuCard(t)
	if err := os.WriteFile(log+".nomenu", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.Move(task.ID, "bypass", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	waitForAll(t, e, "the restart", func([]*store.Task) bool { return len(launches(log)) == 2 })
	if got := launches(log)[1]; !strings.Contains(got, "--dangerously-bypass-approvals-and-sandbox") {
		t.Errorf("the restart should launch the column's mode:\n%s", got)
	}
}
