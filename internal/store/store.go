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
	"regexp"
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
	// HasArchive is set once archive.json holds cards, so Load can tell a lost
	// archive.json from one that was never written.
	HasArchive bool `json:"hasArchive,omitempty"`
	// Archive is kept in archive.json. Its cards never change in place: Thaw
	// moves copies back to Tasks first.
	Archive []*Task `json:"-"`
	// thawed keeps the archived records of thawed cards in archive.json until
	// state.json holds the card or it was deleted, so no failed or interleaved
	// write can leave a card in neither file.
	thawed []*Task

	savedFile    string
	saved        []byte
	archiveFile  string
	archiveDirty bool
	// archiveFirst writes archive.json before state.json: Archive gained cards.
	archiveFirst bool
	// syncState makes the next Save write state.json durably before dropping
	// cards it holds from archive.json, even when it is unchanged: it may not
	// have reached the disk yet.
	syncState bool
}

type Task struct {
	ID       string `json:"id"`
	Number   int    `json:"number"`
	Title    string `json:"title"`
	Prompt   string `json:"prompt"`
	ColumnID string `json:"columnId"`
	// Quick marks a session with no column and no PR handling.
	Quick bool `json:"quick,omitempty"`
	// Model, when set, replaces every column's model for this card's agent.
	Model string `json:"model,omitempty"`
	// Agent is the harness of the card's agent, such as "codex"; "" is the
	// board's default.
	Agent string `json:"agent,omitempty"`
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
	Archived bool     `json:"archived,omitempty"`
	Hidden   bool     `json:"hidden,omitempty"`
	Pinned   bool     `json:"pinned,omitempty"`
	Labels   []string `json:"labels,omitempty"`
}

type Session struct {
	Key string `json:"key"`
	// Dir holds the session's settings and events. It is fixed at spawn so
	// the session keeps it when another task takes over the group.
	Dir            string `json:"dir,omitempty"`
	Cwd            string `json:"cwd,omitempty"`
	AgentSessionID string `json:"agentSessionId"`
	// Agent is the harness running the conversation, fixed when it starts; ""
	// is Claude Code.
	Agent          string        `json:"agent,omitempty"`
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
	// ModeSetAt is when drover last launched or switched the agent; a mode its
	// transcript recorded before that is out of date.
	ModeSetAt time.Time `json:"modeSetAt,omitzero"`
	// Started is set once the agent has recorded a conversation, so a later
	// spawn can resume it instead of starting over.
	Started     bool   `json:"started"`
	TurnInVisit bool   `json:"turnInVisit"`
	TurnEndRow  string `json:"turnEndRow,omitempty"`
	HookStops   int    `json:"hookStops,omitempty"`
	// Submits counts the prompts the agent took in since the board started.
	Submits int `json:"-"`
	// AskingAgent is the subagent whose permission request holds an agent
	// that is otherwise idle; it is idle again once that subagent moves on.
	AskingAgent string `json:"askingAgent,omitempty"`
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
	AsksYou            bool      `json:"asksYou,omitempty"`
	// PlanReview is set while the agent's turn has ended with a plan it asks
	// you to approve, as Codex's does.
	PlanReview bool `json:"planReview,omitempty"`
	ReplyTurn  int  `json:"replyTurn,omitempty"`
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
	// Resumed marks a process that took up an existing conversation, whose
	// session crons Claude Code restored.
	Resumed bool `json:"resumed,omitempty"`
	// Blocked is the question, harness.TrustFolder or TrustHooks, that the
	// agent's screen asks before its first event; only the drover that spawned
	// it watches the screen, so it isn't saved.
	Blocked     string `json:"-"`
	BlockedRoot string `json:"-"`
}

// HasBackground reports whether the session's background tasks are still running.
func (s *Session) HasBackground() bool { return len(s.Background) > 0 }

// EndBackground forgets the background tasks ids, which finished. The agent
// is idle again when the subagent it waited on is one of them.
func (s *Session) EndBackground(ids ...string) {
	s.Background = slices.DeleteFunc(s.Background, func(id string) bool { return slices.Contains(ids, id) })
	if s.AskingAgent != "" && slices.Contains(ids, s.AskingAgent) {
		s.Activity, s.AskingAgent = ActivityIdle, ""
	}
}

// ForgetBackground forgets every background task.
func (s *Session) ForgetBackground() { s.Background, s.AskingAgent = nil, "" }

// MidTurn reports whether the agent is in a turn: working or asking for
// permission.
func (s *Session) MidTurn() bool {
	return s.Activity == ActivityThinking || s.Activity == ActivityPermission
}

// ClearAsksYou drops the flag and outdates any summary still being made.
func (s *Session) ClearAsksYou() {
	s.AsksYou = false
	s.ReplyTurn++
}

// WaitingForYou reports whether the agent is done and its last reply waits
// for your answer or approval.
func (s *Session) WaitingForYou() bool {
	return s.Status == StatusRunning && s.Activity == ActivityIdle && s.AsksYou && !s.HasBackground() && !s.Polling()
}

// MovedFrom reports whether the agent was launched somewhere other than dir.
func (s *Session) MovedFrom(dir string) bool { return s.Cwd != "" && s.Cwd != dir }

// SetMode records the mode drover launched or switched the agent to; "" leaves
// the choice to Claude Code.
func (s *Session) SetMode(mode string) {
	s.PermissionMode, s.ModeInherited = mode, mode == ""
	s.ModeSetAt = time.Now()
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
	// ReviewedSHA is the commit your latest review was on, or, for a card
	// in reviewFlow.reviewed without one, the head it waits on.
	ReviewedSHA string `json:"reviewedSha,omitempty"`
	// Mergeable is the last MERGEABLE or CONFLICTING gh reported; empty until seen.
	Mergeable string `json:"mergeable,omitempty"`
	// ConflictsHead is the head the agent was last sent to resolve merge
	// conflicts on.
	ConflictsHead string `json:"conflictsHead,omitempty"`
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
	// Initial marks the prompt of a fresh start, which a later fresh start
	// replaces.
	Initial bool `json:"initial,omitempty"`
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
	c.Labels = slices.Clone(t.Labels)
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
// the owner followed by its members. It must only run at startup, before
// anything is thawed, or archive.json would hold a card twice.
func (s *State) Freeze(cold func(group []*Task) bool) int {
	before := len(s.Archive)
	for _, t := range s.Tasks {
		if Owner(s.Tasks, t) != t {
			continue
		}
		if group := Members(s.Tasks, t); cold(group) {
			s.Archive = append(s.Archive, group...)
		}
	}
	moved := s.Archive[before:]
	if len(moved) == 0 {
		return 0
	}
	s.Tasks = slices.DeleteFunc(s.Tasks, func(t *Task) bool { return slices.Contains(moved, t) })
	s.archiveDirty, s.archiveFirst = true, true
	return len(moved)
}

// Thaw moves the archived card id back to Tasks with the rest of its group,
// as copies, and returns its copy; nil when id is not archived.
func (s *State) Thaw(id string) *Task {
	t := find(s.Archive, id)
	if t == nil {
		return nil
	}
	group := Members(s.Archive, Owner(s.Archive, t))
	var thawed *Task
	for _, a := range group {
		c := a.Clone()
		s.Tasks = append(s.Tasks, c)
		if a == t {
			thawed = c
		}
	}
	s.Archive = slices.DeleteFunc(s.Archive, func(a *Task) bool { return slices.Contains(group, a) })
	s.thawed = append(s.thawed, group...)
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

// ProfileVar names the environment variable that selects a profile: a second
// board for the same project, with its own cards and settings.
const ProfileVar = "DROVER_PROFILE"

// ProfilePattern is the form of a profile's name.
const ProfilePattern = `[a-z][a-z0-9_-]*`

var profileName = regexp.MustCompile(`^` + ProfilePattern + `$`)

// LayoutFile holds a board's layout in its state directory.
const LayoutFile = "ui.json"

// ProfileEnv is the environment a tmux session needs to reach this board. It
// is set even on the main board: a session otherwise inherits the profile of
// whichever board started the tmux server.
func ProfileEnv() map[string]string { return map[string]string{ProfileVar: Profile()} }

// Profile is the selected profile, or "" for the project's main board.
func Profile() string { return os.Getenv(ProfileVar) }

// CheckProfile rejects a profile name that can't be part of a directory name.
func CheckProfile(name string) error {
	if name != "" && !profileName.MatchString(name) {
		return fmt.Errorf("invalid profile %q: start with a lowercase letter and use only lowercase letters, digits, - and _", name)
	}
	return nil
}

// Dir is the state directory of the selected profile's board.
func Dir(root string) string {
	if p := Profile(); p != "" {
		return MainDir(root) + "+" + p
	}
	return MainDir(root)
}

// BoardDirs are the state directories of the project's main board and of
// every profile's board.
func BoardDirs(root string) []string {
	main := MainDir(root)
	profiles, _ := filepath.Glob(main + "+*")
	return append([]string{main}, profiles...)
}

// MainDir is the project's main board's state directory, keyed by its root path.
func MainDir(root string) string {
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

func Load(root string) (*State, error) { return LoadDir(Dir(root)) }

// LoadDir loads the board kept in the state directory dir.
func LoadDir(dir string) (*State, error) {
	s := &State{}
	data, err := os.ReadFile(stateFile(dir))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(data, s); err != nil {
			return nil, err
		}
		s.savedFile = stateFile(dir)
		s.saved, _ = json.Marshal(s)
	}
	if err := s.loadArchive(dir); err != nil {
		return nil, err
	}
	s.NextNumber = max(s.NextNumber, 1)
	for t := range s.All() {
		s.NextNumber = max(s.NextNumber, t.Number+1)
	}
	return s, nil
}

// loadArchive reads archive.json, dropping cards that state.json also holds,
// which a crash between the two writes leaves behind.
func (s *State) loadArchive(dir string) error {
	file := archiveFile(dir)
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) && s.HasArchive {
		return fmt.Errorf("%s is missing, but state.json says archived cards were saved there; restore it, or create it containing {\"tasks\":[]} to start without them", file)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var a archive
	if err := json.Unmarshal(data, &a); err != nil {
		return fmt.Errorf("archived cards in %s can't be read (%w); fix the file, or replace it with {\"tasks\":[]} to start without them", file, err)
	}
	s.archiveFile = file
	for _, t := range a.Tasks {
		if find(s.Tasks, t.ID) != nil {
			s.archiveDirty, s.syncState = true, true
			continue
		}
		s.Archive = append(s.Archive, t)
	}
	return nil
}

// Save writes atomically so a crash never leaves a truncated state file. Of
// state.json and archive.json, the one that gained a card is written first, so
// a crash between them never loses one.
func (s *State) Save(root string) error {
	dir := Dir(root)
	s.HasArchive = len(s.Archive)+len(s.thawed) > 0
	if s.archiveFirst || s.HasArchive && archiveFile(dir) != s.archiveFile {
		if err := s.saveArchive(dir); err != nil {
			return err
		}
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	file := stateFile(dir)
	if s.syncState {
		if err := writeDurable(file, data); err != nil {
			return err
		}
		s.savedFile, s.saved, s.syncState = file, data, false
	} else if file != s.savedFile || !bytes.Equal(data, s.saved) || !exists(file) {
		if err := writeFile(file, data); err != nil {
			return err
		}
		s.savedFile, s.saved = file, data
	}
	s.dropDeletedThawed()
	return s.saveArchive(dir)
}

// dropDeletedThawed forgets the archived records of thawed cards that were
// since deleted. Called once state.json no longer holds them.
func (s *State) dropDeletedThawed() {
	n := len(s.thawed)
	s.thawed = slices.DeleteFunc(s.thawed, func(t *Task) bool { return find(s.Tasks, t.ID) == nil })
	if len(s.thawed) != n {
		s.archiveDirty = true
	}
}

func (s *State) saveArchive(dir string) error {
	file := archiveFile(dir)
	archived := slices.Concat(s.Archive, s.thawed)
	if !s.archiveDirty {
		if len(archived) == 0 || file == s.archiveFile && exists(file) {
			return nil
		}
	}
	data, err := json.Marshal(archive{Tasks: archived})
	if err != nil {
		return err
	}
	if err := writeDurable(file, data); err != nil {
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

// writeDurable is writeFile synced to disk, rename included, so a later write
// of state.json can't reach the disk before it after a power loss.
func writeDurable(file string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(file+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(file+".tmp", file); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(file))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func exists(file string) bool {
	_, err := os.Stat(file)
	return err == nil
}
