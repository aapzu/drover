package store

import (
	"slices"
	"testing"
)

func TestNormalizeLabels(t *testing.T) {
	got := NormalizeLabels([]string{" bug ", "", "UI", "Bug", "ui", "good first issue", "a,b", ","})
	if want := []string{"bug", "UI", "good first issue", "a b"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSetLabels(t *testing.T) {
	task := &Task{Labels: []string{"bug", "wip"}}
	if !task.SetLabels([]string{"UI", "BUG"}, []string{" WIP "}) {
		t.Error("a change reported none")
	}
	if want := []string{"bug", "UI"}; !slices.Equal(task.Labels, want) {
		t.Errorf("labels %q, want %q", task.Labels, want)
	}
	if task.SetLabels([]string{"ui"}, []string{"missing"}) {
		t.Error("adding a label the card has and removing one it lacks reported a change")
	}
	if !task.SetLabels(nil, []string{"bug", "ui"}) || task.Labels != nil {
		t.Errorf("removing every label left %q", task.Labels)
	}
}

func TestCloneCopiesTheLabels(t *testing.T) {
	task := &Task{Labels: []string{"bug"}}
	c := task.Clone()
	c.Labels[0] = "changed"
	if task.Labels[0] != "bug" {
		t.Error("the clone shares its labels with the card")
	}
}
