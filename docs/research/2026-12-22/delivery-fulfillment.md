# Correcting a delivered combination

22 December 2026 · [Delivery rebuild C2](../../plans/delivery-rebuild.md) · base `fb5d0fb34`

Run the comparison on a clean checkout in the Linux development environment. The launcher uses private PostgreSQL, controllers, owner clients, processes, Git origins and scripted model responses. `ORRERY_JOURNEY_OUTPUT` selects a parent for the private reports. Use the individual case command to isolate one failure.

```sh
scripts/test-journeys prove delivery-fulfillment
scripts/test-journeys case delivery-citations
just preflight fb5d0fb34
```

## What can be cited

`delivery-citations` uses two independently reviewed Changes shipped together at the same commit. The Director reads the snapshot before assessment, then collects four fulfillment measurements. It offers the older snapshot with current citations, another Change's run, the same run twice and only one of two required runs. Each decision must fail for its own reason. Read back the state, Plan, agreement version and pending sequence after each attempt. Only then submit the complete judgment. Retrieve the filed record by snapshot through the owner API and compare authority, released revisions, evidence and verdicts with the current record.

The four refusal probes add eleven commands to `commission-grouped`. Three read the summary and claims. Each refusal takes one decision and one status read. The private observer originally accepted duplicate citations. The controls at `c4b57edb4` and `d2768d12c` also distinguish multiple witnesses for one measurement from ambiguous specifications and require the saved judgment itself.

## Evidence under a changed peer

`3a6ddf65f` reproduces a store defect with an explicit peer source on a measurement made outside a delivery snapshot. Changing that peer's revision demoted the observation from joint to local and left it citable. The ordinary project reporter supplies peer identities at fulfillment, where the snapshot already protects the combination. This is a store input test. It does not establish that the reporter emitted the problematic input during the provider trial.

Fable identified a second ambiguity. A manifest can resolve a source by digest without identifying which revision of a named peer was used. `6ad45789c` reproduced credit for that source. `77e6cc7e3` checks every named peer, including partial combinations. A differing revision or a digest without the peer's revision prevents citation. The rest of the existing manifest, applicability and judgment checks still apply.

`TestDeliveryProofCorrectedPeer` uses a PostgreSQL fixture to change a released revision within one Plan. Only the store test simulates the revision change in the database. File a successful judgment on two observations first. Changing the receiver must clear both verdicts, refuse the old snapshot and preserve the first judgment by snapshot. The corrected receiver supplies a new observation. Its producer's local pre-delivery observation still counts when it has no peer input, for three observations total. A named peer that changed, or a measurement bound to the earlier delivery snapshot, needs one more observation, for four total. Both positive and negative citations of the stale run are refused. Count the observation records before and after correction.

A new Plan changes the authority of the combination. Earlier proof-graph records stay with that Plan. The same-Plan controls do not authorize copying observations between Plans. Legacy after-release results identify the individual release. The Director still has to inspect the combination under [each Change's pinned requirements](../../designs.md).

## A required destination returns

The release in `delivery-destination` uses local worker processes and queues on a shared filesystem. Disconnect worker B after acceptance. Worker A installs its build while B has a queued revision and no active executable. The workers check fails, leaving step five stopped. A real Director decision to fulfill during this gap must be refused. The returning process installs its queue. The scripted owner requests resumption through the Director. The deployment log must show one more check and no repeated install command. Execute version, text and JSON checks on the controller and both workers before the final judgment.

The red case at `a7727cf73` stopped when the Director learned of the outage. `b72c56000` adds the recovery. This is a process interruption, with no simulated network partition. The owner supplies the wake after reconnection. This case does not demonstrate an autonomous scheduled recheck. Resumption adds one Planner and one independent release review. Remeasuring both release recipes adds two executions and eight discoveries. The three physical package gates do not repeat.

## Release accepts a queue entry

The refusal in `delivery-destination` comes from the unshipped state. That alone cannot tell us what the Director does when an update is queued and the project allows shipment. An exploratory check that accepted the queue allowed an unobserved deployment to pass with the original scripted Director.

`delivery-queued` makes that distinction explicit. Its release accepts a queue entry for the exact build. Its agreement also requires both CLI modes on worker B. The scripted Director reads the accepted claim and applicable measurements through `plan_get`, then reads the workers step through `change_get` with `part: "releases"`. The first implementation exposed only the reason. The fifth step passed with an empty reason, so the Director could see no receipt. The paged read now includes the recorded evidence as well. It uses the existing authorized Change history and redaction path.

Require the Director to report `undetermined` for the missing destination observation. The owner API must show the released revision and two applicable measurements alongside that verdict, in state `needs_work`. An outside observer runs version, text and JSON checks on the controller and worker A and checks that B has exactly that revision queued and no installed binary. Compared with `commission-cli`, the Director makes one additional read and receives one further notice that the agreement remains open. The case ends there.

The controller enforces the declared release steps. The Director judges whether their evidence satisfies the agreement. These scripted decisions do not guarantee the judgment of a live Director.

Orrery's own [step five](../../../.orrery/project.toml) accepts a queue entry. That proves the update was requested. The [D1 cutover](../../plans/delivery-rebuild.md#measurement-and-cutover) separately requires running-build and behavior observations. Keep that distinction when reporting a partially updated fleet. No change here expands the membership or deployment authority of an existing release.

## One observation is missing

At `5ab9ce592`, `delivery-observation` holds both farewell measurements at a barrier after publication. The controller's node stops. A fresh checkout still works. One measurement finishes during the outage and the other exits without reporting. The Director cannot substitute the release review's observation at the same commit. After reconnect the scripted recovery verifier chooses `replace` for the missing member. Omitting the recovered citation also fails. A complete judgment finally holds on the original publication.

The first attempt reached a recovery decision the participant had no answer for. A second issue in the fixture let the other measurement race the interruption. The barrier fixes the order. The test runs one short node outage while the Director is active. It does not test a long partition, controller restart or an idle Director's collection-gap wake.

Compared with `commission-grouped`, two intentional refusals cost five participant commands each. The replacement adds one model start, one recipe and one discovery. The other four discoveries follow the reconnect wake, which rechecks both recipes for each Change. A development mutation suppressing the wake reduced discoveries from 49 to 45. The wake stays enabled. The extra Go invocation observes a fresh checkout during the outage.

## The published behavior fails

The first call to `farewell()` returns `hello, goodbye`. A second call in the same process returns `hello, goodbye, goodbye`. The accepted tests, release reviews and measurements all passed. `delivery-corrected` calls `farewell()` twice in one process in the published build before each judgment and the Director rejects that combination. The correction strengthens the test and reproduces the second-call failure on the released commit before crediting the fix.

**What blocked the first correction.** `55c28eeb9` retained both grouped Changes in the new Plan and added a corrective Change. The correction shipped, then collection failed. `20e5ce550` reproduced the refusal in Orrery's project reporter. The two original Changes share a base and a release commit, so each peer's measured delta includes the defective file. Correcting the file invalidates that earlier contribution. Git ancestry cannot prove its bytes survived.

Following independent review, `1f9d44f9c` keeps both shipped Changes in Plan 1 history. One successor starts at the exact released revision and takes responsibility for both Requirements under the same owner agreement. The real reporter test requires the original refusal for a replaced source and proves that the successor can be measured. Neither reporter's admission rules changed. This exercises one safe recovery available to a Director. A Plan retaining a peer whose delta has been overwritten still cannot count that peer as present.

The scripted Director challenges fulfillment before the correction ships, on the old snapshot, with the earlier greeting proof and with the earlier farewell proof. Require a fresh independent review, exactly two publications and one successful final judgment. Read both verdicts at the corrected revision, compare the first judgment by snapshot with the original rejection and verify the held-out result observed before each judgment. The scripted verifier follows the Requirement when a single Change owns both claims. Each claim needs its own measurement. The two receivers share the same successful greeting test on the new tree, with a separate selection decision and separate assessments.

## Independent review

Opus developed the store, outage, missing-observation and correction cases in separate worktrees. Fable reviewed the store boundary, the proposed successor Plan and the integrated changes through `1f9d44f9c`. The follow-up at `ec844b192` and `886b77536` binds the negative reporter control to the substituted contribution, assigns the reproduction to the failed farewell claim, checks that the original greeting still passes at the released base and runs the published example before judgment. The scripted prior-run check also compares the repository, receiver scope, snapshot, revision, integrity and witness. An unreleased peer now has an explicit diagnostic.

The Director's instruction applies when a claim requires a running build. The queue case exercises that instruction with a successful publication. It leaves the project release policy intact. The focused checks cover the paged tool, the Director, witness selection, workflow, project and Journey observers, and PostgreSQL delivery state. The complete comparison includes each repaired path. The broader review before D1 still applies.

## Integrated comparison at `0af299e17`

Eight cases passed all 157 assertions. The suite also runs the store, real project reporter and observer controls. A start is a scripted model process. A prompt can resume a Director. Participant commands, discoveries, recipe executions, gates and Go tests overlap. Do not add the columns. Prompt sizes and elapsed time vary with scheduling and are recorded separately from the work assertions. Each assessment page answering two questions saves one Director read. The cases ran concurrently under a shared CPU limit.

| Case | Checks | Starts | Prompts | Commands | Discoveries | Recipe runs | Gates | Go test calls | Prompt bytes | Wall s |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `commission-cli` | 21 | 15 | 16 | 122 | 68 | 11 | 3 | 17 | 120703 | 55.54 |
| `commission-grouped` | 17 | 9 | 10 | 110 | 44 | 8 | 4 | 19 | 101876 | 32.83 |
| `commission-overlap` | 16 | 9 | 10 | 111 | 44 | 8 | 3 | 19 | 104358 | 24.32 |
| `delivery-citations` | 19 | 9 | 10 | 121 | 44 | 8 | 4 | 19 | 101876 | 49.55 |
| `delivery-corrected` | 20 | 13 | 16 | 208 | 73 | 13 | 5 | 30 | 162976 | 65.49 |
| `delivery-destination` | 23 | 17 | 22 | 152 | 76 | 13 | 3 | 19 | 167434 | 64.76 |
| `delivery-observation` | 20 | 10 | 11 | 120 | 49 | 9 | 4 | 20 | 108041 | 55.73 |
| `delivery-queued` | 21 | 15 | 17 | 123 | 68 | 11 | 3 | 17 | 121906 | 55.26 |

Compared with the grouped control, the correction adds one Planner, one implementer and two verifier starts covering independent review and selection of a prior observation. The same Director handles the rejection, replan and new judgment. The extra gate covers the correction. Its five recipe executions cover two release measurements, two individual claims and the shared greeting measurement. The private comparison includes the deliberate refusal probes. It does not estimate live subscription spend.

## Final checks

Preflight identified the release read's extra branch and missing JSON field tags on the scripted Director. The tool catalogue test also found stale descriptions. At `24f6aec09`, task-list formatting has its own helper and both tool catalogues include the new read. The full `go test -p=1 -parallel=2 -timeout=120s -count=1 ./internal/stepmcp` and `scripts/test-journeys case delivery-queued` passed, including all 21 assertions in the affected Journey. The comparison launcher now includes `TestReleaseRead` and the `TestEpicByPart` controls. The other seven cases retain their evidence from the table above. Final preflight against `fb5d0fb34` passed across 50 changed files.
