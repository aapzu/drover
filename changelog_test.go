package main

import (
	"strings"
	"testing"
)

func TestChangelogIsEmbedded(t *testing.T) {
	if got := changelogText("dev"); !strings.Contains(got, "## [") {
		t.Errorf("changelog has no releases:\n%s", got)
	}
}

func TestWithFragments(t *testing.T) {
	const log = "# Changelog\n\nIntro.\n\n## [1.2.0](url) - 2026-01-01\n\n- Old\n"
	frags := []string{"New thing\n", "- Other thing\n\n"}
	tests := []struct {
		name, version, want string
	}{
		{"release", "v1.3.0", "# Changelog\n\nIntro.\n\n## [1.3.0]\n\n- New thing\n- Other thing\n\n## [1.2.0](url) - 2026-01-01\n\n- Old\n"},
		{"dev", "dev", "# Changelog\n\nIntro.\n\n## Unreleased\n\n- New thing\n- Other thing\n\n## [1.2.0](url) - 2026-01-01\n\n- Old\n"},
		{"listed", "v1.2.0", log},
	}
	for _, tt := range tests {
		if got := withFragments(log, frags, tt.version); got != tt.want {
			t.Errorf("%s: got\n%q\nwant\n%q", tt.name, got, tt.want)
		}
	}
	if got := withFragments(log, nil, "v1.3.0"); got != log {
		t.Errorf("no fragments changed the changelog:\n%s", got)
	}
}
