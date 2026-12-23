package codex

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aapzu/drover/internal/claude"
)

func settingsLine(second int, approval, reviewer, profile, collaboration string) string {
	return fmt.Sprintf(`{"timestamp":"2026-01-01T00:00:%02dZ","type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"approval_policy":%s,"approvals_reviewer":%q,"permission_profile":%s,"collaboration_mode":{"mode":%q}}}}`,
		second, approval, reviewer, profile, collaboration)
}

const (
	workspaceProfile = `{"type":"managed","file_system":{"type":"restricted","entries":[{"access":"read"},{"access":"write"}]}}`
	readOnlyProfile  = `{"type":"managed","file_system":{"type":"restricted","entries":[{"access":"read"}]}}`
	fullProfile      = `{"type":"disabled"}`
)

func TestLastTurnMode(t *testing.T) {
	for name, tc := range map[string]struct {
		approval, reviewer, profile, collaboration, shown, want string
	}{
		"plan":                            {`"on-request"`, "user", readOnlyProfile, "plan", "", "plan"},
		"Plan mode with full access":      {`"never"`, "user", fullProfile, "plan", "", "bypassPermissions"},
		"Plan mode that can write":        {`"on-request"`, "user", workspaceProfile, "plan", "", "acceptEdits"},
		"read-only outside Plan mode":     {`"on-request"`, "user", readOnlyProfile, "default", "", ""},
		"asks you":                        {`"on-request"`, "user", workspaceProfile, "default", "auto", "acceptEdits"},
		"asks you, on a default card":     {`"on-request"`, "user", workspaceProfile, "default", "default", "default"},
		"auto-reviewer, on a default one": {`"on-request"`, "auto_review", workspaceProfile, "default", "default", "auto"},
		"never asks":                      {`"never"`, "auto_review", workspaceProfile, "default", "", "dontAsk"},
		"full access":                     {`"never"`, "user", fullProfile, "default", "", "bypassPermissions"},
		"full access that asks":           {`"on-request"`, "user", fullProfile, "default", "", ""},
		"granular policy":                 {`{"granular":{"rules":false}}`, "user", workspaceProfile, "default", "", ""},
	} {
		path := writeRollout(t, settingsLine(1, `"never"`, "user", fullProfile, "default"), settingsLine(5, tc.approval, tc.reviewer, tc.profile, tc.collaboration))
		got := LastTurn(path, tc.shown)
		if got.Mode != tc.want || got.ModeAt.Second() != 5 {
			t.Errorf("%s: mode %q at %v, want %q from the last settings", name, got.Mode, got.ModeAt, tc.want)
		}
	}
	turnContext := writeRollout(t, `{"timestamp":"2026-01-01T00:00:03Z","type":"turn_context","payload":{"approval_policy":"on-request","approvals_reviewer":"auto_review","permission_profile":`+workspaceProfile+`}}`)
	if got := LastTurn(turnContext, ""); got.Mode != "auto" {
		t.Errorf("a turn's own settings: mode %q, want auto", got.Mode)
	}
}

func TestLastTurnState(t *testing.T) {
	event := func(second int, kind string) string {
		return fmt.Sprintf(`{"timestamp":"2026-01-01T00:00:%02dZ","type":"event_msg","payload":{"type":%q}}`, second, kind)
	}
	quoted := `{"timestamp":"2026-01-01T00:00:30Z","type":"response_item","payload":{"type":"function_call_output","output":"\"task_complete\""}}`
	padding := `{"type":"response_item","payload":{"output":"` + strings.Repeat("x", 200<<10) + `"}}`
	for name, tc := range map[string]struct {
		lines []string
		want  TurnState
		at    int
	}{
		"nothing yet":              {[]string{`{"type":"session_meta","payload":{}}`}, TurnUnknown, 0},
		"working":                  {[]string{event(1, "task_complete"), event(5, "task_started"), event(6, "token_count"), quoted}, TurnStarted, 5},
		"working on a long output": {[]string{event(5, "task_started"), padding}, TurnStarted, 5},
		"complete":                 {[]string{event(1, "task_started"), event(5, "task_complete"), settingsLine(9, `"never"`, "user", fullProfile, "default")}, TurnComplete, 5},
		"aborted":                  {[]string{event(1, "task_started"), event(5, "turn_aborted")}, TurnAborted, 5},
	} {
		got := LastTurn(writeRollout(t, tc.lines...), "")
		if got.State != tc.want || (tc.at > 0 && got.At.Second() != tc.at) {
			t.Errorf("%s: state %d at %v, want %d at second %d", name, got.State, got.At, tc.want, tc.at)
		}
	}
	if got := LastTurn("/nonexistent", ""); got != (Turn{}) || !got.At.Equal(time.Time{}) {
		t.Errorf("a missing rollout says %+v", got)
	}
}

func TestPreset(t *testing.T) {
	want := map[string]string{
		"plan": "Read Only", "default": "Ask for approval", "acceptEdits": "Ask for approval", "auto": "Approve for me",
		"dontAsk": "", "bypassPermissions": "Full Access", "": "",
	}
	for _, mode := range append(claude.PermissionModes(), "") {
		label, ok := Preset(mode)
		if w, known := want[mode]; !known || label != w || ok != (w != "") {
			t.Errorf("mode %q: preset %q, %v; want %q", mode, label, ok, w)
		}
	}
}
