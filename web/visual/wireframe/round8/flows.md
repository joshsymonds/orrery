# orrery flows, round 8: the contract stage, revised (Nov 22 2026)

How a piece of work goes from an idea in a conversation to accepted contracts that run as epics. Round 6's flows stand
for everything else; this file replaces its section 7, "A contract". The flows follow `PROCESS.md`, which is how the
owner works a design today. What is not his process and not something he agreed to is in `PROPOSALS.md` and in section
11 here, and nowhere else.

Three records, one conversation.

| record | what it answers | scenarios |
|---|---|---|
| Design | What was asked for, what was found and settled, and which contracts came of it? | `design-*`, `research-*`, `steelman-*`, `finding-*`, `closure-*` |
| Contract | What am I agreeing to, and once accepted, how does the work on each requirement stand? | `contract-*` |
| Epic | What is being built from a contract I accepted? | round 6's `epic-*`; here `design-epics-*`, `epic-from-design` |

The conversation is where he reads and decides. Its Director asks with a recommendation; each question is a thread of
its own, with its own box, in the conversation and in the design; he answers in it, or presses Accept. The design is
the record of that, and its name is in the conversation's title. Every decision can be made by talking.

| | desk, 1250 and wider | desk under 1250 | phone, and the web under 760 |
|---|---|---|---|
| what it works on | its name in the title row, after the title: a plain link | the same | after the project, over the title |
| what runs under it | a line above the composer for each thing running | the same | the same, without what each is reading |
| anything opened: a design, a contract, an epic, a running thing | a card set into its conversation, under the conversation's head and beside its chat; in the inbox the conversation's row and the thing's row run into the two (D12), the thing's in a colour of its own that is also its card's spine (D14); Fold back, on that spine, puts it away (D15) | the same, with the inbox as its rail and the two rows as marks | a sheet over the chat, in the bracket that begins at the lit name, under the band |
| the inbox's tree | nested blocks, no lines: a project's card, a conversation's block, a design's block inside it (D13). A design's name is a tab, and what it owns is on the page under the tab, one surface with the name, each child beginning under the name (D17, D18) | the rail keeps the nesting as pills of marks, a design's mark at the head of its pill and its children's in a pill inside | the same blocks |
| a contract | a row inside its design's block in the tree; opened, the card | the same | in the same sheet, one level down |
| the start order | a small map, and a row per contract | the same | the rows only, in start order |

## 1. A design appears

- A conversation is already about a problem. He says to design it ("Agreed, let's brainstorm this."), or the
  conversation proposes to and he agrees. The Director starts the design with a tool; one line in the transcript
  records it; from then on the conversation's title names the design. `design-said`
- He restates nothing. The Director writes what was asked for from the conversation and the design says where it came
  from. `design-first-moment`
- Nothing else starts a design: no form, no entry in New, no kind of session.

## 2. Research and questions

- The Director starts research by itself and says so. Each step is a row in the design: its question, then its answer
  in a line, or what it is doing while it runs. A running step is also a line above the composer, and a row in the
  inbox.
  `design-research`
- He reads research as the Director's bullets in the conversation. A row opens to the report itself: each claim with
  its file and line, what was not found and what was checked, what was not inspected, the rows that came from it.
  `research-report`, `research-not-found`, `research-blocked`
- A step that failed says so, and the Director starts it again. `research-failed`
- The Director asks two to four questions at a time. Its message is followed by a block of them, each a thread with
  its options, its own answer box and Accept. The design lists the same threads. `design-questions`
- Accept takes the recommendation and settles the question at once, in both places. `question-accept`
- He types an answer in a question's box, in the conversation or in the design. `question-typing`
- A question back settles nothing: the Director answers in the same thread, and the box stays.
  `design-questions-answered`
- An answer that is none of the options is read by the Director, which says in the thread what it took it as.
  `question-not-option`

## 3. The approach and the first draft

- The Director compares approaches in the conversation and recommends one. The design keeps the comparison as cards.
  He answers as he answers any question. `design-approaches`, `design-approach-chosen`
- A draft is a contract of the design from its first row, read as it is written. `design-drafting`,
  `contract-drafting`

## 4. How the work divides

- The Director divides the work and sets the order the contracts can start in. It says so in the conversation, as a
  table. The design shows the result: a row per contract and, at the desk, a map with a line from each contract to
  what starts after it. `design-split`, `design-of-one`
- To change the division or the order he says so. Nothing on a page does it.

## 5. The steelman

- When the drafts are whole the Director starts discovery. The budget's first cell says running, with what is being
  read and for how long. `steelman-running`
- It returns. The Director adopts every finding that only needs the text changed, defers what would add something
  nobody asked for, and brings him the choices in the conversation, numbered, its recommendation first. The ledger
  shows every finding with who decided it. `steelman-returned`, `steelman-revise`, `steelman-ready`
- Each choice is a question thread. He answers each in its own box or with Accept, and the finding that waited on it
  takes its disposition from the answer. `steelman-decided`
- The second way: a finding decided where it is read, with a reason or a boundary. `finding-on-page`
- The Director revises and starts closure. The ledger freezes. `closure-running`
- Closure is ready, and the Director proposes the contracts. `closure-ready`
- Closure is not ready: the Director revises, or accepts what is left as a risk, and tells him; there is no further
  pass. `closure-still-open`, `closure-concern`, `closure-accepted-risk`
- The Director skips closure when nothing was left open, and the budget says so. `closure-skipped`
- A pass that failed or came back blocked read nothing and is still left; the Director runs it again.
  `steelman-failed`, `steelman-blocked`, `closure-blocked`

## 6. Reading a proposed contract

- The Director's digest in the conversation is what he reads first: each contract in a few lines, what cannot be
  undone, what is still his. The design lists the same contracts as records. `design-overview`
- A contract is one page of ten sections, drawn from its rows. What is his to settle is in attention where it stands.
  `contract-proposed`, `contract-failures`, `contract-assumptions`
- Its versions, and which pass read each. `contract-versions`, `contract-revising`
- A decision the contract carries is the question's own thread, on the contract. Settled, the row it concerns changes
  as the next version. `contract-decisions`, `contract-decision-answered`
- A row nobody asked for is kept or struck, in the conversation or on the row. `contract-additions`,
  `contract-addition-kept`, `contract-addition-struck`, `history-added-row`
- A row's Talk puts the row on the next message. `contract-talk`
- At severe care, the steps that cannot be undone must have been on screen before Accept. `contract-irreversible`
- A long contract says so and refuses nothing. `contract-long`
- A proposal the checks refuse is not proposed; the Director fixes it. `contract-refused`

## 7. Accepting

- With nothing left, Accept is one press. `contract-ready`, `contract-accepted`
- Or he says so in the conversation, and the Director accepts for him with his words. The record says accepted by
  you, in the conversation. `contract-accept-chat`
- A refused press and a newer version accept nothing and say so. `contract-accept-refused`, `contract-newer`
- Set aside takes his words; Reopen proposes the same version again. `contract-set-aside-form`,
  `contract-set-aside`, `contract-reopened`

## 8. After acceptance

- An accepted contract is an epic at once. On the design's page it is a block under its contract's row, and it waits
  until what it starts after has released. `design-epics-waiting`, `design-epics-running`, `design-epics-released`
- An accepted contract opens on the work: its epic, then each requirement with its state, its tasks and its proof.
  `contract-work`
- The epic's pane says which design and contract it came from. `epic-from-design`
- When an epic ends short and another cannot start, the Director asks him in the conversation only if nobody along the
  chain can settle it. `design-epic-gaps`, `successor-set-aside`
- The same tree in the inbox and on the project's page: project, conversation, design, epic, each inside the one
  before; in the inbox as nested blocks with no lines (D13). `project-design`,
  `project-design-epics`, `inbox-design`, `inbox-design-epics`

## 9. Delegated work

- He hands the decisions to the Director in a message, with the principle to decide by. The design carries his words
  from then on. `delegated-told`
- He reads the result as the Director's report in the conversation. The design lists every decision made for him by
  kind, each with the Director's reason. `delegated-read-after`, `delegated-contract`, `delegated-ledger`

## 10. What a conversation works on, and its activity

The action bar is gone. The chat is the page.

- A conversation that works on nothing names nothing in its title, and with nothing running, has no line. `subject-none`
- Its head is two rows at most, each one idea: the project, the title and what it works on, the context, Find and
  More; then the machine. A control is raised and says what it is, or is a plain link; information is plain.
- What it works on is named in the title row after the title: the thing's face and its name, a plain link, with no
  row of its own, no pill, no chevron, no state and no asks (D9). Where it stands is read in its pane; what it asks
  reaches him in the chat and the inbox. `subject-design`, `subject-design-epics`
- He opens the design from its row in the inbox's tree or from its name in the title. It is a rounded card set into
  its conversation, under the conversation's head and beside its chat. In the inbox the conversation's block is the
  tab, and two rows run out of it: the conversation's into the conversation's ground, the design's across that ground
  into the card. The design's row, its neck and the card's spine are one colour, the open colour (D14). `subject-open`
- The card's head begins with Fold back, a handle on the spine (also the `]` key). It folds the card back into its
  row and leaves the conversation alone. Nothing in the head opens a window, and going up a level is the design's
  name in the crumbs (D15). `subject-contract`, `motion-close`
- A contract and an epic are rows in the well inside their design's block in the tree, under the design's head, and
  open the same way. `subject-contract`, `subject-epic`
- A design heads what it owns the same way everywhere (D17, D18). Its block is on the well's ground. Its mark and
  name, in bold, are a tab on the side's ground, and what it owns is on the page under the tab: the same ground, with
  no edge between tab and page. The design's state is the page's first line; each contract or epic follows in
  regular weight, beginning under the first letter of the design's name. In the inbox (`inbox-design`,
  `inbox-design-epics`), in the list of a conversation's designs (`subject-many-open`) and on its project's page
  (`project-design`); on the rail the design's mark is the tab, joined to the pill of its children's marks.
- An accepted contract heads its epic on the design's page as D17 drew it: the contract's row, its name in bold, is
  the head of a block, and the epic is in a well inside (`design-epics-running`).
- Collapsed, and under 1250, the inbox's rail keeps the tree's nesting as pills of marks, and the two rows as marks
  drawn out to the rail's edge. `explore-rail`
- An epic steered without a design is named in the title the same way. `subject-epic-alone`
- Several designs: two names, then "+N", which opens the list of all of them. `subject-many`, `subject-many-open`
- What runs under the conversation is a line above the composer for each thing: who, what it is doing, for how long.
  `activity-one`, `activity-several`
- A running thing is also a small row in its conversation's block in the inbox's tree. Opened, from its row or its
  line, it is a card like anything else, and its line is lit. `activity-open`
- When it ends, or fails, its line goes and it is a line in the conversation. `activity-ended`, `activity-failed`

How what was opened joins the inbox and its conversation, four drawings of one page, kept for the record:
`compare-join-side`, `compare-join-stacked`, `compare-join-fused`, and `compare-join-held`, which he chose and is the
default.

The bracket's colour, three candidates: `compare-bracket-raised` (the default), `compare-bracket-tint`,
`compare-bracket-firm`.

The old bar, to compare: `baseline-bar-agent`, `baseline-bar-design`, `baseline-bar-open`.

## 10a. Motion: where things move

Four moves, each a scenario with a Play control in the wireframe's bar (D16). The page shows the state before; Play
runs to the state after. Every part of a move starts at once except the card, which rises out of its neck a beat
later, `--o-delay-rise` (120 ms) after the neck begins to grow (D20). A part that waits holds its first frame while it
waits: it is not drawn at rest and then jumped back.

One rule: what stays and changes place moves there; what is opened rises out of its row's neck, and what is folded
back goes into it; what is replaced where it stands fades and does not move; a neck grows from its row and draws back
into it. The times are the system's: layout 280 ms, state 200 ms, both ease-out; leave 200 ms, ease-in; and D20's
rise 450 ms on `cubic-bezier(0.3, 0, 0.1, 1)`, fold 280 ms ease-in, and the rise's delay 120 ms. Until the system's
tokens.json takes D20's, they are in `css/move.css`.

"Rises out of its neck" is: the card is scaled about the point on its left edge at the height of its row's middle,
from 0.5 of its width and 0.2 of its height, from transparent, solid 30% of the way in, and from `--o-distance-rise`
(48) to the left of its place, over `--o-move-rise`. "Folds" is that in reverse, over `--o-move-fold`, solid until 70%
of the way. (D16 drew it from 0.86 by 0.5, 16 away, over `--o-move-drill`: D20 replaced it.)
"A neck" is the last 12 or 16 of a row, past the tab's edge: it is revealed from
the row outward, with its two small curves.

**Opening something from the tree, its conversation open alone.** `motion-open`, 570 ms in all.

| part | what it does | from, to | token |
|---|---|---|---|
| the conversation's head | stays; its work link goes at once, since the card is the work now | | |
| the conversation's chat, with the machine's band | moves right | from the middle of the room beside the inbox to the right-hand column (330 at a 1440 window, 274 at 1000) | `--o-move-rise` |
| the card | rises out of its neck, `--o-delay-rise` after it starts to grow | from the mouth of the neck, at its row's height, to its place under the head | `--o-move-rise` |
| the neck of the row he pressed, and the conversation's row's neck | grow | from the row to the inbox's edge | `--o-move-state` |
| the conversation's block | becomes the tab: its ground goes from `surface-side` to the bracket's | | `--o-move-state` |
| the pressed row's colour, the card's spine | at once, on the press | | |

**Switching to another thing of the same conversation.** `motion-switch`, 570 ms in all.

| part | what it does | from, to | token |
|---|---|---|---|
| the inbox, the tab, the conversation's head, its chat, its row's neck | stay | | |
| the old card | folds | into its own row | `--o-move-fold` |
| the old row | loses the open colour, and its neck draws back | | `--o-move-leave` |
| the new card | rises out of its neck, over the old one as it goes, `--o-delay-rise` after the move starts | from the new row's height | `--o-move-rise` |
| the new row's neck | grows | | `--o-move-state` |

**Switching to a thing of another conversation.** `motion-other`, 570 ms in all.

| part | what it does | from, to | token |
|---|---|---|---|
| the layout: a head across the top, a card on the left, a chat on the right | stays | | |
| the inbox | stays, and does not scroll: he pressed a row he could see | | |
| the old card, the old row and its neck | as in a switch | | `--o-move-fold`, `--o-move-leave` |
| the old tab | its ground and the conversation's neck fade back to an ordinary block | | `--o-move-leave` |
| the new card | rises out of its neck, `--o-delay-rise` after the move starts | from the new row's height | `--o-move-rise` |
| the new conversation's block | becomes the tab, and both its necks grow | | `--o-move-state` |
| the head's title, the machine's band, the chat | replaced where they stand: the new ones fade in, and nothing slides | | `--o-move-state` |

**Folding back.** `motion-close`, 400 ms in all. Fold back or `]`.

| part | what it does | from, to | token |
|---|---|---|---|
| the card | folds | along its neck into its row | `--o-move-fold` |
| both necks | draw back, `--o-delay-rise` after the card starts to fold; they leave the page at their own end, not at the tab's | into their rows | `--o-move-leave` |
| the tab | fades back to an ordinary block, and the row loses the open colour | | `--o-move-leave` |
| the conversation's chat | moves back, `--o-delay-rise` after the card starts to fold | from the right-hand column to the middle | `--o-move-layout` |
| the conversation's head | stays; its work link is back at once | | |

- **Under 1250** the moves are the same from the rail: a card rises out of the mark of what was opened, and the
  mark's lozenge is the neck. An epic steered without a design has no mark on the rail until it is open.
- **On the phone** the chat does not move. Opening: the band arrives under the head (`--o-move-state`) and the sheet
  unfolds down from it, `--o-delay-rise` later, scaled about its top edge from 0.15 of its height, from transparent,
  solid 30% of the way in, and from `--o-distance-rise` (48) above (`--o-move-rise`). Folding back: the reverse, solid
  until 70% of the way (`--o-move-fold`). `motion-open`, `motion-close`
- **With reduced motion** nothing moves: each of these is a plain swap to the state after.
- **Not drawn.** Opening a thing of another conversation from a conversation alone: `motion-other` with no card to
  fold. The docked inbox giving way to its rail under 1250 as something opens. A design to its epic inside the
  phone's sheet.

## Notices, and where each lands

- The Director asks: the conversation, at the message that asks. The steelman's choices: the same.
- Contracts proposed: the design. A release: the design, quietly.
- `notice-design`, `notice-centre-design`, `android-design-notifications`, `phone-head-design`,
  `inbox-design-waiting`

## Edges

- The conversation ended with its design open: continue it in a new one. `design-convo-ended`
- It was archived while the design waits: it stays waiting, with its design, and returns at its next change.
  `design-convo-archived`
- Another conversation may read a design and not change it. `design-two-convos`
- A design that is loading, or cannot be read. `design-loading`, `design-unavailable`

## 11. Proposals, drawn apart

Not his process, and not defaults. Each is marked in the frame and on the board.

- Accept asks first. `proposal-accept-confirm`
- A contract's digest, built from its rows, on the design's overview. `proposal-digest`
