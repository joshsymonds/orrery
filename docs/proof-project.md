# Orrery proof recipes

`.orrery/proofs.toml` names the version 1 commands, members, obligations,
phases and witnesses. Existing gates and release checks still run as configured.
Go batches accept resolved requests directly. Discovery and
auxiliary execution currently return unavailable records.

## Direct invocation

From the reviewed project root in the project development environment, use
each recipe's discovery argv or run argv directly. For example, with two
independently prepared JSON requests:

```sh
go run ./scripts/proofproject discover go-selected < discovery.json > selection.json
go run ./scripts/proofproject run go-selected < resolved.json > observation.json
```

No scheduler or previous process is required. Send one JSON object to stdin.
A nonzero exit means the exchange failed. Exit zero means stdout contains a
result, including when no proof was obtained. Diagnostics go to stderr.

Use Go `encoding/json` on the types in `scripts/proofproject/exchange.go`.
The outer names below are literal. Nested proof records use generated Go
JSON tags (snake case, numeric outcomes), and the pin uses its own JSON tags
including base64 original bytes.

* Trusted preparation calls `proof.Resolve` on the reviewed Git blob with the
  review authority and any accepted overrides. Supply that entire `pin`,
  `declarationSha256` equal to its SHA256, and `version` 1. Pin validation
  reconstructs effective values. A candidate declaration edit is an input
  change and cannot replace the reviewed catalog. The caller authenticates
  the review and claims. The digest alone cannot establish that authority.
* Allocate separate existing absolute directories `root` (private disposable
  candidate checkout) and `artifacts` (private output directory) per attempt.
  Neither may contain the other. The execution seam runs argv in `root` and
  streams output to batch writers. Directory validation provides no sandbox.
* Set `base` and `candidate` to the selection revisions. Use a declared
  `phase` and a nonempty `expected` array. Each item binds `obligation`,
  `member` and `witness` from that recipe, with resolved `packages` and
  `tests` where applicable. A subset request only accounts for that subset.
  For example, phase `check-changed` can request
  `[{"obligation":"selected-race","member":"selected-race","witness":"selected-race","packages":["./internal/proof"]}]`.
* Only the claims recipe takes `claims`. Each carries the accepted `agreement`
  (contract, version and plan), `requirement`, actual claim `phase`,
  expected `witnesses` and either approved `argv` or supplied `evidence`
  output references. The catalog phase is `claim`. A gate pass cannot
  discharge the claim or issue an assertion verdict.

## Stage boundaries

Discovery returns `expected` and a `manifest` for the reviewed run argv.
Resolved records identify the actual tree, requested and actual overlays,
selection bases, sources, dependencies, config, toolchain, external and
environment inputs with identities, hashes, outcome and provenance. Coverage
kind is the phase, basis is `base`, members are catalog IDs and gaps describe
unresolved impact. Keep uncovered changes such as `nix/` visible for a model
to seek evidence. Neither gate requires a flake build.

Run takes the same request fields plus a unique `attemptId` and resolved
`manifest` with digest, tree and coverage. Discovery's current gap-only
manifest cannot be used as a resolved input. The caller supplies trusted
resolved inputs and binds the candidate to the actual tree. Run returns
`observation` linked by attempt and manifest digest. Inspect each member's
name, witness, state, reason and outputs independently. Output references
identify run, kind, name, hash, size, media type and integrity. Missing
exit code, absent witnesses, truncation and unavailable or mixed results
must remain visible. The dispatcher echoes version, declaration digest and
phase. It does no scheduling, reuse or adjudication.

Whole race, atomic coverage profile and filtered 80% floor are separate.
Selected race even over `./...` supplies no floor. Preserve reverse imports,
binary and fixture readers and each matching scan even under a broader run.
CPU budget lines are advisory. Cleanup and socket checks remain observable.
Android has changed and shared-input scopes, including proto, flake.nix,
flake.lock and shared fixtures even on fixture-only edits. Whole check
does not imply Android or the changed-only script tests.

## Inspect a Go batch

Run `go-whole`, `go-selected` or `go-scans` with the resolved request above.
Use checkout-relative package names such as `./internal/hostexec` on each
selected lint and race member. For a whole-module selection use `./...`.
Give race members any required top-level test names in `tests`. Named scans
use their reviewed package and Go `-run` expression. Request sockets and
budget alongside the tests they inspect. Each invocation records the two
`just` reapers before running the checks. Use an isolated runner where
these test-process cleanup commands are appropriate.

```sh
jq '.observation | {exit_code, integrity, truncated, coverage}' observation.json
jq -r '.observation.members[] | [.name, .state, .reason] | @tsv' observation.json
jq -r '.observation.outputs[] | [.sha256, .name] | @tsv' observation.json
```

Read the batch exit code (0 or 1) alongside the member states. In
`proto/orrery/v1/proofs.proto`, 4 means succeeded, 5 failed, 6 mixed,
7 missing, 10 contradictory and 11 skipped. Look for `package:` and
`test:` entries beside the recipe IDs. Broader races also report the
catalog scans for the packages in scope. A no-test package cannot
supply a named match. Check the gaps even if other members passed.

Resolve each output name under the request's `artifacts` directory.
The private `go-*` directory holds per-command stdout and stderr,
the original `*.jsonl` Go events, test artifacts, `test-budget.record`
and, when requested, advisory `test-budget.lines`. For whole coverage
compare `coverage.out` with `coverage.cov.out` and inspect the last
`total:` in `coverage-floor` against the floor member's measured value.
Only the temporary tmux directory is removed.
