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
	lines, _ := tail(path, turnTail)
	return lastTurn(lines, shown)
}

// turnTail is how much of the rollout's end LastTurn reads: a long turn's tool
// output can put its start far back.
const turnTail = 1 << 20

var turnStates = map[string]TurnState{
	"task_started":  TurnStarted,
	"user_message":  TurnStarted,
	"task_complete": TurnComplete,
	"turn_aborted":  TurnAborted,
}

// turnMarkers pick out the lines lastTurn decodes.
var turnMarkers = [][]byte{
	[]byte(`"turn_context"`), []byte(`"thread_settings_applied"`),
	[]byte(`"task_started"`), []byte(`"user_message"`), []byte(`"task_complete"`), []byte(`"turn_aborted"`),
}

func lastTurn(lines [][]byte, shown string) Turn {
	var turn Turn
	settled := false
	for i := len(lines) - 1; i >= 0 && (turn.State == TurnUnknown || !settled); i-- {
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
		var settings *threadSettings
		switch {
		case l.Type == "turn_context":
			settings = &l.Payload.threadSettings
		case l.Type != "event_msg":
		case l.Payload.Type == "thread_settings_applied":
			settings = &l.Payload.ThreadSettings
		case turn.State == TurnUnknown:
			if state, ok := turnStates[l.Payload.Type]; ok {
				turn.State, turn.At = state, l.Timestamp
			}
		}
		if settings != nil && !settled {
			settled = true
			turn.Mode, turn.ModeAt = settings.mode(shown), l.Timestamp
		}
	}
	return turn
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
// matches no mode, and one that can write in Plan mode reads as the mode it
// writes with, so that moving its card to a plan column still takes that away.
func (s threadSettings) mode(shown string) string {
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
	case !writes && s.Collaboration.Mode == "plan":
		return "plan"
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
