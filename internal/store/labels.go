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

// HasLabel reports whether labels holds label, ignoring case.
func HasLabel(labels []string, label string) bool {
	for _, l := range labels {
		if strings.EqualFold(l, label) {
			return true
		}
	}
	return false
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
