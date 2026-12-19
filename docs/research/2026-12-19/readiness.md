# What an ordinary private delivery proves after the first parallel increment

19 December 2026 · [Readiness plan](../../plans/readiness.md) · [Assignment](../../plans/readiness-parallel.md) · [Earlier comparison](private-delivery.md#main-moves-during-review)

In the [earlier comparison](target-runs.csv), the integrator submitted the merge check itself. Removing the invocation while leaving the request in the integrator's return still reached the second reviewer. The observer refused that run. The new controller now has to show the admitted result itself. The integrator makes the merge and requests the selected gates. The controller runs them and presents their receipts to the independent reviewer. The normal controller still uses the existing path.

## Measurements

Measured at `912d515fc` with `scripts/test-journeys prove private-delivery`.

| Case | Checks | Starts / prompts | Prompt bytes | Peer commands | Gates | Discoveries / recipe runs | Go tests |
|---|---:|---:|---:|---:|---:|---:|---:|
| Stable | 27 | 4 / 5 | 86,443 | 62 | 1 | 24 / 4 | 9 |
| Specialist | 29 | 5 / 6 | 107,524 | 67 | 4 | 24 / 4 | 12 |
| Clean merge | 25 | 6 / 7 | 115,304 | 91 | 2 | 34 / 6 | 12 |
| Failed merge | 24 | 5 / 6 | 91,975 | 43 | 2 | 10 / 2 | 7 |

The [recorded comparison](readiness-runs.csv) passed 105 assertions across four worlds in 25 seconds on Vermissian, including the shared build. The focused unit checks ran separately before these cases. Each world recorded one initial owner acceptance and zero subsequent owner interventions. The worlds used fixture admission. None exercised an actual Warden ruling or measured Warden model cost. Each case has its own migrated PostgreSQL database, origin, controller, CLI and participants. Run `scripts/test-journeys prove private-delivery` in the development shell on a clean checkout. Read `comparison.jsonl` in the printed directory as described in [Journeys](../../journeys.md#read-the-work-counts). Check each verdict, the empty ambiguity list, the revision, the observed gates and the counts by role. The scripted peers do no provider inference. Prompt bytes measure input volume. Neither cache hits nor billed tokens can be inferred from them. The counts describe the fixtures and impose no limit on recovery.

* Stable delivery uses a Director, planner, implementer and independent verifier. The Director returns for the combined judgment. The three direct Go observations establish the original failure, the delivered behavior and the new tests on the original code. There is one package check, four recipe runs and a check in a fresh published checkout.
* The specialist case loads the repository's real test parsimony reviewer, role text and seven assertions into a disposable CLI project. The Plan's baseline fails the original test. A changed-package check runs on the task. The integrated candidate runs both the module and changed-package checks. Four reports are independently read through the runs API, including the sample attribution. Both integration checks reach the CLI package in this tiny module. The specialist sees cost lines. The integrated verifier receives the parsimony duty again without those lines. The latter cannot substantiate an independent cost judgment from the same inputs. The project has no historical CPU baseline.
* Clean movement adds an integrator and a second independent reviewer. The package gate on the merge and fresh claim observations protect the combined result. Compared with the earlier run the clean case uses 91 peer commands in place of 92 and the failing case uses 43 in place of 44. Both savings come from removing the integrator’s gate submission. Two package checks still run across the two revisions.
* The failing neighbor case runs both gates. The second fails a real test. The Director receives the cause. The neighbor remains on main, with no private publication or fulfillment. This stops at recovery handoff. It does not demonstrate the subsequent repair.

## Where the context goes

The [per-role counts](readiness-roles.csv) sum to the observed peer totals for each case. For stable delivery the planner receives 57,798 of 86,443 prompt bytes (67%). The Director’s two prompts total just 790 bytes, but the 29 replies to its commands add 85,340 bytes. The three assessment pages account for 38,158 of those reply bytes. Counting them again would overstate the work.

The specialist adds 10,748 prompt bytes directly. The verifier’s prompt also grows by 9,958 bytes. Together these account for 20,706 of the 21,081 extra prompt bytes in the specialist case. The project and checks also changed, so attributing the entire increase to one role would be misleading.

## What review changed

Fable reviewed the combined increment and then the corrections. The follow-up found two more issues, both reproduced and covered below.

* A gate request cannot be reinterpreted as a completed check when the controller restarts with a different mode. The durable check binds the assignment, revision, command and authorization. Review and release rederive that evidence. An uncertain holder, changed policy, revoked authority, unadmitted or contradictory result cannot supply a pass.
* The private merge gate needs a directly verifiable checkout. The scheduler cannot offer a project runner that copies it elsewhere. Remote-only placement stops before requesting a grant. Held and subsequently authorized attempts may clean ignored output in the registered disposable worktree. The launch check still rejects unrelated modifications or a changed HEAD. This checks launch conditions and provides no filesystem isolation after launch.
* The failure includes labeled command tails. The movement checks count Director turns and inspect the settled conversation. Mutation tests add a second prompt and a duplicate notice. Both a development specialist run and a later stable run saw an extra 742-byte Director prompt. A PostgreSQL regression showed the dispatcher could offer another fulfillment turn in the gap between two assessment reads. The private controller now leaves that notice owed during the working turn. A read serves it. Fable’s follow-up review found that a question left unread would otherwise wait for an unrelated wake. After the turn commits, the controller checks existing receipts and signals the dispatcher once per batch. A regression runs the real caller event loop against PostgreSQL and observes exactly one delivery to the Director without external activity. The recorded byte counts alone cannot identify which event caused either earlier prompt. The conversation watch observes owed work at settlement. It cannot exclude an event created after the observation.
* The private pack keeps tagged tests separate from default interpreter tests. Missing controls, missing reports or unattributed peer work fail the comparison. Only the gate observer counts launches. Missing observations give an unknown result. Other facts, Warden rulings and unknown event kinds have separate fields.
* A second regression reproduced an abbreviated Git ID passing the integrator’s return check and then failing selection. The private step now requests the complete ID while the integrator can still correct it. The same return with the full ID passes.

## Repository test costs

The broad race run at `70c278914` flagged two of 151 measured packages above twice their [advisory CPU baselines](../../../testdata/test-budget.json). The CLI package used 63 CPU seconds against 14.9 and the daemon used 535 against 48.7. This measures the whole test package. There was no paired measurement of the original checkout under the same conditions. Neither number estimates incremental cost or the cost of a delivery.

That run caught a project-specific budget line in Go source and a missing fixture reader. The budget reporter now lives in the private project fixture. A change to either the reviewer file or the project declaration selects the Journeys policy input check. The broad run used the default controller. The private controller was exercised separately.

## Still open

Measure why the stable path still discovers recipes 24 times. Trace gate resolution and agreement reads through settlement, review and each publication step before changing reuse. Measure database work. Challenge repeated movement during admission, an interrupted publication, refusal through correction, a representative slow PostgreSQL query and overlapping Changes. The test project still lacks the full proof stages and the five private effects for main, tag, pin, controller and fleet. Require real evaluation and member-by-member rollout evidence before recommending cutover.
