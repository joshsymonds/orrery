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
| Obligations | Every occurrence of every mandatory check, and every new interface check |
| Review policy | Bounded or single Reviewer, and the limits. An Assembly gets the tightest of its sources'. |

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

`Assemble` takes accepted sources in order, the target's current base and at least one new check that
exercises the sources together. One source on a moved base needs no such check. It merges in Git's object
store, retains the result and checks it out in a worktree of its own. Source checkouts, branches and records
are not touched. Commits are dated by their parents, so repeating an interrupted call finds the same
revision. A plan repeated under its ID returns the first result. A different plan needs a new ID, so a
later arrival cannot join a frozen batch.

An Assembly inherits no acceptance. It needs its mandatory checks, its interface checks and a verdict from
an independent Reviewer on that exact revision. The Review gets the least starts and time that remain among
the sources, so combining work buys no new allowance. The caller applies that limit.

A source that does not merge leaves an Assembly with a `conflict`, which names the source, the commit it was merged onto
and the paths. The sources stay accepted. The controller gives a conflict, a failed check and a rejecting Review of a
combination to the one Engineer of that combination.

To correct an Assembly, assemble again with `previous` set. Use new source Candidates, or name the commit
the Engineer made as `resolution`. That commit must hold the base and every source. Its own edits may touch
any path, since making the sources work together can need one that neither owns. The replacement needs its
own acceptance. The replaced Assembly can no longer be accepted, whatever arrives later.

## Before an effect

`Authorize` takes the key that was approved and the base observed at the destination. It refuses a changed
subject, a moved base, missing acceptance and a held Design. It grants no publication authority.

Hosted CI is no obligation. Pending hosted work never delays acceptance, and its failure leaves acceptance as it was. The
controller [routes it](shipping.md#hosted-checks).

## What the controller supplies

The Ledger holds Assemblies and Work as JSON. Hold one lock across a call, and store the Ledger before dispatching anything the call returned.

- Pass each Design as loaded, with its history. Preserved environments are read from there.
- Run an Assembly's check as a `CommandAttempt` whose ID is the Work ID, with origin `mandatory`, the pinned
  host, environment and revision, and the Assembly as Candidate. Get the command from `Command`, since the
  Report's copy is redacted.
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
| TestAssemblyIsRepeatable, TestAssembleRefusals, TestResolutionMayRepairOtherPaths | Repeatable commits, twelve refused plans, and a correction outside the sources' own paths, which first failed at `72e1ad1f9` |
| TestRequestStartsOnlyWhatIsMissing, TestRequestJoinsControllerWork, TestExactRevisionReusesChecks, TestPreservedEnvironmentKeepsExactEvidence, TestHeldDesignStartsNothing | Reuse, joining and refusal |
| TestCheckFromBeforeAttemptsWereRecorded | Added later, and failed first. An old check decides for its own Candidate and for no other. |
| TestEnvironmentsAndLimitsStayDistinct, TestRetainedAmendmentIsAnotherSubject, TestFailureStopsFurtherWork | Added after the implementation. The last two cover rules that survived deliberate faults in the code. |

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
