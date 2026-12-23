package codex

import (
	"bytes"
	"encoding/json"
	"slices"
	"time"
)

type TurnState int

const (
	TurnUnknown TurnState = iota
	TurnStarted
	TurnComplete
	TurnAborted
)

// Turn is what a rollout's end says about its session. Mode is the drover mode
// its latest settings match, "" when they match none.
type Turn struct {
	State  TurnState
	At     time.Time
	Mode   string
	ModeAt time.Time
}

// LastTurn reads the rollout at path. Settings that several modes share read as
// shown, the mode the card has, when that is one of them.
func LastTurn(path, shown string) Turn {
	var turn Turn
	settings := false
	lines := tail(path, turnTail)
	for i := len(lines) - 1; i >= 0 && (turn.State == TurnUnknown || !settings); i-- {
		if !slices.ContainsFunc(turnMarkers, func(m []byte) bool { return bytes.Contains(lines[i], m) }) {
			continue
		}
		var l struct {
			Timestamp time.Time `json:"timestamp"`
			Type      string    `json:"type"`
			Payload   struct {
				Type string `json:"type"`
				threadSettings
				ThreadSettings threadSettings `json:"thread_settings"`
			} `json:"payload"`
		}
		if json.Unmarshal(lines[i], &l) != nil {
			continue
		}
		state := TurnUnknown
		switch {
		case l.Type == "turn_context" && !settings:
			settings = true
			turn.Mode, turn.ModeAt = l.Payload.threadSettings.mode(shown), l.Timestamp
		case l.Type != "event_msg":
		case l.Payload.Type == "thread_settings_applied" && !settings:
			settings = true
			turn.Mode, turn.ModeAt = l.Payload.ThreadSettings.mode(shown), l.Timestamp
		case l.Payload.Type == "task_started" || l.Payload.Type == "user_message":
			state = TurnStarted
		case l.Payload.Type == "task_complete":
			state = TurnComplete
		case l.Payload.Type == "turn_aborted":
			state = TurnAborted
		}
		if turn.State == TurnUnknown && state != TurnUnknown {
			turn.State, turn.At = state, l.Timestamp
		}
	}
	return turn
}

// turnTail is how much of the rollout's end LastTurn reads: a long turn's tool
// output can put its start far back.
const turnTail = 1 << 20

var turnMarkers = [][]byte{
	[]byte(`"turn_context"`), []byte(`"thread_settings_applied"`),
	[]byte(`"task_started"`), []byte(`"user_message"`), []byte(`"task_complete"`), []byte(`"turn_aborted"`),
}

// threadSettings are the permissions a rollout records for a turn, and again
// whenever they change.
type threadSettings struct {
	// ApprovalPolicy is a name, or an object for a granular policy.
	ApprovalPolicy json.RawMessage `json:"approval_policy"`
	Reviewer       string          `json:"approvals_reviewer"`
	Profile        struct {
		Type       string `json:"type"`
		FileSystem struct {
			Entries []struct {
				Access string `json:"access"`
			} `json:"entries"`
		} `json:"file_system"`
	} `json:"permission_profile"`
	Collaboration struct {
		Mode string `json:"mode"`
	} `json:"collaboration_mode"`
}

// mode is the inverse of modeArgs. A read-only session outside Plan mode
// matches no mode.
func (s threadSettings) mode(shown string) string {
	if s.Collaboration.Mode == "plan" {
		return "plan"
	}
	var approval string
	if json.Unmarshal(s.ApprovalPolicy, &approval) != nil {
		return ""
	}
	if s.Profile.Type == "disabled" {
		if approval == "never" {
			return "bypassPermissions"
		}
		return ""
	}
	writes := false
	for _, e := range s.Profile.FileSystem.Entries {
		writes = writes || e.Access == "write"
	}
	switch {
	case !writes:
		return ""
	case approval == "never":
		return "dontAsk"
	case approval != "on-request":
		return ""
	case s.Reviewer == "auto_review":
		return "auto"
	case shown == "default":
		return shown
	}
	return "acceptEdits"
}
