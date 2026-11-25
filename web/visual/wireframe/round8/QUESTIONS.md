# Round 8, revised: what only the owner can decide

Each has its options and what is drawn. The corrections of `[C L2230 63c9ab18]` settled the questions the first
version asked about starting a design, who starts a steelman pass, splitting, and the confirm on Accept; those are
gone. Question 4 came with the feedback of `[C L2290 d4bc3c81]`; questions 1, 3 and 6 with the removal of the action
bar `[C L2397 860e5c06]`; 3a with `[C L2488 7487fffb]`; 3b with `[C L2514 a88f560b]`. What I would change in his process is not here: it is in `PROPOSALS.md`.

## 1. A conversation steering several designs: are two names and "+N" in the title enough?

The action bar is gone `[C L2397 860e5c06]`, and so is the "Working on" row (D9). What a conversation works on is
named in its title row. With one design the title names it. With several it names two, then "+N".

- **Two names, then "+N"** (as drawn; one on the phone): "+N" opens the list of all of them, in the middle.
  `subject-many`, `subject-many-open`
- **A count only**: "4 designs" after the title, opening the list. The calmest, and it names nothing.

Recommendation: **as drawn, if several designs is the exception.** If the Director's conversation is normally working
three or more designs, the line is the wrong size for the job and I would make the second option the default for that
conversation: one line per design, capped at four. That turns on how you use the Director, which I cannot see from
the drawings: is one conversation with several designs the normal case, or a busy day?

## 2. Does a steelman pass that failed, or came back blocked, use up the budget?

One discovery and at most one closure is decided. It does not say what a pass is when it read nothing.

- **No: it is still left, and the Director runs it again** (as drawn). `steelman-blocked`, `steelman-failed`,
  `closure-blocked`
- **Yes: any return uses it.** A design whose discovery came back blocked would then be proposed with no steelman.
- **A failed step no, a blocked verdict yes.** Blocked is the steelman's own word, and it did run.

Recommendation: **no, for both**. The records hold one blocked verdict in 260 logs, so this is rare either way.

## 3. How does what was opened join the inbox and its conversation? Settled

"Held is good. It needs a couple items of polish." `[C L3191 586facda]`. The conversation holds what it opened, and it
is the default (`DECISIONS.md` D12). The three other drawings stay in the COMPARE group for the record. Polish is
coming one item at a time; the first, the inbox's tree, is D13.

**3.1, the open row. Settled.** "Yes, a little too quiet. It should be a more obvious color."
`[C L3217 f1e79e48]`. The row of what is open, its neck and the spine of its card are one colour of their own, the
focus role at a third of its strength (`DECISIONS.md` D14). `subject-open`

Still mine until you say otherwise, and each visible in `subject-open`:

- **A conversation that owns nothing is a plain row** of its project, not a block of one row. So a project's card
  mixes rows and blocks.
- **A running thing opens as a card too**, like a design (`activity-open`).
- **The phone's sheet still closes with an X at its right.** You said Close was on the wrong side of the card and
  should say it collapses back from whence it came, and the card now has Fold back at its left (D15). The sheet came
  from its name in the title, above it, and `motion-close` on the phone folds it up into the band there.
  Recommended: give the sheet the same Fold back, at the left of its head on the spine, with an arrow up toward the
  title, in place of the X. Not drawn until you say.
- **How far the card travels as it rises.** It starts at 0.86 of its width and half its height, about the point where
  its neck comes in (`motion-open`, Play). That is my eye's guess at "pops up from its row" without a lurch; say if
  it should be bolder or plainer.
  **Answered: bolder** (2026-11-24): "When I click on an epic, the animation expand it is a bit weak." Two candidates
  are drawn beside D16 in "Compare: how strongly a card rises", each opening, switching and folding back, with Play
  and slow: `compare-rise-bolder-open` (from half its width and a fifth of its height, 48 away, 450ms, after the neck
  starts) and `compare-rise-boldest-open` (from a quarter by a twelfth, 72 away, 560ms, a slight overshoot). The
  values are in css/move.css; the chosen one becomes D20 and moves into the system's tokens.

## 3a. What colour is the bracket?

The bracket (at the desk the tab in the inbox, the block of the conversation whose work is open; on the
phone the lit name, the band under the head, the spine down the sheet's side and the foot under it)
carries the link between a name in the title and its open pane. Its first colour, the focus colour at full strength, was wrong `[C L2488 7487fffb]`. Only your eye
can pick the next one, so three are drawn for the same open pane, on the desk and the phone:

- **`surface-raised`** (the default everywhere): the system's ground for an open row. No hue. `compare-bracket-raised`
- **`role-focus-fill` over `surface-page`, outlined with `role-focus-line`**: the system's tint of the focus colour.
  A faint hue. `compare-bracket-tint`
- **`surface-pressed`**: the colour of a firm line, drawn thick. No hue, and the strongest of the three.
  `compare-bracket-firm`

Recommendation: **`surface-raised`**. It is what the system already means by "open", and without a hue it cannot be
the loud thing on a page. If it is too quiet to carry the link, take `surface-pressed` before the tint: the tint's
hairline is thin where the spine needs to be seen.

## 3b. Does the machine's row belong in every conversation's head?

"It's not clear what's there and why, why it needs to be there" `[C L2514 a88f560b]`. I read "the top toolbar" as the
conversation's head. Two of its three rows are about the conversation. The third, the machine, is about the host, and
it is the same in every conversation on that host. You chose it twice: "Host meters stay in the phone's header"
(`../round6/DECISIONS.md:184`) and the band itself (round 7, A4). So it is kept, and now begins with the word
"machine". The choice is yours to reopen:

- **Always there** (as drawn, your earlier decision).
- **There only when something is at warn or crit.** Otherwise the head is two rows, and `m` or More shows it. The
  meters keep their colours when shown.
- **Out of the conversation, into the inbox's foot**, since it is about the host and not this conversation. The
  collapsed inbox has no room for it, and the phone would need another place.

Recommendation: **only when something is at warn or crit.** It answers "why it needs to be there" directly: it is
there when the machine needs you. I have not drawn it, because it reverses two things you decided.

## 4. Question threads: three things to settle

Each question now has its own thread and box, in the conversation and in the design, and Accept
`[C L2290 d4bc3c81]`. Three choices inside that are mine so far:

- **An answer that is none of the options**: the Director reads it, says in the thread what it took it as, and settles
  it (as drawn, `question-not-option`). The other way is that it waits for you to confirm the reading, which is a
  second press on most answers.
- **Accept for a whole block**: one control that takes every recommendation of a message's questions, since you have
  answered "All as you say" and "Yes to all." before. Not drawn. I would add it.
- **The approach** is still chosen by a line in the conversation, since it is one thing and not a list
  (`design-approaches`). It could be a thread like any other question.

A finding's own control stays a second way, folded (`finding-on-page`), and Keep and Strike stay on their row
(`contract-additions`). Say if either should go.

## 5. Where does the work-by-requirement view belong?

Correction 6 asks for "a view of work that is being done from the contract perspective".

- **At the top of an accepted contract** (as drawn): the epic, then a row per requirement with its state, tasks and
  proof; the contract's own sections follow. The design's overview shows each contract's rim and its epic under it.
  `contract-work`, `design-epics-running`
- **In the design's overview as well**: every contract's requirements listed there, so one page shows all the work. It
  is long with four contracts.
- **In the epic's pane**, replacing its Requirements section.

Recommendation: **as drawn**. The rim on each row of the overview is the summary; the contract is the detail.

## 6. Are epics seen enough?

With the bar, each epic had a tile beside the chat. Now a design's epics are in its face in the title (a dot per contract, in its epic's colour), in the inbox's tree, and
in the design once it is open, whose head says "1 released · 2 building".

- **As drawn**: the design's face in the title, a dot per contract in its epic's colour; the words in its pane.
- **A mark per epic in the title**, after the design's name: the requirement rims, small. More is seen at a glance;
  the line gets long with six contracts.

Recommendation: **as drawn**. `subject-design-epics`

## 7. What happens to contracts that exist without a design?

- **Each becomes a design of one** when designs ship (recommended). One way to draw a contract. `design-of-one`
- **They stay as round 6 draws them** until accepted or set aside. Two contract pages for a while.

## 8. Can a second conversation work a design?

"It's something you can do in any session" `[C L2230 63c9ab18]` says any session can have one. It does not say whether
two can share one.

- **One conversation works a design; any other may read it** (as drawn), as an epic has one steerer.
  `design-two-convos`
- **Any conversation in the project may change it.** No refusal to explain, and two Directors can then write the same
  contract.

Recommendation: **one**. Moving a design to another conversation is not drawn; the only way on drawn is to continue
an ended conversation in a new one. `design-convo-ended`

## 9. An archived conversation whose design still waits on him

- **Round 6's rule** (as drawn): it stays waiting in Archived with its design, and returns at its next change.
  `design-convo-archived`
- **It cannot be archived** while its design has contracts proposed.

Recommendation: **round 6's rule**.

## 10. Where does the length signal turn?

"I am on the fence about the 40-line limit. Sometimes I love it and sometimes I hate it." `[C L580 queued]`. Drawn as
a warning from 41 lines and a stronger one from 61, never a refusal, both as settings. `contract-long`. Say if the
numbers should differ, or if the Director should still split by itself at 41.
