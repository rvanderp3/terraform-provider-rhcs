#!/usr/bin/env bash
# Copyright Red Hat
# SPDX-License-Identifier: Apache-2.0
#
# Freeze gate for the conformance compatibility corpus.
#
# The frozen HCL case files and the committed state fixtures are the contract
# that proves existing configurations keep working. Editing one silently is how
# that contract rots, so any change to an existing path must be recorded
# (`regen`) or waived with a ticket.
#
# Usage: check-conformance-corpus.sh [verify|regen]
set -euo pipefail

mode="${1:-verify}"
# Resolve from the script's own path: git sets GIT_DIR for hooks, and
# `git rev-parse --show-toplevel` then reports the -C target instead of the
# repository root, which made the gate look for the corpus in hack/.
repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
root="${CORPUS_ROOT:-$repo_root}"
sums="$root/conformance/corpus/SHA256SUMS"
waivers="$root/conformance/corpus/waivers.yaml"

# Paths that are metadata, not corpus content.
is_metadata() {
  case "$1" in
    conformance/corpus/SHA256SUMS | conformance/corpus/waivers.yaml | conformance/corpus/README.md) return 0 ;;
  esac
  return 1
}

corpus_files() {
  local dir
  for dir in conformance/cases conformance/corpus; do
    [ -d "$root/$dir" ] || continue
    (cd "$root" && find "$dir" -type f | LC_ALL=C sort)
  done
}

compute() {
  local file
  while IFS= read -r file; do
    is_metadata "$file" && continue
    (cd "$root" && sha256sum "$file")
  done < <(corpus_files)
}

waived() {
  [ -f "$waivers" ] || return 1
  grep -qE "^[[:space:]]*-[[:space:]]*path:[[:space:]]*$1[[:space:]]*$" "$waivers"
}

case "$mode" in
  regen)
    compute > "$sums"
    echo "recorded $(wc -l < "$sums") corpus files in ${sums#"$root"/}"
    ;;
  verify)
    if [ ! -f "$sums" ]; then
      echo "FAIL: ${sums#"$root"/} is missing; run: make conformance-corpus-regen" >&2
      exit 1
    fi
    recorded=$(mktemp)
    cp "$sums" "$recorded"
    status=0
    while IFS= read -r line; do
      [ -n "$line" ] || continue
      path=${line#*  }
      want=${line%% *}
      if [ ! -f "$root/$path" ]; then
        echo "FAIL: $path was removed from the frozen corpus" >&2
        status=1
        continue
      fi
      got=$(cd "$root" && sha256sum "$path" | cut -d' ' -f1)
      if [ "$got" != "$want" ] && ! waived "$path"; then
        echo "FAIL: $path changed; add a waiver or regenerate intentionally" >&2
        status=1
      fi
    done < "$recorded"

    while IFS= read -r file; do
      is_metadata "$file" && continue
      if ! grep -q "  $file\$" "$recorded" && ! waived "$file"; then
        echo "FAIL: $file is not recorded; run: make conformance-corpus-regen and commit" >&2
        status=1
      fi
    done < <(corpus_files)
    rm -f "$recorded"
    exit "$status"
    ;;
  *)
    echo "usage: $0 [verify|regen]" >&2
    exit 2
    ;;
esac
