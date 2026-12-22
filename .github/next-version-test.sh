#!/usr/bin/env bash
# Checks next-version.sh in a throwaway repository.
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd)/next-version.sh
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
cd "$dir"
git init -q
git config user.name test
git config user.email test@example.com
want() { # want VERSION TAG MESSAGE...
  local version=$1 tag=$2 got
  shift 2
  git commit -q --allow-empty -m "chore: start"
  [ -z "$tag" ] || git tag "$tag"
  for m in "$@"; do git commit -q --allow-empty -m "$m"; done
  got=$(bash "$script")
  if [ "$got" != "$version" ]; then
    echo "after ${tag:-no tag} with '$*': got '$got', want '$version'"
    exit 1
  fi
}
want v0.1.0 "" "feat: first"
want "" v0.1.0 "docs: words" "chore: tidy"
want v0.1.2 v0.1.1 "fix(hook): handle empty input" "docs: words"
want v0.3.0 v0.2.0 "fix: a" "feat(setup): b"
want v0.4.0 v0.3.0 "feat!: drop a flag"
want v2.0.0 v1.4.2 "fix: a

BREAKING CHANGE: the config file moved"
want "" v2.0.0 "Fix something: feat: later"
echo ok
