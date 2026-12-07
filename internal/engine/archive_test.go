package engine

import (
	"testing"

	"github.com/aapzu/drover/internal/store"
)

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
		first.find(archived.ID).Issue = &store.Issue{Provider: "linear", ID: "issue-1", Key: "DX-1"}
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
}

func TestStartupKeepsArchivedCardsThatMayStillChange(t *testing.T) {
	for name, keep := range map[string]func(*store.Task){
		"worktree":      func(t *store.Task) { t.WorktreePath = "/kept" },
		"running agent": func(t *store.Task) { t.Sessions = map[string]*store.Session{store.MainSession: {Status: store.StatusRunning}} },
		"active member": func(t *store.Task) {},
	} {
		t.Run(name, func(t *testing.T) {
			owner := &store.Task{ID: "owner", Archived: true}
			group := []*store.Task{owner}
			if name == "active member" {
				group = append(group, &store.Task{ID: "member", GroupID: "owner"})
			}
			keep(owner)
			if cold(group) {
				t.Error("the group was moved to the archive")
			}
		})
	}
	if !cold([]*store.Task{{ID: "a", Archived: true, Sessions: map[string]*store.Session{store.MainSession: {Status: store.StatusExited}}}}) {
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
