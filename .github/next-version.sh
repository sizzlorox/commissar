#!/usr/bin/env bash
# Prints the next release version, read from the semantic commits since the last
# release. Prints nothing when none of them needs a release.
set -euo pipefail
last=$(git describe --tags --abbrev=0 --match 'v[0-9]*' 2>/dev/null || true)
if [ -z "$last" ]; then
  echo v0.1.0
  exit
fi
subjects=$(git log --format=%s "$last..HEAD")
bodies=$(git log --format=%b "$last..HEAD")
IFS=. read -r major minor patch <<<"${last#v}"
if grep -qE '^[a-z]+(\([^)]*\))?!: ' <<<"$subjects" || grep -qE '^BREAKING[ -]CHANGE: ' <<<"$bodies"; then
  # Before 1.0 a breaking change raises the minor version.
  if [ "$major" = 0 ]; then echo "v0.$((minor + 1)).0"; else echo "v$((major + 1)).0.0"; fi
elif grep -qE '^feat(\([^)]*\))?: ' <<<"$subjects"; then
  echo "v$major.$((minor + 1)).0"
elif grep -qE '^(fix|perf)(\([^)]*\))?: ' <<<"$subjects"; then
  echo "v$major.$minor.$((patch + 1))"
fi
