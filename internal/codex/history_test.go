package codex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aapzu/drover/internal/agent"
)

const (
	started  = `{"timestamp":"2026-12-17T10:00:01Z","type":"event_msg","payload":{"type":"task_started"}}`
	complete = `{"timestamp":"2026-12-17T10:00:09Z","type":"event_msg","payload":{"type":"task_complete"}}`
)

func id(n int) string { return fmt.Sprintf("01a2842d-6a7a-7643-a093-%012d", n) }

func typed(text string) string {
	return fmt.Sprintf(`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":%q}]}}}`, text)
}

func instructed(text string) string {
	return fmt.Sprintf(`{"type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":%q}]}}`, text)
}

// addRollout records session n, started in cwd and last written age ago.
func addRollout(t *testing.T, n int, cwd, source string, age time.Duration, lines ...string) string {
	t.Helper()
	dir := filepath.Join(home(), "sessions", "2026", "12", "17")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	first := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q,"source":%s,"git":{"branch":"br-%d"}}}`, id(n), cwd, source, n)
	path := filepath.Join(dir, "rollout-2026-12-17T10-00-00-"+id(n)+".jsonl")
	if err := os.WriteFile(path, []byte(first+"\n"+strings.Join(append(lines, ""), "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
	return path
}

func fakeProcesses(t *testing.T, dirs map[int]string, procs ...process) {
	t.Helper()
	oldList, oldDirs := listProcesses, processDirs
	t.Cleanup(func() { listProcesses, processDirs = oldList, oldDirs })
	listProcesses = func() ([]process, error) { return procs, nil }
	processDirs = func([]process) map[int]string { return dirs }
}

func terminal(pid int, age time.Duration, args ...string) process {
	command, _ := subcommand(args)
	return process{pid: pid, started: time.Now().Add(-age), command: command, args: args}
}

func TestDiscover(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	fakeProcesses(t, nil, terminal(7, time.Minute, "resume", id(5)))
	path := addRollout(t, 1, "/repo", `"cli"`, 1*time.Hour, typed("Fix it\nplease"), complete)
	addRollout(t, 2, "/repo/wt", `"vscode"`, 2*time.Hour, typed("two"), complete)
	addRollout(t, 3, "/repo", `"cli"`, 3*time.Hour, typed("three"), complete)
	addRollout(t, 4, "/repo", `"cli"`, 4*time.Hour, typed("on the board"))
	addRollout(t, 5, "/repo", `"cli"`, 5*time.Hour, typed("old but running"), started)
	addRollout(t, 6, "/repo", `"exec"`, time.Minute, typed("one-shot"))
	addRollout(t, 7, "/repo", `{"subagent":{"other":"guardian"}}`, time.Minute, typed("subagent"))
	addRollout(t, 8, "/repo-other", `"cli"`, time.Minute, typed("elsewhere"))
	addRollout(t, 9, "/repo", `"cli"`, time.Minute)
	index := fmt.Sprintf("{\"id\":%q,\"thread_name\":\"Old name\"}\n{\"id\":%q,\"thread_name\":\"New name\"}\n", id(2), id(2))
	if err := os.WriteFile(filepath.Join(home(), "session_index.jsonl"), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}

	found, more := Discover("/repo", map[string]bool{id(4): true}, 2)
	var got []string
	for _, f := range found {
		got = append(got, f.Title)
	}
	if want := "old but running|Fix it|New name"; strings.Join(got, "|") != want || !more {
		t.Fatalf("found %q, more %v; want %q and more", got, more, want)
	}
	if f := found[0]; !f.Running || !f.Busy || f.PID != 7 {
		t.Errorf("running session = %+v", f)
	}
	if f := found[1]; f.Running || f.SessionID != id(1) || f.FirstPrompt != "Fix it\nplease" || f.Branch != "br-1" || f.TranscriptPath != path {
		t.Errorf("past session = %+v", f)
	}
	if found, more = Discover("/repo", map[string]bool{id(4): true}, 3); len(found) != 4 || more {
		t.Errorf("limit 3: found %d, more %v; want all 4", len(found), more)
	}
}

func TestRunning(t *testing.T) {
	for _, tt := range []struct {
		name  string
		procs []process
		setup func(t *testing.T)
		want  string
	}{
		{"newest session since the terminal started", []process{terminal(1, time.Hour)}, func(t *testing.T) {
			addRollout(t, 1, "/repo", `"cli"`, time.Minute, started)
			addRollout(t, 2, "/repo", `"cli"`, 2*time.Hour, complete)
		}, "1:1:busy"},
		{"nothing written since it started", []process{terminal(1, time.Minute)}, func(t *testing.T) {
			addRollout(t, 1, "/repo", `"cli"`, time.Hour, complete)
		}, ""},
		{"two sessions since it started", []process{terminal(1, time.Hour)}, func(t *testing.T) {
			addRollout(t, 1, "/repo", `"cli"`, time.Minute, complete)
			addRollout(t, 2, "/repo", `"cli"`, 2*time.Minute, complete)
		}, "1:1:idle:guess"},
		{"two terminals", []process{terminal(1, time.Hour), terminal(2, 30*time.Minute)}, func(t *testing.T) {
			addRollout(t, 1, "/repo", `"cli"`, time.Minute, complete)
		}, "1:2:idle:guess"},
		{"resumed by id", []process{terminal(1, time.Minute, "resume", "-m", "x", id(3))}, func(t *testing.T) {
			addRollout(t, 1, "/repo", `"cli"`, 2*time.Minute, complete)
			addRollout(t, 3, "/elsewhere", `"cli"`, time.Hour, complete)
		}, "3:1:idle"},
		{"resumed by id, then switched to another session", []process{terminal(1, time.Hour, "resume", id(3))}, func(t *testing.T) {
			addRollout(t, 1, "/repo", `"cli"`, time.Minute, started)
			addRollout(t, 3, "/repo", `"cli"`, 2*time.Minute, complete)
		}, "1:1:busy:guess,3:1:idle:guess"},
		{"resumed by id next to a new session", []process{terminal(1, time.Hour, "resume", id(3)), terminal(2, time.Hour)}, func(t *testing.T) {
			addRollout(t, 1, "/repo", `"cli"`, time.Minute, started)
			addRollout(t, 3, "/repo", `"cli"`, 2*time.Minute, complete)
		}, "1:2:busy,3:1:idle"},
		{"resumed from the picker", []process{terminal(1, time.Hour, "resume")}, func(t *testing.T) {
			addRollout(t, 1, "/repo", `"cli"`, time.Minute, complete)
		}, "1:1:idle:guess"},
		{"a board's agents", []process{
			terminal(1, time.Hour),
			terminal(2, time.Hour, "resume", "-c", "hooks.Stop=drover hook-env", id(2)),
			terminal(3, time.Hour, "-c", "hooks.Stop=drover hook-env"),
		}, func(t *testing.T) {
			addRollout(t, 1, "/repo", `"cli"`, 3*time.Minute, complete)
			addRollout(t, 2, "/repo", `"cli"`, 2*time.Minute, started)
			addRollout(t, 3, "/repo", `"cli"`, time.Minute, instructed(agent.BoardPrompt("drover", "")), started)
			addRollout(t, 4, "/repo", `"cli"`, time.Minute, instructed(agent.QuickPrompt), started)
			addRollout(t, 5, "/repo", `"cli"`, time.Minute, instructed(agent.AssistantIntro+": cards"), started)
		}, "1:1:idle"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CODEX_HOME", t.TempDir())
			fakeProcesses(t, map[int]string{1: "/repo", 2: "/repo"}, tt.procs...)
			tt.setup(t)
			var got []string
			for sid, l := range Running() {
				entry := fmt.Sprintf("%s:%d:%s", strings.TrimLeft(sid[len(sid)-12:], "0"), l.PID, l.Status)
				if l.Guess {
					entry += ":guess"
				}
				got = append(got, entry)
			}
			slices.Sort(got)
			if strings.Join(got, ",") != tt.want {
				t.Errorf("Running() = %v, want %q", got, tt.want)
			}
		})
	}
}

func TestMidTurn(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	filler := strings.Repeat(`{"type":"response_item","payload":{}}`+"\n", rolloutTail/30)
	for name, tt := range map[string]struct {
		lines []string
		want  bool
	}{
		"started":         {[]string{started}, true},
		"complete":        {[]string{started, complete}, false},
		"aborted":         {[]string{started, strings.Replace(complete, "task_complete", "turn_aborted", 1)}, false},
		"no turn yet":     {nil, false},
		"start long gone": {[]string{started, filler}, true},
	} {
		if got := midTurn(addRollout(t, 1, "/repo", `"cli"`, 0, tt.lines...)); got != tt.want {
			t.Errorf("%s: midTurn = %v", name, got)
		}
	}
}

func TestParseProcesses(t *testing.T) {
	now := time.Now()
	procs := parseProcesses(`  10    01:05 /opt/bin/codex
  11 02:00:00 codex resume `+id(1)+`
  12 1-00:00:01 codex -m gpt fix the exec call
  13    00:01 /x/codex app-server --listen unix://
  14    00:01 codex exec hello
  15    00:01 tmux new-session codex
  16    00:01 vim codex
  17    00:01 codex -m gpt -c a=b exec fix it
  18    00:01 codex remote-control
`, now)
	want := map[int]time.Duration{10: 65 * time.Second, 11: 2 * time.Hour, 12: 24*time.Hour + time.Second}
	if len(procs) != len(want) {
		t.Fatalf("procs = %+v", procs)
	}
	for _, p := range procs {
		if now.Sub(p.started) != want[p.pid] {
			t.Errorf("pid %d started %v ago, want %v", p.pid, now.Sub(p.started), want[p.pid])
		}
	}
	if procs[1].resumes() != id(1) || procs[0].resumes() != "" {
		t.Errorf("resumes = %q, %q", procs[0].resumes(), procs[1].resumes())
	}
}

func TestTerminalAliveWhenProcessesCannotBeListed(t *testing.T) {
	fakeProcesses(t, nil)
	if TerminalAlive(os.Getpid()) {
		t.Error("a process that isn't Codex is alive")
	}
	listProcesses = func() ([]process, error) { return nil, errors.New("no ps") }
	if !TerminalAlive(os.Getpid()) {
		t.Error("a failed ps makes a live process gone")
	}
}

func TestWorkingDirs(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if got := workingDirs([]process{{pid: os.Getpid()}})[os.Getpid()]; got != dir {
		t.Errorf("working dir = %q, want %q", got, dir)
	}
}
