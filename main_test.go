package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func realPath(t *testing.T, path string) string {
	t.Helper()
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProjectRoot(t *testing.T) {
	repo := realPath(t, t.TempDir())
	git(t, repo, "init", "-b", "main")
	git(t, repo, "commit", "--allow-empty", "-m", "init")
	sub := filepath.Join(repo, "a", "b")
	os.MkdirAll(sub, 0o755)
	worktree := filepath.Join(realPath(t, t.TempDir()), "wt")
	git(t, repo, "worktree", "add", "-b", "feature", worktree)
	plain := realPath(t, t.TempDir())

	for name, tc := range map[string]struct{ dir, want string }{
		"repo root":        {repo, repo},
		"subdirectory":     {sub, repo},
		"linked worktree":  {worktree, repo},
		"outside any repo": {plain, plain},
	} {
		got, err := projectRoot(tc.dir)
		if err != nil || got != tc.want {
			t.Errorf("%s: projectRoot = %q, %v, want %q", name, got, err, tc.want)
		}
	}
	file := filepath.Join(plain, "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(plain, "gone"), file} {
		if got, err := projectRoot(dir); err == nil {
			t.Errorf("projectRoot(%s) = %q, want an error", dir, got)
		}
	}

	t.Chdir(sub)
	if got, err := projectRoot("."); err != nil || got != repo {
		t.Errorf("projectRoot(.) from a subdirectory = %q, %v, want %q", got, err, repo)
	}
}

func TestBoardDir(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		want    string
		wantErr bool
	}{
		{args: nil, want: "."},
		{args: []string{"some-dir"}, want: "some-dir"},
		{args: []string{"-x"}, wantErr: true},
		{args: []string{"some-dir", "--profile", "review"}, wantErr: true},
	} {
		got, err := boardDir(tc.args)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("boardDir(%v) = %q, %v", tc.args, got, err)
		}
	}
}

func TestRunNeedsTmuxAndClaude(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if err := run(t.TempDir()); err == nil || !strings.Contains(err.Error(), "tmux is required") {
		t.Errorf("run without tmux = %v", err)
	}
	os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\n"), 0o755)
	if err := run(t.TempDir()); err == nil || !strings.Contains(err.Error(), "claude CLI must be on PATH") {
		t.Errorf("run without claude = %v", err)
	}
}

// TestMainProcess is main run in a child process, since main exits on errors.
func TestMainProcess(t *testing.T) {
	args, ok := os.LookupEnv("DROVER_TEST_ARGS")
	if !ok {
		t.Skip("only runs as a child of runMain")
	}
	os.Args = append([]string{"drover"}, strings.Fields(args)...)
	main()
}

func runMain(t *testing.T, args string) (stdout, stderr string, exit int) {
	t.Helper()
	return runMainIn(t, t.TempDir(), args, "")
}

func runMainIn(t *testing.T, dir, args, stdin string, env ...string) (stdout, stderr string, exit int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestMainProcess$")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = []string{"DROVER_TEST_ARGS=" + args, "XDG_STATE_HOME=" + t.TempDir(), "XDG_CONFIG_HOME=" + t.TempDir(), "PATH=" + t.TempDir()}
	cmd.Env = append(cmd.Env, env...)
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("drover %s still running after 30s", args)
	}
	if ee, ok := err.(*exec.ExitError); ok {
		exit = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return out.String(), errOut.String(), exit
}

func TestMainDispatch(t *testing.T) {
	for name, tc := range map[string]struct {
		args       string
		exit       int
		out, errIn string
	}{
		"help word":                   {"help", 0, "Usage:", ""},
		"short help":                  {"-h", 0, "drover ask", ""},
		"long help":                   {"--help", 0, "Change the board from outside it", ""},
		"hook without a file":         {"hook", 0, "", ""},
		"update on a dev build":       {"update", 1, "", "development build"},
		"cli command error":           {"move 1 nowhere", 1, "", `drover: unknown column "nowhere"`},
		"a directory opens the board": {"..", 1, "", "drover: tmux is required"},
		"a missing directory":         {"some-dir", 1, "", "some-dir: no such file or directory"},
		"an unknown flag":             {"-x review", 1, "", `drover: unknown flag "-x"`},
		"no arguments open the board": {"", 1, "", "drover: tmux is required"},
	} {
		t.Run(name, func(t *testing.T) {
			out, errOut, exit := runMain(t, tc.args)
			if exit != tc.exit || !strings.Contains(out, tc.out) || !strings.Contains(errOut, tc.errIn) {
				t.Errorf("exit = %d, stdout = %q, stderr = %q", exit, out, errOut)
			}
		})
	}
}

func TestMainPrintsTheVersion(t *testing.T) {
	want := "drover " + buildVersion() + "\n"
	for _, arg := range []string{"version", "--version", "-v"} {
		if out, _, exit := runMain(t, arg); exit != 0 || !strings.Contains(out, want) {
			t.Errorf("drover %s: exit = %d, stdout = %q, want it to contain %q", arg, exit, out, want)
		}
	}
}

func TestHookRecordsTheEventFromStdin(t *testing.T) {
	dir := t.TempDir()
	events := filepath.Join(dir, "events.jsonl")

	runMainIn(t, dir, "hook "+events, "{\n  \"hook_event_name\": \"Stop\",\n  \"session_id\": \"s1\"\n}\n")
	runMainIn(t, dir, "hook "+events, `{"hook_event_name":"UserPromptSubmit"}`)

	data, err := os.ReadFile(events)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"hook_event_name":"Stop","session_id":"s1"}` + "\n" + `{"hook_event_name":"UserPromptSubmit"}` + "\n"
	if string(data) != want {
		t.Errorf("events file = %q, want one compact line per event: %q", data, want)
	}
}

func TestHookEnvRecordsTheEventFromStdin(t *testing.T) {
	dir := t.TempDir()
	events := filepath.Join(dir, "events.jsonl")
	runMainIn(t, dir, "hook-env", "{\n  \"hook_event_name\": \"Stop\"\n}\n", "DROVER_EVENTS="+events)
	if data, _ := os.ReadFile(events); string(data) != `{"hook_event_name":"Stop"}`+"\n" {
		t.Errorf("events file = %q, want the event from stdin", data)
	}

	other := t.TempDir()
	if out, errOut, exit := runMainIn(t, other, "hook-env", `{"hook_event_name":"Stop"}`); exit != 0 || errOut != "" {
		t.Errorf("without DROVER_EVENTS: exit = %d, stdout = %q, stderr = %q, want a silent success", exit, out, errOut)
	}
	if entries, _ := os.ReadDir(other); len(entries) != 0 {
		t.Errorf("hook-env outside a drover agent left %d files behind", len(entries))
	}
}

func TestHookIgnoresWhatItCannotRecord(t *testing.T) {
	dir := t.TempDir()
	for name, args := range map[string]struct{ args, stdin string }{
		"not JSON":            {"hook events.jsonl", "not json"},
		"two arguments":       {"hook events.jsonl extra", `{"hook_event_name":"Stop"}`},
		"gate with arguments": {"hook-gate a b", ""},
	} {
		if out, errOut, exit := runMainIn(t, dir, args.args, args.stdin); exit != 0 || errOut != "" {
			t.Errorf("%s: exit = %d, stdout = %q, stderr = %q, want a silent success", name, exit, out, errOut)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("hooks that cannot record left %d files behind", len(entries))
	}
}

func TestHookGateReturnsAtOnceWithoutAGate(t *testing.T) {
	start := time.Now()
	if _, errOut, exit := runMainIn(t, t.TempDir(), "hook-gate "+filepath.Join(t.TempDir(), "gate"), ""); exit != 0 || errOut != "" {
		t.Errorf("exit = %d, stderr = %q", exit, errOut)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("hook-gate held the agent for %s though no gate was open", d)
	}
}

func TestSelectProfile(t *testing.T) {
	for _, tc := range []struct {
		args, want []string
		env        string
		profile    string
		wantErr    bool
	}{
		{args: []string{"list"}, want: []string{"list"}, env: "review", profile: "review"},
		{args: []string{"--profile", "other"}, want: []string{}, env: "review", profile: "other"},
		{args: []string{"list"}, env: "Bad", wantErr: true},
		{args: []string{"list"}, want: []string{"list"}},
		{args: []string{"--profile", "review", "list"}, want: []string{"list"}, profile: "review"},
		{args: []string{"--profile=review"}, want: []string{}, profile: "review"},
		{args: []string{"--profile"}, wantErr: true},
		{args: []string{"--profile="}, wantErr: true},
		{args: []string{"--profile", "../x"}, wantErr: true},
		{args: []string{"-p", "review", "list"}, want: []string{"list"}, profile: "review"},
		{args: []string{"-p=review"}, want: []string{}, profile: "review"},
		{args: []string{"-p"}, wantErr: true},
		{args: []string{"-p="}, wantErr: true},
		{args: []string{"--profile-x", "list"}, want: []string{"--profile-x", "list"}},
		{args: []string{"list", "--profile", "review", "--json"}, want: []string{"list", "--json"}, profile: "review"},
		{args: []string{"move", "3", "Done", "--profile=review"}, want: []string{"move", "3", "Done"}, profile: "review"},
		{args: []string{"list", "--profile", "other"}, want: []string{"list"}, env: "review", profile: "other"},
		{args: []string{"-p", "review", "list", "--profile", "review"}, want: []string{"list"}, profile: "review"},
		{args: []string{"-p", "review", "list", "--profile", "other"}, wantErr: true},
		{args: []string{"add", "t", "-p", "prompt"}, want: []string{"add", "t", "-p", "prompt"}},
		{args: []string{"add", "--", "--profile", "x"}, want: []string{"add", "--", "--profile", "x"}},
		{args: []string{"add", "--", "--profile=x"}, want: []string{"add", "--", "--profile=x"}},
		{args: []string{"add", "--", "title", "--profile", "review"}, want: []string{"add", "--", "title"}, profile: "review"},
		{args: []string{"list", "--profile"}, wantErr: true},
		{args: []string{"edit", "3", "--title", "--profile"}, wantErr: true},
		{args: []string{"list", "--profile", "Bad"}, wantErr: true},
		{args: []string{"ask", "what", "does", "--profile", "do"}, want: []string{"ask", "what", "does", "--profile", "do"}},
		{args: []string{"proj", "--profile", "review"}, want: []string{"proj", "--profile", "review"}},
	} {
		t.Setenv("DROVER_PROFILE", tc.env)
		got, err := selectProfile(tc.args)
		if (err != nil) != tc.wantErr {
			t.Errorf("%v: err = %v", tc.args, err)
			continue
		}
		if !tc.wantErr && (!slices.Equal(got, tc.want) || os.Getenv("DROVER_PROFILE") != tc.profile) {
			t.Errorf("%v: args %v, profile %q", tc.args, got, os.Getenv("DROVER_PROFILE"))
		}
	}
}
