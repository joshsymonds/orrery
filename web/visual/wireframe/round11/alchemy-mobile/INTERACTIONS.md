# The phone: every screen, control, gesture and state

This is the phone's part of the interaction inventory. It lists what is drawn in `index.html` and nothing else.
A dagger (†) marks what is invented for the drawing. Screenshots are in `/tmp/round11/alchemy-mobile/`; each still
exists at 412 wide (`name.png`) and 360 wide (`name-360.png`).

## 1. Screens and routes

A route is `<base>[/<over>]`. The base is the screen; the over is what the one sheet holds.

| Base | What it is | Still |
|---|---|---|
| `home` | The everyday field with the list half open | `home.png` |
| `field` | The same field with the list folded to its strip | `field.png` |
| `needs` | The rare day: a part is built and proven, and its release needs a machine switched by hand† | `needs.png` |
| `many` | The contract stage as it stood on Nov 23: five parts in flight, one of them stalled | `many.png` |
| `accept` | Round 9 as it was proposed on Nov 26: four parts, ready to begin | `accept.png` |
| `scale` | Thirty conversations, a hundred designs | `scale.png` |
| `mid`, `done` | Round 9 part built, and all of it landed† | `b-field.png` |
| `hmid` | Hosts push their state, on Dec 1 before engine work began | |
| `measure` | Hookshot's contract, which is a number to measure† | `b-measure.png` |
| `scenario`, `sealed` | An invented security contract as proposed, and part built† | `b-login-paths.png`, `b-sealed.png` |
| `conv:<id>[:<piece>]` | A conversation, full screen. With a piece, that piece is on the about line over the composer; only "Ask about this" leads to that route | `conv.png`, `conv-about.png` |
| `notify[:open]` | Android's notification shade, on the rare day | `notify.png`, `notify-open.png` |
| `widget[:needs\|:accept]` | Android's home screen with the widget | `widget.png`, `widget-needs.png`, `widget-accept.png` |
| `tile[:needs\|:accept]` | Android's quick settings with the tile | `tile.png`, `tile-needs.png`, `tile-accept.png` |

| Over | What the sheet holds | Height | Still |
|---|---|---|---|
| (none) | The list, half open | 45% from the top | `home.png` |
| `list` | The list, whole screen | full | `list.png` |
| `low` | The strip (any scene but the everyday field, whose folded route is `field`) | 52 dp | `needs-low.png`, `many-low.png`, `accept-low.png` |
| `at:<id>` | The strip, with the field framed on a piece | 52 dp | `at.png` |
| `card:<id>` | A design's or a part's card: its contract, as blueprints. A proposed design's card is the proposal | full | `card.png`, `card-design.png`, `proposal.png` |
| `ask:<part>` | An Ask, or what happened once answered | fits | `ask.png`, `f-answer-done.png` |
| `begun:<design>` | What happened once a proposal was begun | fits | `f-begin-done.png` |
| `since:<n>` | One step of the replay of what changed | fits | `since.png` |
| `cluster:<piece>[:name\|:add]` | A cluster; renaming it; adding a piece | half or more | `cluster.png`, `cluster-name.png`, `cluster-add.png` |
| `reorg` | Haiku's suggested clusters | fits, at least 42% | `reorg.png` |
| `menu:<id>` | A seal's or a design's menu | fits | `menu.png` |
| `tie:<design>[:<conv>]` | Choosing a conversation; then the confirmation | fits, at least half | `tie.png`, `tie-confirm.png` |
| `move:<id>` | Choosing a place (no sheet; a bar at the foot) | bar | `move.png` |
| `here` | Making something at a place: two offers | fits | `here.png` |
| `new` | A new conversation | fits | `new.png`, `f-new-drafted.png` |
| `design` | A design, asked of the nearest conversation | fits | `design.png`, `f-design-drafted.png` |
| `help:<the over he asked from>` | Help for the screen he is on | fits | `help.png`, `help-card.png`, `help-conv.png` |
| `find[:<words>]` | Find | full | `find.png`, `find-ma.png` |
| `projects` | The projects: a card each | fits | `projects.png` |
| `lineage` | (in a conversation) its lineage sheet | fits, at least 30% | `lineage.png` |
| `more` | (in a conversation) More | fits | `conv-more.png` |
| `peek:<id>` | (in a conversation) A look at a piece that conversation does not steer | fits | `conv-peek.png` |
| `head` | (in a conversation) its whole head, pulled down from its row over what was said | what it holds, at most 70% | `conv-head.png` |

In a conversation, `card`, `ask`, `begun`, `help`, `lineage` and `more` rise in a second sheet over the conversation
(`conv-card.png`); `head` comes down from the top. A piece on the about line stays in the route while any of them is open.

## 2. Gestures

| Gesture | Where | What happens |
|---|---|---|
| One finger moves | The field, starting on stone or on a piece | The field pans. Nothing in the field is dragged. |
| Two fingers | The field | Zoom about the point between them, to 2.4× at most. |
| Tap | A seal | Its conversation opens, full screen. |
| Tap | A plate or a part | Its card opens. |
| Tap | A cluster's name | The cluster's sheet opens and the field frames the cluster. |
| Tap | Orrery's mark at the centre | The replay of what changed, step 1. |
| Tap | Two pieces within a finger of each other | Nothing opens. The field comes closer about the finger until the tap means one piece. |
| Tap | Open stone | With a sheet open: it closes. With none: nothing. A tap never makes anything. |
| Tap | Open stone, while choosing a place | That place is offered, or the nearest clear one. |
| Hold (480 ms) | A seal or a plate | Its menu: tie, untie, move. |
| Hold | A part | Its card (a part keeps its place and its conversation, so it has no menu). |
| Hold | A cluster's name | The cluster's sheet. |
| Hold | Empty field | Two offers for that place: a design asked of the nearest conversation, or a new conversation (section 9). |
| Drag | A sheet's handle | The list settles at the nearest of three heights. Any other sheet dragged down 90 dp closes. |
| Swipe sideways | A step of the replay | The next or previous step. |
| Swipe sideways | A card | The next or previous of the design and its parts, in start order. |
| Tap | The veil behind a sheet | The sheet closes. |

- Every swipe has a button or a row that does the same. No action needs a swipe, a hold or a drag.
- The field answers a touch when the finger lifts, or on a hold. The click a browser sends after that touch is
  ignored: by then the sheet or conversation the touch opened may lie under the finger, and the click must not
  close it or press something on it.
- A finger reaches 24 dp around a piece, however small the piece is drawn.
- Everything pressed is at least 48 dp. The audit (`scenes.mjs`, scene `audit`) checks every still at both sizes.
- Nothing on any screen teaches itself. A "?" opens help for the screen he is on: what its marks mean and what a
  finger does there (section 9a). It is in the field's top bar, and in the head of a card, a cluster's sheet and a
  conversation.

## 3. What a piece can be, and how it shows

**A conversation (a seal).** Its code's emblem and colour, its machine's letter, its title above it and its code
name under the title.

| State | On the field | In a row |
|---|---|---|
| working | A dashed ring in its colour | "working" |
| idle | Nothing more | "idle" |
| could not start | A red cross at its lower left | "could not start", red |
| steers a part that needs him | A peach ring and glow | "needs you", peach |

**A design (a plate).** Its sigil in a round bezel, and a rim with one segment per part in that part's metal.

| State | Line under its title | Row | Card: kind, then stand |
|---|---|---|---|
| no conversation | "no conversation" | "no conversation" | "A design". "No contract and no conversation." |
| shaping | "shaping · three approaches recorded" | "shaping" | "A design · shaping". "No contract yet: three approaches recorded." |
| proposed | "4 proposed · ready to begin" | "ready to begin" | "A proposal · ready to begin". "Proposed on Nov 26." |
| a part is being built | "1 building · 1 of 4 landed" | "1 building" | "A design · building". "1 of 4 parts landed." |
| a part has stalled† | "3 building · 1 stalled† · 5 of 12 landed" | "3 building" | "A design · building". "5 of 12 parts landed." |
| no part is being built | "1 of 4 landed" | "1 of 4 landed" | "A design · not building". "1 of 4 parts landed." |
| every part landed | "landed today" while fresh, then nothing; its parts fold into the rim | "landed today" | "A design · landed". "All 6 parts landed today." |
| a part needs him | "needs you", peach | "needs you" | "needs you" |

**A part (one cell).**

| State | Cell | Words under it | Row and chip | Card |
|---|---|---|---|---|
| proposed | An empty mould sunk in the stone | "proposed" when near | "proposed" | "Proposed". "Proposed on Nov 26." |
| not started | Dashed lead | nothing | "starts after “…”", or "not started" | "Not started". "Starts after “…”.", where something is before it |
| building | Quicksilver, filled to the share proven, with a bright ring; its machine's letter | see below | what is being done to it | "Building", then the Now block |
| stalled† | Dashed pewter, no ring | "stalled · 36 m" | "stalled†: no step is running" | "Stalled†" |
| needs him† | Solid peach, two peach rings, a "?" flag | "needs you" | "needs you" | "Needs you", then the question |
| landed | Gold | nothing | "landed as v0.86.276" | "Landed" |

A part being built is as white as its last move is recent and cools toward pewter over about half an hour. Nothing
on the field moves by itself.

**What a part being built says, and where.** The words and the model are the desk's (`F.live`, `F.building`,
`F.stepOf`, `F.whoOf`, `F.progOf`, `F.verbOf` in `model.js`).

| Place | What it says |
|---|---|
| The field, further off than 0.85 | "writing · 4 m" |
| The field, 0.85 and nearer | "writing the host-call drive", then "implementer† on vermissian · 4 m"; from 1.9, its description, where there is room |
| Home, "Building now" | Title; step; who, machine and minutes; a bar for tasks and a bar for requirements proven; the design it is part of |
| The strip | "1 building", then the title of the part that moved last over its step |
| A conversation's head | Its chip carries the step, then who, machine and minutes |
| A design's card, a lineage sheet | Its row: step, then who, machine, minutes, tasks and proven |
| Its own card | The "Now" block (section 6) |
| The widget | Title, step, who, machine and minutes |
| The tile | "1 building" |

A stalled part is listed with the parts in flight and is not counted as building.

**A cluster.** A tint on the cells its pieces reach, a border along the grid, and its name on the border. A peach
dot before the name when something in it needs him.

**Words by distance.** A title is shown whole or not at all, never cut.

| Scale | A design | A part | A conversation | A cluster |
|---|---|---|---|---|
| 1.45 and up | title, line, description | title and description; a building part's description from 1.9, after its step and who | title, description, code | name |
| 0.85 to 1.45 | title, line, description | title; if building: step, who | title, code | name |
| 0.4 to 0.85 | title, line | title; "writing · 4 m" if building; its state only if it needs him | title, code | name |
| 0.3 to 0.4 | title | sigil only | title, code | name |
| under 0.3 | sigil only | sigil only | code, if it stands alone | name |

Words ask for room in order: the selected piece, what needs him, a conversation's code, its title, a part being
built (its title, then its line), a design's title, a part's title, then who is building and the descriptions. One
with no room steps out whole. Words the sheet's edge would cut also step out. Every conversation, design and part
has a description; a conversation's shows on the field from 1.45, under its title.

## 4. Home

Top to bottom (`home.png`, `needs.png`, `many.png`, `accept.png`):

| Control | Shown when | Press |
|---|---|---|
| **Project card**: a minimap of the whole field, the directory's name, one line of what the project is, a chevron. In a scene that is a replay or invented, that is said beside the name | Always, while the sheet is below it | The projects |
| Round button: frame corners | Always | The whole plate |
| Round button: three cells | Always | Reorganize |
| Round button: "?" | Always | Help for what the sheet holds now (`help.png`); closing returns there |
| The field | Always | Section 2 |
| **A marker at the field's edge** (`edge-needs.png`): the part's own mark in a peach ring, an arrow toward the part, and the part's title, whole, on the field's side of the mark | A part needs him and is out of view, and the list is folded | The field flies to it (`at:<id>`) |
| A peach band over the strip: "Needs you", the question, "Answer" | A part needs him and the list is folded (`needs-low.png`) | Its Ask |
| The sheet's handle | Always | Drag to one of three heights |
| "Needs you" tray, peach, with a count | A part needs him | Nothing |
| A tray row, solid peach: the question, the part's title, who asks, why it is his | The same (`needs.png`) | Its Ask |
| "Ready to begin", with a count | A proposal is ready | Nothing |
| A ready row, calm: the design's plate and title, "4 parts proposed by Sulphur", "Read it" | The same (`accept.png`) | The proposal card |
| "Building now" with a count | Always | Nothing |
| A building row | One per part in flight, the one that moved last first | Its card |
| "Nothing is building." | No part is in flight | Nothing |
| The Since row: "Since yesterday, 21:40†", the first change, "4 to step through" | Not at scale | The replay, step 1 |
| The Since row, seen: "You're up to date." "Replay 4" | After Done in the replay | The replay, step 1 |
| "Conversations", "10 in 4 clusters" | Always | Nothing |
| A cluster head: tint, name, "3 conversations · 1 building", "needs you" | One per cluster | The cluster's sheet |
| A conversation row: seal, code, state, machine, title, up to two lines of description | Each conversation, in field order | The conversation |
| A design row: plate, title, state | Each design that has not landed, under its conversation | Its card |
| "On their own", with a count | Pieces in no cluster | Nothing |
| "Ask Haiku to suggest clusters" | Always | Reorganize |
| Machines: letter, name, "cpu 96%" in red from 90% | Always | Nothing |
| "1,204 landed and put away† · find them by name" | Work is put away | Find |
| "† wireframe: the other scenes" | The wireframe only | Scene list |
| The dock: "Find a conversation or work", and "+" | With the list or the strip | Find; the two offers, for a place in the middle of the view |

**The strip** (`field.png`, `accept-low.png`): "1 building" in quicksilver, then the newest part's title over its step; or,
while a proposal is ready, "1 ready to begin" in plain ink and its title. A press opens the list.

**From a cold start** the field is framed on what needs him or is ready to begin; with neither, on the part that
moved last of those being built, near enough to read what is being done to it; with nothing being built, on the
whole plate.

## 5. A conversation

Stills: `conv.png` (as it opens), `conv-head.png` (its whole head pulled down), `conv-top.png`, `conv-mid.png`,
`conv-reply.png`, `conv-diff.png`, `conv-run-open.png`, `conv-result-all.png`, `conv-water.png`,
`conv-water-head.png`, `conv-failed.png`, `conv-failed-head.png`, `conv-ask.png`, `conv-ask-head.png`,
`conv-about.png`, `conv-more.png`, `conv-card.png`, `conv-peek.png`, `conv-art.png`, `f-needs-conv.png`,
`f-accept-conv.png`.

Three grounds, top to bottom. The **head** is the dark instrument ground, edged in the conversation's colour at the
top and in brass at the foot, with a shadow on what is under it. It is set in labels, mono figures and meters, and
nothing in it is larger than its 17 px title. The **transcript** is the lighter page ground in 15.5 px reading type,
and scrolls under the head. The **dock** is fixed at the foot.

### The head

The head is one row, and spends no more height than that: 86 px of 915 at 412 wide. Everything else in it is one
press away, as a sheet that comes down over what was said.

| In the row | Content | Press |
|---|---|---|
| Back arrow | | The field, where he left it |
| The row itself, as one thing to press | The seal, with an arc that turns round it while it works; code; state (`working` in yellow with three dots, `idle`, `could not start` in red, `needs you` in peach); context, five blocks and a percent (green under 60%, yellow under 80%, red from there); a chevron; the title; under it "steers 3", the number of designs it steers, and a red chip for each meter of its machine at 90% or over ("cpu 96%", `conv-water.png`) | Pulls the whole head down (`head`); with it down, puts it back |
| A peach count | Only when something needs him | Home |
| More (three dots) | Always | The More sheet |
| Note, under the row | Only for a conversation that could not start: why, in red (`conv-failed.png`) | Nothing |

A red chip comes and goes with the readings: Water's machine runs near its limit, and the chip is there at 99%
and gone at 89%.

**The whole head** (`conv-head.png`, `f-conv-head-mid.png`). It comes down from under the row in 240 ms and lies
over the transcript, which does not move and keeps its height. What is outside it is veiled.

| In it, top to bottom | Content | Press |
|---|---|---|
| Where and what | What it is doing now, while working; its directory in place blue | Nothing |
| Description | Small and grey; "Named …" where the real name differs | Nothing |
| **Steers** | A chip for each design it steers and each of their parts not yet landed, the design with work in flight first. Each chip is its title whole on one line over how it stands; a part being built says the step and who. The strip scrolls sideways (`k-conv-chips.png`) | That piece's card, over the conversation |
| **Machine band** | Below | Nothing |
| **Account band** | Below | Nothing |

It goes back up when he touches anything outside it, whether that touch is a tap or the start of a scroll, and
when he presses the row again. The touch that puts it back does nothing else: it does not reach the transcript
under the veil.

**Machine band.** The word MACHINE, a server glyph and the host's name. Under it four meters across, in a fixed
order: **cpu, memory, disk, net**. Never "load". A meter is its name in its series colour (cpu sky, memory pink, disk
flamingo, net sapphire), its figure, a trace of its last twenty readings, and a bar. From 75% the bar, trace and
figure turn yellow; from 90% red, and the figure bold (`conv-water-head.png`: vermissian's cpu). Net reads in MB/s.
A machine that does not answer is drawn down: its name struck through in red, "not answering", no meters
(`conv-failed-head.png`).

**Account band.** The word ACCOUNT; the account's mark, name and group; why this conversation has it: `default`, or
a pin and the directory that pins it. Under it the account's windows: 5h, 7d and Fable, each ten counted blocks and
a percent in its series colour, with the same yellow from 75% and red from 90%. Blocks, where the machine's bars
flow, so the two bands cannot be mistaken. Under them the conversation's own figures: **context**, with its tokens
of the window written out, since a phone has no tip; and **usage**. This band and the project list are the only
places usage shows. On a 360-wide phone a pin wraps to its own line.

**More** (`conv-more.png`): Find in this conversation; Mark seen, which takes away the rule over what is new;
Archive; Help (`help-conv.png`). Find and Archive are drawn and close the sheet (section 13).

### The transcript

One item under another, the full width of the page. It opens at the rule over what is new since he looked, or
with none at the end. Opening and folding an item leaves the page where it was.

| Item | Drawn as | Press | Still |
|---|---|---|---|
| Day rule | The day, centred between two hairlines | Nothing | `conv-top.png` |
| New rule | "new since you looked", in lavender | Nothing | `conv.png` |
| **You** | A block on raised ground with a mauve rail: a person glyph, YOU, the time at the right, then the words. Sent from the phone: a phone glyph in the person's place and "· from your phone" beside YOU, as today's phone writes it. (The desk keeps the words in the glyph's tip; a phone has none.) | Nothing | `conv-top.png` |
| **Reply** | Plain Markdown: paragraphs, headings (sky), lists (sky markers), tables at the page's width with wrapping cells, bold, emphasis, inline code (flamingo on a well) | Nothing | `conv-reply.png` |
| A reply that names pieces | A strip of those pieces over its words; in the words each is drawn inline | A strip chip opens that piece's card | `f-needs-conv.png` |
| Live reply | A reply still arriving ends in a yellow caret | Nothing | `conv.png` |
| Thinking | One dashed line, "thinking" | Nothing | `conv-mid.png` |
| **Tool call** | One line 48 high: its kind's glyph in its series colour (search sky, change pink, run flamingo, read sapphire, delegate rosewater; an engine tool teal), the tool's name in blue, its input cut to the line. Then, when it has them: `+N −M` for an edit, a red ✗ if it failed, "running" in yellow, "finished · 6m" for a sub-agent. A chevron when it opens | Opens its result under the line; again folds it | `conv-top.png`, `conv-water.png` |
| Its result | A well under the line, in mono, wrapped to the page. A failed result is red | Nothing | `c-run-open.png` |
| A long result | Its first lines (12, or the count the item carries) and "Show all N lines"; then "Show less" | Shows all; shows less | `conv-result-all.png` |
| Code in a result | Syntax colours: keyword mauve, string green, number peach, call blue, type yellow, comment grey | Nothing | `conv-mid.png` |
| **Edit** | Opens to its diff: removed lines on red, added on green, each with its sign in a gutter; code coloured | As a tool call | `conv-diff.png` |
| **Run** | Three or more calls in a row are one line: "4 tool calls", the tools with their counts, one dot per call (grey ok, red failed, yellow running) | Opens to a line per call, each opening to its own result | `conv-top.png`, `conv-run-open.png` |
| **Sub-agent** | A tool call of kind delegate: its name, what it is for, "running" or "finished · 9m" | Nothing | `conv.png`, `conv-water.png` |
| **A question it asks** | A block in the conversation's colour: its seal, ASKS, the time, the question, one button per option with a line of what it means. It is the conversation's own question and is not "needs you": no peach, no band, no count | An option is said as his turn, and the question goes (`c-ask-done.png`) | `conv-ask.png` |

A conversation with no transcript shows none (`conv-failed.png`).

**A piece and a conversation are open together only when that conversation steers the piece** (the desk's rule;
its work layout is this on a desk). On the phone that pair is a card over its own conversation, reached from
Steers or from a chip in a reply (`conv-card.png`). The card's "Steered by" is a plain link to the conversation
under it. There is no unmatched pair and no state for one.

**A look** (`conv-peek.png`, `c-peek.png`). A chip in a reply that names a part or a design another conversation
steers, or none does, opens a small sheet to read and put away: the piece's mark, in its part's colour; what it is
and how it stands; its title; for a part being built, the step and who; its description otherwise; and "Steered by
MARS, not by this conversation." It has a close and no other press: it opens nothing. A card asked for by address
over a conversation that does not steer it is the same look.

**A blueprint in the transcript** (`conv-art.png`, `b-conv-art.png`). When the conversation attaches a sheet, or
revises one, the transcript has a card of the drawing: a cropped picture of the sheet, "a blueprint" or "revision
2", the sheet's name, and Open, which opens the design's card at that sheet and revision. Words he said about a
pin say so beside YOU: "· on pin 1 · A conversation's header, on the web".

### The dock

| Row | When | Content | Press |
|---|---|---|---|
| Running under it | Working, and something runs under it | One row each: the delegate glyph, who, how long, and under them what it is for | Nothing |
| Needs band, peach | A part it steers needs him | "It needs you: Switch vermissian by hand? Answer" | The Ask |
| Calm band | It has proposed something | "“Round 9…” is ready to begin. Read it" | The proposal card |
| State line | Working | A yellow dot, "working", **Interrupt** | Not live in the drawing |
| **About line** | Only when "Ask about this" on a card brought him here (`conv-about.png`) | ABOUT, the piece's sigil and title, a cross | The cross takes the piece off; the conversation stays open |
| Composer | Always | The lineage button; "Say something to Mars"; Send | Lineage: the lineage sheet. Send is not live |

Opening a conversation any other way (its seal, a row, "Open" on a card, a notification) puts nothing over the
composer. A conversation started from an unattached design opens bare too: the design is in Steers.

**Lineage sheet** (`lineage.png`): the description and "Named …"; each design with its line; under it each part
with what its state needs said (a landed design keeps to one line); "Move Mars on the field…".

### Like for like with today's phone

| Today (`SessionScreen.kt`, `Head.kt`, `Lines.kt`, `Blocks.kt`, `Dock.kt`) | Here |
|---|---|
| Back; directory; title; host label; unreachable mark | The row has back and title; the directory and the host are in the whole head, the host struck through when it does not answer; the red note says so under the row |
| Context in the title row | In the row, and whole at the end of the account band |
| Note under the row | The red note |
| Work links after the title | "steers N" in the row; Steers in the whole head |
| Usage | The end of the account band |
| More: Find, Hide the header | More: Find, Mark seen, Archive and Help. Nothing hides the head: it is one row |
| The band (goal, ask lines, contracts) or the compact head; a tap on the compact head opens the band | The row, and the whole head as a sheet pulled down from it by a tap |
| (not on today's phone) host meters | The machine band; today they are only on the hosts page |
| (round 9, not built) account band | The account band |
| YouBlock: glyph, YOU, time, "· from your phone" | The same |
| Reply as Markdown, a live reply | The same; the caret marks the live one |
| ToolLine: glyph, name, input on one line, +N −M, running, ✗; opens to its result | The same. Today's ✓ on a call with a result is not drawn: the transcripts keep results for some finished calls only, so the mark would say less than it seems |
| ToolRun: count, tools with counts, running, a dot per call; opens to its calls | The same |
| ThinkingLine | The line; its text is not drawn |
| TaskLine for a sub-agent | A delegate tool line, and the row over the dock while it runs |
| The new rule, the day rule, opening at the new rule | The same |
| Dock: state line with Interrupt, about line with a cross, box, Send | The same |

## 6. A card

No part and no design is ever a mark alone. Wherever a mark stands outside the field itself, in a row, a chip, a
card's head or a marker, its title stands with it, and its description where there is room. The audit checks it
on every still (`scenes.mjs`, scene `audit`).

**A part** (`card.png`, `many-stalled.png`, `needs-card.png`, `proposal-part.png`, `card-parts.png`,
`card-parts-many.png`, `b-part.png`). A part's card stands under its design, as on the desk.

| Element | Shown when | Press |
|---|---|---|
| **Its design**, a darker band at the card's top: the design's plate with its rim; "A design · building"; the design's title, whole; "5 of 12 parts landed." | Always | Opens the design's card |
| **Where it stands**: "Part 7 of 12, in start order", and "All 12 parts" with a chevron | The design has more than one part | Folds the list of parts open under the line, and shut |
| **The list of parts**, in start order. A row is the part's mark in its own colour; its title, whole; its state; its description on one line, cut if it must be. The open part's row is boxed in white | The list is open (`k-parts-mid.png`, `card-parts.png`) | Another row opens that part, and the list is shut on it. The open part's own row shuts the list |
| Sigil in its metal, ringed in its own colour; kind ("Building", "Not started", "Landed", "Proposed", "Needs you", "Stalled†"); its cluster; one sentence on how it stands where its kind does not say it; "?" (`help-card.png`) and close | Always | |
| Title, straight under the sigil | Always | |
| "Steered by": the conversation's seal, code, state and title, and "Open". A plain link | Always | The conversation |
| What is being done to it: the step, bold; then who, machine, minutes, tasks and requirements proven | It is being built | |
| Description | Always | |
| "It needs you: … Answer", peach | It needs him | The Ask |
| "You answered: … See it, or undo", calm | He answered it in this sitting | What happened |
| **Its share of the blueprints** (`b-part-sheet.png`): "3 of 5", then only the sheets it changes, with every other part's regions and pins stepped back to a quarter. Section 6a | Its design has blueprints | As in 6a |
| **Now**: the step; who, machine, minutes and which conversation steers it; six stages with the current one lit; a bar for tasks and one for requirements proven; the machine band | It is being built | |
| "The engine's record": planner turns and tasks, folded | The record is drawn for it | Unfolds it (`k-build-record.png`) |
| Stalled: "Salt was told†." and "Hand it to the planner" | It has stalled (`k-stalled.png`) | Hands it on, and it is building again (`k-handed.png`) |
| "What is next", "What would bring it to you" | It is being built | |
| "Named …" | The real name differs from the title and the description | |
| Foot: "Ask about this" | Always | Opens the conversation with this part on the about line over its composer (`conv-about.png`) |
| Foot: a target button | Over the field | Closes the card and frames the part on the field |

The list of parts is folded whenever he arrives at a card. A sideways swipe still steps along the design and its
parts in the same order, and the number in "Part N of M" follows.

**A design** (`card-design.png`, `card-shaping.png`, `many-design.png`). Its plate, what it is and how it stands;
its title; the same "Steered by" link (with no conversation the row says "No conversation steers it" and is the
button "Start a conversation about this", `k-link-none.png`); its sentence; then its contract, as blueprints
(section 6a). Once it is building, the parts come first, as the key to the colours: "4 parts · in start order, each
in its own colour", a row for each with its mark in its colour, its title, and on one line how it stands and its
description; a row opens that part. A design whose blueprints are not drawn says so in a line under its parts. The
foot adds a "more" button (its menu) and, with no conversation, "Start a conversation" in place of "Ask about this".

**A proposal** (`proposal.png`, `b-proposal-sheet.png`): the card of a design whose parts are proposed. It is its
blueprints first, then its parts, over the one press that starts all of it.

| Element | Press |
|---|---|
| "A proposal · ready to begin"; "Proposed on Nov 26."; the title; "Steered by"; the design's one sentence | The conversation |
| Its blueprints (section 6a), with the layer that shows what is there and what will be together called "Both" | As in 6a |
| "4 parts · in start order, each in its own colour" | A row opens that part |
| "Held as it is", and "The record" | As in 6a |
| Foot: "Ask about this" | The conversation, with the design on the about line over its composer |
| Foot: "Let's begin · starts all 4, in start order" | Begins every part |
| Foot, while a goal has nothing to show it is done: "Let's begin · 1 goal has nothing to show it's done", dimmed (`b-blocked.png`) | Nothing: it is not a button until the goal is settled |

Begun (`f-begin-done.png`): a tick and "Begun"; which part is building now and that the rest start in order; "Undo
until a part lands."; Undo (which returns to the proposal); Done.

## 6a. A contract, as its blueprints

A design's contract is drawn, not written: a few sheets, each one real artifact. What a sheet shows, its inks, its
kinds, its pins and its rules are the desk's and are specified in `../alchemy/INTERACTIONS.md` and
`../alchemy/CONCEPT.md` ("The rules", "The kinds of sheet", "What the engine can and cannot do"). The phone draws
them with the desk's own code (`blueprint.js`) from the desk's own data (`sheets.js`), so a sheet says the same on
both. This section is what is the phone's: the room each thing has, and what a finger does.

Stills: `b-proposal-sheet.png`, `b-proposal-fit.png`, `b-proposal-before.png`, `b-proposal-plan.png`, `b-pin.png`,
`b-revised.png`, `b-series.png`, `b-stray.png`, `b-stray-kept.png`, `b-record.png`, `b-part-sheet.png`,
`b-measure.png`, `b-blocked.png`, `b-offer-taken.png`, `b-sealed.png`; every sheet of round 9 as `b-r9-<sheet>.png`,
of hosts push as `b-hosts-<sheet>.png` and of the security contract as `b-login-<sheet>.png`.

| Element | On the phone | Press |
|---|---|---|
| **The folio** | One row to swipe, a tab to a sheet: a cropped picture, the kind's mark and the sheet's number, its whole name, "side effect" where it is one, and how far it is filled, with a bar in the colours of the parts that filled it ("not started", "3 of 11 filled", "filled", "drawn only", "nothing shows it's done") | A tab shows that sheet |
| **A sheet's head** | Its kind and its name on their own lines; then **Fit** or **Full size**, and the three layers, each 48 high: Before, Blueprint, and Now (Both, on a proposal). On a proposal with a revision: "revision 2 of 2" between two arrows | A layer shows it. An arrow steps a revision |
| A note under the head | Where the desk has one: "Drawn target…" for a sheet nothing captures; "The ghost is drawn, not captured"; "Restyled by …" with a button for the two pictures; "Revised: …" | The button shows and hides the two pictures |
| **The map** (as it opens) | The whole sheet at the width of the card, about 0.42 of its size: its shapes and colours, each pin as a small numbered dot, and a white frame over the part the window shows. The rest is dimmed | A touch brings that place to the middle of the window |
| **The window** | The sheet at full size, in a window the width of the card and as tall as the sheet. Its words are the size they were drawn at. It slides sideways under the finger, and the frame on the map follows. It opens on the first pin of the title block | Slide it. A pin is a 48 dp press |
| **Fit** | The map and the window give way to the sheet whole at 0.42, with its pins at full size on it, as the desk draws a narrow pane. What won't be built is then also said in the title block, since the sheet's own words are too small | Full size brings the map and the window back |
| **Pins** | A numbered balloon on the thing it is about; the few that matter most are larger. Gold with a tick once a judge says it holds; dashed with a cross when it failed; dotted with a question mark when the judge could not tell | Picks it: the window goes to it, and a note opens under the sheet |
| **The title block** | Under the window, one pin to a row at full size, the large ones first: the balloon, its words, and "not judged yet", "holds", "failed its last judging" or "the judge could not tell"; "moved" when a revision moved its region. A region two parts changed has a row with both colours and both titles | A row picks its pin, as the balloon does |
| **A note on a pin** (`b-pin.png`) | Under the sheet, the width of the card whatever part of the sheet is in the window: "On pin 1 · its words"; a field, "Say what should change"; Cancel; "Send to Sulphur" on a proposal, "Send to the planner" once it is building. Send is off until there are words | Cancel closes it. Send, on a proposal: the sheet's next revision stands, with "Revised: …" and "revision 2 of 2"; pin 1 has its new words; his words and the new drawing are in the conversation; a line says "Sent. The drawing was revised." with Undo (`b-revised.png`). Send, once building: "Sent to the planner, about pin 2." with Undo |
| **Who has filled it** (not on a proposal, nor on a sheet nothing captures) | A row to a part that changes this sheet, in its colour and by its title, with "11 of 11 here"; first "Before". Each capture is a mark 48 apart: a dot for a batch, a hexagon for a landing, dashed for a landing with no capture, broken where the capture command changed. "Shown: …" says which capture the sheet is at | A mark shows the sheet as it stood then |
| **Held as it is** | A count, never a drawing: "83 captures must read the same after every part", then a chip for each kind of capture; what no capture reaches is dashed and says so | Nothing |
| **A change outside the contract** (`b-stray.png`) | Red, on the Held strip: what changed, and the part that changed it by its colour and title | "Hand it to the planner": it goes, with a line and Undo. "Keep it as a side effect": it becomes a sheet of its own, and that sheet is shown (`b-stray-kept.png`), with a line and Undo |
| **The record** | Folded: "The record · Decisions · Start order · How" | Unfolds to the real name, the decisions and who made them, the start order, and the limits on how |
| **A goal with nothing to show it is done** (`b-blocked.png`) | Its tab is dashed with a question mark. The sheet is the question, down the page: "Nothing shows this is done", the goal, what the conversation says, and what it offers, each a row 57 high | An offer is carried out: "Run 10,000 guessed logins" adds a path to the scenario and shows it (`b-offer-taken.png`); "Leave this goal out" drops it. Either leaves a line with Undo, and "Let's begin" can then be pressed |

**On the field** (`b-field.png`). As on the desk: each of the six cells round a design's plate is one of its
sheets, a mould that fills like a vessel with the colours of the parts that have filled it; a sheet nothing
captures is a grey dashed cell. A part's cell wears its colour inside its metal: dashed before it starts, a ring
while it is built, a fill once it has landed.

## 7. Needing him

Almost nothing does. A ready proposal is not a need: it is the calm row of section 4. What is drawn as a need is
one act that is his and may not be undoable.

**Where it shows** (`needs.png`, `needs-low.png`, `f-needs-conv.png`, `needs-card.png`): the part flares on the
field; its design and its conversation say "needs you"; its cluster's name has a peach dot; the tray row is solid
peach; with the list folded, a peach band sits over the strip and an edge tab points to the part when it is out of
view; in any conversation the head carries a peach count; in its own conversation a band sits above the composer;
its card leads with the question; Android sends one notification, the widget's first row is peach and the tile is
lit. Nothing else on any screen is peach.

**The Ask** (`ask.png`): who asks and about which part; the question; the difference, two facts side by side; each
choice as a button with what it starts and whether it can be undone; the recommendation last.

| State | What shows |
|---|---|
| Open | The above. Pressing a choice carries it out at once |
| Answered, and it can be undone (`f-answer-done.png`) | A tick and the choice; what happens now; how long Undo lasts; Undo; Done |
| Answered, and it cannot (`f-answer-final.png`) | The same, with "This can't be undone." and no Undo |

After an answer the part goes on, doing what he picked, and is in "Building now".

## 8. Arranging

| Screen | Controls |
|---|---|
| A cluster (`cluster.png`) | Its name and who named it; six tints (a press recolours at once); its conversations and designs, each with its description; "Rename"; "Add a piece" |
| Renaming (`cluster-name.png`) | A text field; "Let Haiku name it" once the name is his; Done |
| Adding (`cluster-add.png`) | The six nearest conversations and unattached designs. A press offers a place at the cluster's rim |
| Reorganize (`reorg.png`) | One row per suggested cluster: a switch, the name, the reason, what moves. A press on a row frames it. "Not now"; "Accept both", "Accept 1 of 2" or a disabled "Accept none". With nothing to suggest: one sentence and Done |
| A menu (`menu.png`) | "Tie to another conversation…", "Untie from Mars", "Move to another place…". No second lines |
| Tie (`tie.png`, `tie-confirm.png`) | Conversations by title and code, the current one marked. Then one sentence saying who will steer it, which part that is building goes with it, and that the old conversation keeps its other work; Back; "Tie it to Water" |
| Choosing a place (`move.png`, `f-move-chosen.png`) | "Tap a place for Mars"; then "Put Mars here?", with "It joins Host fleet." when it would; Cancel; "Put it here" |
| After any of these | A line on the sheet's edge saying what happened, with Undo, until he does something else |

## 9. Finding and making

| Screen | Controls |
|---|---|
| Find, empty (`find.png`) | Every seal in field order, one press each; the field to type in sits above the keyboard |
| Find, typed (`find-ma.png`, `find-tag.png`) | Up to seven matches, the best nearest the thumb: conversations by code, title or real name; designs and parts by title or real name; a part by release tag; landed work that was put away. Enter opens the best. No match: "Nothing in this project is called …" |
| Projects (`projects.png`) | One card per project, this one first: its minimap, name, path, what it is in a sentence, and how many in it are building, ready and needing him. This one's card also has "spends from": the account its directory is pinned to, with its three windows. The other projects' cards are invented† and are not pressed: switching project is not drawn |

**Making something** starts from "+" (a place in the middle of the view) or a hold on empty field (that place).
The words and the steps are the desk's.

| Step | On the field | The sheet |
|---|---|---|
| The two offers (`here.png`, `f-hold-here.png`) | A dashed ring at the place, and a dotted line from it to the seal of the nearest conversation, in that conversation's colour | "Ask Mars for a design here"; "Start a new conversation here". Nothing else |
| A design, typed (`design.png`) | The plate's seven cells as a ghost, and the dotted line | "A design, asked of Mars"; "What should it build?"; Draft, off until something is typed |
| A design, drafted (`f-design-drafted.png`) | The same | Title and Description, both filled by the draft, both editable, both required; "drafted by Mars†"; Create, off while either is empty |
| Created (`f-design-mid.png`, `f-design-done.png`) | The plate stands there, tied to Mars, and says "shaping" | "“Host meters on every conversation head” created.", with Undo |
| A conversation, typed (`new.png`, `f-new-typed.png`) | A ghost seal at the place, in the colour chosen | "A new conversation"; a row of symbols (a die for any, then four not yet given); a row of colours (a die, then every hue); "What is it about?"; Draft |
| A conversation, drafted (`f-new-drafted.png`, `f-new-code.png`) | The same | Title and Description as above; "drafted by Haiku†"; Start |
| Started (`f-new-mid.png`, `f-new-conv.png`) | The seal sets into its place | The conversation opens, with its title and description in its head |
| A conversation for a design that has none (`f-pluck.png`) | A ghost seal above the design | "A conversation for this design", already drafted; Start. The design is tied to it |

Draft with words the wireframe has no draft for keeps them as the title and leaves the description empty; the
button stays off until he writes one (`f-new-undrafted.png`). In the product a model always drafts both.

## 9a. Help (`help.png`, `help-card.png`, `help-conv.png`, `help-cluster.png`, `help-reorg.png`, `help-since.png`, `help-here.png`)

One sheet, in two parts: "Marks", each drawn beside what it means, and "What a finger does". Its content is for
the screen it was opened from, and closing it returns there.

| Opened from | Marks | What a finger does |
|---|---|---|
| The field, the list, the strip | A conversation; a design; a part proposed, not started, building, stalled, landed and needing him; a cluster; the dagger | Drag, pinch, tap a piece, tap a cluster's name, tap the centre mark, hold a conversation or a design, hold empty field, drag the sheet's handle |
| A card | The stage, the two bars, "Part 2 of 4"; on a blueprint, the four inks and a pin | Swipe sideways, tap a part's row, slide a sheet, tap a pin or its words, the three layers, the target button, the "more" button, drag the handle down |
| A conversation | "steers 3", the context blocks, a red chip, a Steers chip, a tool line | Tap the head, touch outside it, tap a tool line, tap a chip, More, the lineage button, the back arrow |
| A cluster | Its tint | Tap a tint, Rename, Add a piece |
| Reorganize | The dashed ring, the dashed border | Tap a switch, tap a row, Accept |
| The replay | The white ring, the red ring | Next or swipe, play again, Open |
| Making something | The dashed ring, the dotted line | Hold empty field, Draft |

## 10. The replay of what changed (`since.png`)

One step per change: the field flies to the piece and plays what happened once; the sheet says it in a sentence
whose pieces are drawn as pieces, each with its title. Its place among the changes is the count at the sheet's
head, "2 of 4".

| Control | Press |
|---|---|
| Back arrow (after the first step) | The step before |
| Play | Plays this step again |
| Open | The piece's card or conversation |
| Next, or Done on the last | The next step; Done marks him as having looked |

## 10a. Picking out a lineage

Whatever he opens is picked out on the field: its conversation, its designs, their parts, and the cords and rods
between them stay lit, each piece ringed in the colour of the conversation that steers it, and its cords and rods
drawn heavier. Everything else recedes to a fifth.

| When | What is lit |
|---|---|
| A sheet about a piece is open (an Ask, a menu, the tie sheet, a step of the replay, "Begun", `at:`) | That piece's lineage (`ask.png`, `at.png`) |
| A card or a conversation has just been closed | The same lineage, still, on the field he returns to (`k-picked.png`, `k-picked-conv.png`) |
| He taps the stone, or opens something else | Nothing, or the new thing's lineage |

A conversation's lineage is every design it steers and their parts. A design's or a part's is the design, its
parts and its conversation.

## 11. Motion

Each is one thing that happened, played once. With reduced motion every change is a cut.

**Trails.** A translucent channel joins a piece on the field to the sheet that is about it. It is the desk's: one
soft wedge and two thin lines in the piece's own colour, closed round the piece by an arc. On the desk it reaches
sideways to a pane; on the phone it reaches from the middle of the sheet's top edge to the piece.

| Sheet | The trail |
|---|---|
| An Ask, a menu, the tie sheet, a step of the replay, "Begun" (`ask.png`, `menu.png`, `since.png`) | Runs out from the sheet's edge as the sheet rises, stays while the sheet is open, follows the camera, and runs back when the sheet closes |
| The same, with its piece out of view (`k-beam-off.png`) | It never disappears. It runs to the edge of the field's room nearest the piece, where the piece's marker stands in its colour: its own mark in a ring, an arrow toward it, and its title, whole. A press on the marker flies the field back to the piece (`k-beam-back-mid.png`, `k-beam-back.png`) |
| A card, which rises past its piece (`f-card-trail.png`) | Runs up with the card, over it, from where the piece stands, and goes once the card is at rest. It runs back down when the card closes |
| A conversation, which comes in from the side (`f-conv-trail.png`, `f-conv-trail-field.png`, `f-conv-trail-back.png`) | Runs from its seal, on the field or in its row, to the head of the conversation as that slides in, and back as it slides out |

| What happened | Motion | Frames |
|---|---|---|
| A sheet changes | It moves to the height its content needs; content fades in, or comes from the side it was swiped from | `f-ask-mid.png`, `k-card-swipe-mid.png` |
| A conversation opens | It slides in from the right; its seal flies from where it was pressed to the head | `f-conv-mid.png` |
| The camera moves | One flight of about half a second | `k-build-at-mid.png` |
| An answer | The peach drains from the part and one peach ring runs out | `f-answer-mid1.png` |
| A sheet about a piece opens or closes | A trail runs out from the sheet's top edge to the piece, or back (below) | `f-ask-mid.png`, `f-card-trail.png`, `f-conv-trail-field.png` |
| "Let's begin" | Quicksilver runs down each rod in start order; each mould it reaches takes its metal | `f-begin-mid1.png`, `f-begin-mid2.png` |
| A tie | The cord runs out from the seal and its knot closes | `f-tie-mid.png` |
| A move, a reorganization | The pieces slide to their places | `f-move-mid.png`, `k-reorg-accept-mid.png` |
| A new conversation | A ring closes on its place and the seal sets in | `f-new-mid.png` |
| A design is created | Its cord runs out from the seal that was asked and its knot closes | `f-design-mid.png` |
| A part lands (replay) | It fills and turns gold, a pulse runs back along its rods, and a finished design folds into its rim | `k-since-0-mid.png` |
| Anything else in the replay, and a stalled part handed on | One ring from the piece | `k-since-1-mid.png`, `k-hand-mid.png` |

**Where a marker sits.** A marker at the field's edge is 48 high and up to 200 wide: the mark at the edge, the
title on the field's side of it. It walks along its edge to the nearest seat where neither lies over a piece, a
piece's words, another marker, the project card, the round buttons or the "Needs you" band; if that whole edge is
taken it steps one row in, then two. That is the desk's rule. A phone's field is often too full of words for it:
then the marker takes the nearest seat clear of everything but words, and the words under it step out, as they do
under the sheet's edge. A conversation's marker carries the conversation's title.

**What moves by itself.** Only this, and only while the page is live. A reading arrives from each machine every
2.6 s†: every meter on the glass, in a conversation's head or on a part's card, slides its bar to it over 0.7 s and
steps its trace on. A working conversation has an arc turning round its seal, three dots breathing by its state, a
dot breathing on its state line, and a caret breathing at the end of the reply that is arriving. An idle
conversation has none of the four. Nothing a reading does moves the page, closes a sheet or changes the route.
With reduced motion the readings still arrive and the figures change; nothing slides, turns or breathes. The field
has no motion of its own, as before. (`index.html?still` holds the page for a picture: no readings, nothing looping.)

## 12. Android's own surfaces

| Surface | State | What it shows | Press |
|---|---|---|---|
| Notification | Does not exist | Orrery sends none on an ordinary day, and none for a ready proposal | Nothing |
| Notification | Collapsed (`notify.png`) | The question; why it is his; the asking seal | Its arrow grows it; its body opens the Ask in the app |
| Notification | Expanded (`notify-open.png`) | The difference; each choice with whether it can be undone; the recommendation; one button, "Open" | The Ask in the app. It answers nothing from the shade |
| Widget, large | Everyday (`widget.png`) | "1 building"; up to three parts in flight with step, who and minutes; the Since line | A row opens that part's card; the head opens home; the Since line opens the replay |
| Widget, large | A proposal is ready (`widget-accept.png`) | The same, with a calm first row: the design, "4 parts proposed by Sulphur", "Read it" | That row opens the proposal card |
| Widget, large | The rare day (`widget-needs.png`) | "1 needs you" in peach; the question as a solid peach first row | The peach row opens its Ask |
| Widget, small | Any | The mark and the count | Home |
| Tile | Everyday (`tile.png`) | Unlit: "Orrery", "1 building" | Home |
| Tile | A proposal is ready (`tile-accept.png`) | Unlit: "1 ready to begin" | The proposal card |
| Tile | The rare day (`tile-needs.png`) | Lit: "1 needs you" | Its Ask |

A widget answers nothing; it only opens.

## 13. Not drawn

- Sending a message, a reply arriving, queued and sending messages, and the keyboard.
- Find in a conversation: its field, its marks and its steps. Archive. Both are rows in More that close the sheet.
- The Usage panel, and "Use another account for this directory". On the phone the account and the usage in the
  account band are drawn as figures, with no press.
- A billed account's band (1d, 7d, 31d spend; usage in dollars), and a limited account's line.
- Items of today's reader that are not drawn: notices, engine folds (Brief, Engine), check rounds, event and cron
  blocks, step-end and epic-event blocks, a design question's thread, the text behind "thinking", waiting rows,
  the compaction rule and the interrupted line.
- Interrupt. The button is drawn.
- Steering by control: kick, pause, stop and amend are said to the conversation. The one control drawn is "Hand it
  to the planner" on a stalled part.
- The rest of the engine's record (gates, review ledger, release steps, report). Planner turns and tasks are drawn
  for one part.
- Editing the title or description of something that exists. The desk draws it; the phone edits them only while making a thing, and renames clusters.
- Switching project, and hosts, pools, accounts and settings, which sit behind the project card.
- A live check that fails after release (the desk's "tarnish" scene) and the desk's machines and spend lenses.
- A need in another project anywhere but its card in the project list, where its count is peach (`projects.png`: mirror†).
- Blueprints for any design but round 9 and hosts push, and the two that stand in their own scenes.
- The motion of work arriving in a blueprint: a batch pouring into its regions, and a landing setting. The sheets
  are drawn as they stand at each capture, and he steps between captures.
- The two pictures of a restyled sheet. They are two empty frames, as on the desk.
- Landscape, tablets, and a real device.

## 14. Desk only

- **The condensed design, fixed.** On the desk the design's header stays at the pane's top while the part scrolls
  under it, the list of parts folds open over the part, and condensing and opening out are animated. On the phone
  the design's band is the top of the part's card and scrolls away with it, the list opens in the card's flow, and
  the card changes as any card does. Hovering a row to outline its part on the field is the desk's too.
- **A marker for an open part's design.** The desk marks an open part's design at the field's edge when the part
  is in view and the design is not. On the phone a card covers the field.

- **In a conversation.** Number keys on a question's options, and every other key. "rename" on the title. Find as a
  button in the head, and "Open in a new window" in More. Tips: the phone writes the context's tokens out and says
  "· from your phone" in words. Times in a gutter beside replies: the phone gives the time on his words and on a
  question, as today's phone does. Undo after answering a conversation's question. Steers as blocks with "Open";
  the phone has chips.
- **The work layout.** On the desk a piece and the conversation that steers it stand side by side, 60 / 40, with a
  divider he drags, the project's minimap in the corner as the way back to the field, and no field. On the phone
  the same pair is a card over its conversation, and Back or the card's close are the way out.
- **A switch, and its toast.** On the desk, opening a piece the open conversation does not steer switches the pair,
  and "Closed: <title>" with Undo says so. The phone never has two things side by side to switch: over a
  conversation a piece it does not steer is a look, and anything else he opens takes the screen.
- **In a blueprint.** `[` and `]` between sheets, `1` `2` `3` for the layers. A pin taken into the composer of the
  conversation beside it: on the phone a pin always opens its note. A hover on a region or a capture.
- **The head folding and unfurling in place.** On the desk the head stands whole until he scrolls or types, then
  folds to its row, and unfurls when he clicks it. On the phone it is always the row, and the whole head is a sheet
  over the transcript. The desk's row also keeps what it is doing, the directory, Find and close; on the phone
  those are in the sheet, in More and the back arrow. The match mark on "steers N" is the desk's: it needs two
  panes.
- **No top bar, and controls in the field's corners.** The desk's top bar is gone: project card top left with
  "Building now" folding out under it, Reorganize top right, Find and "?" bottom left, and "needs you" as a band
  only while it is real. The phone already had no bar across the field: its project card is top left, the whole
  plate, Reorganize and "?" are a column top right, Find and "+" are the dock, and "Needs you" heads the sheet.
  "Building now" stays in the sheet.

- **Pane widths.** One pane open takes two thirds of the desk's width and stacks: its header on top, its content
  underneath. Both open split the width in thirds. The phone has no panes: a sheet or a conversation has the
  whole width, with its head on top.
