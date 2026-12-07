// Package store persists tasks and sessions for one project in
// $XDG_STATE_HOME/drover/<project>-<hash>/state.json, outside the repo so it
// can never be committed.
package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/aapzu/drover/internal/claude"
	"github.com/aapzu/drover/internal/gh"
)

type SessionStatus string

const (
	StatusRunning   SessionStatus = "running"
	StatusQueued    SessionStatus = "queued"
	StatusSuspended SessionStatus = "suspended"
	StatusExited    SessionStatus = "exited"
	// StatusExternal is an imported agent still running in another terminal.
	// The board mirrors its status but never starts a second copy of it.
	StatusExternal SessionStatus = "external"
)

type Activity string

const (
	ActivityStarting   Activity = "starting"
	ActivityThinking   Activity = "thinking"
	ActivityIdle       Activity = "idle"
	ActivityPermission Activity = "permission"
)

const MainSession = "main"

type State struct {
	NextNumber int     `json:"nextNumber"`
	Tasks      []*Task `json:"tasks"`
	// Archive holds the archived cards Freeze moved to archive.json, so saves
	// skip them. Nothing changes a card while it is here: Thaw moves a copy
	// back to Tasks first.
	Archive []*Task `json:"-"`

	savedFile string
	saved     []byte
	// archiveFile is where Archive was last read or written; archiveDirty is
	// set when Archive changed since. archiveFirst writes archive.json before
	// state.json, because Archive gained cards that Tasks lost.
	archiveFile  string
	archiveDirty bool
	archiveFirst bool
}

type Task struct {
	ID       string `json:"id"`
	Number   int    `json:"number"`
	Title    string `json:"title"`
	Prompt   string `json:"prompt"`
	ColumnID string `json:"columnId"`
	// Quick marks a session with no column and no PR handling.
	Quick bool   `json:"quick,omitempty"`
	Issue *Issue `json:"issue,omitempty"`
	PR    *PR    `json:"pr,omitempty"`
	// GroupID is set on cards split off when one session opens several PRs.
	// It names the owner task, which holds the sessions and the worktree
	// that every card in the group shares.
	GroupID string   `json:"groupId,omitempty"`
	SeenPRs []string `json:"seenPRs,omitempty"`
	// ActiveCard is the group card whose move last drove the shared session;
	// its column decides the session's settings and turn-end automations.
	ActiveCard    string              `json:"activeCard,omitempty"`
	PRMovePending bool                `json:"prMovePending,omitempty"`
	BaseBranch    string              `json:"baseBranch,omitempty"`
	Branch        string              `json:"branch,omitempty"`
	WorktreePath  string              `json:"worktreePath,omitempty"`
	Visit         int                 `json:"visit"`
	Sessions      map[string]*Session `json:"sessions,omitempty"`
	Log           []LogEntry          `json:"log,omitempty"`
	CreatedAt     time.Time           `json:"createdAt"`
	UpdatedAt     time.Time           `json:"updatedAt"`
	// Archived cards stay in Done but are hidden from the board.
	Archived bool `json:"archived,omitempty"`
	Hidden   bool `json:"hidden,omitempty"`
	Pinned   bool `json:"pinned,omitempty"`
}

type Session struct {
	Key string `json:"key"`
	// Dir holds the session's settings and events. It is fixed at spawn so
	// the session keeps it when another task takes over the group.
	Dir            string        `json:"dir,omitempty"`
	Cwd            string        `json:"cwd,omitempty"`
	AgentSessionID string        `json:"agentSessionId"`
	Tmux           string        `json:"tmux"`
	Status         SessionStatus `json:"status"`
	Activity       Activity      `json:"activity"`
	Model          string        `json:"model,omitempty"`
	Effort         string        `json:"effort,omitempty"`
	PermissionMode string        `json:"permissionMode,omitempty"`
	EventsOffset   int64         `json:"eventsOffset"`
	// ModeInherited is set when drover left the mode to Claude Code, which
	// PermissionMode cannot show once hooks report it. Older sessions count as forced.
	ModeInherited bool `json:"modeInherited,omitempty"`
	// Started is set once the agent has recorded a conversation, so a later
	// spawn can resume it instead of starting over.
	Started     bool   `json:"started"`
	TurnInVisit bool   `json:"turnInVisit"`
	TurnEndRow  string `json:"turnEndRow,omitempty"`
	HookStops   int    `json:"hookStops,omitempty"`
	// RespawnPending switches the agent to its column's settings once the
	// current turn ends; set when the card moves mid-turn.
	RespawnPending     bool      `json:"respawnPending,omitempty"`
	StopPending        bool      `json:"stopPending,omitempty"`
	Background         []string  `json:"background,omitempty"`
	BackgroundScanPath string    `json:"backgroundScanPath,omitempty"`
	BackgroundScan     int64     `json:"backgroundScan,omitempty"`
	ScheduleScanPath   string    `json:"scheduleScanPath,omitempty"`
	ScheduleScan       int64     `json:"scheduleScan,omitempty"`
	Pending            []Pending `json:"pending,omitempty"`
	LastReply          string    `json:"lastReply,omitempty"`
	Summary            string    `json:"summary,omitempty"`
	// Imported sessions came from outside the board; PID and TranscriptPath
	// track them while they run in another terminal.
	Imported  bool `json:"imported,omitempty"`
	HandedOff bool `json:"handedOff,omitempty"`
	// Forked is set by a fork SessionStart; a blank startup right after it
	// means the conversation was moved to a background session.
	Forked         bool         `json:"forked,omitempty"`
	PID            int          `json:"pid,omitempty"`
	TranscriptPath string       `json:"transcriptPath,omitempty"`
	PRScanPath     string       `json:"prScanPath,omitempty"`
	PRScan         int64        `json:"prScan,omitempty"`
	Usage          claude.Usage `json:"usage,omitzero"`
	UsageScanPath  string       `json:"usageScanPath,omitempty"`
	UsageScan      int64        `json:"usageScan,omitempty"`
	UpdatedAt      time.Time    `json:"updatedAt"`

	Schedules []Schedule `json:"schedules,omitempty"`
	// SpawnedAt is when drover last started the agent's process, which ends the
	// session crons of the one before.
	SpawnedAt time.Time `json:"spawnedAt,omitzero"`
}

// HasBackground reports whether the session's background tasks are still running.
func (s *Session) HasBackground() bool { return len(s.Background) > 0 }

// MovedFrom reports whether the agent was launched somewhere other than dir.
func (s *Session) MovedFrom(dir string) bool { return s.Cwd != "" && s.Cwd != dir }

// SetMode records the mode drover launched or switched the agent to; "" leaves
// the choice to Claude Code.
func (s *Session) SetMode(mode string) {
	s.PermissionMode, s.ModeInherited = mode, mode == ""
}

// Issue links a task to a tracker issue, from Linear or GitHub.
type Issue struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Key      string `json:"key"`
	URL      string `json:"url"`
	TeamID   string `json:"teamId,omitempty"`
	State    string `json:"state,omitempty"`
}

// PR is a GitHub pull request the task's agent opened, or one you asked it to
// review (Review).
type PR struct {
	URL              string    `json:"url"`
	Number           int       `json:"number"`
	Title            string    `json:"title,omitempty"`
	Branch           string    `json:"branch,omitempty"`
	Base             string    `json:"base,omitempty"`
	State            string    `json:"state,omitempty"`
	ReviewDecision   string    `json:"reviewDecision,omitempty"`
	InMergeQueue     bool      `json:"inMergeQueue,omitempty"`
	MergeCommit      string    `json:"mergeCommit,omitempty"`
	ChangesSeenAt    time.Time `json:"changesSeenAt,omitzero"`
	FixFrom          string    `json:"fixFrom,omitempty"`
	Released         bool      `json:"released,omitempty"`
	MergeMovePending bool      `json:"mergeMovePending,omitempty"`
	// Review is set when you ask the agent to review the PR, and dropped
	// again if gh shows you wrote it. Until gh has answered, State is empty.
	Review     bool      `json:"review,omitempty"`
	Author     string    `json:"author,omitempty"`
	HeadSHA    string    `json:"headSha,omitempty"`
	MyReview   string    `json:"myReview,omitempty"`
	MyReviewAt time.Time `json:"myReviewAt,omitzero"`
	// ReviewedSHA is the commit your latest review was on.
	ReviewedSHA string `json:"reviewedSha,omitempty"`
	// Mergeable is the last MERGEABLE or CONFLICTING gh reported; empty until seen.
	Mergeable string `json:"mergeable,omitempty"`
	// ReviewRequested is whether your review was requested at the last check.
	ReviewRequested bool           `json:"reviewRequested,omitempty"`
	Error           string         `json:"error,omitempty"`
	AutoMerge       bool           `json:"autoMerge,omitempty"`
	MergeAction     gh.MergeAction `json:"mergeAction,omitempty"`
}

// IsReview reports whether p is a PR you review, and is safe on nil.
func (p *PR) IsReview() bool { return p != nil && p.Review }

// Pending is a message waiting for the session to become idle.
type Pending struct {
	Text string `json:"text"`
	// Row names the turn-end row that sent the message.
	Row string `json:"row,omitempty"`
}

type LogEntry struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

const maxLog = 200

// AgentSession is the session a card shows, taken from its owner: the main one,
// else any that is running.
func (t *Task) AgentSession() *Session {
	if s := t.Sessions[MainSession]; s != nil {
		return s
	}
	for _, s := range t.Sessions {
		if s.Status == StatusRunning {
			return s
		}
	}
	return nil
}

func (t *Task) AddLog(text string) {
	t.Log = append(t.Log, LogEntry{At: time.Now(), Text: text})
	if len(t.Log) > maxLog {
		t.Log = t.Log[len(t.Log)-maxLog:]
	}
}

func (t *Task) Clone() *Task {
	c := *t
	c.Sessions = make(map[string]*Session, len(t.Sessions))
	for k, s := range t.Sessions {
		sc := *s
		sc.Pending = append([]Pending(nil), s.Pending...)
		sc.Background = slices.Clone(s.Background)
		sc.Schedules = slices.Clone(s.Schedules)
		c.Sessions[k] = &sc
	}
	c.Log = append([]LogEntry(nil), t.Log...)
	c.SeenPRs = slices.Clone(t.SeenPRs)
	if t.Issue != nil {
		issue := *t.Issue
		c.Issue = &issue
	}
	if t.PR != nil {
		pr := *t.PR
		c.PR = &pr
	}
	return &c
}

func find(tasks []*Task, id string) *Task {
	for _, t := range tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// ByNumber returns the card numbered n, or nil. Quick tasks are never found,
// so neither the CLI nor the assistant can reach one. It finds archived cards
// too, which must be thawed before they change.
func (s *State) ByNumber(n int) *Task {
	for t := range s.All() {
		if t.Number == n && !t.Quick {
			return t
		}
	}
	return nil
}

// All yields the active cards, then the archived ones.
func (s *State) All() iter.Seq[*Task] {
	return func(yield func(*Task) bool) {
		for _, t := range s.Tasks {
			if !yield(t) {
				return
			}
		}
		for _, t := range s.Archive {
			if !yield(t) {
				return
			}
		}
	}
}

// Freeze moves every group that cold accepts from Tasks to Archive. cold gets
// the owner followed by its members. It returns how many cards moved.
func (s *State) Freeze(cold func(group []*Task) bool) int {
	frozen := map[*Task]bool{}
	for _, t := range s.Tasks {
		if Owner(s.Tasks, t) != t {
			continue
		}
		if group := Members(s.Tasks, t); cold(group) {
			for _, m := range group {
				frozen[m] = true
			}
		}
	}
	if len(frozen) == 0 {
		return 0
	}
	keep := s.Tasks[:0:0]
	for _, t := range s.Tasks {
		if frozen[t] {
			s.Archive = append(s.Archive, t)
		} else {
			keep = append(keep, t)
		}
	}
	s.Tasks = keep
	s.archiveDirty, s.archiveFirst = true, true
	return len(frozen)
}

// Thaw moves the archived card id back to Tasks with the rest of its group,
// as copies, and returns its copy; nil when id is not archived.
func (s *State) Thaw(id string) *Task {
	t := find(s.Archive, id)
	if t == nil {
		return nil
	}
	owner := Owner(s.Archive, t)
	var thawed *Task
	keep := s.Archive[:0:0]
	for _, a := range s.Archive {
		if a != owner && a.GroupID != owner.ID {
			keep = append(keep, a)
			continue
		}
		c := a.Clone()
		s.Tasks = append(s.Tasks, c)
		if a == t {
			thawed = c
		}
	}
	s.Archive = keep
	s.archiveDirty = true
	return thawed
}

// Owner returns the task that holds t's sessions and worktree.
func Owner(tasks []*Task, t *Task) *Task {
	if t.GroupID == "" {
		return t
	}
	if o := find(tasks, t.GroupID); o != nil {
		return o
	}
	return t
}

// Members returns the owner followed by the cards split off from it.
func Members(tasks []*Task, owner *Task) []*Task {
	out := []*Task{owner}
	for _, t := range tasks {
		if t.GroupID == owner.ID {
			out = append(out, t)
		}
	}
	return out
}

// Driver returns the group card whose column the owner's session follows.
func Driver(tasks []*Task, owner *Task) *Task {
	if owner.ActiveCard != "" {
		if d := find(tasks, owner.ActiveCard); d != nil && (d == owner || d.GroupID == owner.ID) {
			return d
		}
	}
	return owner
}

// Home is the directory drover keeps its state in, shared by every project.
func Home() string {
	return filepath.Join(XDGDir("XDG_STATE_HOME", ".local", "state"), "drover")
}

// Dir is the project's state directory, keyed by its root path.
func Dir(root string) string {
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(Home(), filepath.Base(root)+"-"+hex.EncodeToString(sum[:4]))
}

// XDGDir is the directory named by the environment variable when it is an
// absolute path, else fallback under the home directory.
func XDGDir(env string, fallback ...string) string {
	if base := os.Getenv(env); filepath.IsAbs(base) {
		return base
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(append([]string{home}, fallback...)...)
}

func stateFile(dir string) string { return filepath.Join(dir, "state.json") }

func archiveFile(dir string) string { return filepath.Join(dir, "archive.json") }

type archive struct {
	Tasks []*Task `json:"tasks"`
}

func Load(root string) (*State, error) {
	s := &State{}
	data, err := os.ReadFile(stateFile(Dir(root)))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(data, s); err != nil {
			return nil, err
		}
		s.savedFile = stateFile(Dir(root))
		s.saved, _ = json.Marshal(s)
	}
	if err := s.loadArchive(Dir(root)); err != nil {
		return nil, err
	}
	// Without state.json, numbering must still continue past archived cards.
	s.NextNumber = max(s.NextNumber, 1)
	for t := range s.All() {
		s.NextNumber = max(s.NextNumber, t.Number+1)
	}
	return s, nil
}

// loadArchive reads archive.json, dropping cards that state.json also holds:
// a crash between the two writes leaves a card in both.
func (s *State) loadArchive(dir string) error {
	file := archiveFile(dir)
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var a archive
	if err := json.Unmarshal(data, &a); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	s.archiveFile = file
	for _, t := range a.Tasks {
		if find(s.Tasks, t.ID) != nil {
			s.archiveDirty = true
			continue
		}
		s.Archive = append(s.Archive, t)
	}
	return nil
}

// Save writes atomically so a crash never leaves a truncated state file. It
// skips state.json when nothing changed since the last Save to the same file,
// and archive.json unless Archive changed. Of the two, the file that gained a
// card is written first, so a crash between them never loses one; at worst an
// archived card thawed and deleted in one save comes back archived.
func (s *State) Save(root string) error {
	dir := Dir(root)
	if s.archiveFirst {
		if err := s.saveArchive(dir); err != nil {
			return err
		}
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	file := stateFile(dir)
	if file != s.savedFile || !bytes.Equal(data, s.saved) || !exists(file) {
		if err := writeFile(file, data); err != nil {
			return err
		}
		s.savedFile, s.saved = file, data
	}
	return s.saveArchive(dir)
}

func (s *State) saveArchive(dir string) error {
	file := archiveFile(dir)
	if !s.archiveDirty && (len(s.Archive) == 0 || file == s.archiveFile && exists(file)) {
		return nil
	}
	data, err := json.Marshal(archive{Tasks: s.Archive})
	if err != nil {
		return err
	}
	if err := writeFile(file, data); err != nil {
		return err
	}
	s.archiveFile, s.archiveDirty, s.archiveFirst = file, false, false
	return nil
}

func writeFile(file string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file+".tmp", data, 0o644); err != nil {
		return err
	}
	return os.Rename(file+".tmp", file)
}

func exists(file string) bool {
	_, err := os.Stat(file)
	return err == nil
}
