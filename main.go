// Command drover is a terminal kanban board for coding agents: drag a card,
// an agent starts.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"

	"github.com/aapzu/drover/internal/agent"
	"github.com/aapzu/drover/internal/assistant"
	"github.com/aapzu/drover/internal/codex"
	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/gitx"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/inbox"
	"github.com/aapzu/drover/internal/store"
	"github.com/aapzu/drover/internal/tmux"
	"github.com/aapzu/drover/internal/ui"
)

const usage = `drover: a kanban board for AI coding agents, in your terminal.

Usage:
  drover [project-dir]          open the board for a git repository (default: .)
  drover --profile <name> ...   use a second board for the same repository, seeded
                                with the main board's settings (also -p <name>, or set
                                DROVER_PROFILE); --profile <name> can also follow
                                a command, as in drover list --profile <name>
  drover version                print the version (also --version, -v)
  drover update [--check]       install the latest release (--check only looks)
  drover hook <file>            internal: record a Claude Code hook event
  drover hook-gate <file>       internal: hold an approved plan until its worktree is ready

The board and settings are read from $XDG_CONFIG_HOME/drover/config.json
(default ~/.config/drover/config.json) and the repo's config.json in its state
directory. Agents run in tmux and keep running after you quit.

` + cliUsage

func main() {
	args, err := selectProfile(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "drover:", err)
		os.Exit(1)
	}
	if len(args) > 0 && args[0] == "hook" {
		if len(args) == 2 {
			agent.RecordHook(args[1], os.Stdin)
		}
		return
	}
	if len(args) > 0 && args[0] == "hook-env" {
		codex.RecordEnvHook(os.Stdin)
		return
	}
	if len(args) > 0 && args[0] == "hook-gate-env" {
		codex.WaitPlanGateHook(os.Stdin)
		return
	}
	if len(args) > 0 && args[0] == "hook-gate" {
		if len(args) == 2 {
			agent.WaitPlanGate(args[1])
		}
		return
	}
	assistant.Docs = helpDocs()
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Print(usage)
		return
	}
	if len(args) > 0 && (args[0] == "version" || args[0] == "--version" || args[0] == "-v") {
		fmt.Println("drover", buildVersion())
		return
	}
	if len(args) > 0 && args[0] == "update" {
		if err := cmdUpdate(args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "drover:", err)
			os.Exit(1)
		}
		return
	}
	if len(args) > 0 {
		if cmd, ok := cliCommands[args[0]]; ok {
			root, err := projectRoot(".")
			if err == nil {
				err = migrateConfig(root)
			}
			if err == nil {
				err = cmd(root, args[1:])
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "drover:", err)
				os.Exit(1)
			}
			return
		}
	}
	dir, err := boardDir(args)
	if err == nil {
		err = run(dir)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "drover:", err)
		os.Exit(1)
	}
}

// startProfile writes a CPU profile to cpuPath, and the allocations made, to
// memPath, until the returned func is called; an empty path skips that profile.
func startProfile(cpuPath, memPath string) (func(), error) {
	stop := func() {}
	if cpuPath != "" {
		f, err := os.Create(cpuPath)
		if err != nil {
			return nil, fmt.Errorf("DROVER_PPROF: %w", err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			f.Close()
			return nil, fmt.Errorf("DROVER_PPROF: %w", err)
		}
		stop = func() { pprof.StopCPUProfile(); f.Close() }
	}
	if memPath != "" {
		f, err := os.Create(memPath)
		if err != nil {
			stop()
			return nil, fmt.Errorf("DROVER_MEMPROFILE: %w", err)
		}
		stopCPU := stop
		stop = func() {
			stopCPU()
			runtime.GC()
			pprof.Lookup("allocs").WriteTo(f, 0)
			f.Close()
		}
	}
	return stop, nil
}

const alreadyOpen = "drover is already open for this project"

// holdBoard holds the project's board, offering on a terminal to close a
// board already open for it.
func holdBoard(root string) (release func(), err error) {
	if release, ok := inbox.Hold(root); ok {
		return release, nil
	}
	refused := errors.New(alreadyOpen + "; switch to that window or close it first")
	pid, ok := inbox.Holder(root)
	if !ok {
		return nil, refused
	}
	out, _ := exec.Command("ps", "-o", "tty=,comm=", "-p", strconv.Itoa(pid)).Output()
	tty, comm, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	if filepath.Base(strings.TrimSpace(comm)) != "drover" {
		return nil, refused
	}
	if !term.IsTerminal(os.Stdin.Fd()) {
		return nil, fmt.Errorf("%s (pid %d, %s); switch to it, or close it with kill -HUP %d", alreadyOpen, pid, tty, pid)
	}
	fmt.Printf("%s (pid %d, %s). Close it and open here? [y/N] ", alreadyOpen, pid, tty)
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if !strings.EqualFold(strings.TrimSpace(answer), "y") {
		return nil, errors.New(alreadyOpen)
	}
	if err := syscall.Kill(pid, syscall.SIGHUP); err != nil {
		return nil, fmt.Errorf("closing the other board: %w", err)
	}
	fmt.Println("Waiting for it to close…")
	if release, ok := inbox.HoldWait(root); ok {
		return release, nil
	}
	return nil, errors.New(alreadyOpen)
}

func run(dir string) error {
	root, err := projectRoot(dir)
	if err != nil {
		return err
	}
	if err := tmux.Available(); err != nil {
		return fmt.Errorf("tmux is required to run agents: %w", err)
	}
	if _, err := exec.LookPath("claude"); err != nil {
		return fmt.Errorf("the claude CLI must be on PATH: %w", err)
	}
	stopProfile, err := startProfile(os.Getenv("DROVER_PPROF"), os.Getenv("DROVER_MEMPROFILE"))
	if err != nil {
		return err
	}
	defer stopProfile()
	// A second board would save its own copy of the state over the first's.
	release, err := holdBoard(root)
	if err != nil {
		return err
	}
	defer release()
	eng, err := engine.New(root)
	if err != nil {
		return err
	}
	eng.InboxHeld = true
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { eng.Run(ctx); close(stopped) }()

	opts := []tea.ProgramOption{tea.WithAltScreen(), tea.WithFilter(ui.NewFilter()), tea.WithFPS(30)}
	if term.IsTerminal(os.Stdin.Fd()) {
		opts = append(opts, tea.WithInput(ui.NewMouseSafeInput(os.Stdin)))
	}
	v := buildVersion()
	p := tea.NewProgram(ui.New(eng).WithVersion(v).WithChangelog(changelogText(v)), opts...)
	defer fmt.Print(ui.ExtendedKeysOff)
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		<-hup
		p.Quit()
	}()
	final, err := p.Run()
	m, ok := final.(ui.Model)
	if ok {
		if err := m.StopAssistant(); err != nil {
			fmt.Fprintln(os.Stderr, "drover:", err)
		}
	}
	cancel()
	<-stopped
	if ok && m.SuspendAllRequested() {
		fmt.Println("Suspending all agents…")
		for _, held := range eng.SuspendAll() {
			if held.SessionID == "" {
				fmt.Printf("#%d %s\n  not started yet; press r on the board to start it\n", held.Number, held.Title)
				continue
			}
			h := harness.For(held.Agent)
			fmt.Printf("#%d %s\n  cd %s && %s\n", held.Number, held.Title, agent.ShellQuote(held.Dir), h.ResumeCommand(held.SessionID))
			if !h.ListsRunning() {
				fmt.Printf("  drover can't tell when this runs elsewhere: quit it before you start the card on the board again\n")
			}
		}
	}
	if err == nil && ok && m.RestartRequested() {
		err = restartSelf(eng.Exe())
	}
	return err
}

// restartSelf replaces this process with the installed binary, so the board
// reopens in the same terminal after an update. It returns only if that fails.
// exe is the path resolved at startup: once the update has replaced the file,
// Linux reports the running binary's path as deleted. The deferred
// ExtendedKeysOff in run doesn't run across an exec, so it is written here.
func restartSelf(exe string) error {
	fmt.Print(ui.ExtendedKeysOff)
	err := syscall.Exec(exe, os.Args, os.Environ())
	return fmt.Errorf("updated, but can't restart; start drover again to use it: %w", err)
}

// selectProfile takes a leading --profile <name> (or -p <name>), and a
// --profile <name> after a command's name, off args and sets DROVER_PROFILE
// from it, so the board's agents and commands inherit it. -p isn't taken after
// a command's name, where add reads it as the prompt, and nothing is taken
// after ask, whose question may be unquoted words.
func selectProfile(args []string) ([]string, error) {
	args, name, err := cutProfileFlag(args, 0, true)
	if err != nil {
		return nil, err
	}
	if len(args) > 0 && cliCommands[args[0]] != nil && args[0] != "ask" {
		for i := 1; i < len(args); {
			if args[i] == "--" {
				i += 2
				continue
			}
			rest, after, err := cutProfileFlag(args, i, false)
			if err != nil {
				return nil, err
			}
			if after == "" {
				i++
				continue
			}
			if name != "" && after != name {
				return nil, fmt.Errorf("two profiles given: %q and %q", name, after)
			}
			args, name = rest, after
		}
	}
	if name == "" {
		return args, store.CheckProfile(store.Profile())
	}
	return args, os.Setenv(store.ProfileVar, name)
}

// cutProfileFlag takes the profile flag at args[i], and its value, off args;
// name is "" when args[i] isn't one. short also accepts -p.
func cutProfileFlag(args []string, i int, short bool) (rest []string, name string, err error) {
	if i >= len(args) {
		return args, "", nil
	}
	flag, name, hasValue := strings.Cut(args[i], "=")
	if flag != "--profile" && (!short || flag != "-p") {
		return args, "", nil
	}
	n := 1
	if !hasValue && i+1 < len(args) {
		name, n = args[i+1], 2
	}
	if name == "" {
		return nil, "", fmt.Errorf("%s needs a name", flag)
	}
	return slices.Concat(args[:i], args[i+n:]), name, store.CheckProfile(name)
}

// migrateConfig imports a repo's old drover.json files before a command reads
// the board, saying so once.
func migrateConfig(root string) error {
	dest, err := config.MigrateRepoFiles(root)
	if dest != "" {
		fmt.Fprintf(os.Stderr, "drover: moved the repo's drover.json settings to %s; the repo files are no longer read\n", dest)
	}
	return err
}

// boardDir is the project directory to open the board on: the only argument
// left, or the current directory without one.
func boardDir(args []string) (string, error) {
	switch {
	case len(args) == 0:
		return ".", nil
	case strings.HasPrefix(args[0], "-"):
		return "", fmt.Errorf("unknown flag %q; see drover --help", args[0])
	case len(args) > 1:
		return "", fmt.Errorf("unexpected argument %q; put --profile <name> before the project directory", args[1])
	}
	return args[0], nil
}

// projectRoot resolves the repository root, stepping out of any linked
// worktree so the board always opens on the main checkout.
func projectRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", abs)
	}
	if main, err := gitx.MainRoot(abs); err == nil {
		abs = main
	}
	return abs, nil
}
