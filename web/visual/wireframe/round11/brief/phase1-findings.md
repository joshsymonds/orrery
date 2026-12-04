# Phase 1 findings for the contracts and epics redesign (2026-11-30)

Three research passes ran after recommendations.md v2: visual precedents, workflow precedents, and a cruft audit of
Orrery's own store. This file is the brief for the designer. It is condensed from their reports; sources are cited there
and summarised here.

---

## A. Visual precedents to take

1. **Chromatic snapshot review → departures and verification.**
   - **Layout.** One change per screen. At the desk, baseline and new sit side by side; on the phone, one frame flips
     between baseline and new in place.
   - **Actions.** Two buttons whose effect on the reference is stated: Accept updates the baseline, and Deny keeps the
     original.
   - **Leave out** the pixel overlay (judges read outlines) and batch accept of many changes, which would rebuild the
     rubber stamp.

2. **Figma Dev Mode "Compare changes" → the reference shown as differences.**
   - **Layout.** A short list of changed layers labelled Added, Changed or Removed. Clicking a row zooms the drawing to
     that layer.
   - **Order.** Removed rows come first. "Machine band: removed on phone" would have been round 9's first row.

3. **Jepsen timeline and Marey's train schedule → the behaviour picture.**
   - **Lanes.** One lane per party, with the fault injector in a lane of its own drawn first. Order matters more than
     clock scale.
   - **Marks.** Three beat marks: ok, failed, indeterminate. Indeterminate is "could not tell".
   - **Overlay.** Tufte's overlay of expected and observed becomes expected beats faint or dashed, with the observed run
     solid over them.

4. **Temporal's timeline and compact view → collapse the machinery.**
   - Scheduled, started and completed become one row. One-off events are points.
   - A retry is a small count on the beat, never a row per attempt. That is the answer to 85 identical tells.

5. **Parcel tracking (Chewy, Baymard) → the epic's head.** A status sentence first, then a short fixed strip of stages,
   then history. There is no ETA; "what would bring it to you" takes that line.

6. **Shape Up breadboards and the Airbnb storyboard → drawing flows that have no wireframe.**
   - **Breadboard.** A place is an underlined name, its affordances are listed beneath, and arrows run between places. An
     undecided item ends in "?".
   - **Storyboard.** Criterion numbers are pinned under the frame where each is seen.

7. **Playwright trace viewer → a walkthrough observation.** A strip of Before / Action / After frames, with one red tick
   where it broke.

8. **Hill charts (the idea, not the curve) → per-criterion phase.**
   - Each criterion shows one of two phases: nothing observed yet, or observed and being closed.
   - A dot that stops moving is a raised hand. Saved snapshots show then and now.

9. **Linear project updates → standing in three words**: on track, needs watching, waits on you. An epic nobody holds
   gets a dashed outline; dashed already means "not yet" in SYSTEM.md.

10. **Live Activities → the phone.**
    - An epic is one item. Its compact form is the inbox row (rim plus a phrase), and the Ask is that same item expanded,
      never a second notice.
    - It updates only on change, and a released epic shows its final state once before going quiet.

11. **Statuspage's day bars → live criteria after release.** A short row of cells, one per judged observation since
    release. This is what "held" looks like.

12. **Things 3's project pie → confirms the existing rim**, the EpicMark: one segment per criterion. A full pie does not
    end the epic; release and held are explicit endings.

**Precedents to avoid**, because they draw the engine's machinery or long documents, which he doesn't read:
- pipeline graphs (GitHub Actions, Buildkite, Argo);
- trace waterfalls and Gantt charts (Honeycomb, Dagster);
- Airflow's grid;
- burn-up forecasts (Linear's project graph);
- agent plan documents (Cursor, Kiro's three documents, Jules's auto-approve timer);
- Devin's replay;
- the GitHub merge box, which is a list of checks and shows only that tests ran;
- Vercel's comment pins, which add a second place to talk;
- Graphite stacks.

**Recommended vocabulary**
- **Progress mark.** The rim, one segment per criterion, with the count in the centre.
  - Hollow: not yet observed.
  - Solid: judged held.
  - Hatched or split: could not tell.
  - Red: only for a live failure or something that waits on him.
  - Dashed: the criterion has stopped moving.
- **Reference display.** The drawing with criterion numbers pinned on it, beside an Added / Changed / Removed list,
  Removed first. Flows without a wireframe use a breadboard; behaviour uses the expected strip.
- **Criterion row.** The number, the claim in Inter, and "how it's seen" as a second line in `ink.3`. The row is the same
  in the contract, the epic and a notice. On the epic it adds one observed-value phrase in Maple Mono ("four drawn, two
  built").
- **Verification display.** Drawn and built fragments side by side at the desk, flipping on the phone, with the judge's
  sentence underneath. A walkthrough shows Before / After. When it reaches him, two action buttons, each stating its
  effect.
- **Behaviour picture.** The strip, with the fault lane first, retries as a count on the beat, three beat marks, and
  expected beats dashed beneath observed ones. After release, day cells.
- **Epic head.** Parcel order: the status sentence, a stage strip, who has it and what's next, what would bring it to
  him.
- **Notices.** One item that grows. A push never has a desk twin. A released epic shows its final state, then goes dark.

**Open colour call (the owner's).** SYSTEM.md makes `live` yellow, for running now. Aviation says building should never
read as amber.
- **Recommended:** keep yellow for the one step running now, and draw "building, not yet judged" as a hollow outline.
- **Alternative:** give building its own token.
- Draw the recommended version, with a toggle to the alternative.

---

## B. The workflow the views should reflect

**Findings**
- **Distant approvals.** Approval by someone far from the change slows delivery and adds no safety (DORA).
- **Reversibility decides who decides.** Amazon's two-way doors, Factory's autonomy levels, auto mode's tiers.
- **Waiting is the main cost** once agent throughput exceeds human attention: "corrections are cheap, and waiting is
  expensive" (OpenAI); escalate "only when judgment is required".
- **Each harness part is a guess about what the model can't do,** and goes stale (Anthropic).

**Six stages**

| Stage | What he sees | It pauses for him only when | Otherwise |
|---|---|---|---|
| 1. Shape | The conversation | Never by mechanism | Research and reproduction run when a model judges a question open |
| 2. Read-back and accept | The digest in the conversation, the same on the contract page | His accept: the one bet | The contradiction check runs while drafting |
| 3. Build | Per criterion: figuring out, building, judged held. Dark while moving | A one-way door not covered at accept; a criterion about to be dropped; no progress with no move left | Two-way-door questions are taken on the recommendation and recorded as "decided for you, undo: …"; building continues |
| 4. Verify, continuously | Judges' observations on each criterion | A departure | Findings go to the planner |
| 5. Land | Nothing, then a "yours to know" line | A release step with no undo | One landing lane per repository |
| 6. Hold | The live observation; the epic reads *held* | An undo that is itself irreversible | Fix forward, then report |

**Ceremonies the views must not draw, and what replaces them**
- The steelman's counted passes and its gate on Accept → a contradiction check only when the contract touches standing
  decisions or a one-way door.
- The finding ledger with its dispositions and freezes → one line per rejected path.
- Keep/strike → gone.
- Unanswered questions blocking Accept → "decided for you", for two-way doors.
- Serial red and cost runs before planning → run alongside.
- The task ladder ending in a gap → the no-progress signal goes to the planner.
- One frozen review at the end, then "ended with gaps" → criteria judged as candidates appear. A gap the planner won't
  pursue becomes a drop-a-criterion decision.
- Concurrent releases re-merging main → one landing lane.

---

## C. Cruft audit: Orrery's own store, 147 epics, 16–30 Nov

**Wall clock of the 102 released epics:** 939 h, median 4.7 h, p90 17.5 h.

| Share | What |
|---|---|
| 55% | Something running |
| 14% | A question open |
| 11% | In release with nothing running |
| 8% | Paused for a usage limit |
| 6% | Nothing running and no reason recorded |
| 5% | Waiting for a predecessor epic |

The median epic works 89% of its life. The cost is a tail: five epics hold 249 h of the 420 idle hours.

**Ranked sources of pause and waste**

1. **Questions that carry no decision: 173 questions, about 233 h open.**
   - 127 of 172 took the recommendation, and 50 were answered "retry".
   - Only about a dozen in two weeks were real owner calls.
   - Examples: "still waiting on another epic?" (56.9 h); "the reviewer is right, plan a correction" (22 h); "rerun the
     integrate once load falls" (7.8 h).
   - **Design implication:** a wait is drawn as a wait on its condition, never as a question. The view should make the
     few real questions rare and unmistakable.
2. **Release: 285 h from release start to Released.**
   - 47 of 119 epics had a failed release run, and 35 candidates were re-prepared because main moved.
   - **Design implication:** landing is one lane, shown as a position in a queue ("second to land"), not as retries.
3. **Verification volume.**
   - 1,086 integrates; the Done gate is 228 h of them (12.5 min each since gate boxes were denied).
   - 5,765 requirement runs: 45% re-confirmed a requirement already held, and 41% judged one not yet built.
   - **Design implication:** judging happens at the candidate, or when the planner asks. The epic shows each criterion's
     latest observation, never the run stack.
4. **Implementers stopping to ask for a file.**
   - 569 stops on 453 of 1,476 tasks: 523 granted, 2 refused, 116 implementer-hours.
   - **Design implication:** this is engine-internal, so nothing of it is drawn; it is removed.
5. **Wedges ended only by an outside kick: 31 kicks.** The stall detector has two blind spots.
   - **Design implication:** "nobody holds this" must be visible (the dashed outline), and dark must mean someone holds
     it and it is moving.
6. **Ceremony that never changed an outcome.**
   - Task red runs since 18 Nov.
   - The `cost` node: 82 of 82 passed.
   - The design judge: 70 of 71 held.
   - The planner turn after a clean review: 59 of 59 changed nothing.
   - The file-grant stop.

   These earn their place:
   - Floor review fails 10.5% of the time.
   - `test_parsimony` fails 17.5%.
   - The epic review confirmed findings in 71 of 130 epics.
   - The release reviewer made 5 refusals.
   - Security found 5 issues, all confirmed.

**Notices**
- 2,587 tells in all; 1,931 of them ref moves meant for no one.
- To the owner: 421, a median of 2 per epic. About 250 of those were engine progress needing nothing: merge failures,
  "release resumed", "goes back to planning".

**What the recommendations miss**
- When judging runs. Answer: at the candidate, or when the planner asks.
- That the planner may change how a criterion is observed. Only the claim is the owner's.
- A steerer holding a question for days.
- Release contention.
- The three mechanisms above: file grants, the stall blind spots, and the pre-plan nodes.

---

## D. Already established (recommendations.md v2, and the owner)

- **He accepts in the conversation, from its digest, usually within a minute.** He has said he doesn't read contracts.
- **He reacts to drawings** (about 25 messages iterating on round 8) **and to the built product.**
- **Anything that takes away what he decided or sees is its own question,** phrased as what he loses.
- **Questions follow one layout:** the difference first, then choices labelled as actions with their consequence and
  undo, then the recommendation last, then a one-line read-back after he answers.
- **Notices have two rungs, "waits on you" and "yours to know", and are otherwise dark.** Notices also fire when control
  changes hands. A criterion that is dropped always notifies.
- **Judges state the observed value.** There are three verdicts: held, failing, could not tell.
- **Care is removed.** Approach, premises, alternatives and exclusions go to the planner's folder.
- **The phone is one item that grows into the Ask.**
- **Design language:** web/visual/system/SYSTEM.md, tokens.css and OWNER-NOTES.md; round 8's DECISIONS.md (calm, every
  row says what it is, one loud thing which is the Ask, Inter for reading text and Maple Mono for machine text, his rim
  and held-card layout).
