# Orrery proof recipes

`.orrery/proofs.toml` names the version 1 commands, members, obligations,
phases and witnesses. Keep configured release checks. The pinned commands remain the bootstrap path for retained work.
The dispatcher supports discovery, Go batches and auxiliary recipes.
Discovery resolves inputs independently of batch execution. Go batches
accept resolved requests directly.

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

Use Go `encoding/json` on `proof.RecipeRequest` and `proof.RecipeResult` in
`internal/proof/recipeexchange.go`.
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
`manifest` with digest, tree and coverage. Use the returned expectations
and carry the original claims forward. The caller binds the candidate to the
actual tree and checks that the resolved inputs still hold. Run returns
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

## Discovering a scope

Send the phase's candidate obligation/member/witness triples for one recipe.
To inventory all readers, include every applicable catalog triple and discover
each recipe in that phase. Discovery filters the requested subset. Go results
carry package operands and, for each matching scan, a separate test regex
from the reviewed selector. The project release scan runs
`TestOrreryReleaseStepsProjectFileAccepted`. A package run may supply that
witness. Its presence and outcome still need checking.

Include required Go names in the initial discovery request. Discovery
resolves the package operands and seals the retained names with them.
Pass the returned `expected` and `manifest` together to run. A selected
race with required names and no resolved packages reports missing, even
if the request supplied a package. Ordinary empty selections still record
why the member was inapplicable.

Pass the selection base explicitly. To reproduce check-changed, use the
argument if supplied, otherwise the ancestor from `ORRERY_GATE_BASE`, otherwise
the merge base of HEAD and origin/main. Use a private, stable checkout at
`candidate`. Discovery resolves the revisions to commits and records the HEAD
tree and index identity. It compares the worktree with the base for selection
and with HEAD for actual overlays, including nonignored untracked files in
both. Paths come from NUL-delimited Git output, with renames exposed as both
sides. Sources carry mode and content hash or an explicit missing state.
An optional input manifest can supply `requested_overlays` and must include
the requested members in coverage. Actual overlays are ordered by path,
with operation `write` or `delete` and Go file mode strings for writes.

The digest covers deterministic protobuf bytes with digest unset. Inputs
include the reviewed pin and resolved expectations by hash, candidate files
including the declaration, configuration and locks, tool versions, selected
environment settings by hash, effective Go settings and the Go dependency
listing for Go recipes. Claim identity hashes the JSON of the accepted claims,
including argv or supplied evidence. Proto discovery resolves the first
version-sorted merged tag off HEAD and records its ref and commit.
Rediscover before relying on a previous result and compare identities.
A moving tag, changed environment or edited declaration can change the
manifest without changing review authority. Discovery neither freezes a
moving checkout nor inventories ignored caches or every ambient variable.

Changed Go scope follows nearest package ownership, production and test
dependencies, binary consumers and holdertest users. Missing packages or
an incomplete graph broaden selection and leave gaps. Android also reads
Magnum binpb, usage replay and the epic and design push payloads. Web reads
usage replay, Magnum JSON, Android UI and fonts. Full check and changed
script checks retain their own catalog phases.

Inspect selection bases for non-applicability reasons. An empty expected
array needs no run for that subset. Inspect gaps independently, even for
empty results. Unknown checkout impact retains requested readers. Unreadable
files, unsupported paths or symlinks, missing tools, unresolved revisions,
missing comparators and uncovered changes such as `nix/` need model review.
A digest identifies the inventory even when some inputs are unavailable.

## Inspect a Go batch

Run `go-whole`, `go-selected` or `go-scans` with the resolved request above.
Use checkout-relative package names such as `./internal/hostexec` on each
selected lint and race member. For a whole-module selection use `./...`.
Give race members any required top-level test names in `tests`. Each name
must match exactly and pass in the computed scope. The race still runs
the entire package set. Named scans retain their reviewed package and
Go `-run` expression once. Additional names are literal requirements on
that scan's output and cannot widen the expression. A passing test or scan
can coexist with a missing race witness in the same report. Request sockets and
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

## Replaying the historical comparison

Run the on-demand comparison from the reviewed checkout with the development
shell. It needs the Git object for HEAD and its tracked declaration.

```sh
scripts/in-devenv -c 'set -o pipefail; go test -tags sqlite_preupdate_hook,libsqlite3,proofreplay -count=1 -v -run '\''^TestProofRequiredGoWitness$'\'' ./internal/integration | awk '\''{print} /^--- PASS: TestProofRequiredGoWitness \(/ {ok=1} END{exit !ok}'\'''
scripts/in-devenv -c 'set -o pipefail; go test -tags sqlite_preupdate_hook,libsqlite3,proofreplay -count=1 -v -run '\''^TestProofCoverage$'\'' ./internal/integration | awk '\''{print} /^--- PASS: TestProofCoverage \(/ {ok=1} END{exit !ok}'\'''
```

The required-name replay also needs Git object
`f1bd88f48863218543bf0b92bc3880edb88207ef`. It runs the reviewed discovery
and batch commands from temporary released sources and the current checkout
against isolated reductions. Compare requested and resolved names, package
events, attempt and manifest IDs, and sibling verdicts. The released
dispatcher must lose the name and falsely succeed. The candidate must
report missing for absent, mixed and zero-test cases, distinguish skips
and failures, and accept an exact pass.

The historical replay resolves the declaration from Git, builds the dispatcher once and
invokes discovery and run in separate processes. Compare each bb66c9011
expected list with the observed IDs and the attempt lines. The latter show
the manifest digest prefix, batch exit, integrity, artifact count and
member outcomes. The replay reads the temporary artifacts before cleanup
and verifies their run, size and SHA256. State 4 means success, 5 failure
and 7 a missing witness. A mixed batch must preserve its successful siblings.

The historical inventory in `internal/integration/testdata/proofcoverage`
supplies the old full and changed scopes. A whole run measures filtered
atomic coverage. A changed run over every Go package still supplies only
selected race, lint, sockets and budget. Budget lines replace the repeated
console tail. The project scan exercises the current release test name
with ordered push-main, tag and three command kinds. The changed script
cases exercise the two readers absent from full check.

All candidate trees are temporary local modules with local tags. Go
compilation, lint, race, CPU reporting, coverage, sqlc, Buf lint and
compatibility, Node, TypeScript, esbuild and promtool run on small inputs.
Reduced helpers check orphan markers, documentation, script behavior,
migration output and deterministic client regeneration. A local Android
adapter packages sources, checks a Kotlin fixture and emits JUnit after
reading the inputs. The invented shared JSON occupies the epic payload
path only inside the reduction. Compare its digest and the proto and flake
digests with the reader output. This proves selection and evidence handling
without a device, a Nix build, a live gate or any Magnum data. The explicit
claims use separate accepted commands. Uncovered Nix changes remain gaps.

Four controls must pass by observing the intended problem. An untested
statement drops coverage below 80% while race succeeds. Removing the
release reader leaves the other project scans green. A broken lint script
exits 23 while sibling scripts pass. A claimed test name absent from
successful output stays missing even though the batch exits zero.

## Host integration

The reviewed `.orrery/proof-stages.toml` binds both writer gates at `task-gate`.
It maps `task-baseline` and `task-witness` to red, and `task-candidate` to green.
Keep the claim phase for composition. The policy maps task and green gates, integration,
conflict, take_main, release and fulfillment to the union of declaration phases.
Resolve each applicable obligation once per receiver. Keep the whole check's
coverage and generation work, changed reader scans, cleanup and resource
controls, and Android shared readers. Supply claims separately per accepted
receiver. A negative reader selection records its provenance. An empty member
list offers no execution or reusable proof. Inspect the selection entries and
uncovered paths before recording an explained inapplicability decision.
Preserve the effective obligation's required, always, fresh and after-release
flags and the receiving authority's independent and freshness identities.

Construct `enginehost.ProjectRecipes` from the authorized hosts, frozen stage,
reviewed pin, original named expectations or accepted claim, placement timing
and trusted sandbox. Pass its `Check` method and the same resolver to
`NewProofCoordinator`. The requested manifest carries the reviewed recipe,
argv, directory, declaration digest, requested overlays and coverage phase and
base. Use full Git commit IDs. The optional overlay callback must apply and
measure authorized contents inside the private candidate checkout.

The sandbox factory returns an absolute launcher and arguments. The bridge
appends the reviewed argv, starts it in a separate detached checkout of the
reviewed base and supplies a private JSON exchange. The launcher must protect
the reviewed checkout, repository metadata, request and result from candidate
processes, restrict writes to the disposable candidate and authorized outputs,
and isolate child processes from the trusted reporter. Provide the same tool
environment on both paths. No unsandboxed fallback is installed.

Discovery checks the wire digest before recording measured negative selections
and input gaps. The host sends the original selection as optional `recheck`
on run requests. The reviewed dispatcher repeats discovery inside the actual
execution environment and verifies the selected subset before starting work.
The host checks occurrence, manifest, witnesses and rooted output bytes before
retaining artifacts with the evidence run. Unknown inputs stay visible and
force private work through the reservation ledger. The applicability service
re-resolves the receiving manifest before and after judgment.

### Host isolation for reviewed stages

The execution host supplies an absolute `ORRERY_PROOF_BWRAP` and the approved
`ORRERY_PROOF_BWRAP_SHA256` through its own command environment. The host
adapter checks the binary and probes namespace support before it installs
the reporter launcher. An executable found on a checkout's PATH supplies
no authority. Missing configuration, mismatched bytes or a denied namespace
leaves proof work unresolved. The daemon does not provision tools.

On Linux the Home Manager node service exposes the Nix bubblewrap binary
under its own configuration directory. Its environment file carries the
digest of that build. The probe uses disposable scratch in the same way
as discovery and execution. For a fleet node, a temporary directory with
no explicit parent is created inside the node’s private state directory.
Explicit paths still pass the normal root checks.

The private request carries the measured launcher so an older dispatcher
that rejects unknown fields refuses the invocation. The reviewed reporter
runs outside the child namespace. Discovery, launch recheck and execution
use the same child boundary. It exposes Nix store tools, read-only Git
metadata, a private temporary filesystem, the disposable candidate and the
authorized output and socket directories. The request, result and reviewed
checkout stay outside. This requires a detached worktree and a usable Nix
toolchain. Tools, dependencies or services unavailable there remain risks
for the reviewer to address.

For an unaffected reader, inspect the exact discovery manifest and the
explained decision together. Check the base, HEAD, candidate, phase and
member. A selected member, an ambiguous exclusion, unresolved inputs or
a required named test keeps work due. An exclusion gives no execution
or assertion credit.

### Combined fulfillment sources

The host takes the ordered delivery vector and local Change from the frozen
fulfillment stage. The reviewed recipe hashes the entire vector into Config.
Each measured peer adds a Sources entry named by the exact Change ID, with
its released commit as identity, the repository and vector position in
provenance and a SHA-256 over paths, Git modes and measured content hashes.
Change names must be unique and disjoint from candidate source paths.
Only the local checkout supplies the reviewed candidate and test overlay.

For a peer in the same repository, the reporter compares its base and
release trees. Every changed entry must survive in the receiving commit
and in the checkout used by the command, including executable bits and
deletions. An empty delta, a reverted change or an overlay that substitutes
peer bytes cannot establish composition.

For accepted command claims across repositories, use the zero-based vector
position to read a private snapshot. For example, a shell command can run
`cmp expected "$ORRERY_DELIVERY_1/value"` when the second Change supplies
`value`. The reporter resolves the commit in that repository on the execution
host and writes regular Git blobs into a fresh directory. The isolated child
gets a read-only mount without peer Git metadata. Linux inotify must observe
a file read from each external snapshot during each claim command. This
checks consumption. Reviewers still judge whether the assertion tests the
interaction. Local checks and evidence-only claims receive no external
snapshot or external source credit.

Missing commits, unsupported entries such as symlinks in a peer snapshot,
source collisions and unread snapshots stop the exchange with a diagnostic.
Discovery and physical launch independently materialize inputs. The reporter
checks the bytes again before returning the result, the host checks the
sealed manifest, and applicability repeats discovery. A changed peer or
vector invalidates the combined result. Independent stages keep their own
manifests.
