# When a correction introduces a second finding

The private project has two output promises. The program must print exactly `hello` followed by a newline, and must write nothing to standard error. Its terminal reviewer builds the program and checks both streams. A separate observer checks the actual revisions.

| Revision | Standard output | Standard error | Decision |
|---|---|---|---|
| T1 alone | `hello` | empty | Passes |
| T2 alone | Original greeting | empty | Preserves the base |
| T1 and T2 | `ready` then `hello` | empty | Combined review finds the extra line. A separate verifier confirms it. |
| First correction | `hello` | `ready` | The first finding closes. A release review is interrupted. The resumed reviewer refuses the unchanged candidate for the second defect. |
| Second correction | `hello` | empty | New review and independent assessment approve this revision. Private publication and combined fulfillment follow. |

All four contributions and their four merges passed their package gates. A gate cannot detect every interaction. The observer reads the first finding and its closure in the Change ledger, and the second finding in the refused release review. Each record names the revision it concerns. The unanswered review remains recorded without approval. No new ledger was introduced.

## Evidence and limits

Run `scripts/in-devenv -c 'scripts/test-journeys prove delivery-correction-regression'`. The first integrated run at `b817b0116` passed 18 assertions. Follow-up controls require exact work, proof reads and the owner transcript as well. The private case interrupts the node and daemon while a reviewer is held before answering. It does not inject an answer into a dead process.

The scripted Planner takes four turns to assign the pair, assign each correction and resume the interrupted release. Four Engineer starts produce four commits. Of four terminal reviewer starts, one was lost before observing the streams. Three Verifier starts cover confirmation, closure and independent integrated review. One Director process receives the proposal, three release notices and the fulfillment request. The Planner's resume work and three notices are visible costs. No Warden or owner action is needed.

The 25 Go test invocations comprise eight helper captures (before and after each contribution), eight gates, four reproductions on the original base, four release and fulfillment recipe runs and one checkout test. The eight gate revisions must be distinct. The restart repeats no capture. A separate observer builds and executes the revisions. The participants are deterministic. The trial does not measure how often a live reviewer would find the defects.

The first fixture failed on the base, which made it impossible to show the second contribution passing alone. The revised fixture retains the change's assertion as an overlay and the passing base test. The next failure exposed the Planner's responsibility to resume the interrupted release. A mutated verdict also caught a false positive for a lost review receiving credit.

## Late answers

At `26e1ddf15` two additional PostgreSQL tests deliver an old approval after an interruption and after a same-attempt change of candidate. They exercise the store and the release decision, including the real attempt and generation identities. Removing either identity caused the corresponding control to fail. The tests reproduce the release record write at the store boundary. They do not transport a late model response through a live service.

A separate store test exposed a defect when the completion of a finished gap review rerun was delivered again. The obsolete verdict could erase the later confirmed finding and its closure. At `7ef6c7791` only a running rerun can replace those records. A legitimate new rerun still replaces the previous reviewer's verdict under the existing rules. We did not observe the duplicate write in a running controller.

## Independent review

At `2abe55424`, running `go test -count=1 -run '^TestRegressionSelected$' ./internal/journeys/suite` in the development shell fails on four absent checks. At `1d5dfae86` the integrated proof passed 22 assertions including exact work by role, verification, proof reads and the device conversation. It measured 16 starts, 20 prompts, 182,465 input bytes, 90 participant commands, 20 discoveries and 24.96 seconds. No clock or byte threshold governs acceptance.

Fable found that the history observer took the release revision from the approval event. The Director already checked the private remote, but the two observations were not independent. At `fc6a0f6ea` the history observer reads both private refs directly. The stale publication control changes only the released revision. The two records suffice for attribution here because the owner reads each failure against its own commit, sees the first closure and can distinguish the lost, refused and passed reviews. A shared finding ID and a second explicit ledger closure remain outside this demonstration.

At `f70a03899` all 22 assertions passed with independent remote observation, alongside 13 focused tests. The interrupted review, correction and fulfillment used 16 starts, 20 prompts, 182,467 input bytes, 90 participant commands and 20 discoveries. Of 25 Go test invocations, eight were package gates. The scenario took 35.37 seconds while other work was running.
