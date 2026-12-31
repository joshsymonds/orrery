# Candidate acceptance and Shipping checks

The controller rechecks source acceptance and the proposed Release's evidence before each write.
[Shipping](shipping.md) owns integration. [Bounded Review](bounded-review.md) applies to the source Changes.

## The subject

A subject is a source Candidate in its Design, or a merge. Its key is a digest of these inputs.

| Input | Pinned as |
|---|---|
| Base and result | Full commit IDs. The result must exist and hold the base and every source. |
| Sources, in order | Design, agreement generation, Candidate, Changes, base and revision |
| Environment | Host, repository and approved version, for each source |
| Obligations | Every occurrence of every local release check, and every new interface check |
| Review policy | The source Design supplies its Review. Older batches retain their outstanding Review requirements. |

Each source also carries the store version that was read. It stays out of the key, since an unrelated
note advances it. Compare it when committing a decision. Check timeouts stay out as well, because the
owner can tune them without a new agreement.

Two equal commands in one agreement are two obligations. The same occurrence owed by two Designs in one
environment is one obligation, runs once and names both. Different environments keep separate obligations.

## Inspect

`Inspect` derives a Report from the current records and changes nothing. A missing agreement, environment
or commit is an error that names the gap. Otherwise each requirement gets an Item with a reason.

| Standing | Meaning |
|---|---|
| `satisfied` | Current evidence establishes it. A subject is accepted when every Item is. |
| `missing` | Nothing establishes it and nothing is under way |
| `pending` | Requested or running |
| `failed` | A failed check, an unfavorable or unusable verdict, a conflict or a source that lost acceptance |
| `superseded` | The submission, agreement, environment or merge was replaced |

A check on the subject itself decides, pass or fail. Without one, a passing result counts as `exact` when
another Candidate had the same revision, command occurrence and environment. Contradictory results on the
same inputs count for nothing. An environment the owner replaced with `preserveChecksFrom` still covers its
earlier checks. A check from before attempts recorded their environment counts for its own Candidate only.

A changed revision needs a fresh check. No judgment can carry an earlier result over to it.

## Request missing work

`Request` returns the Work it started and the Work it joined. Asking again, from any role or after a
restart, starts nothing. An accepted subject needs nothing. A subject with a failure starts nothing either,
because a correction has to come first. A paused, withdrawn or Delivered Design is refused.

`Settle` closes a Work once its result is in the records. The subject is derived again on every call, so a result that
arrives after a source moved is history and counts for nothing.

## Assemble

`Integrate` takes accepted sources in order, the target's current base and any interface checks specified by
the frozen project policy for multiple sources. A source may bring a branch that the target has yet to merge.
When their histories diverge, Git merges the accepted revisions onto the target. A file conflict goes to the
Shipper. Unrelated histories have no common base and need a decision before assembly.

Vada merges in Git's object
store, retains the result and checks it out in a worktree of its own. Source checkouts, branches and records
are not touched. Commits are dated by their parents, so repeating an interrupted call finds the same
revision. A plan repeated under its ID returns the first result. A different plan needs a new ID, so a
later arrival cannot join a frozen batch.

Source Reviews stand through integration. Check the final revision against each applicable obligation.
Conflicts name the source, the commit it was merged onto and the paths. A correction names the previous
attempt and the retained resolution. It must contain the target and every accepted source, even if the
resolution needs edits outside the sources' paths. The replacement runs its own checks. A late result
cannot authorize the revision it replaced.

If the target already contains the sources, the Shipper checks for reverts and tests the required
behavior. It can submit the exact target as the resolution when the behavior holds. That revision
still owes the applicable release checks. No extra commit is required.

When the target advances, reuse a checked resolution only for the same ordered members on an ancestor
base. Check the resulting revision again. An unrelated target, changed sources or outstanding defects
cannot authorize reuse. Existing bounded Reviews from before this change keep their original verdict
requirements through correction.

### Correcting an assembly before publication

A failed required check records a Finding on the combined Candidate. Its ID leads to the exact
attempt, revision and exit. The same transaction clears the current submission and sends one
notice to the Engineer of Change `combination`. A missing receipt remains uncertain. The controller
cannot infer a code defect from it.

The delegated Shipper also tests interactions that the frozen checks miss. Use `run_command` with
`readback:true` for these probes in the accepted checkout **before** any publication command.
For a code defect, use these actions in the **combined Design** with separate operation IDs.
In this example the probe is `reader` and the Finding operation ID is `missing-field`.

1. Record `{"finding":{"text":"The consumer rejects an empty list","observations":["reader"]}}`.
2. Send `{"ask":{"event":"correction:missing-field","detail":"The accepted pair fails the empty-list case"}}`
   and return blocked. Other delegated questions still go to the lead source Design.
3. The combined Director inspects the evidence. For a confirmed defect use
   `{"correct":{"change":"combination","finding":"missing-field"}}` here. This ends the question and
   withdraws the unwritten Release. To keep the same revision and clarify the procedure, use `answer`.
   If this Design has no Director yet, the pending question follows the Director restored from a
   source conversation. A command the controller durably cancelled before offering it to a worker
   leaves the Release unwritten. An accepted write or uncertain dispatch still prevents replacement.
   Reconcile any publication already attempted before changing software.
4. The Engineer starts at the failed assembly. Preserve all sources, reproduce the failure, correct
   the interaction and submit the tested commit under a new Candidate ID before returning ready.
   For a transient failure, explain in a disposition why the same revision merits a fresh attempt.
   A later checkout commit cannot replace the submission.
5. After the applicable checks, the new Shipper retests the affected behavior on the exact Release
   revision. Inspect the Finding for the original Observation ID. Record the comparison, for example
   `{"observe":{"text":"The reader now accepts the empty list","observations":["reader","reader-again"]}}`.
   A write or confirmation requires the link to a successful readback in the current environment.
   The Shipper judges what the probe establishes and must withhold publication if the defect remains.

If main moves during correction, finish the active correction and its checks before replanning.
For the same ordered Designs, generations, Candidates, Changes and revisions, the original
counterexample follows the correction under its batch ID. A narrower audience preserves the fix and
the need to retest. Dropping the first destination leaves any others outstanding. Use the qualified
Observation ID in the comparison and retest on the new revision. Check the current target, all source
mandates, holds and remaining destinations again. Recover a lost response with the same operation ID.
Inspect uncertain effects before any further write.

### A commit that the project prepared

A signature makes another commit, so a project that signs has to do it before running the release checks. `Propose` returns what a plan
would make, with its base, sources, revision and tree, and records nothing. The project makes its own commit from that
and names it as `prepared` in the plan. `Integrate` then takes that commit as the subject. It must be a full commit ID,
hold the base, every source and any `resolution`, and have exactly the proposed tree. A prepared commit earns its
own checks and keeps the source verdicts.

A project names the command that does this in its [policy](shipping.md#the-policy-file):

```json
{"integrator": {"command": [".vada/helpers/release", "--bindings", "/etc/release.json"], "timeoutSeconds": 120}}
```

| Arguments added | Last line of the output |
|---|---|
| `suitable REVISION` | `yes` if the accepted or merged revision can be published as it is, or `no`. It can be asked more than once, so it should be a cheap local reading. |
| `prepare PROPOSAL` | The full ID of the commit, which is in the repository already. `PROPOSAL` is JSON with `id`, `repository`, `base`, `sources`, `revision` and `tree`. The command publishes nothing. The same `id` can come again after an error or a crash, and should give the same commit. Vada retains the commit. |

It runs on the controller's host with that host's own tools, in a checkout of the policy's own commit. A Candidate can
therefore neither replace the command nor its files. Any exit but 0 is an error, and its output is the reason shown.
Without an `integrator` every accepted revision can be published as it is. In the controller this is
`Controller.Integrator`, which another implementation can replace before `Start`.

An error from `prepare` is retried and shown to the owner. For a corrected conflict it refuses the submission as stale, and the Engineer submits again. The prepared
commit is the Candidate's revision, and the Engineer's own commit stays its constituent.

## Before an effect

`Authorize` takes the key that was approved and the base observed at the destination. It refuses a changed
subject, a moved base, missing acceptance and a held Design. It grants no publication authority.

Hosted CI is no obligation. Pending hosted work never delays acceptance, and its failure leaves acceptance as it was. The
controller [routes it](shipping.md#hosted-checks).

## What the controller supplies

The Ledger holds merge receipts and Work as JSON. Hold one lock across a call, and store the Ledger before dispatching anything the call returned.

- The controller projects the release policy onto a copy of the Design. History records preserved environments.
- The controller runs each required check as a durable `CommandAttempt` with origin `shipping`. It links the
  receipt to the Ledger’s Work ID by command occurrence on the pinned revision and environment.
- The historical JSON field `assemblies` keeps existing receipts readable across upgrades.
- For a source Candidate, let the Design run its own checks and Review. Its Work says what is owed.
- Authenticate who asks and settles. The package records names it is given.

The rules for a source Candidate restate [the one rule](shipping-selection.md) by which the controller continues with it.
They are broader in one way: an exact result from another Candidate counts. The controller copies such a result into the
Candidate's own checks, so the two agree.

## Evidence

The journeys use a real Git repository, run real commands on clean checkouts and pass the Ledger through
JSON after every change. The records are built by the fixture in the controller's message types, and Review
decisions are scripted. Every test below first failed against empty functions at `e8db5e26a`, except those marked
as added later.

| Test | What it establishes |
|---|---|
| TestJourney1AcceptedSingletonNeedsNoWork | No checks, no Reviews and no stored state for an accepted Candidate |
| TestJourney2ChecksWithoutAnotherReview | Two Designs make a distinct revision. One shared check and one interface check run. A duplicate request joins both. |
| TestJourney4MovedBaseAndConflict | A stale base is refused. The conflict names the source, the commit and the path. Unrelated work is accepted on the new base. The corrected merge needs two checks. |
| TestJourney8HostedResultIsAdvisory | Pending hosted work does not block, and neither does its failure. The same failure on a required check blocks. |
| TestJourney9InterfaceFailure | Only the absent-field check fails. Sources stay accepted and the repair repeats the checks. |
| TestInspectFailsClosed | Sixteen missing, foreign or outdated inputs |
| TestCompletionRevalidatesSources | Results for a moved source count for nothing |
| TestLegacyReviewStillRequiresAnIndependentBoundedVerdict | Seven unusable verdicts refused |
| TestAssemblyIsRepeatable, TestAssembleRefusals, TestAssemblyWithoutInterfaceCommand, TestResolutionMayRepairOtherPaths | Repeatable commits, optional interface checks, invalid plans refused, and a correction outside the sources' own paths, which first failed at `72e1ad1f9` |
| TestRequestStartsOnlyWhatIsMissing, TestRequestJoinsControllerWork, TestExactRevisionReusesChecks, TestPreservedEnvironmentKeepsExactEvidence, TestHeldDesignStartsNothing | Reuse, joining and refusal |
| TestCheckFromBeforeAttemptsWereRecorded | Added later, and failed first. An old check decides for its own Candidate and for no other. |
| TestPreparedCommitIsTheSubject, TestPreparedCommitOfOneSource, TestPreparedCommitRefusals | Written with the code. Only the project's commit is accepted, and five unsuitable ones are refused. |
| TestEnvironmentsAndLimitsStayDistinct, TestRetainedAmendmentIsAnotherSubject, TestFailureStopsFurtherWork | Added after the implementation. The last two cover rules that survived deliberate faults in the code. |

Through the controller, with real Git and commands and a counting stand-in for the signer:

| Test | Counted |
|---|---|
| TestSignedCandidateShipsUnchanged | One check, one Review, no signature |
| TestPolicyNamesTheIntegrator | One signature after two refusals and one notice, one check per revision and one source Review, one Release of the signed one |
| TestCorrectionIsSigned | One Engineer for a conflict, one signature, on the correction |
| TestProseOnlyMoveRepeatsOnlyWhatIsOwed | Added after the code. One check per revision, one source Review, no additional Engineer, and the source measurement is readable |
| TestCombinationReadsItsSourcesEvidence, TestMovedMainKeepsTheCorrectionsEvidence | Failed first. Source evidence is readable once under its origin and accepts nothing. |
| TestHostedChecksFollowPublication, TestLateHostedFailureFindsAnOpenDesign | Failed first. No hosted run before a confirmed write and one after it, across restarts. One wake at an open Design, none once all are Delivered. |

A temporary probe read a scripted bounded delivery from a real daemon's PostgreSQL. Inspection reported it
unaccepted during discovery, and accepted once released and once Delivered. The probe is not in the tree.

With six Designs holding 606 Candidates and 1,818 checks, one run on a development host took 28 ms to inspect
a Candidate, 198 ms to inspect a merge of all six and 450 ms to assemble it.

## Limits

- The target's base is checked only when `Authorize` is called. It can move before the effect.
- An owner who replaces the environment of a source supersedes its merges, even when checks are
  preserved. Assembling again finds the same commit and can reuse applicable checks.
- A merge driver configured in the repository still runs during a merge.
- Whether an interface check exercises the real interaction is the author's judgment and the Shipper's to challenge.
