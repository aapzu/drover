// Package harness hides which coding agent CLI a session runs: Claude Code or
// Codex.
package harness

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aapzu/drover/internal/agent"
	"github.com/aapzu/drover/internal/claude"
	"github.com/aapzu/drover/internal/codex"
	"github.com/aapzu/drover/internal/tmux"
)

const (
	Claude = "claude"
	Codex  = "codex"
)

// Names are the harnesses drover can run, the default first.
var Names = []string{Claude, Codex}

func Valid(name string) bool { return name == "" || slices.Contains(Names, name) }

// Launch is how to start or resume one agent. Dir holds the session's
// settings and Events its hook events.
type Launch struct {
	Exe            string
	Dir            string
	Events         string
	SessionID      string
	Resume         bool
	PermissionMode string
	Model          string
	Effort         string
	SystemPrompt   string
	Prompt         string
}

type Harness interface {
	Name() string
	// Prepare writes what the agent's hooks need before Argv runs.
	Prepare(l Launch) error
	Argv(l Launch) []string
	// Env is added to the agent's environment.
	Env(l Launch) map[string]string
	// PresetID reports whether drover picks a new session's id. When it
	// doesn't, the id arrives with the SessionStart event.
	PresetID() bool
	// Title is the harness's name as you know it.
	Title() string
	// SwitchesMode reports whether SwitchMode can put a running agent in mode;
	// otherwise drover restarts it.
	SwitchesMode(mode string) bool
	// SwitchMode puts the agent waiting at its prompt in the tmux session name
	// in mode. Where PlanCommand isn't "", plan mode itself is left to it.
	SwitchMode(name, mode string) error
	// SwitchesMidTurn reports whether an agent whose plan you approve leaves
	// plan mode by itself, in the same turn; otherwise drover restarts it.
	SwitchesMidTurn() bool
	// ReportsMode reports whether its hooks' permission_mode is the mode the
	// agent runs in. Codex's says only default or bypassPermissions.
	ReportsMode() bool
	// Transcript is the conversation file of session id: the one its hooks
	// reported, or where it would be for an agent started in dir.
	Transcript(reported, id, dir string) string
	// MovesTranscript reports whether resuming in another directory needs the
	// transcript moved there first.
	MovesTranscript() bool
	LastAssistantText(transcript string) string
	Interrupted(transcript string, after time.Time) bool
	// BackgroundDone returns the ids of background tasks the transcript records
	// as finished after offset, and the new offset.
	BackgroundDone(transcript string, offset int64) ([]string, int64, error)
	// ScanUsage updates u from the transcript after offset and returns the
	// new offset.
	ScanUsage(transcript string, offset int64, u *agent.Usage) (int64, error)
	// ListsRunning reports whether Running is the agent's own, cheap list of
	// its live sessions. Codex's is worked out from its processes, may miss
	// some or guess, and is too slow to ask for with a lock held.
	ListsRunning() bool
	Running() map[string]claude.Live
	// Alive reports whether pid still runs the agent, as far as can be told.
	Alive(pid int) bool
	// Discover lists the conversations started in root or below it that aren't
	// in skip: running ones first, then the last limit past ones. more reports
	// whether older ones were left out.
	Discover(root string, skip map[string]bool, limit int) (found []claude.Found, more bool)
	// LastTurn is what the transcript says about the session, for a harness
	// that doesn't list its running ones. shown is the mode its card has.
	LastTurn(transcript, shown string) codex.Turn
	// ScreenAsks reports whether the agent's screen asks for your approval,
	// when LastTurn can't tell.
	ScreenAsks(screen string) bool
	// Schedules reports whether the agent can schedule its own runs, which
	// drover finds in its transcript.
	Schedules() bool
	Ask(ctx context.Context, dir, model, prompt string) (string, error)
	ResumeCommand(id string) string
	// Models are the models to offer for a new card.
	Models(ctx context.Context) ([]string, error)
	// StartScreen reports the question, TrustFolder or TrustHooks, that the
	// agent's screen asks before it reports its session, and for TrustFolder
	// the directory it would trust, without whitespace.
	StartScreen(screen string) (kind, root string)
	// PlanReady reports whether ev shows a plan waiting for your approval.
	PlanReady(ev agent.Event) bool
	// PlanApproved reports whether ev shows that you approved the plan.
	PlanApproved(ev agent.Event) bool
	// PlanCommand is typed in to make a started agent plan when its launch
	// can't; "" when it can.
	PlanCommand() string
	// ReadScreen reports whether screen shows the agent waiting at an empty
	// prompt, and whether it shows plan mode.
	ReadScreen(screen string) (composing, planning bool)
}

const (
	TrustFolder = codex.ScreenFolder
	TrustHooks  = codex.ScreenHooks
)

// For returns the harness called name, "" being Claude Code. An unknown name,
// such as one a newer drover saved, gets a harness that runs nothing.
func For(name string) Harness {
	switch name {
	case "", Claude:
		return claudeHarness{}
	case Codex:
		return codexHarness{}
	}
	return unknownHarness(name)
}

type claudeHarness struct{}

func (claudeHarness) Name() string { return Claude }

func (claudeHarness) Prepare(l Launch) error {
	return claude.WriteSettings(settingsPath(l), l.Exe, l.Events)
}

func settingsPath(l Launch) string { return filepath.Join(l.Dir, "settings.json") }

func (claudeHarness) Argv(l Launch) []string {
	return claude.Launch{
		SettingsPath:   settingsPath(l),
		SessionID:      l.SessionID,
		Resume:         l.Resume,
		PermissionMode: l.PermissionMode,
		Model:          l.Model,
		Effort:         l.Effort,
		SystemPrompt:   l.SystemPrompt,
		Prompt:         l.Prompt,
	}.Argv()
}

func (claudeHarness) Env(Launch) map[string]string { return nil }
func (claudeHarness) PresetID() bool               { return true }
func (claudeHarness) Title() string                { return "Claude Code" }
func (claudeHarness) SwitchesMode(string) bool     { return true }
func (claudeHarness) SwitchesMidTurn() bool        { return true }
func (claudeHarness) ReportsMode() bool            { return true }
func (claudeHarness) MovesTranscript() bool        { return true }

// SwitchMode types /plan for plan mode, and otherwise presses Shift+Tab until
// the screen shows the mode, as you would.
func (claudeHarness) SwitchMode(name, mode string) error {
	if mode == "plan" {
		if err := tmux.SendText(name, "/plan"); err != nil {
			return err
		}
	}
	seen := ""
	for range 6 {
		time.Sleep(300 * time.Millisecond)
		screen, err := tmux.Screen(name)
		if err != nil {
			return err
		}
		if seen = claude.ScreenMode(screen); seen == mode {
			return nil
		}
		if err := tmux.SendKey(name, "BTab"); err != nil {
			return err
		}
	}
	return fmt.Errorf("the screen shows %q", cmp.Or(seen, "no mode"))
}

func (claudeHarness) Transcript(reported, id, dir string) string {
	if reported != "" {
		return filepath.Join(filepath.Dir(reported), id+".jsonl")
	}
	return claude.TranscriptPath(id, dir)
}

func (claudeHarness) LastAssistantText(path string) string { return claude.LastAssistantText(path) }

func (claudeHarness) Interrupted(path string, after time.Time) bool {
	return claude.Interrupted(path, after)
}

func (claudeHarness) BackgroundDone(path string, offset int64) ([]string, int64, error) {
	return claude.BackgroundDone(path, offset)
}

func (claudeHarness) ScanUsage(path string, offset int64, u *agent.Usage) (int64, error) {
	return claude.ScanUsage(path, offset, u)
}

func (claudeHarness) ListsRunning() bool              { return true }
func (claudeHarness) Running() map[string]claude.Live { return claude.Running() }
func (claudeHarness) Alive(pid int) bool              { return agent.ProcessAlive(pid) }

func (claudeHarness) Discover(root string, skip map[string]bool, limit int) ([]claude.Found, bool) {
	return claude.Discover(root, skip, limit)
}

func (claudeHarness) LastTurn(string, string) codex.Turn { return codex.Turn{} }
func (claudeHarness) ScreenAsks(string) bool             { return false }
func (claudeHarness) Schedules() bool                    { return true }

func (claudeHarness) Ask(ctx context.Context, dir, model, prompt string) (string, error) {
	return claude.Ask(ctx, dir, model, prompt)
}

func (claudeHarness) ResumeCommand(id string) string { return "claude --resume " + id }

func (claudeHarness) Models(context.Context) ([]string, error) {
	return []string{"opus", "sonnet", "haiku"}, nil
}

func (claudeHarness) StartScreen(string) (string, string) { return "", "" }

func (claudeHarness) PlanReady(ev agent.Event) bool {
	return ev.Name == "PermissionRequest" && ev.ToolName == "ExitPlanMode"
}

func (claudeHarness) PlanApproved(ev agent.Event) bool {
	return ev.Name == "PostToolUse" && ev.ToolName == "ExitPlanMode"
}

func (claudeHarness) PlanCommand() string { return "" }

func (claudeHarness) ReadScreen(screen string) (bool, bool) {
	return false, claude.ScreenMode(screen) == "plan"
}

type codexHarness struct{}

func (codexHarness) Name() string { return Codex }

// Prepare makes the directory of the events file, which Codex's hooks find
// through the environment.
func (codexHarness) Prepare(l Launch) error { return os.MkdirAll(l.Dir, 0o755) }

func (codexHarness) Argv(l Launch) []string {
	return codex.Launch{
		Exe:            l.Exe,
		SessionID:      l.SessionID,
		Resume:         l.Resume,
		PermissionMode: l.PermissionMode,
		Model:          l.Model,
		Effort:         l.Effort,
		SystemPrompt:   codex.WithOwnInstructions(l.SystemPrompt),
		Prompt:         l.Prompt,
	}.Argv()
}

func (codexHarness) Env(l Launch) map[string]string {
	return map[string]string{codex.EventsVar: l.Events}
}
func (codexHarness) PresetID() bool        { return false }
func (codexHarness) Title() string         { return "Codex" }
func (codexHarness) SwitchesMidTurn() bool { return false }
func (codexHarness) ReportsMode() bool     { return false }
func (codexHarness) MovesTranscript() bool { return false }

func (codexHarness) SwitchesMode(mode string) bool {
	_, ok := codex.Preset(mode)
	return ok
}

func (codexHarness) SwitchMode(name, mode string) error { return codex.SwitchPreset(name, mode) }

// Transcript is the rollout Codex's hooks reported; every event names it. An
// imported session that moved on to another id has only the id.
func (codexHarness) Transcript(reported, id, _ string) string {
	if reported == "" || id == "" || strings.Contains(filepath.Base(reported), id) {
		return reported
	}
	return cmp.Or(codex.RolloutPath(id), reported)
}

func (codexHarness) LastAssistantText(path string) string { return codex.LastAssistantText(path) }

func (codexHarness) Interrupted(path string, after time.Time) bool {
	return codex.Interrupted(path, after)
}

func (codexHarness) BackgroundDone(path string, offset int64) ([]string, int64, error) {
	return codex.BackgroundDone(path, offset)
}

func (codexHarness) ScanUsage(path string, offset int64, u *agent.Usage) (int64, error) {
	return codex.ScanUsage(path, offset, u)
}

func (codexHarness) ListsRunning() bool              { return false }
func (codexHarness) Running() map[string]claude.Live { return codex.Running() }
func (codexHarness) Alive(pid int) bool              { return codex.TerminalAlive(pid) }

func (codexHarness) Discover(root string, skip map[string]bool, limit int) ([]claude.Found, bool) {
	return codex.Discover(root, skip, limit)
}

func (codexHarness) Schedules() bool { return false }

func (codexHarness) LastTurn(path, shown string) codex.Turn { return codex.LastTurn(path, shown) }
func (codexHarness) ScreenAsks(screen string) bool          { return codex.ScreenAsks(screen) }

func (codexHarness) Ask(ctx context.Context, dir, model, prompt string) (string, error) {
	return codex.Ask(ctx, dir, model, prompt)
}

func (codexHarness) ResumeCommand(id string) string { return "codex resume " + id }

func (codexHarness) Models(ctx context.Context) ([]string, error) { return codex.Models(ctx) }

func (codexHarness) StartScreen(screen string) (string, string) { return codex.StartScreen(screen) }

// PlanReady reads the rollout only for a Stop without a last message, which is
// how Codex ends a turn with a plan.
func (codexHarness) PlanReady(ev agent.Event) bool {
	return ev.Name == "Stop" && ev.LastAssistantMessage == "" && codex.ProposedPlan(ev.TranscriptPath)
}

func (codexHarness) PlanApproved(ev agent.Event) bool {
	return ev.Name == "UserPromptSubmit" && codex.ImplementsPlan(ev.Prompt)
}

func (codexHarness) PlanCommand() string { return codex.PlanCommand }

func (codexHarness) ReadScreen(screen string) (bool, bool) {
	return codex.Composing(screen), codex.Planning(screen)
}

type unknownHarness string

func (h unknownHarness) Name() string { return string(h) }

func (h unknownHarness) Prepare(Launch) error {
	return fmt.Errorf("unknown agent %q; this drover runs %s", string(h), strings.Join(Names, " and "))
}

func (unknownHarness) Argv(Launch) []string                    { return nil }
func (unknownHarness) Env(Launch) map[string]string            { return nil }
func (unknownHarness) PresetID() bool                          { return false }
func (h unknownHarness) Title() string                         { return string(h) }
func (unknownHarness) SwitchesMode(string) bool                { return false }
func (h unknownHarness) SwitchMode(string, string) error       { return h.Prepare(Launch{}) }
func (unknownHarness) SwitchesMidTurn() bool                   { return false }
func (unknownHarness) ReportsMode() bool                       { return false }
func (unknownHarness) LastTurn(string, string) codex.Turn      { return codex.Turn{} }
func (unknownHarness) ScreenAsks(string) bool                  { return false }
func (unknownHarness) MovesTranscript() bool                   { return false }
func (unknownHarness) Transcript(reported, _, _ string) string { return reported }
func (unknownHarness) LastAssistantText(string) string         { return "" }
func (unknownHarness) Interrupted(string, time.Time) bool      { return false }
func (unknownHarness) ListsRunning() bool                      { return false }
func (unknownHarness) Running() map[string]claude.Live         { return nil }
func (unknownHarness) Schedules() bool                         { return false }
func (unknownHarness) Alive(pid int) bool                      { return agent.ProcessAlive(pid) }

func (unknownHarness) Discover(string, map[string]bool, int) ([]claude.Found, bool) {
	return nil, false
}

func (unknownHarness) BackgroundDone(_ string, offset int64) ([]string, int64, error) {
	return nil, offset, nil
}

func (unknownHarness) ScanUsage(_ string, offset int64, _ *agent.Usage) (int64, error) {
	return offset, nil
}

func (h unknownHarness) Ask(context.Context, string, string, string) (string, error) {
	return "", h.Prepare(Launch{})
}

func (h unknownHarness) ResumeCommand(id string) string { return string(h) + " " + id }

func (unknownHarness) Models(context.Context) ([]string, error) { return nil, nil }

func (unknownHarness) StartScreen(string) (string, string) { return "", "" }
func (unknownHarness) PlanReady(agent.Event) bool          { return false }
func (unknownHarness) PlanApproved(agent.Event) bool       { return false }
func (unknownHarness) PlanCommand() string                 { return "" }
func (unknownHarness) ReadScreen(string) (bool, bool)      { return false, false }
