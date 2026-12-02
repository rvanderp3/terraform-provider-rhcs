#!/usr/bin/env bash
# Copyright Red Hat
# SPDX-License-Identifier: Apache-2.0
#
# Probe for build/conformance.Dockerfile: the image must run the offline tier
# with no network and no credentials.
set -euo pipefail

repo_root=$(git -C "$(dirname "${BASH_SOURCE[0]}")" rev-parse --show-toplevel)
cd "$repo_root"

engine=${CONTAINER_ENGINE:-podman}
image=${CONFORMANCE_IMAGE:-conformance:test}
version=$(grep -oE '[0-9]+\.[0-9]+\.[0-9]+' conformance/versions.yaml | tail -1)

"$engine" build -f build/conformance.Dockerfile -t "$image" .

out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT

"$engine" run --rm --network=none -v "$out:/out:Z" "$image" \
  run --tier=1 --cases /opt/conformance/cases --provider registry --version "$version" --out /out >/dev/null

grep -q "mapped-only" "$out/results.md" || { echo "FAIL: no tier line in results.md" >&2; exit 1; }
grep -q '"verdict": "pass"' "$out/results.json" || { echo "FAIL: no passing case" >&2; exit 1; }
echo "ok: $image ran the offline tier with --network=none"
