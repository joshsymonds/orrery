# Round 8: the contract stage, revised

Round 8 draws how a piece of work goes from an idea in a conversation to accepted contracts that run as epics, for the
web at the desk, the web under 1250 and under 760, and the Android app. It is a proposal: nothing here is built.

This is the seventh version of the round. The owner reviewed the first (commit `de0e95f8a`) and corrected it; he reviewed
the second (`5e34f5298`), said "Otherwise this looks really good.", and asked for five more things
`[C L2290 d4bc3c81]`, which are under "The owner's feedback on the second version" below; he reviewed the third (`ce3f2c2de`) and
removed the action bar `[C L2397 860e5c06]`, which is under "The owner's decision on the action bar"; he reviewed
the fourth (`750ddb7bd`), liked it, and named three faults `[C L2458 96efcda0]`, which are D5; of the fifth
(`52f759eef`) he kept the bracket's shape and rejected its colour `[C L2488 7487fffb]`, which is D6; of the sixth
(`0631441cb`) he said the head was unclear `[C L2514 a88f560b]`, which is D7. Of the first he said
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
desk's drawing in a window 1000 wide), `phone.html#<id>` and `catalog.html`. Left and right arrows page through, and
`p` plays a move.

113 scenarios: 111 drawn for the desk, 105 for the phone. Four of them are moves (the MOTION group, D16), each drawn
in two states. Three scripts check them, and none takes a picture:

- `node check.mjs` runs every page's scripts without a browser, draws every scenario, and holds the drawings to the
  corrections.
- `node lint-css.mjs` holds the sheets to the tokens.
- `PLAYWRIGHT_CORE=<node_modules> node overflow.mjs` opens every page in a headless browser and reads lengths from the
  DOM. It fails when a page is wider than its window, when an element ends past the window with nothing clipping it,
  or when content spills out of its box. It measures every drawing at 1440, 1100 and 1000 for the desk and 412 for the
  phone, every frame with the wireframe's bar at 1440 and 1100, and the board and the catalogue: 1140 pages. It also
  reads the look and the links of D12, D14 and D15 from computed styles, measures each move in its state before and
  its state after, and runs Play (D16). It writes nothing.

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
it happened, and the design is the subject in that conversation's head (D1). `design-said`, `design-first-moment`. The New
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

### C3. A pane must visibly belong to what opened it

"it's impossible to determine that a pane on the right is linked to the action bar, the double line is confusing and
not sufficient. Fix that now, this should be more clearly part of the action bar (and that should apply to all action
bar elements)." `[C L2230 63c9ab18]`. Earlier, of the same thing: "it is unclear that the right-hand stuff is a child
or related to the left" `[D1 L1321 99092806]`.

The second and third versions answered this on the action bar: the lit tile was a tab and the pane its page. He has
since removed the bar (D1 below). The correction stands as a rule for whatever opens a pane, and `check.mjs` holds
every drawing to it:

- exactly one thing is lit as what the pane came from;
- the pane's head begins with the face and the words of that thing;
- a pane opened from the subject hangs from the subject's row, with no line between them.

### C4. The Director runs the passes; every question can be settled by talking

"What is the 'Run discovery' button doing there? No no, this must be handled automatically from the Director. I should
be answering questions via chat; the Director can present the questions to you as well (or tell you to find the design
questions in the design). Either way it should have tools to resolve the design questions via chat, not just via
button presses." `[C L2230 63c9ab18]`.

Before: Run discovery and Run closure were buttons with confirms; a question was answered by option controls on the
page.

Now:

- Research, discovery and closure start by themselves and are visible while they run: as a line above the composer, in the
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
- **In the conversation's head**, epics are part of their design's line and are reached through it; they have no
  place of their own (D1 below). `subject-design-epics`, `subject-epic`.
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

### F5. The action bar: alternatives, none chosen

"'Design' => 'Its Epics' in the action bar is confusing, and overall the action bar is just too empty. Right now in
this session it has one running agent (I think?) but this just seems like a bad way to express this. We might need a
better visual idiom than the action bar unfortunately..."

The third version (`ce3f2c2de`) kept the bar as a baseline and drew three alternatives beside it: a column in words,
a shelf of tabs under the title, and one line with one work pane. None worked for him, and they are removed. What
replaced the bar is D1.

## The owner's decision on the action bar

### D1. The action bar is gone; its parts are on the page

His diagnosis: "The problem with the action bar is a lot of dead space for something pretty opaque (for example, here
the only running thing is an agent and it isn't clear what it is for all the space it eats). So maybe it should be
tabs at the top. But the tabs at the top is wrong because the most important thing about a conversation is its
director view/chat." `[C L2379 3bfbe984]`. His decision, on the coordinator's proposal: "I agree with your
recommendation. Let's try axing the action bar and adding its components to pages directly." `[C L2397 860e5c06]`.

It is the default now, on the desk, under 1250 and on the phone. Every scenario that drew the bar or its pane draws
this instead.

**The chat is the page.** A conversation's page is its title row, the machine's band, the chat and the composer. No
rail stands beside it and no strip of tiles or tabs lies over it. A conversation that works on nothing and has nothing
running shows nothing more. `subject-none`

**What it works on is the subject in its head.** Under the title: "Working on", the thing's face, its name, where it
stands in words, and what it asks of him when it asks. `subject-design`, `subject-design-epics`

- Pressing it opens the design beside the chat, inside a bracket that begins at the subject (D5). `subject-open`
- Contracts and epics are reached through their design, as the inbox's tree has them. The subject stays lit, and the
  pane's head says the way. `subject-contract`, `subject-epic`
- An epic steered without a design is the subject the same way. `subject-epic-alone`
- Under 1250 the pane lies over the chat, in the same bracket.
- On the phone the pane is a sheet over the chat, in the same bracket, directly under the subject's band.

**What runs is a line above the composer.** A step of the design (a scout, a steelman pass), a sub-agent or a shell is
one line that says who it is, what it is doing in words, and for how long. `activity-one`, `activity-several`

- Nothing running: no line, and no room taken.
- More than three fold to a count, so the composer never leaves the screen.
- When one ends its line goes, and it is an ordinary line in the conversation where it ended, as a tool result is. A
  failure is the same: a red line in the conversation, with what was done about it after. `activity-ended`,
  `activity-failed`
- Pressing a line opens its detail beside the chat, or as a sheet on the phone. The line is lit in the bracket's
  colour (D6), and the pane is a card on the side's ground with a spine in that colour. It came from the foot of the chat, so it
  cannot sit in the subject's bracket. `activity-open`

**What this fixes.** His three complaints. No dead space: nothing is drawn for nothing. Not opaque: one agent is a
sentence, and a design is its name and state. The chat stays first: everything else is a line of the head or of the
foot.

**What it costs.** Epics are no longer seen at a glance beside the chat; they are in the subject's words ("1 released
· 2 building"), in the inbox's tree, and one press away. A conversation with several designs needs a list (D2).

### D2. A conversation steering several designs

The Director's own conversation may work several designs at once. Drawn: the subject is a short list on its one line,
up to three designs, each with its face, name and state, then "and 1 more · all 4", which opens an overview of them
under the subject's row. The overview is the inbox's tree for this conversation: each design, and its epics under it.
`subject-many`, `subject-many-open`. Whether that is enough is `QUESTIONS.md` 1.

### D3. Starts-after lines run only inside one design

"Yes, within-a-design only at this point." `[C L2397 860e5c06]`. A contract may start after other contracts of the
same design, never after a contract of another design. Two designs in one conversation are independent of each other,
and the overview in D2 draws no order between them.

### D4. A baseline is kept, small

Three scenarios draw the old bar, marked BASELINE, for the same conversations as `activity-one`,
`subject-design-epics` and `subject-open`: `baseline-bar-agent`, `baseline-bar-design`, `baseline-bar-open`. Its code
is in `js/baseline.js` and nothing else draws from it. `check.mjs` fails any other scenario that draws a rail of
tiles or a strip of tabs.

The catalogue has `Subject` and `ActivityLines` in every state, `PaneHead` and `DesignsOverview`. `ActionBar`, `Tile`,
`PaneTab` and `TabStrip` are gone from it.

### D5. The pane is another surface, and it is held by its subject

"I like this, feels almost TNG-ish with the rounded corners. The inset is not differentiated enough from the
conversation though, and the 'working on' thing and how it relates to the table that's open is unclear. I don't see
what 'open beside' does here either." `[C L2458 96efcda0]`. The direction and its rounded forms are kept. Three
changes:

**1. The pane is a different surface from the chat.** The chat is on the page's ground. A pane is on the side's
ground, the one the inbox is on, which is the darkest surface the system has. That holds beside the chat, over it
under 1250 (where it also casts the side's shadow), and for the phone's sheet. Before, both were on the page's ground
with a hairline between them. Only tokens the system has are used: `surface-side`, `surface-raised`, `radius-3`,
`space-8`, `elevation-side-end`. None was missing.

**2. What carries the link between the subject and its pane.** A bracket, in one colour, with no words:

- While the pane is open the subject's row is a **band**. Its colour is D6.
- The band goes on **down the pane's left side as a spine and under the pane as a foot**. The pane sits inside the
  bracket with its inner corners rounded; the chat is outside it, its near corner rounded where the band turns down.
- On the band, the thing that is open is a **pill on the pane's own ground**: its face and its name. With several
  designs the pill is the one that is open.
- The pane's head begins with the same face.

It is the same on the desk, under 1250 and on the phone, where the sheet fills the page under the conversation's head
and the band is directly above it. `subject-open`, `subject-contract`, `subject-epic`, `subject-epic-alone`,
`subject-many-open`. A pane opened from an activity line cannot be bracketed, since its line is at the chat's foot: its
line is lit in the bracket's colour and the pane has a spine in it. `activity-open`

**3. "open beside" is removed.** It was a label of the subject's state at the end of its row, not a control: the whole
row is the control. It did nothing that pressing the subject does not do, and now that the band says the subject is
open, it said nothing either. With it went its phone form, "open below", and the word "Open" at the end of the closed
subject, which was the same label for the other state. What is left is in D7: the subject's pill is its one control,
and its chevron says its state. The inbox row's More was also labelled "Archive, open beside…" for a menu that has no such item; its label now
names what the menu holds.

### D6. The bracket's colour

"Hideous! Hah. Color choice needs to be a bit better." `[C L2488 7487fffb]`. The shape stays: band, spine, foot and
pill. The fifth version filled it with the focus colour at full strength and set dark ink on it, which made it the
loudest thing on the page and broke the system's own rule: "One loud thing. A page has at most one, and it is the
Ask." (`../../system/SYSTEM.md`, principle 6).

The colour now comes from the system's surfaces. Three candidates are drawn, each for the same open pane on the desk
and the phone, in the group marked COMPARE. The first is the default in every scenario until he picks.

| | tokens | what it is in the system | scenario |
|---|---|---|---|
| **Raised** (default) | `surface-raised` for the bracket; `ink-1`, `ink-2` on it; the pill on `surface-side` | "Lifted: your block, the open row, a button, a chip, an option." The system's ground for an open row. | `compare-bracket-raised` |
| Tint | `role-focus-fill` over `surface-page` for the bracket; `role-focus-line` as a hairline around the pane; `ink-1`, `ink-2` | The system's tint: a role colour at a tenth, outlined at a third. Focus is "your hand is here". | `compare-bracket-tint` |
| Firm | `surface-pressed` for the bracket (the colour of `line-firm`); `ink-1`, `ink-2` | "A control's or an overlay's outline", drawn thick. | `compare-bracket-firm` |

Why raised is recommended: the subject with its pane open is an open row, and the system already says what an open
row looks like. It has no hue, so it cannot compete with the Ask's peach or with a state's colour, and what the
subject asks keeps its attention colour on the band. The link is then carried by the shape, by the pill on the pane's
ground, and by three surfaces in a fixed order: the page for the chat, raised for the bracket, the side for the pane.

A pane opened from an activity line uses the same colour for its lit line and its spine. `check.mjs` cannot judge a
colour. `overflow.mjs` checks only that the band and the bracket around the pane have the same computed ground, and
that the pane's ground is not the chat's.

### D7. The head: what is in it, why, and what is pressed

"The top toolbar design still kind of sucks. It's not clear what's there and why, why it needs to be there, or how
actionable it is." `[C L2514 a88f560b]`. Read as the conversation's head: everything above the chat.

**The inventory, before.** Three rows at the desk and under 1250 (the title row, the machine's band, the subject), and
the same three on the phone.

| element | what it shows | why it is in the head | pressing it | now |
|---|---|---|---|---|
| Project | the project's name, in the place colour | He chose it: "the project first, drawn as the inbox draws a project's name" (`../round7/head-and-rail.html`, A4). It says where this conversation is. | opens the project's page | kept; a link, as before |
| Title | the conversation's title | It is what the page is. | nothing | kept; information |
| Context | how full this conversation's context is | He chose its place: "The context stays in the title row before Find and More" (round 7, A4), after "Context and the machine meters are victims" (`../round6/DECISIONS.md:249`). It is about this conversation, so it is in this conversation's row. | nothing; its tip gives the numbers | kept; information |
| Find | a magnifier, no word | Used while reading this conversation. | opens the find bar | kept; now a raised button that says Find, with its key |
| Open in a new window | a bare icon | Not needed at hand: it is done once in a while. | opens the conversation in its own window | **moved into More** |
| More | three dots, no word. He had said "the triple dots … are unclear" (`../round6/DECISIONS.md:272`). | The things done once in a while. | opens the menu | kept; now a raised button that says More; its tip names what it holds |
| The machine | the host's name and its meters: cpu, ram, disk, net | His decisions: "Host meters stay in the phone's header" (`../round6/DECISIONS.md:184`), and the band itself, chosen as A4 in round 7. It is about the host the session runs on. | nothing; `m` and More hide it | kept; **now led by the word "machine"**, so the row says what it is |
| Host, on the phone's title | "on halyard" after the project | It named the host a second time, above the machine's row. | nothing | **removed** while the machine's row is drawn; kept only when that row is folded away |
| Back, More on the phone | bare icons | Back is the way out; More as above. | back; the menu | kept; now raised |
| Goal | the session's goal, when it has one | What the conversation is for (round 6, the goal heads the band). | nothing | kept; drawn only when there is a goal, in the subject's band |
| Subject | "Working on", a face, a name, where it stands, what it asks, and a chevron at the row's end | His choice: the bar's parts on the page `[C L2397 860e5c06]`. | the whole row opened the design, and nothing showed which part was the control | kept; **the control is now one pill** |

**What changed.**

- **One control left the title row.** Open in a new window is in More. The row's controls are Find and More.
- **Every control in the head is raised and says what it is.** Find and More are buttons with a word; Back and More on
  the phone are raised; a pane's Close and New window are buttons with a word (D15 has since removed New window and
  made Close into Fold back, at the card's left). No control in a conversation's title
  row is a bare icon, and `check.mjs` fails one that is.
- **The subject has one control, and it looks like one.** The pill, with the thing's face and name on the raised
  ground a button has, ends in a chevron: right when pressing will open the thing beside the chat, down when it is
  open and pressing will shut it. "Working on" before it and the state after it are information on the row's ground.
  The row is no longer a link, and `check.mjs` fails it if it becomes one. With several designs each is a pill, and
  "all N" is one more.
- **Every row begins by saying what it is.** The title row begins with the project. The machine's row begins with
  "machine". The subject begins with "working on".
- **The host is named once** on the phone.

**The rule, on every surface.** Information is text or a meter on the row's own ground and is never raised. A control
is raised (the ground a button has), rounded, and carries a word or a chevron for what it does. A link to a place is
in the place colour.

**The rows were not merged.** Each carries one idea: where you are and what you can do here; the machine; what the
conversation is working on. Two merges were possible and both go against something he chose: the machine into the
title row (round 7 moved it out, because usage and context ran into each other), and the machine below the subject
(round 7's A6, not chosen; and the bracket needs the subject to be the last row above the pane). Whether the
machine's row should be there at all when nothing is wrong is `QUESTIONS.md` 3b.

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

First version: 111 scenarios. Second: 92 (45 removed, 26 added). Third: 110 (19 added, 1 removed). This version: 101
(17 added, 26 removed).

Since D13. Added: `motion-open`, `motion-switch`, `motion-other`, `motion-close`, the four moves (D16): 113 scenarios.

Since the fourth version. Added: `compare-bracket-raised`, `compare-bracket-tint`, `compare-bracket-firm`, for the
colour of the bracket (D6): 104 scenarios.

From the third version to the fourth. Added: `subject-none`, `subject-design`, `subject-design-epics`, `subject-open`,
`subject-contract`, `subject-epic`, `subject-epic-alone`, `subject-many`, `subject-many-open`; `activity-one`,
`activity-several`, `activity-open`, `activity-ended`, `activity-failed`; `baseline-bar-agent`, `baseline-bar-design`,
`baseline-bar-open`. Removed: `rail-design`, `rail-design-epics` (now `subject-design`, `subject-design-epics`);
`bar-all`, `bar-design`, `bar-contract`, `bar-epic`, `bar-epic-one`, `bar-agents`, `bar-running`, `bar-many`; and the
three alternative groups, `hold-bar-agent`, `hold-bar-design`, `hold-bar-busy`, `hold-list-agent`, `hold-list-design`,
`hold-list-busy`, `hold-list-open`, `hold-shelf-agent`, `hold-shelf-design`, `hold-shelf-busy`, `hold-shelf-open`,
`hold-pane-agent`, `hold-pane-design`, `hold-pane-busy`, `hold-pane-list`, `hold-pane-open`. Every scenario with a
pane was redrawn: the pane hangs from the subject, and on the phone it is a sheet.

From the second version to the third. Added: `question-accept`, `question-typing`, `question-not-option`; `hold-bar-agent`,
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
| Round 6: a right rail of tiles in groups: contract, epics, agents, running. | No rail. The subject in the head for what is worked on; a line above the composer for what runs. |
| Round 6: a pane is a card beside the rail; the lit tile has a mark. | A pane opened from the subject hangs from the subject's row; its head begins with the subject's face and words. |
| Round 6: on touch a tile opens a page or a sheet. | On touch the subject opens a sheet over the chat, under the conversation's head. |
| Round 6: sub-agents and what was left running are tiles with a count. | Each is a line above the composer that says what it is doing. |
| Round 6: an epic's mark is a gauge of tasks. | The requirement rim he chose in orrery-legible-epics, wherever a design's epic is drawn. |
| Round 6: an epic hangs under its conversation. | An epic that came from a design hangs under the design, which hangs under the conversation. |
| Round 6: a ContractBlock in the transcript. | A DesignBlock: started, answered, recorded, split, steelman, proposed, accepted, set aside, delegated, refused. |
| Round 6: the Ask, one question with options, pick then confirm. | A QuestionThread: the Ask with its own thread, its own answer box and Accept, in the transcript and in the design. |
| Round 6: machine text is whatever a component's font says. | One guard rule names it, and check.mjs holds drawings to it. |
| Round 6: `contract-to-accept`, `convo-contract`. | `contract-proposed`, `subject-design`. |
| Round 6: one face. | Two. |
| Round 7: the head (A4) and the collapsed inbox (B2c). | Kept as drawn. |

## Not drawn here

A task's page and a worker's session are round 6's and unchanged. A design's epics link to them.

## D8. Every contract of a design is asked for; only rows can be additions

Owner, reviewing round 8 (2026-11-22): "I asked for all contracts as part of the design though -- not necessarily by name but because they are part of the design." Splitting a design into contracts is the Director's, so a contract is never "nobody asked for it" as a whole, and no contract waits on a keep-or-strike of itself. What can trace to nothing he said is a row inside a contract (a requirement, mechanism, check or release step), and that row is his to keep or strike, row by row, as on any contract. alert-history is therefore one of the four contracts like the others; its one added row is failed sends listed as well as sent ones, and striking it removes R2. The whole-contract scenario became `history-added-row`, and "held for you" is gone from the drawings: "held" keeps its one meaning, an epic waiting on the contracts it starts after. The Director's split message no longer gives a line count as the reason to split; it gives where each contract can start (D4, his call that splits follow dependency lines).

## D9. What a conversation works on is a link in its title, not a row

Owner, reviewing round 8 (2026-11-22): the alert on the "Working on" row was "unnecessary and confusing"; "the 'Working
on' thing has not been thought through very well from a UI/UX perspective. Also it's a dropdown? The UI idea of the
stuff around it is fine but the title bar is meaningless." He agreed to this replacement.

- The row is gone. What a conversation works on is named in its title row after its title, as the thing's face and its
  name: a plain link. No pill and no chevron, which read as a dropdown; no state words; no asks. Two names at the desk
  and one on the phone, then "+N", which opens the list of all of them.
- What a design asks of him is not in the head at all. It already reaches him twice: the Director asks in the chat,
  with a question thread to answer in, and the inbox row turns to waiting on him. A third copy in the head was noise.
- Where a design stands is read in its pane's head and in the inbox.
- The bracket begins at the name: while its pane is open the name is lit on the bracket's ground (surface-raised by
  default), and a band of that ground runs under the head, down the pane's left side and under it. The machine's band
  lies between the title and the bracket's band, which is the one weak spot; QUESTIONS.md 3b asks whether the machine
  row stays in every head.
- check.mjs fails a "Working on" row or its pill, and a work link that carries a chevron or an ask; overflow.mjs checks
  that the lit name and the band are on the bracket's ground. Supersedes the subject row of D1, D5 and D7.

## D10. At the desk the work is explored from the inbox, in the middle, with its conversation on the right

Owner, reviewing round 8 (2026-11-22): "Epics/agents/workers SHOULD be in the inbox tree view. But if you click one, how
does it 'circumvent' the conversation on the left and show you the details on the right? Or should conversations move
to the right with epics/workers/designs on the left? Maybe we try that." He asked for design-overview and what follows
it to be drawn "so that designs are expanded in the inbox in the left, and we can see their lineage somehow even when
collapsed, and you click on and explore them there". This is that try; the phone is unchanged.

- At the desk (1250 and wider): the inbox is docked on the left with the design expanded as a tree under the
  conversation that works it (design, then its contracts or epics, then their running steps), and the thing opened is
  current in it. What he opened is the page in the middle and takes the room; the conversation that owns it is on the
  right, at the inbox's width plus two steps, its title on a line of its own. The right-hand conversation names no
  work link, since the work is the page beside it. `design-overview`, `contract-proposed`, `design-epics-running`, and
  every scenario that opens a design, a contract or an epic.
- Collapsed, the inbox is its rail, and under each project a design keeps its lineage: the design's mark, then a mark
  for each contract or epic on a hairline, the open one lit, each opening what it stands for. `explore-rail`
- Under 1250 the inbox is the rail and what he opened lies over its conversation, as a pane lay over the chat in round
  6; Close returns to the conversation.
- The detail of something running still opens beside the chat: it is opened from the chat's own activity line.
- Supersedes, at the desk only, D5's bracket for a design, contract or epic: the tree's current row is the link. The
  phone keeps the sheet and its bracket. **D11 keeps this arrangement and replaces how it is drawn.**
- On the way, three components learned to wrap in a narrow column instead of pushing past it: a starts-after chip in a
  table cell, a folded question's line, and a question thread's head.

## D11. Opened, a thing is a card in the middle, held in one frame with its conversation, and the inbox's tab joins the frame

Owner, on D10's drawing (2026-11-23): "Nope, bad. This loses all the rounded corners and different backdrop
colors/textures. It is confusing how the center window related to either the inbox or the right-hand conversation
pane." `[C L3108 8f81aefe]`. And, when a pane beside the chat was offered again: "No … I want the look of what it did
before with the Star Trek style UI. But the conversation should be on the right-hand side and the middle area should be
linked to the inbox AND conversation using the guidance I said earlier." `[C L3115 13060eba]`.

So D10's arrangement stays and its drawing goes. The look is the one he liked in D5 and D6: rounded forms, a ground
for each surface, and a bracket that joins things without a word.

**The arrangement** (D10's, unchanged). At the desk the inbox is on the left, with the design expanded as a tree under
its conversation. What he opens takes the middle. The conversation that owns it is on its right.

**Three surfaces, each its own.**

| surface | ground | form |
|---|---|---|
| the inbox | `surface-side`, with each project a card on `surface-well` (round 6) | a flat column at the window's edge |
| what was opened | `surface-side` | a card, `radius-3` on all four corners, three parts of the room |
| its conversation | `surface-page`, as a conversation always is | a card, `radius-3` on all four corners, two parts of the room, never narrower than the inbox and a little |
| the bracket: frame and tab | `surface-raised` (D6) | `space-8` thick around and between the cards; the tab's outer corners `radius-3` |

The middle is two steps darker than the conversation, the difference he accepted for the pane in D5. It shares its
token with the inbox's column; what separates them is the bracket's spine down the whole of its left edge, its rounded
corners, and the projects' cards in the inbox, which are on a third ground. `QUESTIONS.md` 3 asks whether that is
enough.

**What carries the two links.** One shape, the bracket, on one ground:

- **The frame.** What was opened and its conversation are two cards inside one frame. A band of the bracket runs over
  both, between them and under them. That is the link between the middle and the conversation: they are in the same
  thing.
- **The tab.** In the inbox, the conversation whose work is open stands on the bracket's ground with its whole tree,
  and that block runs to the inbox's right edge, where it meets the frame's spine; a small curve above it and below it
  turns the tab into the spine. The inbox has no edge of its own there. That is the link between the middle and the
  inbox: the frame grows out of that row.
- **Each row wears its card's ground.** In the tab, the conversation's row is on `surface-page`, as the conversation's
  card is, and the row of the thing that is open is on `surface-side`, as the middle card is. Every other row of the
  tree is plain on the bracket. So the tab is the frame in small: two dark-and-light pieces in one bracket.
- **The head of the middle** begins with the mark its row has in the tree and the word for its kind: design, contract,
  epic, running.

No word says any of this. `subject-open`, `subject-contract`, `subject-epic`, `subject-epic-alone`,
`contract-proposed`, `design-overview`, `design-epics-running`, and every scenario that opens something.

**The conversation is still the conversation.** Its card has its whole head (project, title, context, Find, More, the
machine), the chat, what runs under it, and the composer. At the card's width it is laid out as the phone lays a
conversation out: no gutter of times, and the machine's band in one row. Its title names no work (D10): the card beside
it is the work. `check.mjs` fails a card without a composer.

**Under 1250** the inbox is its rail, and nothing else changes. The rail keeps the tab: under its project, the
conversation's mark, the design's, and a mark for each contract or epic, on the bracket's ground to the rail's edge,
where it meets the same spine; the conversation's mark is on `surface-page` and the open thing's on `surface-side`. The
two cards stay side by side: with the inbox at 64 there is more room for them at 1000 than at 1250 with it docked.
Nothing lies over anything. `explore-rail`

**Everything that opens, opens this way.** D10 kept the detail of a running thing beside the chat. It is in the middle
now, like the rest: he said "Epics/agents/workers SHOULD be in the inbox tree view" `[C L2892 6285e3a3]`, so a
conversation's running things are rows under it in the tree (a design's own steps under the design), the row of the
one that is open is on the middle card's ground, and its line above the composer is lit on the bracket's ground.
Nothing opens beside the chat at the desk any more, and `check.mjs` fails a drawing where something does.
`activity-open`

**The phone is unchanged**: a sheet over the chat, in the bracket that begins at the lit name in the title (D9).

**Two things the narrow middle needed.**

- A table in the middle lays itself out for the card's own width: under 760 of it, the phone's table, each row a short
  block. With the inbox docked the middle is under 760 on any window narrower than about 1640.
- The inbox is scrolled to the project that holds the tab when something opens, and its rows scroll without a
  scrollbar's track, which would otherwise lie between the tab and the frame. `BACKLOG.md` T1.

**Kept.** D6's colour and its COMPARE group, now drawn in the frame; D7's controls and labels; D9's plain link in the
title, with no "Working on" row, no pill and no alert in a head; the type; code in mono.

**Superseded.** What D10 drew: flat pages on one ground with a hairline between them, the tree's current row as the
only link, the record lying over its conversation under 1250, and a running thing's detail beside the chat. And D5's
bracket at the desk, which held a pane beside the chat.

**How it is checked without a picture.** `check.mjs`: every desk drawing with something opened has the frame, exactly
one tab in the inbox and one on its rail, a head that begins with a mark and a kind, and a conversation card with a
composer and no work link. `overflow.mjs`, from computed styles at 1440, 1100 and 1000: the two cards are rounded and
on different grounds; the frame is on a third, which is not the inbox's; the tab is on the frame's ground and its
right edge touches the frame's left; in the tab the conversation's row is on the conversation card's ground and the
open thing's row on the middle card's; the conversation's card is at least 380 wide and the middle is wider.

## D11a to D11c. Three mockups of the join, to pick from

Owner, on D11's drawing (2026-11-23): "The middle needs to be more connected to the inbox, and to the conversation
itself somehow. The conversation also looks totally isolated to the inbox. Maybe we do a vertical split? Or I dunno, a
better-indicated horizontal split might work? Maybe we do a couple mockups here of that page to see what fits."
`[C L3141 3afdfb8b]`.

The default drawings are unchanged. A group marked COMPARE draws the one page `design-overview` at the desk four ways,
with the same inbox, design and conversation: D11 as it stands (`compare-join-side`) and three mockups. Each mockup
keeps a ground for each surface, the rounded forms, D9's title and D6's colour for the bracket. `QUESTIONS.md` 3 asks
which.

### D11a. Stacked: what was opened above, its conversation below

`compare-join-stacked`. A split with a horizontal divider: two cards, each the frame's whole width, one above the
other, in the frame the tab runs into. It fixes the conversation's isolation by position: both cards lie against the
frame's left edge, so neither is behind the other from the inbox's side, and the conversation has its full desk layout.
The conversation is below, not above, so that its composer stays at the foot of the window and what is read gets the
taller part. It costs height: at 900 high the chat shows about 170 of text above the composer, and a contract is read
in a little more than half the window. The joint itself is no stronger than D11's: a frame and grounds. Under 1250 the
inbox is its rail and both cards get wider, not taller.

### D11b. Side by side, fused, with a neck

`compare-join-fused`. D11's order, with two joints made of ground instead of line. The opened thing and its
conversation are one rounded card in two halves, the left on `surface-side` and the right on `surface-page`, with no
band between them. And the row of what is open runs across the frame's spine into the card on the card's own ground: a
neck, so row and card are one piece of one surface. It fixes the middle's tie to the inbox and to the conversation. The
conversation's tie to the inbox stays indirect: it is the other half of the card the neck leads to. It costs the least
change from D11. Under 1250 the open thing's mark on the rail is the neck, drawn out into a lozenge that runs off the
rail into the card.

### D11c. The conversation holds what it opened (my proposal)

`compare-join-held`. Not one of the two he named. The conversation is the ground everything is on: its head runs
across the top, its chat down the right, and its ground runs round the opened thing, which is a rounded card on
`surface-side` set into it. The conversation is still on the right, and it now reaches the inbox along the whole left
edge. Two necks: the conversation's row runs out of the tab into the conversation's ground, and the row of what is
open runs across that ground into its card. So each row is the same surface as the thing it stands for, and the
tree's order, a conversation and then what it works on, is the order on the page. The bracket's colour is the tab
alone. It fixes all three ties he named. It costs the opened thing its standing as a page of its own (it reads as part
of its conversation), the head's height off the top of the opened thing, and the machine's band, which sits at the top
of the chat's column. Under 1250 the conversation's mark and the open thing's mark on the rail are the two necks.

**The neck needs one thing of the layout.** A row cannot be drawn outside the inbox, which scrolls. In D11b and D11c
the frame's spine is therefore the last `space-8` of the inbox itself, and the card begins at the inbox's edge.

**Checked without a picture.** `overflow.mjs` reads, for each mockup at 1440, 1100 and 1000: that the opened thing and
the conversation are on different grounds and each row in the tab is on the ground of what it stands for; stacked,
that the cards share a left edge and one is above the other; fused, that the halves touch; with a neck, that the row's
right edge is the card's left edge, within the card's height; held, that the conversation's row reaches the
conversation's ground and the opened thing sits under the head and beside the chat.

## D12. Held chosen: the conversation holds what it opened

Owner, on the four drawings of D11a to D11c (2026-11-23): "Held is good. It needs a couple items of polish."
`[C L3191 586facda]`. So `compare-join-held` is how every desk scenario that opens a design, a contract, an epic or a
running thing is drawn, and `explore-rail` with them. The COMPARE group stays for the record: `compare-join-side` is
now D11 as it was, and `compare-join-held` says it is the default.

- The conversation is the ground everything is on, `surface-page`. Its head runs across the top; its chat runs down
  the right, under the machine's band in one row; its ground runs round what was opened.
- What was opened is a rounded card (`radius-3`) on `surface-side`, set into the conversation under the head and
  beside the chat, three parts of the room to the chat's two.
- In the inbox the conversation's block is the tab, on the bracket's ground (`surface-raised`, D6). Two of its rows are
  necks: the conversation's row, on `surface-page`, runs out of the tab into the conversation's ground; the row of
  what is open, on `surface-side` (since D14, in the open colour), runs across that ground into its card. A small curve above and below each neck
  opens it into its surface.
- Under 1250 the inbox is its rail and the two necks are marks drawn out to the rail's edge. Nothing else changes.
- The phone is unchanged (D9's sheet).

Supersedes D11's frame around two cards, which is kept only in the COMPARE group. What D11 added besides the frame
stands: running things open the same way and are rows in the tree, the opened thing's head begins with its row's mark
and kind, its tables lay out for its own width, the inbox scrolls to the tab. `overflow.mjs` holds every opened page
to it from computed styles: the two grounds differ, each neck's row ends where its surface begins and is on that
surface's ground, and the card sits under the head and beside the chat.

## D13. The inbox's tree nests; no line joins a child to its parent

Owner, polish item 1 (2026-11-23): "The lines on the left on the inbox are more confusing than helpful. We need to
more clearly delineate what is owned where and what is a child of what." `[C L3191 586facda]`.

**What was there.** Three vertical hairlines, each `line-firm`, each with its own indent: one down a project's card
for its conversations, one under a conversation for what it steers, one under a design for its contracts. A line says
"these are siblings" and not whose; with three of them side by side, and rows of three kinds along each, the eye had
to count lines to find a row's level and trace one upward to find its parent. On the rail a design's contracts sat on
a fourth hairline.

**What replaces them.** Ownership is containment. A thing that owns others is a rounded block; its own row heads the
block, and what it owns is inside, a step in. The grounds alternate as the blocks nest, so every block's edge shows on
all four sides and a row's parent is the head of the block it is in.

| level | how it reads | ground |
|---|---|---|
| project | a card: its name in the place colour, then its conversations (as round 6) | `surface-well` on the inbox's `surface-side` |
| conversation | a row of its project. With anything of its own, a block (`radius-3`) headed by that row | `surface-side` |
| design | a block (`radius-2`) inside its conversation's, a step in, headed by the design's row | `surface-well` |
| contract, epic | a row inside its design's block, a step in from the design's row (since D17, in a well inside the block). An epic with no design is a row of its conversation's block | the block's (since D17, the well's: `surface-side`) |
| running thing | a small row under what it runs for: a conversation's sub-agent under the conversation's row, a design's step under the design's, an epic's worker under the epic, a step further in | the block's |

- **A long tree.** A block's edge runs its whole height on both sides, so a row far from its head is still visibly
  inside. Each row also says its kind in words ("design ·", "contract ·") and leads with its kind's mark.
- **One conversation, several designs.** Each design is its own block inside the conversation's, so their contracts
  cannot be read as one list. `subject-many-open`, the catalogue's `InboxTree`.
- **How a neck leaves the tree** (D12). The row of what is open runs right, out of its design's block, out of the tab,
  across the conversation's strip and into its card, on the card's ground the whole way. The conversation's row does
  the same from the head of the tab.
- **The rail.** The same nesting in small: a project with a conversation that works a design is a block; the
  conversation is a pill in it holding its mark; a design is a pill inside that, holding its mark and one for each
  contract or epic. The hairline is gone. `explore-rail`
- **The phone** draws the same tree with the same blocks.
- **One more line went with them.** On a design's page an accepted contract's epic hung under the contract's row from
  the same hairline. It is a block there too.

`check.mjs` fails an inbox whose tree hangs children from a line.

## D14. The open row, its neck and its card's spine are one colour of their own

Owner on `a07ccdde6`, answering `QUESTIONS.md` 3.1: "Yes, a little too quiet. It should be a more obvious color."
`[C L3217 f1e79e48]`.

**What was there.** The row of what is open was on `surface-side`, its card's ground, inside a design's block on
`surface-well`, inside a tab on `surface-raised`: three dark blue-greys a step apart. Only the neck's shape said which
row was open.

**What it is now.** One colour, `--open`: the focus role at 35 in 100, laid on `surface-side` and made opaque
(`color-mix(in srgb, var(--o-role-focus) 35%, var(--o-surface-side))`, a dusty violet near `#524568`). It is in three
places and nowhere else:

- the row of what is open in the inbox's tree, with its words at `ink-1`;
- that row's neck, with the small curve above and below it;
- a spine `space-8` wide down the left edge of the opened card, which the neck runs into, so row, neck and card read
  as one thing.

On the rail the open thing's mark and its lozenge take it. Under the pointer it is the same mix at 45
(`--open-hover`). `subject-open`, `subject-contract`, `subject-epic`, `activity-open`, `explore-rail`, the
catalogue's `InboxTab` and `RailTab`.

**Why this one.**

- The tree already spends four surfaces on nesting (D13), so a fifth grey would be one more step among steps. A hue
  none of them has is read at a glance.
- Focus is the system's role for where you are: round 6 ringed the current row in it.
- 35 in 100 is the strength the system already gives a role's line (`role-focus-line`). It is opaque because the row
  crosses three grounds (its design's block, the tab, the conversation's strip) and has to be the same colour on each.
- "Hideous!" was the whole bracket at full focus (D6). This is one row, one neck and one edge at about a third of
  that. The page still has one loud thing, the Ask: nothing here is at full strength.

**What it changes in D12.** There each row was the surface of the thing it stands for. The conversation's row still
is. The open thing's row is now the colour of its card's spine; the card's ground is unchanged.

**Not changed.** The conversation's row and neck (the page's ground), the bracket (D6), and the phone's sheet. The
three other joins in the COMPARE group are kept as he judged them, without the colour and the spine.

`--open` and `--open-hover` are round 8's own, in `css/design.css`: the system has no opaque tint of a role
(`BACKLOG.md` T5). `overflow.mjs` fails an opened page whose open row is not the colour of its card's spine, or is the
colour of the tab, the conversation's row, the card or the inbox.

## D15. Nothing in a card's head opens a window, and Close is Fold back, at the left

Owner, while D14 was being drawn: "Oh also, 'new window' makes no sense at all. And 'close' is probably on the wrong side and should
indicate this should collapse back from whence it came." `[C L3233 d9b8cacc]`.

**New window is gone** from the head of what was opened, in every scenario and in the catalogue. Nothing in the
contract stage needs a card in a window of its own. A conversation still opens in a new window from its More (D7),
and that is the only such control drawn.

**Close is Fold back.** It is the first thing in the card's head, at the card's left edge: a handle on the spine, in
the spine's colour (D14), with an arrow pointing left into a bar, the words "Fold back" and the key `]`.

- *Why the left.* The card came from its row in the inbox's tree, on its left, by the neck. The control that sends
  it back is where the neck comes in. The row, the neck, the spine and the handle are one colour, so the handle is
  visibly the end of the thing that ties the card to its row.
- *Why "Fold back".* The inbox's tree already folds: a project folds and unfolds, and "3 ended" is a fold line. So
  folding is how a thing goes back into a row there. "Close" says the thing goes away, and it does not: it is still
  in the tree. "Back" already means up a level.
- *Its motion* is the closing move of D16: the card folds along the neck into its row and the conversation moves
  back. `motion-close`
- *The bare Back arrow is gone too.* A contract's or an epic's head had a left arrow beside its kind that went up to
  the design. Beside Fold back's arrow it would be a second, different way back. Going up a level is the design's
  name in the crumbs, a link as before.

**Not changed.** The phone's sheet keeps its X at the right of its head: he spoke of the card (`QUESTIONS.md` 3). The
baseline's old panel keeps Close at its right, since it came from the right.

`check.mjs` fails a drawing that holds "New window", a card whose head does not begin with Fold back, and a card's
head with a Close, a second Fold back or the `]` key among its commands on the right, or with a bare Back arrow.
`overflow.mjs` reads from the page that Fold back starts at the card's spine, is in the spine's colour and is in the
card's left half. The catalogue has `OpenedHead` for five kinds and `FoldBack` in four states.

## D16. Motion: things move from where they were

Owner on `a07ccdde6`: "Also we need some quickie animations that make it clear where things are moving around in
this: the conversation moving over and an epic view or something popping up on the left. Also a view for both the
conversation and the epic or design or whatever popping up when I switch to a new pane." `[C L3217 f1e79e48]`.

**One rule for every part.**

| what happens to it | how it moves | token |
|---|---|---|
| it stays and changes place (the conversation's chat) | it moves from its old place to its new one | `--o-move-layout` |
| it is opened (a card) | it rises out of the mouth of its neck: scaled about the point on its left edge at its row's height, from most of its width and half its height, transparent, and starting the drill's distance toward the row | `--o-move-drill`, `--o-distance-drill` |
| it is folded back or replaced (a card) | the reverse, into its own row | `--o-move-leave` |
| it is replaced where it stands (another conversation's title and chat, a tab's ground) | it fades, and does not move | `--o-move-state` in, `--o-move-leave` out |
| a neck | it grows out of its row to the inbox's edge, and draws back into it | `--o-move-state`, `--o-move-leave` |
| it stays (the conversation's head, the inbox) | nothing | |

So a thing that moves is the same thing in a new place, a thing that rises came from the row it rises from, and a
thing that fades was replaced. Parts of one move start together; the longest is the drill, 320 ms.

**Four moves, each a scenario** in the MOTION group. `flows.md` 10a has each part by part, for the clients.

| scenario | from | to | what he sees |
|---|---|---|---|
| `motion-open` | a conversation alone | its design opened | the chat moves over to the right; the card rises out of the design's row; both necks grow; the block becomes the tab |
| `motion-switch` | the design opened | its epic opened, same conversation | everything stays but the card: the design's folds into its row while the epic's rises out of the epic's row |
| `motion-other` | tidepool's design opened | an epic of another conversation, in another project | the layout stays and everything in it is replaced: the cards fold and rise from their own rows, the tab changes blocks, the title and chat fade in where the old ones were |
| `motion-close` | the design opened | the conversation alone | the reverse of opening: the card folds along its neck into its row, the necks draw back, the chat moves back to the middle |

On the phone `motion-open` and `motion-close` are drawn too: the sheet unfolds down from the band under the head,
where its name is lit, and folds back up into it. The chat does not move.

**How a move is shown.** The scenario's page is the state before, standing still and correct. The wireframe's bar
has Play (also the `p` key), which runs the move and ends in the state after, and two links, before and after, that
show each state standing still (the address ending in `&end` is the state after). Play, the links and the MOTION
badge are the wireframe's chrome, like the bar they are in. While a move plays the state before lies over the state
after with only what leaves still drawn; the script tells the sheet two lengths it reads from the page, the height
of each card's row and how far the chat was from where it now is, and waits for the moves to end.

**Reduced motion.** Every rule that moves something is inside `prefers-reduced-motion: no-preference`. With reduced
motion Play is a plain swap to the state after.

**Durations are tokens**, as `lint-css.mjs` requires. Two numbers are not: the card's starting scale, 0.86 wide by
0.5 tall. The system has a drill that moves 16 and nothing for a thing that unfolds from a point (`BACKLOG.md` T7).

**Held to.** `check.mjs` draws each move's state after and holds it to everything a drawing is held to, fails a move
outside the group or a group member without one, a move the sheet has no rules for, an opening that does not go from
nothing opened to something opened (and so on for the others), and any rule that moves something outside the
reduced-motion condition. `overflow.mjs` measures each move in both states at every width; runs Play with reduced
motion and fails if anything moves or if what is left is not exactly the state after; and runs Play with motion,
reads which parts are moving from the page's own list of animations, fails if a part the move names is not moving or
one it does not name is, tells each animation to finish, and again requires exactly the state after. It waits on no
clock.

**Not drawn.** Opening a thing of another conversation while a conversation is alone (it is `motion-other` with no
card to fold). The docked inbox giving way to its rail under 1250 as something opens: the moves are drawn from the
rail there. Going from a design to its epic inside the phone's sheet.

## D17. A design reads as the parent of what is in its block

Owner on `01e0f0dfb`: "Ah, now this is good. The top row design should look more like a parent to the epics."
`[C L3298 b88944e2]`.

Read as: the design's own row, at the top of its block in the inbox's tree. He has since confirmed it: "'Tide
alerts' in the inbox row." `[C L3335 c2dbad73]`. D18 changes how the head and the well are joined.

**What was there.** The design's row and the rows of its contracts and epics were the same shape: the same height,
the same bold name, the same ground, the children 12 further in. The block said they belonged together and nothing
said which one the others belonged to.

**What it is now.** One shape, a head and a well:

- **The head.** The design's row is a band across the top of its block, the block's full width, on the block's own
  ground (`surface-well`). Its name is bold and its mark is at full ink.
- **The well.** What the design owns is in a rounded well inside the block, on the other ground (`surface-side`). The
  block's ground runs round the well the way the bracket runs round a sheet (D9): the head's band above, an arm
  `space-12` wide down the left, a foot under. So the children are still a step in from the head's edge, and now
  visibly inside the head's own ground.
- **The children are quieter.** In the well a row is closer set (`space-4` above and below, where the head has
  `space-8`) and its name is in regular weight. The design's is the only bold name in its block.

**Since D18** the design's head is a tab on the well's ground, not a band on the block's, and the arm is gone: the
well is as wide as the block's inside. The bold name and the closer rows stand.

**Where it is used.** Wherever a parent heads its children, so the idiom is one:

| place | the head | the well |
|---|---|---|
| the inbox's tree, at the desk and on the phone, and the tab when something is opened | the design's row | its running steps, then each contract or epic, an epic's workers under the epic |
| the inbox's rail | the design's mark, at the top of the design's pill, at full ink | a smaller pill inside it with a mark for each contract or epic |
| the list of a conversation's designs (`subject-many-open`) | the word "design" and the design's row | its epics. The hairline they hung from here, which D13 missed, is gone |
| a design's card on its project's page (`project-design`) | the card's top: the design's mark, name and state | one line for each contract or epic |
| the design's own page, "Contracts and their epics" (`design-epics-running`) | an accepted contract's row, its name now bold at body size | that contract's epic, with its workers |

**The open colour (D14) still works.** When the design is what is open, its head is the row in the open colour and
runs out of the block as the neck; when a contract or an epic is, that row runs out of the well, out of the block and
out of the tab, eight further than before (`subject-open`, `subject-epic`). `motion-switch` moves between the two.

**Not changed.** A conversation's own row and block (D13), the project's card, and an epic steered without a design,
which is a row of its conversation's block.

`check.mjs` fails a design's block that does not begin with the design's row, or that has a row beside the design's
own outside a well, and the same on the rail. `overflow.mjs` reads every well on every page: it is on another ground
than its block, the block's ground is on both sides of it and under it, its parent is above it at the block's edge,
the parent's name is bolder than the children's, and every child that is not the open row is inside it. The
catalogue's `DesignRow`, `InboxTree`, `RailTab`, `DesignsOverview` and `DesignCard` show it.

## D18. What a design owns is the design's own contents: a tab and its page

Owner on `542ff6f40`: "The design needs to look more like a header for the epics underneath it. Though this is
painfully close." `[C L3324 f3e7f759]`. And: "'Tide alerts' in the inbox row. The well is good but I want the epics to
look more like they belong to the design somehow." `[C L3335 c2dbad73]`.

**What was wrong with D17.** The design's name stood on the block's ground and its epics stood in a well on another
ground, so the name and the epics were on two surfaces: a label above a box. And the well began only 8 to the right
of the design's mark, so the epics' marks nearly lined up under the design's: a column of things of one rank.

**What it is now.** The well stays. Three things tie it to the design:

- **One surface.** The design's mark and name are a tab on the well's own ground (`surface-side`), and the well is
  the page under the tab. Nothing is between them: no gap, no edge, no change of ground, and the tab's foot opens
  into the page by a small curve. So the design's name stands on the same surface as what it owns, the way a
  folder's tab is part of the folder. The block's ground (`surface-well`) still runs round the whole.
- **The design's own line comes first.** Its state ("design · 1 released · 2 building"), and what it asks, are the
  first lines of the page, under the name. The count of what it has is beside the tab, on the block's ground.
- **Every child begins under the design's name.** A contract's or an epic's mark stands under the first letter of
  the name, 32 in from the design's mark, as a list stands under its heading. A worker on an epic is a step
  further in.

What D17 gave stays: the design's name is the only bold one in its block, and the children's rows are closer set.
Nothing is added to a child's row: no mark of the design, no tint. A second sign on every row would be noise, and
the surface already says whose they are.

**Where.**

| place | the tab | the page |
|---|---|---|
| the inbox's tree, at the desk and on the phone, and the tab in held (`inbox-design`, `inbox-design-epics`, `subject-epic`) | the design's mark and name | its state, what it asks, its running steps, then each contract or epic |
| the inbox's rail (`explore-rail`) | the design's mark, with a rounded top, on the ground of the pill under it and touching it | a mark for each contract or epic. There is no name to stand under, so the one shape is the whole of it |
| the list of a conversation's designs (`subject-many-open`) | the design's face and name; the word "design" beside it | its state, what it asks, then its epics |
| a design's card on its project's page (`project-design`) | the design's mark and name; its state pill beside it | what it is doing, then a line for each contract or epic |

An accepted contract and its epic on the design's page keep D17's head and well: the head there is a row of a table
with five columns, and a tab would break the columns.

**The open colour (D14).** When the design itself is open, its whole head is the open row: one band in the open
colour over its page, running out as the neck, and the tab is not drawn apart from it (`subject-open`). When a child
is open, the child's row runs out of the page, the block and the conversation's tab as before (`subject-epic`).

**A long name.** The tab is as wide as the name, up to three fifths of the row, and the name is cut with an ellipsis
past that, so the count beside the tab always has room.

`check.mjs` fails a design's row, a design in the list of designs, or a design's card that does not begin with its
tab. `overflow.mjs` reads, wherever a design heads a well: the tab is on the page's ground; every part from the tab
down to the well is on that ground and touches the next; the tab begins at the page's left edge and is narrower than
the page; and each child's leading edge is under the design's name, to the pixel. D17's checks still run.

## D19. Accepted as the design

Owner, 2026-11-22, on 336acb798 (D18): "Ah, now THIS Is great. Okay, let's proceed with this as the design. Exactly
this, don't forget this or let it escape!" Round 8 as of that commit, tagged `round8-accepted`, is the design the
contract stage's clients are built to, on the web and on Android. Its drawings are the reference: a client change that
departs from them needs his word, recorded here as a new decision. What QUESTIONS.md still holds open stays open until
he answers it.


## D20. A card rises bolder

Owner, on the app built to D16 (2026-11-24): "Except animations aren't so great! When I click on an epic, the
animation expand it is a bit weak unfortunately." Shown D16 beside two stronger candidates ("Compare: how strongly a
card rises"), he chose bolder: "This looks good. We can build on this." It answers `QUESTIONS.md`'s "how far the card
travels as it rises", and it changes D16's numbers and one of its rules. The rest of D16 stands.

**Why D16 read as weak.** The card started at 0.86 of its width and half its height, 16 from its place, so it barely
changed size; its curve, the system's out ease over 320ms, had done half the move at 64ms and four fifths at 128ms,
and the card faded in over the same time, so what he saw was a fade of about a tenth of a second; and every part
started together, so nothing showed the card coming out of its neck.

**What changes.**

| part | D16 | D20 |
|---|---|---|
| the card's start | 0.86 wide, 0.5 tall, `--o-distance-drill` (16) toward its row | 0.5 wide, 0.2 tall, `--o-distance-rise` (48) toward its row |
| the card's rise | `--o-move-drill`: 320ms, out ease | `--o-move-rise`: 450ms, `cubic-bezier(0.3, 0, 0.1, 1)`, half the move at about 130ms |
| when it starts | with the neck | `--o-delay-rise` (120ms) after the neck begins to grow |
| its opacity | fades over the whole rise | solid 30% of the way in, so he sees it grow, not fade |
| the chat, opening | `--o-move-layout`, ahead of the card | `--o-move-rise`, with the card |
| folding back | the card over `--o-move-leave` (200ms), the neck with it | the card over `--o-move-fold` (280ms, in ease), solid until 70% of the way; the neck draws back `--o-delay-rise` later; the chat moves back over `--o-move-layout` after the same delay |
| the phone's sheet | unfolds from 0.5 of its height, 16 down | unfolds from 0.15 of its height, 48 down, over `--o-move-rise` after `--o-delay-rise`; folds up the same way |

So the rule "parts of one move start together" becomes: the neck starts, and the card rises out of it a beat later.
Every other part of D16 stands: what moves, what fades, what stays, the reduced-motion swap, and `--o-distance-drill`
and `--o-move-drill` for everything else that uses them.

**Where it is drawn.** The MOTION group's four moves are drawn at D20. "Compare: how strongly a card rises" keeps D16,
bolder and boldest side by side, as the record of the choice. `css/move.css` holds D20's tokens until the system's
tokens.json takes them; it then goes, and the boldest candidate's rules with it.

**Held to.** `check.mjs` fails a move that names a strength `css/design.css` has no rules for. `overflow.mjs` plays every
move, at every strength, as before.

## D21. A conversation's row has two lines of summary

2026-11-26. The inbox contract `orrery-0668c87/inbox-steady-rows` (design `orrery-0668c87/inbox-steady`) gives each
conversation a stored summary of what it is about and where it stands, drawn as its row's second line. Asked whether
that summary fits one line or wraps to two (its D6), he chose two: "Good except I think we need two row summaries. One
row is too small."

So a conversation row's second line wraps to at most two lines, on the desk and the phone, when it shows the summary.
A row that waits on him, failed or runs a tool keeps the one line it draws today. This changes the height of a
conversation row from round 8's; nothing else in the row changes. The same contract keeps rows in place (newest
started first, projects by name), writes a title once and lets him rename it.

## D22. The open row runs into its card as one band, the card unfolds along a line, and the inbox's rows say less

Owner, on the built web client (2026-11-26): "The connection is still wrong. It should look seamless and animate
seamlessly … the animation kind of sucks. It should probably push over, a line should come out of the epic to the top,
and then it should fold down from there. Fast though I think." And: "The epics will need two lines of summaries, one line
is just not enough to see what it's doing or why." And: "It's unclear you can or should click on the design itself at the
top (the thing that says '7 contracts' next to it). The number is unhelpful as you can see the contracts there anyway.
Building: 4 of 6 released is also unhelpful since it's obvious."

- **The seam is D11c's, exactly.** While a thing is held the inbox has no edge of its own: its last `space-8` is the
  conversation's ground. The tab ends at that strip. The open row and the conversation's row are each one band of their
  row's height from the row to the inbox's edge, with square right corners and no focus ring, and a small curve above
  and below where the band opens into the strip. The card begins at the inbox's edge, so the band runs into its spine.
- **The move replaces D16's rise and D20's bolder rise.** Opening: the chat pushes over while the neck grows out of its
  row (`move-press`); then a line runs from the row up the card's spine to its top, and the card folds down from the top,
  its whole width at once (`move-state`, after `delay-rise`), about a third of a second in all. Folding back is the same
  move backwards: the card folds up into its top, the line runs down the spine into its row, the neck draws back. The
  phone's sheet is unchanged.
- **An epic's row has two lines of summary**, as a conversation's has since D21: what blocks it, else what it is doing,
  wraps to two lines before it is cut.
- **A design's head says less and opens.** No count of contracts beside the tab, and no state line on its page while it
  owns contracts or epics (their rows say where it stands; a design that owns nothing still says its state). The tab
  ends in a chevron, as a door does, and may take the row's width.
- **Then (same day):** "The design header still does not have enough detail to make it clear it is clickable. It should
  have a summary row underneath indicating what the design is building and it should be more obvious it is clickable."
  The tab now holds the design's short name (its id past the last slash) in the link colour, with the chevron; the first
  line of its page is the summary, the design's title (what it is building), on up to two lines, across the well's
  width. Tab and summary are one head: a press on either opens the design, and the pointer over either lifts both onto
  the page's ground and underlines the name. Held, the whole head is the open band and runs into the card as one neck.
- **Then (the build, 2026-11-29).** Three things the build draws past the wireframe, which the owner kept: a notice's quiet
  action is **Dismiss**, as round 8 draws it, not "Mark read" ("Yes, and dismiss."); the design page's "Decided for you"
  lists every kind of decision handed to the Director, so an approach it chose and a steelman closure it skipped are rows
  there too, each with its why; and a reproduction's report shows its root cause as a field of its own.
