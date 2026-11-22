# Round 8: the contract stage

Round 8 draws how a piece of work goes from an idea in a conversation to accepted contracts that run as epics, for the
web at the desk, the web under 1250 and under 760, and the Android app. It is a proposal: nothing here is built.

Open `index.html` (the board lists every scenario with its id), `desk.html#<id>`, `narrow.html#<id>` (the desk's drawing
in a window 1000 wide), `phone.html#<id>` and `catalog.html`. Left and right arrows page through the scenarios.

111 scenarios: 107 drawn for the desk, 110 for the phone. They are drawn by round 6's components and stylesheet, copied
here unchanged except where a comment says "round 7" or "round 8", plus `js/design.js`, `js/contract.js` and
`css/design.css`. `css/type.css` stands in for the two-face token change. `node lint-css.mjs` holds the sheets to the
tokens; `node check.mjs` runs every page's scripts, draws every scenario, and fails on a thrown error, an unfilled
value, a tag that does not close or a link to a scenario nobody draws. Neither takes a picture.

What the owner decided before this round is the frame, and is not argued here: the stage is work on the contract in an
ordinary conversation; a design sits above the epic; the record is the document; one discovery and at most one closure;
decisions and Keep and Strike are controls on the page; length is a signal; a goal file can drive it alone; nothing
depends on Gambit.

Each decision below says what is drawn, why, and what was rejected.

## The shape

### 1. A design is a record worked from one conversation, and it is one tile

A design holds what you asked for, the research, the questions and their answers, the approaches, the steelman's passes
and ledger, the contracts and the order they start in, and a log. It is worked from exactly one conversation, as an
epic is steered from one. On that conversation's rail it is the first group, one tile: a dot per contract in the
contract's colour, and a question mark while anything in the design waits on you.

Its contracts are not tiles. They are in the design's panel, one level down, the way a task is under its epic, with
the design as a band at the top and every contract a chip in it.

Why: four contracts beside their design would be five tiles for one piece of work, and the fifth would say what the
other four say. `rail-design`, `design-overview`, `contract-proposed`

Rejected: a tile per contract (round 6's `contract` group), kept beside the design's. A design of one would then be two
tiles for one thing.

### 2. The design's page reads newest stage first

What you asked for, the track, Now, then Contracts, Steelman, Approach, Questions, Research, Log. A part that does not
exist is not drawn, so early on Research is near the top, and by the time contracts exist they are.

The track has six stages: Explore, Approach, Draft, Steelman, Accept, Build. It says where the design is; it gates
nothing. `design-first-moment`, `design-research`, `design-overview`, `design-epics-running`

Rejected: the order things happened in, which leaves research at the top for the weeks the design spends building.
Tabs per stage: round 4 removed tabs and the reason holds.

### 3. A design always has a contract once anything is drafted

The first drafted row makes a contract, named for the design. Splitting makes more. A design of one is the same page
with one row and no map. `design-drafting`, `design-of-one`

Rejected: sections that form on the design and are dealt into contracts later, which is two places for a row to live.
Skipping the design when there is one contract, which is two flows to learn.

### 4. A row keeps one id for life, across the whole design

R, F, P and A are numbered once for the design. A contract holds some of them. A question is Q; a steelman finding is
D, as the steelman numbers it; a concern closure raises is C. A row that moves keeps its id.

Why: the ledger's findings, every "from D2" mark and every start-after reason name rows. Ids that change on a move
would break each of them. `row-move`, `row-moved`, `steelman-needs-decision`

Rejected: numbering from R1 in each contract. Prefixed ids such as E1-R1, which change on a move as well.

### 5. A requirement lives in one contract; a failure or an assumption may be held by several

A requirement is built once. A failure can threaten two contracts, and each needs it in its own care: F3, the wrong
port, is severe in both sending contracts. The level of care is per contract, the worst failure it holds, and the
menu that holds a failure in another contract says what it would do to that contract's care.
`contract-proposed`, `row-hold`, `split-by-hand`

Rejected: one home for every row, which would lower a contract's care by moving a failure out of it.

### 6. A draft has no versions; a proposed contract changes only by whole versions

While it is drafted a contract is rows that come and go. Proposing it stamps v1. After that the conversation's changes
are a working copy over the version you read, and become the next version only when proposed. Accept takes a version,
never a working copy. `contract-drafting`, `contract-revising`, `contract-versions`

Rejected: a version per write, which is forty versions before v1 means anything. Changing a proposed contract's rows in
place, which lets you accept something half changed.

## Reading it

### 7. Read these first, and a flag on the row

The owner's complaint was a document "filled with mines that I miss even on reading it". Every row that deserves a
second look carries its reason as a chip where it is: not asked for, cannot be undone, rests on a NOT FOUND, inferred
and not heard, changed in a version, from a finding or a question, moved, read by no steelman pass, decided by the
conversation. Under the decision line, Read these first counts them by kind and each line leads to its row.
`contract-proposed`, `contract-versions`, `goal-contract`

Rejected: folding long sections behind "show more", which hides exactly those rows. A separate risks page, which is a
second document.

### 8. Length is a meter

A contract's length is its lines of rows and prose above the checks, drawn as a meter on the decision line: green,
yellow and "long" from 41, red and "very long" from 61. A quantity is never peach. It refuses nothing. When it is long,
the line under it says which section made it so and where a dependency line runs, and offers to ask for that split; the
overview's row carries the same mark. `contract-long`, `design-overview`, `split-proposed`

Rejected: a cap. A count of rows, which a single long row would pass.

### 9. Two faces

Inter for reading text, Orrery Mono for machine text, as the owner decided on 2026-11-21: 15/21 body, 13/18 small,
18/24 title, 28/34 display, tracking 0, a read measure of 70ch. Mono keeps code, tool lines, paths, ids, the uppercase
labels, the gutter's times and the meters. Bold is drawn at 600 in Inter. The bar's "type" link sets round 6's one
face back, to compare.

### 10. Every decision says who made it

A ByMark is on every decision: a person's icon and "you", quiet; or the agent's icon and "the conversation", in the
engine's colour on its tint, with its reason. Teal already means the engine or another agent said it. In a goal-file
run each of those also wears a lavender dot until you have looked at it, the design opens with how many there are, and
Decided without you lists every one by kind. `goal-read-after`, `goal-contract`, `goal-ledger`

Rejected: a separate report of the run, which is a copy to keep in step with the record. A mark only at the top, which
does not survive scrolling to row forty.

## Deciding

### 11. One kind of question, drawn as the Ask in one place

What the conversation asks you while exploring, what the steelman says is your decision, a proposed split, and a
contract's "Decisions I need from you" are one thing: a question with options, what each does, a recommendation and
its reason, and the rows it concerns. It is the Ask, pick then confirm, with the line that will be recorded.

It is drawn once: in its contract's Decisions section when it concerns that contract's rows, otherwise under Now on the
design. Everywhere else it is a line that leads there. Two open questions are "1 of 2". It can always be answered in
words in the conversation too. `design-questions`, `contract-decisions`, `split-proposed`

Rejected: an Ask per open question, which is several loud things on one page. Questions only in the transcript, where
they scroll away.

### 12. Approaches are compared, then chosen

Cards side by side, the same facts for each, the recommended one marked. Pick, then confirm. `design-approaches`

Rejected: a table, which at the panel's width stacks every cell.

### 13. Strike is done by the server, at once

An added row names the rows that exist only because of it. Strike removes it and them and makes a version, by you,
without the conversation. The struck rows stay in view, crossed out, in that version. `contract-addition-struck`

Rejected: today's Strike, a message to the conversation. It waits on a turn, and cannot happen once the conversation
has ended.

### 14. A rating the conversation inferred is marked, and yours to set

`contract-failures`

### 15. A step with no undo must have been on your screen

Round 6 asked for this at severe care. Here it holds whenever any step has no undo, whatever the care. The step is red
on its row, counted in the section's head and in Read these first, and repeated on Accept's confirm.
`contract-irreversible`, `contract-accept-confirm`

### 16. Accept is pick, then confirm, and the server decides

The confirm says what acceptance does, when the epic starts, the step that cannot be undone, and the line that will be
recorded. On touch it is a sheet. A notification never accepts. The bar lists what is left; the server is what refuses.
`contract-ready`, `contract-accept-confirm`, `contract-accept-refused`, `contract-newer`, `phone-accept`

Rejected: round 6's one press. An accepted contract may reach a step that cannot be undone, and the phone is in a
pocket.

### 17. What you do to the record yourself is yours

An answer, a Keep or a Strike, a disposition, a move, a start-after, an Accept: each is on the design's log with your
name, makes a version "by you" where it changes a contract, and is told to the conversation as an event. This is round
6's rule for an epic's page, extended. `edge-added`, `row-moved`, `contract-decision-answered`

## The steelman

### 18. The budget is two cells, in words

Discovery · 1. Closure · at most 1. Each cell says left, running with a clock, used with when and how it came back, or
not used and why. A pass names the versions it read. A version proposed after the last pass says no pass read it, on
its version row and on the rows it changed. `steelman-not-run`, `closure-running`, `contract-versions`

### 19. A verdict is plain words, and only yours is peach

ready (green), revise (plain), needs your decision, still open, a change raised a concern (peach), blocked (red). The
machine's word is the chip's title.

### 20. A finding's four dispositions; the ledger freezes when closure starts

Open is in attention and is the only loud one. Adopt is one press. Reject needs your reason, Defer the boundary that
reopens it; each button is closed until there are words. Settled findings fold to two lines. A disposition can change
until closure starts; then the ledger is frozen, says when, and each finding wears a lock. Without closure it freezes
at the first acceptance. `finding-dispose`, `finding-defer`, `finding-open`, `ledger-disposed`, `closure-running`

Rejected: freezing when discovery returns, which leaves no moment to decide. Freezing when the last finding is decided,
which leaves no way to correct a slip.

### 21. A pass that failed or came back blocked is still left

Nothing was read, so nothing was used. The cell is red and says so. This is a recommendation; see QUESTIONS 2.
`steelman-blocked`, `steelman-failed`, `closure-blocked`

### 22. When closure was not ready, each thing left ends one of two ways

On the finding itself: have it revised, and the revision is marked as read by no pass; or accept it as a risk, in your
words, which then shows on the finding, the ledger and the decision line of each contract it affects. A concern closure
raises is a finding of its own, C1. Until one is chosen, the contracts it affects cannot be accepted.
`closure-still-open`, `closure-concern`, `closure-risk-form`, `closure-residual`

### 23. Either of you may start a pass, and starting asks first

`steelman-run-confirm`, `closure-confirm`

### 24. Accept waits for the steelman

Closed until discovery has returned, no finding that affects the contract is open, and nothing closure left is
unsettled. `contract-before-steelman`

## Splitting, and order

### 25. A split is a question with its picture; by hand it is a list of boxes

`split-proposed`, `split-by-hand`

### 26. A start-after has a reason, is a chip everywhere, and a line on the desk's map

The map is drawn from the data: a column per wave, a node per contract in its state's colour, a line to each successor.
Editing is a cross and an "after…" menu; a loop is closed in the menu. On the phone the order is the rows.
`design-overview`, `edge-add`

Rejected: dragging lines. Round 6 has no drag, and the phone could not do it.

### 27. A move that makes a dependency says so, and offers the start-after

`row-moved`

## After acceptance

### 28. The epic is drawn where the contract was

Accepted, a contract's row becomes its epic's row in the overview, in the project's card and in the inbox: the same
place, a gauge instead of the document's mark. Waiting its turn is grey and asks nothing.
`design-epics-waiting`, `project-design-epics`, `inbox-design-epics`

### 29. An epic that cannot start waits on you

When what it starts after was set aside, ended with gaps or was stopped, the epic is "cannot start", in attention, with
the ways on in its row. Orrery never starts it by itself. Setting aside a contract that others start after warns
first. `design-epic-gaps`, `successor-warned`, `successor-set-aside`

### 30. The rail keeps its epics; the project and the inbox nest them

On the rail, the design's epics join the conversation's epics as round 6 draws them, and the design's tile stays as the
way to the overview. On a project's page and in the inbox a design's epics are inside the design, once.
`rail-design-epics`

## Starting, attention, edges

### 31. Starting a design is starting a session with one switch on

`start-project`, `start-new`, `start-form`, `start-in-convo`, `start-convert`, `start-goal`

### 32. A goal-file run is an ordinary conversation started by an event

Its dock says nobody is asked. `goal-running`

### 33. A notice only for what waits on you

A question, a returned steelman with findings, a contract with things left, a contract ready, an epic that cannot
start. A release and a finished run are quiet. A push carries a question's options by name and nothing that accepts.
`notice-design`, `android-design-notifications`

### 34. A design is never without a way on, and never shared

Ended conversation: Continue in a new one, or Work it from another. Archive asks first. Another conversation reads and
talks; a change is refused; a take-over is deliberate and leaves a line in each. Opening a design from elsewhere opens
it with its own conversation. `design-convo-ended`, `design-convo-archive`, `design-two-convos`, `design-handover`,
`design-taken-over`

## What this changes in round 6 and round 7

| earlier | round 8 |
|---|---|
| Round 6: the rail's groups are contract, epics, agents, running. | design, epics, agents, running. A contract is in its design's panel. |
| Round 6, flows 7: the Director, running Gambit's brainstorm, writes the contract. | An ordinary conversation works a design with Orrery's tools. No Director, no Gambit. |
| Round 6: a contract is ten sections drawn from a template. | Ten sections drawn from the contract's rows, with flags and Read these first. |
| Round 6: Accept is one press. | Pick, then confirm, with the recorded line. |
| Round 6: "read can't be undone" at severe care. | Whenever a step has no undo. |
| Round 6 and today: Keep and Strike put words on the composer. | Keep and Strike are calls; Strike removes what goes with the row. |
| Round 6: a ContractBlock in the transcript. | A DesignBlock: started, asks, steelman, proposed, accepted, set aside, moved, refused, decided. |
| Round 6: `contract-to-accept`, `contract-talk`, `contract-versions`, `contract-set-aside`, `contract-ready`, `contract-accepted`, `convo-contract`. | `contract-proposed`, `contract-talk`, `contract-versions`, `contract-set-aside`, `contract-ready`, `contract-accepted`, `rail-design`. |
| Round 6: one face. | Two. |
| Round 7: the head (A4) and the collapsed inbox (B2c). | Kept as drawn. The collapsed rail's projects scroll by themselves so New, search, notices and keys stay at its foot. |

## Not drawn here

The epic's own page, a task's page and a worker's session are round 6's and unchanged. A design's epics link to them.
