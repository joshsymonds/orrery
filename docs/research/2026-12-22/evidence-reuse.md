# Shared evidence on the rebuild branch

22 December 2026 · [Owner decision](../../decisions/0014-evidence-reuse.md) · [Earlier map](delivery-map/README.md) · [Tracker](../../plans/delivery-rebuild.md)

## Mixed delivery

A Task demonstrates a regression, preserved behavior and a measurement. The original chart records the workload at `c1e210d8c`. The integrated branch at `ad15652cb` and again at `55dd4e201` exercised the same three items with real private processes, PostgreSQL, Git and scripted model responses.

| Work through fulfillment | Earlier | Integrated |
|---|---:|---:|
| Model starts | 24 | 18 |
| Verifier starts | 21 | 15 |
| Total prompt bytes | 162,860 | 146,051 |
| Verifier prompt bytes | 130,670 | 113,446 |
| Commands issued by verifiers | 85 | 85 |
| Discovery launches | 82 | 38 |
| Recipe executions | 15 | 15 |
| Package gates | 1 | 1 |
| Go test commands | 21 | 21 |

Each assertion is identified blind. A verifier judges applicability, command execution and the assertion together on the isolated pre-fix report, then another does the same on the candidate. Three baseline decisions, two Task gate decisions, three identifications, six command decisions and one independent integrated decision account for all 15 verifier starts. The Director, Planner and Engineer account for the other three.

The 38 discovery launches break down into 10 for the three baselines and two gate recipes, 12 for the six witness and candidate runs, four extra for the two overlays and 12 for the subsequent release and fulfillment work. The intermediate control before combining the decisions measured 50. The reporter still checks inputs in the execution checkout. A separate discovery process can disappear without eliminating an input check.

A forged quotation cost one more Planner, one more verifier, two more verifier reads and two more discoveries. All 15 recipes and 21 Go invocations were retained. The mixed run took 77.8 seconds in the broad concurrent suite and 43.8 seconds with three concurrent cases in the focused run. Timing and byte counts vary. This gives no production latency or billing estimate.

## What survives

* One immediate inventory serves compatible reservations. An explicitly attesting reporter compares its manifest and selectors again in the actual checkout. On restart, a different generation, independent sample, unresolved input or overlay, the controller takes the conservative path. A fresh local observation can reach its own assessor directly. The controller verifies live inputs after the model wait. The discovery log records the caller, stage, recipe, candidate, digests and elapsed time.
* The project reporter shares a command and its output within a compatible claim batch, including a failing command. Named files, different phases and distinct samples of the same Task stay separate. Three compatible claims went from three executions to one in the reporter test. The mixed fixture already shared compatible command lines before the change.
* A second linked Requirement can read a Task's exact completed baseline and keep its own applicability, review and withdrawal. A receipt alone cannot establish the measured inputs. Earlier composition and release attempts offer eligible, sealed physical checks to the existing selection process. A later failed or unresolved attempt blocks a superseded pass even if the model already holds its citation. Each receiver still has to establish its own authority and coverage.
* Restart can read a completed verifier step before the answer is filed. The substantive question includes the authority, checkout, instructions, schema and evidence. A changed batch member, invalid return or required reassessment can reopen it. A grouped comparison now shows distinct input differences for all receivers, including changes under the same commit.

## Remaining work

The mixed fixture still pays for 85 verifier tools. The raw Task receipt and a reviewed recipe can still execute similar commands. Reusing raw output would require proving the same measured inputs, artifacts and sample identity. Linked candidate judgments, unrelated stage keys and independent release review remain separate. A changed input can be shown to a model for an authorized comparison. This work confers no permission to waive fresh evidence or mandatory checks. No live Change, watch or deployment was touched.

## Verification and controls

The full run at `ad15652cb` passed 99 of 102 scenarios. The control worlds passed. Three cases needed investigation.

* `delivery-mixed-zero` stopped the bad delivery but timed out stopping the fixture under concurrent load. The isolated rerun passed, including teardown. No timeout was raised.
* `repair-blocked` left a healthy verifier unanswered because its script expected a replacement after restart. The private database showed one open step and its original holder still had a live peer. The script now answers that same verifier after restart. Substituting a second verifier fails the verdict. The case checks one handoff, changed inputs, the new gate, independent review and the corrected publication.
* `fleet-stall` also failed on the untouched audit commit. Both passing calibrations had null stall durations. An absolute path to a checkout executable pins it to the originating host and skips placement. Project-relative probe paths restore the intended process measurements. The eight checks include the Warden stopping the stalled probe and leaving the quiet one running.

Additional controls rejected a prior pass contradicted while a verifier held its citation and a selection whose displayed costs changed after lookup. Replay reads the current history directly. A fresh verifier receives its own pinned index and history. If the two histories differ it cannot start under the old identity. A stable selection plus replay needs one index read. The replay key includes the built-in directions and the supplied schema. Late changes to external role configuration are outside this comparison.

The final focused run used `55dd4e201` with the report in progress. All six scenarios below passed together, including all three earlier failures. The 97 checks include 30 for delivery policy, 19 for the blocked repair and 8 for fleet stall detection. This was a targeted rerun. The full suite has not been rerun on that revision. Preflight, the focused PostgreSQL and engine controls, and the reporter and Journey harness tests passed.

The original private reports are on Vermissian under `~/.local/state/orrery-direct/evidence-ledger-ae8faae2a/lead/`. Compare `journeys.3BXTRXMM/` with `journeys.TLGt7XoD/`. See `baseline-stall.log`, `held-red.log`, `stale-red.log`, `history-red.log`, `ledger-controls.log` and `ledger-preflight.log` for the controls.

Run from the rebuild checkout in the development shell. Keep the Journey output directory private.

```sh
just preflight ae8faae2a
go test -run '^Test(LinkedBaseline|TaskClaimNames|EarlierAttempt|LatestAttempt|ReleaseStepCarries|ProofAnswer|ProofSelection|AssessmentFinds|CommandAssessment|ClaimsShare|ClaimNames)' ./cmd/orreryd ./internal/store ./internal/enginehost ./scripts/proofproject
export ORRERY_JOURNEY_OUTPUT="$(mktemp -d)"
ORRERY_JOURNEY_PROOF=all go test -timeout 20m -parallel=3 -v -count=1 \
  -run '^TestJourneys$/^(delivery-mixed|delivery-mixed-corrected|delivery-policy|repair-blocked|delivery-mixed-zero|fleet-stall)$' \
  ./internal/journeys/suite
```

Read the per-case JSON reports. Sum `timing.attempts` for starts. Count `gate-observer` events by `recipe-discovery`, `recipe-run` and `package-gate`. Count `go-tests` events separately and count commands issued by verifiers only at start. One discovery inspects inputs. It need not execute a test.
