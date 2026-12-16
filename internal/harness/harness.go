// Package harness hides which coding agent CLI a session runs: Claude Code or
// Codex.
package harness

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/aapzu/drover/internal/claude"
	"github.com/aapzu/drover/internal/codex"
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
	// SwitchesMode reports whether a running agent can change permission mode
	// in place; otherwise drover restarts it.
	SwitchesMode() bool
	// Transcript is the conversation file of session id: the one its hooks
	// reported, or where it would be for an agent started in dir.
	Transcript(reported, id, dir string) string
	// MovesTranscript reports whether resuming in another directory needs the
	// transcript moved there first.
	MovesTranscript() bool
	LastAssistantText(transcript string) string
	Interrupted(transcript string, after time.Time) bool
	// ListsRunning reports whether Running lists the harness's live sessions;
	// otherwise it returns nil.
	ListsRunning() bool
	Running() map[string]claude.Live
	Ask(ctx context.Context, dir, model, prompt string) (string, error)
	ResumeCommand(id string) string
}

// For returns the harness called name; "" and unknown names are Claude Code.
func For(name string) Harness {
	if name == Codex {
		return codexHarness{}
	}
	return claudeHarness{}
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
func (claudeHarness) SwitchesMode() bool           { return true }
func (claudeHarness) MovesTranscript() bool        { return true }

func (claudeHarness) Transcript(reported, id, dir string) string {
	if reported != "" {
		// Claude Code moves the transcript when the agent enters a worktree,
		// keeping its name.
		return filepath.Join(filepath.Dir(reported), id+".jsonl")
	}
	return claude.TranscriptPath(id, dir)
}

func (claudeHarness) LastAssistantText(path string) string { return claude.LastAssistantText(path) }

func (claudeHarness) Interrupted(path string, after time.Time) bool {
	return claude.Interrupted(path, after)
}

func (claudeHarness) ListsRunning() bool              { return true }
func (claudeHarness) Running() map[string]claude.Live { return claude.Running() }

func (claudeHarness) Ask(ctx context.Context, dir, model, prompt string) (string, error) {
	return claude.Ask(ctx, dir, model, prompt)
}

func (claudeHarness) ResumeCommand(id string) string { return "claude --resume " + id }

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
		SystemPrompt:   l.SystemPrompt,
		Prompt:         l.Prompt,
	}.Argv()
}

func (codexHarness) Env(l Launch) map[string]string {
	return map[string]string{codex.EventsVar: l.Events}
}
func (codexHarness) PresetID() bool        { return false }
func (codexHarness) SwitchesMode() bool    { return false }
func (codexHarness) MovesTranscript() bool { return false }

// Transcript is the rollout Codex's hooks reported; every event names it.
func (codexHarness) Transcript(reported, _, _ string) string { return reported }

func (codexHarness) LastAssistantText(path string) string { return codex.LastAssistantText(path) }

func (codexHarness) Interrupted(path string, after time.Time) bool {
	return codex.Interrupted(path, after)
}

func (codexHarness) ListsRunning() bool              { return false }
func (codexHarness) Running() map[string]claude.Live { return nil }

func (codexHarness) Ask(ctx context.Context, dir, model, prompt string) (string, error) {
	return codex.Ask(ctx, dir, model, prompt)
}

func (codexHarness) ResumeCommand(id string) string { return "codex resume " + id }
