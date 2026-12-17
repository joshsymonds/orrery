# Run compatible work once and judge each claim separately

Design note for `orrery-0668c87/verification-consolidation` · 16 December 2026
<br>Companion to proposed agreement v1, Plan 1. Code inspected at `b1326319f`. No approval, activation, or change to the agreement.

**An author asks for a check. Orrery owns the work and evidence. Warden decides whether, where and when to run it. A worker executes a granted attempt and returns observations. Each recipient judges whether those observations answer its question.**

A writer should be able to ask for the project's usual check, get output and continue. They should never have to calculate a reuse key, name a destination or know that another task is observing the same process.

## What changes for a project

Start with the commands people already use. For this repository those include `just check`, `just check-changed` and focused test commands. The project owns how they run. The planner picks what needs demonstrating and why, subject to the agreement and review floors.

* Discover candidate checks from the pinned project configuration, build recipes and CI definitions as data. Show the model a short list of names, intent, coverage and cost, with detail available on demand. Discovery does not authorize execution or imply that a recipe is pure. Never run project code in the controller to discover a command.
* Existing named gates keep working. A project with only an opaque command can run it independently and get ordinary status and logs. To support sharing, a reviewed project adapter must identify the inputs it reads and the reports it can produce. Propose this mapping once and review it with the project. No second hand-maintained list for every task. Keep overrides and policy pinned to the reviewed base.
* For Orrery itself, test the two selection paths against the same fixture inventory. At the design baseline the project-file scan in [check-changed.sh](../../scripts/check-changed.sh) named `TestProjectRelease_RepoStepsAllNameKinds`. The [proof catalog](../../.orrery/proofs.toml) and [actual test](../../internal/enginehost/releasesteps_test.go) use `TestOrreryReleaseStepsProjectFileAccepted`. Make a project-owned selector feed both paths after a parity test demonstrates coverage, including hidden readers. Keep an independent expected inventory to catch common omissions. Preserve pinned old reporters. Do not assume the whole gate covers every changed-only check.
* A human can still use local tools. An Orrery writer uses the existing command path for focused builds and tests. The daemon owns scheduled gates and proof. Keep the current instruction to return a commit and let the daemon run its gate. Add a way to request the same declared check early through the existing CLI or step service only once both callers reach the same resolver. No mandatory new MCP verb or manual sharing flag. A worker has no authority to self-approve or issue proof credit.

## The reason to start in the engine

In a read-only sample of Orrery project process records from 16 December 05:08 UTC to 17 December 05:08 UTC, captures accounted for 97.38 recorded CPU-hours, node checks 32.24 and commands 1.63. Of 113 implementer submissions in the separate command history, none literally contained `just check`. Four of 110 stamped submissions repeated caller, directory, argv and source stamp. Missing meters and differences between submission and execution counts matter. These figures do not estimate savings.

[Replay data](verification-replay.csv) covers one task at one revision in that window. It is a separate case from the agreement's eight-launch incident. Join physical process workspace suffix to attempt ID, then look up the generation, member, selection and manifest in the proof ledger. Times are relative to the first process start. Retain missing CPU as unknown. No raw output, host paths, or credentials are needed.

| Observed | Interpretation |
| --- | --- |
| Six first-generation starts in 35 seconds, one task, version, try, slot and phase. Six byte-identical recorded manifest payloads. | Five questions can use the race run. Lint is separate work even when invoked by the same reporter. Equal manifests alone cannot establish eligibility. |
| The five race-related starts consumed 14,091.054 recorded CPU seconds together. Lint has no CPU reading. | The [Go reporter](../../scripts/proofproject/gobatch.go) can start the race prerequisite for budget, sockets, coverage profile or floor when asked separately. Count subprocesses too. |
| Twelve process rows, all exit zero, 32,444.230 known CPU seconds. Thirteen reservations including a budget generation 4 with no matching process row. | An exit code cannot prove coverage, nor can a reservation prove execution. A missing row stays unexplained until reconciled. |
| Each of the six choices carried doubts, including cost and unrelated coverage. A second case had six identical manifests and no doubts, with one six-member reservation. | [StageInventory.authority](../../internal/enginehost/proofstage.go) at the design baseline turned any choice uncertainty or coverage gap into independence. The second case shows grouping is possible. Neither case proves which checks can be skipped. |

The sample spans changes to selection and grouping. Replay on the pinned historical, released and proposed trees before claiming an improvement. Never recast a historical unresolved case as safe to share.

## One path, three identities

```text
writer request    task gate    baseline    integration    release verification
      └──────────────┴────────────┴────────────┴────────────────┘
                   Orrery resolves a receiver and its inputs
                           │
           ┌───────────────┼─────────────────────┐
     applicable prior   compatible live      new execution
           │               │                     │
           │               │              reserve durably
           │               │                     ↓
           │               │             Warden or pinned
           │               │             legacy authority
           │               │                     ↓
           │               └───────► granted attempt on worker
           │                                     ↓
           └──────────────────► retained observations
                                      ↓
                      independent review per receiver
```

The diagram shows the shared verification path. A live subscriber waits on the existing attempt. Only the elected producer submits work. Ordinary commands and side effects use scheduling and accounting, with private execution and no result substitution. A cron tick delivering a session prompt is an origin, not an execution. Each actual check it requests follows the same rules.

| Record | What travels with it | Owner |
| --- | --- | --- |
| Evidence request | Version, authenticated caller, agreement and Plan, Change, task version, try, slot, phase, claim, expected tests and artifacts, deadline, access, fresh or independent requirement | Orrery, one per receiver |
| Physical work | Reviewed recipe and immutable witness set, requested and measured manifests, isolation domain, effects, required outputs, resource and placement constraints | Existing proof coordinator and durable reservation |
| Attempt | Work ID, generation, authority and request ID, grant, worker incarnation, holder, observed inputs, timing, report and artifact digests, exit and cleanup state | Daemon records, worker supplies measurements |

A verdict refers to one receiver and cited observations. It may differ across receivers. A successful process can yield a failed coverage verdict and a passing race verdict. Charge the physical attempt once.

## Decisions before admission

1. **Resolve.** Use [ResolvedInputs](../../internal/proof/runs.go) and the existing stage inventory. Preserve agreement base, execution base, comparison base, parent, candidate and overlays as distinct facts. Include the source tree, read set, generated and ignored inputs, runner and reporter versions, exact argv, normalized working directory, dependencies, toolchain, relevant environment, platform, policy, output obligations and effects. Preserve path sensitivity unless relocation is demonstrated. Verify snapshots at use. Identity comes from trusted measurement. Missing material inputs prevent sharing.
2. **Separate the questions.** Give the proof model the owner's priorities and a compact index of authorized candidate observations, running work, costs, failures and gaps. Ask whether evidence is sufficient, whether one proposed measurement can serve these specific rows, and whether a separate sample is required. Keep nonblocking context in reasons. Preserve substantive doubts, independence and coverage gaps per receiver. A history of timeouts can inform Warden without requiring six independent measurements. Unresolved applicability never earns credit. If compatibility is uncertain, isolate the work. Old ambiguous decisions stay conservative. Never classify uncertainty by matching text.
3. **Reuse completed work.** Populate production receiver priors through [ProofStageDriver.RunBinding](../../internal/enginehost/proofstage.go), called by [the daemon](../../cmd/orreryd/proofstages.go). Search an authorized index over the existing ledger and retained artifacts, including completed generations. Revalidate access, pin, source and report completeness, exact member coverage, supersession and current floors before applying [reuseAllowed and priorReview](../../internal/enginehost/proofstage.go). A model may explain why unrelated movement is irrelevant, subject to verified inputs and the current obligation. A digest is a lookup hint. Use the existing application service's Apply and Check before consumption, including on restart. Keep historical lookup within the same authorized repository, Design and Contract. A missing blob, stale comparison base, vanished test or unresolved material input cannot clear the claim. Keep failures visible. Require a reasoned current verdict even on a hit.
4. **Join or reserve.** Extend [ReserveOrJoin](../../internal/store/proofrun_ownership.go) transactionally. Keep the stage-specific identity and authorization of each receiver. Add a separate physical lookup within an authorized isolation domain, using verified inputs and a sealed work specification. Today [the key](../../internal/store/proofrun.go) includes stage and exact members. Simply deleting stage would erase a protection. Recheck candidate generations, access, requested outputs, placement and time constraints inside the reservation protocol. Persist producer election and a recoverable admission intent before dispatch. Reconcile an uncertain submission by its stable ID.
5. **Seal once.** For a reviewed recipe that inherently produces several outputs, declare that capability and seal the necessary compatible work before submission. A late request may subscribe to already covered results. It cannot expand scope, output visibility, time or cost. A coverage request that would add instrumentation to a race-only launch needs a separate execution. Never hold up unrelated work waiting for a hypothetical partner. Test across selection flushes, restored decisions, competing callers and authorized Changes.

## Execution and recovery

* Submit one request with linked demand, original ages, estimates and permitted routes. Warden judges admission, hold, stop, reoffer and placement on ruled routes. Deferred callers sleep on the durable request and wake on its transition. Reconnect reads the recorded state before waiting. Denial wakes every affected receiver and launches nothing. Preserve old broker grants on their configured path. Do not convert an unavailable Warden into a fallback grant.
* Keep command, capture and gate adapters. Correlate each by kind, durable ID, generation, grant, host and holder. Keep the authoritative placement in [ProofPhysical](../../internal/enginehost/proofphysical.go). Give each subscriber its own cursor, deadline and authorized output view. If complete replay or private output separation cannot be guaranteed, do not attach that subscriber. Interrupting a subscriber detaches only that subscriber. Reassess the last detach under the existing stop authority, reconcile lost acknowledgements and release resources. No abandoned grant or global stop by a reader.
* Persist immutable member reports and authorized output references before cleanup. Verify hashes, producer identity and retention at read. Retain artifacts that existing receivers still need. Refuse output outside the allowed set. A raw command exit remains its actual exit. A declared evidence request reports its own verdict, including reused provenance. Never fabricate a new stdout stream, execution timestamp or proof credit.
* On restart, look up the existing reservation, grant, holder and stored report before issuing new work. If completion is ambiguous, block replay of effects. An obsolete generation cannot commit a result. A retry requires a new authorized generation, preserving earlier evidence and charging each attempt. See [ownership and recovery](../proof-runs.md).
* When an exit-zero wrapper has missing members, [recoveryHistory](../../internal/enginehost/proofrun_recovery.go) should include exit, timeout, observed integrity, retained members, missing reports and diagnostic references, with unknowns explicit. Ask the recovery judge whether to retrieve, re-evaluate, resume or replace only unresolved work. Offer only implemented actions. Prefer re-reading a retained coverage profile over repeating the race process when admissible. Re-run prerequisites when a missing observation requires them. Record why. Neither an automatic retry budget nor an automatic green result follows from exit zero.

### Later remote execution

Keep the first delivery local to existing authorized routes. A future registered worker should need only the sealed work, grant and verified materials. It must not need the receiver's conversation, model credentials or proof authority.

1. Resolve a portable work specification from an immutable checkout, declared edits and comparison inputs, locked environment closure, target platform, permitted output schema and resource estimate. Inventory source and closure blobs by digest. Give Warden transfer costs and available verified material so it can judge locality.
2. After admission, bind a scoped transfer and execution lease to the worker incarnation and attempt. Transfer only missing, permitted objects. Verify against independently trusted inputs at destination, including toolchain, source, service identity and policy. A content digest grants no read access. No credentials, private game material, new trust, controller execution or ambient host dependencies.
3. Run in an isolated workspace with the granted resource limits. Record actual resource counters per physical attempt. Stream authorized logs and return only approved reports with hashes, provenance and cleanup receipts. Keep grants accounted for through reconciliation. Exercise reconnect, late replies, corrupt transfers and uncertainty after launch using synthetic peers first.
4. Add one portable, disposable fixed-worker check in a separate reviewed change. Compare its output with the local route, demonstrate reduced transfer on the next authorized attempt, and withdraw that route without disrupting existing work. No provisioning or live interruption is authorized here.

## Delivery against Plan 1

Use the existing Design and its four Changes. Keep all five proposed evidence items, including the original redacted incident and independent oracle. This note supplies implementation guidance and a second replay, without substituting either for agreement evidence.

| Change and proof | First failing test or observation | Shippable result |
| --- | --- | --- |
| `verification-trace` · R1 · `TestVerificationTrace` | From the ordinary read surface explain each split and replacement, even after reopening the store. Compare to raw holder records. Require known exit and timeout in recovery context when recorded. | Authorized, paged trace through existing proof and progress reads. No scheduling change. |
| `verification-selection` · R2 · `TestVerificationSelection` | Give production inventory two eligible priors without injecting them into a test member. Expect a cited prior, new receiver review and zero launches. Vary one relevant input, hidden reader or fresh requirement and refuse stale credit. | Measured inputs and scoped doubt reach the judge. A cost caveat remains visible without masquerading as a demand for independence. |
| `verification-ownership` · R3 · `TestVerificationSharing` | Race two callers across separate Drive calls in a reopened real store with a counted executor. Require one producer, one admission and separate judgments. Test late requests, denial, cancellation and loss. | Compatible work shares across eligible callers. Force a separate sample for independent evidence. |
| `verification-entry` · R4–R5 · `TestVerificationSubmission` and `TestVerificationCombined` | Submit a declared check through CLI, gate and evidence on the same authorized snapshot. Expect one execution, then zero new starts on completed reuse. Repeat an ordinary command twice and expect two. | Real daemon and reporter with synthetic authority edges. Preserve baseline, task, integration, conflict, release verification, capture, reproduction and legacy behavior. |

Build R1's common record and query interface first. Develop selection and ownership in parallel against it. Join them at entry points. Roll each out through its normal release checks. Keep existing pins and independent execution available. If sharing misbehaves, stop new attachments through reviewed rollback, reconcile existing grants, retain evidence and fix forward for incompatible store migrations. Do not revive the discarded command-cache branch.

**First practical test.** Start in the production stage builder and reporter with a small synthetic project. Count admission calls, holder starts and actual expensive subprocesses separately. Give the same five race-related witnesses one compatible whole-suite manifest and give three selected witnesses a different compatible race-only manifest. Include an unrelated cost caveat. Expect two actual race starts and eight attributable outcomes. Test an independent sample, unresolved inputs and changed bases as negative controls. Keep lint visible separately. The agreement's historical unresolved case must remain split. Test permissive and refusing outcomes using synthetic judgments, then measure normal decisions independently.

**Release evidence.** Compare the pinned baseline, current release and candidate on identical inputs. Include the complete union of due obligations and all independent controls. For each receiver show the source attempt, decision, evidence references and verdict. For each physical attempt show admissions, grants, holder starts, subprocess starts, queue and execution intervals, CPU, peak bytes, missing metrics and reason for repetition. Report elapsed union separately from cumulative CPU and consumer wait. Reconcile with independent counters. A reduction in wrapper launches alone is insufficient. Never treat absence of a failing test, an empty match, a skip or a missing artifact as success.

## Handoff to the Orrery Director

Read `plan_get` for `orrery-0668c87/verification-consolidation`, then the current agreement and decisions. At this writing Plan 1 is proposed, with no accepted version. Reconcile changes since this note before proposing work. The agreement's exact evidence governs each Change. Preserve the existing Design and the original unresolved incident. Do not use the CSV as a source of proof credit.

For R1, use the [additional fixture](verification-replay.csv) to check attribution offline. Import the twelve rows with a synthetic common stage and distinct attempt IDs. Model generation 4 of whole-budget as reserved with no process observation. Expect six initial starts, six later starts, eleven known CPU samples, an unknown lint sample, and no assertion verdicts from these rows. Check that a second subscriber changes none of those physical totals. Then trace a new controlled run through the real store. Keep raw machine data private.

For R2 and R3, extend the existing tests in `internal/enginehost/proofstage_shared_test.go` and production assembly in `cmd/orreryd/proofgroup_launch_test.go`. Include the per-row selection path, saved selections after restart and concurrent Drive calls. Cause two byte-identical recipes to differ by one required independent sample. Require a split and preserve the explanation. For R4 and R5, check a second project with no Orrery-specific build commands and use the actual CLI and daemon. Keep every release side effect outside reuse.

## External design references

* [Bazel Remote Execution API](https://github.com/bazelbuild/remote-apis/blob/main/build/bazel/remote/execution/v2/remote_execution.proto) distinguishes command and input identity, skipping cache lookup and prohibiting coalescing. It permits duplicate execution in some circumstances. Orrery must fence attempts and reconcile effects itself.
* [Bazel remote caching](https://bazel.build/remote/caching) separates action metadata from output blobs and discusses write access and mutable inputs. Reuse Orrery's ledger and access controls before adding storage infrastructure.
* [Gradle cache concepts](https://docs.gradle.org/current/userguide/build_cache_concepts.html) explains repeatability and path sensitivity. Require explicit portability before comparing different worktrees.
* [Bazel remote rules](https://bazel.build/remote/rules) and [test execution conventions](https://bazel.build/reference/test-encyclopedia) motivate explicit dependencies and isolated tests. [Nix closure copying](https://nix.dev/manual/nix/stable/command-ref/new-cli/nix3-copy) provides a transport primitive for compatible stores.
* [SLSA build provenance](https://slsa.dev/spec/v1.2/build-provenance) separates the trusted builder, inputs and outputs. Adapt that distinction for traceability without claiming SLSA compliance.
