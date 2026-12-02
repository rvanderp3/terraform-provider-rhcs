#!/usr/bin/env bash
# Copyright Red Hat
# SPDX-License-Identifier: Apache-2.0
#
# Tests for hack/check-conformance-corpus.sh: the frozen-corpus gate must
# notice edits, additions and removals, and honour a waiver.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script="$here/check-conformance-corpus.sh"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

mkdir -p "$tmp/conformance/cases" "$tmp/conformance/corpus"
printf 'id: a\nhcl: |\n  resource "x" "y" {}\n' > "$tmp/conformance/cases/a.yaml"
printf '# frozen corpus\n' > "$tmp/conformance/corpus/README.md"

fail() { echo "FAIL: $*" >&2; exit 1; }

CORPUS_ROOT="$tmp" "$script" regen >/dev/null || fail "regen failed"
CORPUS_ROOT="$tmp" "$script" verify >/dev/null || fail "verify failed on a fresh corpus"

printf 'id: a\nhcl: |\n  resource "x" "y" { cluster = "123" }\n' > "$tmp/conformance/cases/a.yaml"
if CORPUS_ROOT="$tmp" "$script" verify >"$tmp/out" 2>&1; then
  fail "verify accepted an edited case"
fi
grep -q 'conformance/cases/a.yaml' "$tmp/out" || fail "edited file not named: $(cat "$tmp/out")"

CORPUS_ROOT="$tmp" "$script" regen >/dev/null
printf 'id: b\nhcl: |\n  resource "x" "y" {}\n' > "$tmp/conformance/cases/b.yaml"
if CORPUS_ROOT="$tmp" "$script" verify >"$tmp/out" 2>&1; then
  fail "verify accepted an unrecorded case"
fi
grep -q 'conformance/cases/b.yaml' "$tmp/out" || fail "new file not named: $(cat "$tmp/out")"

cat > "$tmp/conformance/corpus/waivers.yaml" <<EOF
- path: conformance/cases/b.yaml
  ticket: ROSAENG-00000
  reason: test waiver
EOF
CORPUS_ROOT="$tmp" "$script" verify >/dev/null || fail "waiver was not honoured"

rm -f "$tmp/conformance/cases/a.yaml"
if CORPUS_ROOT="$tmp" "$script" verify >"$tmp/out" 2>&1; then
  fail "verify accepted a removed case"
fi

# The gate runs from git hooks, where GIT_DIR is set; it must not depend on it.
if ! ( cd "$here/.." && GIT_DIR=/nonexistent "$script" verify >/dev/null 2>&1 ); then
  fail "verify depends on GIT_DIR or the working directory"
fi

echo "ok"
