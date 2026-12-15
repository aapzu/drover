package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/aapzu/drover/internal/claude"
	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/store"
	"github.com/aapzu/drover/internal/tmux"
)

func TestNewCardsLandInTheFirstColumnWithoutAnAgent(t *testing.T) {
	e := newEngineWithClaudeDir(t)
	e.CreateTask("By hand", "")
	e.ImportIssues([]Issue{{Provider: "linear", ID: "i1", Key: "DX-1", Title: "Speed up CI", URL: "https://linear.app/x/issue/DX-1"}})
	e.ImportSessions([]claude.Found{{SessionID: "abcdef12-past", Cwd: e.Root, Title: "Past work", FirstPrompt: "Past work"}})

	snap := e.Snapshot()
	if len(snap.Tasks) != 3 {
		t.Fatalf("want 3 cards, got %d", len(snap.Tasks))
	}
	for _, task := range snap.Tasks {
		if task.ColumnID != "planning" {
			t.Errorf("%q landed in %q, want planning", task.Title, task.ColumnID)
		}
		if past := task.Title == "Past work"; past == (len(task.Sessions) == 0) {
			t.Errorf("%q has %d sessions; only the imported conversation has one", task.Title, len(task.Sessions))
		}
		if task.WorktreePath != "" && task.Title != "Past work" {
			t.Errorf("%q got a worktree without an agent", task.Title)
		}
	}
	if snap.Running != 0 {
		t.Errorf("%d agents running, want none", snap.Running)
	}
}

func inWorktree(t *store.Task) bool {
	s := t.Sessions[store.MainSession]
	return t.WorktreePath != "" && s != nil && s.Status == store.StatusRunning && s.Cwd == t.WorktreePath
}

const planningWithoutWorktree = `{"columns":[
  {"id":"planning","name":"Planning","autoSpawn":true,"permissionMode":"plan","noWorktree":true},
  {"id":"exec","name":"Executing","autoSpawn":true},
  {"id":"done","name":"Done","role":"done"}]}`

func TestNewSessionStartsItsAgentInTheProjectRoot(t *testing.T) {
	root, log := setupProject(t)
	writeBoard(root, []byte(planningWithoutWorktree))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)

	if _, err := e.NewSession(); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, e, "the agent to start", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s != nil && s.Status == store.StatusRunning
	})
	if got.ColumnID != "planning" || got.WorktreePath != "" {
		t.Errorf("new session: column %q, worktree %q; want Planning without a worktree", got.ColumnID, got.WorktreePath)
	}
	if s := got.Sessions[store.MainSession]; s.PermissionMode != "plan" || s.Cwd != root || !tmux.Has(s.Tmux) {
		t.Errorf("want a running agent in plan mode in %s, got %+v", root, s)
	}
	waitForAll(t, e, "the agent to launch in plan mode", func([]*store.Task) bool {
		return strings.Contains(readFile(log), "--permission-mode\nplan")
	})
}

func TestLeavingPlanningMovesTheAgentIntoAWorktree(t *testing.T) {
	root, _ := setupProject(t)
	writeBoard(root, []byte(planningWithoutWorktree))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)

	task, err := e.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "the agent to start", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s != nil && s.Status == store.StatusRunning
	})
	if err := e.Move(task.ID, "exec", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, e, "the agent to run in the worktree", inWorktree)
	if got.WorktreePath == root {
		t.Errorf("worktree is the project root %s", root)
	}
}

func TestDiscardSilentDropsASessionThatNeverGotAWorktree(t *testing.T) {
	root, _ := setupProject(t)
	writeBoard(root, []byte(planningWithoutWorktree))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)

	task, err := e.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.DiscardSilent(task.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(e.Snapshot().Tasks); n != 0 {
		t.Errorf("the untouched session left %d cards", n)
	}
	if entries, _ := os.ReadDir(e.worktreesDir()); len(entries) != 0 {
		t.Errorf("a worktree was created: %v", entries)
	}
}

func TestNewSessionNeedsAnAgentInTheFirstColumn(t *testing.T) {
	e := startWithBoard(t, `{"columns":[
	  {"id":"inbox","name":"Inbox"},
	  {"id":"exec","name":"Executing","autoSpawn":true},
	  {"id":"done","name":"Done","role":"done"}]}`)
	if _, err := e.NewSession(); err == nil || !strings.Contains(err.Error(), "Inbox") {
		t.Errorf("NewSession on a board whose first column runs no agent = %v", err)
	}
	if n := len(e.Snapshot().Tasks); n != 0 {
		t.Errorf("a refused session left %d cards", n)
	}
}

func TestDiscardSilentDropsOnlyUntouchedNewSessions(t *testing.T) {
	e := newEngineWithClaudeDir(t)
	newSession := func() *store.Task {
		task, err := e.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	silent := newSession()
	silentWorktree, silentBranch := e.find(silent.ID).WorktreePath, e.find(silent.ID).Branch
	titled := newSession()
	e.EditTask(titled.ID, "Titled", "")
	started := newSession()
	e.with(func() { e.find(started.ID).Sessions[store.MainSession].Started = true })
	moved := newSession()
	if err := e.Move(moved.ID, "exec", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	notStarted := e.CreateTask("", "")
	withPrompt := newSession()
	e.EditTask(withPrompt.ID, "", "Do the thing")

	for _, task := range []*store.Task{silent, titled, started, moved, notStarted, withPrompt} {
		if err := e.DiscardSilent(task.ID); err != nil {
			t.Fatal(err)
		}
	}
	found := map[string]bool{}
	for _, x := range e.Snapshot().Tasks {
		found[x.ID] = true
	}
	if found[silent.ID] {
		t.Error("a new session left without a message should be dropped")
	}
	if _, err := os.Stat(silentWorktree); !os.IsNotExist(err) {
		t.Errorf("the dropped session's worktree is still there: %v", err)
	}
	branches, _ := exec.Command("git", "-C", e.Root, "branch", "--list", silentBranch).Output()
	if len(branches) != 0 {
		t.Errorf("the dropped session's branch is still there: %s", branches)
	}
	for name, task := range map[string]*store.Task{"titled": titled, "started": started, "moved out of Planning": moved, "never started": notStarted, "with a prompt": withPrompt} {
		if !found[task.ID] {
			t.Errorf("a %s card should be kept", name)
		}
	}
}

func TestMovingBackToTheFirstColumnKeepsTheWorktreeAndConversation(t *testing.T) {
	root, _ := setupProject(t)
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)

	task := e.CreateTask("Round trip", "")
	if err := e.Move(task.ID, "exec", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	before := waitFor(t, e, "the first turn to end", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s != nil && s.Started && s.Activity == store.ActivityIdle
	})
	if err := e.Move(task.ID, "planning", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	after := waitFor(t, e, "the agent to switch to Planning's settings", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return t.ColumnID == "planning" && s != nil && s.Status == store.StatusRunning && s.PermissionMode == "plan"
	})
	if after.WorktreePath != before.WorktreePath || after.Sessions[store.MainSession].AgentSessionID != before.Sessions[store.MainSession].AgentSessionID {
		t.Errorf("moving back reset the card: worktree %q → %q, conversation %q → %q", before.WorktreePath, after.WorktreePath,
			before.Sessions[store.MainSession].AgentSessionID, after.Sessions[store.MainSession].AgentSessionID)
	}
	if _, err := os.Stat(after.WorktreePath); err != nil {
		t.Errorf("worktree gone after moving back: %v", err)
	}
	if hasLog(after, "Worktree removed") {
		t.Errorf("moving back removed the worktree: %+v", after.Log)
	}
}

func TestNotStartedCardHoldsNoSlotAndQueuesWhenStarted(t *testing.T) {
	root, _ := setupProject(t)
	writeBoard(root, []byte(`{"maxConcurrent":1,"columns":[
	  {"id":"planning","name":"Planning","autoSpawn":true},
	  {"id":"exec","name":"Executing","autoSpawn":true},
	  {"id":"done","name":"Done","role":"done"}]}`))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)

	busy := e.CreateTask("Busy SLOW", "")
	if err := e.Move(busy.ID, "exec", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	waiting := e.CreateTask("Waiting", "")
	snap := e.Snapshot()
	if snap.Running != 1 || len(snap.Tasks[1].Sessions) != 0 || snap.Tasks[1].ColumnID != "planning" {
		t.Fatalf("a not-started card should sit in Planning with no session and no slot: running %d, %+v", snap.Running, snap.Tasks[1])
	}

	if err := e.Start(waiting.ID); err != nil {
		t.Fatal(err)
	}
	queued := e.Snapshot().Tasks[1].Sessions[store.MainSession]
	if queued == nil || queued.Status != store.StatusQueued {
		t.Fatalf("starting at the limit should queue the agent, got %+v", queued)
	}
	e.Suspend(busy.ID)
	waitForAll(t, e, "the queued agent to take the slot", func(tasks []*store.Task) bool {
		s := tasks[1].Sessions[store.MainSession]
		return s != nil && s.Status == store.StatusRunning
	})
}

const legacyBoard = `{"columns":[
  {"id":"todo","name":"Sessions","role":"todo"},
  {"id":"planning","name":"Planning","autoSpawn":true,"permissionMode":"plan"},
  {"id":"exec","name":"Executing","autoSpawn":true},
  {"id":"done","name":"Done","role":"done"}]}`

func TestLegacyTodoCardsMoveToTheFirstColumn(t *testing.T) {
	root, _ := setupProject(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	writeBoard(root, []byte(legacyBoard))

	card := func(n int, title, column string, s *store.Session) *store.Task {
		task := &store.Task{ID: uuid.NewString(), Number: n, Title: title, ColumnID: column, CreatedAt: time.Now(), UpdatedAt: time.Now()}
		if s != nil {
			s.Key = store.MainSession
			task.Sessions = map[string]*store.Session{store.MainSession: s}
		}
		return task
	}
	liveName := "repo-1-scratch"
	if err := tmux.NewSession(liveName, root, []string{"sleep", "60"}, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tmux.Kill(liveName) })
	live := card(1, "Talked, still running", "todo", &store.Session{AgentSessionID: uuid.NewString(), Tmux: liveName, Status: store.StatusRunning, Started: true})
	vanished := card(2, "Talked, tmux gone", "todo", &store.Session{AgentSessionID: uuid.NewString(), Tmux: "repo-2-gone", Status: store.StatusRunning, Started: true})
	empty := card(3, "", "todo", &store.Session{AgentSessionID: uuid.NewString(), Tmux: "repo-3-empty", Status: store.StatusSuspended})
	reset := card(4, "Reset", "todo", nil)
	working := card(5, "Working", "exec", nil)
	state := &store.State{NextNumber: 6, Tasks: []*store.Task{live, vanished, empty, reset, working}}
	if err := state.Save(root); err != nil {
		t.Fatal(err)
	}

	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	byNumber := map[int]*store.Task{}
	for _, task := range e.Snapshot().Tasks {
		byNumber[task.Number] = task
	}
	for n := 1; n <= 4; n++ {
		if got := byNumber[n].ColumnID; got != "planning" {
			t.Errorf("#%d is in %q, want planning", n, got)
		}
		if !hasLog(byNumber[n], "the To Do column was removed") {
			t.Errorf("#%d didn't log the move: %+v", n, byNumber[n].Log)
		}
	}
	if byNumber[5].ColumnID != "exec" {
		t.Errorf("#5 moved to %q", byNumber[5].ColumnID)
	}
	for n, want := range map[int]store.SessionStatus{1: store.StatusSuspended, 2: store.StatusExited} {
		if s := byNumber[n].Sessions[store.MainSession]; s == nil || s.Status != want || !s.Started {
			t.Errorf("#%d session = %+v, want a started %s one to resume", n, s, want)
		}
	}
	if tmux.Has(liveName) {
		t.Error("the scratch agent still runs in the main checkout")
	}
	if len(byNumber[3].Sessions) != 0 || len(byNumber[4].Sessions) != 0 {
		t.Errorf("cards that never talked should read as not started: %v %v", byNumber[3].Sessions, byNumber[4].Sessions)
	}
}

func TestDefaultBoardWithAnOldTodoCardMovesItToPlanning(t *testing.T) {
	root, _ := setupProject(t)
	os.Remove(config.ProjectPath(root))
	state := &store.State{NextNumber: 2, Tasks: []*store.Task{{ID: uuid.NewString(), Number: 1, Title: "Old", ColumnID: "todo", CreatedAt: time.Now(), UpdatedAt: time.Now()}}}
	if err := state.Save(root); err != nil {
		t.Fatal(err)
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Snapshot().Tasks[0].ColumnID; got != "planning" {
		t.Errorf("an old To Do card is in %q, want planning", got)
	}
}

func TestStartingANewCardRunsTheFirstColumnsEnterAutomations(t *testing.T) {
	root, _ := setupProject(t)
	marker := filepath.Join(t.TempDir(), "entered")
	writeBoard(root, []byte(`{"columns":[
	  {"id":"planning","name":"Planning","autoSpawn":true,"automations":{"onEnter":[
	    {"name":"Mark","type":"run_script","script":"echo x >> `+marker+`"}]}},
	  {"id":"done","name":"Done","role":"done"}]}`))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)

	task := e.CreateTask("Enter once", "")
	if err := e.Start(task.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "the agent to start", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s != nil && s.Status == store.StatusRunning
	})
	e.Suspend(task.ID)
	if err := e.Start(task.ID); err != nil {
		t.Fatal(err)
	}
	waitForAll(t, e, "the enter script to run", func([]*store.Task) bool { return strings.Count(readFile(marker), "x") >= 1 })
	time.Sleep(500 * time.Millisecond)
	if got := strings.Count(readFile(marker), "x"); got != 1 {
		t.Errorf("the enter script ran %d times; resuming must not run it again", got)
	}
}

func TestFailedNewSessionLeavesNothingBehind(t *testing.T) {
	e := startWithBoard(t, `{"initScript":"exit 1","columns":[
	  {"id":"planning","name":"Planning","autoSpawn":true},
	  {"id":"done","name":"Done","role":"done"}]}`)
	if _, err := e.NewSession(); err == nil || !strings.Contains(err.Error(), "starting session") {
		t.Fatalf("NewSession with a failing init script = %v", err)
	}
	if n := len(e.Snapshot().Tasks); n != 0 {
		t.Errorf("a failed session left %d cards", n)
	}
	if entries, _ := os.ReadDir(filepath.Join(e.Root, ".drover", "worktrees")); len(entries) != 0 {
		t.Errorf("the failed session's worktree is still there: %v", entries)
	}
	if branches, _ := exec.Command("git", "-C", e.Root, "branch", "--list", "task-*").Output(); len(branches) != 0 {
		t.Errorf("the failed session's branch is still there: %s", branches)
	}
}

func TestLegacyTodoMigrationLeavesASharedAgentAlone(t *testing.T) {
	root, _ := setupProject(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	writeBoard(root, []byte(legacyBoard))

	liveName := "repo-1-shared"
	if err := tmux.NewSession(liveName, root, []string{"sleep", "60"}, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tmux.Kill(liveName) })
	session := &store.Session{Key: store.MainSession, AgentSessionID: uuid.NewString(), Tmux: liveName, Status: store.StatusRunning, Started: true}
	owner := &store.Task{ID: uuid.NewString(), Number: 1, Title: "Owner", ColumnID: "todo", CreatedAt: time.Now(), UpdatedAt: time.Now(),
		Sessions: map[string]*store.Session{store.MainSession: session}}
	member := &store.Task{ID: uuid.NewString(), Number: 2, Title: "Member", ColumnID: "exec", GroupID: owner.ID, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	owner.ActiveCard = member.ID
	other := &store.Task{ID: uuid.NewString(), Number: 3, Title: "Other member", ColumnID: "todo", GroupID: owner.ID, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	state := &store.State{NextNumber: 4, Tasks: []*store.Task{owner, member, other}}
	if err := state.Save(root); err != nil {
		t.Fatal(err)
	}

	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	byNumber := map[int]*store.Task{}
	for _, task := range e.Snapshot().Tasks {
		byNumber[task.Number] = task
	}
	for _, n := range []int{1, 3} {
		if got := byNumber[n].ColumnID; got != "planning" {
			t.Errorf("#%d is in %q, want planning", n, got)
		}
	}
	if byNumber[2].ColumnID != "exec" {
		t.Errorf("the driving card moved to %q", byNumber[2].ColumnID)
	}
	if s := byNumber[1].Sessions[store.MainSession]; s == nil || s.Status != store.StatusRunning || !tmux.Has(liveName) {
		t.Errorf("the agent another card drives was stopped: %+v", s)
	}
}

func TestBoardReloadMigratesCardsOfAColumnThatLostItsRole(t *testing.T) {
	root, _ := setupProject(t)
	writeBoard(root, []byte(`{"columns":[
	  {"id":"todo","name":"Backlog"},
	  {"id":"planning","name":"Planning","autoSpawn":true}]}`))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	task := e.CreateTask("Waiting", "")
	if task.ColumnID != "todo" {
		t.Fatalf("the card starts in %q, want the plain first column", task.ColumnID)
	}

	writeBoard(root, []byte(`{"columns":[
	  {"id":"todo","name":"Backlog","role":"todo"},
	  {"id":"planning","name":"Planning","autoSpawn":true},
	  {"id":"done","name":"Done","role":"done"}]}`))
	e.reloadBoard()

	got := e.Snapshot().Tasks[0]
	if got.ColumnID != "planning" || !hasLog(got, "the To Do column was removed") {
		t.Errorf("after the reload the card is in %q with log %+v", got.ColumnID, got.Log)
	}
	e.reloadBoard()
	if n := strings.Count(logText(e.Snapshot().Tasks[0]), "the To Do column was removed"); n != 1 {
		t.Errorf("migrated %d times", n)
	}
}

func TestRespawnAtTheLimitKeepsItsOwnSlot(t *testing.T) {
	root, _ := setupProject(t)
	writeBoard(root, []byte(`{"maxConcurrent":1,"columns":[
	  {"id":"plan","name":"Planning","autoSpawn":true,"permissionMode":"plan"},
	  {"id":"exec","name":"Executing","autoSpawn":true,"permissionMode":"acceptEdits"},
	  {"id":"done","name":"Done","role":"done"}]}`))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)

	task := e.CreateTask("SLOW work", "")
	if err := e.Start(task.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "the planning turn to start", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s != nil && s.Activity == store.ActivityThinking
	})
	if err := e.Move(task.ID, "exec", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, e, "the respawn in Executing's mode", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s != nil && s.PermissionMode == "acceptEdits" && !s.RespawnPending && s.Status == store.StatusRunning
	})
	if hasLog(got, "Agent queued") {
		t.Errorf("the respawned agent queued behind its own slot: %+v", got.Log)
	}
}

func logText(t *store.Task) string {
	var b strings.Builder
	for _, l := range t.Log {
		b.WriteString(l.Text + "\n")
	}
	return b.String()
}

func TestDiscardSilentDeletesTheBranchWhateverTheMainCheckoutHas(t *testing.T) {
	e := newEngineWithClaudeDir(t)
	if out, err := exec.Command("git", "-C", e.Root, "checkout", "-q", "-b", "elsewhere").CombinedOutput(); err != nil {
		t.Fatalf("checkout: %s", out)
	}
	exec.Command("git", "-C", e.Root, "-c", "user.email=t@t", "-c", "user.name=t", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "other work").Run()
	task, err := e.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	branch := e.find(task.ID).Branch
	if err := e.DiscardSilent(task.ID); err != nil {
		t.Fatal(err)
	}
	if branches, _ := exec.Command("git", "-C", e.Root, "branch", "--list", branch).Output(); len(branches) != 0 {
		t.Errorf("the unused branch %s is still there: %s", branch, branches)
	}
}

func TestDiscardSilentKeepsASessionYouTouched(t *testing.T) {
	for name, tc := range map[string]struct {
		touch func(t *testing.T, e *Engine, card *store.Task) (stillThere string)
		want  string
	}{
		"first prompt still unread": {func(t *testing.T, e *Engine, card *store.Task) string {
			events, err := os.OpenFile(filepath.Join(e.sessionDir(card, store.MainSession), "events.jsonl"), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			events.WriteString(`{"hook_event_name":"UserPromptSubmit","prompt":"fix the typo"}` + "\n")
			events.Close()
			return ""
		}, "a session that was already typed into was discarded"},
		"worktree with uncommitted changes": {func(t *testing.T, e *Engine, card *store.Task) string {
			file := filepath.Join(card.WorktreePath, "notes.txt")
			os.WriteFile(file, []byte("kept"), 0o644)
			return file
		}, "a card whose worktree has uncommitted changes was discarded"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEngineWithClaudeDir(t)
			task, err := e.NewSession()
			if err != nil {
				t.Fatal(err)
			}
			kept := tc.touch(t, e, e.Snapshot().Tasks[0])
			if err := e.DiscardSilent(task.ID); err != nil {
				t.Fatal(err)
			}
			if len(e.Snapshot().Tasks) != 1 {
				t.Error(tc.want)
			}
			if _, err := os.Stat(kept); kept != "" && err != nil {
				t.Errorf("the uncommitted file is gone: %v", err)
			}
		})
	}
}

const reviewLaneBoard = `{"columns":[
  {"id":"inbox","name":"Inbox"},
  {"id":"exec","name":"Executing","autoSpawn":true},
  {"id":"done","name":"Done","role":"done"},
  {"id":"triage","name":"Triage","lane":"review","autoSpawn":true}]}`

func TestNewReviewSessionStartsItsAgentInTheReviewLane(t *testing.T) {
	e := startWithBoard(t, reviewLaneBoard)
	task, err := e.NewReviewSession()
	if err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, e, "the review agent to start", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s != nil && s.Status == store.StatusRunning
	})
	if got.ID != task.ID || got.ColumnID != "triage" {
		t.Errorf("new review: card %s in %q, want %s in Triage", got.ID, got.ColumnID, task.ID)
	}
	if err := e.DiscardSilent(task.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(e.Snapshot().Tasks); n != 0 {
		t.Errorf("the untouched review left %d cards", n)
	}
}

func TestNewReviewSessionSkipsPlainColumnsAheadOfItsAgentColumn(t *testing.T) {
	e := startWithBoard(t, `{"columns":[
	  {"id":"inbox","name":"Inbox"},
	  {"id":"requested","name":"Requested","lane":"review"},
	  {"id":"reviewing","name":"Reviewing","lane":"review","autoSpawn":true},
	  {"id":"triage","name":"Triage","lane":"review","autoSpawn":true}],
	  "reviewFlow":{"started":"triage"}}`)
	task, err := e.NewReviewSession()
	if err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, e, "the review agent to start", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s != nil && s.Status == store.StatusRunning
	})
	if got.ID != task.ID || got.ColumnID != "reviewing" {
		t.Errorf("new review: card %s in %q, want %s in Reviewing", got.ID, got.ColumnID, task.ID)
	}
}

func TestNewReviewSessionNeedsAnAgentInTheReviewLane(t *testing.T) {
	for name, tc := range map[string]struct{ board, want string }{
		"no lane":  {`{"columns":[{"id":"inbox","name":"Inbox","autoSpawn":true},{"id":"done","name":"Done","role":"done"}]}`, "no review lane"},
		"no agent": {`{"columns":[{"id":"inbox","name":"Inbox"},{"id":"triage","name":"Triage","lane":"review"}]}`, "Triage"},
	} {
		t.Run(name, func(t *testing.T) {
			e := startWithBoard(t, tc.board)
			if _, err := e.NewReviewSession(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("NewReviewSession = %v, want an error mentioning %q", err, tc.want)
			}
			if n := len(e.Snapshot().Tasks); n != 0 {
				t.Errorf("a refused review left %d cards", n)
			}
		})
	}
}

func TestAReviewedPRStaysOnTheCardStartedInTheReviewLane(t *testing.T) {
	e := startWithBoard(t, reviewLaneBoard)
	card := e.addTask(&store.Task{ColumnID: "triage"})
	e.with(func() { e.addPRs(card, []string{"https://github.com/o/r/pull/7"}, true) })
	tasks := e.Snapshot().Tasks
	if len(tasks) != 1 || tasks[0].PR == nil || !tasks[0].PR.Review || tasks[0].PR.Number != 7 {
		t.Errorf("the reviewed PR should sit on the card that reviews it: %+v", tasks)
	}
}

func TestNewSessionWithModelKeepsItsModelInEveryColumn(t *testing.T) {
	root, log := setupProject(t)
	writeBoard(root, []byte(`{"columns":[
	  {"id":"planning","name":"Planning","autoSpawn":true,"permissionMode":"plan","modelOverride":"opus","noWorktree":true},
	  {"id":"exec","name":"Executing","autoSpawn":true,"permissionMode":"acceptEdits","modelOverride":"sonnet"},
	  {"id":"done","name":"Done","role":"done"}]}`))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runEngine(t, e)

	task, err := e.NewSessionWith(NewOptions{Model: "haiku"})
	if err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, e, "the agent to start", func(t *store.Task) bool {
		s := t.Sessions[store.MainSession]
		return s != nil && s.Status == store.StatusRunning && s.Activity != store.ActivityStarting
	})
	if got.Model != "haiku" || got.Sessions[store.MainSession].Model != "haiku" {
		t.Fatalf("card model %q, session model %q; want haiku", got.Model, got.Sessions[store.MainSession].Model)
	}
	if err := e.Move(task.ID, "exec", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	got = waitFor(t, e, "the agent to run in the worktree", inWorktree)
	if s := got.Sessions[store.MainSession]; s.Model != "haiku" {
		t.Errorf("after the move the agent runs %q, want haiku", s.Model)
	}
	for i, launch := range strings.Split(readFile(log), "---") {
		if strings.Contains(launch, "--model") && !strings.Contains(launch, "--model\nhaiku") {
			t.Errorf("launch %d isn't on haiku:\n%s", i, launch)
		}
	}
}
