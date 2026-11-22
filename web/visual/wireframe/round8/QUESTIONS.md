# Round 8, revised: what only the owner can decide

Each has its options and what is drawn. The corrections of `[C L2230 63c9ab18]` settled the questions the first
version asked about starting a design, who starts a steelman pass, splitting, and the confirm on Accept; those are
gone. What I would change in his process is not here: it is in `PROPOSALS.md`.

## 1. Does a steelman pass that failed, or came back blocked, use up the budget?

One discovery and at most one closure is decided. It does not say what a pass is when it read nothing.

- **No: it is still left, and the Director runs it again** (as drawn). `steelman-blocked`, `steelman-failed`,
  `closure-blocked`
- **Yes: any return uses it.** A design whose discovery came back blocked would then be proposed with no steelman.
- **A failed step no, a blocked verdict yes.** Blocked is the steelman's own word, and it did run.

Recommendation: **no, for both**. The records hold one blocked verdict in 260 logs, so this is rare either way.

## 2. On the phone, is a row of tabs the right way to join a pane to the action bar?

Correction 3 asks for the join on every element, on the phone too. At the desk the lit tile and the pane share a
ground and an outline. The phone has no room for a bar beside a pane.

- **Tabs under the title: the conversation first, then each thing it holds** (as drawn). Opening a design is changing
  tab, the lit tab is joined to the page, and the chat tab returns. `bar-design`, `bar-contract`, `bar-epic`,
  `bar-agents`, `bar-running`
- **Pages, as round 6**: a tile opens the next page with a back arrow. Simpler, and the link to the bar is lost the
  moment the page opens, which is the fault he named.

Recommendation: **tabs**. Two consequences to confirm. The sub-agents and what was left running stop being sheets on
the phone and become tab pages, so all five kinds open the same way. And an open record has three rows above it: the
conversation's title, the tabs, and the record's own head. The title could fold while a record is open.

## 3. Do the on-page controls stay as a second way?

He agreed to option buttons on a decision, Keep and Strike, and a disposition on a finding before the round
(`[C L580 queued]`, `[C L1976 0b8c6660]`), then said every question must be answerable in chat and ranked the
controls second `[C L2230 63c9ab18]`.

- **Keep them, folded behind "or here"** (as drawn). `design-question-page`, `finding-on-page`, `contract-additions`
- **Remove them.** The design is then read-only apart from Accept and Set aside.
- **Show them open**, as the first version did.

Recommendation: **keep them folded**. They cost little, and they work when the conversation is busy or has ended.

## 4. Where does the work-by-requirement view belong?

Correction 6 asks for "a view of work that is being done from the contract perspective".

- **At the top of an accepted contract** (as drawn): the epic, then a row per requirement with its state, tasks and
  proof; the contract's own sections follow. The design's overview shows each contract's rim and its epic under it.
  `contract-work`, `design-epics-running`
- **In the design's overview as well**: every contract's requirements listed there, so one page shows all the work. It
  is long with four contracts.
- **In the epic's pane**, replacing its Requirements section.

Recommendation: **as drawn**. The rim on each row of the overview is the summary; the contract is the detail.

## 5. More than three epics of one design: one tile of dots, or a tile each?

Round 6 folds a group of more than three into one tile of dots with a picker. A design's epics now hang from the
design's tile, whose own face is already one dot per contract.

- **One tile of dots, as round 6** (as drawn). `rail-design-epics`, `bar-epic`, `bar-many`
- **A tile each, always**, since they are the design's children and each has a rim worth seeing. Six contracts would
  be six tiles.

Recommendation: **as drawn**, and I am not sure. The two faces of dots, one above the other, say nearly the same
thing; a tile each up to five might read better.

## 6. What happens to contracts that exist without a design?

- **Each becomes a design of one** when designs ship (recommended). One way to draw a contract. `design-of-one`
- **They stay as round 6 draws them** until accepted or set aside. Two contract pages for a while.

## 7. Can a second conversation work a design?

"It's something you can do in any session" `[C L2230 63c9ab18]` says any session can have one. It does not say whether
two can share one.

- **One conversation works a design; any other may read it** (as drawn), as an epic has one steerer.
  `design-two-convos`
- **Any conversation in the project may change it.** No refusal to explain, and two Directors can then write the same
  contract.

Recommendation: **one**. Moving a design to another conversation is not drawn; the only way on drawn is to continue
an ended conversation in a new one. `design-convo-ended`

## 8. An archived conversation whose design still waits on him

- **Round 6's rule** (as drawn): it stays waiting in Archived with its design, and returns at its next change.
  `design-convo-archived`
- **It cannot be archived** while its design has contracts proposed.

Recommendation: **round 6's rule**.

## 9. Where does the length signal turn?

"I am on the fence about the 40-line limit. Sometimes I love it and sometimes I hate it." `[C L580 queued]`. Drawn as
a warning from 41 lines and a stronger one from 61, never a refusal, both as settings. `contract-long`. Say if the
numbers should differ, or if the Director should still split by itself at 41.
