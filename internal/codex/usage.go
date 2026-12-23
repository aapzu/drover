package codex

import (
	"bytes"
	"encoding/json"

	"github.com/aapzu/drover/internal/agent"
)

// ScanUsage reads the model and how full its context is from the rollout after
// offset into u and returns the new offset. It leaves the cost alone: a rollout
// has none.
func ScanUsage(path string, offset int64, u *agent.Usage) (int64, error) {
	return agent.ReadLines(path, offset, func(line []byte) {
		if bytes.Contains(line, []byte(`"turn_context"`)) || bytes.Contains(line, []byte(`"token_count"`)) {
			addUsage(u, line)
		}
	})
}

func addUsage(u *agent.Usage, line []byte) {
	var l struct {
		Type    string `json:"type"`
		Payload struct {
			Type  string `json:"type"`
			Model string `json:"model"`
			Info  *struct {
				Last struct {
					Total int `json:"total_tokens"`
				} `json:"last_token_usage"`
				Window int `json:"model_context_window"`
			} `json:"info"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &l) != nil {
		return
	}
	switch {
	case l.Type == "turn_context" && l.Payload.Model != "":
		u.Model = l.Payload.Model
	case l.Type == "event_msg" && l.Payload.Type == "token_count" && l.Payload.Info != nil:
		u.Context, u.Window = l.Payload.Info.Last.Total, l.Payload.Info.Window
	}
}
