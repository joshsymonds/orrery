# Commissioning the shared release queue

19 December 2026 · [Plan](../../plans/commissioning.md) · [Earlier baseline](one-controller.md) · [Accounting](accounting.md)

## Method

Start in the development shell on Vermissian with an empty temporary PostgreSQL cluster for each world. Use the ordinary controller, owner device, fleet joins, process admission, Git and private publication. Only the model peers follow deterministic scripts. Each project starts at its broken revision. No fixture inserts progress into the delivery ledger. The witnesses check the results outside the participant sessions.

Run `scripts/test-journeys prove private-delivery` for the six existing controls. At `53e6609ca` all passed with the same process budgets as the [cutover](one-controller.md). Ordinary delivery took 17.99 seconds and 72,121 prompt bytes. It started a Director, planner, implementer and independent verifier once each. The Director handled two turns. The specialist added one start. One competing push required six starts and two required eight. Each moved target required another integration and independent review. The broken merge stopped publication and the interrupted review required one replacement.

An isolated run measures prompt bytes at the participant boundary. Only the usage ledger can report recorded token and cache counters. These timings include setup, teardown and concurrent activity. Neither timing nor byte totals decide correctness. No live Change, provider comparison or fleet rollout took place.

## Representative Journeys

Run `scripts/test-journeys prove commissioning` in a clean checkout. The four worlds passed together at `b80470526` with Go parallelism four alongside the repository gate. For each private JSON report, count `peer` events at phase `start` by kind, and count `gate-observer` proof events by name. Command counts include reads by the participants. Gates, recipe runs and discoveries count separate command families observed by the fixture. A recipe can run a Go test internally, so do not add those tests to recipe runs as additional launches.

| World | Checks | Starts | Turns | Bytes | Peer commands | Discoveries | Recipes | Package gates | Seconds |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| CLI release with restart | 21 | 15 | 16 | 193,443 | 122 | 71 | 11 | 3 | 37.11 |
| PostgreSQL correction | 16 | 4 | 5 | 71,391 | 62 | 20 | 4 | 1 | 21.36 |
| Overlapping Changes | 16 | 9 | 10 | 151,201 | 111 | 44 | 8 | 3 | 30.76 |
| Grouped Changes | 17 | 9 | 10 | 149,128 | 110 | 44 | 8 | 4 | 30.09 |

**CLI.** The Director, planner, implementer and test parsimony specialist each started once. Eleven independent verifier processes consumed 130,791 prompt bytes. They made seven assessments, three claim judgments and one release review. The [budget](../../../internal/journeys/suite/commission_budget_test.go) ties each observation to its own attempt. The eleven physical recipe launches covered the baseline, two task checks, witness and candidate, then two checks each at integration, release and fulfillment. The direct runs established reproduction, failure and correction. Whole-module coverage at the Plan base and at integration, plus one changed-package gate, account for the three package gates. This is still expensive. Assess the applicability of measurements across stages and profile the 71 discoveries before promising a reduction.

The controller died after the pin push. Its surviving holder had to finish before the postcondition check. An independent observer checked the signed tag, the single pin commit, escaped output on the controller and worker installations, and fulfillment. This exercises isolated installation and a surviving holder. Lost push responses are covered at the interpreter boundary.

**PostgreSQL.** The same four roles as ordinary delivery measured the query while another reader held a snapshot over 131,200 application rows. Shared block accesses were 131,650 at baseline, 131,653 after the first repair, four after the indexed correction and four on independent review. The first repair returned the correct value but retained the scan. The fixture checks the plan and work as well as output. It demonstrates concurrency with a reader, without simulating sustained load. The project service selects from a separate database created from `template0` with a read-only login. The disposable cluster trusts local connections.

**Overlap.** A Director, two planners, two implementers, two independent reviewers and an integrator used eight starts before the Shipper was connected. One additional read-only Shipper decision used 1,946 bytes, down from 2,391 before the compact queue index at `06b252f25`. The other writer was still active. The decision let the first Change ship and the second integrated against that new main. An extra metadata judge caused the work assertion to fail during integration. The Shipper now corrects invalid answers in-session and the store revalidates the choice. No extra judgment is needed to publish each effect.

**Group.** The Shipper requested a wait for the second contribution, then chose both. The Journey observes that request and the arrival. Separate controller tests check persistence and reopening of waits. Its two decisions used 4,100 prompt bytes together. Two independent reviewers inspected the combined candidate. The Journey requires one publication, both members' release records and interaction evidence for both Requirements on the same revision. Grouping exchanged the integrator start for another Shipper decision, held total starts at nine, added one gate and avoided a second release. This one sample cannot show a speed advantage.

## What can be shared

Run `go test -count=1 -run 'Test(SelectedPeerChecks|SelectedPeerAssessment|SelectedPeerFailure|WithdrawnPeerRecovery|ProofMeasurementAcrossCheckouts)$' ./cmd/orreryd ./internal/enginehost`. The PostgreSQL daemon tests use controlled placement and execution to offer two compatible receivers the same measurement. A single launch and observation suffice, even across a reopen. Each receiver keeps its own assessment and citations. Changed inputs and independent sampling still require their own run. A failed review informs subsequent selection without granting evidence. Withdrawal reopens only affected settlements.

Separate real reporter discoveries in two Git worktrees at the same commit produced equal physical measurements and distinct authority seals. The overlapping writers in the private Journey produced different inputs. They required eight recipe runs both before and after sharing. The controlled saving from two launches to one does not predict a saving on Magnum.

## Release authority

The separate-release Journey tests one ready Change while the other is approaching. The first publishes before the second returns. Additional grouped recovery tests use real Git and PostgreSQL with controlled participants and command receipts. `go test -count=1 -run '^TestShipp' ./internal/interpret ./internal/store ./internal/enginehost` covers shared destinations, selection, waits, owner instructions, changed authority, publication and resumption. A combined candidate needs separate contribution gates. A rejected contribution must be isolated before the survivor can publish. A restarted publisher reconciles a missing push response using containment and checks the tag separately. A queued update alone grants no evidence of a running build.

### Why two Done gates remain

[The physical count test](../../../internal/interpret/shipper_gatecount_test.go) executed a shell command through the check service and grant broker on a real combined Git commit. It substituted the detached holder. Two Changes with identical policy and command wrote two execution markers. Two Changes with different inputs also wrote two. Giving the second Change only the publisher's receipt fails the [receipt check](../../../internal/store/ordinarymerge.go). Command equality cannot establish equivalent effects, inputs or sampling requirements. Sharing this work would require a physical measurement that both independent admissions can reference. The peer measurement saving above does not apply here.

### Recovery and timing

Before the first launch, an expired priority instruction can invalidate the choice. Treating that expiry as a change respects the owner's specified lifetime and can cost a new review. The timing choice is consumed once the effect lands. Even if its response is lost, a new direction cannot undo a push observed at the authorized destination. The tests distinguish observation from authorization for a new launch.

A paused member still fences a partially published group. A peer closed or replanned after a confirmed push leaves the remaining group free to finish, without receiving credit for later steps. An active member keeps the target while checking postconditions. A paused member alone releases it after the last receipt. A third Change that touches two independent targets cannot displace either group merely by observing both.

The [lost peer tests](../../../internal/interpret/shipper_lost_peer_test.go) interrupt the push, then close or replan a peer. When the destination contains the candidate, the publisher reconciles the push and checks the tag separately. Otherwise the group returns for a fresh choice. The [departing publisher tests](../../../internal/interpret/shipper_survivor_test.go) cover the opposite direction. A member with matching receipts can seek exclusive selection to finish. A missing receipt or changed candidate needs explicit reconciliation before another effect. A resume followed by a close used to hide an in-flight push or tag from the previous attempt. The group now checks the original attempts through the replan before yielding the target.

After the review fixes, all 70 commissioning checks passed together at `d5e828681`. Process, turn and participant command counts matched the table. Prompt totals matched except for the CLI world at 193,380 bytes. The final change at `4f1c375e0` concerns an interrupted publisher that resumes and then leaves. Reproduce the additional race separately with `go test -race -count=1 -run '^TestShipperDepartedPublisherUnsettledEffect$' ./internal/interpret` in the development shell.

## Queue read cost

The first query-count test saw thirteen reads for twelve Changes. The [regression](../../../internal/store/shipper_queue_test.go) requires a single SQL statement, including steps and instructions. Run `go test -count=1 -v -tags measure -run '^TestMeasureShippingQueue$' ./internal/store` to inspect the query plan separately. At `06b252f25`, PostgreSQL reported 170 shared buffer hits and 0.480 ms with no added history. With 4,096 ordinary decisions per Change, 49,152 extra rows in total, it used the decision index and reported 207 hits and 0.494 ms. The sample measures execution of the queue read on a warm database. It excludes planning, transaction wait and the rest of a publication write. More simultaneous open Changes also increase the amount of data returned.

## Remaining evidence

No comparative evaluator or automatic experiment ran. Keep the [accounting audit](accounting.md) beside the agreement, actual assignment, correction and release records when collecting the first cases. A bounded Magnum slice can supply a real case once the owner resumes live delivery. It still needs a named executable witness, explicit publication authority and a check of the actual destinations.
