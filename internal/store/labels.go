package store

import (
	"slices"
	"strings"
)

// NormalizeLabels trims labels, turns commas into spaces, since
// $DROVER_TASK_LABELS separates labels with them, drops empty ones and keeps
// the first spelling of each label, comparing case-insensitively.
func NormalizeLabels(labels []string) []string {
	var out []string
	for _, l := range labels {
		l = strings.TrimSpace(strings.ReplaceAll(l, ",", " "))
		if l != "" && !HasLabel(out, l) {
			out = append(out, l)
		}
	}
	return out
}

// NormalizeLabel is NormalizeLabels for one label, "" when nothing is left.
func NormalizeLabel(label string) string {
	return strings.Join(NormalizeLabels([]string{label}), "")
}

// HasLabel reports whether labels holds label, ignoring case.
func HasLabel(labels []string, label string) bool {
	return slices.ContainsFunc(labels, func(l string) bool { return strings.EqualFold(l, label) })
}

// SetLabels adds and removes labels on t and reports whether they changed.
func (t *Task) SetLabels(add, remove []string) bool {
	remove = NormalizeLabels(remove)
	var next []string
	for _, l := range t.Labels {
		if !HasLabel(remove, l) {
			next = append(next, l)
		}
	}
	next = NormalizeLabels(append(next, add...))
	if slices.Equal(next, t.Labels) {
		return false
	}
	t.Labels = next
	return true
}

// RenameLabel gives label a new name on t, in the same place, and reports
// whether t's labels changed.
func (t *Task) RenameLabel(label, name string) bool {
	next := slices.Clone(t.Labels)
	for i, l := range next {
		if strings.EqualFold(l, label) {
			next[i] = name
		}
	}
	next = NormalizeLabels(next)
	if slices.Equal(next, t.Labels) {
		return false
	}
	t.Labels = next
	return true
}

// EachLabelled runs change on every card with label. An archived card is
// replaced by a changed copy, since snapshots share the original, and stays
// archived.
func (s *State) EachLabelled(label string, change func(*Task)) {
	for _, t := range s.Tasks {
		if HasLabel(t.Labels, label) {
			change(t)
		}
	}
	for i, t := range s.Archive {
		if HasLabel(t.Labels, label) {
			s.Archive[i] = t.Clone()
			change(s.Archive[i])
			s.archiveDirty = true
		}
	}
}
