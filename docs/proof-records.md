# Proof records v1

A proof answers a claim for a particular consumer. A command produces observations, not credit.
Two Changes can use the same observation without sharing a verdict. In particular, a failing
execution can demonstrate the expected red, and a successful batch can omit the only test that
would have demonstrated green.

This is a staged interface. Preparation pins declarations for new executions. The store
implements append, inspection and linked artifact access. These operations do not switch any
workflow, run a recipe, alter an active agreement or mount a service. An unavailable
implementation is **not** absence of a declaration, a successful read with no records, or
permission to serve bytes.

## Project declaration

The opt-in file is `.orrery/proofs.toml` in the reviewed repository. This is a separate file,
not a new section of `project.toml`. For example:

```toml
version = 1

[[recipes]]
id = "archive"
argv = ["./verify", "archive"]
directory = "."
inputs = [{ kind = "config", name = "formats", path = "formats.json", required = true }]
discovery = [{ kind = "dependencies", argv = ["./dependencies"], format = "json", required = true }]
members = [
  { id = "read", selector = "reads_old", artifacts = ["results.json"] },
  { id = "write", selector = "writes_new", artifacts = ["results.json"] }
]

[[obligations]]
id = "compatibility"
recipe = "archive"
scope = { required = true, always = true, fresh = false, after_release = false, phases = ["green"] }
witnesses = [
  { id = "legacy", member = "read", artifact = "results.json", assertion = "Opens the old fixture" },
  { id = "current", member = "write", artifact = "results.json", assertion = "Writes the new format" }
]
```

Recipe and obligation ids are local to a declaration, member ids to a recipe, witness ids to an
obligation. Required scope cannot silently disappear. `always` includes the obligation regardless
of discretionary selection, `fresh` calls for new execution, and `after_release` locates proof
after release. Discovery describes how to find inputs; only resolved identities and explicit gaps
belong in a manifest. Discovery commands are not part of reading the declaration.

The reviewed execution contract can specify `proofOverrides`, for example (digest abbreviated):

```json
{"proofOverrides":{"version":1,"declarationSha256":"…","entries":[
  {"obligation":"compatibility","fresh":true,"reason":"Exercise the final packaged archive"}
]}}
```

Inherit absent fields; an explicit false is not absence. Resolve once against a regular blob at
the approved full base on the execution host, never from a checkout or the candidate. An absent
file with no overrides leaves the Change unpinned. Refuse malformed declarations, ambiguous
references, unsafe paths, unsupported versions and overrides that mismatch the reviewed bytes
or waive required proof. Authority comes from the approved execution, not from the project file.
`proof.Pin` stores original bytes, blob id, SHA-256, base, repository, host, explicit overrides,
authority and effective values. The independent `proof_pins` row holds the JSON encoding of
that pin and its version, object and digest, keyed by Change. Insert with the prepared Change,
including a held Change. Never refresh a retained execution's pin during a replan.

### Preparation and precedence

The proposal freezes each ref before review. At Begin, after placement and checkout preparation,
read the pinned commit in the execution repository on that host. Check file inputs against that
same tree. Paths are repository-relative, not Git patterns; source and config inputs marked
required need a path. A named external input without a file is not a claim of availability.
Discovery, recipe execution, applicability and evidence credit are separate later stages.
Failure preparing any new member leaves **no** new execution or pin, including for held work.
Reopening reads the stored snapshot; adopting new declarations requires a new execution.
Existing gates and release checks are unchanged.

Start with the project declaration. Use the exact file SHA-256 (lowercase hex, including comments
and final newline in the hashed bytes). Each override must name one existing obligation once,
give a reason and set at least one field. Replace only those fields. For example, explicit
`fresh: false` permits reuse without removing `required` or changing `always`. A required
obligation cannot become optional. A replacement recipe must still supply every referenced
member and artifact. The contract read returns the explicit overrides, not a synthesized diff.

A second project, a documentation publisher, can opt in independently with no archive tooling:

```toml
version = 1
[[recipes]]
id = "links"
argv = ["./check-links", "manual"]
members = [{ id = "manual", selector = "manual" }]

[[obligations]]
id = "published-links"
recipe = "links"
scope = { required = true, fresh = true, after_release = true, phases = ["release"] }
witnesses = [{ id = "reachable", member = "manual", assertion = "Published links resolve" }]
```

## Graph identity and exchange

Use version 1 for the declaration, overrides, records and inspection protocol. These are not
agreement versions. Additive wire fields keep their numbers; preserve unknown fields. Refuse
zero and unsupported versions, unknown operations and missing payloads rather than assuming
success. Use the protobuf binary encoding for persisted records and protobuf JSON for exchange
with text clients. The same `ProofRecord` types describe internal operations and inspection;
there is no remote write RPC.

- Every record has an immutable opaque id. `scope` records the Design, original owner agreement,
  effective agreement and execution authorization, each agreement keyed by contract id, version
  and Plan revision. Also bind Change id, repository, target, base, candidate and the delivery
  snapshot. A retained Change may have an earlier authorization than the effective Plan.
- A consumer adds the canonical Requirement, task id, version and try, slot, phase, obligation,
  expectation and consumer id. Primary is a **present zero** slot. Additional slots start at one;
  absence does not identify the primary. `R1` and `T1` alone never identify a proof. The in-memory
  consumer key is not a persistent id or a permission.
- File obligations and expectations even when nothing runs. Link their records to attempts,
  manifests, observations and decisions using independently identified directed edges. For
  example, two review results can each `cite` one observation and one result can cite several.
  Use a new id with `supersedesIds` for a replacement. Preserve both versions and their reasons.
- A manifest captures the recipe, argv, working directory, tree, sources, selection bases,
  dependencies, environment, toolchain, config, external inputs, coverage and requested versus
  actual overlays. Record identities, not credentials. A resolved manifest is a new immutable
  record, not a modification of the requested one. A tree alone is not the manifest.
- A physical attempt identifies a generation, manifest, Warden request/work/attempt, run,
  capture, check, host and consumers. Its observation records exit presence, integrity,
  truncation, member results, coverage, output references and optional measured cost once.
  Absent cost fields mean unknown; a measured zero is present. Never multiply a shared cost by
  the number of judgments or infer savings from missing data.

An operation uses three records with one `requestId`, separate record ids, actor, reason,
uncertainties and state. The decision cites `requestRecordId`; the result cites `decisionId`.
Use the same operation arm in all three. A new decision does not erase the previous one.

| Operation | Request | Decision | Result |
| --- | --- | --- | --- |
| selection | obligations, input manifests, requested coverage, risks | disposition and reason per obligation | batches and dispositions, including non-applicability |
| applicability | source and receiving consumer, observation, both manifests, required coverage | differences, uncertainty and applicability to this receiver | applied observations, coverage and remaining obligations |
| execution | generation, inputs, members, consumers | action and physical attempt | attempt and observation references |
| recovery | interrupted attempt, generation, consumers and partial output | action, expected generation, instructions | previous and current attempts, retained output and detached consumers |
| review | expectations, assertion, observations and applicability | separate execution and assertion verdicts | the pair filed for this consumer, with cited members and observations |

For example, a shared `archive` attempt exits zero, reports `read` succeeded and has no `write`
report. File one mixed observation, with `write` missing. One reviewer can record execution and
assertion succeeded for the primary `legacy` witness. Another can record execution succeeded
but assertion missing for additional slot 1, `current`. Neither verdict follows mechanically
from the exit. Unknown, unavailable, skipped, contradictory, superseded and not applicable are
distinct from a positive verdict. The model judges sufficiency, discretionary scope and recovery.

## Trust, writes and reads

`AppendProofs` takes an internal atomic batch for one Change. Validate scope and actor against
actual delivery membership, history, execution, task, run and check records. Check the delivery
snapshot, attempt generation and previous Change sequence in the transaction. A write id is an
idempotency key independent of the operation request id. Return the same receipt for the same
write and digest; reject conflicting replay or a stale fence with no partial records. Validate
both ends of a cross-Change link; authorization to see one end is not permission for the other.

`proof_writes` allocates a global high-water sequence with a per-Change predecessor. Each
`proof_records` row holds a binary envelope and lookup keys for its effective claim. Links and
run outputs are secondary indexes of records in that same transaction. Check foreign references
in the writer, not just through SQLite's connection-dependent FK enforcement. No migration
assigns new provenance to historical runs. The task's legacy proof position and run list and
Delivery's existing evidence links remain independent.

`orrery.v1.Proofs.Get` is read-only. Example protobuf JSON requests:

```json
{"version":1,"contract":{"contract":"archive","version":"3","plan":"4"},"requirement":"R1","pageSize":10}
```

```json
{"version":1,"change":"archive/web","snapshot":"s1","links":{"recordId":"obs","reverse":true}}
```

```json
{"version":1,"change":"archive/web","snapshot":"s1","artifact":{"observationId":"obs","output":{"run":"run1","kind":"artifact","name":"results.json"}}}
```

Supply exactly one root: Design, contract or Change. Resolve omitted contract revisions to the
current authorized pair. No selector means a compact index. Follow `recordId` or `linkId` for
one exact record or edge, `links` for neighbors. Retain the root, filters, selector and returned
opaque snapshot when following `continuation`. Bind the cursor to the actual principal, query
and snapshot; never reinterpret an invalid cursor as a new first page. A historical snapshot
pins what was recorded, not who can read it today. Reauthorize each page and detail.

Inject the authenticated principal and authorizer separately from the request. Neither record
ids, output metadata, a snapshot, nor identity headers confer authority. Resolve output kind
(`log`, `stderr` or `artifact`), run and name against the stored observation, verify integrity,
and guard alternate run-based reads too. Return bytes only for an authorized explicit byte
request; absent bytes are distinct from a present empty artifact. Report invalid, unsupported,
forbidden, not found, stale, conflict, unavailable and integrity failures without disclosing
protected data. Missing provenance stays unknown, not inferred from the current Plan.

### Store contract and traversal

For an internal `proof.Append`, supply the authenticated working conversation or live step id
as `Actor` and on its records, not a role name. A step acts on its own Change; the working
conversation or a current Plan orchestrator can act across members. The original key is the
first Begin decision, the effective key is the current version and Plan, and the authorized
key is the execution's retained pair. Copy the delivery snapshot exactly (empty while not
yet issued). Use the reviewed base and the actual candidate, not a branch name. File records
against the pinned effective declaration; the declaration record uses the pin's JSON encoding
for effective values and overrides. A consumer names the local obligation and witness ids;
an expectation record has its own id. Use a present slot, current applied task version and
build attempt. For a Requirement without a task use primary, no task id and zero version/try.

Start `Previous` at zero and use the returned sequence for the next append **on that Change**.
Keep the write id and ordered submission unchanged for replay. References can point forward
within the batch; supersession names earlier committed records. Use the attempt record id as
`attemptId`, generation 1 for a new execution, and the predecessor's generation plus one for
a replacement. A run must be the recorded proof for that slot and phase. An observation
belongs to exactly one attempt; list output keys with their recorded digest, byte count and
integrity. For sharing, file an applicability request with both manifest ids, source consumer
and observation, then its decision and applied result in the receiving Change. Cite that
result in the receiving review. A `cite` link alone never transfers credit.

For example, starting at the contract index above:

1. Save `snapshot` from `ReadProofs(ctx, access, request)`. Follow `continuation` with the
   unchanged query. Summaries are ordered by write sequence then id, with prior run identities
   first. A Requirement filter selects records indexed to that consumer, not the entire batch.
2. Read the result by `recordId`, then the decision and request by their referenced ids. Drop
   the Requirement filter to look up a shared observation, its attempt and its manifest. Keep
   the contract root and snapshot. Use `links` with `reverse: true` on the observation to see
   each citing edge; read the other consumer's verdicts separately. Both ends require access.
3. Request bytes only with `artifact`, copying run, kind and name from the observation. The
   store checks the evidence row and hashes the actual state-directory blob. The run endpoint
   must call `AuthorizeProofArtifact` before serving bytes, including when no output has yet
   been filed for a linked attempt. Unlinked evidence stays on its existing path.

A receipt snapshot selects the committed prefix even after reopening. Read tokens are signed
for the caller and root for the lifetime of the open store; a continuation additionally binds
all filters, selector, page size and snapshot. Start a new read after reopening, using the
receipt or an explicit contract version and Plan for history. A `legacy_run` summary is a
read-only projection of the original run and any filing-time delivery link. Runs without such
a link appear only under their Change. The summary is not an observation or another charge;
it assigns no task slot, measurement, independent judgment or missing agreement provenance.

## Scoped judgment context

Use the same v1 reader and authenticated Access. For example, the tool arguments
`{"change":"web","requirement":"R1","context":"claims","focus":"k"}` select
`context: {section: "claims", focus: "k"}` on Proofs.Get. The equivalent plan trace flags
are `--context claims --focus k`. Omit focus for a section page. Start with section
`index` for compact role context. Use an entry key as focus in that section. Follow related record IDs with recordId within the same root and snapshot. For a manifest shared by multiple Requirements omit the Requirement filter on that detail read. Keep the entire selector when continuing a page.
Context excludes record, link, neighborhood and artifact selectors. An omitted selector
still reads the ordinary proof index.

A context page and each entry report availability and a reason. Success here means the
fact was available. Unknown, unavailable, missing, partial and unspecified facts cannot
establish coverage. A reader must reauthorize every referenced scope and keep output
bytes behind the existing artifact selector. Keys and model claims confer no authority.
An unsupported section or absent implementation must fail explicitly. The store projects recorded attempts. The service resolves Git comparisons on the execution host. Even a successful v1 reply without the requested context page is
unavailable, since an older server may ignore the selector.

Each entry binds its fact to the resolved consumer and scope. Read exact claim text
with its source and agreement in `claims`. In `comparisons`, distinguish the original
base from the stored base and identify the candidate, resolution and tree on each side
of the review. An omitted diff is unknown, while a present empty diff is measured.
Use `dependencies` for input identities and provenance, `gates` for versioned definitions
and obligations, and `coverage` for basis, members and gaps. Use `observations` and
`applicability` for exact records, `invalidation` for changed inputs and reasons, and
`history` for failures and costs keyed to the observation, manifest and gate version.
A history read checks the recorded run and measurement even after a task changes versions
or advances its execution base. Each physical attempt contributes cost once. A missing or
inconsistent measurement leaves that cost unknown. Reading history grants no proof credit.
Selection and delivery still require the current receiver and its authorized inputs.

On restart a restored writer waits for the daemon to install its proof service before
checking the gate. If recovery is already delivering the same stage and attempt for that
actor, the writer waits for that result before inspecting progress. Cancelling the wait
leaves the original delivery running.
An absent measurement stays unknown even when another dimension has a measured zero.

## Internal judgments

A ContextBuilder receives the reader, current access, role and pinned query. Give the
role the owner's dated priorities and a compact index. Fetch exact claims and evidence
before deciding. Selector and WitnessReviewer are independent calls. A controlled
implementation may supply structured returns using the same inputs as a model.
RecordedObservation joins the immutable observation, attempt, manifest and any receiving
applicability result. Keep requested overlays separate from actual operations, modes
and content digests. Never infer application from a request.

Selection returns reasoned dispositions by obligation, proposed execution batches and
any recovery requests. Review identifies each assertion by expectation record and full
receiver, including present primary slot zero or a distinct positive additional slot.
Preservation and already-satisfied cases still cite observations. Return separate
execution and assertion verdicts with their own reasons, uncertainties and evidence
for every receiver. Neither an exit status nor another receiver's verdict settles a claim.

Treat returns as proposals. The trusted caller verifies identities and authority, binds
the actor, and uses Appender with the existing request, decision and result records.
Recovery starts a separate request with the affected consumers, attempt, generation
and observations. An unavailable judge returns ErrUnavailable and no proposal. Missing
or invalid answers grant no credit. These interfaces activate no workflow or remote write.

## Staged selection replay

The verification selector can be exercised independently on recorded attempts.
The normal scheduler still uses its pinned workflow. Test items due after release
stay out of batch reproduction, including fallback and judging. The existing
release check remains responsible for them.

Read the original and stored base comparisons separately. Follow each gate to its
declaration, manifest inputs and exact coverage. Compare applicable members and
gaps across the selected set, including unique controls and required reports.
Count a physical attempt once across all consumers. Failed attempts and retries
each cost work. An omitted measurement gives no basis to claim savings.

A selection request names the available manifests and obligations. Its decision
and result preserve reasons, outstanding work and execution groups. A reasoned
skip creates no check or verdict. A missing choice keeps due work pending.
Recovery uses another request and a fresh write fence. No selection grants proof.

Run the isolated replay on demand with the following command.

```sh
scripts/in-devenv -c 'go test -tags sqlite_preupdate_hook,libsqlite3,proofreplay -count=1 -v -run "^TestProofJudgment$" ./internal/integration'
```

## Staged witness review

The pinned task, amendment and integration workflows still use their original reproduction
ordering and rulings. In particular a legacy note about a passing reproduction can accompany
a green run. A note grants no credit on the staged path. Nothing here starts a run, changes
a Plan or selects work.

For the staged adapters, supply a `proof.WitnessBatch` with the complete authorized set of
primary and additional receivers, including applied task versions and tries. Use the current
store fence, actor and scope. Call `ReviewTask`, `ReviewAmendment` or `ReviewIntegration`.
The caller loads the active expectation, attempt, manifest, observation and any applicability
result at that fence, plus the prior review result when replacing one. A new observation or
an existing candidate run alone settles nothing.

For a task, supply the solution scope in `Write.Scope` and the red consumer in each
`Receiver`. Keep the reviewed Change base in both scopes even when the task started later.
Only the scope candidate changes, from the inventory's pre-fix commit for red to its
solution commit for green. Red checks the inspected overlay tree and manifest. Green
checks its own manifest against the solution tree and repeats the same assertion.

The authorized evidence conclusion determines required output literals. A
generated assertion can describe invocation flags such as `-count=1` without
adding a required observation. Preserve every declared output literal and the
exact named test results. A bare baseline records the starting condition.
The isolated witness must independently demonstrate the claimed difference.

The adapter validates the proposed records before filing them. Equal scopes share one
append. Distinct scopes use the write ID suffixed with `/red` and `/green`, with record
IDs numbered across the review. All red slots commit first. Green uses the committed
red receipt sequence as its predecessor. The assessment returns the last receipt.
If green fails, the call returns an error without credit. Read the committed red history
through `ReadProofs`. An identical retry with the original fence and IDs reuses the red
receipt. If another write advanced the fence or authority changed, reload current evidence
and prior results and submit a fresh review with a new write ID at the current fence.

1. Use `compose.Overlay` on the execution host with the exact pre-fix and candidate commits.
   Inspect that commit with `compose.InspectOverlay`. It reads the literal paths and all
   actual changes, including unexpected ones. The inventory holds all three tree identities,
   modes, Git objects, blob digests and the overlay diff. Use `proof.RecordOverlay` before
   digesting and filing the physical manifest. A request can be absent, unchanged or deleted.
   None of those operations injects a test. The reviewer inspects the diff for solution code
   and weakened assertions.
2. For each phase, attach authenticated report bytes and their output reference. The collector
   sets Current and Complete from attempt provenance and terminal status. A timeout with partial
   output is incomplete. Put the exact named target (for example `retries=1`) in the expectation
   assertion and the observed token in the corresponding member's reason and linked report.
   Match the witness, member, artifact, run, size and digest. The judge evaluates relevance,
   including whether the named failure actually demonstrates the defect. Skips, missing members,
   untrusted reports and unrelated failures cannot stand in for that demonstration.
3. A defect requires a failed baseline execution and a successful assertion about the failure.
   In a task command review the authenticated inner command determines which execution
   result the verifier can confirm. A collector can succeed while the command exits 1.
   The verifier can still report missing or conflicting evidence. It independently judges
   whether the required tests demonstrate the claimed defect. A conflicting positive
   assertion, unresolved uncertainty or recovery request leaves a recorded gap.
   The candidate must pass the matching test with the target value. Direct evidence compares
   successful measurements on the unmodified base and the candidate. An explicit absence check
   proves only absence. An already satisfied claim needs passing observations. A preservation
   control also names the baseline expectation record of its independently proven delta via
   `DeltaExpectationID`.
4. Only a committed assessment with `BaselineReady` permits solution green. Even a previously
   recorded candidate is judged only after every baseline qualifies. `Green` requires every
   matching candidate judgment. Each phase files its own request, decision and result with
   the actor, reasons, observation, expectation and member citations. A contradictory result
   stays blocking until the reviewer explicitly explains its resolution. A replacement
   supersedes the old result without erasing it. Recovery requests identify the affected
   consumer and attempt generation. They can call for more observation or repair under existing
   authority. Planned proof changes remain with the Director or Orchestrator and older work
   keeps its amendment authority.

## Candidate stages and adoption

The reviewed tree can describe lifecycle bindings in `.orrery/proof-stages.toml`.
Its version is independent of declaration v1. A binding selects declaration phases
for a lifecycle stage and optionally a named project gate. Scope keeps required,
always, fresh and after-release timing independent. For example, this binding is
due only after publication.

```toml
version = 1

[[bindings]]
gate = "published-check"
stage = "release"
[bindings.scope]
phases = ["published"]
required = true
after_release = true
```

Bindings do not replace configured checks, weaken declaration obligations or supply
commands. Trusted preparation must pin both reviewed identities. Discovery reports
unknown inputs and uncovered risks to the model for judgment. Only the host
materializes recipes from reviewed inputs.

Freeze the actual actor and authority, original, effective and authorized Contract
and Plan revisions, Change, delivery snapshot and ordered delivery vector, task
version, try and present slot or node attempt and round, generation, agreement and
execution bases, target ref, candidate, resolution and input digests. Stage and gate
further distinguish progress. A key identifies a receiver. It grants no authority.

Only a private lifecycle transaction may register a provisional composition, after
checking the live owner, revisions, pin and generation. Recheck these and the exact
live activation on each use. On replacement, abandonment or adoption retire the
registration in the same transaction as the lifecycle transition. Adoption uses
ordinary candidate authority going forward. Public v1 writes still check the current
candidate or open task. Registration never changes the epic candidate.

Migration 250 starts empty. Requested and outstanding work remains due. Inapplicability
needs a recorded decision and explanation. Superseded history cannot discharge a new
receiver. Settlement links a request, application and v1 review with independent
execution and assertion verdicts, which may be negative. Reuse requires explicit
revalidation for the receiving key with a link to its decision. Neither a matching
digest nor a prior settlement confers credit. Any unresolved uncertainty on
execution or assertion blocks task credit even if both outcomes say success.
The writer receives the doubt with the gate diagnosis.

Within one append, references to the same applicability request share its
checked inputs. Each decision, result and link must still validate its own
bindings. A distinct request, later transaction or resumed delivery checks
the applicable authority and evidence again.

A provisional writer checks the capture authorized for its current task,
version, generation and evidence slot. Its observation names the task and
writer. An intermediate composition names the current batch contributions,
the task under conflict resolution and the earlier contributions reachable
from the tree after their last reopening. It checks the corresponding task
witnesses and the requirement captures owned by those tasks. A contribution
alone cannot discharge its requirement.

On a sync before any task has joined the branch, discovery still measures
the approved claim selectors. The original manifest stays intact. For this
sync alone, the frozen task inventory and a complete measurement can support
a reviewer's explicit, explained decision that the claim is not yet applicable.
Missing data, uncertainty, mandatory fresh execution and independent controls
cannot use this path. Other project checks remain due. Release and fulfillment
keep their full claim inventories even when a release revision is provisional.

Physical completion and receiver progress are independent. A retained member
can finish the run while its application still lists an outstanding obligation.
After physical completion the controller records that disposition with the
application ID. For an unresolved task baseline the build parks the affected
task and wakes its planner atomically, without spending a writer try. Replay
resumes an interrupted handoff and preserves an existing park. The planner
can use `retry_task` to request a fresh measurement. A new approach
that changes evidence runs the revised evidence at the task base.

For a task baseline the agreement base anchors policy and comparison. The
execution base identifies the tree under test. Applicability asks if the
measurement faithfully describes that starting condition. Review separately
judges execution and the assertion. A missing package or an unmatched test
cannot establish a discriminating witness or candidate success. When resuming
an outstanding application made before the judge received this distinction,
the controller rechecks authority and inputs, then asks the revised question
under a distinct digest. A reassesses link preserves the earlier result.
A replay uses the same receipt. Settlement advances the receiver revision
and leaves other receivers of a shared report alone.

New executions opt in only when both files are regular blobs at the reviewed
base on the placed host. The controller checks the effective declaration after
contract overrides, phase coverage and the installed service's support for each
binding. Invalid policy or missing services stop preparation of the entire Plan,
including held Changes. The default service is unavailable. Omitting the stage
file preserves the declaration-only workflow. Install the lifecycle service before
adopting a policy. Existing executions, including held ones retained on a recut,
keep their original authorization and immutable pin across restart. No checkout
read or migration enables stages retroactively.

### Recovery

The lifecycle owner supplies verified resolution and input digests to
`PrepareStage`. For a task use its current generation, applied version, try and
present slot (zero for primary). For workflow work use the running node path,
attempt, round and mark. A provisional revision must already belong to that
node. For the delivered combination use node `delivery`, the effective Plan
revision as generation, the delivery snapshot and every released revision in
Plan order, including peeled tags. Keep the agreement base distinct from the
current execution base.

For a release, recover the candidate recorded for the running node, including
its branch tip, origin commit, target ref and selection generation. Follow passed
steps in order to the head the next step will publish. An installed head uses
ordinary authority. A distinct merge or integrator edit uses provisional authority
only for this receiver. A resumed attempt may inherit the selected head, but must
obtain its own authority. Re-preparing after origin moves or advancing to another
step changes the receiver even when the commit stays the same. A queued launch
rechecks the live selection and verdicts before using the push lease.

Retry preparation with the same frozen inputs. Submit lifecycle records through
`AppendStageProofs` with the original write ID on retry. The store rechecks
ownership before returning a receipt. Inspect the latest progress with
`InspectDelivery`, then resume outstanding work at its next revision. After a
replacement or changed inputs, invalidate the old activation with a reason and
prepare the new receiver. A stale key cannot publish a completion. Retain prior
records for inspection and record a new applicability decision before reusing
evidence. A configured release check still runs independently of these bindings.

## Inspecting a delivered combination

1. Read `plan_get` by contract. Compare the owner baseline, effective agreement,
   intervening decisions and each Change's execution authorization. Check the
   repository, target and actual delivered revision for every Plan member.
   A release tag can point beyond the tested candidate.
2. As the working Director, call `proof_get` with the contract or Design,
   `context: "delivery"` and optionally a canonical requirement. This joint
   read checks access to every member. Each claim's source is the delivery
   snapshot. The page snapshot is a separate token for proof inspection.
   Keep it with the same root and selector for continuation. Refresh stale pages.
3. Follow observation and manifest IDs in related keys with `recordId`.
   Omit the requirement filter for shared records. Inspect members, coverage,
   execution and assertion rulings, failed after-release checks and the reasons
   for regression exclusions. Follow the selection record to its obligations.
   Check uncovered risks, including build inputs such as nix/ changes. Seek
   appropriate evidence for gaps. A selection or superseded run gives no credit.
4. Cite applicable evidence for the owner and every contributor to each
   positive claim. Check each Change’s retained execution policy. A declaration
   alone or a policy without a fulfillment binding leaves its released runs
   eligible. A bound receiver needs a reviewed fulfillment observation for each
   due gate. Local results cannot substitute for that review. Exclusions
   explain regression scope and do not prove a claim.
   For a shared claim with activated participants, inspect an interaction
   covering the released combination. Check the combination across separate
   owners too. The candidate identifies the local revision. Check every other
   Change's ID, actual revision, successful resolution and provenance in the
   manifest sources. Review failures and unresolved gaps before judging.
5. Refresh `plan_get` and submit `plan_decide` with action `judge`, version,
   Plan, delivery snapshot, overall reason and one explained verdict per
   canonical claim. Cite applicable IDs in `runs`. Use `fails` for a demonstrated
   break and `undetermined` for insufficient evidence. Both leave work open.
   The write rechecks the working conversation and the complete snapshot.
   After correction, judge the new snapshot. Read a prior decision by passing
   its snapshot to `plan_get` for the frozen claims and evidence.

## Collecting and recovering fulfillment proof

When the last Change ships, the daemon reconciles pending deliveries on the
committed flow wake and again at boot. Only a reviewed execution with a pinned
`fulfillment` binding starts collection. Reading a Plan or proof page never
starts a recipe. The working Director is the actor for each owner and
contributor receiver. Slot zero identifies a non-task claim. The daemon uses
the pinned project recipes, normal grants and Warden, then records applicability
and separate execution and assertion verdicts. The ordered release vector
identifies the work. Only measured manifest sources can establish an interaction.

The first registration compares the full snapshot. During collection the
evidence digest advances as selections, reports and reviews arrive. A live
receiver can finish across those writes while its combination, authority and
inputs still match. A duplicate wake does not schedule another copy. At boot
the coordinator resumes the registered attempts and checks the inputs of
retained reviews and exclusions. A report awaiting review cannot support a
positive verdict.

For a collection gap, follow the Director's delivery event to the claim and
its run, then inspect the manifest and both verdicts as above. Resolve missing
inputs or placement before resuming work. If a correction changes a delivered
revision or the authorized Plan, collect against the new combination and
inspect the new run IDs. Earlier failures remain inspectable. Use the latest
full snapshot for judgment, including when reporting a failure or uncertainty.
