# Implement the complete v1 software delivery backend

Starting revision: `dc7b904efbd33ef52c1c6c66351af1aeabbb7324`. Branch: `delivery/backend-v1`.
This is a resumable engineering brief, not a native Codex goal, scheduler, or source of product state.

Read [the agreed design](docs/delivery.md), its state, interfaces and evidence documents and the
[acceptance journeys](docs/delivery/journeys.md). The goal is a working backend from manually authorized commission
through observed Delivered and subsequent silence. Deliver the actual operator/model operations, typed protobuf APIs,
owner reads and history, PostgreSQL persistence, scoped execution and notifications, independent Review, authorized
publication and reconciliation, recovery and knowledge retrieval. Keep the existing harness working. Exclude UI work
apart from generated clients, autonomous fleet scheduling and continuous maintenance. No deployment or production
schema change is authorized by this brief.

## Execution

- Write executable black-box journeys first, with happy and adverse cases. Observe failures against absent behavior;
  a build failure or a document alone is not a behavioral red. Establish the public operations and shared interfaces
  before dividing implementation. Keep independent work moving in parallel.
- Use Opus 5.6 engineers and implementers for the build, in isolated worktrees. The implementing team is distinct from
  the role defaults in the product. The integrating assistant owns the journeys, inspects every contribution and test,
  resolves interactions and corrects defects. Keep one integrated candidate. Do not import the removed controller.
- Run project checks from the starting revision on a gate host. Keep checks intact. Exercise real PostgreSQL, process
  and Git effects in private fixtures. Verify compatibility of surviving conversations and steps, and document the
  schema boundary and rehearse the cutover on disposable data before any later release decision.
- After integration, commission independent fresh Fable and Astra reviews of the same exact candidate. Give both the
  specification and access to exercise the software, without the other verdict or the author's diagnosis. Require
  both to judge fulfillment and engineering quality, including adverse cases. Resolve findings, rerun affected checks
  and reassess the final candidate independently. Report evidence, limitations and outstanding owner decisions.

## Resume point

Journey catalog drafted. No executable red, implementation or independent verdict yet. Start with J1: establish the
private controller fixture and first observable failure at the agreed commission boundary. Extend it with J2 and the
adverse cases before writing the corresponding production behavior. Record test names, observed failures, integrated
revisions and remaining gaps as work progresses. Keep this brief out of the product's runtime.

## Implementation log

- Verified native goal active and starting HEAD dc7b904ef. TestDeliveryJ1 reached the private
  controller (then `orreryd`) over sessions.sock with storetest PostgreSQL and a real Git CLI project.
  Authorized Agree returned HTTP 404.
  TestDeliveryJ10Replay also stopped on absent Agree. TestDeliveryJ10NoSelfCommission got 404 instead of
  403 for an unattributed Act. These are entry failures only. Remaining journey assertions still need exercise.
- Private Connect Delivery service on sessions.sock. Agree records an owner revision and separate work and
  publication grants. Act takes a scoped role decision. Inspect reads the durable record. Control changes
  authority or supplies an event. Controller persists typed Design state, notices and decisions atomically
  with replay identity. Local steps have stable execution IDs. Preserve standalone step behavior.
- 342d5ee13 preserved handoff and first controller failures. 078f6686d defined the private proto.
  Opus steps started for store, steps, workspace, publication and tools in delivery-v1-* linked worktrees.
- TMPDIR=/var/tmp go test -count=1 -timeout=2m -run '^TestDeliveryJ' ./internal/integration in devenv
  compiled the peer and ran TestDeliveryJ1 through J12 including J4 and J6 variations. All reached HTTP
  404 at Agree or Act. No later assertion has passed yet. Expand J2 independent Releases, J7 base drift,
  J8 restart, J10 controls, J11 loss before receipt, J12 correction, and silence counters.
- 7ddebfb60 journey baseline. bf018a98f first controller wiring. Reviewed and integrated publication
  (0f60d8e4e), operator and model tools (96844231b), briefs (6a552a565), workspace (a73ba273d).
  These Opus handoffs reported blocked on owned because I omitted the directory slash. Inspected paths
  manually including the tools' docs, protocol and generated-package comment. No check changed.
  Added TestDeliveryJ10Authority. The incomplete controller lacked pending packages, so verified its
  HTTP 404 separately at 7ddebfb60. Brief inspection example omitted required part; all five roles
  failed TestPromptOffersOperationsTheControllerDecodes with the stronger assertion. Fixed, brief tests pass.
- Private gate checkout on gnomon at ~/Personal/orrery.worktrees/delivery-v1-gate/source initialized
  from a local bundle with tags and base, HEAD 96844231b. No broad gate run yet.
- e8d63b400 integrated knowledge. 38e504ab3 adds explicit integration scope after red
  TestCommissionedIntegrationCanRetrieveTheOtherRevision. e6c4db667 projects conditions after red
  TestOwnerSeesStaleReviewWithoutCarryingAcceptance. Focused knowledge, brief, stepmcp passed.
  Gnomon at e6c4db667 passed just proto-lint, proto-breaking and generate with clean tree.
  3f0ab8f59 capture, 45a7524e7 local peer authentication reviewed and integrated. 71f56b3cd fixed
  the test's two arguments for single-argument scopeFlags after just holder-scope-test compile failure.
  holder-scope-test and TestDaemonStaysInItsScope passed under systemd. Focused Serve/Relay and
  caller checks passed. J2 independent Releases also red at 7ddebfb60 (404). Shipper brief overstated
  its destinations before TestShipperSeesOnlyItsDestinations. Both initial grant and narrowed Release
  assertions now pass. Peer step passed owned, earlier package steps had the directory slash issue.
  Store and step support still pending. No end-to-end green or independent reviews yet.
- b9e545a24 gnomon proto-lint, proto-breaking, generation and focused race tests (brief,
  capture, knowledge, peer, publication, workspace) passed. Operator guide 74e96e4c8.
  Step and store Opus work returned with the same owned directory issue, reviewed and integrated
  as e33477e63 and d174f8e41 including private cutover. J1 commissioned render then failed to
  launch the Engineer because step default done was outside its schema. 48d1b2af0 fixed this.
  All 15 TestDelivery integration cases at that revision passed on gnomon, including J1–J12,
  J2IndependentReleases, J10Replay, J10NoSelfCommission and J10Authority. Initial preflight
  at d174f8e41 reported 36 lint issues. Refactored controller and tests. History uses wire names.
- 74f1efada exposed two J7 gaps. Late acceptance lost its historical verdict, and the new base
  variation started from the prior Candidate. Preserved historical conclusion and previous
  Candidate link, reset commissioned revision. Both J7 tests and focused controller lint passed.
  Investigations of holder adoption timing and staging file conflicts in separate worktrees.
  Broad gates, additional adverse coverage and independent reviews still outstanding.
- 31179beb9 just preflight dc7b904ef and just check-changed dc7b904ef passed on gnomon
  (96 packages checked, none above twice baseline). 6626d2629 red on missing second Release
  evidence, assess unknown, retry refused for inconclusive Review and a repeated event handled
  from a stale signal. add0c5004 addressed these. The new J6/J9 both stopped during daemon drain.
  SIGQUIT of private test processes showed delivery.Close waiting for fleet callWrite of a
  prompt whose session had not detached yet. Split cancellation and drain. Focused J6 and J9
  passed, as did the new J4 and J2IndependentReleases. just check at add0c5004 stopped on goconst
  explanation. Fixed. ce8f9727f red on changed operation after rolled-back receipt and separate
  token flag. Reserved the request fingerprint with intent. Focused delivery, capture and
  stepmcp tests and lint pass.
- 07615c445 full gate on gnomon caught missing assess in CLI action matrix and
  TestReadoptAwaitsLateHolder: free session missing after Reconcile. CLI matrix fixed and
  passed. ebbd4acbf exposed out-of-scope diff access, rejection of a commissioned disjoint
  merge and acceptance of edits to imported files. ae12386ef passed all three J2 cases.
- b02b789bb counted one check, five provider launches and five turns in J1 through replay
  and restart. J11Unconfirmed refused recovery despite missing receipt. 3e6005a91 fixed
  this and duplicate retries. d472d493d integrated Opus collision and crash recovery changes
  after review. J1 and both J11 cases passed with locked inspection. 55eb7fe21 exposed missing
  typed outcomes in J4, missing revision/time on the J1 Finding and a bad Blueprint accepted
  by J10Authority. 032e751c1 fixed all three. Focused integration and knowledge passed.
- Actual build handoffs: nine parallel opus-high steps used 14,212 prompt bytes according
  to step_status. First start through last return 1,332 seconds, with the store and step
  contributions last. Eight returned blocked after my directory scope spelling error, one
  passed first round. All nine contributed usable code after manual review. The subsequent
  publication hardening step passed all five checks in 581 seconds, 1,007 prompt bytes.
  These engineering handoffs used the existing Vada harness, then called Orrery. They did
  not exercise the new controller with live models. Scripted journeys establish tool behavior.
  The step API reports no token, cache or subscription measurements here. No owner intervention,
  no production release.
- At ae12386ef flake check passed for x86_64-linux. Android failed one of 1,743 tests on
  a host-qualified ended tag before the independent host response. 5a3d2ae73 added that
  rendezvous and the separate gnomon platform worktree passed just android-test.
  e8fee5c69 J12 reproduced the null sentinel on the first installation and the correction
  on the second, but Delivered accepted an unresolved correction. 996528930 corrected this.
  J2 and J12 passed. Gnomon preflight and just check passed at 996528930 (85.1% coverage).
- 76cd2f3e4 TestCaptureLeavesDesignAvailable failed at the rendezvous. fb077fe95
  preserved a concurrent pause and refused duplicate start, controller -race passed.
  28d6d76fa J6CheckIdentity red when a user-supplied capture ID doubled as a check.
  763f0053a separated check IDs and verified exact origin. All J6 cases and lint passed.
  Integrated candidate submitted for independent review next. Additional adoption race
  investigation in progress. Recheck affected gates and independently reassess after corrections.
- c79c3c795 gnomon preflight, check-changed including Android and nix flake check on
  x86_64-linux passed. just check failed in TestReadoptAwaitsLateHolder
  (the session whose holder answered was not live after reconciliation).
- Independent reviews on that same commit, Astra 356ca0bac23b7d3f4b8c543d817746d0
  and Fable c153365b44932a0bfc7ec5b6627bd951, both required changes to conformance and
  engineering. Astra could read only. Fable also ran local probes. Neither verdict
  is approval. Reassess after corrections. Apply the owner's reminder to both
  implementation and review. Reject invented restrictions. Follow the delivery docs.
- Reds 528f05f3f and 4e864b6f1 covered ended recipients, extra prompts after Delivered,
  replaced installation, target, routing, retry, generation and dirty evidence.
  380a761e9 and ef4ad2a06 corrected notices, authority, target and handoff.
  J6 and J9Decision passed. 998192c72 exposed full reads and duplicate receipts.
  b33e881da isolated scans, retained committed partial work and linked receipts.
  a6a783de3 exposed missing decision history and leaked clean worktrees. 6682b79e9
  preserved past objectives and assessments and removed clean registered worktrees.
  Focused J1, J4, J7NewBase and delivery unit tests passed. OpenDeliveryIDs selects
  only IDs. Review evidence on the real PostgreSQL fixture was 1 kB for 40 records.
- ce9b0b898 integrated index reads and executable verification. J1 and J11 variants
  passed, including replacement. Rejected the Opus sealing design after 009ad9b8b
  showed the observed script saw /proc/self/fd/3 and loss of the installation went
  unreported. e31aad45e observes the actual path and checks both ends of the run.
  Publication tests passed. A transient swap invisible at both endpoints cannot be
  ruled out. No change to the owner's installation or production.
- 1a5e425dc six additional black-box reds. J8 stopped withdrawal, paused facts and crossed
  returns failed. J9 relaunched a ready Engineer and skipped the Implementer's Engineer.
  J6 lacked late grants. f21e4f238 corrected all six. During the fix J9 also caught an
  extra prompt on an early answer, and the unconsumed prompt stalled the early-answer
  peer. Early signals now return inline and later answers reach active askers as notices.
  J8, J9 variants and J6LaterGrant passed. A grant selects an exact accepted Candidate
  and destinations without repeating Review. Owner notices can be acknowledged.
- c11741e85 preflight passed on gnomon. All J tests except J1MalformedAfterFulfillment
  passed under race. Opus 7f74c70ce covered continued prompts, restarts, owner words and
  usage holds. 2321994a1 wired committed authority checks and targeted Design wakes.
  dc0456865 had exposed two reads for one modified Design. At 2321994a1 gnomon
  race-enabled delivery, enginehost and all delivery integration tests passed (38.541s
  integration). cmd/vadad had no tests matching the focused regex.
- 7a64ea8ff J6Specialist and J3ArtifactReference both red at the model tool boundary.
  f3b4aa4ec supported both and c8fe98b6f fixed a role-list refactor compile error.
  b8204bf59 stronger checks found notices with neither question, answer nor summary.
  4d972e7e7 fixed the live account. J4 including all adverse variants, J9AskEngineer
  and J6Specialist passed. The specialist accepted and the commissioning Reviewer
  requested changes. No publication. Specialized help uses a separate read-only
  Reviewer on the same Candidate and has no independent publication authority.
- ff8f06380 integrated 5a412957b. Readoption fault reproduced with the shared fake
  clock advancing past even the responsive holder's deadline. Opus used two clock
  advances at attach barriers, preserved the existing assertions and added checks for
  a second responsive holder. Reported 100 of 100 repeated passes. No production
  readoption changes. Integrated gnomon verification remains due.

### Journey evidence

Each row names the suffix of an executable `TestDelivery` integration test. At 7ddebfb60
the original journeys reached the real service boundary and failed with HTTP 404.
All twelve then passed on gnomon at 48d1b2af0. Later probes below tested the decisions
that the missing service had prevented. All rows use scripted judgments, a private
PostgreSQL database, and disposable local source and destinations.

| Test suffix | Further observed failure or first red | Scope of the green result |
| --- | --- | --- |
| J1 | Missing Engineer launch, then extra prompt after Delivered | One direct repair, five launches and turns, one check, no work after replay and restart |
| J2 | Commissioned merge rejected and foreign edit allowed | Two Changes, independent returns, assembled correction and separate Releases on one host |
| J3 | No Agree endpoint, then reported artifact references refused | Real retained revision, retrospective comparison only |
| J4 | Partial dirty commit absent, assessment overwritten | Done with doubt, blocked, malformed and lost provider cases |
| J5 | No Agree endpoint | Zero exit with no selected tests remains a gap by model judgment |
| J6 | Failed check notice addressed to ended execution | Real command, verdict, retry and routing. No inference about judgment quality |
| J7 | Historical conclusion lost and new base ignored | Changed agreement and software are distinct cases |
| J8 | Return while paused stranded after recipient ended | Transfer, restart, in-flight facts and explicit stop |
| J9 | Old signal reused and ready Engineer restarted | Device and decision signals, reset and connection handling also exercised at step / holder boundaries |
| J10 | No 403 for uncommissioned actor, invalid Blueprint accepted | Replay and refusal on the local controller. Same-user trust limits apply |
| J11 | Failed recovery and wrong revision after installation replaced | Atomic local install and actual observation, no claim about remote rollouts |
| J12 | Closure over unresolved correction | Scripted owner input and private installed executable, no physical device trial |

Additional real engineering handoffs measured from completed step metadata included
seven Opus corrections with 8,887 prompt bytes. The longest was readoption at 2,675 s.
The first two independent reviews used 1,240 prompt bytes each and took 224 s and
765 s in parallel. Those figures exclude controller context, provider cache, tool
results and subscription usage. They are not estimates of tokens or cost.

### Review and correction log

- Independent assessments of b5cce3d239d1ab97415363ee1a786c47e9a7408b against
  dc7b904ef by Astra bf8017153c159f91bd35abfc92e1d569 and Fable
  bc53531dca79fdd3eb5f2ba49d165368 both rejected conformance and engineering.
  The role tool CLI matrix was stale. Corrected it and the withdrawal race.
  Gnomon passed preflight and check-changed against the original base, full check
  and nix flake check at d23f8409c on x86_64-linux. These precede the next changes.
- 87c8034f5 reproduced all eleven new responsibility and accounting failures.
  4b16edc25 fixed the interrupted correction, reassembly, check recipient, revised
  scope, partial publication, comparative evidence, intervention history and
  overlapping Director work. A twice-reproduced shutdown stall in J9QuestionIdentity
  showed Steps.Close waiting for an in-flight holder write on the loop that only
  session detach could unblock. 0a9c268d2 cancels loops before detach and joins
  afterward. All eleven passed in one focused run, 20.868 s.
- Reviewed the remaining two Opus contributions. Integrated retry and role guidance
  at 58cfa9272 and capture provenance, refusal replay and partial output at 331844e5e.
  The checks of workspace dirt and HEAD bracket the command. They cannot detect a
  temporary edit reverted before it exits. A crash before persistence can still
  leave a pending operation. No automatic command replay.
- 2c726637f reproduced Fable's extra commit, no submission, unaddressed block,
  recommission, timeout-only amendment, integration wait, accepted concern and
  late Observation. d72d7c413 passed all eight (14.419 s), delivery package tests
  and focused lint. A recorded Observation on the still-running final turn remains
  historical. It does not reopen the mandate.
- Gnomon race run d72d7c413 found J6 and J7 scripts skipped the newly required Director
  intervention on blocked Engineer. Both now assert the Director handoff before retry
  or amendment. 24445842a added red journeys for repository scope, owner messages and
  explicit retention of accepted work. ea670123e exposed the missing treatment of a
  current unnecessary Change. Focused reruns of both retention cases passed in 8.143 s.
  Plain-text tell, repository scope and both Director interventions passed. An unrelated
  answer sharing an event name appeared in the Engineer view. The new test now passes
  using question identity. Updated both tool example matrices. Tool descriptions took
  7,223 bytes initially, now 5,864 bytes with 283 bytes of instructions under the
  unchanged 6,000 and 1,000 limits. Focused brief, view, role tool and CLI checks pass.
- Remaining engineering limit for assessment: the v1 Design state, bounded captures
  and receipt index are serialized together in PostgreSQL. Large designs increase
  read and write costs. External evidence can be reported by reference. The manual
  owner message path and private local executable installation are documented in
  docs/delivery/operator.md. No hosted publication or deployment exercised.

### Further assessment

- 909e849bd passed gnomon preflight and check-changed against dc7b904ef (171 s),
  full check (85.1% coverage, all 97 package budgets), and seven Nix checks on
  x86_64-linux. Astra cc8cca548e67608aacf91cc037493a7b still rejected conformance
  and engineering. 298ddaa1b reproduced 12 integration failures and the missing
  exit status appearing as False. c7b6cb975 passed these, plus J1 and J9, and
  the race-enabled delivery suite on gnomon (68.412 s integration). Director turns
  now take prose. A Change commission has its own version, independent of a change
  of Engineer. Paused notices and explicit retries retain their subjects.
- 79f7b35ef measured a 50,909-byte Design record after 50,000 bytes of output.
  Store large Observation bodies separately under Design and Observation IDs,
  in the same transaction. Scoped reads and receipt replay retrieve them. Focused
  PostgreSQL tests passed, including output conflict rollback, private cutover
  and restart. Historical metadata and short results still grow with the Design.

### Continuing review and corrections

- 05ab59fff passed gnomon preflight, check-changed from dc7b904ef, full check
  (85.1%, 97 package budgets) and Nix on x86_64-linux. Earlier Fable review
  07473eee72f52af4b9693c3340568ed5 rejected conformance and engineering.
  611dfbd52 exposed seven failures including retention, queued events, transient
  checks, acceptance-only fulfillment and stop. 8ad8a4ebe passed the focused journeys
  in 24.847 s. Documented how to stop and retry a check and retain live work.
- Astra 94af92379403e0d139fd2fb051c299a7 exposed 13 more interaction failures.
  Reproduced in 1bcc9601c. Allow joint evidence across Releases. J2 explicitly waits
  for the missing device result before the existing refusal assertion. 3ea43f2f0
  exposed the Director waking on submission before acceptance. 29 focused journeys
  passed in 64.195 s, including the 13 interactions and J2, J6 and J9. Historical
  owner reports and messages do not reopen work. Record sanitized intent before
  experiments and keep specialist Findings available to the lead Reviewer.
- 2d346f58f reproduced 126,000 bytes of unredacted reported text being reduced to
  65,536 and labelled redacted. Separate masking from command output bounds.
  Focused knowledge and capture tests and delivery lint passed. Repeat broad
  checks and independent reviews on the new integrated revision.

### Recovery and handoff assessment

- Gnomon passed preflight and check-changed (207 s from dc7b904ef), full check
  (84.9%, all 97 package budgets) and seven x86_64-linux Nix checks at 0bff9da97.
  Fable 4ef91338170079f054d53744ed2e8005 on 05ab59fff requested changes.
  e2ad37c28 and 65234a7c1 exposed six more failures. 97adfb9d8 passed the six
  with J8, transient retry and J2IndependentReleases (27.123 s). A replacement
  gets verified commits, a paused submission queues Review, and the Director
  can account for an obsolete wait. Preserve unanswered waits in history.
- 9f83888b1 showed six incorrect tool menus and duplicated 1 KiB text in the Design.
  5a271f79e passed those checks. A session hint only selects displayed fields.
  Full Observation text over 160 characters now lives separately from previews.
  Metadata still grows. The operator guide notes that ambiguous credential-shaped
  prose may be masked. Kept conservative masking for ambiguous values.
- Astra 57a456b6896d736086bd44daa65d550e rejected conformance and engineering
  of 0bff9da97. 6c9111e0d reproduced twelve live crossing failures and a panic
  at checks.go:105 after an amendment removed an interrupted check. dd2c2f840
  uses the originating agreement for the command and transfers outstanding waits.
  Owner stop works after closure, messages before work authorization can start a
  discussion, and an unrelated Engineer cannot settle a routed correction.
- The first race run on dd2c2f840 exposed J9 mistaking a notice for a new
  session and a stalled Reviewer answer. Captured stacks by terminating only
  that private test daemon. 28bbb8515 reproduced a redundant Engineer while
  the Director already had the Reviewer's question. Wait for that answer.
  J9 and InteractionReviewerAnswer passed in 7.308 s with explicit role and
  cause headings, separate event identities and a distinct successor session.
  Recovery twice now proves one original check outcome and no reruns.

- Fable 51061591b6be81d617f90004e176aa5f judged engineering adequate for
  a private v1 with reservations, conformance incomplete at 0bff9da97.
  ec221b11d reproduced five further failures. 17 focused journeys passed
  in 32.961 s after the changes. An already delivered answer cannot absorb
  a subsequent blocker. Record failures on the final checkout and allow
  Review of an unchanged verified submission. Preserve the Director decision
  on an actual commit mismatch. Account for obsolete waits across roles.
  Historical Reviewer findings keep their original generation. Notify the
  Director about a late Review of a still submitted Candidate. Expanded the
  primary message excerpt, with full text available in history.

### Commission and event ordering

- Gnomon passed preflight and check-changed (233 s), full check (84.8%, all
  97 budgets), and x86_64-linux Nix on 6f35a383a. Race-enabled integration
  passed in 192.551 s at 655fcd802. Astra d2df4fec11cbc9c172766d6468225a1b
  rejected conformance and engineering of 6f35a383a. Three cases were already
  fixed on 655fcd802. 476421d19 exposed seven more, including historical
  scope, early resume, discussion before work authority, specialist answers,
  changed Blueprint references, detached agreement base and narrowed grants.
  db700ee7f caught an old resume satisfying a subsequent pause. Ten ordering
  tests passed in 31.399 s. b01f84b68 showed a revised grant wrongly required
  an agreement change. Both grant variants and J11Unconfirmed passed in
  27.932 s. Confirmed effects remain visible after an owner changes destinations.
  Delivery package tests and focused lint passed. No changes to project checks.
- Fable 7ea1f05a on 6f35a383a found lost verdicts after checkout experiments,
  stranded failed Reviews, profile-only changes invalidating work, running
  omitted work after closure and overly broad pause restrictions. 041e562b8
  exposed all five. Preserve typed verdicts and checkout diagnostics, let
  owners fix settings and retry on the same Candidate, stop outstanding
  execution at closure and on recovery, and permit decisions during pause.
  Focused resolution and adjacent regressions passed including three hard
  restarts (20.961 s), plus delivery package tests and focused lint.
- Gnomon 775fa2251 passed preflight, check-changed and Linux flake checks.
  Full check failed in FollowedHolderReleasedExitAfterResumeKeepsStep and
  DeliveryInteractionLateAccount. Neither repeated in 20 race runs each
  on 041e562b8 (only test changes). Found a race consistent with the latter:
  a holder could exit between Running and lineage, refusing owner feedback.
  Check for a confirmed exit after failed lookup. Peer race tests and lint
  passed. No isolated cause established for the resumed holder's early exit.
  Reassess this integrated commit against dc7b904ef on gnomon and independently
  with both reviewers. Remaining cost concern is rewriting growing Design
  metadata, even with long evidence bodies stored separately.
- 80736064f on gnomon passed preflight, check-changed (310 s), full check
  (84.8%, 97 package budgets within threshold), seven x86_64 Linux Nix
  checks. The followed holder resume passed 100 race repetitions on each
  of dc7b904ef and 80736064f. Earlier isolated exit remains unexplained.
- Astra ad917b02 on 80736064f rejected conformance and engineering. All
  ten Routing reproductions failed before fixes (12cffaa4c). Preserve
  contributions by their own scope during parallel correction. A status
  has to come from the actual execution, Director prose stays prose.
  Carry blocked responsibility across retention, let the responsible
  Engineer see and resolve routed Findings, notify the current Engineer
  on another defect, preserve grant destinations in history, honor prior
  Director notices and quote non-text Git paths in the record. All ten
  passed including retained wake and cross-Change resolution. 35 adjacent
  integration tests including these nine journeys passed in 111.225 s,
  plus delivery packages and focused lint. Fable assessment pending.
- 26162908f passed the delivery race suite (181.275 s integration), preflight,
  check-changed (217 s), check (84.8%, 97 budgets), Linux flake checks.
  Fable 4c3f070a on 80736064f accepted engineering with reservations and
  rejected conformance. Running corrections overlapped Astra. 4eb01f2ff
  records five other failures. Two supplemental tests for an Assignment
  and paused fulfillment also failed in a detached 4eb01f2ff checkout.
  Retain out-of-scope work without adopting it, carry committed progress
  and waiting questions on revision, record explicit stops without a Director
  wake, allow scoped retryCheck on the same Candidate without another Review.
  J3ExtraCommit now asserts both the submitted revision under Review and
  the later retained work. A paused Director can record fulfillment. Kept
  capture subject to pause because it starts a command, Observations for
  fulfillment because the decision needs evidence, Design-wide operation
  IDs for durable replay. Owner reads notices via Inspect. Full-record
  writes and fresh contexts still have costs. 12 integration cases passed
  in 18.076 s, plus focused lint, delivery and stepmcp tests. Reassess this
  exact commit independently and repeat mandatory checks against dc7b904ef.
- 7dc70a31f preflight passed. Nix and check-changed caught missing
  retryCheck coverage in the CLI operation inventory. 053c2aa74 added
  its CLI and MCP round trip. cmd/vada delivery tests and Nix passed.
  check-changed also caught TestDeliveryContinuityOldWait. Transfer open
  questions on revisions within one agreement. A fresh commission after
  amendment leaves prior waits historical unless explicitly retained.
  Four related journeys passed in 7.705 s. Reviews on 7dc70a31f pending.
- 98d9b864e passed gnomon preflight, check-changed (216 s), full check
  (84.8%, 97 budgets) and Linux Nix checks. Astra c517757d on 7dc70a31f
  confirmed the CLI omission fixed above and rejected both dimensions.
  Eight more cases failed before fixes. New probes initially collided with
  an existing test filename. 60f3ef083 restored the original byte-for-byte
  alongside the eight new tests. All 13 passed together in 19.240 s, plus
  delivery, stepmcp and focused lint. Distinguish waits by operation,
  keep specialists advisory, preserve earlier judgments when routing a
  correction, report stopped Assignments, permit queued stops, wake every
  matching consumer of a corrected contribution, keep Review probe commits
  reachable and leave unchanged agreements in place. Fable verdict pending.
- 7ca011c88 passed gnomon preflight, check-changed (221 s), full check
  (84.7%, 97 budgets) and Linux Nix. Astra c377f978 and Fable cad884a4
  independently reviewing this exact revision. Fable c1a07027 on 7dc70a31f
  confirmed both earlier gate failures and found seven more cases failing on
  7ca011c88, recorded in 8e1f9848d. Retire superseded work at closure and
  account for the optional Assignment itself. Record confirmed effects even
  with checkout diagnostics. Match specialist completions to explicit waits
  and route later requested events after a ready return. All seven and five
  related tests passed together (26.524 s). Focused lint, delivery and MCP
  tests passed. Keep mandatory checks and assess the integrated fixes.
- 93ba5a999 passed gnomon preflight, check-changed (241 s), full check
  (84.7%, 97 budgets) and Linux flake checks. Astra c377f978 on 7ca011c88
  rejected both dimensions. c60d5013a exposed all eight integration cases
  and interrupted Director conversation. Keep correction authorship and
  historical routing destinations separate from Finding authorship, honor
  explicit stops across returns, carry retained Assignment waits, notify
  all contribution consumers, normalize local artifact paths and use current
  settings on queued work. Review the committed Candidate with checkout
  diagnostics separate. Resume conversation without parsing prose. Focused
  integration (31.166 s), enginehost (5.665 s), delivery and lint passed,
  as did the strengthened routing and settings rerun (13.654 s).
- ae2cd4575 passed gnomon preflight, check-changed (241 s), full check
  (84.7%, 97 budgets) and Linux flake checks. Fable cad884a4 on 7ca011c88
  judged substantial conformance with defects and sound private-v1 engineering
  with storage debt. Assignment accounting fixed in 93ba5a999. ae44b5d27
  exposed missing late contribution handoff on revised commission, capture
  refused on confirmed partial publication and quadratic note writes (503
  to 20,827 bytes for the rewritten row in 128 notes). Preserve the notice
  without restoring old authority, check the individual destination and
  append history and receipts by version in the snapshot transaction.
  Fable's 3,001 note workload fell from ~986 MB to 737,663 serialized bytes
  written including all batches (excludes PostgreSQL overhead). Full loads
  still read history. Continuation checks use only current state. Disposable
  cutover, replay, late return and partial-publication probes passed. Focused
  race tests passed on store, delivery and integration including concurrent
  writers and rollback of history and state on output conflict. Lint clean.
  Reassess the integrated source against the starting base on gnomon and
  independently in fresh Astra and Fable steps.

### Common path and recovery

- On gnomon 909a44078 against dc7b904ef passed preflight, check-changed,
  check (84.7% coverage and all 97 package budgets) and seven native
  x86_64-linux flake checks. Foreign platforms remain untested.
- Astra 69c97a57 rejected conformance and engineering. b5dc291fa reproduced
  seven failures through the real controller before fixes. A phone event
  disappeared during pause or before Change retention. The accepted revision
  could drift to a blocked commit. The Director could not request the
  contribution before Review. A repository trailing slash blocked installation.
  Recommissioning refused a historical Reviewer Finding. A Shipper scratch
  file permitted retry after Released and a second publication attempt.
- Use the same wait eligibility on return and signal, restore the responsible
  worker on retention and look up the immutable revision for immediate and
  delayed replies. Optional requireAcceptance on wait replaces a role guess.
  The schema regression caught this option leaking to ask and answer. The
  tool budget caught 6,139 bytes. Scoped it to wait and shortened descriptions
  to 5,913 bytes plus 283 instruction bytes with the same checks. Normalize
  the repository once, retain Findings on their subject and guard Released.
- Focused lint, delivery and stepmcp tests passed. 29 focused integration
  cases passed including J1 (five scripted launches and turns, one check,
  silence after replay and restart), J9, amendments and all seven regressions.
  Six more cases passed after sharing setup for before/after retention,
  including J2 rejection through renewed Review and parallel correction.
  No extra common-path fields or starts are required. Apply that criterion
  to every correction and independent review. Fable on 909a44078 outstanding.

- dc59e02df passed gnomon preflight, check-changed (241s), full check
  (84.7%, 97 package budgets within limits) and native flake checks.
  Fable df9f0fb8 on 909a44078 judged conformance with exceptions, engineering
  not ready. Integration ran in 168s/173s on gnomon, but Fable measured
  367s and 484s on a loaded host. Let Go run the independent fixtures in
  parallel, retaining private daemons, deadlines and all checks.
- 7a98239f3 reproduced discarded acceptance on target-only revision, loss
  of a retained base, event names selecting specialist tools, refusal to
  link evidence to another agreed Blueprint and 1s repeated recovery scans.
  Preserve the Candidate, start from retained work, select tools by role,
  allow agreed Blueprint links without expanding read or edit scope and
  back off failed scans up to one minute. Released and Delivered target
  spellings both require publication of the Change. Only the Director
  judges Design fulfillment. Document those semantics without introducing
  additional gates. Removed the unused owner field, legacy assembler
  fallback, duplicate store save and unused full-row listing. Query plan
  and store behavior tests now use the production methods.
  Focused lint, delivery and knowledge race tests, focused store race
  tests and parallel J1, J4, J6 specialist and retargeting tests passed.
  Reassess this source independently and on gnomon against dc7b904ef.

- 19c54baf9 passed gnomon preflight, native flakes and check-changed (185s,
  integration race 91s). Full cover exposed cleanup racing a holder writing
  exit.json in TestDeliveryContinuityLateAssignment. Drain scripted peers
  and clear holders with the existing helper. Three focused race repetitions
  passed and gnomon full check passed on b42c28478 (integration 94.8s,
  coverage 84.7%, budgets green).
- Astra a24612b0 confirmed J1, rejected conformance and engineering.
  62def9bc1 reproduced nine failures. A retained Candidate used stale grant
  destinations on retarget and missed newly granted destinations. Preserve
  explicit selection, default to current authority and validate before offer.
  Honor outstanding Assignments and carry returns during amendment through
  retention without unnecessary Engineer starts. Preserve links to Findings
  across Reviewer changes on the same Candidate. Allow a wholly omitted
  alternative's Review to retire. Mask commission and Assignment text, show
  the agreed comparison base and allow single-Change submission by ID.
  Focused regressions caught an extra Director on late recommission. Await
  in-flight work independently of permission to act. 50 focused controller
  journeys passed after correction including J1, J2 and both grant changes.
  Focused lint passed. Fable review of 19c54baf9 pending.

- Fable 97f0633d found the J1 path conformant and engineering sound for
  v1, with exceptions. c1f41047f reproduced a missing Director judgment
  at acceptance and inability to request Review again without owner help.
  Route acceptance to the Director and let the Director or responsible
  Engineer retry an inconclusive Review without submitting again. The
  new journey checks two Reviews, one Candidate, one check. Tests also
  caught missing directory guidance and a scope fault hidden by status.
  Keep explicit file and directory ownership consistent with scoped steps.
  A prose block cannot request a decision per interfaces.md. Show ask for
  that while waiting on an Assignment. Avoid waking a Director for every
  incomplete Assignment. Keep the observation citation per operator.md,
  explicit submission for assembly and the Design ID for scoped operations.
  Remaining costs include fresh contexts, linear history reads and large
  explicit detail reads. Focused acceptance, grant withdrawal, retry,
  scope, question and J1 passed. Delivery and MCP tests and lint passed.
  Tool table 5,945 bytes. Reviewer's accidental two-byte placeholder moved
  into its ignored test-artifacts, empty wrongly named directory removed.
  Native flake passed on ac8381b3d, earlier preflight delayed in the
  unchanged holder package. Verify all gates on the revised candidate.

- Earlier ac8381b3d preflight timed out in the existing capped-holder
  test. Unmodified holder tests passed in subsequent preflights. Changed
  checks on cdbe3dc28 caught the missing retryReview CLI inventory entry.
  On d9b57dfaa both MCP/CLI round trips and gnomon preflight,
  check-changed (176s), full check (84.7%, 97 package budgets within limits)
  and native flake passed.
- Astra 1ce11508 verified the direct case and rejected the candidate.
  cf5c2240b reproduced five faults. Stop superseded Directors after
  fulfillment while allowing the author of that decision to finish.
  Route recorded corrections even on Reviewer stop, use retained
  combinations for reassembly, notify once per combined acceptance and
  carry a summary-only rejection with the execution ID to its Engineer.
  No new handoff fields. Nineteen journeys passed including all five,
  J1 and J2. Repeated five after requiring the summary and its source.
  Focused lint and controller and brief race tests passed. Await Fable
  on cdbe3dc28 and repeat exact candidate checks after corrections.

- 24af0f343 passed gnomon preflight, check-changed (175s), full check
  (84.6%, package budgets green) and native flake checks. Fable 4cd1a16c
  confirmed J1–J12 on cdbe3dc28 and caught the missing CLI example
  already fixed in d9b57dfaa. 8d7f98bc8 reproduced a minimal agreement
  stranded without an artifact, mandatory restatement on retarget,
  inability to retry a failed Review from the Director and rejection of
  extra context about a confirmed Release. Return accepted work to the
  Director when no artifact or target was specified. Keep the distinct
  withheld-grant path when an executable is specified. A target-only
  commission needs the Change ID and target. Changing the objective
  commissions new work. Permit additional accounting for known subjects.
  31 focused journeys passed and eight repeated after extracting the
  publication offer. CLI round trips, delivery and MCP packages and lint
  passed. Tool table 5,933 bytes. Reassess integrated HEAD independently
  against the starting base and run exact-source gates on gnomon.

- On 23f419e38 gnomon preflight, changed checks (176s), full check
  (84.6% coverage, 97 package budgets green) and native flake passed.
  Astra 26735bd9 confirmed J1 and rejected the candidate. 4cb7ab282
  reproduced five defects. Retention now satisfies new dependencies
  even on a released Candidate and avoids notifying the Director of its
  own judgment. Earlier commission versions retain work and leave a
  notice without suppressing a new blocker or independently waking a
  blocked successor. Updated TestDeliveryLateRecommission to expect
  that Director handoff and still require the actual late revision
  in the next Engineer brief. Acceptance-only fulfillment can rely on
  recorded acceptance. Keep the installer's Changed bit on the effect.
  39 focused journeys passed. Delivery packages, CLI and MCP delivery
  tests and lint passed. Await Fable review on 23f419e38.
- cb85daa96 passed gnomon preflight, check-changed, full check (84.6%,
  all 97 package budgets) and native flake checks. Fable on 23f419e38
  found ordinary prose changed by command redaction and unclear guidance
  for ready and reassignment. Reproduced in TestDeliveryAgreementProse,
  TestEngineerBrief and TestDeliveryCustodyRevise (2f8bb3381). Check the
  JSON example in the stored agreement and escaped provider envelope.
  Preserve colon prose and JSON examples while masking direct credential
  assignments. Command output retains its existing filter. Explain submit
  versus assembly. Keep a fresh scoped execution on a changed grant since
  the path checks are fixed at launch. Transfer the revision and answer,
  and explain reassignment to the former execution on refusal. No new
  launch for ordinary work. Pause defers starts, failed roles still permit
  explicit retry, and available contributions can progress independently.
  29 focused journeys, delivery package tests and lint passed. Reassess
  both conformance and engineering independently on this integrated source.
- 9b1f6e8e7 passed gnomon preflight, check-changed (164s), full check
  (84.6%, 97 package budgets, integration 105s) and native flake checks.
  Astra reproduced a missed retained dependency, omitted first queued
  owner message, stale Shipper wake and Director wake on a completed
  Implementer's local answer. All four TestDeliveryResumption cases failed
  at 284ea0a1b. The existing contribution and publication checks now apply
  at resumption. The Director gets bounded queued messages with IDs and
  one start. The Engineer keeps the local answer. 43 focused journeys passed.
  At 7647e9661 TestDeliveryResolutionVerdictAfterExperiment also reproduced
  an owner retry reopening acceptance after a scratch file. Share Review
  lookup and preserve conclusive verdicts. 22 focused journeys, delivery
  package tests and lint passed. One Release may cover many destinations,
  with no extension of a completed Release to a new destination. Await
  Fable on 9b1f6e8e7 before commissioning fresh independent reassessment.
- ff480cac9 passed preflight, check-changed (181s), full check (84.6%,
  integration 95s, 97 package budgets) and native flake checks on gnomon.
  Fable found no release blocker on 9b1f6e8e7 and independently drove the
  CLI to Delivered. TestDeliveryOrderDiscussion failed at 88cd0b63e on
  misleading pre-authorization instructions and refusal. Shorten discussion
  to the work available and distinguish authorization from resume. Ten
  targeted journeys, package tests and lint passed. Keep explicit submit
  because ready can offer an assembly input. Keep renewed assessment when
  mandatory commands or released artifact identity change, since earlier
  checks and publication receipts refer to the old inputs. No automatic
  submission, inbox integration, new model fields or batching barrier.
  Freeze for independent assessment and exact-source gates.
- 0f08fd2ce passed preflight, check-changed (187s), full check (84.6%,
  integration 96s, 97 package budgets) and native flake checks on gnomon.
  Astra reproduced four regressions, all red in TestDeliveryWake at
  7a5f0d608. Use the matched wait's signal position, constrain Assignment
  questions to the responsible Engineer and carry a queued start forward
  when the Director retains its Change. The measured cost of extending a
  rollout changed the prior decision on completed Releases. A fresh grant
  before Delivered can replace destinations while preserving prior effects
  and requiring confirmation of the new set. The second installation used
  one Candidate, one Review and one check in total. 48 handoff and recovery
  journeys and 10 further publication journeys passed, plus lint and delivery
  unit tests. Await Fable on 0f08fd2ce and reassess the corrected source.
- f69e10339 passed preflight, check-changed, full check and native flake checks
  on gnomon. Fable on 0f08fd2ce identified a launch race. At da7e90b6a
  TestDeliveryLaunchRestart lost six of eight Engineer returns. Traced a
  tracked live holder skipped because cancellation of prompt acknowledgment
  at shutdown had recorded a failed start. At 655da7a8f leave that recorded
  write for the existing holder reconciliation. Twelve consecutive passes.
  At c07d2a16b TestDeliverySharedDestination and J6AcceptanceOnly exposed
  missing information in briefs. Show the last confirmed publication at a
  shared destination and the Review summary to the Director. No new refusal.
  Explicit commission scope remains required by interfaces.md. Fourteen
  focused integrated journeys, delivery packages, engine-host startup tests
  and lint passed. Reassess this integrated revision independently.
- 4b34eab25 passed gnomon preflight, check-changed (203s), full check
  (84.6%, integration 114s) and native flake checks. Advisory integration
  cost 275 CPU-s versus the original 125. Astra's three reproductions failed
  at a8279e468. Only current questions consume owner signals. Retaining
  available work keeps the contribution without another Engineer. A late
  commit still supplies the base for a current assessment (TestRetainUsesLateCommit).
  A successful check retry respects the existing Reviewer wait, sharing
  the wait decision with other returns. 27 focused journeys, delivery
  packages and lint passed. Remeasure test costs on gnomon as prescribed
  in CONTRIBUTING.md and await Fable on 4b34eab25.
- Remeasured 8a903dccb on gnomon per CONTRIBUTING.md. The stock
  test-budget-update temporary directory exceeded the Unix socket path
  limit in four existing tmux tests. No baseline written. Repeated with
  only the recipe's temporary directory shortened to /var/tmp/ob.XXXXXX
  in a temporary justfile. Both full race-and-coverage runs passed,
  integration 107.5s and 112.2s. The generated 97-package baseline
  measures integration at 268.2 CPU-s versus 124.9 CPU-s at dc7b904ef.
  Kept all tests and thresholds. No tracked recipe edits.
- Fable on 4b34eab25 judged manual v1 conformant with reservations. At
  fac0a5fd2 the blocked J4 Implementer, FollowupAssignment and
  FollowupReplacement all left uncommitted edits invisible to the
  recipient. Record observed uncommitted work on the invocation and
  refer to that execution in handoffs. Preserve the edits in place.
  No model input, automatic adoption or escalation added. 28 targeted
  journeys, delivery packages, CLI, MCP, store and lint passed.
  Freeze this candidate for gnomon verification and fresh independent
  conformance and engineering assessments against dc7b904ef.
- d3ea9406f passed preflight, check-changed (194s), full check (84.6%,
  integration 105.6s, 253.1 CPU-s) and native flake checks. Astra found
  four interactions red at a6cb03962. Offer revised contributions to the
  assembler without altering the prior Candidate. Retention routes a late
  return to the waiting assembler. Restore a retired publication with no
  attempts only under continuing authority. Extending the rollout resets
  the Change summary to accepted until confirmed. TestDeliveryReviewDispute
  failed on retryReview at 41fb272c4. Permit the submitting Engineer to
  seek independent reconsideration on unchanged work. The journey verifies
  one actual command, one Candidate and both independent verdicts. Fixed
  its fixture name to match the history counter. The other 33 selected
  journeys, delivery package tests and lint passed. Await Fable on d3ea9406f.
- Fable passed conformance and engineering on d3ea9406f with cost advice.
  TestDeliveryDelegateInterface reproduced a stale implicit Assignment base.
  TestDeliveryReadyGuidance and TestDeliveryCustodyScope exposed missing
  handoff remedies. The Engineer's committed HEAD is now the default, with
  explicit override. Explain assembly vs submission and how to revise scope.
  Keep the execution's original ownership boundary. Widening still requires
  a new execution, and ready remains usable for assembly without submission.
  All 22 selected journeys passed. After extracting constituent validation
  to satisfy lint, the three new cases, J1, J2 and ReviewDispute passed
  again, as did lint, delivery packages and focused CLI/MCP tests.
  Freeze for fresh independent assessments and exact gnomon verification.
- c765f7db3 passed preflight, check-changed, check (84.5% coverage,
  integration 263.1 CPU seconds) and native Nix on gnomon. Both reviews
  confirmed the 5-turn base case. Astra held for four issues. Five red
  regressions at 0b354e50e, corrected c2eaeec6e. SharedDestination checks
  the latest installation on a renewed grant. AwaitOwnAcceptance and
  AcceptanceRetry defer fulfillment until the Engineer has finished.
  AmendCorrection uses the same agreed base for submitted work at return.
  ReduceChecks retains the full original assessment when it still covers
  mandatory commands. 57 selected journeys passed.
- Fable judged the same candidate adequate for private manual use subject
  to pause and escalation corrections. PausedAmendment, EngineerLaunch,
  SchemasConstrainTheirChoices and RoleInputs failed first (5d1761f39).
  Preserve pause across authorized amendments, give Engineer launch failures
  to the owner for repair and retry, expose actual role inputs. Keep the
  Implementer's outcome visible to its Engineer. Keep Candidate submission
  explicit as ready alone can offer a contribution for assembly. 37 selected
  journeys, delivery tests, focused MCP/CLI and lint passed. Freeze again
  for independent review and exact-source verification on gnomon.
- ef5b6b9ef passed native Nix and preflight. Gnomon check-changed failed in
  WakeSignalDuringPause and InteractionRetiredPublication. Both had assumed
  an amendment resumes work. At eae3c271b they assert the pause, resume and
  check the original recovery behavior. Both passed. No gate waived.
- Astra held ef5b6b9ef. PartialAmend, RemoveFailedCheck and RestoreReplaced
  reproduced lost continuation after an amended correction, obsolete check
  blocking retention and reliance on an old receipt. fe716f988 uses agreed
  ancestry and ownership for amended Engineer work, matches successful
  results to current mandatory commands, and inspects earlier installations.
  53 focused journeys passed. A separate failing owner status assertion
  led to 1232ba2b1. 16 selected journeys passed including the status.
- Fable judged engineering adequate and asked for corrections before parallel
  handoff. ContributorScratch and ParallelShippers failed at 2a1fa8e8e.
  Preserve both checkout faults and valid contributions. Each Shipper's
  confirmed effect stands even if a later installation replaces it before
  the return. Inspect the destination when relying on an earlier receipt.
  36 selected journeys passed. After simplifying the return predicate,
  eight focused journeys, delivery packages, lint and focused CLI/MCP passed.
  Freeze for independent reassessment and repeat all gates on gnomon.
- b3c793d1f passed preflight, check-changed, check (84.5%, integration
  260.7 CPU seconds) and native Nix on gnomon. Astra held for handoff and
  late checks. RemovedInFlight, AwaitAssembly and ReleaseOverlap failed
  first at 1b3330027. b16949615 keeps a late obsolete outcome historical
  and coordinates Director handoff across the Candidate's Engineers.
  63 focused journeys passed.
- Fable passed conformance and engineering on b3c793d1f. Removed its noted
  extra count gate after ReceiptJudgment failed at 30c0cfefe. A Director can
  rely on confirmed publication and prior independent acceptance, explaining
  the judgment without a duplicate Observation. Unknown citations still fail.
  Made committed HEAD explicit in the submit example and documented reduced
  check environments. 20 selected journeys, focused lint, delivery packages
  and focused CLI/MCP passed. Reassess the frozen source with both reviewers
  and the mandatory gnomon gates.
- 108058429 passed gnomon preflight, check-changed, check (84.4%, integration
  265.9 CPU seconds) and native Nix. Fable passed both assessments. Both
  reviewers reproduced blanket replay after addition of a mandatory check.
  Astra also held for loss of a partial assembly across a wait and obsolete
  check status after resume. AssemblyResume, AddedCheck and RemovedInFlight
  failed at 2616c5dca, then AddedCheckAfterRelease caught premature closure
  with an additional check pending. ba7b3adef matches current commands to
  original results, runs only uncovered obligations and verifies authorized
  merged work on recovery. 54 focused journeys passed. ReceiptJudgment
  also exposed a misleading remedy when a confirmed Release was omitted.
  Name that Release. Keep explicit Release selection, commit ownership and
  predecessor observations without granting a former Engineer current work.
  Eight selected journeys, lint, delivery packages and focused CLI/MCP
  passed. Freeze again for independent review and exact gnomon verification.
- 8cbcaba64 passed all gnomon gates (84.4%, integration 277.1 CPU
  seconds). Fable passed both assessments. Astra held. Both reviewers
  reproduced a check bypass by accounting for a Change while still citing
  its Release. AddedCheckAfterRelease and DeviceBeforeRetention failed
  first at bc04d7faa. d3a319a94 validates every cited Release and restores
  the answered wait upon retention. 87 selected journeys passed, then
  five after extracting Release validation. J8 also failed on a missing
  predecessor note. Include one bounded extract on the same subject with
  a history pointer. 24 selected journeys, focused lint, delivery packages
  and focused CLI/MCP passed. Freeze for independent reassessment and
  exact-source gnomon verification.
- 6dd0dfce5 passed preflight, check-changed, check (84.4%, integration
  268.4 CPU seconds) and native Nix. Fable passed both assessments, with
  the known costs of changing execution ownership and missing submit.
  Astra held for a transient check failure blocking retention of an
  independent Review. RetainRetry failed at b4a5b28e1. Separate keeping
  the verdict from satisfying the check. Keep the failure visible and
  retry only its command. The test refuses premature fulfillment and
  observes one Review. 27 selected journeys, focused lint, delivery packages
  and focused CLI/MCP passed. Freeze for exact gnomon gates and fresh
  independent conformance and engineering reassessment.
