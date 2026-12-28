// Package engine owns the board state and implements the transition
// rules: moving a card into an agent column creates its worktree unless the
// column skips it, starts or resumes its agent, and runs the column's
// automations.
//
// Locking: mu guards state and board and is only held briefly. Each task also
// has its own lock, held for a whole transition, so slow work (git, tmux,
// scripts) on one task never blocks the UI or other tasks.
package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/aapzu/drover/internal/agent"
	"github.com/aapzu/drover/internal/claude"
	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/gitx"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/linear"
	"github.com/aapzu/drover/internal/store"
	"github.com/aapzu/drover/internal/tmux"
)

// ErrDirty is returned when archiving a card would delete uncommitted work.
var ErrDirty = errors.New("worktree has uncommitted changes")

type Engine struct {
	Root                 string
	ProjectName          string
	PRPollInterval       time.Duration
	ReleaseFetchInterval time.Duration
	// InboxHeld is set when the caller holds the board lock for Run.
	InboxHeld bool
	exe       string
	isRepo    bool
	repoURL   string
	linear    *linear.Client
	lastPoll  time.Time
	// pollingExternal is set while a pollExternal follow-up runs.
	pollingExternal atomic.Bool

	lastPRPoll       time.Time
	lastReleaseFetch time.Time
	prPolling        atomic.Bool
	prScanErrs       map[string]string
	branchPRErrs     map[string]string
	branchPRNotice   string
	meMu             sync.Mutex
	me               string
	meErr            error
	meFailedAt       time.Time
	settingsMu       sync.Mutex
	settings         map[string]cachedSettings

	version atomic.Uint64
	checked struct {
		version uint64
		data    []byte
	}

	mu         sync.Mutex
	state      *store.State
	dirty      bool
	lastSave   time.Time
	board      *config.Board
	boardFound bool
	boardStamp string

	taskLocks sync.Map
	typing    sync.Map // tmux session name -> *sync.Mutex
	launching sync.Map // tmux session names dequeued but not yet started
	busy      sync.Map // task id -> what a move is doing, shown on the card
	notices   chan string
	work      sync.WaitGroup
	stopping  context.Context
	stop      context.CancelFunc

	focusMu            sync.Mutex
	focused            string
	alerted            map[string]time.Time
	lost               []LostAgent
	idleStopping       sync.Map
	backgroundScanning sync.Map
	scheduleScanning   sync.Map
}

// Executable is the path of the running drover binary, symlinks resolved.
func Executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, nil
}

func New(root string) (*Engine, error) {
	exe, err := Executable()
	if err != nil {
		return nil, err
	}
	migrated, err := config.MigrateRepoFiles(root)
	if err != nil {
		return nil, err
	}
	board, found, err := config.Load(root)
	if err != nil {
		return nil, err
	}
	state, err := store.Load(root)
	if err != nil {
		return nil, fmt.Errorf("load task state: %w", err)
	}
	if state.Freeze(cold) > 0 {
		if err := state.Save(root); err != nil {
			return nil, fmt.Errorf("move archived cards to archive.json: %w", err)
		}
	}
	e := &Engine{
		Root:                 root,
		ProjectName:          filepath.Base(root),
		PRPollInterval:       time.Minute,
		ReleaseFetchInterval: 5 * time.Minute,
		exe:                  exe,
		isRepo:               gitx.HasCommits(root),
		state:                state,
		board:                board,
		boardFound:           found,
		notices:              make(chan string, 64),
		prScanErrs:           map[string]string{},
		branchPRErrs:         map[string]string{},
		alerted:              map[string]time.Time{},
	}
	e.stopping, e.stop = context.WithCancel(context.Background())
	e.boardStamp = config.Stamp(root)
	if client, ok := linear.FromEnv(); ok {
		e.linear = client
	}
	if e.isRepo {
		e.repoURL = gitx.WebURL(root)
		gitx.EnsureExcluded(root, board.WorktreesPath(root))
	}
	if migrated != "" {
		e.notify("Moved the repo's drover.json settings to %s; the repo files are no longer read and can be deleted", migrated)
	}
	e.reconcile()
	e.migrateTodo()
	return e, nil
}

// Exe is the drover binary that agents and the assistant call back into.
func (e *Engine) Exe() string { return e.exe }

// Notices delivers short messages the UI should flash.
func (e *Engine) Notices() <-chan string { return e.notices }

func (e *Engine) notify(format string, args ...any) {
	select {
	case e.notices <- fmt.Sprintf(format, args...):
	default:
	}
}

type Snapshot struct {
	Board      *config.Board
	BoardFound bool
	Tasks      []*store.Task
	// Busy maps task ids to the step a move is on, such as "creating worktree".
	Busy map[string]string
	// Running agents count against MaxConcurrent; the rest queue.
	Running, MaxConcurrent int
	// Live maps task ids to the tmux session of their running agent, so the
	// UI can look one up without taking the engine's lock.
	Live map[string]string
	// RepoURL is the web address of the repo's origin, or "" without one.
	RepoURL string
	// At is when the state was read, under the engine's lock. A snapshot with
	// an earlier At is older.
	At time.Time
	// Version is the engine's Version when the state was read: a later
	// snapshot with the same Version holds the same state.
	Version uint64
}

// Version changes whenever a new Snapshot may differ from the last one.
func (e *Engine) Version() uint64 { return e.version.Load() }

func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	version := e.version.Load()
	busy := map[string]string{}
	e.busy.Range(func(id, what any) bool {
		busy[id.(string)] = what.(string)
		return true
	})
	// Archived cards never change, so the snapshot shares them, first so the
	// newest card stays last.
	tasks := make([]*store.Task, 0, len(e.state.Archive)+len(e.state.Tasks))
	tasks = append(tasks, e.state.Archive...)
	live := map[string]string{}
	for _, t := range e.state.Tasks {
		tasks = append(tasks, t.Clone())
		if name, ok := e.liveSession(t); ok {
			live[t.ID] = name
		}
	}
	snap := Snapshot{Board: e.board, BoardFound: e.boardFound, Tasks: tasks, Busy: busy, Live: live, Running: e.runningCount(), MaxConcurrent: e.limit(), RepoURL: e.repoURL, At: time.Now(), Version: version}
	if checkTouched {
		e.checkVersion(snap)
	}
	return snap
}

// checkVersion panics when snap differs from the last snapshot of the same
// version: a change was made without touch.
func (e *Engine) checkVersion(snap Snapshot) {
	data, _ := json.Marshal(struct {
		Board      *config.Board
		BoardFound bool
		Tasks      []*store.Task
		Busy       map[string]string
	}{snap.Board, snap.BoardFound, snap.Tasks, snap.Busy})
	if snap.Version == e.checked.version && e.checked.data != nil && !bytes.Equal(data, e.checked.data) {
		panic("engine: snapshot changed without a version bump")
	}
	e.checked.version, e.checked.data = snap.Version, data
}

func (e *Engine) setBusy(id, what string) {
	if what == "" {
		e.busy.Delete(id)
	} else {
		e.busy.Store(id, what)
	}
	e.version.Add(1)
}

// saveBackstop bounds how long a change made without touch stays unsaved,
// such as a transcript scan's offset.
const saveBackstop = 30 * time.Second

// checkTouched makes track panic when fn changed the state without touch.
// Tests turn it on.
var checkTouched = false

// with runs fn under mu and persists the state afterwards.
func (e *Engine) with(fn func()) {
	e.track(func() {
		fn()
		e.touch()
	})
}

// track runs fn under mu and persists the state if fn called touch, or
// earlier code did, or the last save is older than saveBackstop.
func (e *Engine) track(fn func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var before []byte
	if checkTouched && !e.dirty {
		before, _ = json.Marshal(e.state)
	}
	fn()
	if before != nil && !e.dirty {
		if after, _ := json.Marshal(e.state); !bytes.Equal(before, after) {
			panic("engine: state changed without touch")
		}
	}
	if !e.dirty && time.Since(e.lastSave) < saveBackstop {
		return
	}
	if err := e.state.Save(e.Root); err != nil {
		e.notify("save failed: %v", err)
		return
	}
	e.dirty = false
	e.lastSave = time.Now()
}

// touch marks the state as changed, so the next with or track saves it and
// the next Snapshot is new. Called with mu held.
func (e *Engine) touch() {
	e.dirty = true
	e.version.Add(1)
}

// later runs fn under mu and leaves the save to the next tick, so a burst of
// background updates is saved once.
func (e *Engine) later(fn func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	fn()
	e.touch()
}

// find returns the card id, thawing it when it is archived. Called with mu held.
func (e *Engine) find(id string) *store.Task {
	if t := e.active(id); t != nil {
		return t
	}
	if t := e.state.Thaw(id); t != nil {
		e.touch()
		return t
	}
	return nil
}

// active returns the card id unless it is archived, for lookups that change
// nothing and have nothing to do with archived cards. Called with mu held.
func (e *Engine) active(id string) *store.Task {
	for _, t := range e.state.Tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// byNumber returns card #n, thawing it when it is archived. Called with mu held.
func (e *Engine) byNumber(n int) *store.Task {
	if t := e.state.ByNumber(n); t != nil {
		return e.find(t.ID)
	}
	return nil
}

// cold reports whether a group can move to the archive: every card archived,
// no worktree left and no agent that may still run. Freeze only runs at
// startup, before background work holds any card it could still change.
func cold(group []*store.Task) bool {
	if group[0].WorktreePath != "" || agentRunning(group[0]) {
		return false
	}
	for _, t := range group {
		if !t.Archived {
			return false
		}
	}
	return true
}

func (e *Engine) lockTask(id string) func() {
	l, _ := e.taskLocks.LoadOrStore(id, &sync.Mutex{})
	mu := l.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (e *Engine) logf(t *store.Task, format string, args ...any) {
	e.with(func() { t.AddLog(fmt.Sprintf(format, args...)) })
}

// WriteDefaultBoard writes the built-in board to the project config file.
func (e *Engine) WriteDefaultBoard() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.boardFound {
		return nil
	}
	if err := config.WriteDefaultBoard(e.Root, config.Project); err != nil {
		return err
	}
	e.boardFound = true
	e.version.Add(1)
	return nil
}

func (e *Engine) worktreesDir() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.board.WorktreesPath(e.Root)
}

// worktreeFolderPrefix marks the folders the board creates, so a shared
// directory such as .claude/worktrees can also hold other tools' worktrees.
func worktreeFolderPrefix() string {
	if p := store.Profile(); p != "" {
		return "drover-" + p + "-"
	}
	return "drover-"
}

func worktreeFolder(number int) string {
	return fmt.Sprintf("%s%d", worktreeFolderPrefix(), number)
}

// boardWorktree matches a folder made by one of the project's boards, with
// the board's profile, if any, and the card number.
var boardWorktree = regexp.MustCompile(`^drover-(?:(` + store.ProfilePattern + `)-)?([0-9]+)$`)

// folderBoard is the profile of the board that made folder, "" for the main
// board; ok is false when no board made it.
func folderBoard(folder string) (profile string, ok bool) {
	m := boardWorktree.FindStringSubmatch(folder)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// madeByABoard reports whether path is in a worktree that this or another of
// the project's boards made.
func (e *Engine) madeByABoard(path string) bool {
	if agent.Within(filepath.Join(e.Root, config.DefaultWorktreesDir), path) {
		return true
	}
	folder, ok := worktreeSubfolder(e.worktreesDir(), path)
	if !ok {
		return false
	}
	_, ok = folderBoard(folder)
	return ok
}

// ownsWorktree reports whether path is in one of this board's folders of the
// configured worktrees directory, or, for the main board, anywhere under the
// default one except in a profile's folders.
func (e *Engine) ownsWorktree(path string) bool {
	if folder, ok := worktreeSubfolder(filepath.Join(e.Root, config.DefaultWorktreesDir), path); ok {
		profile, made := folderBoard(folder)
		if made && profile == store.Profile() || !made && store.Profile() == "" {
			return true
		}
	}
	folder, ok := worktreeSubfolder(e.worktreesDir(), path)
	if !ok {
		return false
	}
	profile, made := folderBoard(folder)
	return made && profile == store.Profile()
}

// worktreeSubfolder is the folder of dir that path is in.
func worktreeSubfolder(dir, path string) (string, bool) {
	rel, err := filepath.Rel(dir, path)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	folder, _, _ := strings.Cut(rel, string(filepath.Separator))
	return folder, true
}

// ReloadBoard picks up a settings change straight away rather than on the next tick.
func (e *Engine) ReloadBoard() { e.reload(false) }

// Board is the board as last loaded from the global and project config files.
func (e *Engine) Board() *config.Board {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.board
}

// reloadBoard picks up edits to the config files made while
// the TUI runs.
func (e *Engine) reloadBoard() { e.reload(true) }

// reload loads the board if the files changed. notice controls the "Reloaded"
// message; load errors are always reported.
func (e *Engine) reload(notice bool) {
	stamp := config.Stamp(e.Root)
	e.mu.Lock()
	unchanged := stamp == e.boardStamp
	e.mu.Unlock()
	if unchanged {
		return
	}
	board, found, err := config.Load(e.Root)
	e.mu.Lock()
	e.boardStamp = stamp
	if err == nil {
		e.board, e.boardFound = board, found
		e.version.Add(1)
	}
	e.mu.Unlock()
	if err != nil {
		e.notify("board config: %v", err)
		return
	}
	if e.isRepo {
		gitx.EnsureExcluded(e.Root, board.WorktreesPath(e.Root))
	}
	e.migrateTodo()
	if notice {
		e.notify("Reloaded config")
	}
}

// migrateTodo moves the cards still in a removed To Do column to the first
// column. Its conversation is resumed from the first column.
func (e *Engine) migrateTodo() {
	e.mu.Lock()
	legacy := e.board.LegacyTodo
	first := e.board.FirstColumn()
	var ids []string
	for _, t := range e.state.Tasks {
		if slices.Contains(legacy, t.ColumnID) {
			ids = append(ids, t.ID)
		}
	}
	e.mu.Unlock()
	moved := 0
	for _, id := range ids {
		t, owner, unlock := e.lockGroup(id)
		e.mu.Lock()
		stale := t != nil && slices.Contains(legacy, t.ColumnID)
		drives := stale && t == owner && store.Driver(e.state.Tasks, owner) == t
		e.mu.Unlock()
		if stale {
			moved++
			drop := false
			if drives {
				_, err := e.stopSessions(owner, "", store.StatusSuspended)
				drop = err == nil
			}
			e.with(func() {
				if drop {
					e.dropUnstarted(t)
				}
				t.AddLog(fmt.Sprintf("Moved to %s: the To Do column was removed", first.Name))
				t.ColumnID = first.ID
			})
		}
		unlock()
	}
	if moved > 0 {
		e.notify("The To Do column was removed: moved %d cards to %s", moved, first.Name)
	}
}

// dropUnstarted forgets t's sessions that never recorded a conversation, so
// the card reads as not started. Called with mu held.
func (e *Engine) dropUnstarted(t *store.Task) {
	for key, s := range t.Sessions {
		if s.Status != store.StatusExternal && !e.talkedTo(t, key) {
			delete(t.Sessions, key)
		}
	}
}

// talkedTo reports whether s got a prompt, counting the one whose hook event
// the board has not read yet. An unreadable event log counts as talked to, so
// nothing is thrown away on a guess. Called with mu held.
func (e *Engine) talkedTo(t *store.Task, key string) bool {
	s := t.Sessions[key]
	if s.Started {
		return true
	}
	events, _, err := agent.ReadEvents(filepath.Join(e.sessionDir(t, key), "events.jsonl"), s.EventsOffset)
	if err != nil {
		return true
	}
	return slices.ContainsFunc(events, func(ev agent.Event) bool { return ev.Name == "UserPromptSubmit" })
}

// reconcile marks sessions whose tmux session vanished while the TUI was
// closed (reboot, manual kill) as exited, so they can be resumed. It logs how
// the ones that crashed ended and removes the dead sessions they left.
func (e *Engine) reconcile() {
	live, dead := tmux.Panes()
	reasons := exitReasons(dead)
	e.with(func() {
		for _, t := range e.state.Tasks {
			lost, found := LostAgent{}, false
			for _, s := range t.Sessions {
				if s.Status == store.StatusRunning && !live[s.Tmux] {
					lost.MidTurn = lost.MidTurn || s.Started && s.MidTurn()
					s.Status = store.StatusExited
					s.Activity = store.ActivityIdle
					if reason := reasons[s.Tmux]; reason != "" {
						t.AddLog("Agent exited" + reason)
					}
					found = true
				}
			}
			if found {
				lost.ID = store.Driver(e.state.Tasks, t).ID
				e.lost = append(e.lost, lost)
			}
		}
		for name := range dead {
			tmux.Kill(name)
		}
	})
}

// LostAgent is a card whose agent was running when the board last closed and
// whose terminal is gone. MidTurn is set when it died during a turn.
type LostAgent struct {
	ID      string
	MidTurn bool
}

// Lost returns the agents reconcile found gone on startup, once.
func (e *Engine) Lost() []LostAgent {
	e.mu.Lock()
	defer e.mu.Unlock()
	lost := e.lost
	e.lost = nil
	return lost
}

func (e *Engine) CreateTask(title, prompt string) *store.Task {
	return e.addTask(&store.Task{Title: title, Prompt: prompt})
}

// addTask gives t its id, number and timestamps and adds it to the board. A
// quick task keeps an empty column; any other task with none lands in the first
// column.
func (e *Engine) addTask(t *store.Task) *store.Task {
	e.with(func() {
		now := time.Now()
		if t.ColumnID == "" && !t.Quick {
			t.ColumnID = e.board.FirstColumn().ID
		}
		t.ID = uuid.NewString()
		t.Agent = cmp.Or(t.Agent, e.board.AgentName())
		t.Number = e.state.NextNumber
		t.CreatedAt, t.UpdatedAt = now, now
		e.state.NextNumber++
		t.AddLog("Created")
		if t.Model != "" {
			logModel(t)
		}
		e.state.Tasks = append(e.state.Tasks, t)
	})
	return t
}

// NewSession adds a card in the first column and starts its agent right away.
func (e *Engine) NewSession() (*store.Task, error) { return e.NewSessionWith(NewOptions{}) }

// NewOptions are the settings of a card that NewSessionWith starts.
type NewOptions struct {
	// Agent is the card's harness; "" is the board's default.
	Agent  string
	Model  string
	Labels []string
}

// NewSessionWith is NewSession for a card with opts.
func (e *Engine) NewSessionWith(opts NewOptions) (*store.Task, error) {
	if !harness.Valid(opts.Agent) {
		return nil, fmt.Errorf("unknown agent %q", opts.Agent)
	}
	col := e.firstColumn()
	if !col.IsAgent() {
		return nil, fmt.Errorf("%s, the first column, runs no agent; make it an agent column in your config to start sessions with n", col.Name)
	}
	return e.startSession(col, opts)
}

// NewReviewSession adds a card in the review lane's entry column and starts
// its agent right away.
func (e *Engine) NewReviewSession() (*store.Task, error) {
	e.mu.Lock()
	col, ok := e.board.ReviewEntry()
	e.mu.Unlock()
	switch {
	case !ok:
		return nil, config.ErrNoReviewLane
	case !col.IsAgent():
		return nil, fmt.Errorf("%s, where reviews start, runs no agent; make it an agent column in your config to start reviews with ctrl+n", col.Name)
	}
	return e.startSession(col, NewOptions{})
}

// NewQuick adds a quick task and starts its agent in a worktree of its own, or
// in the main checkout when quickWorkdir says so.
func (e *Engine) NewQuick() (*store.Task, error) {
	e.mu.Lock()
	col := e.board.QuickColumn()
	e.mu.Unlock()
	return e.startCard(e.addTask(&store.Task{Quick: true}), col, false, "quick task")
}

// startSession adds a card in col and starts its agent, on opts.Model when it
// is set and on col's model otherwise.
func (e *Engine) startSession(col config.Column, opts NewOptions) (*store.Task, error) {
	t := &store.Task{ColumnID: col.ID, Model: opts.Model, Agent: opts.Agent, Labels: store.NormalizeLabels(opts.Labels)}
	return e.startCard(e.addTask(t), col, true, "session")
}

// startCard starts task's agent under col, running col's enter group when
// runEnter is set, and discards the card if that fails.
func (e *Engine) startCard(task *store.Task, col config.Column, runEnter bool, what string) (*store.Task, error) {
	_, owner, unlock := e.lockGroup(task.ID)
	defer unlock()
	if err := e.activate(task, col, col, "", runEnter, true); err != nil {
		return task, errors.Join(fmt.Errorf("starting %s: %w", what, err), e.discardCard(task, owner))
	}
	return task, nil
}

// discardCard deletes a card that was never used, with its worktree and its
// branch if it has them, and tells you when the branch stays. A worktree whose setup failed
// before it was recorded on the card is removed too. The caller holds the
// group lock.
func (e *Engine) discardCard(t, owner *store.Task) error {
	e.mu.Lock()
	branch, unrecorded := t.Branch, ""
	base, defaultBase := t.BaseBranch, e.board.DefaultBaseBranch
	if t.WorktreePath == "" && e.isRepo {
		folder := filepath.Join(e.board.WorktreesPath(e.Root), worktreeFolder(t.Number))
		if _, err := os.Stat(filepath.Join(folder, ".git")); err == nil {
			unrecorded, branch = folder, gitx.BranchName(t.Title, t.ID)
		}
	}
	e.mu.Unlock()
	if err := e.deleteCard(t, owner); err != nil {
		return err
	}
	if unrecorded != "" {
		gitx.RemoveWorktree(e.Root, unrecorded)
	}
	if branch != "" {
		resolved, err := gitx.ResolveBase(e.Root, base, defaultBase)
		if err == nil {
			err = gitx.DeleteUnusedBranch(e.Root, branch, resolved)
		}
		if err != nil {
			e.notify("couldn't delete the unused branch %s: %v", branch, err)
		}
	}
	return nil
}

// DiscardSilent deletes a new card whose agent never got a message, and stops
// the agent, its worktree and its unused branch. A card that is titled, has a
// prompt or an issue, has left the first column or the review lane's entry
// column, has a started conversation or has uncommitted changes in its
// worktree is kept. A quick task has no column, so it counts as at the start.
func (e *Engine) DiscardSilent(id string) error {
	t, owner, unlock := e.lockGroup(id)
	defer unlock()
	if t == nil {
		return nil
	}
	e.mu.Lock()
	s := t.Sessions[store.MainSession]
	entry, _ := e.board.ReviewEntry()
	atStart := t.Quick || t.ColumnID == e.board.FirstColumn().ID || t.ColumnID == entry.ID
	silent := s != nil && t.Title == "" && t.Prompt == "" && t.Issue == nil && atStart && !e.talkedTo(t, store.MainSession)
	path := t.WorktreePath
	e.mu.Unlock()
	if !silent || gitx.Dirty(path, e.Root) {
		return nil
	}
	return e.discardCard(t, owner)
}

func (e *Engine) EditTask(id, title, prompt string) {
	e.with(func() {
		if t := e.find(id); t != nil {
			t.Title, t.Prompt = title, prompt
		}
	})
}

// RenameTask changes a card's title and leaves its prompt alone.
func (e *Engine) RenameTask(id, title string) {
	e.with(func() {
		if t := e.find(id); t != nil {
			t.Title = title
		}
	})
}

// DeleteTask stops the agent and removes the worktree. The branch is kept so
// no committed work is lost. A card that shares its session with other cards
// is removed alone, and the agent keeps working for the rest.
func (e *Engine) DeleteTask(id string) error {
	t, owner, unlock := e.lockGroup(id)
	defer unlock()
	if t == nil {
		return nil
	}
	return e.deleteCard(t, owner)
}

// deleteCard is DeleteTask once the card's group is locked.
func (e *Engine) deleteCard(t, owner *store.Task) error {
	e.mu.Lock()
	members := store.Members(e.state.Tasks, owner)
	e.mu.Unlock()
	if len(members) == 1 {
		e.stopSessions(t, "", store.StatusExited)
		if err := e.removeWorktree(t); err != nil {
			return err
		}
	}
	e.with(func() {
		delete(e.branchPRErrs, t.ID)
		if len(members) > 1 && t == owner {
			e.handOver(owner, members[1])
		}
		for i, x := range e.state.Tasks {
			if x.ID == t.ID {
				e.state.Tasks = append(e.state.Tasks[:i], e.state.Tasks[i+1:]...)
				break
			}
		}
	})
	if len(members) > 1 {
		heir := owner
		if t == owner {
			heir = members[1]
		}
		return e.releaseIdle(heir)
	}
	return nil
}

// HideTask hides a card from the board in any column, or shows it again.
func (e *Engine) HideTask(id string, hidden bool) error {
	t, _, unlock := e.lockGroup(id)
	defer unlock()
	if t == nil {
		return errors.New("task not found")
	}
	e.with(func() {
		t.Hidden = hidden
		if hidden {
			t.AddLog("Hidden")
		} else {
			t.AddLog("Unhidden")
		}
	})
	return nil
}

// PinTask pins a card to the top of its column, or unpins it.
func (e *Engine) PinTask(id string, pinned bool) error {
	t, _, unlock := e.lockGroup(id)
	defer unlock()
	if t == nil {
		return errors.New("task not found")
	}
	e.with(func() {
		t.Pinned = pinned
		if pinned {
			t.AddLog("Pinned")
		} else {
			t.AddLog("Unpinned")
		}
	})
	return nil
}

// SetLabels adds and removes labels on a card and returns its labels.
func (e *Engine) SetLabels(id string, add, remove []string) ([]string, error) {
	t, _, unlock := e.lockGroup(id)
	defer unlock()
	if t == nil {
		return nil, errors.New("task not found")
	}
	var labels []string
	e.with(func() {
		if t.SetLabels(add, remove) {
			t.AddLog(labelsLog(t.Labels))
		}
		labels = slices.Clone(t.Labels)
	})
	return labels, nil
}

// RenameLabel renames a label on every card, archived ones included.
func (e *Engine) RenameLabel(label, name string) {
	e.eachLabelled(label, func(t *store.Task) bool { return t.RenameLabel(label, name) })
}

// RemoveLabel takes a label off every card, archived ones included.
func (e *Engine) RemoveLabel(label string) {
	e.eachLabelled(label, func(t *store.Task) bool { return t.SetLabels(nil, []string{label}) })
}

func (e *Engine) eachLabelled(label string, change func(*store.Task) bool) {
	e.with(func() {
		e.state.EachLabelled(label, func(t *store.Task) {
			if change(t) {
				t.AddLog(labelsLog(t.Labels))
			}
		})
	})
}

func labelsLog(labels []string) string {
	if len(labels) == 0 {
		return "Removed all labels"
	}
	return "Labels: " + strings.Join(labels, ", ")
}

// ArchiveTask hides a card in Done from the board, or shows it again.
// Archiving removes the worktree once every card sharing it is archived; a
// dirty one is kept and ErrDirty returned unless force is set.
func (e *Engine) ArchiveTask(id string, archived, force bool) error {
	t, owner, unlock := e.lockGroup(id)
	defer unlock()
	if t == nil {
		return errors.New("task not found")
	}
	e.mu.Lock()
	col, _, _ := e.board.Column(t.ColumnID)
	e.mu.Unlock()
	if !col.IsDone() {
		return fmt.Errorf("#%d is not in Done", t.Number)
	}
	if archived {
		if err := e.freeWorktree(owner, t, force); err != nil {
			return err
		}
	}
	e.with(func() {
		t.Archived = archived
		if archived {
			t.AddLog("Archived")
		} else {
			restore(t)
		}
	})
	return nil
}

// restore brings an archived card back to the board. Called with mu held.
func restore(t *store.Task) {
	t.Archived = false
	t.UpdatedAt = time.Now()
	t.AddLog("Restored from the archive")
}

// ArchiveColumn archives every card in a Done column that isn't hidden and
// returns how many were. Worktrees with uncommitted changes are kept.
func (e *Engine) ArchiveColumn(colID string) int {
	n := 0
	var owners []string
	e.with(func() {
		if col, _, _ := e.board.Column(colID); !col.IsDone() {
			return
		}
		for _, t := range e.state.Tasks {
			if t.ColumnID == colID && !t.Archived && !t.Hidden {
				t.Archived = true
				t.AddLog("Archived")
				owners = append(owners, e.owner(t).ID)
				n++
			}
		}
	})
	e.releaseArchived(owners)
	return n
}

// archiveStale archives cards that have sat in Done for archiveDoneAfter and
// tells you, as they vanish from the board. The returned follow-up removes
// their worktrees; it is nil when nothing was archived.
func (e *Engine) archiveStale(now time.Time) func() {
	after := e.board.ArchiveAfter()
	if after == 0 {
		return nil
	}
	var owners []string
	for _, t := range e.state.Tasks {
		if t.Archived || now.Sub(t.UpdatedAt) <= after {
			continue
		}
		if col, _, _ := e.board.Column(t.ColumnID); !col.IsDone() {
			continue
		}
		owner := e.owner(t)
		if agentRunning(owner) {
			continue
		}
		t.Archived = true
		e.touch()
		t.AddLog("Archived after " + e.board.ArchiveDoneAfter + " in Done")
		owners = append(owners, owner.ID)
	}
	if len(owners) == 0 {
		return nil
	}
	e.notify("Archived %d cards after %s in Done. v shows them.", len(owners), e.board.ArchiveDoneAfter)
	return func() { e.releaseArchived(owners) }
}

func (e *Engine) WorktreeDirty(id string) bool {
	e.mu.Lock()
	t := e.find(id)
	path := ""
	if t != nil {
		path = e.owner(t).WorktreePath
	}
	e.mu.Unlock()
	return gitx.Dirty(path, e.Root)
}

type MoveOptions struct {
	// Message is sent to the agent after the move (move_to_column rows).
	Message string
	// evict marks a move you made, which may suspend an idle agent to free a
	// slot; automation moves queue instead.
	evict bool
	// skipEnter leaves out the target's enter group.
	skipEnter bool
}

// Move transitions a task into the column with id targetID.
func (e *Engine) Move(id, targetID string, opts MoveOptions) error {
	_, _, unlock := e.lockGroup(id)
	defer unlock()
	opts.evict = true
	return e.moveLocked(id, targetID, opts)
}

// moveLocked moves one card. The caller holds its group's lock. A card that
// shares its session with other cards only stops the agent once no card in the
// group needs it.
func (e *Engine) moveLocked(id, targetID string, opts MoveOptions) error {
	e.mu.Lock()
	t := e.find(id)
	board := e.board
	var owner *store.Task
	var from config.Column
	othersActive, othersEnded := false, true
	var nextDriver string
	if t != nil {
		owner = e.owner(t)
		ownerRunning := live(owner.Sessions[store.MainSession])
		from, _, _ = board.Column(t.ColumnID)
		for _, m := range store.Members(e.state.Tasks, owner) {
			if m == t {
				continue
			}
			col, _, _ := board.Column(m.ColumnID)
			if isAgentColumn(col) || col.KeepAgent && ownerRunning {
				othersActive = true
				if nextDriver == "" || isAgentColumn(col) {
					nextDriver = m.ID
				}
			}
			othersEnded = othersEnded && col.IsDone()
		}
	}
	e.mu.Unlock()
	if t == nil {
		return errors.New("task not found")
	}
	if t.Quick {
		return fmt.Errorf("#%d is a quick task and has no columns", t.Number)
	}
	target, _, ok := board.Column(targetID)
	if !ok {
		return fmt.Errorf("unknown column %s", targetID)
	}
	if from.ID == target.ID {
		return nil
	}
	ending := target.IsDone() && othersEnded
	external := e.externalCheck(owner)
	if external != nil && ending {
		return external
	}
	e.mu.Lock()
	drives := isAgentColumn(target) || store.Driver(e.state.Tasks, owner) == t
	sess := owner.Sessions[store.MainSession]
	keeps := live(sess) && target.KeepAgent && drives
	e.mu.Unlock()

	e.with(func() {
		t.ColumnID = target.ID
		t.UpdatedAt = time.Now()
		if opts.evict {
			t.PRMovePending = false
		}
		if t.PR != nil {
			t.PR.MergeMovePending = false
		}
		if drives {
			owner.Visit++
			for _, s := range owner.Sessions {
				s.TurnInVisit = false
				s.TurnEndRow = ""
				s.StopPending = false
			}
		}
		t.Archived = false
		t.AddLog(fmt.Sprintf("Moved %s → %s", from.Name, target.Name))
	})

	if !isAgentColumn(target) && !target.IsDone() && !opts.skipEnter {
		defer e.runEnterGroup(t, e.withoutAgent(t, target.Automations.OnEnter), groupContext{from: from, to: target})
	}
	switch {
	case !isAgentColumn(target) && othersActive:
		if drives {
			e.with(func() { owner.ActiveCard = nextDriver })
		}
		return nil
	case keeps:
		return nil
	case target.IsDone():
		e.stopSessions(owner, "", store.StatusSuspended)
		return nil
	case !isAgentColumn(target):
		e.stopOrDefer(owner)
		return nil
	case external != nil:
		e.logf(t, "Not starting an agent: its conversation is still running in another terminal")
		return nil
	default:
		return e.activate(t, target, from, opts.Message, !opts.skipEnter, opts.evict)
	}
}

// stopOrDefer stops owner's sessions.
func (e *Engine) stopOrDefer(owner *store.Task) {
	e.mu.Lock()
	sess := owner.Sessions[store.MainSession]
	busy := live(sess) && (sess.Activity == store.ActivityThinking || sess.HasBackground())
	wait := ""
	if busy {
		sess.StopPending = true
		sess.RespawnPending = false
		e.touch()
		wait = stopWait(sess)
	}
	e.mu.Unlock()
	if !busy {
		e.stopSessions(owner, "", store.StatusSuspended)
		return
	}
	e.stopSessions(owner, store.MainSession, store.StatusSuspended)
	e.logf(owner, "Agent stops when %s", wait)
}

// stopWait is what a pending stop of s waits for. Called with mu held.
func stopWait(s *store.Session) string {
	if s.Activity == store.ActivityIdle && s.HasBackground() {
		return "its background tasks finish"
	}
	return "its current turn ends"
}

// Start resumes or starts the agent for a task in place. A card that never had
// an agent runs its agent column's enter automations, as entering it would;
// otherwise they are not run again.
func (e *Engine) Start(id string) error {
	return e.start(id, "")
}

// Restore starts a lost agent like Start, telling it to continue its turn when
// midTurn is set.
func (e *Engine) Restore(id string, midTurn bool) error {
	if !midTurn {
		return e.start(id, "")
	}
	return e.start(id, agent.ContinuePrompt)
}

func (e *Engine) start(id, message string) error {
	t, owner, unlock := e.lockGroup(id)
	defer unlock()
	if t == nil {
		return errors.New("task not found")
	}
	return e.startLocked(t, owner, message)
}

// startLocked is Start with the group lock held, typing message once the
// agent is ready.
func (e *Engine) startLocked(card, owner *store.Task, message string) error {
	if err := e.externalCheck(owner); err != nil {
		return err
	}
	col, err := e.startColumn(card)
	if err != nil {
		return err
	}
	e.mu.Lock()
	entering := len(owner.Sessions) == 0 && col.IsAgent()
	e.mu.Unlock()
	return e.activate(card, col, col, message, entering, true)
}

// TakeOver kills the process running the task's conversation in another
// terminal and resumes the conversation on the board.
func (e *Engine) TakeOver(id string) error {
	t, owner, unlock := e.lockGroup(id)
	defer unlock()
	if t == nil {
		return errors.New("task not found")
	}
	col, err := e.startColumn(t)
	if err != nil {
		return err
	}
	for range 3 {
		if e.externalCheck(owner) == nil {
			return e.activate(t, col, col, "", false, true)
		}
		l, err := e.takeable(owner)
		if err != nil {
			return err
		}
		pid := l.PID
		if pid != 0 {
			if err := agent.Terminate(pid); err != nil {
				e.logf(t, "Stopping agent in another terminal (pid %d) failed: %v", pid, err)
				return err
			}
		}
		e.with(func() {
			if s := externalSession(owner); s != nil {
				s.Status, s.Activity, s.Pending = store.StatusSuspended, store.ActivityIdle, nil
			}
			if pid != 0 {
				t.AddLog(fmt.Sprintf("Stopped agent in another terminal (pid %d) to resume it here", pid))
			}
		})
	}
	return fmt.Errorf("#%d keeps restarting in another terminal; exit it there", t.Number)
}

// takeable is externalLive for stopping the process. It refuses when the
// process may be running another conversation.
func (e *Engine) takeable(t *store.Task) (claude.Live, error) {
	l, ok := e.externalLive(t)
	e.mu.Lock()
	defer e.mu.Unlock()
	s := externalSession(t)
	if s != nil && (l.Guess || !ok && !harness.For(s.Agent).ListsRunning()) {
		return claude.Live{}, fmt.Errorf("can't tell which %s terminal in %s runs #%d; quit it there", sessionName(s.Agent), t.WorktreePath, t.Number)
	}
	return l, nil
}

// externalLive is the running process of t's external conversation. A pid the
// board stored is not trusted: it may belong to another process by now.
func (e *Engine) externalLive(t *store.Task) (claude.Live, bool) {
	e.mu.Lock()
	s := externalSession(t)
	if s == nil {
		e.mu.Unlock()
		return claude.Live{}, false
	}
	h, id := harness.For(s.Agent), s.AgentSessionID
	e.mu.Unlock()
	l, ok := h.Running()[id]
	return l, ok
}

// startColumn returns the column t's agent would run in. A card in Done is
// refused while it shares its agent with a card outside Done, which drives it.
func (e *Engine) startColumn(t *store.Task) (config.Column, error) {
	e.mu.Lock()
	col, _, _ := e.board.Column(t.ColumnID)
	if t.Quick {
		col = e.board.QuickColumn()
	}
	if !col.IsDone() {
		e.mu.Unlock()
		return col, nil
	}
	for _, m := range store.Members(e.state.Tasks, e.owner(t)) {
		if mc, _, _ := e.board.Column(m.ColumnID); m != t && !mc.IsDone() {
			e.mu.Unlock()
			return col, fmt.Errorf("#%d shares its agent with #%d in %s; start it there", t.Number, m.Number, mc.Name)
		}
	}
	e.mu.Unlock()
	e.with(func() {
		if t.Archived {
			restore(t)
		}
		t.UpdatedAt = time.Now()
	})
	return col, nil
}

// Suspend stops the task's agents but keeps their conversations to resume.
func (e *Engine) Suspend(id string) {
	if err := e.suspend(id); errors.Is(err, errNoRunningAgent) {
		e.notify("%v", err)
	}
}

var errNoRunningAgent = errors.New("no running agent")

// suspend is Suspend that reports a task with nothing to stop as
// errNoRunningAgent, and why an agent could not be stopped as an error.
func (e *Engine) suspend(id string) error {
	t, owner, unlock := e.lockGroup(id)
	defer unlock()
	if t == nil {
		return errors.New("task not found")
	}
	stopped, err := e.stopSessions(owner, "", store.StatusSuspended)
	if stopped > 0 {
		e.logf(t, "Agent suspended")
	}
	if err == nil && stopped == 0 {
		err = fmt.Errorf("#%d has %w", t.Number, errNoRunningAgent)
	}
	return err
}

// Handoff is an agent SuspendAll stopped. SessionID is the conversation to
// continue with `claude --resume`, or empty if the agent never started one.
type Handoff struct {
	Number    int
	Title     string
	Dir       string
	SessionID string
	Agent     string
}

// SuspendAll suspends every running or queued agent at once and returns the
// conversations to resume elsewhere, which externalCheck then guards.
func (e *Engine) SuspendAll() []Handoff {
	var owners []string
	var out []Handoff
	e.mu.Lock()
	for _, t := range e.state.Tasks {
		if e.owner(t) != t {
			continue
		}
		active := false
		for _, s := range t.Sessions {
			if s.Status != store.StatusRunning && s.Status != store.StatusQueued {
				continue
			}
			active = true
			dir := s.Cwd
			if dir == "" {
				dir = e.dirOf(t)
			}
			h := Handoff{Number: t.Number, Title: t.Title, Dir: dir, Agent: s.Agent}
			if s.Started {
				h.SessionID = s.AgentSessionID
				// Without a list of running sessions drover can't tell when you
				// resume it elsewhere, so it can't guard the handoff.
				s.HandedOff = harness.For(s.Agent).ListsRunning()
				e.touch()
			}
			out = append(out, h)
		}
		if active {
			owners = append(owners, t.ID)
		}
	}
	e.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range owners {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.Suspend(id)
		}()
	}
	wg.Wait()
	return out
}

func (e *Engine) tmuxName(t *store.Task) string {
	project := tmux.SafeName(e.ProjectName)
	return fmt.Sprintf("%s-%d-%s", project, t.Number, t.ID[:6])
}

func (e *Engine) sessionDir(t *store.Task, key string) string {
	if s := t.Sessions[key]; s != nil && s.Dir != "" {
		return s.Dir
	}
	return filepath.Join(store.Dir(e.Root), "sessions", t.ID, key)
}

// dirOf is where t's agent runs: its worktree, or the project root before it
// has one.
func (e *Engine) dirOf(t *store.Task) string {
	if t.WorktreePath != "" {
		return t.WorktreePath
	}
	return e.Root
}

// ensureWorktree returns the directory the agent for col runs in: the owner t's
// worktree, created if needed, or the project root for a column that skips the
// worktree until the card has one. busyID is the card that shows the progress.
func (e *Engine) ensureWorktree(t *store.Task, col config.Column, busyID string) (string, error) {
	e.mu.Lock()
	path, branch, base := t.WorktreePath, t.Branch, t.BaseBranch
	title, id, number, quick := t.Title, t.ID, t.Number, t.Quick
	defaultBase := e.board.DefaultBaseBranch
	board := e.board
	imported, rootBound := false, true
	for _, s := range t.Sessions {
		imported = imported || s.Imported
		rootBound = rootBound && (!s.Started || s.Cwd == e.Root)
	}
	e.mu.Unlock()
	// An imported conversation can only be resumed from its own directory.
	if imported {
		if _, err := os.Stat(path); err != nil {
			return "", fmt.Errorf("the imported session's directory %s no longer exists", path)
		}
		return path, nil
	}
	if !e.isRepo || (path == "" && col.NoWorktree && rootBound) {
		return e.Root, nil
	}
	if path != "" {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	resolved, err := gitx.ResolveBase(e.Root, base, defaultBase)
	if err != nil {
		return "", err
	}
	if branch == "" {
		branch = gitx.BranchName(title, id)
	}
	e.setBusy(busyID, "creating worktree")
	path, err = gitx.CreateWorktree(e.Root, e.worktreesDir(), worktreeFolder(number), branch, resolved)
	if err == nil {
		if board.LinkUntracked {
			err = gitx.LinkFiles(e.Root, path, e.worktreesDir(), board.LinkFiles, board.LinkExclude)
		}
	}
	if err == nil && board.InitScript != "" && !quick {
		e.setBusy(busyID, "running init script")
		env := []string{"DROVER_PROJECTPATH=" + e.Root, "DROVER_WORKTREEPATH=" + path, "DROVER_BRANCHNAME=" + branch}
		if err = runShell(e.stopping, path, board.InitScript, env, 10*time.Minute, shellWaitDelay); err != nil {
			err = fmt.Errorf("init script: %w", err)
		}
	}
	e.setBusy(busyID, "starting agent")
	if err != nil {
		return "", err
	}
	tmux.Kill(e.shellName(t))
	e.with(func() {
		t.WorktreePath, t.Branch = path, branch
		if t.BaseBranch == "" {
			t.BaseBranch = resolved
		}
		t.AddLog(fmt.Sprintf("Worktree ready on %s (from %s)", branch, resolved))
	})
	return path, nil
}

// moveConversation moves the transcript at path into worktree's project and
// logs how that went.
func (e *Engine) moveConversation(t *store.Task, path, worktree string) {
	moved, err := claude.MoveTranscript(path, worktree)
	switch {
	case moved && err != nil:
		e.logf(t, "Moved the conversation into the worktree, but not its subagent output: %v", err)
	case moved:
		e.logf(t, "Moved the conversation into the worktree")
	case err != nil:
		e.logf(t, "Moving the conversation into the worktree failed: %v", err)
		e.notify("#%d: moving the conversation into the worktree failed, so the agent can't resume: %v", t.Number, err)
	default:
		e.logf(t, "No conversation found at %s", path)
	}
}

// carryTranscript moves a conversation still recorded under the main checkout,
// such as one from a noWorktree column or from before the To Do column was
// removed, next to worktree so `claude --resume` finds it there.
func (e *Engine) carryTranscript(t *store.Task, key, worktree string) {
	e.mu.Lock()
	s := t.Sessions[key]
	id, agent := "", ""
	if s != nil {
		id, agent = s.AgentSessionID, s.Agent
	}
	e.mu.Unlock()
	if id == "" || !harness.For(agent).MovesTranscript() {
		return
	}
	if _, err := os.Stat(claude.TranscriptPath(id, worktree)); err == nil {
		return
	}
	e.moveConversation(t, claude.TranscriptPath(id, e.Root), worktree)
}

// settingsDiffer reports whether owner's session s runs with other settings
// than col wants, or in another directory than worktree.
func settingsDiffer(s *store.Session, want config.AgentSettings, mode, worktree string) bool {
	if s.MovedFrom(worktree) {
		return true
	}
	modeDiffers := s.PermissionMode != mode
	if mode == "" {
		modeDiffers = !s.ModeInherited
	}
	return modeDiffers || s.Model != want.Model || s.Effort != want.Effort
}

// restarts reports whether switching s to col's settings needs a new process,
// which kills its background tasks, rather than a retune: a move, a mode left
// to Claude Code, or a model or effort change, since /model and /effort save
// your pick as the default for every new session.
func restarts(s *store.Session, want config.AgentSettings, mode, worktree string) bool {
	return s.MovedFrom(worktree) || s.Model != want.Model || s.Effort != want.Effort || mode == ""
}

// restarts is restarts for owner's session s in col, which a mode its harness
// can't switch to in place always needs, as does an agent whose screen asks
// about its plan or that awaitPrompt is still readying for another mode.
func (e *Engine) restarts(s *store.Session, owner *store.Task, col config.Column, mode, worktree string) bool {
	h := harness.For(s.Agent)
	readying := !h.PresetID() && s.Activity == store.ActivityStarting
	return readying || s.PlanReview || !h.SwitchesMode(mode) || restarts(s, e.agentSettings(owner, col, s.Agent), mode, worktree)
}

// dropBackground forgets s's background tasks, which stopping it kills, and
// logs the loss. Called with mu held.
func dropBackground(t *store.Task, s *store.Session) {
	if n := len(s.Background); n > 0 {
		t.AddLog(fmt.Sprintf("Stopped the agent with %d background task(s) still running; they were lost", n))
	}
	s.ForgetBackground()
}

// resumeMode is the --permission-mode to launch with. Left unset, a resumed
// conversation restores the mode in its transcript, which can still be plan
// after an approval, so a column that inherits the mode pins the last observed
// one, with plan mapped to default.
func resumeMode(want string, s *store.Session, fresh bool) string {
	switch {
	case want != "" || fresh:
		return want
	case s.PermissionMode == "plan":
		return "default"
	case !harness.For(s.Agent).ReportsMode() && !s.ModeInherited:
		// The mode of the column a Codex card left doesn't come along; one you
		// picked in Codex does.
		return ""
	default:
		return s.PermissionMode
	}
}

// switchSettings moves a live, idle agent to col's settings, in place when it
// can and by resuming it in a new process otherwise.
func (e *Engine) switchSettings(t *store.Task, key string, col config.Column, worktree string) error {
	e.mu.Lock()
	restart := e.restarts(t.Sessions[key], t, col, e.board.PermissionMode(col), worktree)
	e.mu.Unlock()
	if !restart && e.retune(t, key, col) {
		return nil
	}
	return e.restartAgent(t, key, col, worktree)
}

// restartAgent resumes a live agent in a new process with col's settings.
func (e *Engine) restartAgent(t *store.Task, key string, col config.Column, worktree string) error {
	e.mu.Lock()
	s := t.Sessions[key]
	name, lost := s.Tmux, s.HasBackground()
	if h := harness.For(s.Agent); !h.PresetID() && s.AgentSessionID == "" {
		// Without an id to resume, a new process would replace the
		// conversation with a blank one.
		t.AddLog(fmt.Sprintf("Can't switch the agent to this column's settings: %s never reported its session. Trust its hooks, or resume it yourself with `%s`", h.Name(), h.ResumeCommand("<id>")))
		e.alert(t, alertNeedsYou, "needs you: the agent never reported its session")
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()
	if lost {
		e.with(func() { dropBackground(t, s) })
	}
	tmux.Stop(name)
	return e.spawn(t, col, key, worktree, false, "", false)
}

// retune switches a running agent to col's permission mode as you would,
// and reports whether it did. The caller checks restarts first. It leaves
// Activity alone: switching modes starts no turn.
func (e *Engine) retune(t *store.Task, key string, col config.Column) bool {
	e.mu.Lock()
	s := t.Sessions[key]
	name, mode, h := s.Tmux, s.PermissionMode, harness.For(s.Agent)
	want := e.board.PermissionMode(col)
	e.mu.Unlock()

	defer e.lockTyping(name)()
	var err error
	if mode != want {
		err = h.SwitchMode(name, want)
		if err == nil && h.PlanCommand() != "" {
			err = matchPlanMode(name, h, want == "plan")
		}
	}
	e.with(func() {
		if err == nil {
			s.SetMode(want)
			t.AddLog(fmt.Sprintf("Switched agent to %s mode in place", want))
		} else {
			t.AddLog(fmt.Sprintf("Couldn't switch the agent to %s mode in place, restarting it: %v", want, err))
		}
	})
	return err == nil
}

func (e *Engine) removeWorktree(t *store.Task) error {
	tmux.Kill(e.shellName(t))
	e.mu.Lock()
	path := t.WorktreePath
	e.mu.Unlock()
	// Imported sessions may live in the main checkout or a worktree the board
	// did not create; those are never deleted.
	if path == "" || !e.isRepo || !e.ownsWorktree(path) {
		return nil
	}
	if err := gitx.RemoveWorktree(e.Root, path); err != nil {
		e.logf(t, "Removing worktree failed: %v", err)
		return err
	}
	e.with(func() {
		t.WorktreePath = ""
		t.AddLog("Worktree removed (branch kept)")
	})
	return nil
}

// freeWorktree suspends owner's agent and removes its worktree once every card
// sharing it is archived; pending counts as archived. A dirty worktree is kept,
// with the agent, unless force is set, and ErrDirty is returned.
func (e *Engine) freeWorktree(owner, pending *store.Task, force bool) error {
	e.mu.Lock()
	idle := true
	for _, m := range store.Members(e.state.Tasks, owner) {
		idle = idle && (m.Archived || m == pending)
	}
	path := owner.WorktreePath
	e.mu.Unlock()
	if !idle {
		return nil
	}
	removable := path != "" && e.isRepo && e.ownsWorktree(path)
	if removable && !force && gitx.Dirty(path, e.Root) {
		return ErrDirty
	}
	if err := e.suspendRunning(owner); err != nil {
		return err
	}
	if !removable {
		return nil
	}
	return e.removeWorktree(owner)
}

// suspendRunning suspends owner's agent if it has one running or queued.
func (e *Engine) suspendRunning(owner *store.Task) error {
	e.mu.Lock()
	running := agentRunning(owner)
	e.mu.Unlock()
	if !running {
		return nil
	}
	_, err := e.stopSessions(owner, "", store.StatusSuspended)
	return err
}

// releaseIdle removes owner's worktree if no card sharing it needs it any
// more, as freeWorktree decides. One with uncommitted changes is left alone.
func (e *Engine) releaseIdle(owner *store.Task) error {
	err := e.freeWorktree(owner, nil, false)
	if errors.Is(err, ErrDirty) {
		e.suspendRunning(owner)
		e.logf(owner, "Worktree kept: it has uncommitted changes")
		return nil
	}
	return err
}

// releaseArchived frees the worktrees of the owners, by id, whose cards were
// just archived. Dirty ones are kept, and you are told how many were kept or
// could not be removed.
func (e *Engine) releaseArchived(ownerIDs []string) {
	seen := map[string]bool{}
	kept, failed := 0, 0
	for _, id := range ownerIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		owner, _, unlock := e.lockGroup(id)
		var err error
		if owner != nil {
			err = e.freeWorktree(owner, nil, false)
			if errors.Is(err, ErrDirty) {
				e.suspendRunning(owner)
			}
		}
		unlock()
		switch {
		case errors.Is(err, ErrDirty):
			kept++
			e.logf(owner, "Worktree kept: it has uncommitted changes")
		case err != nil:
			failed++
		}
	}
	if kept > 0 {
		e.notify("Kept %d worktrees with uncommitted changes. Restore the card and press A to delete one.", kept)
	}
	if failed > 0 {
		e.notify("%d worktrees of archived cards could not be removed; see the card logs.", failed)
	}
}

// stopSessions stops every session except keep and marks it status: the
// board's own panes, and conversations Claude Code moved to a background
// process whatever the session's status says. A conversation running in your
// own terminal is left alone and reported. It returns how many sessions it
// stopped and why any was left running.
func (e *Engine) stopSessions(t *store.Task, keep string, status store.SessionStatus) (stopped int, err error) {
	type candidate struct {
		s           *store.Session
		lastPID     int
		paneStopped bool
	}
	var names []string
	candidates := map[string]candidate{}
	markStopped := func(s *store.Session) {
		s.Status = status
		s.Activity = store.ActivityIdle
		s.Pending = nil
		s.StopPending = false
		dropBackground(t, s)
		stopped++
	}
	e.with(func() {
		for key, s := range t.Sessions {
			if key == keep {
				continue
			}
			c := candidate{s: s}
			switch s.Status {
			case store.StatusRunning, store.StatusQueued:
				markStopped(s)
				if s.Tmux != "" {
					names = append(names, s.Tmux)
					c.paneStopped = true
				}
			case store.StatusExternal:
				c.lastPID = s.PID
			}
			if s.AgentSessionID != "" {
				candidates[s.AgentSessionID] = c
			}
		}
	})
	for _, name := range names {
		tmux.Stop(name)
	}
	if len(candidates) == 0 {
		return stopped, nil
	}

	running := map[string]map[string]claude.Live{}
	for id, c := range candidates {
		h := harness.For(c.s.Agent)
		// Only Claude Code moves a conversation to a background process.
		if !h.ListsRunning() && c.lastPID == 0 {
			continue
		}
		live, asked := running[h.Name()]
		if !asked {
			live = h.Running()
			running[h.Name()] = live
		}
		l, ok := live[id]
		if !ok && h.Alive(c.lastPID) {
			l, ok = claude.Live{PID: c.lastPID}, true
		}
		if !ok {
			continue
		}
		if !l.Background() && !c.paneStopped {
			e.logf(t, "Session %s still runs in another terminal (pid %d)", agent.ShortID(id), l.PID)
			left := fmt.Errorf("#%d still runs in another terminal (pid %d); exit it there", t.Number, l.PID)
			e.notify("%v", left)
			err = errors.Join(err, left)
			continue
		}
		if termErr := agent.Terminate(l.PID); termErr != nil {
			e.logf(t, "Stopping session %s failed: %v", agent.ShortID(id), termErr)
			left := fmt.Errorf("#%d: stopping its agent (pid %d) failed: %w", t.Number, l.PID, termErr)
			e.notify("%v", left)
			err = errors.Join(err, left)
			continue
		}
		if !c.paneStopped {
			e.with(func() { markStopped(c.s) })
			e.logf(t, "Stopped background session %s", agent.ShortID(id))
		}
	}
	return stopped, err
}

// activate makes sure the agent for col is running in the task's worktree, or
// in the project root for a noWorktree column without one: an existing session
// is kept (or respawned when the model changes), a missing one is resumed or
// started, then the enter group runs. A live agent that is working in the root
// stays there while moveIntoWorktree builds the worktree in the background, and
// switches to col's settings when it moves in. card is the card being
// moved; the session belongs to its group's owner and now follows card. evict
// lets a start you asked for suspend the longest-idle agent when every slot is
// taken.
func (e *Engine) activate(card *store.Task, col, from config.Column, message string, runEnter, evict bool) error {
	e.setBusy(card.ID, "starting agent")
	defer e.setBusy(card.ID, "")
	e.mu.Lock()
	t := e.owner(card)
	e.mu.Unlock()
	later := e.deferWorktree(t, col)
	worktree := e.Root
	var err error
	if !later {
		worktree, err = e.ensureWorktree(t, col, card.ID)
	}
	if err != nil {
		e.logf(card, "Worktree failed: %v", err)
		e.notify("#%d: %v", card.Number, err)
		return err
	}
	key := store.MainSession
	e.with(func() {
		t.ActiveCard = card.ID
		if s := t.Sessions[key]; s != nil {
			s.StopPending = false
		}
	})
	e.stopSessions(t, key, store.StatusSuspended)

	e.mu.Lock()
	sess := t.Sessions[key]
	live := sess != nil && sess.Status == store.StatusRunning && tmux.Has(sess.Tmux)
	queued := sess != nil && sess.Status == store.StatusQueued
	started := sess != nil && sess.Started
	mode := e.board.PermissionMode(col)
	stale := ""
	if live && sess.MovedFrom(worktree) && !e.talkedTo(t, key) {
		stale, live = sess.Tmux, false
	}
	changed := live && settingsDiffer(sess, e.agentSettings(t, col, sess.Agent), mode, worktree)
	// An agent that names its own session and hasn't yet may be waiting for
	// you to trust its hooks; it can't be resumed until it reports.
	unreported := changed && !harness.For(sess.Agent).PresetID() && sess.AgentSessionID == ""
	// A plan waiting for your approval ends the turn, so the agent can switch
	// at once.
	busy := changed && sess.Activity != store.ActivityIdle && !sess.PlanReview && (sess.Activity != store.ActivityStarting || unreported)
	interrupt := busy && !unreported && mode == "plan" && sess.PermissionMode != "plan" && !sess.RespawnPending
	waits := changed && !busy && !later && e.restarts(sess, t, col, mode, worktree) && waitsForBackground(sess, mode)
	name := ""
	if waits || busy {
		sess.RespawnPending = true
		e.touch()
	}
	if busy {
		name = sess.Tmux
	}
	e.mu.Unlock()
	if stale != "" {
		tmux.Stop(stale)
		e.logf(t, "Restarting the agent in its worktree: it has no conversation to resume yet")
	}
	if busy {
		if interrupt {
			if err := e.interrupt(name); err != nil {
				e.logf(t, "Couldn't interrupt the turn to switch to %s's settings: %v", col.Name, err)
			} else {
				e.logf(t, "Interrupting the turn to switch to %s's settings", col.Name)
			}
		} else {
			e.logf(t, "Agent switches to %s's settings when its current turn ends", col.Name)
		}
	}
	if waits {
		e.logf(t, "Agent switches to %s's settings when its background tasks finish", col.Name)
	}

	enter := col.Automations.OnEnter
	if !runEnter {
		enter = nil
	}
	gc := groupContext{from: from, to: col}

	switch {
	case live && changed && !busy && !waits && !later:
		if err := e.switchSettings(t, key, col, worktree); err != nil {
			return err
		}
	case queued && evict:
		e.startQueuedNow(t, key)
	case live || queued:
	default:
		fresh := !started
		prompt := ""
		if fresh {
			prompt, enter = e.initialPrompt(card, enter, gc)
			if message != "" {
				prompt += "\n\n" + message
				message = ""
			}
		}
		if err := e.spawn(t, col, key, worktree, fresh, prompt, evict); err != nil {
			return err
		}
		if fresh {
			// A review card's first agent, such as an imported one's, moves the
			// card on once its turn ends, as when an agent names the PR itself.
			e.with(func() {
				if card == t && card.PR.IsReview() {
					card.PRMovePending = e.flowColumn(e.startRef(true)).ID != ""
				}
			})
		}
	}
	if message != "" {
		e.sendMessage(t, key, message)
	}
	e.runEnterGroup(card, enter, gc)
	if later {
		e.logf(card, "Creating the worktree while the agent keeps working in the project root")
		id := card.ID
		e.work.Go(func() { e.moveIntoWorktree(id) })
	}
	return nil
}

// deferWorktree reports whether the move of t's card into col should leave
// its agent in the project root while the worktree is built: col is in the
// review lane, the task has no worktree yet, and its agent is running in the
// root and has a conversation to resume (it was prompted and isn't imported).
// Called without mu held.
func (e *Engine) deferWorktree(t *store.Task, col config.Column) bool {
	if !col.InReviewLane() || e.rootAgent(t, col) == "" {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return t.WorktreePath == "" && !t.Sessions[store.MainSession].Imported && e.talkedTo(t, store.MainSession)
}

// moveIntoWorktree builds the worktree of a card whose agent kept working in
// the project root and moves the agent into it with col's settings, right away
// when the agent is idle or still starting, and once its turn ends otherwise.
// If the worktree can't be built, the agent stays in the root and only gets the
// settings. It takes the group lock itself.
func (e *Engine) moveIntoWorktree(cardID string) {
	card, owner, unlock := e.lockGroup(cardID)
	defer unlock()
	if card == nil {
		return
	}
	defer e.setBusy(cardID, "")
	e.mu.Lock()
	cur := e.sessionColumn(owner)
	e.mu.Unlock()
	if !isAgentColumn(cur) || cur.NoWorktree {
		e.logf(card, "Not creating the worktree: the card left the column it was moved into")
		return
	}
	if _, err := e.ensureWorktree(owner, cur, cardID); err != nil {
		e.logf(card, "Worktree failed, the agent stays in the project root: %v", err)
		e.notify("#%d: couldn't create the worktree, the agent keeps working in the project root: %v", card.Number, err)
	}
	key := store.MainSession
	var idle bool
	e.mu.Lock()
	if s := owner.Sessions[key]; s != nil && s.Status == store.StatusRunning && settingsDiffer(s, e.agentSettings(owner, cur, s.Agent), e.board.PermissionMode(cur), e.dirOf(owner)) {
		s.RespawnPending = true
		e.touch()
		idle = s.Activity == store.ActivityIdle || s.Activity == store.ActivityStarting
	}
	e.mu.Unlock()
	if idle {
		e.respawnLocked(owner.ID, key)
	} else {
		e.logf(card, "Agent switches to %s's settings and its worktree when its current turn ends", cur.Name)
	}
}

// initialPrompt is the first message of a fresh session. A column whose enter
// group opens with a message (like `/code-review`) starts with that message
// instead of the task prompt; the row is consumed.
func (e *Engine) initialPrompt(t *store.Task, enter []config.Automation, gc groupContext) (string, []config.Automation) {
	if len(enter) > 0 && enter[0].OpensAgent() {
		row := enter[0]
		e.logf(t, "Automation %q: started agent with message", rowName(row))
		return e.render(t, row.Message, gc, false), enter[1:]
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if strings.TrimSpace(t.Prompt) == "" {
		return t.Title, enter
	}
	// A slash command only runs at the start of the message.
	if strings.HasPrefix(t.Prompt, t.Title) || strings.HasPrefix(t.Prompt, "/") {
		return t.Prompt, enter
	}
	return t.Title + "\n\n" + t.Prompt, enter
}

// limit is how many agents may run at once. Called with mu held.
func (e *Engine) limit() int { return e.board.Limit() }

func (e *Engine) runningCount() int { return e.runningCountExcept(nil) }

// runningCountExcept is runningCount without skip, the session spawn is about
// to start in its own slot. Called with mu held.
func (e *Engine) runningCountExcept(skip *store.Session) int {
	n := 0
	for _, t := range e.state.Tasks {
		for _, s := range t.Sessions {
			if s.Status == store.StatusRunning && s != skip {
				n++
			}
		}
	}
	return n
}

// freeSlot suspends the agent on another task that has been idle longest, to
// make room for a start you asked for. It returns that agent's tmux session to
// stop, or "" when no agent is idle. An agent in a keepAgent column is never
// chosen, nor one waiting for a scheduled run. Called with mu held.
func (e *Engine) freeSlot(t *store.Task) string {
	var victim *store.Session
	var owner *store.Task
	for _, o := range e.state.Tasks {
		if o == t {
			continue
		}
		for _, s := range o.Sessions {
			if !e.suspendable(o, s) {
				continue
			}
			if victim == nil || s.UpdatedAt.Before(victim.UpdatedAt) {
				victim, owner = s, o
			}
		}
	}
	if victim == nil {
		return ""
	}
	victim.Status = store.StatusSuspended
	victim.RespawnPending = false
	owner.AddLog(fmt.Sprintf("Agent suspended to free a slot for #%d", t.Number))
	t.AddLog(fmt.Sprintf("Suspended #%d (idle longest) to free a slot", owner.Number))
	e.notify("#%d suspended to free a slot for #%d", owner.Number, t.Number)
	return victim.Tmux
}

// startQueuedNow starts a queued session right away, suspending an idle agent
// if every slot is taken. The caller holds the task lock.
func (e *Engine) startQueuedNow(t *store.Task, key string) {
	stop, name := "", ""
	start := false
	e.with(func() {
		s := t.Sessions[key]
		if s == nil || s.Status != store.StatusQueued {
			return
		}
		if e.runningCount() >= e.limit() {
			stop = e.freeSlot(t)
		}
		if e.runningCount() >= e.limit() {
			e.notifyQueued(t)
			return
		}
		start = true
		s.Status = store.StatusRunning
		s.Activity = store.ActivityStarting
		s.UpdatedAt = time.Now()
		e.launching.Store(s.Tmux, true)
		name = s.Tmux
	})
	if stop != "" {
		tmux.Stop(stop)
	}
	if start {
		defer e.launching.Delete(name)
		e.launchQueued(t, key)
	}
}

func (e *Engine) notifyQueued(t *store.Task) {
	e.notify("#%d queued: %d agents running (limit %d). Suspend one with S to free a slot", t.Number, e.runningCount(), e.limit())
}

// spawn starts the agent in tmux, or queues it when the concurrency limit is
// reached; with evict it first tries to suspend an idle agent. The caller
// holds the task lock.
func (e *Engine) spawn(t *store.Task, col config.Column, key, worktree string, fresh bool, prompt string, evict bool) error {
	dir := e.sessionDir(t, key)
	events := filepath.Join(dir, "events.jsonl")
	e.mu.Lock()
	agent := sessionAgent(t, t.Sessions[key], fresh)
	e.mu.Unlock()
	h := harness.For(agent)
	launch := harness.Launch{Exe: e.exe, Dir: dir, Events: events}

	if !fresh && worktree != e.Root {
		e.carryTranscript(t, key, worktree)
	}

	queue := false
	stop := ""
	e.with(func() {
		if t.Sessions == nil {
			t.Sessions = map[string]*store.Session{}
		}
		s := t.Sessions[key]
		if s == nil {
			s = &store.Session{Key: key, Tmux: e.tmuxName(t), Dir: dir}
			t.Sessions[key] = s
		}
		if fresh {
			// An earlier start that never got to its first turn left its
			// prompt queued; this start brings its own.
			s.Pending = slices.DeleteFunc(s.Pending, func(p store.Pending) bool { return p.Initial })
			s.Agent = agent
			s.AgentSessionID = ""
			if h.PresetID() {
				s.AgentSessionID = uuid.NewString()
			}
			s.Started = false
			s.LastReply = ""
			s.Summary = ""
			s.EventsOffset = 0
			os.Remove(events)
		} else if info, err := os.Stat(events); err == nil {
			// Skip events the previous process wrote while shutting down.
			s.EventsOffset = info.Size()
		}
		settings := e.agentSettings(t, col, s.Agent)
		s.Model, s.Effort = settings.Model, settings.Effort
		want := e.board.PermissionMode(col)
		// Read before SetMode overwrites the observed mode.
		launchMode := resumeMode(want, s, fresh)
		s.RespawnPending = false
		s.UpdatedAt = time.Now()
		launch.SessionID = s.AgentSessionID
		launch.Resume = !fresh && s.AgentSessionID != ""
		launch.PermissionMode = launchMode
		launch.Model, launch.Effort = s.Model, s.Effort
		if !h.PresetID() && prompt != "" {
			// The card may move before the agent reports its id, and only
			// then can it be relaunched for the new column. Type the first
			// turn in once it reports, so that turn runs with the column's
			// settings.
			s.Pending = append([]store.Pending{{Text: prompt, Initial: true}}, s.Pending...)
			prompt = ""
		}
		launch.Prompt = prompt
		if evict && e.runningCountExcept(s) >= e.limit() {
			stop = e.freeSlot(t)
		}
		if e.runningCountExcept(s) >= e.limit() {
			queue = true
			s.Status = store.StatusQueued
			s.Activity = store.ActivityIdle
			if prompt != "" {
				// The prompt waits with the queued session and is typed in
				// once a slot frees up and the agent is ready.
				s.Pending = append([]store.Pending{{Text: prompt, Initial: true}}, s.Pending...)
			}
			t.AddLog("Agent queued: concurrency limit reached")
			e.notifyQueued(t)
			return
		}
		s.SetMode(want)
		s.Status = store.StatusRunning
		s.Activity = store.ActivityStarting
		if prompt != "" {
			s.Activity = store.ActivityThinking
			s.TurnInVisit = true
		}
	})
	if stop != "" {
		tmux.Stop(stop)
	}
	if queue {
		return nil
	}
	return e.startTmux(t, key, worktree, launch)
}

func (e *Engine) startTmux(t *store.Task, key, worktree string, launch harness.Launch) error {
	e.mu.Lock()
	s := t.Sessions[key]
	name := s.Tmux
	h := harness.For(s.Agent)
	s.Cwd = worktree
	s.ClearSchedules()
	s.PlanReview = false
	s.ScheduleScan, s.ScheduleScanPath = 0, ""
	s.SpawnedAt = time.Now()
	s.Resumed = launch.Resume
	s.Blocked, s.BlockedRoot = "", ""
	spawned, offset := s.SpawnedAt, s.EventsOffset
	e.touch()
	env := map[string]string{
		"DROVER_TASK_AGENT":  h.Name(),
		"DROVER_TASK_ID":     t.ID,
		"DROVER_TASK_NUMBER": fmt.Sprint(t.Number),
		"DROVER_TASK_TITLE":  t.Title,
		"DROVER_TASK_LABELS": strings.Join(t.Labels, ","),
		store.ProfileVar:     store.Profile(),
	}
	e.mu.Unlock()
	launch.SystemPrompt = agent.BoardPrompt(e.exe, store.Profile())
	if t.Quick {
		launch.SystemPrompt = agent.QuickPrompt
	}
	maps.Copy(env, h.Env(launch))
	tmux.Kill(name)
	err := h.Prepare(launch)
	if err == nil {
		err = newAgentSession(name, worktree, h.Argv(launch), env)
	}
	if err != nil {
		e.with(func() {
			s.Status = store.StatusExited
			s.Activity = store.ActivityIdle
			t.AddLog(fmt.Sprintf("Starting agent failed: %v", err))
		})
		e.notify("#%d: starting agent failed: %v", t.Number, err)
		return err
	}
	verb := "Started"
	if launch.Resume {
		verb = "Resumed"
	}
	e.logf(t, "%s agent (%s)", verb, describeLaunch(h.Name(), launch))
	if !h.PresetID() {
		plan := launch.PermissionMode == "plan"
		e.work.Go(func() { e.awaitSessionStart(t, s, spawned, offset) })
		e.work.Go(func() { e.awaitPrompt(t, key, s, spawned, name, h, plan) })
	}
	e.syncIssueStarted(t)
	return nil
}

// promptPoll is how often awaitPrompt reads the agent's screen.
var promptPoll = 300 * time.Millisecond

// promptSettle is how long the agent's prompt must stay on screen before
// awaitPrompt types into it: Codex shows its prompt a moment before it asks
// you to trust new hooks.
var promptSettle = 3 * time.Second

// awaitPrompt readies an agent spawned at spawned whose harness reports its
// session only with its first prompt, as Codex does, once its screen shows an
// empty prompt for promptSettle. It puts the agent in plan mode, or out of the
// plan mode a resumed conversation keeps, and then types in what waits for it.
func (e *Engine) awaitPrompt(t *store.Task, key string, s *store.Session, spawned time.Time, name string, h harness.Harness, plan bool) {
	starting := func() bool {
		return s.Status == store.StatusRunning && s.SpawnedAt.Equal(spawned) && s.Activity == store.ActivityStarting
	}
	tick := time.NewTicker(promptPoll)
	defer tick.Stop()
	var since time.Time
	for {
		e.mu.Lock()
		ok := starting()
		e.mu.Unlock()
		if !ok {
			return
		}
		composing := false
		if screen, err := tmux.Screen(name); err == nil {
			composing, _ = h.ReadScreen(screen)
		}
		if !composing {
			since = time.Time{}
		} else if since.IsZero() {
			since = time.Now()
		} else if time.Since(since) >= promptSettle {
			break
		}
		select {
		case <-e.stopping.Done():
			return
		case <-tick.C:
		}
	}
	if h.PlanCommand() != "" {
		unlock := e.lockTyping(name)
		err := matchPlanMode(name, h, plan)
		unlock()
		if err != nil {
			e.logf(t, "Couldn't match the agent's plan mode to the column's: %v", err)
			e.with(func() { e.alert(t, alertNeedsYou, "needs you: couldn't switch the agent's plan mode") })
		}
	}
	var next func()
	e.with(func() {
		if starting() {
			next = e.ready(t.ID, key, s)
		}
	})
	if next != nil {
		next()
	}
}

// matchPlanMode puts the agent in plan mode with its plan command, or out of
// it with Shift+Tab, as you would, unless its screen already shows the mode.
// The caller holds lockTyping.
func matchPlanMode(name string, h harness.Harness, plan bool) error {
	for range 3 {
		screen, err := tmux.Screen(name)
		if err != nil {
			return err
		}
		composing, planning := h.ReadScreen(screen)
		if planning == plan {
			return nil
		}
		if !composing {
			return errors.New("it shows something other than its prompt")
		}
		if plan {
			err = tmux.SendText(name, h.PlanCommand())
		} else {
			err = tmux.SendKey(name, "BTab")
		}
		if err != nil {
			return err
		}
		tmux.WaitStable(name, time.Second)
	}
	return errors.New("its screen doesn't show it")
}

// sessionAgent is the harness a spawn of owner's session s runs: the one its
// conversation started on unless fresh starts a new one on the card's. ""
// is Claude Code, from before cards had a harness.
func sessionAgent(owner *store.Task, s *store.Session, fresh bool) string {
	if s != nil && !fresh {
		return s.Agent
	}
	return owner.Agent
}

// sessionStartWait is how long a harness that names its own sessions may take
// to report one before drover asks you to look.
var sessionStartWait = 20 * time.Second

// startScreenPoll is how often awaitSessionStart reads the agent's screen.
var startScreenPoll = 500 * time.Millisecond

// awaitSessionStart watches the screen of the agent spawned at spawned until
// it reports past offset, and tells you what it asks there. Codex asks before
// it works in a folder it doesn't trust, and holds its hooks until you trust
// them. When the screen asks nothing drover knows for sessionStartWait, it
// tells you to look and stops watching. A question left waiting is read less
// often.
func (e *Engine) awaitSessionStart(t *store.Task, s *store.Session, spawned time.Time, offset int64) {
	current := func() bool {
		return s.Status == store.StatusRunning && s.SpawnedAt.Equal(spawned) && s.EventsOffset == offset
	}
	quietSince, wait := time.Now(), min(startScreenPoll, sessionStartWait)
	var seenKind, seenRoot string
	for {
		select {
		case <-e.stopping.Done():
			return
		case <-time.After(wait):
		}
		e.mu.Lock()
		ok, name, agent := current(), s.Tmux, s.Agent
		e.mu.Unlock()
		if !ok {
			return
		}
		screen, err := tmux.Screen(name)
		if err != nil {
			continue
		}
		kind, root := harness.For(agent).StartScreen(screen)
		stop := false
		e.track(func() {
			if !current() {
				stop = true
				return
			}
			if kind == seenKind && root == seenRoot {
				if kind != "" {
					wait = min(2*wait, 8*startScreenPoll)
				} else if time.Since(quietSince) >= sessionStartWait {
					stop = true
					if s.Activity == store.ActivityIdle {
						// awaitPrompt found it waiting for its first prompt.
						return
					}
					t.AddLog("The agent hasn't reported anything. It may be asking you something: attach and answer it. " +
						"If it still reports nothing, check that its hooks can run `drover hook-env` (the board's binary, or drover on PATH)")
					e.alert(t, alertNeedsYou, "needs you: the agent hasn't started")
					e.touch()
				}
				return
			}
			seenKind, seenRoot = kind, root
			wait, quietSince = startScreenPoll, time.Now()
			s.Blocked, s.BlockedRoot = kind, ""
			e.touch()
			switch kind {
			case harness.TrustFolder:
				// The board answers only for its own directory: Codex may ask
				// about a parent repository instead.
				if board, err := filepath.EvalSymlinks(e.Root); err == nil && root == board {
					s.BlockedRoot = root
				}
				t.AddLog(fmt.Sprintf("The agent asks to trust %s before it starts. Trust it from the board, or attach and answer it", cmp.Or(root, "its folder")))
				e.alertAbout(t, alertNeedsYou, kind+root, "needs you: trust "+cmp.Or(root, "its folder"))
			case harness.TrustHooks:
				t.AddLog("The agent asks you to review drover's hooks before it starts: attach and choose to trust them all")
				e.alertAbout(t, alertNeedsYou, kind, "needs you: trust drover's hooks")
			}
		})
		if stop {
			return
		}
	}
}

// TrustFolder answers Trust for every agent whose screen asks to trust root,
// the board's directory, and the agent saves it.
func (e *Engine) TrustFolder(root string) error {
	var askers []*store.Task
	e.mu.Lock()
	for _, t := range e.state.Tasks {
		for _, s := range t.Sessions {
			if s.Status == store.StatusRunning && s.Blocked == harness.TrustFolder && s.BlockedRoot == root {
				askers = append(askers, t.Clone())
				break
			}
		}
	}
	e.mu.Unlock()
	answered := 0
	var errs []error
	for _, t := range askers {
		for _, s := range t.Sessions {
			if s.Blocked != harness.TrustFolder || s.BlockedRoot != root {
				continue
			}
			ok, err := answerTrust(s, root)
			if err != nil {
				errs = append(errs, fmt.Errorf("#%d: %w", t.Number, err))
			} else if ok {
				answered++
				e.logf(e.taskByID(t.ID), "Trusted %s for %s", root, harness.For(s.Agent).Name())
			}
		}
	}
	if root == "" || answered == 0 && len(errs) == 0 {
		return fmt.Errorf("no agent asks to trust %s any more", cmp.Or(root, "the board's directory"))
	}
	return errors.Join(errs...)
}

// answerTrust picks Trust on s's folder question about root, unless the
// screen no longer asks it.
func answerTrust(s *store.Session, root string) (bool, error) {
	if err := tmux.SendKey(s.Tmux, "1"); err != nil {
		return false, err
	}
	// "1" only picks the option. Check again before Enter confirms it: you
	// may have answered the question yourself.
	screen, err := tmux.Screen(s.Tmux)
	if err != nil {
		return false, err
	}
	if kind, asks := harness.For(s.Agent).StartScreen(screen); kind != harness.TrustFolder || asks != root {
		return false, nil
	}
	return true, tmux.SendKey(s.Tmux, "Enter")
}

func describeLaunch(agent string, l harness.Launch) string {
	parts := []string{agent}
	for _, p := range []string{l.PermissionMode, l.Model, l.Effort} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " · ")
}

// sendMessage delivers text to the agent now if it is idle; otherwise it is
// queued until the turn ends.
func (e *Engine) sendMessage(t *store.Task, key, text string) {
	e.sendPending(t, key, store.Pending{Text: text})
}

// sendPending is sendMessage for a queued message.
func (e *Engine) sendPending(t *store.Task, key string, p store.Pending) {
	e.mu.Lock()
	s := t.Sessions[key]
	if s == nil {
		e.mu.Unlock()
		return
	}
	ready := s.Status == store.StatusRunning && s.Activity == store.ActivityIdle
	name := s.Tmux
	if !ready {
		s.Pending = append(s.Pending, p)
		e.touch()
		e.mu.Unlock()
		return
	}
	// Claim the turn before typing so a concurrent sender queues instead.
	s.Activity = store.ActivityThinking
	s.TurnInVisit = true
	s.TurnEndRow = p.Row
	s.UpdatedAt = time.Now()
	submits := s.Submits
	e.touch()
	e.mu.Unlock()

	unlock := e.lockTyping(name)
	err := tmux.SendText(name, p.Text)
	unlock()
	if err == nil && hooksSubmit(p.Text) && !e.waitSubmit(s, name, submits) {
		e.logf(t, "The message wasn't submitted, pressed Enter again")
		unlock = e.lockTyping(name)
		err = tmux.SendKey(name, "Enter")
		unlock()
	}
	e.with(func() {
		s.UpdatedAt = time.Now()
		if err != nil {
			s.Activity = store.ActivityIdle
			s.TurnInVisit = false
			s.TurnEndRow = ""
			t.AddLog(fmt.Sprintf("Sending message failed: %v", err))
		}
	})
}

// submitWait is how long sendPending waits for the agent to report the
// message it typed before pressing Enter again.
var submitWait = 5 * time.Second

// hooksSubmit reports whether submitting text fires UserPromptSubmit; Claude
// Code's built-in commands and shell escapes don't.
func hooksSubmit(text string) bool {
	return !strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "!")
}

// waitSubmit reports whether s took in a prompt after it had taken submits,
// within submitWait. Once Enter could reach anything but the prompt, such as an
// interrupted or restarting agent, it reports true.
func (e *Engine) waitSubmit(s *store.Session, name string, submits int) bool {
	deadline := time.After(submitWait)
	tick := time.NewTicker(eventPoll)
	defer tick.Stop()
	for {
		var done bool
		e.with(func() {
			done = s.Submits != submits || s.Activity != store.ActivityThinking || s.Status != store.StatusRunning || s.Tmux != name
		})
		if done {
			return true
		}
		select {
		case <-e.stopping.Done():
			return true
		case <-deadline:
			return false
		case <-tick.C:
		}
	}
}

func (e *Engine) interrupt(name string) error {
	defer e.lockTyping(name)()
	return tmux.SendKey(name, "Escape")
}

// lockTyping serializes typing into the tmux session name.
func (e *Engine) lockTyping(name string) func() {
	typing, _ := e.typing.LoadOrStore(name, &sync.Mutex{})
	typing.(*sync.Mutex).Lock()
	return typing.(*sync.Mutex).Unlock
}

// typingInto reports whether something is typing into the tmux session name.
func (e *Engine) typingInto(name string) bool {
	typing, ok := e.typing.Load(name)
	if !ok {
		return false
	}
	if !typing.(*sync.Mutex).TryLock() {
		return true
	}
	typing.(*sync.Mutex).Unlock()
	return false
}

// Send is the user typing a message for the task's current agent. A suspended
// agent is resumed first and gets the message once it is ready.
func (e *Engine) Send(id, text string) error {
	card, t, unlock := e.lockGroup(id)
	defer unlock()
	e.mu.Lock()
	if card != nil {
		s := t.Sessions[store.MainSession]
		if s != nil && s.Status == store.StatusSuspended {
			driver := store.Driver(e.state.Tasks, t)
			col, _, _ := e.board.Column(driver.ColumnID)
			e.mu.Unlock()
			if col.IsDone() {
				return fmt.Errorf("#%d is in %s; resume its agent first", driver.Number, col.Name)
			}
			return e.startLocked(driver, t, text)
		}
		if s == nil || (s.Status != store.StatusRunning && s.Status != store.StatusQueued) {
			t = nil
		} else if s.StopPending {
			wait := stopWait(s)
			e.mu.Unlock()
			return errors.New("the agent stops when " + wait)
		}
	}
	e.mu.Unlock()
	if t == nil {
		return errors.New("no running agent for this task")
	}
	e.sendMessage(t, store.MainSession, text)
	return nil
}

// LiveSession returns the tmux session of the task's current agent, which
// every card of a group shares.
func (e *Engine) LiveSession(id string) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	card := e.active(id)
	if card == nil {
		return "", false
	}
	return e.liveSession(card)
}

// liveSession is LiveSession for a card. Called with mu held.
func (e *Engine) liveSession(card *store.Task) (string, bool) {
	t := e.owner(card)
	if s := t.Sessions[store.MainSession]; s != nil && s.Status == store.StatusRunning {
		return s.Tmux, true
	}
	for _, s := range t.Sessions {
		if s.Status == store.StatusRunning {
			return s.Tmux, true
		}
	}
	return "", false
}

// ExternalAttach returns a command that opens the task's agent where it runs
// outside the board, without stopping it: a Claude Code background session,
// or a pane on your own tmux server. It reports false for an agent in a plain
// terminal, which can only be taken over.
func (e *Engine) ExternalAttach(id string) (*exec.Cmd, bool) {
	var owner *store.Task
	e.mu.Lock()
	if card := e.active(id); card != nil {
		owner = e.owner(card)
	}
	e.mu.Unlock()
	if owner == nil {
		return nil, false
	}
	l, ok := e.externalLive(owner)
	if !ok || l.Guess {
		return nil, false
	}
	if l.Background() {
		return exec.Command("claude", "attach", l.SessionID), true
	}
	if pane, ok := tmux.PaneOf(l.PID); ok {
		return tmux.AttachPaneCommand(pane), true
	}
	return nil, false
}
