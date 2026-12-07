package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aapzu/drover/internal/claude"
	"github.com/aapzu/drover/internal/gh"
	"github.com/aapzu/drover/internal/inbox"
	"github.com/aapzu/drover/internal/store"
)

const archivedPR = "https://github.com/o/r/pull/7"

// archivedBoard creates a card and an archived one in Done, then reopens the
// project so the archived card starts in archive.json.
func archivedBoard(t *testing.T) (root string, e *Engine, live, archived *store.Task) {
	t.Helper()
	root, _ = setupProject(t)
	first, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	live = first.CreateTask("Live", "")
	archived = first.CreateTask("Archived", "")
	first.with(func() {
		card := first.find(archived.ID)
		card.Issue = &store.Issue{Provider: "linear", ID: "issue-1", Key: "DX-1"}
		card.PR = &store.PR{URL: archivedPR, Number: 7, State: "MERGED"}
		card.Sessions = map[string]*store.Session{store.MainSession: {Key: store.MainSession, AgentSessionID: "sid-1", Status: store.StatusExited}}
	})
	if err := first.Move(archived.ID, "done", MoveOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := first.ArchiveTask(archived.ID, true, false); err != nil {
		t.Fatal(err)
	}
	waitNotBusy(t, first)
	e, err = New(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, e, live, archived
}

func TestStartupMovesArchivedCardsOutOfTheState(t *testing.T) {
	_, e, live, archived := archivedBoard(t)
	if len(e.state.Tasks) != 1 || e.state.Tasks[0].ID != live.ID {
		t.Fatalf("Tasks = %+v, want only the live card", e.state.Tasks)
	}
	if len(e.state.Archive) != 1 || e.state.Archive[0].ID != archived.ID {
		t.Fatalf("Archive = %+v, want the archived card", e.state.Archive)
	}
	if got := cardWithID(e, archived.ID); got == nil || !got.Archived {
		t.Errorf("the snapshot lacks the archived card: %+v", got)
	}
	state, _ := os.ReadFile(filepath.Join(store.Dir(e.Root), "state.json"))
	if strings.Contains(string(state), archived.ID) {
		t.Error("state.json still holds the archived card")
	}
}

func TestStartupKeepsArchivedCardsThatMayStillChange(t *testing.T) {
	agent := func(status store.SessionStatus) []*store.Task {
		return []*store.Task{{ID: "a", Archived: true, Sessions: map[string]*store.Session{store.MainSession: {Status: status}}}}
	}
	for name, group := range map[string][]*store.Task{
		"worktree":       {{ID: "a", Archived: true, WorktreePath: "/kept"}},
		"running agent":  agent(store.StatusRunning),
		"queued agent":   agent(store.StatusQueued),
		"external agent": agent(store.StatusExternal),
		"active member":  {{ID: "a", Archived: true}, {ID: "b", GroupID: "a"}},
	} {
		if cold(group) {
			t.Errorf("%s: the group was moved to the archive", name)
		}
	}
	if !cold(agent(store.StatusExited)) {
		t.Error("an archived card with a stopped agent stayed in the state")
	}
}

func TestRestoringAnArchivedCardPersists(t *testing.T) {
	root, e, _, archived := archivedBoard(t)
	if err := e.ArchiveTask(archived.ID, false, false); err != nil {
		t.Fatal(err)
	}
	if got := cardWithID(e, archived.ID); got == nil || got.Archived {
		t.Fatalf("restored card = %+v", got)
	}
	again, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.state.Archive) != 0 || again.state.ByNumber(archived.Number).Archived {
		t.Errorf("the restore was lost: archive %+v", again.state.Archive)
	}
}

func TestDeletingAnArchivedCardPersists(t *testing.T) {
	root, e, _, archived := archivedBoard(t)
	if err := e.DeleteTask(archived.ID); err != nil {
		t.Fatal(err)
	}
	again, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if again.state.ByNumber(archived.Number) != nil {
		t.Error("the deleted archived card came back")
	}
}

func TestImportSkipsAnArchivedCardsIssue(t *testing.T) {
	_, e, _, _ := archivedBoard(t)
	if got := e.withoutImported([]Issue{{ID: "issue-1"}}); len(got) != 0 {
		t.Errorf("withoutImported = %+v, want the archived card's issue left out", got)
	}
	if added := e.ImportIssues([]Issue{{Provider: "linear", ID: "issue-1", Key: "DX-1", Title: "Again"}}); len(added) != 0 {
		t.Errorf("imported %d cards for an archived card's issue", len(added))
	}
}

func TestEditingAnArchivedCardByNumberPersists(t *testing.T) {
	root, e, _, archived := archivedBoard(t)
	before := e.Snapshot()
	title := "Renamed"
	if _, err := e.inboxEdit(inbox.Request{Op: inbox.OpEdit, Number: archived.Number, Title: &title}); err != nil {
		t.Fatal(err)
	}
	for _, c := range before.Tasks {
		if c.ID == archived.ID && c.Title != "Archived" {
			t.Errorf("the edit changed a card an earlier snapshot holds: %q", c.Title)
		}
	}
	again, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.state.ByNumber(archived.Number); got == nil || got.Title != title {
		t.Errorf("the edit was lost: %+v", got)
	}
}

func TestImportSkipsAnArchivedCardsSessionAndReview(t *testing.T) {
	_, e, _, _ := archivedBoard(t)
	if n := e.ImportSessions([]claude.Found{{SessionID: "sid-1", Cwd: e.Root}}); n != 0 {
		t.Errorf("imported %d sessions for an archived card's agent", n)
	}
	if got := e.withoutReviewing("me", []gh.Found{{URL: archivedPR}}, nil); len(got) != 0 {
		t.Errorf("withoutReviewing = %+v, want the archived card's PR left out", got)
	}
	if added := e.ImportReviews([]ReviewPR{{Found: gh.Found{URL: archivedPR, Number: 7}}}); len(added) != 0 {
		t.Errorf("imported %d reviews for an archived card's PR", len(added))
	}
	if !e.claimed(archivedPR) {
		t.Error("an archived card's PR counts as unclaimed")
	}
}

func TestReadOnlyLookupsLeaveArchivedCardsArchived(t *testing.T) {
	_, e, _, archived := archivedBoard(t)
	e.LiveSession(archived.ID)
	e.ExternalAttach(archived.ID)
	if len(e.state.Archive) != 1 {
		t.Errorf("a read-only lookup thawed the card: archive %+v", e.state.Archive)
	}
}

func TestTheNewestCardIsLastInTheSnapshot(t *testing.T) {
	_, e, _, _ := archivedBoard(t)
	added := e.CreateTask("Newest", "")
	if tasks := e.Snapshot().Tasks; tasks[len(tasks)-1].ID != added.ID {
		t.Errorf("the last card is %q, want the newest", tasks[len(tasks)-1].Title)
	}
}

func TestDiscoverSessionsSkipsArchivedCardsSessions(t *testing.T) {
	_, e, _, _ := archivedBoard(t)
	claudeDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	os.MkdirAll(filepath.Join(claudeDir, "sessions"), 0o755)
	for _, id := range []string{"sid-1", "abcdef12-other"} {
		agent := exec.Command("sleep", "60")
		if err := agent.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { agent.Process.Kill(); agent.Wait() })
		entry, _ := json.Marshal(claude.Live{PID: agent.Process.Pid, SessionID: id, Cwd: e.Root, Status: "busy"})
		os.WriteFile(filepath.Join(claudeDir, "sessions", fmt.Sprintf("%d.json", agent.Process.Pid)), entry, 0o644)
	}
	found, _ := e.DiscoverSessions(40)
	if len(found) != 1 || found[0].SessionID != "abcdef12-other" {
		t.Errorf("discover = %+v, want the archived card's session left out", found)
	}
}
