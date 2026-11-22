# Round 8, revised: what only the owner can decide

Each has its options and what is drawn. The corrections of `[C L2230 63c9ab18]` settled the questions the first
version asked about starting a design, who starts a steelman pass, splitting, and the confirm on Accept; those are
gone. Question 4 came with the feedback of `[C L2290 d4bc3c81]`; questions 1, 3 and 6 with the removal of the action
bar `[C L2397 860e5c06]`; 3a with `[C L2488 7487fffb]`; 3b with `[C L2514 a88f560b]`. What I would change in his process is not here: it is in `PROPOSALS.md`.

## 1. A conversation steering several designs: is a short list in the head enough?

The action bar is gone `[C L2397 860e5c06]`. What a conversation works on is one line in its head. With one design
that line is the design. With several it is a short list.

- **A short list on the one line, then "all N"** (as drawn): up to three designs with their faces, names and states,
  the one that asks in attention; "all" opens an overview of them under the subject's row. `subject-many`,
  `subject-many-open`
- **The overview is the head**: a conversation with more than one design shows a few lines, one per design. More is
  seen without a press; the head grows, and the chat starts lower.
- **One line that only counts**: "Working on 4 designs · 1 asks". The calmest, and it names nothing.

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

## 3. The pane opened from a running thing

A pane opened from the subject sits in the subject's bracket. A pane opened from an activity line cannot: the line
is at the foot of the chat and the pane is beside it. Drawn: that pane is a card of its own on the side's ground, the
line is lit in the bracket's colour, and the pane has a spine in that colour. `activity-open`

- **As drawn.**
- **Open it in the chat**, unfolding under its line, as a tool line unfolds. Nothing has to be joined; a long detail
  pushes the composer down.

Recommendation: **as drawn**, and it is the weaker of the two joins. Say if it reads as unattached.

## 3a. What colour is the bracket?

The bracket (the subject's band, the spine down the pane's side, the foot under it) carries the link between a subject
and its open pane. Its first colour, the focus colour at full strength, was wrong `[C L2488 7487fffb]`. Only your eye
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

With the bar, each epic had a tile beside the chat. Now a design's epics are in the subject's words ("4 contracts ·
1 released · 2 building"), in the inbox's tree, and in the design once it is open.

- **As drawn**: words in the subject; the design's face is a dot per contract in its epic's colour.
- **A mark per epic on the subject's line**, after the words: the requirement rims, small. More is seen at a glance;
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
