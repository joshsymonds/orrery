# Bounded parallel Review

**Agreement and controller behavior · 24 December 2026.** A commissioned Change gets one independent
search for defects. The controller freezes each Candidate and charges the work to the Changes it contains.
The Engineer gets the verified blockers in one correction batch. Focused closure checks the new revision, prior blockers and
affected interactions. Another commit, assembly, replacement Engineer, restart or check retry cannot
authorize more discovery.

## Why these defaults

A small historical sample of ten first Reviews had medians of 47 requests and almost 38 minutes.
Thirteen of 36 related revisions paired one implementation with its test. Repeating a broad search
after every edit would spend heavily on correlated examples. A partial reference graph split three
ways cut 366 edges by dependency versus 1,424 by size alone. Those edges represented only three
group pairs. At 15% overlap, both ends of 311 edges fit. At 20%, all 366 fit.

This motivates substantial groups, shared context and a single investigation per connected pair.
The estimates for those ten Candidates were 38 discovery starts using diff sizes or 43 using whole
files, before downstream stages. The pilot measured visibility. In a matched replay two short Opus
investigations both missed two reproduced failures, and other investigations exceeded a requested
five-minute limit. These samples establish neither recall nor speedup. Evaluate the whole process
with clean controls, known failures and independent reproduction. The useful precedent from earlier
pipelines is to separate discovery, reconciliation, materiality and bounded verification. Decisions
about impact belong to independent Reviewers.

## Evidence plan

Orrery reads the retained base and Candidate Git trees, including deletions. It rebuilds a portable
lexical index every time it plans discovery. A stale checkout, editor index or language service has
no authority. A matching identifier is a possible dependency. Matching implementation and test stems
have a stronger affinity across directories. Only changed lines and enclosing hunk headers nominate
unchanged consumers. Prefer matching test stems and scarce identifiers. Record gaps for names in
more than 16 unchanged files and for whole files beyond a quarter of one group across the plan.
This supplement counts against primary tokens. A largest-first packing pass prefers connected neighbors
then the lighter group. Whole files fit first. Large files split near line boundaries. The target is
64,000 primary source tokens per group, estimated at three bytes per token.

The plan records paths, blob IDs, byte ranges, change markers, estimated sizes and pair references.
Each side can see representative lines from the other within a separate overlap budget. An integration
Reviewer gets the cross-group index and shared source, with access to the exact checkout. Each packet
also carries the agreement, Blueprints including potentially missing behavior, constituent revisions
and check references. Investigators can follow links beyond their groups. Explicit limitations include
unresolved or dynamic names, unsupported syntax, binary files, clipped diff markers, oversized blobs,
map limits and omitted shared context. The map reads up to 16 MiB of blobs, prioritizing changed files,
with a 2 MiB file limit and 512 primary ranges. The plain Git diff and checkout remain available.
Investigators report coverage and gaps. Only the accountable Reviewer judges adequacy.

## Independent steps

The controller reserves IDs and checks the current subject on recovery, continuation, reads and writes.
These are fresh read-only Delivery steps on separate checkouts. Each has its own return and captures.
As for other read-only steps, scratch files leave a checkout warning in history. A valid return
remains usable because the retained Candidate and other steps are isolated.
Each stage closes before the next starts. The allowed handoffs are as follows.

| Stage | Assignment and return | Consumer |
|---|---|---|
| Discovery | Three independent Opus 5.6 high assignments per group for conformance including omissions, specified protective controls and their tests, and performance. One per connected unordered pair covers interactions. Each may submit zero or more claims and returns evidence and gaps. | The controller links identical failure, anchor and reproduction triples, retaining every Finding ID. |
| Materiality | A fresh Reviewer receives distinct claims. Each gets a reason and a blocking, advisory, excluded or gap disposition. | Verification receives retained claims individually. Exclusions remain visible. A scope gap blocks progress. |
| Verification | Fresh Reviewers receive only their assigned ID, falsifiable claim, anchor and reproduction alongside primary evidence. Independently confirm, refute or record a gap with evidence. | The accountable Reviewer receives the sealed evidence, limitations and check status. |
| Decision | Accept, request one correction batch, request essential check evidence or report inconclusive. Route verified blockers to constituent Changes with `correct`. The assembler owns unassigned blockers. | The controller applies routes together on a valid correction return. A confirmed blocking claim prevents acceptance. |
| Closure | A new Reviewer gets the prior and current revisions, delta and blocking IDs. Retest each as fixed, remaining or gap and explain affected interactions and prior evidence. | Only a favorable conclusion with every blocker fixed can pass. A regression or missing evidence goes to the Director. |

No finder contact, nested steps, general history or peer reads are offered. The controller allows
`capture`, the assigned stage action and inspection of the agreement, exact diff, own captures and
mandatory check receipts. The Steps service refuses calls bearing a Delivery session. As with the
rest of Delivery, this is isolation at the controller and tool boundary. Trusted local processes
with shell access share the operating system user. This does not sandbox a hostile process.

## Limits and recovery

The private agreement can set `reviewLimits`, for example
`{"capacity":8,"starts":64,"seconds":3600,"overlapPercent":20}`. These are the starting defaults.
Capacity limits concurrent Review steps per Design. The total spend allowance is in step starts
per Change, including later stages and interrupted work. A combined Candidate inherits the tightest
remaining bounds. A sealed Review carries forward unused time and starts. Time spent outside Review
on a correction, assembly or a grant decision does not consume this window. An open Review keeps
its absolute deadline even across restart. The controller charges reserved assignments up front. It reserves four later starts
and time for materiality, verification, decision and closure before discovery. Verification fan-out
must still leave room for decision and closure. A plan that cannot fit leaves a visible gap.

Each start has a five-minute absolute deadline within the Review window. The controller arms a timer,
stops overdue work and refuses late actions and conclusions. Pause and restart never refresh time.
Each assignment allows 15 capture calls. Discovery permits up to 32 claims per investigator, each field
up to 2,048 bytes. There is no minimum. The soft targets are 32,000 extra retrieved tokens, 16,000
generated tokens including reasoning where measurable, and 15 model requests. A capture is not a model
request. The step interface supplies no synchronous complete token, request or monetary meter. Unknown
consumption stays unknown. Use existing session usage where available. No request logging is required.

Inspect `work` for Review scope, budget, assignment IDs and the corresponding invocation records.
Use `findings` for claims and duplicate links, `observations` for captures and `history` for chronology.
An invalid or missing return, stopped step, deadline or essential evidence gap leaves Review incomplete.
An amendment or Director recommission supersedes the old subject. Late results remain historical.
A Director or owner may authorize one final discovery after an inconclusive Review, naming the Candidate
and concrete remaining risk. The original limits still apply. No third pass is available.
An interrupted closure still owes retests of the original blockers against the original delta after
a grant. A regression found during closure stops progress for the Director.

### Retesting a correction

After a completed inconclusive closure, the Director can record a Finding on the exact failed
Candidate and route it to a responsible Engineer. On a changed revision, one new independent
Reviewer gets the correction, delta, affected interactions and all outstanding blockers. Every
assigned Finding needs a fixed verdict. All mandatory checks remain due on the new Candidate.
A further regression requires a new Director decision and a new correction before another retest.
Each retest consumes the same remaining starts and time. It grants no new discovery.

An interrupted assignment, an unrelated Finding, a repeated revision or an uncovered investigation
gap cannot use this path. On upgrade, a current correction previously stopped at planning can
resume once under these same rules. Keep the failed planning record and carry forward only its
unspent budget. Respect pauses, supersession and fulfillment.

Mandatory checks run independently. A favorable Review cannot publish without all applicable checks.
A failed check goes to the assembling Engineer after a favorable or waiting decision. If Review
requests corrections, address failed checks alongside those corrections. For an inconclusive
Review the Director gets the handoff. Retry a failed check by Observation ID after setup repair.
Only a decision explicitly awaiting checks resumes on success. Submitting a code fix replaces the
old subject and requires focused closure and mandatory checks on the new Candidate.
Publication and Delivered retain their separate [authority and evidence requirements](state.md).

## Upgrade

The controller stores additive protobuf fields in the existing versioned Design record. No PostgreSQL
schema or request-ledger change is involved. Preserve prior verdicts, Findings, receipts and in-flight executions.
All single-Reviewer attempts for one Change together count as its first investigation. They carry
no bounded clock or start ledger. Each bounded discovery still consumes a pass and the existing
limits on time and starts still apply across revisions, assemblies and restarts.

For a completed, inconclusive legacy Review on an upgraded Design, the Director or owner can name
a specific risk and grant the remaining discovery on the current Candidate. A late answer routes to
the Director. Ordinary retry cannot restart the old protocol. If planning stopped before closure of
a correction, the final pass preserves the earlier Candidate for the retest. No grant confers acceptance,
clears a failed check or permits a third pass.

The owner can explicitly pin the original single-Reviewer protocol with `singleReviewer: true` at creation for older
clients. A bounded Design cannot switch back. Keep the controller and role tools on the same version.
