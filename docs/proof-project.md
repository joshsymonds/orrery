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

A Go timeout panic with a matching failed package explains unfinished tests
in that package. The reader reports a failed run and preserves the timeout
diagnosis. Unfinished tests cannot satisfy named claims. A malformed stream,
an absent package result or unrelated incomplete tests still leave evidence
missing. The timeout gives no permission to assume success or retry.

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
`TestOrreryReleaseStepsProjectFileAccepted`. Changes to the project file or
stage policy also select `TestCompositionGateParity` to compare bound checks
with gate declarations. A package run may supply a scan witness. Its presence and outcome still need checking.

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

A selection basis has an identity and a `sha256` that is the SHA-256 of that
identity's exact string. `internal/proof` checks this for every selection basis
when it excludes a reader, so a basis that breaks it cannot exclude anything.
Revisions use the commit ID. The changed paths identity is the NUL-joined list
of paths. A measured empty set uses the marker `/no changed paths`, which
starts with `/` and so is not a legal path. Discovery hashes the marker like
any other identity, so an identical tree passes the check. An unavailable
diff leaves identity and hash empty and stays a gap. `not applicable` is
hashed the same way when a reader is excluded. Sources and environment entries
are not selection bases. A source's identity is its mode and content hash, so
its `sha256` is the content hash alone and not the hash of its identity.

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
can coexist with a missing race witness in the same report.

A standalone `selected-sockets` or `selected-budget` request runs the race
over its own resolved packages. The full report retains the prerequisite and
the raw test stream. Only requested witnesses enter the execution ledger.
Compatible members requested together use one race. Each member still needs
its own named tests and check result. A different package selection cannot
borrow the measurement.

For `go-scans`, sockets and budget inspect every applicable reader from
the rechecked discovery. A batch runs each reviewed package and expression
once, including explicitly scheduled readers. A reader requested without
diagnostics runs on its own. Missing or ambiguous scope cannot establish
either diagnostic. A partial test stream leaves the measurement incomplete.
Inspect the raw events for supplemental readers. Only scheduled members
receive witness credit. A socket leak and a missing CPU record have
independent outcomes. Each test binary contributes a CPU line, including
when two expressions select tests in the same package.

Each Go batch checks that `/var/tmp` is outside a checkout before using it
as the stable scratch parent for both reapers and the commands they inspect.
The tmux directory is private to the batch. The batch also makes a run-scoped
holder build directory under the same scratch parent and passes it to every
command as `ORRERY_TEST_HOLDER_DIR`, so the packages of one run share one
`orrery` build, published only after a successful build. The directory is
removed when the run ends, including after a failure. A value the parent
environment carries is replaced, never passed to the tests. The runner needs a writable,
executable scratch filesystem with trusted ancestry. A private subdirectory
inside a checkout still inherits the checkout's Git marker. Use an isolated
runner where these test-process cleanup commands are appropriate.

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

Go can emit an `artifacts` event before either a passing or a failing
test finishes. Keep it in the JSONL as metadata. The reader never follows
its path or uses it as a terminal result. Missing terminals, failed tests
and unknown actions still affect the report.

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

The current replay adds a Python schema reader for the PostgreSQL
obligation, without starting a PostgreSQL server for that reader. A
schema-only newline change must fail the generated schema diff. The
fixture restores the candidate bytes before checking subsequent readers.
Flake changes exercise the shared tools as well as Android.

Four other controls must pass by observing the intended problem. An untested
statement drops coverage below 80% while race succeeds. Removing the
release reader leaves the other project scans green. A broken lint script
exits 23 while sibling scripts pass. A claimed test name absent from
successful output stays missing even though the batch exits zero.

## Host integration

The [stage policy](../.orrery/proof-stages.toml) selects the first phase
**in each obligation** that the binding offers. Changing the order of
the binding alone has no effect. The following applies to new reviewed
pins. Literal gates, explicit Contract commands and older pins keep their
own behavior.

| Boundary | Required work |
| --- | --- |
| Writer `task`, `green` and `task-gate` with `check_changed`, plus `integrate`, `round`, `integration` and `conflict` | Discover changed and shared readers and retain the claim. Selected Go lint, race, sockets and budget follow the package set. Matching scans keep their own witnesses, sockets and budget. |
| Writer `check` and the mapped `take_main` sync | Keep the entire `check` inventory, including the filtered 80% floor. Retain affected changed-only readers, Android and the claim. |
| Release | The separate `coverage` phase requires all six whole Go members on the candidate. Web, proto, generation, scripts, alerts, PostgreSQL and Android run by changed or shared input. The claim remains required. Each publication action retains its own authority and postcondition. |
| Fulfillment | Keep the existing combined inventory and each accepted claim. [Reader exclusion](../internal/proof/stage.go) rejects a consumer naming a Requirement. Narrowing regression work here needs the engine to distinguish it from the claim and validate exclusions against the combined delivery. |
| Task baseline and witness, then candidate | Red, then green claim evidence. |

The [reader matrix](../scripts/proofproject/impact_test.go) compares
committed edits using the reviewed bindings, a controlled Go dependency
listing and sealed manifests. The matrix counts selected readers. Grouping and reuse determine physical launch counts.

| Edit | Readers beyond common cleanup, pin and claim work |
| --- | --- |
| A CLI package used by the CLI binary | That package, the CLI, integration, tmuxconf and holdertest consumers, the host seam scan and doc cites. |
| `internal/store/taskladder.go` | Store and its importers, the daemon's integration tests, the build tests that parse the file, the host seam scan, doc cites and the PostgreSQL check. |
| `docs/contract.md` | Build and store tests plus doc cites. |
| `docs/usage.md` | Ledger and server tests plus doc cites. |
| `docs/accounts.md` | Account routing tests plus doc cites. |
| `.orrery/project.toml` | Deploy command parser and reviewer tests, the daemon’s specialist review test and the five engine host scans for gate parity, release steps, migrations, runners and reports. |
| `.orrery/reviewers/test_parsimony.md` | The daemon’s specialist review test checks the role loaded from the file and the obligations retained in the review. |
| Proof stage policy | Daemon and project tests that load the policy, plus the composition gate parity scan. |
| Proof declaration at its reviewed pin | Daemon, engine host and project tests that load the declaration. A candidate differing from the pin still reports a gap. |
| Usage replay JSON | Go server and its importers, web and Android. |
| Magnum fixture | Go fixture package and importers, plus Android for binary protobuf or web for JSON. |
| Store schema | All Go packages, PostgreSQL, role parity, sqlc and fresh schema comparison. Changes to generated outputs also select the corresponding generator and drift checks. |
| Flake lock | All Go packages, Android and the shared whole-check tools, including web, proto, generation, scripts and alerts. |

The [selector](../scripts/proofproject/readers.go) adds direct test readers after
following imports and binary consumers. A contract edit therefore selects the
store tests without pulling in every importer of the store. Missing reader
packages leave a gap and widen selected Go checks to all packages.

The [fixture audit](../scripts/proofproject/reader_audit_test.go) runs in the
project tests. Discovery does no source scan for these mappings. The audit
checks literal paths starting with `../` that name existing files, including
literal joins, in ordinary Go tests under `cmd`, `internal` and `scripts`.
A direct package selection, a whole Go selection or a matching catalog scan
covers the reader. For example, the build tests must still run for edits to
`../planner/role.md` if build stops importing planner. Review indirect reads,
directory walks, computed paths and build-tagged replay fixtures separately.
Keep synthetic checkouts and their expected package lists in sync with new readers.

Run `go test -run '^(TestStageReaders|TestFixturePackages|TestRepositoryFixtureReaders|TestProofStagePolicy|TestWholeCheckInventory)$' -v ./scripts/proofproject`
in the development environment. Inspect each excluded member's measured
basis and the receiving decision. Unknown inputs and uncovered paths still
need review. An empty selection supplies no execution or claim evidence.
Preserve required, always, fresh and after-release flags and the receiver's
independence and freshness requirements.

Construct `enginehost.ProjectRecipes` from the authorized hosts, frozen stage,
reviewed pin, original named expectations or accepted claim, and placement timing. Pass its `Check` method and the same resolver to
`NewProofCoordinator`. The requested manifest carries the reviewed recipe,
argv, directory, declaration digest, requested overlays and coverage phase and
base. Use full Git commit IDs. The optional overlay callback must apply and
measure authorized contents inside the private candidate checkout.

The bridge starts the reviewed argv in a separate detached checkout of
the reviewed base and supplies a JSON exchange. Discovery, launch recheck
and execution run commands directly in the disposable candidate checkout
with the reviewed base’s `[release.commands].env` prefix and recipe overrides.
Orrery uses `scripts/in-devenv` here. Projects without a prefix inherit the host environment. They inherit the host user's
network and filesystem access, including access to caches and credentials.
Run only trusted code. Separate directories and digest checks help detect
mistakes but cannot protect the reporter against malicious same-user code.

Discovery checks the wire digest before recording measured negative selections
and input gaps. The host sends the original selection as optional `recheck`
on run requests. The reviewed dispatcher repeats discovery inside the actual
execution environment and verifies the selected subset before starting work.
The host checks occurrence, manifest, witnesses and rooted output bytes before
retaining artifacts with the evidence run. Unknown inputs stay visible and
force private work through the reservation ledger. The applicability service
re-resolves the receiving manifest before and after judgment.

### Retaining a reviewed run

The controller reads the completed run report and its declared files in
bounded chunks through the worker's rooted file interface. Both ends
must support the chunk operation. The ordinary artifact limit still
applies to ordinary captures. The controller decodes the staged report,
checks its identity and verifies the size and SHA-256 of each supplied
file before linking that file into the evidence store. A digest identifies
bytes. It gives no credit for a failed or incomplete measurement.

An interrupted transfer can restart from the original exchange during
authorized recovery of the same live attempt. Keep the holder and exchange
until the capture and observation are durable. A retired generation stays
retired. Preserve its files for diagnosis. The reviewed checkout for an
existing execution remains at the original pin, including its report reader.
Adopting a corrected reporter under the current pin policy requires a new
reviewed execution.

### Inspecting a selection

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
release trees. To count as a source, every changed entry must survive in the receiving commit
and in the checkout used by the command, including executable bits and
deletions. An empty delta, a reverted change or an overlay that substitutes
peer bytes cannot establish composition.

An earlier checkout may lack edits made in a later release on the same
target. The [reporter](../scripts/proofproject/manifest.go) checks strict
Git ancestry between the two full commit IDs and requires a nonempty
supported change from both the peer's base and the receiving commit. In
this case the ordered delivery still binds the later revision, but the
earlier measurement gets no source credit for it. It can support its own
obligation locally. The later checkout must still show the combined
result with the earlier contribution present. Every retained policy
applies at its own release. A missing interaction still blocks fulfillment
wherever the agreement requires one.

For accepted command claims across repositories, use the zero-based vector
position to read a private snapshot. For example, a shell command can run
`cmp expected "$ORRERY_DELIVERY_1/value"` when the second Change supplies
`value`. The reporter resolves the commit in that repository on the execution
host and writes regular Git blobs into a fresh directory. The command receives
the snapshot directory without peer Git metadata. Linux inotify must observe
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

## Using one run for a project check and proof

A reviewed composition binding can name the project command implemented by
a required phase. For example, this is the shape of a sync binding for
a project with one phase.

```toml
[[bindings]]
stage = "take_main"
scope = { required = true, phases = ["suite"] }
checks = [{ name="verify", phase="suite", argv=["./ci/test"], limit=120 }]
```

This mapping is a project commitment. Review the complete list of commands,
side effects and evidence when changing either entry point. Orrery checks
the gate definition at the pinned base. The named gate must use the default
pool, with matching arguments and deadline and no additional conditions.
Every obligation in that phase must require evidence before release. The
composition report lists the check and each decision. A missing result,
exclusion or failed assertion cannot satisfy the check.

Deploy parser support before adding a binding. Keep the literal integration
check where reviewers use its timing and budget output. The inventory
test compares the dependencies of `just check` with the required obligations.
`check_changed` still has its own comparison base. Explicit contract
commands, unbound gates, outstanding literal attempts and earlier policy
pins keep their execution paths.

A project reporter may add a measurement digest before its receiver digest
when the receiver identity has no effect on execution. Changing selection,
command, toolchain, candidate, comparison base or environment must change
the physical identity. A fresh sample or unresolved input prevents reuse.
A peer in the same agreement and stage can wait for a matching run. The
producer owns admission and cancellation. Each consumer checks access,
reads retained evidence and makes its own applicability and review decisions.
Concurrent notifications are local to a coordinator. After restart the
ledger supplies settled evidence. The receiver records its choice and producer in its selection request.
A live matching reservation survives a restart. The receiver can wait for
the original owner to recover it or request an independent Warden admission.
Only the reviewed whole Go suite offers this option in this project.

The whole Go suite preserves the original report when a measured coverage
floor fails or the independent budget record is missing. A failed floor
cannot earn a passing assertion. A missing record remains due. Incomplete
common evidence prevents this separation.
