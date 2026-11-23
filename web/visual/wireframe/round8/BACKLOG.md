# Round 8, revised: what the drawings need that the server does not have

Every place a drawing shows data or offers a control that Orrery cannot serve today, each tied to the scenarios that
need it. It is a list of needs, not a plan: the order and the division into contracts are for the design that builds
it.

The owner's corrections `[C L2230 63c9ab18]` changed what is needed. Gone from the first version: any call that starts
a design from a client, a goal-file start, calls that start a steelman pass from a client, and every call that moves a
row, holds it in a second contract, splits a contract or edits the start order from a client. New: tools that let the
Director settle everything from his words, and the link from a design to its epics.

## What exists today

Checked on `main` at 7f2ae3c3f.

- `orrery.v1.Contracts`: `List`, `Get`, `Accept`, `SetAside`, `Reopen` (`proto/orrery/v1/contracts.proto`). A contract
  has an id, repository, title, care, state (proposed, accepted, set aside), version, open decision count and the
  conversation that wrote it. A version holds the whole contract body, its decisions, words, writer, time, and the rows
  and sections it changed. A state change holds who, the session, words and time.
- A decision is `id, question, options (names only), recommendation, reason, row, answer`. Nothing answers one: the
  answer arrives only inside the next revision.
- Tools: `contract_propose` and `contract_revise` take a whole contract from a file; `contract_accept`,
  `contract_set_aside`, `contract_reopen`, `contract_get`, `contract_list` (`internal/stepmcp/contracttools.go`). The
  server's checks refuse a propose or a revise to the caller, and keep nothing of the refusal.
- Keep and Strike on the web and on Android put "Keep: …" or "Strike: …" on the composer (`web/src/contract.tsx`).
  Whether the section that cannot be undone was read is kept by the client, and asked for at severe care only
  (`web/src/contracts.ts:51-53`).
- `epic_create` takes an accepted contract. Epics have one steering conversation. Nothing orders one epic after
  another, and no record groups contracts or epics.
- The inbox draws a step only under a listed epic, so a step run before a contract is accepted is not drawn at all
  `[T L771 4fbf5699]`.
- Research and the steelman run as read-only steps under Gambit's contracts and return Gambit's JSON; nothing ties a
  step to a design, and the ledger is a file under `~/.gambit`.

## Server

### B1. The design record

A design: id, repository, name, what was asked for and the messages it was written from, its stage, the conversation
that works it, created and changed. `Designs.List`, `Get` and a watch. It is created by a tool the Director calls
(`design_start`), from a conversation that already exists. No client call creates one.

Scenarios: `design-said`, `design-first-moment`, `design-overview`, `design-of-one`, `design-loading`,
`design-unavailable`.

### B2. The stage's rules reach the conversation from Orrery

When a conversation starts a design, Orrery gives its Director the rules of the stage: the ten sections, the ratings,
the fixed quality bar, that questions are asked in prose and never with the blocking question tool
(`[H L9846 6e03dbc7]`, `[E L6593 26713ff6]`), that the Director runs research and both steelman passes itself, and
that it adopts findings needing only a text change and brings him the choices. That text lives in Gambit's
`skills/brainstorming` today.

Scenarios: every scenario with a conversation.

### B3. Research on a design, visible while it runs

A research step belongs to a design: its question, its state (running, returned, blocked, failed, started again), and
its return as fields: the answer or NOT FOUND, each claim with its file and line or with what was looked for and the
command that looked, what was not inspected, a reproduction command and whether it was run, why it is blocked or
failed. The rows that came from a report link to it. Started by the Director's tool (`design_research`); no client
call. The return's schema is Gambit's `contracts/schemas/scout.json` today.

Scenarios: `design-research`, `research-report`, `research-not-found`, `research-blocked`, `research-failed`.

### B4. Questions: a thread each, an answer call, and how the Director is told

A question on the design: id, when it was asked, text, options each with what it does, the recommendation and its
reason, the rows it concerns and the contract that carries it. `design_ask` is how the Director records the questions
a message of its asks; the message and its questions are linked, so the transcript can draw them as one block.

**A thread per question.** An ordered list of messages on the question: who (him or the Director), when, from which
place (the conversation or the design), and the text. It is served with the question, so both places draw the same
thread, and it is watched, so a message in one place appears in the other.

**An answer call**, for any client: `AnswerQuestion(question, kind, text)`.

- `accept`: takes the recommendation. Orrery settles the question at once, records "accepted the recommendation" and
  the place, and no turn of the Director's is needed.
- `option`: one of the options by name. The same, with that option.
- `words`: free text. Orrery appends it to the thread and does not settle anything.

**How the Director is told.** Every call becomes an event to the conversation, addressed to the question: "your
answer to Q3: …". After `accept` or `option` the event says the question is settled. After `words` the Director reads
it as his answer to that question and does one of two things with a tool: `design_answer` (settle it, with the answer
it took and his words), or `design_reply` (append its own message to the thread, leaving the question open). A reply
in the conversation's own box that answers questions is settled the same way, recorded as "from your reply".

A question that an answer leaves stale is refused with why. Each settled answer is one line in the transcript.

Today's `ContractDecision` has option names only, no "by", no words, no thread, and no call.

Scenarios: `design-questions`, `question-accept`, `question-typing`, `design-questions-answered`,
`question-not-option`, `contract-decisions`, `contract-decision-answered`, `steelman-returned`, `steelman-decided`.

### B5. Approaches

The approaches compared: each with its shape, cost, why it wins or where it loses, when to think again, the research it
rests on; which is recommended; which was chosen, by whom, with the words. Written by the Director's tools.

Scenarios: `design-approaches`, `design-approach-chosen`.

### B6. Rows, drafts and working copies

A contract's rows are data the Director writes one at a time (`contract_row`), each numbered within its contract. A
contract is **drafting** until first proposed and has no version. After that a change is a working copy over the last
version, and becomes the next version when proposed. The server's checks run on a propose, and **what they refuse is
kept** against the row or section it names, so a client can draw it there. The record says which section is being
written and which rows are being changed, added or removed.

Today a propose or a revise replaces the whole body from a file, every write is a version, and a refusal is returned
to the caller and forgotten.

Scenarios: `design-drafting`, `contract-drafting`, `contract-revising`, `contract-refused`, `contract-versions`,
`contract-addition-struck`.

### B7. Who rated, who wrote, which pass read

On a failure: who rated it and with what words. On a version: who wrote it, and which steelman pass read it. Rows a
version changed exist today (`changed_rows`).

Scenarios: `contract-failures`, `contract-versions`.

### B8. Keep and Strike

An added row has an id. `contract_keep` and `contract_strike` for the Director, carrying his words or, under a
delegation, its reason. The same as client calls (the second way). Today both only put words on the composer.

Scenarios: `contract-additions`, `contract-addition-kept`, `contract-addition-struck`, `history-added-row`,
`delegated-contract`.

### B9. The steelman's passes

Discovery and closure as records on the design: state, step, verdict, each returned field (strongest case, strongest
alternative, coverage, what was not inspected, the delta closure was given, its required action, its concerns), and
exactly what the pass read. The budget enforced: one discovery, at most one closure, with a failed or blocked pass not
counted (QUESTIONS 2). Started by the Director's tool (`design_steelman`); no client call. Closure skipped is a
recorded fact with the Director's reason. The return's schema is Gambit's `contracts/schemas/steelman.json` today.

Scenarios: `steelman-running`, `steelman-returned`, `steelman-ready`, `steelman-revise`, `steelman-blocked`,
`steelman-failed`, `closure-running`, `closure-ready`, `closure-blocked`, `closure-skipped`.

### B10. The ledger

Findings as records: id, impact, evidence, the smallest change, the contracts and rows affected, the question it
waits on when it is a choice. `design_finding` for the Director: adopt, reject with a reason, defer with a boundary;
by the Director with its reason, or by him with his words. The same as a client call (the second way). The ledger
frozen when closure starts or is skipped. Closure's word on each finding. Concerns closure raises, as records. What
happened to a finding left open: revised after closure, or accepted as a risk, by whom, with the reason.

Scenarios: `steelman-returned`, `steelman-decided`, `finding-on-page`, `closure-still-open`, `closure-concern`,
`closure-accepted-risk`, `delegated-ledger`.

### B11. What is left, and Accept

The server says what stands between a contract and acceptance, as a list a client draws: a question it carries is
open; an added row is undecided; the checks refuse it; it is being revised; at severe care, the steps that cannot be
undone have not been shown. `Accept` refuses on any of them with the same words, and on a version older than the
newest. The "shown to you" mark is kept by the client today; kept on the server it holds across the desk and the
phone.

`contract_accept` and `contract_set_aside` from the Director carry **for whom and on what words**: for him, with the
reply quoted; or under a delegation, naming it. The record then says "accepted by you, in the conversation" or
"accepted by the Director for you", never the wrong one `[D2 L3982 0eef785b]`.

Scenarios: `contract-proposed`, `contract-irreversible`, `contract-ready`, `contract-accepted`,
`contract-accept-chat`, `contract-accept-refused`, `contract-newer`, `contract-set-aside-form`, `contract-set-aside`,
`contract-reopened`, `delegated-contract`.

### B12. The order, and epics that wait

Edges on the design: from, to, the reason. **Both ends are contracts of the same design**: an edge across two designs
is refused `[C L2397 860e5c06]`. Written by the Director's tools; no client call. Accept creates the epic,
steered from the design's conversation. **Orrery holds an epic until every epic it starts after has released**, which
a timer in a Director's pane does today (`PROCESS.md` 5). An epic whose predecessor was set aside or ended short is
"cannot start"; the Director is told as an event.

Scenarios: `design-split`, `design-overview`, `design-epics-waiting`, `design-epics-running`,
`design-epics-released`, `design-epic-gaps`, `successor-set-aside`.

### B13. A design's epics, and requirements with their work

- An epic names the design and the contract it came from. `Epics.List` and `Designs.List` carry that both ways, so
  the inbox and the project's page can hang an epic under its design, and a conversation's subject can count them.
- **Per requirement**: its state (proven, being worked, held, failed, not reached), the tasks that work it, and its
  red and green proof. The requirement rim is drawn from this. `orrery-legible-epics` asks for the rim; the contract's
  view of the work needs the same data keyed by the contract's requirement ids.

Scenarios: `contract-work`, `epic-from-design`, `subject-design-epics`, `subject-epic`, `inbox-design-epics`,
`project-design-epics`.

### B14. Length

The server counts a contract's lines of rows and prose above the checks, so every client shows the same number. The
two thresholds are settings. It refuses nothing.

Scenarios: `contract-long`, `design-overview`.

### B15. The design's log

Append-only: time, who (you, the Director, orreryd), what, the ids it touched, and the words or reason. Served with
the design.

Scenarios: every design page.

### B16. Delegation

`design_delegate`: the Director records that he handed it the decisions, what kinds, and **his message, whole**. From
then every tool call that decides something for him records the Director as who, requires a reason, and names the
delegation. The design serves the delegation and the list of decisions made under it. Nothing here starts from a
file; a goal file stays the Director's own way of briefing a sub-agent.

Scenarios: `delegated-told`, `delegated-read-after`, `delegated-contract`, `delegated-ledger`.

### B17. One conversation per design

The design names the conversation that works it; a write from any other is refused, naming it. "Continue in a new
conversation" starts a session with the design and its log, as round 6 has for an epic.

Scenarios: `design-two-convos`, `design-convo-ended`, `design-convo-archived`.

### B18. In the transcript

A conversation item kind for a design's lines: started, recorded, split, steelman returned, proposed, accepted, set
aside, delegated, refused. An event to the Director for each thing done to the record from a client.

Scenarios: every conversation beside a design.

### B19. What the lists carry

`Designs.List` carries, per design, what a row draws without a `Get`: its stage, whether a step of it is running, how
many things wait on him, and each contract's name, state, version, what it needs and, once accepted, its epic with its
requirement states. The subject in a conversation's head, the inbox and the project's page are filters of it. This is also what
makes a design's steps visible before any contract is accepted.

Scenarios: `subject-design`, `subject-design-epics`, `subject-many`, `inbox-design`, `inbox-design-epics`,
`inbox-design-waiting`, `project-design`, `project-design-epics`, `phone-head-design`.

### B20. Notices

No new kind. A design that waits on him notifies as its conversation waiting, with the design named; proposed
contracts and a release notify as today's contract and epic notices do.

Scenarios: `notice-design`, `notice-centre-design`, `android-design-notifications`.

### B21. Contracts that exist already

A contract proposed before designs existed has none. See QUESTIONS 7.

### B22. Nothing from Gambit

The stage's rules (B2), the research and steelman roles with their return schemas (B3, B9), and the ledger (B10) move
into Orrery. No drawing reads `~/.gambit`, a Gambit skill or a Gambit file.

## Clients

### T1. The title's work link, what is opened, and the activity lines

The owner removed the action bar `[C L2397 860e5c06]`. Both clients change:

- **The head.** Find and More are buttons with a word; opening a conversation in its own window moves into More; the
  machine's row is led by the word "machine"; on the phone the host is named once. No new data.
- **The rail and the tile strip go.** `web/src/work.ts`, `WorkModel.kt`, `TileStrip.kt` and the rail's styles.
- **What it works on, in the title.** A conversation's title row names what it works on after its title: each design
  and each epic steered without one, as its face and its name (D9). Nearly all of it is in B19's list. The state in
  words, one phrase the server gives so the desk, the phone and the inbox say the same thing, is now read in the
  pane's head and the inbox, not in the conversation's head.
- **Something opened, at the desk** (D12, held). The conversation's head across the top, its chat down the right, and
  the thing a card set into it; in the inbox the conversation's row and the thing's row are necks into the two.
  - Tokens: one is missing, the open colour (T5). The rest are there: `surface-side`, `surface-well`, `surface-page`,
    `surface-raised`, `surface-pressed` (a row's hover in the tab), `radius-2`, `radius-3`, `radius-round`, `space-4`
    to `space-16`, `layout-inbox-width`, `layout-breakpoint-phone` for the card's own width.
  - A neck is a row drawn to the inbox's edge. A row cannot leave the inbox, which scrolls, so the conversation's
    ground reaches the inbox as the inbox's own last `space-8`, and the card begins at the inbox's edge.
  - The tab needs the inbox to know which conversation owns what is open, which B19's list gives.
  - A neck must reach the inbox's edge. A classic scrollbar's track would lie in its way, so the inbox's rows scroll
    with an overlay scrollbar, or none; the wireframe hides it.
  - The inbox scrolls to the project that holds the tab when something opens.
  - A table lays itself out for its container's width, not the window's (a container query on the middle card).
  - "Sunk" is relative: a record's wells are `surface-well` on a card whose ground is `surface-side`, which is lighter
    than the card. It reads, and it is the reverse of a well on the page. If the middle moves to another ground this
    needs a rule.
- **The inbox's tree** (D13). Nested blocks in place of lines, in the web's inbox, on its rail, and in Android's
  inbox: a conversation with anything of its own is a block; a design is a block inside it. A design heads what
  it owns as a tab and its page (D17, D18): one component, used in the inbox, on the rail, in the list of a
  conversation's designs and on the project's page. The tab is the design's mark and name; the page is the well
  under it on the same ground; the design's state is the page's first line; each child's leading edge is under the
  design's name. A contract's epic on the design's page keeps D17's head and well. Tokens: none is missing
  (`surface-well` for the block, `surface-side` for the tab and the page, `radius-1`, `radius-2`, `space-2` to
  `space-12`, `size-gauge` and `size-glyph` for where the name begins, the bold and regular weights). No new data: the nesting
  is what B19's list already gives (a conversation, what it owns, a design, its contracts and epics, their steps).
  The rail needs, per project, each conversation that works a design, with the design's contracts and epics.
- **On Android and the web under 760** what is opened is a sheet over the chat, under the band of its bracket (D9).
- **Running things in the inbox's tree.** A conversation's sub-agents and shells are rows under it, and a design's
  steps are rows under the design, each with who it is and what it is for. The session's state has them; the inbox's
  list does not carry them today.
- **Activity lines.** What is running under a conversation, in start order, each with who it is, **what it is doing in
  words**, and when it started. Sub-agents and shells are in the session's state today, with a description and an
  activity. Two things are new:
  - a design's steps (research, a steelman pass) must be served as the conversation's running things, with words for
    what each is for ("how a table is published", "discovery · reading the four drafts"), which is B3 and B9 plus a
    field;
  - a line needs words even when the agent gave none, so the server falls back to the step's or the agent's brief,
    first line.
- **The detail of a running thing**: its brief and its last tool lines. A step has this today (`step_status`); a
  sub-agent's is in the session's transcript.
- **Ending.** A thing that ends is already a line in the transcript (a step's end, a finished task). Nothing new.

Scenarios: `subject-none`, `subject-design`, `subject-open`, `subject-contract`, `subject-epic`, `subject-epic-alone`,
`subject-many`, `subject-many-open`, `activity-one`, `activity-several`, `activity-open`, `activity-ended`,
`activity-failed`.

### T2a. Machine text

The token change for two faces needs a list of what is machine text that no component's own font can override. Here
it is the guard rule in `css/type.css`. On Android it is the mono style applied to code, ids, commands and paths by
kind, not per screen.

### T2b. Two faces in the tokens

`tokens.json` gains a reading face and a face per type level: Inter at 13/18, 15/21, 18/24 and 28/34; mono kept for
the label and for a machine small and body; a read measure of 70ch; the bold weight. `gen-tokens.mjs` writes them for
the web and Android, and Android needs an Inter subset in `res/font`. `css/type.css` here is the stand-in.

### T3. Icons

`design`, `steel`, `lock`, `after`: the paths are at the end of `js/icons.js`. `foldBack` (D15) is beside `back`.

### T4. What today's clients change

- The rail and its groups go; a conversation gains a subject and activity lines (T1).
- The contract page is drawn from rows; an accepted contract gains the view of the work.
- The design's page, and the design's lines in a transcript, are new.
- The requirement rim replaces the gauge wherever an epic is marked.

### T5. The open colour

The row of what is open, its neck and its card's spine are one colour (D14). The system has a role's fill (10 in 100)
and line (35 in 100) only as see-through colours, and the row crosses three grounds, so it needs an opaque one.
Round 8 defines it in `css/design.css`:

- `--open`: `color-mix(in srgb, var(--o-role-focus) 35%, var(--o-surface-side))`
- `--open-hover`: the same at 45, for the row and for Fold back under the pointer

`tokens.json` gains both (as `surface-open` and `surface-open-hover`, or under the focus role), and `gen-tokens.mjs`
writes them for the web and Android, where they are plain colours. Text on them is `ink-1`.

### T6. Fold back

The card's head begins with Fold back and has no New window and no Close (D15). Both clients: the control is the
first in the head, on the spine, in `surface-open`; `]` does the same; the icon is `foldBack`. The web's panel code
that puts Close and New window at the right of a record's head goes. Android's sheet is unchanged until
`QUESTIONS.md` 3 is answered.

### T7. Motion

`flows.md` 10a has each move part by part (D16). What the clients need that they do not have:

- **A thing that unfolds from a point.** The system's drill moves 16 and fades. A card rising out of its neck is also
  scaled about a point: 0.86 by 0.5 at the start. Those two numbers are raw in `css/design.css`; they want tokens
  (`move-fold-scale-x`, `move-fold-scale-y`) beside `distance-drill`.
- **Two lengths read at the time of the move.** The height of the open thing's row in the inbox (the card's
  transform origin), and how far the chat's middle is from where it will be (it moves by that much). On the web that
  is two measurements before the first frame; in Compose it is the row's position from its layout coordinates and a
  shared-bounds move for the chat.
- **Old and new together.** While a card is replaced the old one folds as the new one rises, so both are drawn for
  200 ms.
- **Reduced motion**: every move is a swap. The tokens already collapse to one 100 ms step; these moves go further
  and do not run at all, since a 100 ms scale from a point is a flash.

Scenarios: `motion-open`, `motion-switch`, `motion-other`, `motion-close`.
