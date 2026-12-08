package main

import (
	"embed"
	"io/fs"
	"regexp"
	"strings"

	"github.com/aapzu/drover/internal/update"
)

//go:embed CHANGELOG.md
var changelog string

//go:embed changelog.d
var changelogFragments embed.FS

// bulletMarker is the bullet scripts/changelog.sh strips from fragment lines.
var bulletMarker = regexp.MustCompile(`^[-*]\s+`)

// changelogText is CHANGELOG.md with the notes of the changes it doesn't list
// yet. A release binary is built before its own section is added to
// CHANGELOG.md, so its notes are still fragments in changelog.d.
func changelogText(version string) string {
	var fragments []string
	entries, _ := fs.Glob(changelogFragments, "changelog.d/*.md")
	for _, name := range entries {
		if name == "changelog.d/README.md" {
			continue
		}
		if b, err := changelogFragments.ReadFile(name); err == nil {
			fragments = append(fragments, string(b))
		}
	}
	return withFragments(changelog, fragments, version)
}

// withFragments adds the fragments as the newest section of the changelog:
// under the version if it's a release the changelog lacks, else "Unreleased".
func withFragments(changelog string, fragments []string, version string) string {
	var bullets []string
	for _, f := range fragments {
		for line := range strings.SplitSeq(f, "\n") {
			line = bulletMarker.ReplaceAllString(strings.TrimSpace(line), "")
			if line != "" {
				bullets = append(bullets, "- "+line)
			}
		}
	}
	if len(bullets) == 0 {
		return changelog
	}
	heading := "## Unreleased"
	if update.Releasable(version) {
		v := strings.TrimPrefix(version, "v")
		if strings.Contains(changelog, "## ["+v+"]") {
			return changelog
		}
		heading = "## [" + v + "]"
	}
	section := heading + "\n\n" + strings.Join(bullets, "\n") + "\n\n"
	if i := strings.Index(changelog, "## ["); i >= 0 {
		return changelog[:i] + section + changelog[i:]
	}
	return strings.TrimRight(changelog, "\n") + "\n\n" + section
}
