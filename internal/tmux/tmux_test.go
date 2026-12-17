package tmux

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

func waitFor(t *testing.T, name, want string) string {
	t.Helper()
	var out string
	for range 50 {
		out, _, _, _, _ = Capture(name, 0)
		if strings.Contains(out, want) {
			return out
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("pane never showed %q:\n%s", want, out)
	return ""
}

// noServer skips the test where tmux can't run, such as a sandbox that blocks
// tmux's socket. On CI that is a failure, so a broken tmux can't turn the
// whole suite green.
func noServer(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv("CI") != "" {
		t.Fatalf(format, args...)
	}
	t.Skipf(format, args...)
}

// requireTmux skips the test where tmux isn't installed. On CI that is a
// failure too.
func requireTmux(t *testing.T) {
	t.Helper()
	if Available() != nil {
		noServer(t, "tmux not installed")
	}
}

// useSocket gives the test its own tmux server, so one test's server shutting
// down can't break the next test's startup.
func useSocket(t *testing.T) {
	t.Helper()
	requireTmux(t)
	Socket = fmt.Sprintf("kt-tmux-test-%d-%s", os.Getpid(), SafeName(t.Name()))
	t.Cleanup(func() { exec.Command("tmux", "-L", Socket, "kill-server").Run() })
	if err := NewSession("probe", t.TempDir(), []string{"cat"}, nil); err != nil || !Has("probe") {
		noServer(t, "cannot start a tmux server here (%v)", err)
	}
	Kill("probe")
	// Killing the last session shuts the server down asynchronously, and a
	// new-session sent meanwhile fails with "server exited unexpectedly".
	for range 100 {
		if _, err := run("list-sessions"); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	noServer(t, "tmux server did not shut down after the probe")
}

func TestTypingIntoDetachedSession(t *testing.T) {
	useSocket(t)

	name := "typing"
	if err := NewSession(name, t.TempDir(), []string{"cat"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := SendLiteral(name, "hello world"); err != nil {
		t.Fatal(err)
	}
	if err := SendKey(name, "Enter"); err != nil {
		t.Fatal(err)
	}
	if out := waitFor(t, name, "hello world\nhello world"); strings.Count(out, "hello world") != 2 {
		t.Fatalf("cat did not echo the line back:\n%s", out)
	}

	if err := Paste(name, "pasted\n"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, name, "pasted")

	if err := Resize(name, 50, 12); err != nil {
		t.Fatal(err)
	}
	size, err := run("display-message", "-p", "-t", "="+name+":", "#{window_width}x#{window_height}")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(size) != "50x12" {
		t.Fatalf("window is %s, want 50x12", size)
	}
}

func TestResizeWaitsForDetach(t *testing.T) {
	useSocket(t)

	name := "attached"
	if err := NewSession(name, t.TempDir(), []string{"cat"}, nil); err != nil {
		t.Fatal(err)
	}
	size := func() string {
		out, err := run("display-message", "-p", "-t", "="+name+":", "#{window_width}x#{window_height}")
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}

	AttachCommand(name, "")
	defer Detached(name)
	before := size()
	if err := Resize(name, 50, 12); err != nil {
		t.Fatal(err)
	}
	if got := size(); got != before {
		t.Fatalf("attached window was resized from %s to %s", before, got)
	}

	Detached(name)
	if err := Resize(name, 50, 12); err != nil {
		t.Fatal(err)
	}
	if got := size(); got != "50x12" {
		t.Fatalf("window is %s after detach, want 50x12", got)
	}
}

func TestStatusRight(t *testing.T) {
	prefix, suffix := "#[bold]filter: ", "#[nobold] · "+backHint
	cases := []struct{ name, filter, want string }{
		{"empty", "", backHint},
		{"at the limit", strings.Repeat("x", maxStatusFilter), prefix + strings.Repeat("x", maxStatusFilter) + suffix},
		{"over the limit", strings.Repeat("x", maxStatusFilter+1), prefix + strings.Repeat("x", maxStatusFilter-1) + "…" + suffix},
		{"hashes escape after the cut", strings.Repeat("#", 40), prefix + strings.Repeat("##", maxStatusFilter-1) + "…" + suffix},
		{"percents escape after the cut", strings.Repeat("%", 40), prefix + strings.Repeat("%%", maxStatusFilter-1) + "…" + suffix},
		{"style codes stay literal", "#[fg=red]x #", prefix + "##[fg=red]x ##" + suffix},
	}
	for _, c := range cases {
		if got := statusRight(c.filter); got != c.want {
			t.Errorf("%s: statusRight(%q) = %q, want %q", c.name, c.filter, got, c.want)
		}
	}

	for _, filter := range []string{strings.Repeat("ä", 40), strings.Repeat("漢", 40)} {
		got := statusRight(filter)
		shown := strings.TrimSuffix(strings.TrimPrefix(got, prefix), suffix)
		if !utf8.ValidString(got) || ansi.StringWidth(shown) > maxStatusFilter || !strings.HasSuffix(shown, "…") {
			t.Errorf("statusRight(%.4q…) = %q, want valid UTF-8 cut to at most %d cells", filter, got, maxStatusFilter)
		}
	}
}

func TestAttachShowsFilterInStatusBar(t *testing.T) {
	useSocket(t)

	name := "filtered"
	if err := NewSession(name, t.TempDir(), []string{"cat"}, nil); err != nil {
		t.Fatal(err)
	}
	shown := func() string {
		out, err := run("display-message", "-p", "-t", "="+name+":", "#{T:status-right}")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	AttachCommand(name, "#{session_name} #(echo hi) %d")
	Detached(name)
	if got := shown(); !strings.Contains(got, "filter: #{session_name} #(echo hi) %d") || !strings.Contains(got, "Ctrl-q") {
		t.Fatalf("status-right is %q, want the filter and the Ctrl-q hint", got)
	}

	AttachCommand(name, strings.Repeat("x", 100))
	Detached(name)
	if got := shown(); !strings.Contains(got, "filter: xxx") || strings.Contains(got, strings.Repeat("x", maxStatusFilter+1)) || !strings.Contains(got, "Ctrl-q") {
		t.Fatalf("status-right is %q, want the long filter cut short and the Ctrl-q hint kept", got)
	}

	AttachCommand(name, "")
	Detached(name)
	if got := shown(); strings.Contains(got, "filter") || !strings.Contains(got, "Ctrl-q") {
		t.Fatalf("status-right is %q after clearing the filter, want the default", got)
	}
}

func TestCaptureReturnsHistory(t *testing.T) {
	useSocket(t)

	name := "history"
	if err := NewSession(name, t.TempDir(), []string{"sh", "-c", "seq 1 100; cat"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := Resize(name, 40, 10); err != nil {
		t.Fatal(err)
	}
	waitFor(t, name, "100")
	out, history, _, _, err := Capture(name, 30)
	if err != nil {
		t.Fatal(err)
	}
	if history < 30 {
		t.Fatalf("history is %d lines, want at least 30", history)
	}
	if rows := strings.Count(out, "\n"); rows != 40 {
		t.Fatalf("got %d rows, want 30 of history plus 10 on screen:\n%s", rows, out)
	}
}

func TestCaptureReturnsCursorWithinCapturedLines(t *testing.T) {
	if Available() != nil {
		t.Skip("tmux not installed")
	}
	useSocket(t)

	name := "cursor"
	if err := NewSession(name, t.TempDir(), []string{"sh", "-c", "seq 1 100; printf hi; cat"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := Resize(name, 40, 10); err != nil {
		t.Fatal(err)
	}
	waitFor(t, name, "hi")
	for _, scrollback := range []int{0, 30, 500} {
		out, _, _, cur, err := Capture(name, scrollback)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		if !cur.Visible || cur.X != 2 || cur.Line >= len(lines) || ansi.Strip(lines[cur.Line]) != "hi" {
			t.Fatalf("scrollback %d: cursor %+v, want it visible after the \"hi\" line of %q", scrollback, cur, lines)
		}
	}
}

func TestCaptureSizedResizesOnce(t *testing.T) {
	useSocket(t)

	name := "sized"
	if err := NewSession(name, t.TempDir(), []string{"sh", "-c", "seq 1 100; cat"}, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, name, "100")
	for range 2 {
		out, history, _, _, err := CaptureSized(name, 40, 10, 30)
		if err != nil {
			t.Fatal(err)
		}
		if rows := strings.Count(out, "\n"); rows != 10+min(30, history) {
			t.Fatalf("got %d rows for %d lines of history, want 30 of it plus 10 on screen:\n%s", rows, history, out)
		}
		if size, err := run("display-message", "-p", "-t", "="+name+":", "#{window_width}x#{window_height}"); err != nil || strings.TrimSpace(size) != "40x10" {
			t.Fatalf("window is %q (err %v), want 40x10", size, err)
		}
	}
}

func TestCaptureSizedLeavesAttachedSessionAlone(t *testing.T) {
	useSocket(t)

	name := "attached-sized"
	if err := NewSession(name, t.TempDir(), []string{"sh", "-c", "echo ready; cat"}, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, name, "ready")
	attachedMu.Lock()
	attached[name] = true
	attachedMu.Unlock()
	t.Cleanup(func() {
		attachedMu.Lock()
		delete(attached, name)
		attachedMu.Unlock()
	})
	if _, _, _, _, err := CaptureSized(name, 40, 10, 0); err != nil {
		t.Fatal(err)
	}
	size, err := run("display-message", "-p", "-t", "="+name+":", "#{window_width}x#{window_height}")
	if err != nil || strings.TrimSpace(size) == "40x10" {
		t.Fatalf("window is %q (err %v), want it left at its own size", size, err)
	}
}

func TestCaptureMissingSessionFails(t *testing.T) {
	useSocket(t)

	if out, _, _, _, err := CaptureSized("nope", 40, 10, 0); err == nil || out != "" {
		t.Fatalf("got %q, %v; want an error and no output", out, err)
	}
}

func TestCaptureReportsMouseTracking(t *testing.T) {
	useSocket(t)

	cases := []struct {
		name, setup string
		want        bool
	}{
		{"mouse-sgr", `\033[?1000h\033[?1006h`, true},
		{"mouse-no-sgr", `\033[?1000h`, false},
		{"mouse-off", ``, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			script := fmt.Sprintf(`printf '%s'; echo ready; cat`, c.setup)
			if err := NewSession(c.name, t.TempDir(), []string{"sh", "-c", script}, nil); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { Kill(c.name) })
			waitFor(t, c.name, "ready")
			if _, _, mouse, _, err := Capture(c.name, 0); err != nil || mouse != c.want {
				t.Fatalf("mouse is %v (err %v), want %v", mouse, err, c.want)
			}
		})
	}
}

func TestPaneOfFindsPaneByAncestor(t *testing.T) {
	requireTmux(t)
	socket := fmt.Sprintf("kt-tmux-user-%d", os.Getpid())
	UserServer = []string{"-L", socket, "-f", "/dev/null"}
	t.Cleanup(func() {
		UserServer = nil
		exec.Command("tmux", "-L", socket, "kill-server").Run()
	})
	if err := userCommand("new-session", "-d", "--", "sh", "-c", "sleep 60; true").Run(); err != nil {
		noServer(t, "cannot start a tmux server here: %v", err)
	}
	out, err := userCommand("list-panes", "-a", "-F", "#{pane_pid} #{pane_id}").Output()
	if err != nil {
		noServer(t, "cannot reach the tmux server here: %v", err)
	}
	var shell int
	var want string
	fmt.Sscan(string(out), &shell, &want)
	var child int
	for range 50 {
		out, _ := exec.Command("pgrep", "-P", fmt.Sprint(shell)).Output()
		if fmt.Sscan(string(out), &child); child != 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if child == 0 {
		t.Fatal("the pane's sleep never started")
	}
	for _, pid := range []int{shell, child} {
		if got, ok := PaneOf(pid); !ok || got != want {
			t.Errorf("PaneOf(%d) = %q, %v; want %q", pid, got, ok, want)
		}
	}
	if _, ok := PaneOf(os.Getpid()); ok {
		t.Error("a process outside the server matched a pane")
	}
}

func TestCommandEscapesTrailingSemicolonsAndDropsTmuxEnv(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-1/default,1,0")
	t.Setenv("TMUX_PANE", "%1")
	t.Setenv("KEEP_ME", "yes")
	cmd := command("send-keys", "a;", "b", ";")
	args := strings.Join(cmd.Args[1:], " ")
	if !strings.HasPrefix(args, "-L "+Socket+" -f ") || !strings.HasSuffix(args, `send-keys a\; b \;`) {
		t.Errorf("args = %q", args)
	}
	if !strings.Contains(strings.Join(cmd.Env, "\n"), "KEEP_ME=yes") {
		t.Error("the rest of the environment was dropped")
	}
}

func TestWithoutTmuxEnv(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-1/default,1,0")
	t.Setenv("TMUX_PANE", "%1")
	t.Setenv("TMUX_PLUGIN_MANAGER_PATH", "/plugins")
	env := strings.Join(withoutTmuxEnv(), "\n")
	for _, gone := range []string{"TMUX=", "TMUX_PANE="} {
		if strings.Contains("\n"+env, "\n"+gone) {
			t.Errorf("%s survived", gone)
		}
	}
	if !strings.Contains(env, "TMUX_PLUGIN_MANAGER_PATH=/plugins") {
		t.Error("an unrelated TMUX_ variable was dropped")
	}
}

func TestEnsureConfWritesAndRepairsTheConfig(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("HOME", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	path := ensureConf()
	if got, _ := os.ReadFile(path); string(got) != conf {
		t.Fatalf("conf = %q", got)
	}
	if err := os.WriteFile(path, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ensureConf() != path {
		t.Error("the config path moved")
	}
	if got, _ := os.ReadFile(path); string(got) != conf {
		t.Errorf("stale conf kept: %q", got)
	}
}

func TestAttachPaneCommand(t *testing.T) {
	old := UserServer
	t.Cleanup(func() { UserServer = old })
	UserServer = []string{"-L", "mine"}
	for _, tc := range []struct{ tmuxEnv, show string }{
		{"", "attach-session"},
		{"/tmp/tmux-1/default,1,0", "switch-client"},
	} {
		t.Setenv("TMUX", tc.tmuxEnv)
		cmd := AttachPaneCommand("%3")
		want := "-L mine select-window -t %3 ; select-pane -t %3 ; " + tc.show + " -t %3"
		if got := strings.Join(cmd.Args[1:], " "); got != want {
			t.Errorf("TMUX=%q: args = %q, want %q", tc.tmuxEnv, got, want)
		}
	}
}

func TestListStopAndKill(t *testing.T) {
	useSocket(t)

	if got := List(); len(got) != 0 {
		t.Errorf("List on a server that isn't running = %v", got)
	}
	for _, name := range []string{"one", "two"} {
		if err := NewSession(name, t.TempDir(), []string{"cat"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := List(); len(got) != 2 || !got["one"] || !got["two"] {
		t.Errorf("List = %v", got)
	}

	Stop("one")
	if Has("one") {
		t.Error("Stop left the session running")
	}
	Stop("one")
	if err := Kill("one"); err != nil {
		t.Errorf("killing a missing session: %v", err)
	}
	if err := Kill("two"); err != nil || Has("two") {
		t.Errorf("Kill = %v, still there: %v", err, Has("two"))
	}
}

func TestStopKillsAnAgentThatIgnoresInterrupt(t *testing.T) {
	useSocket(t)

	if err := NewSession("stubborn", t.TempDir(), []string{"sh", "-c", "trap '' INT; while :; do sleep 1; done"}, nil); err != nil {
		t.Fatal(err)
	}
	Stop("stubborn")
	if Has("stubborn") {
		t.Error("Stop left the session running")
	}
}

func waitGone(t *testing.T, name string) {
	t.Helper()
	for range 100 {
		if !exists(name) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("%s was kept", name)
}

func waitDead(t *testing.T, name string) Exit {
	t.Helper()
	for range 100 {
		if x, ok := Died(name); ok {
			return x
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s never died", name)
	return Exit{}
}

func TestAgentSessionKeepsWhyItFailedUntilKilled(t *testing.T) {
	useSocket(t)

	for name, tc := range map[string]struct {
		script string
		want   Exit
	}{
		"exit status": {"echo oops; sleep 0.3; exit 3", Exit{Status: 3, Output: []string{"oops"}}},
		"signal":      {"echo one; echo two; echo three; echo four; sleep 0.3; kill -9 $$", Exit{Signal: "kill", Output: []string{"two", "three", "four"}}},
	} {
		t.Run(name, func(t *testing.T) {
			sess := SafeName(name)
			if err := NewAgentSession(sess, t.TempDir(), []string{"sh", "-c", tc.script}, nil); err != nil {
				t.Fatal(err)
			}
			got := waitDead(t, sess)
			if got.Status != tc.want.Status || got.Signal != tc.want.Signal || !slices.Equal(got.Output, tc.want.Output) {
				t.Errorf("Died = %#v, want %#v", got, tc.want)
			}
			if Has(sess) || List()[sess] {
				t.Error("a dead session is reported as running")
			}
			if err := Kill(sess); err != nil {
				t.Fatal(err)
			}
			if _, ok := Died(sess); ok || exists(sess) {
				t.Error("Kill left the dead session")
			}
		})
	}
}

func TestAgentSessionThatSucceedsOrIsStoppedLeavesNothing(t *testing.T) {
	useSocket(t)

	if err := NewAgentSession("busy", t.TempDir(), []string{"cat"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := NewAgentSession("ok", t.TempDir(), []string{"sh", "-c", "exit 0"}, nil); err != nil {
		t.Fatal(err)
	}
	waitGone(t, "ok")
	if _, ok := Died("busy"); ok || !Has("busy") {
		t.Error("a running session is reported dead")
	}
	Stop("busy")
	if exists("busy") {
		t.Error("Stop left the session")
	}
}

func TestPlainSessionDoesNotOutliveAFailure(t *testing.T) {
	useSocket(t)

	if err := NewSession("shell", t.TempDir(), []string{"sh", "-c", "exit 1"}, nil); err != nil {
		t.Fatal(err)
	}
	waitGone(t, "shell")
}

func TestAgentSessionKeepsTrailingSemicolons(t *testing.T) {
	useSocket(t)

	script := "echo foo=$FOO arg=$1; sleep 0.3; exit 1"
	if err := NewAgentSession("semi", t.TempDir(), []string{"sh", "-c", script, "sh", "b;"}, map[string]string{"FOO": "a;"}); err != nil {
		t.Fatal(err)
	}
	if got := waitDead(t, "semi").Output; !slices.Equal(got, []string{"foo=a; arg=b;"}) {
		t.Errorf("output = %q", got)
	}
}

func TestAgentSessionFailsOnADuplicateName(t *testing.T) {
	useSocket(t)

	if err := NewAgentSession("twice", t.TempDir(), []string{"cat"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := NewAgentSession("twice", t.TempDir(), []string{"cat"}, nil); err == nil {
		t.Error("a second session with the same name started")
	}
}

func TestAgentSessionRestartsOverADeadOne(t *testing.T) {
	useSocket(t)

	if err := NewAgentSession("again", t.TempDir(), []string{"sh", "-c", "exit 1"}, nil); err != nil {
		t.Fatal(err)
	}
	waitDead(t, "again")
	if err := Kill("again"); err != nil {
		t.Fatal(err)
	}
	if err := NewAgentSession("again", t.TempDir(), []string{"cat"}, nil); err != nil || !Has("again") {
		t.Errorf("restart = %v, running: %v", err, Has("again"))
	}
}

func TestPanesSplitsRunningFromDead(t *testing.T) {
	useSocket(t)

	if err := NewAgentSession("busy", t.TempDir(), []string{"cat"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := NewAgentSession("dead", t.TempDir(), []string{"sh", "-c", "exit 1"}, nil); err != nil {
		t.Fatal(err)
	}
	waitDead(t, "dead")
	live, dead := Panes()
	if len(live) != 1 || !live["busy"] || len(dead) != 1 || !dead["dead"] {
		t.Errorf("live %v, dead %v", live, dead)
	}
}

func TestStopKillsADeadSession(t *testing.T) {
	useSocket(t)

	if err := NewAgentSession("dead", t.TempDir(), []string{"sh", "-c", "exit 1"}, nil); err != nil {
		t.Fatal(err)
	}
	waitDead(t, "dead")
	Stop("dead")
	waitGone(t, "dead")
}

func TestSignalName(t *testing.T) {
	for sig, want := range map[string]string{"9": "kill", "15": "term", "kill": "kill", "37": "37", "": ""} {
		if got := signalName(sig); got != want {
			t.Errorf("signalName(%q) = %q, want %q", sig, got, want)
		}
	}
}

func TestExitString(t *testing.T) {
	for _, tc := range []struct {
		exit Exit
		want string
	}{
		{Exit{Status: 1}, "exit status 1"},
		{Exit{Signal: "kill"}, "killed by SIGKILL"},
		{Exit{Signal: "37"}, "killed by signal 37"},
		{Exit{Status: 2, Output: []string{"a", "b"}}, "exit status 2, last output: a | b"},
	} {
		if got := tc.exit.String(); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.exit, got, tc.want)
		}
	}
}

func TestSendTextAndScreen(t *testing.T) {
	useSocket(t)

	name := "send"
	if err := NewSession(name, t.TempDir(), []string{"sh", "-c", "stty -icanon -echo; cat"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := SendText(name, "short line"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, name, "short line\n")
	if err := SendText(name, "first\nsecond"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, name, "first\nsecond")
	screen, err := Screen(name)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(screen, "short line") || strings.Contains(screen, "\x1b") {
		t.Errorf("Screen = %q", screen)
	}
	if _, err := Screen("missing"); err == nil {
		t.Error("Screen of a missing session is not an error")
	}
	if err := SendText("missing", "x"); err == nil {
		t.Error("SendText to a missing session is not an error")
	}
	if err := SendText("missing", strings.Repeat("x", 300)); err == nil {
		t.Error("pasting into a missing session is not an error")
	}
}

func TestSendTextWaitsForRawInput(t *testing.T) {
	useSocket(t)

	name := "late"
	if err := NewSession(name, t.TempDir(), []string{"sh", "-c", "sleep 1; stty raw -echo; head -c 3 | od -c; sleep 5"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := SendText(name, "go"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, name, `g   o  \r`)
}

func TestSendTextWaitsForTheEchoBeforeEnter(t *testing.T) {
	useSocket(t)

	name := "echo"
	if err := NewSession(name, t.TempDir(), []string{"sh", "-c", "stty -icanon -echo; echo ready; sleep 2; cat"}, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, name, "ready")
	start := time.Now()
	if err := SendText(name, "abcd"); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < 1500*time.Millisecond {
		t.Errorf("Enter went after %v, before the agent showed the text", took)
	}
	waitFor(t, name, "abcd\n")
}

func TestNewSessionStartsInDirWithEnv(t *testing.T) {
	useSocket(t)

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	script := `echo "dir=$(pwd) foo=$FOO"; cat`
	if err := NewSession("env", dir, []string{"sh", "-c", script}, map[string]string{"FOO": "bar baz"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "env", "dir="+dir+" foo=bar baz")
}

func TestSessionNamesMatchExactly(t *testing.T) {
	useSocket(t)

	if err := NewSession("one-two", t.TempDir(), []string{"cat"}, nil); err != nil {
		t.Fatal(err)
	}
	if Has("one") {
		t.Error("Has(one) matched the session one-two")
	}
	Stop("one")
	if err := Kill("one"); err != nil {
		t.Errorf("killing a session that doesn't exist: %v", err)
	}
	if !Has("one-two") {
		t.Error("stopping or killing one took one-two down with it")
	}
}

func TestSendLiteralTypesKeyNamesAndFlagsAsText(t *testing.T) {
	useSocket(t)

	if err := NewSession("literal", t.TempDir(), []string{"cat"}, nil); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"-n", "Enter", "C-c"} {
		if err := SendLiteral("literal", text); err != nil {
			t.Fatalf("SendLiteral(%q): %v", text, err)
		}
		if err := SendKey("literal", "Enter"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "literal", text+"\n"+text)
	}
	if !Has("literal") {
		t.Error("typing the text C-c interrupted the session")
	}
}

func TestSendKeyInterrupts(t *testing.T) {
	useSocket(t)

	if err := NewSession("interrupt", t.TempDir(), []string{"cat"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := SendKey("interrupt", "C-c"); err != nil {
		t.Fatal(err)
	}
	for range 50 {
		if !Has("interrupt") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("C-c did not end cat")
}

func TestSendTextPastesWhatCouldSubmitEarly(t *testing.T) {
	useSocket(t)

	const bracketedPasteStart = "^[[200~"
	script := `stty -icanon -echo; printf '\033[?2004h'; echo ready; cat -v`
	for _, c := range []struct {
		name, text string
		pasted     bool
	}{
		{"a short line is typed", "short line", false},
		{"several lines are pasted", "first\nsecond", true},
		{"a long line is pasted", strings.Repeat("a", 210), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			name := SafeName(c.name)
			if err := NewSession(name, t.TempDir(), []string{"sh", "-c", script}, nil); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { Kill(name) })
			waitFor(t, name, "ready")
			if err := SendText(name, c.text); err != nil {
				t.Fatal(err)
			}
			if c.pasted {
				waitFor(t, name, bracketedPasteStart)
				return
			}
			out := waitFor(t, name, "ready\n"+c.text+"\n")
			if strings.Contains(out, bracketedPasteStart) {
				t.Errorf("a short single line was pasted:\n%s", out)
			}
		})
	}
}

func TestCaptureRejectsOutputItCannotParse(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\necho not-a-size\n"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	if out, _, _, _, err := Capture("x", 0); err == nil || out != "" || !strings.Contains(err.Error(), "unexpected output") {
		t.Errorf("Capture = %q, %v; want an error and no output", out, err)
	}
}

func TestWaitStable(t *testing.T) {
	if Available() != nil {
		t.Skip("tmux not installed")
	}
	useSocket(t)

	name := "stable"
	if err := NewSession(name, t.TempDir(), []string{"sh", "-c", "echo first; for i in 1 2 3 4 5 6; do sleep 0.1; echo $i; done; echo second; sleep 30"}, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, name, "first")
	start := time.Now()
	if err := WaitStable(name, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < 600*time.Millisecond {
		t.Errorf("returned after %v while the screen was about to change", time.Since(start))
	}
	if screen, _ := Screen(name); !strings.Contains(screen, "second") {
		t.Errorf("returned before the screen settled:\n%s", screen)
	}
	if err := WaitStable("missing", time.Second); err == nil {
		t.Error("WaitStable on a missing session is not an error")
	}
}

func TestNewSessionRefusesMissingDir(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	if err := NewSession("gone", gone, []string{"cat"}, nil); err == nil {
		t.Error("NewSession in a missing directory: no error")
	}
	if err := NewAgentSession("gone", gone, []string{"cat"}, nil); err == nil {
		t.Error("NewAgentSession in a missing directory: no error")
	}
}
