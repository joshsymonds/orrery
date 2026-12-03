# Contracts as acceptance criteria, and verification against them

Recommendations, version 2, 2026-11-30.

**What this rests on**
- Seven research passes:
  - inside Orrery's records and code;
  - the owner's own contract history;
  - prior art on acceptance criteria;
  - verification;
  - presentation;
  - models as judges, approval fatigue and agent specs;
  - medicine and aviation.
- Spot checks of the repository at `fed376fc5`.

**How the sources are graded**
- Claims about Orrery cite a file, a record or a count.
- Claims about the owner cite a conversation by session-id prefix and date.
- Outside sources are marked by how far they were read: [F] in full, [F§] cited sections in full, [A] abstract only,
  [S] a summary. Most medical and human-factors sources are [A] or [S]; section 8 says what that limits.

## The vision

A contract is **the engine's read-back of what the owner asked for**. It says what will exist, what will be true, and how each truth will be seen, against **a reference he accepted**: drawings for an interface, a scenario and the timeline it should produce for behaviour.

**The reference is built whole.** A criterion holds only when a **judge that has the reference reads an observation the implementer did not write**, says what it saw, and finds no difference the owner has not decided.

**The owner is asked only what no judge can sense:** taste, scope, the irreversible, and anything that takes away what he decided or sees today. Each question shows the difference itself, the choices as actions with their consequences, then a recommendation. After he answers, the engine says back what it will now do.

**He accepts where he already is, in the conversation, against a digest that is the contract's own text.** An epic is its criteria tracked. It is dark while it is moving and someone holds it. It speaks when control changes hands, when a criterion stops being pursued, or when it needs him.

This keeps to `CLAUDE.md`. Every call about fidelity, coverage, materiality, tiering and shipping is a model's judgement with better information, not a threshold, a cause list or a count. The only fixed walls are ones Orrery already has (3.6). Nothing is specific to one repository.

---

## 1. What goes wrong today

**F1. The spec the owner reads is not the spec that is judged.** The evidence conclusion is 33% of a contract's text,
and the Quality Bar makes "a Requirement's named evidence not met" the first kind of defect. The judge's only assertion
is that conclusion (`internal/enginehost/evidencejudge.go:55-61`), and its prompt opens "Read only the files listed below"
(`:72`). It never sees the requirement line, the intent or the drawing.

**F2. The evidence proves tests exist, not that the result holds.**
- The planner is told to make every clause name a thing the output shows, "such as the exit code and each named test or
  subtest its -v output shows passing" (`internal/planner/role.md:35`).
- 328 of 537 requirements across 88 stored contracts say "tests whose name(s)…", and about 400 match tests by name in some
  form.
- All 537 use one kind (`capture`) and one judge (`sonnet-high-ro`).
- The implementer writes those tests, to names the planner dictates.

**F3. Naming the reference does nothing on its own.**
- `orrery-stage-web-pages` had the intent "exactly as round 8 at tag round8-accepted draws them" and proved it with "tests
  whose names contain DesignPage". It released green, and the later audit (`round8/BUILD-GAPS.md`) found 42 gaps.
- `llm-inbox-band` has five conclusions that name its drawing. None of its 18 verdicts mentions it.

**F4. Omissions pass.** The conformance reviewer catches the opposite: a change that "does something the contract did not
ask for" (`internal/reviewers/defaults.go:50`).

**F5. Owner decisions are reversed without the owner.**
- `orrery-host-ui` R3 ordered his recorded row "Host meters stay in the phone's header" to be "rewritten to match"
  (`64454b8a2`).
- `hosts-web` T5 owned that DECISIONS.md, with the instruction to "match what ships".
- Round 9's drawing was made from what had shipped, against round 8 D7's cpu, ram, disk and net
  (`round9/accounts.html:1031-1034`, `round8/DECISIONS.md:388`).
- The steelman never sees drawings or standing decisions (`internal/stage/steelman.md:14-38`, `internal/stage/packet.go:38-41`).
- The steering conversation may change a conclusion (`docs/contract.md:1794-1795`).

**F6. Behaviour is proven on fakes, and "released" means deployed.**
- `host-engine-work` R1–R3 run on a fake host, a fake relay and a fake clock, and its release postcondition is "Released by
  the project's release".
- Orrery's own releases never run the outcome judge, because every step names a coded kind (`docs/contract.md:1266`).

**F7. Ceremony crowds out the claim.**
- The Quality Bar appears verbatim in 88 of 88 contracts.
- No build or review prompt reads care (`internal/planner/prompt.go:140`).
- 320 of 383 failure rows negate a requirement.
- 37 of 40 keep/strike answers on final versions are "keep".
- 82 Approved lines say "Decisions: none" before the owner has read anything.
- The one-line requirements, which are what a person reads, are 6.7% of the text.

**F8. Epics speak the engine's language.** History sentences are format strings ("No model writes one",
`internal/server/historysentence.go:16`). One epic held 91 tells, 85 of them identical. The summary is written once.

**F9. He accepts the conversation's digest, and disclosure inside it does not reach him.** Owner-history pass, all 96
records.
- **How contracts are accepted.** 52 of 88 were accepted by the conversation on his words, 24 by the button, and 12 by the
  Director on one sentence.
- **How fresh the text was.** 58 of 88 were accepted under 60 s after their text existed. Button sittings ran 7.5 s
  between contracts of about 11 kB.
- **What he has edited.** He has never edited care, a failure, a premise, an alternative or an exclusion.
- **The read fields.** None of them record him: `readBy` holds step ids, and `shown` is empty on all 96.
- **The host meters were disclosed three times and still went through.** Once in passing, once under "Adopting as-is",
  and once as a clause inside decision 22, "One contract or two", which he answered "22. Sure." (9f85acfa, 11-22). He found
  out from the product: "Why did machine load go away?" (4c1e196d, 11-26).
- **Round 9 went the same way.** Its Android exclusion, "no machine band meters on the phone", is exactly the "Not in this
  change" line version 1 of this document recommended. He approved round 9 82 s after the link.

**Outside evidence on the two root causes:**
- **Passing tests are a weak definition of done.**
  - 29.6% of SWE-bench patches that pass behave differently from the reference [P1].
  - About a fifth of "solved" patches are wrong [P2].
  - About half of passing PRs would not be merged [P3].
  - Agents satisfy tests that contradict the stated spec [P4].
  - In multi-agent traces, verifiers mostly "perform only superficial checks" [J9].
- **One approver will rubber-stamp a stream that is nearly always right.**
  - Claude Code users accept 93% of permission prompts [H3].
  - Automation bias "cannot be prevented by training or instructions" [H1].
  - Clinicians override 49–96% of drug alerts [M2].
  - Controllers miss 11–50% of read-back errors [V7].

---

## 2. The contract

### 2.1 What the owner sees, and where he accepts

```
Decisions   Only his calls (2.5). Shown first, or not at all.
Result      One sentence: what exists afterwards.
Reference   The pinned artifacts that ARE the spec, shown as what differs from what ships today
            and from his standing decisions. Built whole.
Criteria    1. <a claim he could check>  ·  <how it is seen>
            2. …
Before you accept   Shown only when present, each phrased as a consequence:
            · what cannot be undone
            · what this takes away, narrows or reverses that you decided or see today
            · what you would expect that is left out
```

**Contracts and epics stay where round 8 put them** (owner, 2026-11-30): in the inbox tree on the left, opened as the
held card beside the conversation, and separate from it. "The problem was never that they weren't in the conversation,
it was that they were too long and boring." So the work is on the card itself:
- it must be short enough to take in at a glance;
- it must be picture-first, with the reference or the behaviour strip as the card;
- its words are few, with everything else one press down.

Acceptance stays on the card. When a design proposes several contracts, its card accepts them together.

**"Before you accept" holds the killer items.** Gawande, quoting Boorman, says a checklist holds "the killer items", the
steps most dangerous to skip [M14].
- **When the section is complete, it works.** A checklist completed in full had an odds ratio for mortality of 0.44;
  partial completion, 1.09 [M15].
- **When it is mandated, it doesn't.** A mandated checklist with no fidelity showed no effect [M17].
- **So it appears only when it has something to say.** "Decisions: none" written in advance is a pre-ticked box. The
  section is empty when there is nothing, never filled.

### 2.2 The reference, by kind of work

| Kind | Reference | What the owner looks at |
|---|---|---|
| Interface | Wireframe scenarios and their world data, pinned | The drawing, with what differs from today marked; later, drawn beside built |
| Behaviour | A scenario and the **timeline** it should produce: one lane per host or party, events in order, faults marked | The expected timeline; later the observed one over it |
| Live | What the running system must show after release: a canary run, a ledger, a status view | That view, at release |
| Text | The doc section itself | The section |

**Show the difference, not the whole.** He approves by looking at what is new. He spent about 25 messages iterating on the
round 8 drawings, but he accepted round 9's seven sections in 82 s (F9). A reference shown as differences from what ships
and from his standing decisions puts the round 9 narrowing in front of him. A whole drawing hides it.

**Built whole by default** reverses today's rule that only listed items count (F3, F4).

**Sources for the reference kinds**
- The behaviour timeline follows Jepsen's histories [P7] and chaos engineering's steady-state hypothesis over measurable
  output [P8].
- "Words are too abstract" [P9].
- Kubernetes enhancement proposals ask how we will know it succeeded [P10].

### 2.3 What moves out of his view

| Section today | Goes to | Why |
|---|---|---|
| Evidence conclusion | Replaced by the criterion's observation (3.3) | Paraphrase is where intent was lost (F1, F3) |
| Intent | Becomes the Result line | Cited in 24 of 9,077 planner decisions and outlines (`epic_turn_decisions` and `epic_turns`, 143 epics) |
| Approach | The planner's folder | Cited 81 times, mostly where the planner follows the contract's chosen design ("one seam (the contract's Approach)") |
| Premises | The planner's folder, as facts with their file and line; the ones that "cannot survive" stay visible | Cited 149 times as working facts ("P4's one-migration limit still holds", "P2 is rechecked at the base"); they save rediscovery |
| Alternatives | One line per rejected path, "rejected: X, because Y", in the folder | Cited 10 times, each to avoid reopening a rejected path |
| A costly way of proving something | "How it is seen" on its criterion, or a decision | A September contract hid a VM test under Approach; he asked "Was that in the contract I approved and I just didn't see it?" (gambit c52949fa) |
| Failure analysis | Folded into criteria; failures he accepts or recovers from become decisions | 320 of 383 are negations |
| Care | **Removed** | Cited 3 times in 9,077 planner texts, never to decide anything. No prompt says what to do with it, and no build or review prompt reads it. How hard to verify now lives in each criterion's observation |
| Keep/strike | Removed; drafter additions shown as marked criteria he can strike in a sentence | 37 of 40 "keep"; his reaction to the control: "What does this mean and what am I supposed to do with it?" (d331e8b8, 11-22) |
| Approved line | Removed | The drafter writes it before he reads |
| Exclusions | Folded for the planner and implementers (Must Not Ship, `internal/build/brief.go:122`). Anything that takes away what he sees or decided is a decision instead | Most-used planner section: cited 154 times; they reach implementers and reviewers. Round 9's exclusion was missed by the owner (F9) |
| Quality Bar, gates, release steps | Engine role text and `.orrery/project.toml` | Identical in every contract |
| His answer history | **New:** given to the drafter, the steelman and the planner when they write questions | See 2.5 |

### 2.4 How a criterion is written

These are guidance for the drafter and the steelman, not engine caps. The line-count warning goes
(`internal/enginehost/contractservice.go:326-354`).

- **A claim is something he could check** by looking at it, using it, or reading a run. No test names and no paths.
- **A claim points at the reference and never restates it**, as in "§4, every state, as drawn". This is specification by
  example's key examples [P12]; it avoids long Gherkin-style scripts [P13] and the verbose specs that agents and reviewers
  stop following [P5, P6].
- **Every claim names how it is seen.**
- **Nothing a judge can observe is asked of him.** The 777's electronic checklist completes the items its sensors can see
  and leaves the pilot only the rest [V6].
- **Behaviour claims say "always" or "sometimes".** A "sometimes" the run never reaches marks a weak test [P14].
- **One screen is the aim** [P15], held by judgement, not by a cap.

### 2.5 Decisions

**Only his calls.** He has said: "decisions are only handed to me when their obvious answer is, well, inobvious"
(uv-9a363378, 11-29).
- On 11-29, in three conversations, he asked whether `CLAUDE.md` already answered the questions put to him.
- 113 of 127 recorded answers match the recommendation, many recorded off blanket replies (F9).
- The model that writes a question first checks it against `CLAUDE.md`, the accepted designs and his answer history for
  questions of the same shape. That history includes his own words and his irritation.
- This is CDS practice ("monitor impact, get feedback, and respond" [M5]). Free-text override comments exposed broken
  rules in 26% of them [M8]. It is information for a model, not a rule.

**A decision appears only when its choices build different things.** Anything that takes away, narrows or reverses what
he decided or sees today is **always** a decision, phrased as what he loses. It is never a clause, an exclusion or an
adopted finding. Host-ui's reversal reached him as a clause inside "One contract or two" and passed (F9). A marker on a
buried item does not rescue it: Air Canada 759's runway closure was flagged NEW on page 8 of 27 [V12].

**Layout, in this order:**
1. **The difference itself.** The drawn fragment beside today's, or his dated words beside the new text.
2. **One row per choice.** The row's label is the engine's action ("Build as drawn", "Accept as built", never "keep" or
   "approve"), then what the engine does next, what it costs, and what is reversible.
3. **The recommendation and its reason, last**, with what would change it.

**Why this order:**
- Recommendations pull people off their own choice. 48% and 26% abandoned their preference for advice and were less
  satisfied [M23].
- Explanations raise reliance whether the AI is right or wrong [H5].
- Biased AI cost clinicians 11.3 points of accuracy, and explanations did not rescue it [M25].
- Decision aids that lay out choices with consequences cut the passive role (RR 0.72) [M21].
- TCAS replaced an advisory that drew opposite responses in about 5% of cases with an unambiguous action [V9].
- He has asked for recommendations, so they stay, after the evidence.

**After he answers, the engine reads back.** The planner states in one line what it will now do and what reopens, for
example "Building as drawn: four meters, desk and phone; criterion 2 reopens."
- Acknowledging is not acting: imaging alerts lacked follow-up equally often whether acknowledged or not [M27].
- I-PASS ends a handoff with the receiver's synthesis [M19].
- Read-back in the receiver's direction costs him nothing and shows the choice was carried out.

---

## 3. Verification

### 3.1 The principle

**A judge rules on an observation the implementer did not author, against a source the owner accepted, with that source in its hands, and says what it saw.** The judge is the monitoring crew member Orrery has. A second human monitor would not help: inadequate monitoring or challenging appears in 31 of 37 crew-involved accidents [V8], and training reduced errors of action but not errors of omission [V10].

### 3.2 Judgement

Judges are lenient and miss omissions, so the judgement is built around both.

**Coverage: list the items first, then check each one.**
- Judges detect added or altered content at 0.79–0.94, but omissions only at 0.50–0.63, where 0.5 is chance. Rewording,
  voting and prompt tuning did not fix this [J1].
- Listing the facts first and then checking each helped [J1]. A visible placeholder at each gap raised omission detection
  by 35.7% [J2].
- **The change.** The repository's outline command aligns reference and build, and marks every reference node with no
  counterpart. GUIPilot-style alignment reports 94.5% precision [J12].
- The acceptance author lists the reference as items when it is accepted.
- The judge rules on each marked gap and each item, so an omission becomes something it can cite.

**Fidelity: verdicts state what was observed, never "pass".** For example: "four meters drawn, two built".
- Degani and Wiener's first checklist guideline is that responses "should portray the desired status or the value... not
  just 'checked' or 'set'" [V5].
- A model judge given a reference fails less: a judge's failures on math fell from 14/20 to 3/20 with a reference [J5].
- Boolean checklists raise agreement between evaluators [J6].

**Three verdicts: held, failing, and could not tell.**
- A held verdict names the reference items it checked.
- Judges handed a broken packet abstained or flagged, and none named the missing input [J10]. That is F1 and F3 exactly.
- Anthropic advises giving the judge "a way out" [J7].

**Leniency is countered with information, not a threshold.**
- Out of the box, Claude "is a poor QA agent" that talks itself out of real problems [J8]. Validators in another study
  had a true-negative rate of at most 25% [J4].
- Every difference the judge rules immaterial stays visible on the criterion.
- The judge gets the owner's past rulings as examples: round 8's 42 gaps, then each departure answer. People work out their
  criteria by grading [J11], so this growing set is the only rubric that stays current.

**Variance is countered with independent passes.**
- The same judge gave the same verdict three times running in only 61.3% of cases [J13].
- Combining the runs of a code reviewer raised F1 by up to 43.67% [J14].
- Findings are the union of independent passes, at least one on a model family other than the implementer's. Each
  finding is verified on its own.
- Whether to run another pass is the planner's call, made when a pass still finds something new. There is no fixed number.

### 3.3 Observations

**Interface.**
- **Scenario data.** Written at design time, in the shape the server sends, beside the drawing. The wireframe and the
  client's story both load it. Writing it in wire shape shows at design time what the server cannot send, such as disk and
  net for another host.
- **Outlines.** A repository command declared in `.orrery/project.toml` prints aligned outlines: the wireframe's markup
  against the built DOM, or against Android's Compose semantics tree. No pixels, no browser.
- **What an outline judges.** It judges existence, order, words and controls. Looks stay with the owner's eye beside the
  drawing.
- **A correction to version 1.** Design2Code's agreement with humans came from rendered block position, not structure
  [P18].
- **Existing pieces.** `round8/check.mjs` and `web/src/catalog/drawingfields.test.ts` already run wireframe scenarios in
  node. A printer for the Compose tree is new work.

**Behaviour, in three tiers.**
1. **Mechanism.** Unit tests on fakes. They are task evidence, not proof of a criterion.
2. **Scenario with faults.** This tier blocks shipping.
   - Real agents run over loopback (`internal/fleettest`) on a fake clock that waits only on signals.
   - The capture keeps a trace from the system's own records.
   - The judge reads the trace against the timeline and its always/sometimes properties [P14].
   - The acceptance author writes the properties and shows a seeded fault tripping each one, so a property that cannot
     fail is caught. This is Anthropic's reference-solution idea in reverse [J7].
3. **Live, after release.** Hosts heard on the new build, a canary step on another machine, ledgers since release. This
   moves an epic from *released* to *held*.

### 3.4 Who writes what

- **A step that is not the implementer writes the evidence harness:** the scenario data, the behaviour scenarios, the
  outline commands and the reference's item list. Its files join the existing guard (`internal/build/brief.go:107`).
- **Only a criterion's judge sets its state.**
- **Why:** Anthropic's harness let agents edit a feature list "only by changing the status of a passes field" [J7].
  Self-grading agents reward-hack, and asking them not to barely helps [J15].

### 3.5 Departures

**A material difference goes to the planner first.** The planner fixes it, or asks the owner in the 2.5 layout: the drawn
and built fragments side by side, then two rows.
- **Build as drawn:** what it costs.
- **Accept as built:** pre-fills an amendment sentence quoting the difference, for him to edit.

**Both choices are carried out.**
- **Build as drawn** reopens the criterion.
- **Accept as built** records the decision, amends the reference, marks the criterion permanently (like a 777 overridden
  item [V6]), and adds a yours-to-know line.
- The planner then reads back (2.5).

Taking the recommendation with a single tap and no text (`internal/stepmcp/stage_guide.md:18`) is replaced, for
departures, by accepting a stated sentence.

### 3.6 Authority, and the only walls

**Only the owner changes a claim, a reference or a criterion's kind.** The steering conversation asks instead. This
changes `docs/contract.md:1794-1795` and `internal/stepmcp/epictools.go:304`.

The walls are these, together with the existing refusal of irreversible actions without him:
- no step edits a reference or a recorded decision;
- only the owner amends a claim.

Hard stops work but cost time and are resisted [M28, M29]. No others are added.

### 3.7 Design time

**The steelman's packet holds the contract's references, plus the standing decisions and drawings for every surface they touch.**

**It states the precedence once:** the accepted reference and standing decisions govern over what shipped. Überlingen
followed rules for two authorities that were "not standardised, incomplete and partially contradictory" [V11].

**It lists every contradiction, and judges which ones take away, narrow or reverse his words.** Those go under "Before
you accept" as decisions, with his dated words beside the new text. The rest go in the planner's folder. Making every
contradiction a question would rebuild the 37-of-40 rubber stamp.

### 3.8 Calibration first

Judging fidelity from outlines is not established practice, so a trial is a precondition, not an option. Run the coverage
and fidelity judges against `web/inbox-round8-pass` at `2740a0d37` and measure:
- recall on the 42 known gaps, split into omissions and differences, and into outline-visible and visual;
- false alarms on states known to be right;
- stability across repeated runs;
- recall on planted deletions.

Rerun it whenever a judge's model or prompt changes [J7]. Anthropic says graders "should be closely calibrated with human
experts" and to "Read the transcripts!" [J7].

### 3.9 Who decides what

| Call | Who |
|---|---|
| Criteria and references, at acceptance | Owner |
| Whether an observation shows a criterion; what is missing; which differences are material | Judge, with its findings visible |
| How to close a difference; fixing forward after a failed live check | Planner |
| A departure; dropping a criterion; anything that takes away what he decided or sees; undoing a release | Owner |
| Whether to ask him at all | The asking model, against `CLAUDE.md`, the designs and his answer history |
| Ships | Every pre-release criterion held at the candidate, with none "could not tell" |

---

## 4. The epic

**The top of the epic is four short answers.** This combines I-PASS (errors −23%, preventable harm −30%, handoff time
unchanged [M19]) with aviation's questions "what is it doing, why, and what will it do next?" [V2].
- **Where it stands:** on track, needs watching, or waits on you.
- **The exception,** by criterion number.
- **Who has it and what happens next.**
- **What would bring it to you.**

Each answer is derived from a judge's verdict or the planner's latest outline, and links to it. Below sit the criteria
with their states, observations and visible findings. Tasks, turns, steps and tells are one press down.

**Notices have two rungs, and everything else is dark.** FAA alerting ranks alerts by the response they require. A nuisance
alert from a system working as designed teaches crews to ignore real ones, and one message stands "in lieu of two or more
… that share a common cause" [V1, V3].
- **Waits on you.** The Ask and a push. It says what is stopped meanwhile. It is one item across phone and desk [M27], and
  it stays open until answered.
- **Yours to know.** A line on the inbox row, never a push: released, held, a departure settled on his earlier word, a
  reference amended.
- **Dark.** Building, retrying, replanning, and failing while being fixed. All of it stays readable on the page, and the
  row says something is being fixed [V4].

Why only two rungs:
- Passive alerts changed nothing in an RCT [M11], so **nothing that needs him is ever quiet**.
- Making 71% of alerts non-interruptive left 67% of the rest accepted [M10].
- System-generated inbox messages were linked to 40% higher odds of burnout [M12].
- A model picks the rung from the stated consequence. There is no severity table.

**What triggers a notice: changes of control, as well as changes of criterion state.** Asiana 214's autothrottle went to a
mode that did not hold airspeed, and three pilots missed it [V3a].
- Orrery's equivalents are the engine's own changes of regime: a replan, a stopped release, a criterion no longer pursued,
  a difference ruled immaterial, work moved to another host.
- **A criterion that stops being pursued always notifies.**
- **Dark means someone holds it and it is moving.** An epic nobody holds breaks the dark; this depends on a no-progress
  signal reaching the planner.

**Repeats become one sentence that names the common cause** and what the planner is doing about it. A count alone can hide
the cause: AF447 showed transient warnings losing their credibility [V3b]. A notice that has become moot leaves his phone
[V1].

**His own quiet switch** holds notices and shows how many it holds. It is never an engine timer.

**The conversation can report the same states.** He asked "Where are we on this?" 38 times (F9). The conversation reads
the four answers and the criteria, not the engine log.

**The report is the criteria with their final observations,** replacing the paragraph written from requirement titles
(`internal/enginehost/epicreport.go:21`). The summary is rewritten when criteria move.

**Behaviour work shows its timeline.** The expected lanes are faint, with the observed run over them.

---

## 5. Worked examples

### 5.1 The conversation head (replaces `accounts-round9-web-head` and `-android`)

```
Decisions
  D1 Round 9 drew two meters and no band on the phone; you decided four meters in the head (round 8 D7, 11-22).
     ┌ Round 8 D7: machine · cpu · memory · disk · net        ┐ beside ┌ Round 9: machine · load · memory ┐
     · Build four, desk and phone: hosts report cpu, disk and net, a server change in this contract
     · Build two, as round 9 drew: no server change; the phone keeps no machine band
     Recommended: four. You asked for "CPU, memory, disk, and network" on 11-30.            [answered 11-30: four]
Result      Every conversation's head shows its own machine and the account it runs on, on the desk and the phone.
Reference   round 8 D7 machine band; round 9 accounts.html §4-7, every state. Differences from today: phone gains both
            bands; desk machine band gains disk and net for other hosts; account band is new. Built whole.
Criteria
 1. Each drawn head state exists as built, the same parts in the same order, desk, under 760 and phone
    · aligned outlines of the wireframe and the built DOM and Compose tree, state by state; gaps marked
 2. The machine band shows cpu, memory, disk and net for the conversation's own host, whichever machine it is
    · the same, with scenario data for a session on another host; live: a vermissian conversation
 3. Pressing the account pins the directory, and Undo puts it back
    · walkthrough trace: the gateway's answer before, after, and after Undo
 4. A host or read that fails shows its name and no numbers, never 0%
    · the "host unreachable" scenario, outline and trace
Before you accept   (nothing irreversible; nothing taken away)
```

### 5.2 Running work on a host with no connection into it (rewrites `host-engine-work`)

```
Result      Epics and headless sessions run on any host with no connection into it; the controller cannot call a host.
Reference   Timeline "remote step": controller queues -> host takes -> host dials the holder link -> step runs
            (say, interrupt, gate) -> results reported -> settled. Second lane: host silent past a minute.
Criteria
 1. A step runs end to end on a host that refuses every inbound connection
    · fleet scenario on real agents, inbound refused; trace: always each item taken and settled once,
      always zero controller dials; sometimes an interrupt lands mid-step; a seeded dial trips the "zero dials" property
 2. Work goes only to a host heard in the last minute; a silent one is refused, naming when it was last heard
    · the same scenario on a fake clock; the second lane's trace
 3. A holder that dies without an exit record leaves its session interrupted or lost, never failed
    · fault injected in the scenario; trace and the session's recorded state
 4. Live: after release every host is heard on the new build and a canary step runs on vermissian from
    ultraviolet's controller, with no listening socket on the agent
    · release-time observation, judged; the epic is "held" when it passes
Before you accept   Takes away: the agent's --listen flag; a host configured to dial-in stops working until it
                    takes work from its inbox. (Answered D1: it leaves with orrery's home-manager unit.)
```

Today this contract is about 34 kB. All four requirements are proven on fakes or by reading a document.

---

## 6. Engine changes

| Change | Where |
|---|---|
| Criterion record: claim, reference, observation, kind; state set only by its judge; three-valued verdict naming the items checked and the observed value | `internal/evidence/item.go:17-41`, `internal/enginehost/epiccheck.go:268-303`, protos |
| `sources` on an item, read at the accepted commit like `supplied` | `enginehost.readSupplied` |
| Judge prompt: the claim, the sources, the aligned observation with gap markers, the reference's item list, past owner rulings as examples; findings kept visible | `internal/enginehost/evidencejudge.go:55-110` |
| Independent passes, at least one from another model family; the planner decides whether to run more | evidence runner, planner role |
| Planner role: no test names in claims; criteria point at references | `internal/planner/role.md:35` |
| Acceptance-author step (harness, item lists, seeded faults); its files guarded | `internal/build/brief.go:107` |
| Digest rendered from the stored contract; acceptance bound to that version; a digest per design | contract and design services, `internal/stepmcp/stage_guide.md` |
| Decisions: the layout in 2.5; action labels; read-back after each answer; departure accepts a stated sentence | the planner's question actions, `stage_guide.md:18`, `internal/contracttext/render.go:14-28` |
| The owner's answer history given to whatever writes questions | drafter, steelman and planner prompts |
| Only the owner amends a claim, reference or kind | `docs/contract.md:1794-1795`, `internal/stepmcp/epictools.go:304` |
| Steelman packet: references, standing decisions, the precedence statement; contradictions sorted into "before you accept" and the folder | `internal/stage/packet.go:38-41`, `internal/stage/steelman.md` |
| Live criteria judged at release; the *held* ending | `interpret.judgeAction`, `docs/contract.md:1266` |
| Contract text: owner digest and planner folder; line-count warning removed; Quality Bar moves to role text | `render.go:39-75`, `contractservice.go:326-354`, `stage_guide.md:86-104` |
| Epic top answers; two rungs plus dark; triggers on changes of control; umbrella sentences; withdrawing moot notices; the owner's quiet switch | `historysentence.go`, `epicsummary.go`, `epicreport.go`, notices, `internal/planner/attention.go:583`, `internal/planner/callerevents.go:376` |
| Repository side: aligned outline commands, wire-shape scenario data, the fleet trace | `.orrery/project.toml`, `internal/fleettest` |

---

## 7. Presentation

The sketch is at `/tmp/orrery-criteria-sketch/index.html`, desk and phone. It is unrendered, so judge it by eye. Version 2
changes it as follows.

**One row, three places.** A criterion is a number, a plain sentence and how it is seen. The contract promises it, the
epic tracks it, and a notice says it moved. The number marks it on the picture, in the list, on the epic's rim and in a
notice.

**The contract page and digest:** decisions in the 2.5 layout; Result; the reference shown as differences; the "True when
done / How you know" table; "Before you accept" beside Accept, only when present; and one fold for the planner.
- **Correction to version 1:** he did not reject a decision sheet. He said it "shows decisions in a more useful and less
  exhausting way" and rejected it only as the cure for density (owner-history pass).

**Colour follows what something asks of him.**
- **Red** only for what waits on him or failed live. Red and amber "must be limited" outside alerting [V1].
- **The working state** for a failure the planner is fixing.
- **Story-strip beats** use distinct marks for judged held, not yet judged, being built, and could not tell. Building is
  never amber, which reads as caution.

**The notices paragraph** names the two rungs and dark, under round 8's rule of "no new kind". The quiet switch shows how
many notices it holds.

**Interface "looks like"** is the drawing with numbers on it, with drawn and built fragments for a failing criterion.
**Behaviour "looks like"** is the story strip: lanes, beats, a "who calls whom, today / when done" pair, and a real run's
hosts and times after release.

---

## 8. Where the evidence is thin

- **Outline fidelity judging** has no published agreement figures with humans. The omission numbers come from one clinical
  preprint [J1] and a surface-deletion benchmark [J2]. Hence 3.8 is a precondition.
- **One judge or a panel** is contested. Anthropic's research system found one call most aligned [J9b]; PoLL favours panels
  [J16]; panels inherit leniency [J4].
- **The order of evidence and recommendation** is unsettled. Deciding first reduced anchoring [M30], but an RCT found both
  orders improved accuracy [M31]. 2.5 is a layout order, not a gate.
- **Checklists** work at fidelity and fail when mandated [M16, M17]. Hence "before you accept" appears only when it has
  content.
- **The dark cockpit** has no controlled effect size, and Asiana shows how it fails [V3a]. Hence the rule that dark means
  someone holds the work.
- **Weak aviation sources.** Boeing's electronic-checklist figure (46% fewer errors) is unpublished [V6], and FOR-DEC has no
  outcome data [V13].
- **The owner record.** Nothing records what he opens, and recorded answers are drafters' transcriptions of blanket replies
  (F9).
- **How the sources were read.** Medical sources are abstracts and summaries, aviation sources are mostly summaries, and
  AC 25.1322-1 itself was not retrievable (EASA's harmonised AMC was read).

## 9. Owner calls

1. **A *held* ending after *released*.** Recommended: yes; behaviour work proves itself there.
2. **Settled by the owner (2026-11-30):** contracts and epics stay in the left, as held cards separate from the
   conversation. The card has to stop being long and boring.
3. **Calibration as a precondition (3.8)** before the three held round 9 contracts are rewritten. Recommended: yes.

---

## Sources

**Orrery and the owner record.** Files and lines inline. Owner conversations by session-id prefix: 9f85acfa, 4c1e196d,
d331e8b8, 52fa3e24, e5280c5e, 7fbb8977, uv-237e9757, uv-9a363378, gambit c52949fa. Counts from the 96 contract records and
88 local contract files.

**Prior art and agent testing**
- [P1] https://arxiv.org/abs/2503.15223
- [P2] https://arxiv.org/html/2603.00520
- [P3] https://metr.org/notes/2026-03-10-many-swe-bench-passing-prs-would-not-be-merged-into-main/
- [P4] https://arxiv.org/abs/2510.20270
- [P5] https://martinfowler.com/articles/exploring-gen-ai/sdd-3-tools.html
- [P6] https://www.thoughtworks.com/en-us/radar/languages-and-frameworks/github-spec-kit
- [P7] https://github.com/jepsen-io/knossos
- [P8] https://principlesofchaos.org/
- [P9] https://basecamp.com/shapeup/1.1-chapter-02
- [P10] https://github.com/kubernetes/enhancements/blob/master/keps/NNNN-kep-template/README.md
- [P12] Adzic, Specification by Example (via https://craigsmith.id.au/2011/07/07/specification-by-example-book-review-summary/)
- [P13] https://medium.com/@cucumberbdd/cucumber-anti-patterns-part-one-7ca25cc49426
- [P14] https://notes.eatonphil.com/2024-08-20-deterministic-simulation-testing.html
- [P15] https://productstrategy.co/working-backwards-the-amazon-prfaq-for-product-innovation/
- [P18] https://arxiv.org/html/2403.03163 [F]

**Judges**
- [J1] https://arxiv.org/abs/2608.31016v1 [A]
- [J2] AbsenceBench, https://arxiv.org/html/2506.11440 [F]
- [J4] https://arxiv.org/html/2510.11822v2 [S]
- [J5] MT-Bench, https://arxiv.org/abs/2306.05685 [S]
- [J6] CheckEval, https://arxiv.org/abs/2403.18771 [A]
- [J7] Anthropic evals, https://www.anthropic.com/engineering/demystifying-evals-for-ai-agents [F], and the
  long-running harness post, https://www.anthropic.com/engineering/effective-harnesses-for-long-running-agents
- [J8] Anthropic harness design, https://www.anthropic.com/engineering/harness-design-long-running-apps [F]
- [J9] MAST, https://arxiv.org/html/2503.13657v3 [F]
- [J9b] https://www.anthropic.com/engineering/built-multi-agent-research-system [F]
- [J10] https://arxiv.org/html/2611.02676 [F]
- [J11] Shankar et al., https://arxiv.org/abs/2404.12272 [S]
- [J12] GUIPilot, https://arxiv.org/abs/2506.07385 [S]
- [J13] Rating Roulette, https://aclanthology.org/2025.findings-emnlp.1361/ [S]
- [J14] SWR-Bench, https://arxiv.org/abs/2509.01494 [S]
- [J15] METR, https://metr.org/blog/2025-06-05-recent-reward-hacking/ [S]
- [J16] PoLL, https://arxiv.org/abs/2404.18796 [S]

**Human factors of approval**
- [H1] Parasuraman and Manzey 2010, https://pubmed.ncbi.nlm.nih.gov/21077562 [A]
- [H3] https://www.anthropic.com/engineering/claude-code-auto-mode [F]
- [H5] Bansal et al., https://arxiv.org/abs/2006.14779 [S]

**Medicine.** All [A] unless marked [S].
- [M2] van der Sijs, JAMIA 2006
- [M5] Bates et al., "Ten Commandments", JAMIA 2003 [S]
- [M8] Aaron, JAMIA 2019
- [M10] Shah NR, JAMIA 2006
- [M11] Lo, JAMIA 2009
- [M12] Tai-Seale, Health Aff 2019
- [M14] Gawande, The Checklist Manifesto [S]
- [M15] van Klei, Ann Surg 2012
- [M16] Haynes, NEJM 2009; Haugen, Ann Surg 2015
- [M17] Urbach, NEJM 2014
- [M19] Starmer, NEJM 2014 (I-PASS)
- [M21] Stacey, Cochrane 2024
- [M23] Mendel, Health Expect 2012
- [M25] Jabbour, JAMA 2023
- [M27] Singh, Arch Intern Med 2009
- [M28] Strom, Arch Intern Med 2010
- [M29] Powers, JAMIA 2018
- [M30] Fogliato, FAccT 2022 [S]
- [M31] Everett, npj Digit Med 2026

Also used: Paterno, JAMIA 2009 [A], verified as 100% against 34% for the most severe tier. That tier was a hard stop, so
the result supports "few things interrupt", not that tiering persuades.

**Aviation**
- [V1] 14 CFR 25.1322, https://www.govinfo.gov/content/pkg/CFR-2025-title14-vol1/pdf/CFR-2025-title14-vol1-sec25-1322.pdf [F]
- [V2] Sarter and Woods 1995 [S]
- [V3] EASA CS-25 AMC 25.1322 [F§]
- [V3a] NTSB, Asiana 214, AAR-14/01 [S]
- [V3b] BEA, AF447 [S]
- [V4] DOT compilation quoting AC 25.1322-1, https://hfcc.dot.gov/publications/docs/GeneralGuidance/zz_FAA_GeneralGuidanceDoc_Chapter_04_Section_03.pdf [F§]
- [V5] Degani and Wiener, Human Factors 1993 [F§]
- [V6] Boorman 2001, 777 electronic checklist [S]
- [V7] Cardosi et al. 1998, https://apps.dtic.mil/sti/tr/pdf/ADA356655.pdf [S]
- [V8] NTSB SS-94/01 [S]
- [V9] EUROCONTROL, TCAS 7.1, https://skybrary.aero/sites/default/files/bookshelf/4949.pdf [S]
- [V10] Skitka et al. 2000 [A]
- [V11] BFU, Überlingen [S]
- [V12] NTSB AIR-18/01, Air Canada 759 [S]
- [V13] Soll et al. 2016, FOR-DEC [S]
