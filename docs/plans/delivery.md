# Progressive delivery from Design to fulfillment

18 December 2026 · Implementation plan · [Direction](../direction.md) · [Decisions](../decisions/README.md) · [Current behavior](../designs.md)

This plan follows the [canonical path](../direction.md) and [owner decision](../decisions/0009-delivery.md). It brings together the [audit](../research/2026-12-17/delivery-path-audit.md) and the [independent reviews](../research/2026-12-17/README.md). On 17 December 2026 the owner agreed to establish the baseline, prune the pipeline, build Journeys against the paths we keep, then evaluate improvements. This sequence leaves the accepted Journeys agreement and existing gates intact.

The [delivery rebuild tracker](delivery-rebuild.md) follows the provider trial. Use it for new work and evidence under [decision 0013](../decisions/0013-demonstrated-behavior.md). The earlier phases below preserve the implementation history.

## Recovery during delivery · 21 December 2026

[Decision 0012](../decisions/0012-delivery-recovery.md) applies to the existing controller. Exercise selective split dependencies and unstarted task revisions, show progress at recovery, and let the Planner request a Director review. Test actual ordering through publication, plus restart, necessary waits, a long repair and an independent Plan revision. Compare the control path with [five recorded decisions](../research/2026-12-21/detour/README.md). Keep the trial data and current holds intact. No automatic time threshold or new agent.

> We should prune items we simply don't intend to keep before designing a testing harness probably?

Freezing today's entire pipeline would make avoidable work part of the expected result. Keep focused regression coverage during pruning. Use the simplified delivery path as the reference for the black-box suite.

**Original objective · 17 December 2026.** The owner included delivery of Journeys in this effort because “the integration/blackbox stuff would increase my confidence a lot.” Finish Phases 1 and 2. The owner also asked “After each phase, have Fable review the work and implement whatever changes it suggests.” Give Fable the whole phase and its evidence, implement and verify the resulting changes, and record the outcome before moving on. Bring conflicts with the agreement or a material departure back to the owner. End with measurements and recommendations for Phase 3.

**18 December 2026.** Phases 1 and 2 established the baseline. The owner subsequently adopted the [delivery architecture](../decisions/0009-delivery.md). Phase 3 describes experiments to implement that direction. Its targets do not change the accepted Journeys agreement or authorize changes to live checks.

## Phase 0 · Establish the baseline

Before simplifying delivery, assert **what came out and what it cost to get there**. Use real controller storage, workflow transitions, Git revisions and process boundaries. Script model replies and external services. Drive waits with the clock and explicit barriers. Assert which effects must precede others and which may overlap. Concurrent completions can arrive in either order.

The [delivery rehearsal](../proof-replay.md#delivery-rehearsal) runs today. It checks individual paths from Plan acceptance through fulfillment, including interrupted work. Keep three things separate.

* **Correctness.** An incomplete Plan cannot begin. A passing command alone cannot settle a Requirement. A withdrawn consumer cannot collect a verdict. A stale result cannot authorize publication.
* **Current cost.** Count calls at the point of dispatch, including calls that never return. Count command launches independently. Keep expected counts in reviewed tests. A change to a count needs an explanation of the changed work and evidence that the result still holds.
* **Intended cost.** Specify the delta before each repair. For example, returning a writer's already proved commit adds zero launches. Moving the release cursor alone should add zero source checks and zero new judgments about unchanged source evidence. Still check authority at each effect and observe the actual deployment. These are assertions for controlled scenarios. Production recovery remains a judgment.

**Ready to prune when** the existing rehearsal or a focused test demonstrates the outcome at risk and records the work the proposed change should save. A continuous Design-to-fulfillment harness can wait until Phase 2.

## Phase 1 · Prune the pipeline and resume ordinary work

### Deletion audit

The [Phase 1 deletion audit](../research/2026-12-17/deletion-audit.md) traces a small Change from Design to fulfillment. The first repairs address interrupted release reviews, database reads and repeated source checks during publication. Fulfillment now shares the released inputs and matching discovery within each pass. [Collector wake tests](../research/2026-12-17/delivery-rehearsal.md#collector-wake-and-recovery) cover interruption, moving inputs and the feedback from placement writes and judge endings. Orrery’s [reviewed scopes](../proof-project.md#host-integration) now select affected readers for changed gates and composition, with separate whole Go coverage at release. The [fixture audit](../../scripts/proofproject/reader_audit_test.go) checks literal file readers in ordinary Go tests. The project replay exercises both the deploy and reviewer packages. Two Requirements can now cite the same physical check on a Change and reach independent verdicts. Fulfillment retains its full inventory because current reader exclusions do not establish coverage of a Requirement. Test these changes before freezing the ordinary path in Journeys.

[Proof inspection](../../internal/store/proofstages_test.go) now reads the latest obligation revisions for all bindings in one query. [Warden](../../internal/enginehost/commandjoin_test.go) reads subscriber demand once per offer snapshot with valid commands. [Release authority](../../internal/store/release_authority.go) reads the publishing node, its release history and the pinned inputs. Launch adds reviewer and check identity. Proof resolution and the live check still refresh authority across waits. The [68-obligation measurement](../research/2026-12-17/delivery-rehearsal.md#postgresql-work-at-project-size) now covers both first collection and an unchanged external wake. Shared reads last one projection. Registered applicability checks still measure each member and respect filed judgments. Full evidence snapshots during writes remain expensive. End-to-end latency under load remains unknown.

Look first at duplicate model judgments, repeated evidence discovery, release and fulfillment checks, Warden wakes, database reads and recovery loops. Preserve independent review, meaningful evidence, accountability to the Contract, fleet safety and recovery from genuine failures. Use a focused regression test for each change.

### Compare before and after

**18 December update.** Retain the controlled comparisons here. Run end-to-end comparisons on the private Journeys fleet in Phase 2. The [owner’s change of direction](#return-to-service) cancels the production trial.

[Phase 1 measurements](../research/2026-12-17/delivery-rehearsal.md) record the controlled comparisons and the outstanding live observations.

Use existing tools and fixtures for the comparisons relevant to each repair. Use a disposable target and a small CLI change with two observable Requirements. Capture the base transcript, expected behavior, failing assertion, candidate output and actual postconditions. Exercise the five configured publication transitions with harmless stand-ins. Submit independent work from a fleet member during proof collection. Retain the request, offer, grant, attempt and result identities that explain each wait and execution.

For the same inputs before and after each repair, show elapsed time to the first writer and to acceptance, reviewer outcomes, model calls by role, physical commands, discovery calls, database reads and time waiting for admission. Include time to acknowledge an unrelated interactive request under load. Mark missing observations unknown. The audit's inventory counts alone cannot establish a speedup.

### Repair in parallel

| Work | Remove or repair | Demonstrate before widening use |
|---|---|---|
| Publication safety | An [unresolved review](../../internal/interpret/release_reviewer_test.go) stops publication for planner recovery. [Queued launches](../../internal/interpret/proofrelease_test.go) recheck approval after restart. | Interrupt the reviewer before publication. No external effect starts on that outcome. A recorded applicable approval survives recovery. A refusal with findings returns to planning. |
| Repeated verification | The [five-step rehearsal](../../cmd/orreryd/proof_work_test.go) now checks reuse across publication steps. The [fulfillment rehearsal](../../cmd/orreryd/prooffulfillment_test.go) checks discovery, recovery in the same daemon and separate judgments. For two Changes and two Requirements, a verifier choosing reuse now needs two launches in place of four. A retired producer invalidates its dependent reviews. | Advance through all five steps with stable inputs. Cursor movement alone causes no fresh source verification. Two claims can share one observation and disagree. Changing one real input reopens affected work. |
| Fleet responsiveness | Exercise [member admission](../fleet.md#member-admission-on-the-existing-queue) while proofs run. Follow a request through the [Warden](../../internal/enginehost/memberwarden.go) and [broker](../../internal/grants/member.go). The [private fleet replay](../research/2026-12-17/fleet-responsiveness.md) removed a five-second retry on a stale partial answer and kept the retry on interruption. Confirm responsiveness during isolated delivery in Journeys. | Hold a destination, invalidate an offer, disconnect and reconnect a member, and interrupt a ruling. Current eligible work progresses. Stale decisions cannot launch work. A lost connection never establishes that an attempt died. Show actual execution and resource use, or the specific reason the request waits. |

If the controller becomes unresponsive, separate database waits, graph reconstruction, repeated discovery and model time. Fix the measured cause. A storage migration is a separate decision. Keep existing holds, budgets, mandatory gates, independent review and per-action authority checks throughout.

### Return to service

On 18 December 2026 the owner stopped the live trial. “Phase 2 will let us get a good idea of what this does and why without us running around and randomly putting fires out.” The owner directed “Accomplish these changes directly using TDD on a worktree and Opus implementers. Have Fable review the code before you merge it.”

> Run commands directly on Vermissian. Do not use Orrery's scheduling or running capabilities for any part of this, and release automatically only when Phase 1 is complete.

The [first rollout](../research/2026-12-17/delivery-rehearsal.md#live-rollout-on-18-december) deployed v0.86.509. The [Warden update and canceled trial](../research/2026-12-17/delivery-rehearsal.md#offline-identity-trial) establish the next baseline. Leave the closed execution alone. The proposed offline CLI command was a vehicle for the canceled trial. The owner subsequently allowed integration if nearly finished. Include the directly tested command once it clears review. Its installed result can be checked against the existing executable-relative markers. This does not reopen the production trial.

1. Review the Phase 1 repairs against the [deletion audit](../research/2026-12-17/deletion-audit.md) and the [earlier findings](../research/2026-12-17/delivery-rehearsal.md#pre-rollout-review-follow-up). Give Fable the whole phase, controlled comparisons and limitations. Reproduce findings with failing tests, address them with Opus and verify before merge. Preserve independent review, mandatory checks, holds, budgets and current release authority.
2. When Phase 1 is complete, release the reviewed changes directly. Verify the signed tag, pin, behavior and stable running builds on Ultraviolet, Gnomon and Vermissian. Include both controller services and all three nodes. Record each host’s actual update state separately.

Carry the unobserved delivery path into Phase 2. Use isolated real processes for proof collection during unrelated fleet work, interruption recovery, overlapping Changes against a moving private target, review, publication and combined fulfillment. Measure role starts, commands, admission, verification and owner interventions. Explain repeated work. Keep provider usage, database work and elapsed time separate from correctness and mark unavailable measurements unknown. The [push rehearsal](../../internal/interpret/release_overlap_test.go) starts with two reviewed candidates and exercises one stale push and one integration. It covers only part of this path.

## Phase 2 · Journeys

On 15 December 2026 the owner accepted **Fast, deterministic regression tests for Orrery delivery** (`orrery-0668c87/journeys`, Agreement 2, Plan 2). The Director corrected the placement of an R3 cost disclosure in Plan 3. The [nine Requirements and their evidence](journeys-agreement.md) stayed the same. The archived record ends with a pending proposal to replace the executions. This plan grants no authority to replace them.

Owner, 17 December 2026 — “But actual fleet joining and deterministic LLM responses. Full blackbox testing.”

Build the black-box suite against the paths retained in Phase 1. Preserve the agreement’s nine outcomes. If pruning threatens one, resolve the conflict against the agreement before changing the test. The Phase 0 rehearsal still helps isolate failures. Neither the [in-process fleet](../../internal/fleettest/fleettest.go) nor the [remote restart fixture](../../cmd/orreryd/remote_restart_test.go) establishes the whole journey. A partial runtime interface survives in commit `add55755d` on `orrery/journeys-core/T2.1`. The operations are stubs.

### Implementation record · 18 December 2026

Work proceeds directly on Vermissian in separate Git worktrees. The real controller, node and holder processes below belong to disposable tests only. The owner stopped the live trial. Do not submit a replacement production Change as a test. Fable reviews the integrated candidate before merge.

The [shared interfaces](../../internal/journeys/spec.go) separate setup, actors, recorded effects and independent verdicts. The registry rejects empty selections, missing results and skipped assertions. The first scoped runs of the [recorder](../../internal/journeys/observe), [registry](../../internal/journeys/registry) and [registered device](../../internal/journeys/device) passed with the Go race detector. These package tests do not establish R1. That requires both real sessions, their tool and Git effects, concurrent isolation and the interruption controls.

The Linux fixture mounts only the [prepared tools and their Nix closure](../../devenv-base.nix) plus the three executables. A direct probe exposed a missing PostgreSQL installation directory. The tool environment now preserves PostgreSQL’s relative data and module paths. A second isolated probe initialized a private cluster. The login shell also started a re-executed peer and a private tmux server. These probes only establish the launch prerequisites.

#### First private runs

At `9c3fd46c9`, ordinary race-enabled Go tests ran the private Claude edit and the happy conversation concurrently (1.81 and 1.82 seconds inside their cases). The CI selector read the actual JSON output, verified both passed at the same revision, and ran the other six registered cases once, plus isolation controls. The latter package took 4.56 seconds including shared builds. These are elapsed observations on Vermissian, separate from CPU budget measurements. Hosted CI remains unverified.

* The [conversation cases](../../internal/journeys/suite/conversation_test.go) all require one Director process for two prompts, one title, one headline and two closure calls. Replaying the message after disconnect adds no turn. A deliberately incorrect reply must reach the device and fail only the reply check. Each item received used to end the whole stream in the timeline, causing all three otherwise successful conversations to fail. Record receipt and closure separately.
* The [restart case](../../internal/journeys/suite/recovery_test.go) crossed a real holder spool boundary. A message sent between controller restart and node return was queued, delivered to the surviving process, then replayed without a second effect. All nine assertions passed. Concurrent Git inspection is separate.
* Two node processes joined via private relays. Five fleet cases passed together, including overlap on separate hosts, a dependent worker, a partition, a stopped node and a lost holder. The last case exposed a race between an apparently finished conversation and a recovery turn. Waiting for closure and checking the two effects in order passed four consecutive reruns. The [contention case](../../internal/journeys/suite/contention_test.go) held two requests at a barrier, exercised two Warden calls and passed seven checks in 0.98 seconds. Remote-only work and stalled commands remain open.
* Five routing cases passed together, including an intentionally mismatched route and a malformed reply. The app-server and Claude processes are scripted peers. Their launchers, tool channels and the local accounting path are real. Disconnected history and stored legacy profiles still need coverage.
* Eight isolation checks passed with benign decoys and concurrent worlds. Hosted CI support for the namespace boundary remains unverified.
* A registered owner began version 1 and Plan 1 after the unregistered and stale controls returned unauthenticated and aborted with no record change. The Plan already carries the prospective authority pair before Begin. A nonempty execution phase or mismatched pair would be wrong. The Director receives the decision asynchronously, so the case must wait for it before teardown.

#### Delivery discoveries

The private rehearsal reached the actual red `TestGreeting` capture and an independent judge reading its log. Neither a capture nor an accepted Plan establishes release. The first full delivery remains open.

1. An absent machine pool made each capture fail before execution. A scripted gatherer requesting it unconditionally caused 111 gatherer launches in 18.4 seconds before external termination. The report counted 11,570,059 prompt-body bytes across all roles. No paid turns ran in the test. Each submitted capture counted as activity despite identical refusal. Declare the private gate pool, refuse duplicate requests for the same brief in the successful script and preserve a failure control. Changing production recovery policy is outside this result.
2. Work submitted before the first controller node health reading woke the Warden. Advance the node's interval clock to its first heartbeat, then follow elapsed time. Verify the grant in the delivery itself.
3. The task baseline requires its own binding. A project with only check stages reached a real red capture but could not establish a task baseline. Resubmitting the same plan created more tasks. The fixture now tests all lifecycle bindings and requires an explicit response for recovery. The next probe rejected an unsupported claims exchange in the tiny reporter. The reporter now implements that exchange. Two baseline briefs used one physical capture and two distinct judgments. The writer committed both the greeting fix and an executable example. The first attempt at the pre-fix witness failed registration as stale after identifying the claim. The focused regression below reproduces that failure.
4. A shell can expand the invoked script name to an absolute path. The publication test observed the new branch but failed to count the push. Normalize only a prefix matching the actual working directory, keeping the argv and physical invocation checks.

5. The task runner asks for the witness before the green link is written. PostgreSQL rejected the completed run as stale. [TestUnlinkedGreenWitness](../../internal/store/prooftaskwitness_test.go) failed at the legitimate pending run. The store now reconstructs the exact active unit, rechecks ownership and writes no provisional link. Substituted and stale cases and the active run passed together. The next failure occurred when recovery opened a settled witness without its artifact directory. Recovery now uses the live store's read configuration.
6. The private report mask also made the restored test file mode 0600 where the overlay expected 0644. Leave host reports private and set the checkout mask in the isolated child. The actual red witness and green candidate passed. The scripted verifier now reads the green revision from the candidate, since only a red overlay has a separate solution.
7. Integration requested both a task and an agreement claim with identical argv. The tiny reporter issued two commands, making the independent judge refuse duplicate test results. Within a single batch it now shares the command and evaluates each claim separately. The negative test still rejects the second claim for an absent named witness. This is a fixture fix.
8. In the first held-read run, both real inspection requests reached Git at 8.963 and 8.968 seconds. The registered device read finished at 8.972 seconds, then a folder dispatch completed and only then was Git released. Both inspections returned. That rehearsal stopped at the three parallel final reviewers. The planner still received the integration trigger after the initial plan declared its full coverage.

9. The first combined judgment arrived before either proof was current. Waiting exposed a second problem. Both runs passed but a holder without CPU metering made them undetermined. The focused control in [proofphysical_test.go](../../internal/enginehost/proofphysical_test.go) saw `CPU cost unknown` added to an existing input uncertainty. Under the agreement's Checks clause, keep unavailable metering absent in the optional cost field and preserve all actual input uncertainties. This changes the verdict on an otherwise proved observation with no CPU reading from undetermined to holds. It assigns no CPU value. Fable reviewed the correction and requested coverage for partial readings and recovery with retained artifacts.
10. A fresh checkout then rejected the publication trace. The project's command environment wrapper applies to proof commands. Explicitly call the same wrapper for the private release action and both postcondition checks. The independent verifier still rejects a missing environment.
11. **First private delivery** at `913579134` (measured just before commit on Vermissian) completed ten assertions in 24.30 seconds, including 0.65 seconds setup, 23.44 seconds work and 0.13 seconds teardown. A clean clone of the published commit passed TestGreeting and printed exactly `hello` followed by a newline. The owner device began one exact Plan after unregistered and stale attempts failed. One Director judged the combined delivery. The rehearsal sent no request to a provider.

#### First delivery work counts

The scripted processes received 961,885 prompt bytes. The 94 starts included 35 step judges, 30 verifiers, six planner starts (including evidence gathering), five judges, five independent reviewers, one implementer, one Director and eleven metadata calls. No Warden or unplanned owner intervention occurred. The Director received eleven turns, including six redundant composition prompts. The script responded to them without another judgment. Each changed snapshot advances the [delivery notification generation](../../internal/store/deliverywake.go). Delaying every notification until collection settles could leave a Director uninformed on collection failure. Keep the observed work visible and retain current wake semantics.

The private scripts recorded one publication, two postcondition calls, one gate, eleven proof runs and 92 discoveries. Seven claim runs span baseline, red witness, green candidate, task gate, integration, release and combined fulfillment. The last four also run the named greeting test. Code inspection accounts for eight discovery calls per obligation (inventory, reservation, launch, observation, both sides of applicability judgment and both sides of review) plus two obligations rechecked at both the release barrier and queued launch. That predicts the observed split of 58 claim and 34 greeting discoveries. The individual call sites are inferred. Reuse between adjacent reads with no intervening wait is a follow-up candidate. Preserve freshness across model and admission waits.

A repeat on Vermissian with [the role and command controls](../../internal/journeys/suite/delivery_budget_test.go) saw 104 prompts totaling 961,689 bytes. Of these, the 30 verifier prompts took 325,238 bytes and the 35 step judges took 394,332 bytes. Every verifier was followed by a step judge. The [judge input](../../internal/enginehost/stepjudge.go) includes the task and return, with optional diff, gate and capture detail. All five independent reviewers together took 26,820 bytes. These are measured input bytes at the scripted executable. They do not give provider token counts, cache hits or prices. Probe typed returns separately from independent review before proposing any change to that judgment.

#### Repair and routing observations

* A real review finding led to a second writer attempt, another review, and a private release of the corrected code. The first successful run took 32.48 seconds. A blocked baseline took 25.65 seconds through controller restart, one handoff to planning and fulfillment. The superseded task version and current one can have the same Git candidate. [Proof inspection](../../internal/journeys/suite/inspection_test.go) checks task version and try and requires current comparisons alongside unavailable history.
* The [capture measurements](../../internal/journeys/suite/gatefacts_test.go) report three cores and 800,000,000 bytes. An ordinary grant has a fleet attempt ID. It does not establish a Warden invocation. Check the actual model launches, run rulings, holder reservation and submitted estimates independently. The private check holder used the configured 437-second limit.

* In the [parallel delivery](../../internal/journeys/suite/fanout_test.go), both writers started after the interface landed. The integrator saw the original conflict despite a recorded Git resolution. A gatherer received an obsolete reminder for an already submitted capture. Its script now recognizes a successful submission for that exact brief, command and revision. The first run through publication failed the shared inspection checks because the scenario used a separate verifier. Moving inspection to the common entry passed all 15 checks in 45.28 seconds on Vermissian. The harness counted 194 model starts, including 79 step judges, 71 verifiers and three implementers, with 2,052,140 prompt bytes.
* A dependent Change stopped after review with a stale release proof. Its execution base had advanced to its prerequisite's release. The [release request](../../internal/interpret/proofrelease.go) used that moving base as the agreement identity. The [focused test](../../internal/interpret/proofrelease_test.go) failed for both the original pin and a writer upgrade. After `201d58a1d` both Changes published. The next failure was in combined collection. The first release could not already contain the second release's farewell edit.
* Changing the private project's gate limit alone from 437 to 436 initially left all smoke tests green. The proposal had copied the setting, hiding a regression in project resolution. Removing the duplicate in `55b19fc85` made the mutated delivery fail while both other smoke cases passed. The unchanged delivery passed all 24 checks. See [the seven historical proof controls](../journeys.md#which-proof-regression-did-a-delivery-catch).

Fable's early runtime review identified missing decoy and control evidence, dirty revision reporting and unbounded cleanup. Gate review exposed missing selection for a Go source under `testdata`, a dirty report mismatch and silent loss of focused control tests. The scratch repository and selector tests reproduced these before the fixes. The wrapper now checks for passing tests under each named prefix. Git overlay modes also changed when the wrapper's private umask reached the proof command. Restricting it to the private directory restored the measured checkout and retained directory mode 0700 and report mode 0600.

#### Focused checks before final integration

Each row uses `scripts/test-journeys prove NAME` directly on Vermissian. Repeated deliveries here exercise the individual evidence commands required by the agreement. The CI selection uses the full check's report to avoid a second run on the same commit.

| Checkout | Commands passed | Evidence |
| --- | --- | --- |
| `31ec9d546` | timing | Two sessions, gate selection, failure propagation and timing controls |
| `c5af23ef1` | runtime, conversation, fleet | Two concurrent sessions with eight isolation checks, three conversations and eight fleet cases including stalled, remote-only and contention |
| `2fcdfe57f` | delivery, proof, routing, recovery | 24 delivery checks, nine routing cases, adoption after restart and live inspection. See [the role breakdown](../journeys.md#read-the-work-counts). |
| `1faa92f23` | repair | Blocked proof, review finding, combined release and conflicting parallel work passed together in 68.97 seconds. The cases checked 14, 16, 14 and 15 assertions and recorded 105, 126, 184 and 206 model starts respectively. |
| `b9676e8dc` | recovery | The blocked delivery now also requires an unavailable superseded receiver beside current evidence. All 15 assertions passed, alongside adoption and ordinary delivery. |
| `4a1865892` | fleet | All eight cases passed with [Warden work assertions](../journeys.md#read-the-work-counts) and six cases reporting queue and recovery intervals. |
| `9c84f7c93` | proof | All 24 checks passed in 24.62 seconds, including the verifier's actual read operations. |
| `f8f390abc` | runtime | Both protocols, eight isolation checks and four sanitized startup failure controls passed. |
| `3d11af1b6` | routing | Ten cases passed together. The additional pre-native writer and verifier delivery took 31.99 seconds, with ten checks, 94 model processes and 961,781 prompt bytes. |

#### Integration and review

At `1bfc8e663` the three smoke cases and the remaining selection produced 28 reports including isolation controls, with 258 assertions. The remaining selection took 91.51 seconds. The parallel repair alone took 79.32 seconds during that run. Its model count varies with integration work. Compared with the first run, the 206-start trace includes another integration decision, five more verifiers and six more step judgments. Both runs used three writers and one integrator. The events suggest that sibling readiness affected batching. They do not prove which candidate caused each decision.

Fable reviewed the whole phase and separately reviewed runtime, gates, proof, routing, fleet and combined release behavior. The wrapper now leaves time for individual cases to report failures before the outer test timeout. Whether hosted CI allows the required namespaces remains to be verified after publication.

The [combined release case](../../internal/journeys/suite/joint_test.go) now checks each contribution where it actually exists. An earlier checkout records the complete ordered delivery without taking credit for future files. A later checkout must still hold the earlier contribution. The production and private project reporters reject a sibling revision, empty change and unsupported file type. See [combined proof](../proof-project.md) for the attribution boundary. Interacting edits to the same file still require evidence that the earlier contribution is held. Identical release commits alone cannot tell which Change authored an edit.

Fable's follow-up reviews found a read racing an asynchronous recovery turn and incomplete native schema coverage. Both owner reads now follow the conversation stream through a working turn, clearing replaced items on reset. The additional routing case verifies the stored task writer and step permissions, Codex hooks and schema, actual verifier reads, unchanged verifier checkouts and the writer's commit. Only the reviewer is stored inline. Writer and verifier roles are stored by name and resolved against the isolated historical configuration. In the first run the integration reviewer had no matching role in the new two-model fixture. The default step role now handles that reviewer and the first request identifies each multi-role process in the timeline.

The changed gate against `d384dfd15` passed at `f8f390abc` in 395 seconds. The environment change selected every Go package. Under concurrent race tests the suite took 72.75 seconds, with 12.52 CPU seconds against a measured baseline of 7.4. The delivery itself took 66.58 seconds. Five of 147 packages exceeded twice their advisory baseline. The final delta against that checkout passed in 43 seconds.

At `dc072f7bb` (v0.86.513) the local full gate and remaining selection passed on the same revision. The three smoke cases plus 25 remaining cases ran once each. The [hosted run](https://github.com/joshsymonds/orrery/actions/runs/50400374056) failed separately. Bubblewrap could not configure private loopback, all three smoke cases failed to start and the remaining selection was skipped. Other repository tests also failed. Keep isolation intact when verifying hosted support.

### Work order

* **Runtime first (R1).** Start real local controller, node, HTTP server and holder processes in disposable isolation with a private Git origin and a fresh store, now PostgreSQL. Use scripted Claude stream-json and Codex app-server executables at the model boundary. Separate setup, actors and independent verdicts. The original conversation recommended Nix closures and Bubblewrap for fast local runs. The agreement leaves the mechanism open and excludes a VM cluster and live providers.
* **Five parallel Changes after the runtime.** Client and timing (R2–R3), successful delivery and proof (R4–R5), effective model routing and tools (R6), restart and concurrent inspection (R7), and fleet operation (R8). Drive delivery through a registered owner device and a working Director. Follow a new Design through authorized Begin, real edits, checks, review, integration, private publication and combined fulfillment. Never seed progress. Have two real worker processes join under synthetic identities. Exercise the broker, scripted Warden and actual tools. Distinguish a network partition, a stopped node and a missing holder.
* **Variations after delivery (R9).** Exercise review correction, blocked proof returning to planning, parallel work after an interface, integration and combined fulfillment across Changes. Keep the planned `just happy`, `just sad`, `just journeys` and individual case selection distinct from today's rehearsal.

**Proposed cost assertions beyond the original agreement.** Preserve [before, failing and delivered captures](../decisions/0002-evidence.md). Assert exact model requests by role and causal predecessor, physical command starts, [Warden decisions](../decisions/0007-warden.md), verdicts and owner notifications for each fixed scenario. Count interrupted calls. Require zero extra work on a settled wake. Compare a changed input and competing member work against the successful delivery. Measure prompt bytes and shared prefixes without saving prompt text. Keep database and discovery diagnostics separate from the public verdict. Measure provider cache hits only in a separately authorized evaluation.

**Ready to evaluate improvements when** the private delivery runs from owner request to fulfillment, the fleet and recovery cases demonstrate the expected effects, and an unexpected model call or repeated command fails the relevant scenario. Keep timing reports separate from correctness and work counts.

Source · Archived conversation `10032954b9cc4d559ae0c3fb9590ce96`, events 3168569 and 3169043 (options), 3199761 and 3208951 (presentation and acceptance). Agreement `orrery-0668c87/journeys-agreement`, version 2, delivery decisions 3–5 in the 17 December SQLite cutover backup.

## Phase 3 · Evaluate improvements

**Current objective · 18 December 2026.** Follow the [agreed readiness plan](readiness.md) for operating authority, work order, initial targets and the evidence required before self-development. All development stays in direct worktrees outside live Orrery. The greeting experiment below describes the longer-term target. The [19 December commissioning plan](commissioning.md) brings the Shipper forward. Magnum follows readiness. Staffing comparisons wait for a representative corpus.

Use Journeys to compare implementation choices with the simplified baseline. Check the same outcomes, explain changes in work and measure time through acceptance. Choose the next improvement from the remaining bottlenecks.

### The greeting experiment

Try the smallest complete path in [decision 0009](../decisions/0009-delivery.md). Let a Director agree on a transcript and plan the fix, an engineer own the test-first assignment, a fresh reviewer challenge it, and the Director judge the observed release. Include additional orchestration or shipping judgment where needed. Keep those responsibilities visible when they share a session.

| Model process starts | [Measured greeting](../journeys.md) | Experimental range |
|---|---:|---:|
| Director | 1 | 1–2 |
| Planning and orchestration | 6 | 0–2 |
| Engineer | 1 | 1 |
| Independent review | 5 | 1–2 |
| Dedicated verification | 30 | 0 |
| Step judges | 35 | 0 |
| Other judges | 5 | 0 |
| Dedicated metadata | 11 | 0 |
| Separate Shipper | 0 | 0–1 |
| Warden | 0 | 0 |
| **Total** | **94** | **3–8** |

These are hypotheses for the successful greeting case. Zero separate starts means another responsible participant covers that decision or the engine can advance from established facts. Keep the before capture, failing witness, candidate evidence, independent challenges, required checks, release effects and combined verdict. Test whether eleven physical proof runs can become three or four while preserving every assertion. Measure the 92 input discoveries separately.

1. Trace which verifier decisions can share evidence and which step judgments add information. Exercise incomplete returns, validly formatted failures and unsupported claims before consolidating. Return routine metadata with substantive work. Coalesce redundant Director notifications while preserving actionable failure wakes.
2. Reuse adjacent compatible discoveries and runs. Vary the inputs, move the target, interrupt publication and withdraw a single claim. Demonstrate that stale results cannot advance delivery and that unchanged obligations keep their evidence.
3. Compare with the reviewed [work counts](../../internal/journeys/suite/delivery_budget_test.go) and explain each delta. Keep exact expectations in the controlled regression cases. Never impose these ranges on production recovery. Report starts, prompts, bytes, commands, database work, admissions, elapsed time and corrections separately. Only an authorized provider evaluation can establish billed tokens, cache hits, real cost and model quality.

### Extend evidence reuse across stages

Build on the release and fulfillment repairs from Phase 1. Use Journeys to test reuse across additional stages, Changes and concurrent deliveries.

Separate three questions in the existing proof machinery.

| Question | Reuse boundary |
|---|---|
| Can we share a measurement? | Compatible inputs, environment, toolchain, declared effects, outputs and sampling constraints. Join eligible work before asking Warden for another run. |
| What does it establish? | Each assertion keeps a traceable disposition. Group related decisions over the same evidence. Reopen only affected claims. |
| May this actor advance now? | Check current authority, ownership, candidate, target and progress before committing a decision or external action. |

[Release selection](../../internal/store/release.go) keeps the complete publication history for live authority. [Earlier source evidence](../../internal/store/proof_release_source.go) can satisfy the same obligation after a step leaves the head unchanged. The daemon [remeasures inputs](../../cmd/orreryd/release_evidence.go) before relying on it, including at queued launch. [Fulfillment collection](../../cmd/orreryd/prooffulfillment.go) registers the receivers against one delivery snapshot. An interrupted review resumes on a relevant wake even in the same daemon. Discovery shares identical project requests across compatible Requirements. The [delivery evidence projection](../../internal/store/proofdelivery.go) and [credit checks](../../internal/store/deliveryproof_policy.go) still trace each review to its own reservation. To reuse an execution across Requirements, preserve that producer link and prove the independent receiver’s applicability, verdict and withdrawal behavior.

Within a coherent evaluation, share immutable discovery results and indexed history. Refresh mutable facts after waits. Offer a compact index of existing observations and gaps to each step. Keep model judgment for uncertainty and disputed coverage. Evaluate whether typed completion checks duplicate model judgments.

Separately, correct the project's [phase selections](../../.orrery/proof-stages.toml) and [check declarations](../../.orrery/project.toml). A narrow edit and a shared-input edit should exercise different relevant readers. Preserve required coverage, including readers outside import graphs. Keep repository-specific recipes out of the engine.

**Demonstration.** On an unchanged candidate, advance through all five Orrery publication steps and two claims. Count physical subprocesses, model starts, discovery probes, graph reads and Warden admissions separately. Change a relevant input, introduce a merge interaction and invalidate one claim. Show which checks reopen and why. Preserve every mandatory check and postcondition.

### Make publication progress predictable

Exercise the [Shipper decision](../decisions/0006-shipper.md) with competing Changes before rolling out the shared queue. Check that an incomplete reviewer response cannot masquerade as affirmative approval. Demonstrate recovery after a partial publication, including a destination already ahead.

### Connect Magnum and independent review

Design the comparison and scenario interfaces alongside the proof work. Demonstrate one [blueprint](../decisions/0001-blueprints.md) from accepted simulation through actual captures. Show that an omitted contribution and a plausible but expensive query can be discovered during [integrated review](../decisions/0004-review.md).

### Evaluate how to staff a Change

Record costs and outcomes from the first deliveries. Compare the [three engineering strategies](../decisions/0008-engineer-selection.md) before adding [lighter assignments](../decisions/0005-assignments.md). Keep [broader Warden allocations](../decisions/0007-warden.md) deferred. The owner can assess quality, time and spend separately.

## A walk through Dispatch

The owner and Director simulate a request moving through the fleet. They agree on three visible contributions. The Planner shows the dependency graph above the blueprint tracks and explains what can ship independently.

| Blueprint | C1 · Request | C2 · Machine load | C3 · Placement |
|---|---|---|---|
| Dispatch | Inspect the request | Keep it visible beside load | See the placement decision |
| CLI | Inspect requested resources | Distinguish missing load from zero | Explain the selected host or wait |
| Time series | Locate the request | Scrub through readings | Relate the decision to contemporaneous load |

This is an illustrative scenario. The owner would decide which details bind the Contract. During C2, the placement decision is still simulated. A reviewer can see that C2 owes real readings while C3 remains future work.

1. **Agree.** Pin the approved blueprint revisions and scenarios. Link Requirements, exclusions, owners and contributing Changes. Preserve the original and subsequent decisions.
2. **Establish the gap.** Capture the C1 screen and terminal output. Show that C2's new assertion fails for the intended reason. Preserve the failing run before implementation. Replaying a test on the old tree later can establish a difference but cannot establish test-first order.
3. **Build.** Establish the shared reading interface and examples. Fan out independent work. Engineers write local tests, implement and refactor. Give the Orchestrator surprises and actual attempts when recovery needs judgment.
4. **Challenge.** A fresh reviewer can prepare a scenario that switches machines while scrubbing between zero and an absent reading. Inspect the combined candidate for stale readings and lost requests. Check the database work per interaction under representative load. Keep acceptance references independent of the implementation.
5. **Publish.** Preserve applicable candidate evidence. Check actual interactions with the destination. Record what was published, deployed and observed. The Shipper chooses whether to group compatible Changes and explains why.
6. **Fulfill.** Put before and delivered captures beside the original expectation. At completion the Director judges the combined result against every Requirement, citing evidence and returning gaps to planning. A material departure goes back to the owner with its consequence.

For a narrow CLI fix, a pair of transcripts, a focused TDD cycle, an independent review and the normal publication checks may suffice. Scale the work to the uncertainty.

## Phase 4 · Blueprint delivery

The owner adopted [Blueprint authority and progressive specification](../decisions/0011-blueprint-delivery.md) on 19 December. Follow the [implementation plan and evidence](blueprint-delivery.md). Earlier proposals to make every detail explicit before beginning give way to progressive specification. The approved presentation remains authoritative.
