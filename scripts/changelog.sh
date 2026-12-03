#!/usr/bin/env bash
set -euo pipefail

tag=${1:?usage: changelog.sh <tag>}
version=${tag#v}

if grep -qF "## [$version]" CHANGELOG.md; then
  echo "CHANGELOG.md already has $tag"
  exit 0
fi

release=$(gh release view "$tag" --json body,publishedAt)
published=$(jq -er '.publishedAt[:10]' <<<"$release")
body=$(jq -er '.body' <<<"$release" | tr -d '\r')
compare=$(sed -n 's/^\*\*Full Changelog\*\*: //p' <<<"$body")

: "${compare:?no Full Changelog line in the release notes of $tag}"

fragments=$(git ls-tree --name-only "$tag" changelog.d/ | grep -E '\.md$' | grep -vx 'changelog.d/README.md' | while IFS= read -r f; do [ -f "$f" ] && echo "$f"; done || true)

if [ -n "$fragments" ]; then
  entries=$(while IFS= read -r fragment; do
    { git show "$tag:$fragment"; echo; } | tr -d '\r' | sed -E '/^[[:space:]]*$/d; s/^[-*][[:space:]]+//; s/^/- /'
  done <<<"$fragments")
else
  entries=$(sed -nE 's|^\* (.+) by @[^ ]+ in (https://[^ ]+/pull/([0-9]+))$|- \1 ([#\3](\2))|p' <<<"$body")
fi
: "${entries:?no changelog fragments and no pull requests found in the release notes of $tag}"

section="## [$version]($compare) - $published

$entries"

updated=$(SECTION=$section awk '
  !done && /^## \[/ { print ENVIRON["SECTION"]; print ""; done = 1 }
  { print }
  END { if (!done) { print ""; print ENVIRON["SECTION"] } }
' CHANGELOG.md)
printf '%s\n' "$updated" >CHANGELOG.md

xargs rm -f <<<"$fragments"
