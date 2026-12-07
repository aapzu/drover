// Command drover is a terminal kanban board for coding agents: drag a card,
// an agent starts.
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"

	"github.com/aapzu/drover/internal/assistant"
	"github.com/aapzu/drover/internal/claude"
	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/gitx"
	"github.com/aapzu/drover/internal/tmux"
	"github.com/aapzu/drover/internal/ui"
)

const usage = `drover: a kanban board for AI coding agents, in your terminal.

Usage:
  drover [project-dir]          open the board for a git repository (default: .)
  drover version                print the version (also --version, -v)
  drover update [--check]       install the latest release (--check only looks)
  drover hook <file>            internal: record a Claude Code hook event
  drover hook-gate <file>       internal: hold an approved plan until its worktree is ready

The board and settings are read from $XDG_CONFIG_HOME/drover/config.json
(default ~/.config/drover/config.json) and the repo's config.json in its state
directory. Agents run in tmux and keep running after you quit.

` + cliUsage

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "hook" {
		if len(args) == 2 {
			claude.RecordHook(args[1], os.Stdin)
		}
		return
	}
	if len(args) > 0 && args[0] == "hook-gate" {
		if len(args) == 2 {
			claude.WaitPlanGate(args[1])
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
	dir := "."
	if len(args) > 0 {
		dir = args[0]
	}
	if err := run(dir); err != nil {
		fmt.Fprintln(os.Stderr, "drover:", err)
		os.Exit(1)
	}
}

// startProfile writes a CPU profile to path until the returned func is called;
// an empty path profiles nothing.
func startProfile(path string) (func(), error) {
	if path == "" {
		return func() {}, nil
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("DROVER_PPROF: %w", err)
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("DROVER_PPROF: %w", err)
	}
	return func() { pprof.StopCPUProfile(); f.Close() }, nil
}

// writeAllocs writes the allocations made since the start to path; an empty
// path writes nothing.
func writeAllocs(path string) {
	if path == "" {
		return
	}
	f, err := os.Create(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "DROVER_MEMPROFILE: %v\n", err)
		return
	}
	defer f.Close()
	runtime.GC()
	if err := pprof.Lookup("allocs").WriteTo(f, 0); err != nil {
		fmt.Fprintf(os.Stderr, "DROVER_MEMPROFILE: %v\n", err)
	}
}

func run(dir string) error {
	if err := tmux.Available(); err != nil {
		return fmt.Errorf("tmux is required to run agents: %w", err)
	}
	if _, err := exec.LookPath("claude"); err != nil {
		return fmt.Errorf("the claude CLI must be on PATH: %w", err)
	}
	stopProfile, err := startProfile(os.Getenv("DROVER_PPROF"))
	if err != nil {
		return err
	}
	defer stopProfile()
	defer writeAllocs(os.Getenv("DROVER_MEMPROFILE"))
	root, err := projectRoot(dir)
	if err != nil {
		return err
	}
	eng, err := engine.New(root)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { eng.Run(ctx); close(stopped) }()

	opts := []tea.ProgramOption{tea.WithAltScreen(), tea.WithFilter(ui.NewFilter()), tea.WithFPS(30)}
	if term.IsTerminal(os.Stdin.Fd()) {
		opts = append(opts, tea.WithInput(ui.NewMouseSafeInput(os.Stdin)))
	}
	p := tea.NewProgram(ui.New(eng).WithVersion(buildVersion()), opts...)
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
		for _, h := range eng.SuspendAll() {
			if h.SessionID == "" {
				fmt.Printf("#%d %s\n  not started yet; press r on the board to start it\n", h.Number, h.Title)
				continue
			}
			fmt.Printf("#%d %s\n  cd %s && claude --resume %s\n", h.Number, h.Title, claude.ShellQuote(h.Dir), h.SessionID)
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

// migrateConfig imports a repo's old drover.json files before a command reads
// the board, saying so once.
func migrateConfig(root string) error {
	dest, err := config.MigrateRepoFiles(root)
	if dest != "" {
		fmt.Fprintf(os.Stderr, "drover: moved the repo's drover.json settings to %s; the repo files are no longer read\n", dest)
	}
	return err
}

// projectRoot resolves the repository root, stepping out of any linked
// worktree so the board always opens on the main checkout.
func projectRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if main, err := gitx.MainRoot(abs); err == nil {
		abs = main
	}
	return abs, nil
}
