# Orrery proof recipes

`.orrery/proofs.toml` names the version 1 commands, members, obligations,
phases and witnesses. Existing gates and release checks still run as configured.
This stage publishes the exchange, dispatcher and
auxiliary recipes. Discovery and Go execution are separate stages.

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

## Auxiliary runs

Use a fresh, writable checkout and empty artifact directory for each request.
The runner clears and regenerates files **in that checkout**, including embedded
schema, generated clients, web bundles and Android reports. Never point it at a
working copy you want to keep. Use the project development shell with the same
tools and dependencies as the justfile. For example, run these separately with
resolved inputs prepared as above.

```sh
go run ./scripts/proofproject run generated < generated.json > generated-result.json
go run ./scripts/proofproject run claims < claims.json > claims-result.json
```

Choose the recipe and a subset of its catalog members. For example, requesting
`web-untracked` from `generated` regenerates the web client first. Prerequisites
run once within the request and their outputs accompany dependent members.
Only requested members count toward coverage.

| Recipe | Prerequisites and observations |
| --- | --- |
| cleanup | Go and access to the host's test processes for the two reapers |
| repository | Lock files, jq and the documentation and pin scripts |
| proto | Buf, Git history with merged tags and tar. Compatibility records the selected tag, its commit and HEAD |
| generated | sqlc, Go with SQLite, Buf and generator plugins. Go and schema compare to the index. Android and web compare to HEAD and list untracked files separately |
| web | Web dependencies, tsc, esbuild and Node. Tests require source files, bundles and passing TAP output. Page outputs are checked separately |
| alerts | promtool and the repository rule fixtures |
| scripts | The gate and helper script fixtures and development tools |
| changed-scripts | Only check-changed requests run the bash check-changed test and moved-checkout lint test |
| android | Nix Android shell and Gradle, with optional ORRERY_BOX_CACHE. Assembly, lint and JVM tests require an APK, lint report and JUnit results respectively |
| claims | The caller supplies reviewed claims and any tools needed by the exact approved argv |

For web and JVM tests, `tests` can require exact TAP names or JUnit method
names (optionally class-qualified). Web source paths are also accepted.
For each accepted claim, the `claim` JSON artifact retains the agreement,
requirement, phase and original request. Use exact stdout lines or named verbose
Go test passes as command witnesses, or supplied output names with successful
integrity for evidence witnesses. Supplied references retain their original
run and hash. The runner records observations for review without judging the
assertion or authorizing another command.

Read artifact names relative to `artifacts`. Each invocation has stdout, stderr
and a JSON command record with argv, environment overrides, nullable exit and
any error. Generated bytes are followed by a JSON path record. The observation
reports the first nonzero exit, zero for normal successful exits and no code
when no process ran or an exit was unavailable. Inspect member states even on
zero. Drift or command failure is failed, absent output or test is missing,
a skipped test or blocked dependency is skipped, and interruption or inability
to launch is unavailable. Different sibling outcomes produce mixed integrity.
