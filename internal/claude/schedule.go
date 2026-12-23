package claude

import (
	"bytes"
	"encoding/json"
	"slices"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/aapzu/drover/internal/agent"
)

const unknownRun = time.Hour

// ScheduleCall is a schedule an agent set up or removed with ScheduleWakeup,
// CronCreate or CronDelete.
type ScheduleCall struct {
	Wakeup    bool
	Delete    bool
	ID        string
	Cron      string
	Prompt    string
	Reason    string
	Recurring bool
	// Durable crons survive their Claude process. At is when a call read from
	// a transcript was made.
	Durable bool
	At      time.Time
	NextAt  time.Time
}

// Schedule decodes a PostToolUse event of a schedule tool. It reports false
// for any other event and for a call that didn't create or delete a schedule.
// now stands in for the first run when the response doesn't say when it is.
func Schedule(e agent.Event, now time.Time) (ScheduleCall, bool) {
	if e.Name != "PostToolUse" {
		return ScheduleCall{}, false
	}
	switch e.ToolName {
	case "ScheduleWakeup":
		var in struct {
			DelaySeconds float64 `json:"delaySeconds"`
			Prompt       string  `json:"prompt"`
			Reason       string  `json:"reason"`
		}
		if json.Unmarshal(e.ToolInput, &in) != nil || e.ToolUseID == "" {
			return ScheduleCall{}, false
		}
		var res struct {
			ScheduledFor float64 `json:"scheduledFor"`
		}
		json.Unmarshal(e.ToolResponse, &res)
		next := msTime(res.ScheduledFor, now)
		if next.IsZero() {
			next = now.Add(time.Duration(in.DelaySeconds * float64(time.Second)))
		}
		return ScheduleCall{Wakeup: true, ID: e.ToolUseID, Prompt: in.Prompt, Reason: in.Reason, NextAt: next}, true
	case "CronCreate":
		var in struct {
			Cron   string `json:"cron"`
			Prompt string `json:"prompt"`
		}
		var res struct {
			ID         string  `json:"id"`
			Recurring  bool    `json:"recurring"`
			Durable    bool    `json:"durable"`
			NextFireAt float64 `json:"nextFireAt"`
		}
		if json.Unmarshal(e.ToolInput, &in) != nil || json.Unmarshal(e.ToolResponse, &res) != nil || res.ID == "" {
			return ScheduleCall{}, false
		}
		next := msTime(res.NextFireAt, now)
		if next.IsZero() {
			next = NextRun(in.Cron, now)
		}
		return ScheduleCall{ID: res.ID, Cron: in.Cron, Prompt: in.Prompt, Recurring: res.Recurring, Durable: res.Durable, NextAt: next}, true
	case "CronDelete":
		var in struct {
			ID string `json:"id"`
		}
		return ScheduleCall{Delete: true, ID: in.ID}, json.Unmarshal(e.ToolInput, &in) == nil && in.ID != ""
	}
	return ScheduleCall{}, false
}

// msTime converts the epoch milliseconds a schedule tool reports. It returns
// the zero time when ms is missing or so far before now that it can't be one.
func msTime(ms float64, now time.Time) time.Time {
	t := time.UnixMilli(int64(ms))
	if ms <= 0 || t.Before(now.Add(-24*time.Hour)) {
		return time.Time{}
	}
	return t
}

// NextCron returns the first time after t that the cron expression matches, in
// t's location. It reports false for an expression it can't read or that never
// matches.
func NextCron(expr string, t time.Time) (time.Time, bool) {
	sched, err := cron.ParseStandard(expr)
	if err != nil {
		return time.Time{}, false
	}
	next := sched.Next(t)
	return next, !next.IsZero()
}

// NextRun is NextCron for a cron that Claude Code runs whether or not it can be
// read here: one it can't read is guessed to run in an hour.
func NextRun(expr string, t time.Time) time.Time {
	if next, ok := NextCron(expr, t); ok {
		return next
	}
	return t.Add(unknownRun)
}

var scheduleTools = [][]byte{[]byte("ScheduleWakeup"), []byte("CronCreate"), []byte("CronDelete")}

// pendingSchedule is a schedule tool call whose result isn't read yet.
type pendingSchedule struct {
	name  string
	input json.RawMessage
	start int64
}

// TranscriptSchedules returns the schedule calls the transcript records after
// offset, in order, and the new offset. It finds the schedules of an agent
// whose hooks drover didn't see. The offset stops at a call whose result isn't
// written yet, so that the next read finds it.
func TranscriptSchedules(path string, offset int64) ([]ScheduleCall, int64, error) {
	var calls []ScheduleCall
	pending := map[string]pendingSchedule{}
	userSince := false
	pos := offset
	end, err := agent.ReadLines(path, offset, func(line []byte) {
		start := pos
		pos += int64(len(line))
		if len(pending) == 0 && !slices.ContainsFunc(scheduleTools, func(name []byte) bool { return bytes.Contains(line, name) }) {
			return
		}
		var entry struct {
			Type      string    `json:"type"`
			Timestamp time.Time `json:"timestamp"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			ToolUseResult json.RawMessage `json:"toolUseResult"`
		}
		if json.Unmarshal(line, &entry) != nil {
			return
		}
		var blocks []struct {
			Type      string          `json:"type"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
			Content   json.RawMessage `json:"content"`
			IsError   bool            `json:"is_error"`
		}
		json.Unmarshal(entry.Message.Content, &blocks)
		switch entry.Type {
		case "assistant":
			// A result follows its call before the model speaks again.
			if userSince {
				clear(pending)
			}
			userSince = false
			for _, b := range blocks {
				if b.Type == "tool_use" && b.ID != "" && slices.ContainsFunc(scheduleTools, func(name []byte) bool { return string(name) == b.Name }) {
					pending[b.ID] = pendingSchedule{name: b.Name, input: b.Input, start: start}
				}
			}
		case "user":
			userSince = true
			for _, b := range blocks {
				p, ok := pending[b.ToolUseID]
				if b.Type != "tool_result" || !ok {
					continue
				}
				delete(pending, b.ToolUseID)
				if b.IsError {
					continue
				}
				now := entry.Timestamp
				if now.IsZero() {
					now = time.Now()
				}
				resp := entry.ToolUseResult
				if len(resp) == 0 {
					resp = b.Content
				}
				ev := agent.Event{Name: "PostToolUse", ToolName: p.name, ToolUseID: b.ToolUseID, ToolInput: p.input, ToolResponse: resp}
				if c, ok := Schedule(ev, now); ok {
					c.At = now
					calls = append(calls, c)
				}
			}
		}
	})
	for _, p := range pending {
		end = min(end, p.start)
	}
	return calls, end, err
}
