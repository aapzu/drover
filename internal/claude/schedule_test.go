package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func scheduleEvent(t *testing.T, line string) Event {
	t.Helper()
	var e Event
	if err := json.Unmarshal([]byte(line), &e); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestScheduleCall(t *testing.T) {
	now := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	wakeAt, cronAt := now.Add(3*time.Minute), now.Add(90*time.Second+597*time.Millisecond)
	for _, c := range []struct {
		name string
		line string
		want ScheduleCall
		ok   bool
	}{
		{
			"wakeup uses the time the tool reports",
			fmt.Sprintf(`{"hook_event_name":"PostToolUse","tool_name":"ScheduleWakeup","tool_use_id":"tu1","tool_input":{"delaySeconds":180,"reason":"waiting","prompt":"check"},"tool_response":{"scheduledFor":%d}}`, wakeAt.UnixMilli()),
			ScheduleCall{Wakeup: true, ID: "tu1", Prompt: "check", Reason: "waiting", NextAt: wakeAt}, true,
		},
		{
			"wakeup without a time falls back to the delay",
			`{"hook_event_name":"PostToolUse","tool_name":"ScheduleWakeup","tool_use_id":"tu1","tool_input":{"delaySeconds":90,"prompt":"check"}}`,
			ScheduleCall{Wakeup: true, ID: "tu1", Prompt: "check", NextAt: now.Add(90 * time.Second)}, true,
		},
		{
			"cron takes its id and first run from the response",
			fmt.Sprintf(`{"hook_event_name":"PostToolUse","tool_name":"CronCreate","tool_input":{"cron":"*/3 * * * *","prompt":"poll","recurring":true},"tool_response":{"id":"12c43486","recurring":true,"durable":false,"nextFireAt":%d.5718}}`, cronAt.UnixMilli()),
			ScheduleCall{ID: "12c43486", Cron: "*/3 * * * *", Prompt: "poll", Recurring: true, NextAt: cronAt}, true,
		},
		{
			"cron without an id in the response was not created",
			`{"hook_event_name":"PostToolUse","tool_name":"CronCreate","tool_input":{"cron":"*/3 * * * *","prompt":"poll"},"tool_response":"error"}`,
			ScheduleCall{}, false,
		},
		{
			"cron delete",
			`{"hook_event_name":"PostToolUse","tool_name":"CronDelete","tool_input":{"id":"12c43486"},"tool_response":{"id":"12c43486"}}`,
			ScheduleCall{Delete: true, ID: "12c43486"}, true,
		},
		{
			"other tools",
			`{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"ls"}}`,
			ScheduleCall{}, false,
		},
		{
			"before the tool ran",
			`{"hook_event_name":"PreToolUse","tool_name":"ScheduleWakeup","tool_input":{"delaySeconds":90,"prompt":"check"}}`,
			ScheduleCall{}, false,
		},
	} {
		got, ok := scheduleEvent(t, c.line).ScheduleCall(now)
		if ok != c.ok || !got.NextAt.Equal(c.want.NextAt) {
			t.Errorf("%s: got %+v, %v; want %+v, %v", c.name, got, ok, c.want, c.ok)
			continue
		}
		got.NextAt, c.want.NextAt = time.Time{}, time.Time{}
		if got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestScheduleCallToleratesWhatCodeClaudeSends(t *testing.T) {
	now := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	got, ok := scheduleEvent(t, `{"hook_event_name":"PostToolUse","tool_name":"CronCreate","tool_input":{"cron":"*/3 * * * *","prompt":"poll"},"tool_response":{"id":"c1","recurring":true}}`).ScheduleCall(now)
	if !ok || !got.NextAt.Equal(time.Date(2026, 11, 16, 10, 3, 0, 0, time.UTC)) {
		t.Errorf("a cron without nextFireAt = %+v, %v; want the next match", got, ok)
	}
	got, ok = scheduleEvent(t, `{"hook_event_name":"PostToolUse","tool_name":"CronCreate","tool_input":{"cron":"nonsense","prompt":"poll"},"tool_response":{"id":"c1","recurring":true}}`).ScheduleCall(now)
	if !ok || !got.NextAt.Equal(now.Add(unknownRun)) {
		t.Errorf("an unreadable cron = %+v, %v; want a guess", got, ok)
	}
	got, _ = scheduleEvent(t, `{"hook_event_name":"PostToolUse","tool_name":"ScheduleWakeup","tool_use_id":"tu1","tool_input":{"delaySeconds":90,"prompt":"p"},"tool_response":{"scheduledFor":1000}}`).ScheduleCall(now)
	if !got.NextAt.Equal(now.Add(90 * time.Second)) {
		t.Errorf("a time in 1970 = %v, want the delay to be used", got.NextAt)
	}
	if _, ok := scheduleEvent(t, `{"hook_event_name":"PostToolUse","tool_name":"ScheduleWakeup","tool_input":{"delaySeconds":90,"prompt":"p"}}`).ScheduleCall(now); ok {
		t.Error("a wakeup without a tool use id was tracked")
	}
	if _, ok := scheduleEvent(t, `{"hook_event_name":"PostToolUse","tool_name":"CronDelete","tool_input":{},"tool_response":{}}`).ScheduleCall(now); ok {
		t.Error("a delete without an id was tracked")
	}
}

func TestEventsWithOddToolInputsAreStillRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	lines := `{"hook_event_name":"PostToolUse","tool_name":"mcp__x__y","tool_input":{"id":123,"prompt":{"a":1},"reason":[1],"delaySeconds":"soon"}}` + "\n" +
		`{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"gh pr create"},"tool_response":"https://github.com/a/b/pull/1"}` + "\n"
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	events, _, err := ReadEvents(path, 0)
	if err != nil || len(events) != 2 {
		t.Fatalf("read %d events, %v; want both", len(events), err)
	}
	if got := events[1].CreatedPRs(); len(got) != 1 {
		t.Errorf("created PRs = %v", got)
	}
}

func TestNextCron(t *testing.T) {
	from := time.Date(2026, 11, 16, 10, 7, 30, 0, time.UTC)
	for expr, want := range map[string]time.Time{
		"*/5 * * * *":   time.Date(2026, 11, 16, 10, 10, 0, 0, time.UTC),
		"0 9 * * *":     time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC),
		"30 10 17 11 *": time.Date(2026, 11, 17, 10, 30, 0, 0, time.UTC),
	} {
		if got, ok := NextCron(expr, from); !ok || !got.Equal(want) {
			t.Errorf("NextCron(%q) = %v, %v; want %v", expr, got, ok, want)
		}
	}
	if _, ok := NextCron("not a cron", from); ok {
		t.Error("an invalid expression has a next run")
	}
}

func transcriptLines(lines ...string) string {
	out := ""
	for _, l := range lines {
		out += l + "\n"
	}
	return out
}

func toolUse(id, name, input string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-11-16T10:00:00Z","message":{"content":[{"type":"tool_use","id":%q,"name":%q,"input":%s}]}}`, id, name, input)
}

func toolResult(id, result string) string {
	return fmt.Sprintf(`{"type":"user","timestamp":"2026-11-16T10:00:01Z","message":{"content":[{"type":"tool_result","tool_use_id":%q,"content":"ok"}]},"toolUseResult":%s}`, id, result)
}

func TestTranscriptSchedules(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sid.jsonl")
	first := transcriptLines(
		`{"type":"user","message":{"content":"hello"}}`,
		toolUse("u1", "Bash", `{"command":"ls"}`),
		toolResult("u1", `{"stdout":"x"}`),
		toolUse("u2", "CronCreate", `{"cron":"*/3 * * * *","prompt":"poll"}`),
		toolResult("u2", `{"id":"c1","recurring":true,"durable":false,"nextFireAt":1795000000000}`),
		toolUse("u3", "CronCreate", `{"cron":"*/5 * * * *","prompt":"gone"}`),
		toolResult("u3", `{"id":"c2","recurring":true}`),
		toolUse("u4", "CronDelete", `{"id":"c2"}`),
		toolResult("u4", `{"id":"c2"}`),
		toolUse("u5", "CronCreate", `{"cron":"bad","prompt":"failed"}`),
		toolResult("u5", `"error"`),
		toolUse("u6", "ScheduleWakeup", `{"delaySeconds":60,"prompt":"again","reason":"wait"}`),
		toolResult("u6", `{"scheduledFor":1795000060000}`),
	)
	if err := os.WriteFile(path, []byte(first), 0o644); err != nil {
		t.Fatal(err)
	}
	calls, offset, err := TranscriptSchedules(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if offset != int64(len(first)) {
		t.Errorf("offset = %d, want %d", offset, len(first))
	}
	var got []string
	for _, c := range calls {
		got = append(got, fmt.Sprintf("%s delete=%v wakeup=%v", c.ID, c.Delete, c.Wakeup))
	}
	want := []string{"c1 delete=false wakeup=false", "c2 delete=false wakeup=false", "c2 delete=true wakeup=false", "u6 delete=false wakeup=true"}
	if !slices.Equal(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}
	if calls[0].Cron != "*/3 * * * *" || calls[0].Prompt != "poll" || !calls[0].Recurring {
		t.Errorf("cron call = %+v", calls[0])
	}

	pendingUse := toolUse("u7", "CronCreate", `{"cron":"* * * * *","prompt":"late"}`)
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	f.WriteString(pendingUse + "\n")
	f.Close()
	calls, held, err := TranscriptSchedules(path, offset)
	if err != nil || len(calls) != 0 || held != offset {
		t.Fatalf("a call without a result: %v, offset %d (want %d), err %v", calls, held, offset, err)
	}
	f, _ = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	f.WriteString(toolResult("u7", `{"id":"c3","recurring":true}`) + "\n")
	f.Close()
	calls, _, _ = TranscriptSchedules(path, held)
	if len(calls) != 1 || calls[0].ID != "c3" {
		t.Errorf("the finished call was not found: %v", calls)
	}
}

func TestTranscriptSchedulesDropsCallsThatNeverGotAResult(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sid.jsonl")
	content := transcriptLines(
		toolUse("u1", "CronCreate", `{"cron":"* * * * *","prompt":"p"}`),
		`{"type":"user","message":{"content":"[Request interrupted by user]"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"ok"}]}}`,
	)
	os.WriteFile(path, []byte(content), 0o644)
	calls, offset, err := TranscriptSchedules(path, 0)
	if err != nil || len(calls) != 0 || offset != int64(len(content)) {
		t.Errorf("calls %v, offset %d (want %d), err %v", calls, offset, len(content), err)
	}
}
