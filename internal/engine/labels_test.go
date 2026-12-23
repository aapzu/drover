package engine

import (
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"github.com/aapzu/drover/internal/gh"
	"github.com/aapzu/drover/internal/inbox"
	"github.com/aapzu/drover/internal/linear"
	"github.com/aapzu/drover/internal/store"
)

func TestNewSessionWithLabelsHandsThemToTheAgent(t *testing.T) {
	var mu sync.Mutex
	var env map[string]string
	orig := newAgentSession
	t.Cleanup(func() { newAgentSession = orig })
	newAgentSession = func(name, dir string, argv []string, e map[string]string) error {
		mu.Lock()
		env = e
		mu.Unlock()
		return orig(name, dir, argv, e)
	}
	e, _ := running(t)

	task, err := e.NewSessionWith(NewOptions{Labels: []string{"bug", " UI ", "Bug", ""}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bug", "UI"}; !slices.Equal(task.Labels, want) {
		t.Errorf("card labels %q, want %q", task.Labels, want)
	}
	waitFor(t, e, "the agent to start", func(*store.Task) bool {
		mu.Lock()
		defer mu.Unlock()
		return env != nil
	})
	mu.Lock()
	defer mu.Unlock()
	if got := env["DROVER_TASK_AGENT"]; got != "claude" {
		t.Errorf("DROVER_TASK_AGENT = %q, want claude", got)
	}
	if got := env["DROVER_TASK_LABELS"]; got != "bug,UI" {
		t.Errorf("DROVER_TASK_LABELS = %q, want bug,UI", got)
	}
}

func TestCLILabelsAddAndRemove(t *testing.T) {
	e, root := running(t)

	if res := ask(t, root, inbox.Request{Op: inbox.OpAdd, Title: ptr("Fix login"), Labels: []string{"bug", "wip"}}); res.Error != "" || !slices.Equal(res.Labels, []string{"bug", "wip"}) {
		t.Fatalf("add = %+v", res)
	}
	if c := cardNumbered(e, 1); !slices.Equal(c.Labels, []string{"bug", "wip"}) {
		t.Fatalf("labels after add = %q", c.Labels)
	}
	res := ask(t, root, inbox.Request{Op: inbox.OpLabel, Number: 1, Labels: []string{"ui"}, Unlabels: []string{"WIP"}})
	if want := []string{"bug", "ui"}; res.Error != "" || !slices.Equal(res.Labels, want) {
		t.Fatalf("label = %+v, want labels %q", res, want)
	}
	if c := cardNumbered(e, 1); !slices.Equal(c.Labels, []string{"bug", "ui"}) || !hasLog(c, "Labels: bug, ui") {
		t.Errorf("card after label: %q %v", c.Labels, c.Log)
	}
	if res := ask(t, root, inbox.Request{Op: inbox.OpLabel, Number: 9, Labels: []string{"x"}}); res.Error != "no card #9" {
		t.Errorf("label of a missing card = %+v", res)
	}
}

func TestSetLabelsLogsOnlyAChange(t *testing.T) {
	e := bareEngine(t)
	task := e.addTask(&store.Task{Title: "Fix", Labels: []string{"bug"}})
	logged := len(task.Log)
	if labels, err := e.SetLabels(task.ID, []string{"BUG"}, nil); err != nil || !slices.Equal(labels, []string{"bug"}) {
		t.Fatalf("labels %q, err %v", labels, err)
	}
	if len(task.Log) != logged {
		t.Errorf("a label the card has logged %v", task.Log)
	}
	if labels, err := e.SetLabels(task.ID, nil, []string{"bug"}); err != nil || labels != nil || !hasLog(task, "Removed all labels") {
		t.Errorf("labels %q, err = %v, log %v", labels, err, task.Log)
	}
	if _, err := e.SetLabels("nope", []string{"x"}, nil); err == nil {
		t.Error("labelling a missing card succeeded")
	}
}

func TestImportsCopyTheLabels(t *testing.T) {
	var li linear.Issue
	if err := json.Unmarshal([]byte(`{"id":"i1","identifier":"DX-1","title":"Speed up CI","labels":{"nodes":[{"name":"Bug"},{"name":"ci"}]}}`), &li); err != nil {
		t.Fatal(err)
	}
	gi := gh.Issue{Number: 7, Title: "Crash", URL: "https://github.com/acme/widgets/issues/7", Labels: []gh.Label{{Name: "crash"}, {Name: "Crash"}}}
	e := bareEngine(t)
	added := e.ImportIssues([]Issue{fromLinear(li), fromGitHub(gi)})
	if len(added) != 2 || !slices.Equal(added[0].Labels, []string{"Bug", "ci"}) || !slices.Equal(added[1].Labels, []string{"crash"}) {
		t.Fatalf("issue labels: %+v", added)
	}
	reviews := e.ImportReviews([]ReviewPR{{Found: gh.Found{Number: 3, Title: "Change", URL: "https://github.com/o/r/pull/3", Labels: []gh.Label{{Name: "needs review"}}}}})
	if len(reviews) != 1 || !slices.Equal(reviews[0].Labels, []string{"needs review"}) {
		t.Errorf("review labels: %+v", reviews)
	}
}

func TestCLIAddLinearAddsTheLabelsToTheIssues(t *testing.T) {
	e, root := running(t)
	e.linear = fakeLinearIssue(t)

	res := ask(t, root, inbox.Request{Op: inbox.OpAdd, Linear: "DX-1", Labels: []string{"urgent"}})
	if res.Error != "" || !slices.Equal(res.Labels, []string{"ci", "urgent"}) {
		t.Fatalf("add --linear -l = %+v", res)
	}
	if c := cardNumbered(e, 1); !slices.Equal(c.Labels, []string{"ci", "urgent"}) {
		t.Errorf("card labels %q", c.Labels)
	}
}

func TestRenameAndRemoveLabelReachArchivedCardsWithoutTouchingSnapshots(t *testing.T) {
	root, _ := setupProject(t)
	card := func(id string, n int, archived bool) *store.Task {
		return &store.Task{ID: id, Number: n, ColumnID: "done", Archived: archived, Labels: []string{"Bug", "ui"}}
	}
	state := &store.State{Tasks: []*store.Task{card("a", 1, false), card("b", 2, true)}}
	if err := state.Save(root); err != nil {
		t.Fatal(err)
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.state.Archive) != 1 {
		t.Fatalf("%d cards in the archive, want 1", len(e.state.Archive))
	}
	check := func(when string, tasks []*store.Task, want ...string) {
		t.Helper()
		if len(tasks) != 2 {
			t.Errorf("%s: %d cards, want 2", when, len(tasks))
		}
		for _, task := range tasks {
			if !slices.Equal(task.Labels, want) {
				t.Errorf("%s: #%d has %q, want %q", when, task.Number, task.Labels, want)
			}
		}
	}
	before := e.Snapshot()
	e.RenameLabel("bug", "defect")
	check("earlier snapshot", before.Tasks, "Bug", "ui")
	check("rename", e.Snapshot().Tasks, "defect", "ui")
	e.RemoveLabel("DEFECT")
	check("remove", e.Snapshot().Tasks, "ui")
	if len(e.state.Archive) != 1 {
		t.Error("the archived card went back to the active ones")
	}

	again, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	check("restart", again.Snapshot().Tasks, "ui")
}
