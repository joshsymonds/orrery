# Candidate acceptance and assembly

**Package behavior · 24 December 2026.** `internal/delivery/acceptance` answers three questions for
Engineers and Shippers alike. Is this exact subject accepted? What does it still lack? What happens when
accepted Candidates from several Designs are combined? The [shipping controller](shipping.md) uses it for
combinations, for the `acceptance` view and before every planned write. The
[integration](#what-the-controller-supplies) section lists what a caller owes. The controller does not offer `Equate`. [State](state.md), [evidence](evidence.md) and [bounded Review](bounded-review.md) set the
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
earlier checks. A result without an attempt that records its environment does not count.

For a changed revision, `Equate` records a judgment about one check occurrence. It needs an author and, for
every assertion that carries over, an explanation. The Item then reads `equivalent` and still shows the
original Observation and revision. The judgment lapses when the subject changes or the evidence no longer
passes. It never covers an interface check, a different environment or a Review.

## Request missing work

`Request` returns the Work it started and the Work it joined. Asking again, from any role or after a
restart, starts nothing. An accepted subject needs nothing. A subject with a failure starts nothing either,
because a correction or a retry has to come first. A paused, withdrawn or Delivered Design is refused.

`Settle` reports that a result is in the records. It derives the subject again. If a source moved or a
Design closed meanwhile, the result is kept as history and has no other consequence. `Retry` repeats one
failed check of an Assembly after a setup problem. The failure stays recorded.

## Assemble

`Assemble` takes accepted sources in order, the target's current base and at least one new check that
exercises the sources together. One source on a moved base needs no such check. It merges in Git's object
store, retains the result and checks it out in a worktree of its own. Source checkouts, branches and records
are not touched. Commits are dated by their parents, so repeating an interrupted call finds the same
revision. A plan repeated under its ID returns the first result. A different plan needs a new ID, so a
later arrival cannot join a frozen batch.

An Assembly inherits no acceptance. It needs its mandatory checks, its interface checks and a verdict from
an independent Reviewer on that exact revision. The Review gets the least starts and time that remain among
the sources, so combining work buys no new allowance.

One Change owns an Assembly: the one named in the plan, or the one that submitted the last source. Every
conflict, failed check and rejecting Review of that Assembly joins one Correction. Each cause has a command
that fails again in a clean checkout of the named revision. A command with a redacted value needs that value
restored first. The sources stay accepted.

To correct an Assembly, assemble again with `previous` set. Use new source Candidates, or name the commit
the Engineer made as `resolution`. That commit must hold the base and every source, and its own edits stay
within paths the sources' Changes own. The replacement needs its own acceptance. The replaced Assembly can
no longer be accepted, whatever arrives later.

## Before an effect

`Authorize` takes the key that was approved and the base observed at the destination. It refuses a changed
subject, a moved base, missing acceptance and a held Design. It grants no publication authority.

`Advise` records a result outside the obligations, such as hosted CI. Pending hosted work never delays
acceptance. A late failure goes to the responsible Change with the revision it tested and leaves acceptance
as it was. After Delivered it is history. A required local check cannot be recorded this way.

## What the controller supplies

The Ledger holds Assemblies, Work, equivalences, Corrections and advisories as JSON. Hold one lock across a
call, and store the Ledger before dispatching anything the call returned.

- Pass each Design as loaded, with its history. Preserved environments are read from there.
- Run an Assembly's check as a `CommandAttempt` whose ID is the Work ID, with origin `mandatory`, the pinned
  host, environment and revision, and the Assembly as Candidate. Get the command from `Command`, since the
  Report's copy is redacted.
- Record an Assembly's Review under the Assembly ID, with its Reviewer's invocation based on the revision.
- For a source Candidate, let the Design run its own checks and Review. Its Work says what is owed.
- Notify the Change a Correction names. A second cause belongs to the same Correction.
- Authenticate who asks, judges and settles. The package records names it is given.

The rules for a source Candidate restate the controller's own acceptance decision. They are stricter in one
way: a check from before attempts recorded environments has to run again. They are broader in another: an
exact result from another Candidate counts.

## Evidence

The journeys use a real Git repository, run real commands on clean checkouts and pass the Ledger through
JSON after every change. The records are built by the fixture in the controller's message types, and Review
decisions are scripted. Every test below first failed against empty functions at `e8db5e26a`, except the
five marked as added later.

| Test | What it establishes |
|---|---|
| TestJourney1AcceptedSingletonNeedsNoWork | No checks, no Reviews and no stored state for an accepted Candidate |
| TestJourney2CombinationEarnsItsOwnAcceptance | Two Designs make a distinct revision. One shared check, one interface check and one Review run. A duplicate request joins all three. |
| TestJourney4MovedBaseAndConflict | A stale base is refused. One Change gets the conflict and its reproducer fails again. Unrelated work is accepted on the new base. The corrected Assembly needs two checks and a Review. |
| TestJourney8HostedResultIsAdvisory | Pending hosted work does not block. A late failure names the tested revision. The same failure on a required check blocks. |
| TestJourney9InterfaceFailure | Only the absent-field check fails. Sources stay accepted, one Correction opens and the repair gets a new verdict. |
| TestInspectFailsClosed | Sixteen missing, foreign or outdated inputs |
| TestEquivalenceCoversOneOccurrence | Eight unusable judgments refused, one occurrence covered, original revision shown |
| TestCompletionRevalidatesSources | Results for a moved source open no Correction |
| TestCombinationNeedsAnIndependentBoundedVerdict | Seven unusable verdicts refused |
| TestAssemblyIsRepeatable, TestAssembleRefusals, TestResolutionStaysInScope | Repeatable commits, thirteen refused plans and bounded corrections |
| TestRetryReplacesOneFailure, TestReviewDefectJoinsTheCorrection | One Correction for several causes, cleared one at a time |
| TestRequestStartsOnlyWhatIsMissing, TestRequestJoinsControllerWork, TestExactRevisionReusesChecks, TestPreservedEnvironmentKeepsExactEvidence, TestHeldDesignStartsNothing | Reuse, joining and refusal |
| TestClosedDesignGetsNoCorrection, TestEnvironmentsAndLimitsStayDistinct, TestRetainedAmendmentIsAnotherSubject, TestFailureStopsFurtherWork, TestResultForEarlierAgreementIsLate | Added after the implementation. The last three cover rules that survived deliberate faults in the code. |

A temporary probe read a scripted bounded delivery from a real daemon's PostgreSQL. Inspection reported it
unaccepted during discovery, and accepted once released and once Delivered. The probe is not in the tree.

With six Designs holding 606 Candidates and 1,818 checks, one run on a development host took 28 ms to inspect
a Candidate, 198 ms to inspect an Assembly of all six and 450 ms to assemble it.

## Limits

- The controller integration, stored Ledger, tools and combined journeys belong to `shipping-controller`.
  Nothing here shows that they work.
- The target's base is checked only when `Authorize` is called. It can move before the effect.
- An owner who replaces the environment of a source supersedes its Assemblies, even when checks are
  preserved. Assembling again finds the same commit and reuses its checks, but needs a new verdict.
- A merge driver configured in the repository still runs during a merge.
- Whether an interface check exercises the real interaction, and whether an equivalence is sound, is the
  author's judgment and the Reviewer's to challenge.
