# Member admission during proof work

17 December 2026 · [Delivery Phase 1](../../plans/delivery.md#phase-1--prune-the-pipeline-and-resume-ordinary-work) · [Warden decision](../../decisions/0007-warden.md) · [Deletion audit](deletion-audit.md)

**One withdrawn request could delay an unrelated command by a retry interval.** On `21a0c15dd`, if the only row answered in a partial ruling disappeared during review, the [broker](../../../internal/grants/member.go) rejected the token. The [member Warden](../../../internal/enginehost/memberwarden.go) returned before waking for the untouched rows. With no other wake, the next opportunity was a five-second retry.

The broker now distinguishes obsolete tokens from invalid answers on live offers. It still rejects the former, applies valid current decisions and checks placement under lock. Warden continues a partial page immediately when only stale tokens failed. A live invalid decision still reports failure even in a mixed batch. Interrupted steps retain their retry. No placement, scheduling, ownership or proof execution rules changed.

## Private comparison

[TestMemberAdmissionDuringProof](../../../internal/enginehost/member_responsiveness_test.go) uses a disposable store and Git checkout on Vermissian. A [ProofPhysical fixture](../../../internal/enginehost/proofbroker_test.go) holds one of two gate members on `origin` at a scripted holder barrier. The test holds the other member. The broker samples are synthetic (four CPUs and 8 GiB available). Two independent active sessions on the registered member `local` submit one-core estimates through `CommandRuns.StartEstimated`. Both see `awaiting Warden`. Attaching the wake listener after both queue makes one reproducible batch.

1. The first read-only step sees both rows. Withdraw `c1`, then approve only the old row 1. No attempt starts. The base fails with `untouched request c2 delayed behind stale offer by retry timer 5s`.
2. The same `c2` token moves from row 2 to row 1. Interrupt step 2 with an otherwise valid approval. Nothing reaches the broker. Fire the recovery timer and approve on step 3.
3. The wait changes to `members`. Neither request has an attempt. Free the spare member. The existing command executor launches a real local shell once. It returns `interactive`, exits 0 and records success while the original proof grant is still active. Release the proof barrier and require a retained observation and one proof launch.

### Measurements

One base replay and three candidate runs with identical assertions. The test advances requested timers by channel, so **the saved interval is a timer request**. The wall times below exclude sleeping through those timers. They do not establish a production speedup.

| Observation | Base | Candidate runs in order |
|---|---:|---:|
| Retry after stale answer | 5 s | none in all three |
| Retry after interrupted answer | 5 s | 5 s each |
| Interactive acknowledgement, ms | 4.47 | 5.06, 4.29, 5.36 |
| Queue notification to Warden approval, ms | 10.49 | 12.18, 13.42, 12.63 |
| Broker arrival to grant, ms | 15 | 17, 64, 19 |
| Start of Free to running event, ms | 8.91 | 8.82, 8.17, 10.85 |
| Recorded process run, µs | 10114 | 10869, 9808, 10323 |
| Shell CPU sample, ns | 764651 | 827258, 722682, 785982 |
| Shell high-water RSS, kB | 3824 | 3804, 3752, 3764 |

These intervals overlap. Acknowledgement ends when the submission call returns its ID. The approval interval includes the test withdrawing the first command. The process ledger’s arrival-to-grant interval includes the pool hold and checks before Free. The 64 ms sample is unexplained. The shell reads its own Linux `schedstat` and `VmHWM` before exit. These exclude later work and give no fleet-wide or proof cost. The unscoped holder’s feedback contained only the attempt ID in its readings.

All four cases used three scripted Warden starts (including the interruption), three `CommandDemands` reads, zero individual `CommandDemand` reads and three `ListRunRulings` reads with the proof active. These are selected store calls. No redundant query or unsafe launch was demonstrated.

### Example identities

The ordinary queue links the command outcome to its attempt. There is no separate journal result ID here. Both examples used proof request `request-overlap`, Warden steps `step-1` through `step-3`, process row 1 and command attempt `c2/1` with `FLEET_OUTCOME_SUCCEEDED`.

| Identity | Base | First candidate |
|---|---|---|
| Proof grant | `K42DSSD55YCM5WC5O6PYQA57BE` | `QRM3QPBLKABJFHDKDIOVA7COHZ` |
| Proof attempt | `peb6faaa82e36eee3de61ef801654af58` | `pc4062de0b70750f624954d61d85f6d56` |
| Withdrawn c1 offer | `BR5S6WRUUNVTCP77VTZIRRTLM4` | `KCXFZO3ENFJFWXCQAQWWN5O2OE` |
| Interactive c2 offer | `Q5SZF4KYFWWWV6HIBAYHV5YL5S` | `UG7OKGC6OCBQZLYKRBSUDBIYVH` |
| Held spare | `m1` | `m2` |
| c2 grant | `XP43F2QN2QOIIWGH6NDXWODIMC` | `DWDF5NZZF3INANFGJYHKVCKMU3` |

## Reproduce

In the candidate worktree on Vermissian, use the same focused test environment. The fixture runs in the Go test process with a private local holder. The remote restart cases use their own controller and agent fixtures.

```sh
scripts/in-devenv -c 'export GOMAXPROCS=2 GOFLAGS="-p=2 -trimpath -tags=sqlite_preupdate_hook,libsqlite3"
go test -count=1 -timeout=2m -v -run "^(TestMember.*|TestAfterRelease|TestRemoteGrant.*|TestHeldMemberIsNotGrantedUntilFreed|TestRestoreAsksNoHostAndTheWatchEndsTheGrantOnceItsHostAnswers|TestProofBrokerPlacement|TestLocalRulings|TestRemoteRestart)$" \
  ./internal/grants ./internal/enginehost ./cmd/orreryd'
```

For the original stale-answer comparison, use the tests at `c276cc0d7` and replace only the two production files with their base versions using a temporary Go overlay. Expect the single timer assertion to fail. For the candidate omit the overlay and run the same test with `-count=3`.

```sh
python3 - <<'PY'
import json, pathlib, subprocess, tempfile
root = pathlib.Path.cwd()
base = '21a0c15dded4d6188a9e26dd34aab43b351ec7c0'
with tempfile.TemporaryDirectory(dir=root) as d:
    replace = {}
    for f in ['internal/grants/member.go', 'internal/enginehost/memberwarden.go']:
        path = pathlib.Path(d, pathlib.Path(f).name)
        path.write_bytes(subprocess.check_output(['git','show',base+':'+f]))
        replace[str(root/f)] = str(path)
    overlay = pathlib.Path(d, 'overlay.json')
    overlay.write_text(json.dumps({'Replace':replace}))
    raise SystemExit(subprocess.call(['scripts/in-devenv', '-c',
        'export GOMAXPROCS=2 GOFLAGS="-p=2 -trimpath -tags=sqlite_preupdate_hook,libsqlite3"; go test -overlay="$1" -count=1 -timeout=30s -v -run "^TestMemberAdmissionDuringProof$" ./internal/enginehost','bash',str(overlay)]))
PY
```

## Follow-up on rejected answers

On `c276cc0d7`, the step loop already returned validation failures to the same session. A fresh member step lost them. The [focused tests](../../../internal/enginehost/memberwarden_test.go) on Vermissian observed `member correction delayed by retry timer 5s` for an empty completed answer, a failed return check and a broker refusal. The [full stale page](../../../internal/enginehost/member_batch_test.go) already passed on that base. These fixtures script steps and broker responses and observe timer requests directly.

The broker now identifies the first rejected live decision by position in the submitted batch. Warden matches its private token to the current page before showing the rejected choice and place. A validation failure for the whole page applies only to the same ordered offers. The feedback fits the existing page header budget. An interruption still schedules recovery.

All 29 focused tests passed on the candidate. In the mixed batch, the rejected offer moved from row 2 to row 1. The first fix repeated the correction after renumbering. The final run showed two starts through the repeated rejection, zero timer requests and zero further starts until a fresh member wake. That wake delivered the corrected wait on the remaining token. A full page of stale tokens also took two starts, including the next page's single live offer.

The private proof replay still recorded `Warden step-2 interrupted, retry=5s`, then `request=c2 wait=members held=m2`. After release, attempt `c2/1` succeeded while the proof grant remained active. The three steps used three grouped demand reads and zero individual reads. No live provider or fleet was involved.

Run the focused cases in the candidate worktree with

```sh
bash scripts/in-devenv -c 'export GOMAXPROCS=2 GOFLAGS="-p=2 -trimpath -tags=sqlite_preupdate_hook,libsqlite3"
go test -count=1 -timeout=2m -v -run "^(TestMember.*|TestAfterRelease|TestLocalRulings|TestStepLoopReturnCheck.*)$" ./internal/grants ./internal/enginehost'
```

## Second review of rejected answers

On Vermissian, the [quiet command and alternating answers](../../../internal/enginehost/memberwarden_test.go), [page boundary](../../../internal/enginehost/member_batch_test.go) and [broker causes](../../../internal/grants/member_test.go) reproduced both findings on `c504489d3`. The same focused command above runs these cases with disposable storage and scripted replies. These captures compare that base with the accompanying fix.

| Scenario | Base | With the fix |
|---|---|---|
| One live command, two empty answers, no injected wake | Monitor and board showed `awaiting Warden`. The queued command result had no reason. | All three showed `Warden answer rejected after correction: return at least one ruling`. Two starts, zero timers, no owner notification. |
| Empty answer and unknown row alternating, then a valid wait to end the script | `starts=5 timers=0 decisions=1` | Two starts, zero timers, zero decisions. |
| A full rejected page followed by one unseen offer | `starts=2 timers=0`. The last offer never appeared. | Three starts including the last offer's own wait, zero retry timers. |
| Missing release condition, remote-only request and a private candidate differing from the origin | All three returned `invalid Warden member decision`. | Each names its cause. The correction follows a renumbered offer without showing private fields. |

The comparison uses the ordered tokens still outstanding after a shown correction. A changed rejection alone leaves the page stalled. The broker keeps the explanation on the live review, separate from the wait checked by host admission. The drive skips those offers while it handles later rows. This verifies visibility and bounded work on a quiet queue. It does not predict when a model will act or how long a live command will wait.

## Other checks and live follow-up

* [TestMemberPinsSmallerWorker](../../../internal/grants/broker_place_test.go) changes an endpoint behind the same public machine name. Only a fresh token grants the new address. [TestMemberDecision and TestMemberReconnectRefreshesOffer](../../../internal/grants/member_test.go) cover invalid live choices alongside stale ones, and a detached wait losing its old token.
* [Remote grant watches](../../../internal/grants/broker_remote_watch_test.go) keep the reservation while the host is silent. Another free member can be granted. [TestRemoteGrants](../../../cmd/orreryd/remote_grants_test.go) and [TestRemoteRestart](../../../cmd/orreryd/remote_restart_test.go) exercise private relays and holders across restart. An offline agent leaves both steps open. After reconnect the surviving holder completes and the missing holder fails, with one launch per step.
* [TestMemberWardenBurst](../../../internal/enginehost/member_batch_test.go) still takes two grouped reads for 45 then 39 offers, with zero individual demand reads. The audit’s 84 individual lookups predate this base.

For an authorized live Change, retain the member and build identities, request and offer IDs, Warden steps and outcomes, waits and timestamps through grant, actual destination, attempt, execution readings and final result. Time an unrelated interactive acknowledgement through the real client during representative proof load. Separate model duration, database waits, queue time, execution and proof collection. Verify current holds and budgets, release postconditions and each member’s update state. Live responsiveness, total query cost, provider calls, time to first writer and acceptance, reviewer outcomes and recovery without owner intervention remain unknown.

## Concurrent work on v0.86.509 · 18 December

Two real fleet requests ran the controlled [fulfillment measurement](../../proof-replay.md#measuring-fulfillment-at-project-size) and [moving-target rehearsal](../../../internal/interpret/release_overlap_test.go) together after the rollout. Both ran on Vermissian, so the process timestamps use the same clock. This exercise adds a live admission and contention observation to the earlier isolated tests. Each job had exactly one physical attempt.

| Request | Before launch | Launch to finish | Observed CPU-s | Peak memory, bytes |
|---|---:|---:|---:|---:|
| c81 · 68 proof obligations and independent writes | 17.867 s | 40.012 s | 29.109 | 1,220,015,104 |
| c82 · two releases racing to push | 30.350 s | 10.976 s | 10.998 | 1,021,345,792 |

The first collection took 25.413 s. Its end was timestamped as the test printed the result. Subtracting measured elapsed time places the start about 3.396 s before c82 entered its script. The second script ran for 10.713 s and finished about 11.304 s before collection ended. Two reviewed branches reached the same private main. One stale push failed, one merge preserved both tips and the third push succeeded. No fourth push or third review ran.

The first collection issued 400,692 statements including 544 concurrent client receipts. The unchanged wake issued 17,216 and left the launch count at 68. The private receipt writer measured 7.9 ms median, 32.1 ms p99 and 45.8 ms maximum. A separate installed CLI Plan read returned the expected revision and both claim assignments in 15.7 ms during c81 setup, before proof collection began.

The deployed scheduler admitted two real commands. The PostgreSQL store and Git destination inside those commands were private and the review replies were scripted. The real CLI observation covers setup only. Neither receipt latency nor the small CLI read explains the 30.350 s until the second launch. Measure the live delivery and unrelated work separately before drawing a conclusion about responsiveness.
