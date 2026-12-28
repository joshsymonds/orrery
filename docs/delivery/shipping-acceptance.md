# Candidate acceptance and assembly

**Package behavior · 25 December 2026.** `internal/delivery/acceptance` answers three questions for
Engineers and Shippers alike. Is this exact subject accepted? What does it still lack? What happens when
accepted Candidates from several Designs are combined? The [shipping controller](shipping.md) uses it for
combinations, for the `acceptance` view and before every write of a combination. A Candidate that ships unchanged is
judged by its own Design's records, with the rule in [selection](shipping-selection.md). The
[integration](#what-the-controller-supplies) section lists what a caller owes. [State](state.md), [evidence](evidence.md) and [bounded Review](bounded-review.md) set the
rules it follows.

## The subject

A subject is a source Candidate in its Design, or an Assembly. Its key is a digest of these inputs.

| Input | Pinned as |
|---|---|
| Base and result | Full commit IDs. The result must exist and hold the base and every source. |
| Sources, in order | Design, agreement generation, Candidate, Changes, base and revision |
| Environment | Host, repository and approved version, for each source |
| Obligations | Every occurrence of every local release check, and every new interface check |
| Review policy | An Assembly gets independent bounded Review. |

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
| `superseded` | The submission, agreement, environment or Assembly was replaced |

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

`Assemble` takes accepted sources in order, the target's current base and any interface checks specified by
the frozen project policy for multiple sources. A source may bring a branch that the target has yet to merge.
When their histories diverge, Git merges the accepted revisions onto the target. A file conflict goes to the
combination Engineer. Unrelated histories have no common base and need a decision before assembly.

Orrery merges in Git's object
store, retains the result and checks it out in a worktree of its own. Source checkouts, branches and records
are not touched. Commits are dated by their parents, so repeating an interrupted call finds the same
revision. A plan repeated under its ID returns the first result. A different plan needs a new ID, so a
later arrival cannot join a frozen batch.

An Assembly inherits no acceptance. It needs all applicable local and interface checks and independent bounded
Review on that exact revision, even when no interface command was specified. Each interface check has a distinct
ID and an assertion. If a command occurs several times, including as a local check, each occurrence needs evidence.

A source that does not merge leaves an Assembly with a `conflict`, which names the source, the commit it was merged onto
and the paths. The sources stay accepted. The controller gives a conflict, a failed check and a rejecting Review of a
combination to the one Engineer of that combination.

To correct an Assembly, assemble again with `previous` set. Use new source Candidates, or name the commit
the Engineer made as `resolution`. That commit must hold the base and every source. Its own edits may touch
any path, since making the sources work together can need one that neither owns. The replacement needs its
own acceptance. The replaced Assembly can no longer be accepted, whatever arrives later.

### A commit that the project prepared

A signature makes another commit, so a project that signs has to do it before acceptance. `Propose` returns what a plan
would make, with its base, sources, revision and tree, and records nothing. The project makes its own commit from that
and names it as `prepared` in the plan. `Assemble` then takes that commit as the subject. It must be a full commit ID,
hold the base, every source and any `resolution`, and have exactly the proposed tree. A prepared commit earns its
own checks and verdict like any Assembly.

A project names the command that does this in its [policy](shipping.md#the-policy-file):

```json
{"integrator": {"command": [".orrery/helpers/release", "--bindings", "/etc/release.json"], "timeoutSeconds": 120}}
```

| Arguments added | Last line of the output |
|---|---|
| `suitable REVISION` | `yes` if the accepted or merged revision can be published as it is, or `no`. It can be asked more than once, so it should be a cheap local reading. |
| `prepare PROPOSAL` | The full ID of the commit, which is in the repository already. `PROPOSAL` is JSON with `id`, `repository`, `base`, `sources`, `revision` and `tree`. The command publishes nothing. The same `id` can come again after an error or a crash, and should give the same commit. Orrery retains the commit. |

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

The Ledger holds Assemblies and Work as JSON. Hold one lock across a call, and store the Ledger before dispatching anything the call returned.

- The controller projects the release policy onto a copy of the Design. History records preserved environments.
- The controller runs each Assembly check as a durable `CommandAttempt` with origin `shipping`. It links the
  receipt to the Ledger’s Work ID by command occurrence on the pinned revision and environment.
- Record an Assembly's Review under the Assembly ID, with its Reviewer's invocation based on the revision.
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
| TestJourney2CombinationEarnsItsOwnAcceptance | Two Designs make a distinct revision. One shared check, one interface check and one Review run. A duplicate request joins all three. |
| TestJourney4MovedBaseAndConflict | A stale base is refused. The conflict names the source, the commit and the path. Unrelated work is accepted on the new base. The corrected Assembly needs two checks and a Review. |
| TestJourney8HostedResultIsAdvisory | Pending hosted work does not block, and neither does its failure. The same failure on a required check blocks. |
| TestJourney9InterfaceFailure | Only the absent-field check fails. Sources stay accepted and the repair gets a new verdict. |
| TestInspectFailsClosed | Sixteen missing, foreign or outdated inputs |
| TestCompletionRevalidatesSources | Results for a moved source count for nothing |
| TestCombinationNeedsAnIndependentBoundedVerdict | Seven unusable verdicts refused |
| TestAssemblyIsRepeatable, TestAssembleRefusals, TestAssemblyWithoutInterfaceCommand, TestResolutionMayRepairOtherPaths | Repeatable commits, optional interface checks, invalid plans refused, and a correction outside the sources' own paths, which first failed at `72e1ad1f9` |
| TestRequestStartsOnlyWhatIsMissing, TestRequestJoinsControllerWork, TestExactRevisionReusesChecks, TestPreservedEnvironmentKeepsExactEvidence, TestHeldDesignStartsNothing | Reuse, joining and refusal |
| TestCheckFromBeforeAttemptsWereRecorded | Added later, and failed first. An old check decides for its own Candidate and for no other. |
| TestPreparedCommitIsTheSubject, TestPreparedCommitOfOneSource, TestPreparedCommitRefusals | Written with the code. Only the project's commit is accepted, and five unsuitable ones are refused. |
| TestEnvironmentsAndLimitsStayDistinct, TestRetainedAmendmentIsAnotherSubject, TestFailureStopsFurtherWork | Added after the implementation. The last two cover rules that survived deliberate faults in the code. |

Through the controller, with real Git and commands and a counting stand-in for the signer:

| Test | Counted |
|---|---|
| TestSignedCandidateShipsUnchanged | One check, one Review, no signature |
| TestUnsignedCandidateIsAcceptedAgainSigned | One signature after two refusals and one notice, one check and one Review on each of the two revisions, one Release of the signed one |
| TestCorrectionIsSigned | One Engineer for a conflict, one signature, on the correction |
| TestProseOnlyMoveRepeatsOnlyWhatIsOwed | Added after the code. One check and one Review on each revision, no Engineer, and the source measurement is readable |
| TestCombinationReadsItsSourcesEvidence, TestMovedMainKeepsTheCorrectionsEvidence | Failed first. Source evidence is readable once under its origin and accepts nothing. |
| TestHostedChecksFollowPublication, TestLateHostedFailureFindsAnOpenDesign | Failed first. No hosted run before a confirmed write and one after it, across restarts. One wake at an open Design, none once all are Delivered. |

A temporary probe read a scripted bounded delivery from a real daemon's PostgreSQL. Inspection reported it
unaccepted during discovery, and accepted once released and once Delivered. The probe is not in the tree.

With six Designs holding 606 Candidates and 1,818 checks, one run on a development host took 28 ms to inspect
a Candidate, 198 ms to inspect an Assembly of all six and 450 ms to assemble it.

## Limits

- The target's base is checked only when `Authorize` is called. It can move before the effect.
- An owner who replaces the environment of a source supersedes its Assemblies, even when checks are
  preserved. Assembling again finds the same commit and reuses its checks, but needs a new verdict.
- A merge driver configured in the repository still runs during a merge.
- Whether an interface check exercises the real interaction is the author's judgment and the Reviewer's to challenge.
