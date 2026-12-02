# Conformance corpus

Frozen inputs for the compatibility gate:

- `../cases/**.yaml` — the HCL and assertions that define a case.
- `<case>/<version>/state.json` — the state a released provider produced for that case.

`SHA256SUMS` records every file here and under `../cases/`. Verify with
`make check-conformance-corpus` (part of `make pre-push-checks`).

Never edit an existing entry by hand. If a change is intentional, run
`make conformance-corpus-regen` and commit the new checksums. If a change must
stay (for example a corrected fixture), add an entry to `waivers.yaml` with a
ticket and a reason.
