# Evidence and evaluation

[Delivery specification](../delivery.md) · Target behavior. The owner should be able to point to a behavior and say:
**“This didn't exist. Now it does. And this is how we know.”** Preserving working behavior and exposing uncertainty
matter just as much as demonstrating a new feature.

## Two ways to read a Design

**By behavior:** show the agreed Blueprint revision alongside before, demonstrated Candidate and actual delivered
behavior. Allow inspection of the underlying material in each cell. For a UI, compare an agreed simulator with the
implementation and what reached the device. For a query, compare plans and work performed. For a protocol, compare
exchanges including failure and recovery. This illustrative view is for a single Design in progress:

| Behavior | Before | Expected | Candidate | Delivered behavior |
|---|---|---|---|---|
| Select provider | Unsupported | Start a conversation | CLI transcript demonstrates start | Confirmed on target node |
| Interrupt output | Unavailable | Stop once, preserving partial text | Text case works; tool call disputed | Unknown |
| Resume on phone | Existing history | Same thread and read position | Replayed stored cursors | Awaiting device observation |
| Preserve tool restrictions | Refused out-of-scope writes | Continue to refuse | Control still passes | Unobserved |

A row's assessment is a judgment with an author and scope. These example labels are not a status enum. A summary
count cannot convert missing evidence into success. Open any row to see the original agreement, revisions, relevant
Changes, what was actually examined, contrary findings, limitations and what remains. A Design can span Releases.

**By work:** show the chronology of commissioning, decisions, Assignments, retained contributions, checks, Candidate
assembly, Review, corrections, publication attempts and outcomes. From any entry reach its evidence and affected
Blueprints. From a Change see who owns it, which contributions can proceed, what is waiting and why. The owner and an
authorized successor should be able to find an Assignment without knowing its session ID or reading a transcript.

## What to keep

- **Observation:** something actually observed. Preserve the subject, actor or capture source, time, host, exact
  revision or deployed version, relevant inputs and environment, result and artifact references where applicable.
  Distinguish an observed execution from a model's report, an owner's account and an inference. Never overwrite an
  observation to make a later conclusion look consistent.
- **Finding:** a judgment about what observations establish, contradict or leave uncertain. Retain the author,
  applicable behavior and Candidate or Release, supporting references and limitations. Retain the history when a
  finding is challenged, corrected, resolved or superseded. A concern awaiting reproduction is still worth recording.
- **Use:** link existing material to each conclusion it informs. One capture can inform several findings and one
  finding can inform several Blueprints. Applicability is a decision about a particular use, not a global flag on an
  observation. This relationship needs no separate model or approval cycle.

Capture ordinary work once at its source where possible. Include the actual selector, cases run and outcome when a
runner exposes them. Record relevant CLI transcripts, interaction sequences, UI state or accessibility trees, query
plans, resource profiles, protocol traces, fault injection, code inspection, deployment records, telemetry and owner
feedback. Visual artifacts can support human inspection; deterministic tests check behavior, never pixels. A test
runner's zero exit with no selected tests establishes that the runner exited successfully, not that a behavior worked.

Keep private data out of prompts and public artifacts. Capture only authorized material, redact credentials and
sensitive content before retention, enforce access on retrieval and respect retention policy. Record truncation,
redaction and unavailable or expired artifacts explicitly. Preserving history never requires retaining raw secrets.

## Evidence through the work

| Point | What to preserve | Who interprets it |
|---|---|---|
| Agreement | Concrete success, preservation and failure examples; important constraints | Owner and Director |
| Investigation | Current behavior and the reason an example fails, absence of a feature, a passing control or an initial measurement | Engineer |
| Implementation | Focused checks, changed behavior, partial results, surprises and unresolved questions as they occur | Implementer and Engineer |
| Assembly | Actual combined result, relevant inputs, before/after comparison and focused project tests | Engineer and Reviewer |
| Review and correction | Independent challenges, counterexamples, dispositions and what changed since the last investigation | Reviewer and responsible Engineer |
| Publication | Intended targets, attempts, actual effects, recovery and installed versions | Shipper |
| Fulfillment | Observed owner experience across Releases, unresolved gaps or accepted limitations and the reason for the final judgment | Director |

No additional model call is required just to collect an observation. No fixed number of artifacts, prescribed command
per behavior, or mandatory red/green pair per Assignment. Use meaningful test-first examples for new work. A
preservation control should pass before and after; an improvement needs comparable measurements. When adopting an
existing Candidate, reconstruct the comparison against its actual base if possible and label it retrospective. Never
claim a failing test ran during development without the original record.

When inputs change, show the relevant differences, including configuration, environment and merge interactions.
The responsible intelligence judges what still applies and investigates the gaps. Reuse observations whose inputs
and assertions still hold. Preserve project rules, required freshness and independent sampling on their actual
subjects. A documentation edit alone does not justify discarding every result; identical source alone does not
justify reusing a measurement after a changed deployment environment.

During correction or publication, [compare verification](operator.md#verification-during-assembly) with the
last applicable earlier Candidate. Start with the previous submission and follow older attempts if it lacks the
evidence you need. Keep failed and incomplete attempts visible alongside successful retries. For each check,
compare its actual selection and assertions with the behavior at risk, the changed paths and any inputs outside
the commit. Choose the smallest check that can expose a regression and explain what a broader run would settle.

## Independent acceptance

Use [bounded parallel Review](bounded-review.md) on the frozen Candidate. Five independent investigators
cover each group. Commission additional investigation only for a specific unresolved interaction. Keep findings separate through discovery and
consolidate equivalent failures during materiality. Commission a focused investigation only if its outcome could change the disposition. The accountable Reviewer considers these questions.

- **Conformance** — Does the assembly fulfill the Blueprints, including interactions and recovery?
- **Rigidity** — Does it add unsupported limits or unnecessary complexity?
- **Test parsimony** — What does each test establish, how might it break and can we keep that evidence at lower cost?
- **Security:** are authority, isolation, privacy and data integrity preserved?
- **Performance:** does the result hold up under representative data, load and concurrency?
- **Reliability and engineering quality:** what happens on interruption, retry, failure, unusual input and future modification?

Discovery derives counterexamples independently of Engineer captures. Materiality weighs those reports against existing observations. Ask for
a targeted measurement only when it distinguishes competing outcomes. One experimental Engineer
runs the probes. The Reviewer evaluates the evidence. If the investigation is inconclusive, record what could not be established. Send an actionable issue
to its Engineer, preserving the work. A later Review examines corrections and changed interactions on the new subject.
For separately published Changes, the Director still judges their combined delivered behavior. Reuse sound prior
investigations rather than rereading every diff by default.

For a scope comparison, test a large set of plausible recommendations together. Mix necessary
recovery behavior with a new owner obligation. Include a clean control. Vary upstream arguments
and ratings while holding commitments fixed and compare the actual Reviewer inputs. Check
separately whether real Reviewers catch cumulative burdens and preserve necessary corrections.

### Example: a controller replacement

Before replacement, record actual session histories, device registrations, acknowledgements, pending inbox items and
cursor positions without exposing conversation bodies. On a private copy exercise resumption, including the next event
after a stored cursor. Compare retained data after the real copy and restart. A rehearsal cannot establish production
continuity. Record a failed shutdown, rollback and subsequent successful attempt separately.

After deployment, observe whether active conversations advanced, check that holders survived and distinguish an actual
web reconnect from preserved Android registration. A phone owner's confirmation is a separate observation. A Finding
can conclude that continuity was demonstrated while still reporting a shutdown timeout. The Director judges the
limitation against the agreement. If it is material, resolve it before Delivered. There is no automatic return to work
after [fulfillment](state.md#released-and-delivered).

## Test Vada at three levels

| Assurance | How to establish it | What it cannot establish |
|---|---|---|
| Mechanical correctness | Deterministic tests of data, permissions, typed operations, return handling, execution and recovery | Whether a real model makes good decisions |
| Engineering competence | Representative assignments with real models, independent challenges and inspection of the resulting work | Whether the complete delivery system improves the owner's outcomes |
| Delivery effectiveness | Observe real commissions through acceptance and publication, including failures, costs and owner experience | That the same strategy will win for every future project |

For deterministic tests, use controlled clocks, signals and counted work. Exercise a restart between recording work
and notifying the recipient; duplicate requests; a completion racing reassignment; a revised agreement during Review;
a lost publication reply; independent progress while one worker waits; and a late wake after Delivered. Assert the
work is preserved, authority is respected, no effect is repeated blindly, and no new work starts on the closed Design.
Exercise the [return cases](interfaces.md#deliver-the-return-preserve-the-work), including valid but unhelpful prose.
Do not freeze a preferred sequence of agent calls into tests. Scripted peers test what Vada does with decisions.

For competence, challenge a real Engineer with a misleading successful check, ambiguous interfaces or a changed
requirement. Give the Reviewer a plausible bug that only appears when individually correct contributions interact.
Judge whether the actual behavior was investigated and corrected, not whether the models recited a prescribed plan.

## Evaluate real deliveries

Use ordinary work to build a representative history. A single capable Engineer working directly is the comparison
for delegated work. Include small direct Changes, wide parallel work with shared examples and tightly coupled recovery
problems. Do not start a separate evaluation service or spend on duplicate implementations by default.

- **Elapsed time:** record commission to Candidate, acceptance and publication separately. Identify the longest chain
  of dependencies, time waiting for resources, and work that could have overlapped. Summed worker time is not elapsed time.
- **Intelligence:** attribute requests, usage and cache writes by role and outcome where measured. Include preparation,
  context reloads, supervision, blocked returns, corrections and review. Distinguish list cost from subscription draw;
  flag missing attribution. Reuse the [usage ledger](../usage.md) rather than asking models to estimate consumption.
- **Quality:** record first-pass usable contributions, issues caught by assembly or Review, later reported defects,
  owner intervention, what reached the owner and what was left uncertain. Include unfinished work in comparisons.

Ask whether a fresh Engineer could continue from the retained record and whether the owner could assess the result
without the transcript. Use evidence from actual outcomes to revisit assignment size, staffing and wake behavior.
Neither a count of green tests nor a low price per Implementer turn is the objective.
