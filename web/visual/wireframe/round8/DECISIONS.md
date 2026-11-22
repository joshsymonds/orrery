# Round 8: the contract stage, revised

Round 8 draws how a piece of work goes from an idea in a conversation to accepted contracts that run as epics, for the
web at the desk, the web under 1250 and under 760, and the Android app. It is a proposal: nothing here is built.

This is the third version of the round. The owner reviewed the first (commit `de0e95f8a`) and corrected it; he reviewed
the second (`5e34f5298`), said "Otherwise this looks really good.", and asked for five more things
`[C L2290 d4bc3c81]`, which are under "The owner's feedback on the second version" below. Of the first he said
`[C L2230 63c9ab18]`: "this just seems to have little to do with how my actual process of reading designs and
interacting with agents works … I am fine suggesting improvements to it but they cannot be snuck in via designs."
So the round now stands on three documents, in this order:

1. `PROCESS.md`: how he works a design today, from his transcripts and records, every claim cited.
2. This file: what is drawn, and for each thing where it comes from: his process, something he agreed to, or one of
   his corrections.
3. `PROPOSALS.md`: what I would change in his process. None of it is drawn as a default. Two proposals are drawn, as
   scenarios in the board's last group, each marked as a proposal.

Every scenario names its basis: on the board, in the frame's bar, and beside the phone. `node check.mjs` fails a
scenario with no basis, a proposal outside the proposals group, and any drawing that brings back what the corrections
took out.

Citations are `PROCESS.md`'s: `[C L2230 63c9ab18]` is line 2230 of transcript C, message `63c9ab18`. Its table of
letters is at the top of that file.

Open `index.html` (the board lists every scenario with its id and basis), `desk.html#<id>`, `narrow.html#<id>` (the
desk's drawing in a window 1000 wide), `phone.html#<id>` and `catalog.html`. Left and right arrows page through.

110 scenarios: 108 drawn for the desk, 108 for the phone. `node lint-css.mjs` holds the sheets to the tokens. Neither
script takes a picture.

## The owner's corrections

Each is binding. Each says what he said, what was drawn before, and what is drawn now.

### C1. Design is not a kind of session

"I DON'T want a new type of session type for Design. It's something you can do in any session and Epics are linked to
it, but you don't start a 'Design session' or a 'Regular session.'" `[C L2230 63c9ab18]`. He had said it before the
round too: "Just an existing kind of session, it just uses MCP tools to invoke the contract. It can appear in the right
like other action bar items." `[C L580 queued]`.

Before: eight scenarios started a design: from a project's page, from New, from a form with a switch, by a control
inside a conversation, and by converting a conversation.

Now: a design appears because a conversation starts working on one. He says so in the conversation ("Agreed, let's
brainstorm this.", as at `[D2 L4251 9504336e]`), the Director records it with a tool, one line in the transcript says
it happened, and the design is a tile on that conversation's action bar. `design-said`, `design-first-moment`. The New
panel, a project's page and the inbox have nothing about designs to start. The fault was in the brief, which said
there is no special session kind and then asked for start flows.

### C2. No goal file to run

"What is 'Run a goal file' and why is it related to this?" `[C L2230 63c9ab18]`. `PROCESS.md` 9 finds what the words
have meant: he hands the contract stage to the Director with a principle to decide by, in a message
(`[D1 L2387 e7779681]`, `[N L1300 09f4ed53]`, `[H L25432 queued]`); the goal file is the Director's own brief to a
sub-agent (`ROUND6-BRIEF.md:3-6`), never something he runs.

Before: "Run a goal file" was an entry point, and a goal-file run was a mode with its own banner and dock.

Now: delegated work is drawn as he does it. His message of delegation is recorded and heads the design, quoted; every
decision made under it carries the Director's name and reason; "Decided for you" lists them by kind; he reads the
result as the Director's report in the conversation. `delegated-told`, `delegated-read-after`, `delegated-contract`,
`delegated-ledger`. No decision made for him is ever recorded as his, which is the thing he minded
`[D2 L3982 0eef785b]`.

### C3. A pane must visibly belong to its element of the action bar

"it's impossible to determine that a pane on the right is linked to the action bar, the double line is confusing and
not sufficient. Fix that now, this should be more clearly part of the action bar (and that should apply to all action
bar elements)." `[C L2230 63c9ab18]`. Earlier, of the same thing: "it is unclear that the right-hand stuff is a child
or related to the left" `[D1 L1321 99092806]`.

Before: the pane was a card with its own border beside the bar, the bar had its own edge (the double line), and the
lit tile wore a small coloured mark.

Now the lit tile is a tab and the pane is its page:

- **One ground.** The lit tile takes the pane's ground, not the bar's.
- **One outline.** The pane has no edge of its own toward the bar. The bar draws that edge, as tall as the pane, and it
  stops at the lit tile; the tile carries the outline around its other three sides. Tile and pane are one shape, and no
  second line lies between them.
- **One name.** The pane's head begins with the tile's own face (a design's dots, an epic's rim, the agent or shell
  icon) and the tile's group name, before anything else.
- **Every element.** Design, a contract inside its design's pane, an epic with its own tile, an epic of a group of
  dots, the sub-agents, what was left running. `bar-all`, `bar-design`, `bar-contract`, `bar-epic`, `bar-epic-one`,
  `bar-agents`, `bar-running`, `bar-many`.
- **Under 1250** the pane lies over the conversation and stays joined to its tile: the bar is never covered.
- **On touch** the bar is a row of tabs under the title. The first tab is the conversation; then each thing it holds.
  The lit tab stands on the strip's lower edge on the page's ground, and the page's head repeats its face and name.
  The two lists round 6 opened as sheets on touch are tab pages now, so every element opens the same way.

The catalogue has `ActionBar`, `PaneTab`, `PaneHead` and `TabStrip`, each kind in each state. It builds on
`round7/head-and-rail.html`: the head and the collapsed inbox are as round 7 chose them.

### C4. The Director runs the passes; every question can be settled by talking

"What is the 'Run discovery' button doing there? No no, this must be handled automatically from the Director. I should
be answering questions via chat; the Director can present the questions to you as well (or tell you to find the design
questions in the design). Either way it should have tools to resolve the design questions via chat, not just via
button presses." `[C L2230 63c9ab18]`.

Before: Run discovery and Run closure were buttons with confirms; a question was answered by option controls on the
page.

Now:

- Research, discovery and closure start by themselves and are visible while they run: on the design's tile, in the
  stage strip, in the budget, in the inbox. No page has a control that starts one. `design-research`,
  `steelman-running`, `closure-running`. When a pass fails or comes back blocked the Director runs it again and says
  so. `steelman-failed`, `steelman-blocked`, `closure-blocked`, `research-failed`.
- The Director asks in the conversation, with a recommendation, as `PROCESS.md` 3 finds, and he answers in words.
  Each answer is recorded with his words; the design shows the answer, that he settled it, and the words. Since his
  feedback on the second version each question has its own thread and box (F2 below). `design-questions`,
  `design-questions-answered`, `steelman-returned`, `steelman-decided`, `contract-decision-answered`,
  `contract-addition-kept`, `contract-accept-chat`.
- An answer that is a question back settles nothing, and the design says he asked back. `design-questions-answered`.
- A finding's own control stays as the second way, because he agreed to it before the round (`[C L310 b7827613]`,
  "6. Seems reasonable." `[C L580 queued]`; `[C L1925 82d1de5e]`, "Agreed on all." `[C L1976 0b8c6660]`) and ranked
  such controls second after it. `finding-on-page`. A question's option controls became part of its thread (F2).

### C5. No split screen

"a 'split' screen is also totally useless UX. It's something a Director should handle in conversation."
`[C L2230 63c9ab18]`. `PROCESS.md` 5: his whole input to a split was "4. However many." `[D2 L4549 53560fb5]`, and the
Director splits again by itself when a contract runs long `[D2 L4907 88d2a356]`.

Before: a split was proposed as a question with a picture, done by hand with a form of boxes, and rows could be moved
or held in a second contract from a menu; the start order could be edited.

Now the design shows the result: the contracts, and a map of the order they can start in, read and never edited.
`design-split`, `design-overview`. To change either he says so. There is no split form, no row menu, no order editing,
and their components are gone.

### C6. A design and its epics are visibly linked, and the work is read from the contract

"There needs to be an obvious link between a design and its child epics. It should also have a view of work that is
being done from the contract perspective. Epics should become children to designs probably in the inbox."
`[C L2230 63c9ab18]`.

Now:

- **In the design**, an accepted contract's row leads with its epic's mark, and the epic hangs under the row on its own
  line, with its running steps. `design-epics-waiting`, `design-epics-running`, `design-epics-released`.
- **On the action bar**, the epics of a design's contracts are a group named "its epics" that hangs from the design's
  tile by a line, with no rule between them. `rail-design-epics`.
- **In the inbox**, the tree is conversation, design, epic, step. `inbox-design`, `inbox-design-epics`.
- **On a project's page**, an epic that came from a design is a line of the design's card, never a card beside it.
  `project-design-epics`.
- **From the epic**, the pane's head leads with the design's name, and its first door is the design.
  `epic-from-design`.
- **From the contract**, an accepted contract opens on the work: its epic, then every requirement in the contract's
  order with its state, the tasks working it, and its red and green proof. `contract-work`.

The epic's mark is the one he already chose: "one segment per Requirement in contract order, tones
proven/in-flight/held/failed/not-reached" (`orrery-0668c87/orrery-legible-epics/decisions.md:8-9`). The contract's
view uses the same five states, so a segment of the mark and a row of the view are the same fact.

### C7. The type stays

Relayed by the coordinator with the corrections: Inter looks good; keep the type. Inter for reading text and Orrery Mono for machine text, as decided on 2026-11-21: 15/21 body,
13/18 small, 18/24 title, 28/34 display, a read measure of 70ch. Nothing changed.

## The owner's feedback on the second version

All of it is one message, `[C L2290 d4bc3c81]`. "Otherwise this looks really good."

### F1. The catalogue: a title too far from its text

"the title of action bar elements is too far away from its text … the wireframes look correct, so you can just ignore
this one". The cause was the catalogue's own sheet: `.wf-cat section` made every `section` a grid with gaps, and a
pane's page is a `section`, so inside a cell its title row was pushed off its body. One rule in `css/wire.css` makes a
page inside a cell a page again. No component changed.

### F2. Each question is its own small conversation

"is it possible to have a text box in the design view, AND a similar text box in the conversation view? … a
sub-conversation … so I don't have to answer like: 1. Yes. 2. Yes. … Might also be nice just to have an 'Accept' button
that does the same thing."

Drawn as `QuestionThread`, which is round 6's Ask grown a thread:

- **One block per question**, with the question, its options with the recommended one marked, and under them its own
  thread, its own answer box, and Accept.
- **In two places from one record.** The Director's message that asks is followed in the transcript by a block of its
  questions; the design lists the same threads under Questions, and a contract lists the ones it carries under
  "Decisions I need from you". An answer in either place shows in both. `design-questions`
- **Accept takes the recommendation** and is the same as typing it. It settles at once, with no turn of the
  Director's. `question-accept`
- **Typing** in a question's box is his answer to that question and to nothing else. An option's row puts that option
  in the box. `question-typing`
- **Back and forth.** A question back does not settle it: the Director answers in the same thread, the block says so
  in attention, and the box stays. `design-questions-answered`, `contract-decisions`
- **Not an option.** The Director reads what he typed, says in the thread what it took it as, and records that with
  his words. `question-not-option`
- **Settled**, the block is one line: the answer, that he settled it, how (accepted the recommendation, or his words
  quoted, and in which place), with the thread folded behind it. `contract-decision-answered`
- **The Director is told** by one line in the transcript per answer ("Answered · Q1 settled: as guessed"), and sees it
  as his answer to that question. `steelman-decided`
- A reply in the conversation's own box still works, and is recorded as "from your reply in the conversation".

The steelman's choices are questions, so they are threads too. `steelman-returned`. What this needs from the server is
`BACKLOG.md` B4.

### F3. Code is in Orrery Mono, and cannot fall back to Inter

"`hash := sha256.Sum256(body)` needs to be in my nice monospace font, and other similar code blocks."

Three faults were found, and one cause under them:

- A research report's evidence line was a plain `span`. It is `code` now.
- A fenced code block in a reply (`.prose pre`) and the recorded line of an Ask (`.ask .record code`) took the small
  reading token, because their rules were more specific than the rule that named them machine text.
- A test's name, a release target, a live tool line in the inbox, an agent's activity and several paths in prose were
  not marked as code at all.

The cause was that machine text was declared by a rule any later or more specific `font` could override. It is now
one guard rule in `css/type.css`, the only font declaration in the sheets marked important: `code`, `pre`, `kbd`,
`samp`, and the classes for ids, commits, tool lines, logs, paths and commands. `node check.mjs` fails if the guard
loses one of the four tags, if any other font is marked important, or if a drawing holds text that reads as code (an
assignment, a call, a file with its extension, a test's name, a command, a path) outside every element the guard
names. Every place it found is fixed, and putting the first fault back makes it fail.

### F4. The log's lines

"The tag is good but the lines are kind of jumbled and the ones without a tag don't look as great."

Every line now has the same four parts in the same columns: when (mono), who, what, and under the what, why. Who is a
`WhoTag` of one shape for all three makers, so the names form a straight edge; the Director's is in the engine's
colour, his and orreryd's differ by icon and ink. His words stand on his rail; the Director's reason is plain. On the
phone the when and the who share the first line. One answer is one line: "Settled Q1, Q2 and Q4" became three.

### F5. The action bar: alternatives to compare

"'Design' => 'Its Epics' in the action bar is confusing, and overall the action bar is just too empty. Right now in
this session it has one running agent (I think?) but this just seems like a bad way to express this. We might need a
better visual idiom than the action bar unfortunately..."

The bar is not replaced. It is kept as the baseline group, and three alternatives are drawn beside it, each its own
group, each for the same three conversations (one running sub-agent; a design with three epics; a busy one) and once
with a pane open. Each is marked "ALTERNATIVE" in the frame. All four keep his corrections: a design visibly linked to
its epics, epics as its children, and a pane that belongs to what opened it. `QUESTIONS.md` 1 recommends B.

| | what it is | what it fixes | what it costs |
|---|---|---|---|
| **Baseline: the action bar** `hold-bar-agent`, `hold-bar-design`, `hold-bar-busy`, `bar-design` | A rail of tiles in named groups; the lit tile is the pane's tab. | Nothing new. Each design is now followed by its own epics. | A full-height rail for one tile. Icons and a count say little: one agent is a "1". "design" then "its epics" has to be decoded. |
| **A, the column** `hold-list-agent`, `hold-list-design`, `hold-list-busy`, `hold-list-open` | A column of words on the right: the inbox's tree for this conversation. The lit row is on the pane's ground and breaks the column's edge. | Parent and child read as in the inbox. An agent is a row that says what it is for and what it is reading. No column when nothing is held. | 264 of width whenever anything is held; with a pane open there are three columns and the conversation is the narrowest. A column for one row is still mostly empty. |
| **B, the shelf** `hold-shelf-agent`, `hold-shelf-design`, `hold-shelf-busy`, `hold-shelf-open` | One row under the title. A design is a capsule holding its epics; the lit chip is a tab standing on the row's edge, directly above its pane. | Nothing is ever empty: no row when nothing is held, one chip in words for one agent. The link is containment, with no label to decode. The pane hangs from its tab. Desk and phone are one idiom. | A row of height when anything is held (it replaces the band's ask lines, so often none). A busy row scrolls sideways. Several agents are one chip, so each one's work is a press away. |
| **C, the work pane** `hold-pane-agent`, `hold-pane-design`, `hold-pane-busy`, `hold-pane-list`, `hold-pane-open` | One line in the title row says what is held; it opens one pane, which lists everything and is drilled into. | The least chrome: nothing beside or under the conversation. One agent is a phrase in the title. | Epics are not seen until the pane is open. Moving between two things goes through the list. With no tile to join, the pane's belonging rests on a lit line and a trail of names. |

The catalogue has `HoldsColumn`, `HoldsFold`, `HoldsShelf`, `HoldsLine` and `HoldsCrumbs`.

## What research took out as well

`PROCESS.md` 7 found he had already turned these down, before round 8 drew them `[G L2164 85803667]`,
`[G L2169 acd85e32]`:

- **A "Read first" list** of the rows that deserve a second look: "illegible and still useless." Removed.
- **Marks on a line for where it came from** ("from D2", "inferred", "rests on a NOT FOUND"): "Confusing, why not just
  say it in English or something? Or use a table that shows risks?" Removed. A row now carries two marks at most, and
  both are states of the record: the Director is writing it now, and the version that changed it. Where a row came
  from is a sentence in its own cell. Risk is the table he asked for. `contract-failures`, `contract-assumptions`.
- **A dot for "not looked at"** on decisions made for him. It was mine, and he has not asked for it. It is proposal P3.

## What is drawn, and where each thing comes from

### A design is a record of what the conversation settled

It holds what was asked for, the research, the questions and his answers, the approaches, the steelman's passes and
ledger, the contracts and their order, and a log. He raised the level above the epic himself: "Do we need a structure
ABOVE an epic that we work from and identify?" `[C L580 queued]`, and agreed to the design record at
`[C L1976 0b8c6660]`. It is read at a glance far more than it is operated.

Its page reads newest part first: what was asked for, the stage strip, Now, the contracts, the steelman, the approach,
the questions, the research, the log. The strip's six stages are the ones the Director's own work has: Research,
Questions, Design, Steelman, Closure, Proposed. It says where the design is and gates nothing.

### Who decided is always said

Three names, the ones his own contract uses: "you, the Director, or orreryd" `[D2 L4586 4047bd8c]`. His decisions quote
the words they were taken from. The Director's are in the engine's colour, with its reason. The catalogue's `ByMark`.

### The steelman

- **The budget** is two cells in words: discovery, one; closure, at most one. Each says left, running, used and how it
  came back, or not used and why. It has no control.
- **The Director sorts the findings.** It adopts what only needs the text changed and brings him the choices
  (`[D2 L5155 3f36923e]`, `[T L646 d77b8211]`). The ledger shows every finding with who decided it.
  `steelman-returned`, `steelman-revise`.
- **Closure is the Director's call.** It runs it `[T L720 8d9cc247]` or skips it `[G L2349 ff8fd8a3]`. When closure is
  not ready, the Director revises or accepts a risk and tells him; there is no further pass `[T L820 57a363e2]`.
  `closure-ready`, `closure-still-open`, `closure-concern`, `closure-skipped`, `closure-accepted-risk`.
- **The ledger freezes when closure starts**, and says when.

### A contract

- It is the document he approved: one page, headings that are questions, plain words, tables `[G L2270 2b7f37fd]`.
  Ten sections, drawn from the contract's rows.
- Each contract numbers its own rows, as his contracts do. A row of another contract is named with it:
  "office-alerts R3". One id across a design is proposal P5.
- **Length is a warning, never a refusal**: "The longer this is the more likely I am to just scan it."
  `[G L2332 c37de990]`; "I am on the fence about the 40-line limit." `[C L580 queued]`. A meter on the decision line.
  `contract-long`.
- **Keep and Strike** are on a row nobody asked for, and are also said in the conversation ("Sure yes, add it."
  `[H L9846 6e03dbc7]`). `contract-additions`, `contract-addition-kept`, `contract-addition-struck`.
- **A step that cannot be undone** must have been on screen before Accept at severe care, as the product has it
  (`web/src/contracts.ts:51-53`). `contract-irreversible`. Holding at every level of care is proposal P6.
- **Accept is one press**, as in the product, or a few words in the conversation ("Yes, accepted." `[N L878 39c8c2d0]`;
  "accept both in Orrery or tell me to accept them here" `[T L820 57a363e2]`). The record says which way and, for the
  conversation, quotes him. `contract-ready`, `contract-accepted`, `contract-accept-chat`. A confirm is proposal P1.
- **Versions, set aside, reopen, talk about a row** are round 6's (`../round6/flows.md` 7) and unchanged.
- **A change after acceptance is a new version of the contract**, never a note elsewhere `[A L1859 f839ca7b]`.

### After acceptance

An epic that cannot go on does not stop to ask him unless nobody along the chain can settle it: "implementer =>
orchestrator => director => Josh" `[D2 L4569 3bf82a37]`, `[D2 L11246 25af5d75]`. When it does reach him, the Director
asks in the conversation with a recommendation, and the page starts or changes nothing. `design-epic-gaps`,
`successor-set-aside`.

### Notices

No new kind. The Director's questions and the steelman's choices notify as a conversation that waits on him and open
it; proposed contracts open the design; a release is quiet. A push has no option buttons, since the questions are
prose with reasons, and nothing on a notification accepts. `notice-design`, `android-design-notifications`.

## What changed in the scenario list

First version: 111 scenarios. Second: 92 (45 removed, 26 added). This version: 110 (19 added, 1 removed).

Since the second version. Added: `question-accept`, `question-typing`, `question-not-option`; `hold-bar-agent`,
`hold-bar-design`, `hold-bar-busy`; `hold-list-agent`, `hold-list-design`, `hold-list-busy`, `hold-list-open`;
`hold-shelf-agent`, `hold-shelf-design`, `hold-shelf-busy`, `hold-shelf-open`; `hold-pane-agent`, `hold-pane-design`,
`hold-pane-busy`, `hold-pane-list`, `hold-pane-open`. Removed: `design-question-page`, whose option controls are now
part of every question's thread. Redrawn with threads: `design-questions`, `design-questions-answered`,
`steelman-returned`, `steelman-decided`, `contract-decisions`, `contract-decision-answered`.

From the first version to the second:

Removed, by correction:

- **C1:** `start-project`, `start-new`, `start-form`, `start-starting`, `start-refused`, `start-in-convo`,
  `start-said`, `start-convert`.
- **C2:** `start-goal`, `start-goal-missing`, `goal-running`, `goal-read-after`, `goal-contract`, `goal-ledger`.
- **C4:** `steelman-not-run`, `steelman-run-confirm`, `steelman-cannot-run`, `closure-confirm`, `closure-risk-form`,
  `closure-residual`, `finding-dispose`, `finding-defer`, `finding-open`, `ledger-disposed`,
  `design-question-picked`, `design-question-other`, `design-approach-picked`, `contract-before-steelman`. Renamed with
  the pass now automatic: `steelman-discovery-running` to `steelman-running`, `steelman-needs-decision` to
  `steelman-returned`.
- **C5:** `split-proposed`, `split-by-hand`, `row-move`, `row-hold`, `row-moved`, `edge-add`, `edge-added`.
- **Proposals no longer defaults:** `contract-accept-confirm` (now `proposal-accept-confirm`), `successor-warned`.
- **Handing a design to another conversation**, which nothing in his process does: `design-handover`,
  `design-taken-over`, `design-convo-archive`, `design-set-aside`. `phone-accept` and `phone-accepted` are the phone
  drawings of `contract-ready` and `contract-accepted`.

Added: `design-said`; `design-question-page` (since removed); `steelman-running`, `steelman-returned`, `steelman-decided`,
`finding-on-page`, `closure-accepted-risk`; `design-split`; `contract-accept-chat`; `contract-work`,
`epic-from-design`; `delegated-told`, `delegated-read-after`, `delegated-contract`, `delegated-ledger`; `bar-all`,
`bar-design`, `bar-contract`, `bar-epic`, `bar-epic-one`, `bar-agents`, `bar-running`, `bar-many`;
`design-convo-archived`; `proposal-accept-confirm`, `proposal-digest`.

## What this changes in round 6 and round 7

| earlier | round 8 |
|---|---|
| Round 6: the rail's groups are contract, epics, agents, running. | design, its epics, agents, running. A contract is in its design's pane. |
| Round 6: a pane is a card beside the rail; the lit tile has a mark. | The lit tile is the pane's tab: one ground, one outline, and the pane's head begins with the tile's face and group. |
| Round 6: on touch a tile opens a page or a sheet. | On touch the bar is a row of tabs, the conversation first; every element is a tab page. |
| Round 6: an epic's mark is a gauge of tasks. | The requirement rim he chose in orrery-legible-epics, wherever a design's epic is drawn. |
| Round 6: an epic hangs under its conversation. | An epic that came from a design hangs under the design, which hangs under the conversation. |
| Round 6: a ContractBlock in the transcript. | A DesignBlock: started, answered, recorded, split, steelman, proposed, accepted, set aside, delegated, refused. |
| Round 6: the Ask, one question with options, pick then confirm. | A QuestionThread: the Ask with its own thread, its own answer box and Accept, in the transcript and in the design. |
| Round 6: machine text is whatever a component's font says. | One guard rule names it, and check.mjs holds drawings to it. |
| Round 6: `contract-to-accept`, `convo-contract`. | `contract-proposed`, `rail-design`. |
| Round 6: one face. | Two. |
| Round 7: the head (A4) and the collapsed inbox (B2c). | Kept as drawn. |

## Not drawn here

A task's page and a worker's session are round 6's and unchanged. A design's epics link to them.
