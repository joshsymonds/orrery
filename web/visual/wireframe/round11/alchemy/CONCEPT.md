# Round 11, concept: the alchemical field (fourteenth version: a blueprint is a timeline)

The project is a flat, edgeless field of cut stone with Orrery's mark at its centre. Conversations stand on it as
beads, each under a title with its code. The work they steer hangs from them on cords, as plates and cells that begin
as empty moulds, fill with quicksilver, and land as gold. The field's first job is to show which work is being built
right now and what that work is doing. Opened, a design's contract is a set of blueprints that fill in as its
parts are built; and a piece is worked on beside the one conversation that steers it, with the field put away.

Open `index.html`. It is a working prototype of the desk. Every screen, control, gesture and state is listed in
`INTERACTIONS.md`, which is what gets built. Journeys: `JOURNEYS.md`. Screenshots: `/tmp/round11/alchemy/`.

Earlier versions: `../alchemy-v1/` (first), `-v2/` (flat, with motion), `-v3/` (perspective; rejected), `-v4/`
(clusters), `-v5/` (titles and descriptions), `-v6/` (work moving toward shipping), `-v7/` (an IDE: help on demand,
required words, creation, trails, pane widths), `-v8/` (beams, lineage, links), `-v9/` (the conversation pane), `-v10/` (matching; the last version with a bar), `-v11/` (no bar, and a head that folds), `-v12/` (a part under its design, with a row of marks in the header), `-v13/` (no part as a mark alone; the last
version with a field between two panes, matching, and a written contract), `-v14/` (three layouts, and contracts
as blueprints with a Before / Blueprint / Now switch). `../blueprint/` is the fork in which
contracts were first drawn as blueprints; it is folded in here and superseded.

## The fourteenth version: a blueprint is a timeline

The owner: "The blue elements are very close together in hue and tough to see… we need to liven up the blueprint
area itself, make it more obvious what it shows and how we're trying to get there. I envision a timeline actually:
Now at the start, Goal at the end, with each epic or time moment adding something to it that we can pan through
almost." And four more contracts to see: a new planet in Common Frame, flight FPS in Common Frame, an
account-takeover flaw in Savecraft, and a purely backend change.

**1. The timeline replaces Before / Blueprint / Now.** Across the top of every sheet: Today at the left, the goal
at the right, and a frame between for each part, in the order its work arrives. A frame is the sheet itself, small,
as it stands when that part has done its share, under the part's number, colour and whole title, with how it
stands and how much it adds here. A rail runs over the frames, in each part's colour and solid as far as the work
has reached, dashed beyond, with a white ring where the work is now. He presses a frame, steps a capture at a time
with the arrow keys, or plays it from today to the goal; the sheet below shows that moment, and what the moment
adds pours in. One sentence under the frames says what he is looking at.

**2. The past, the present and the future are one strip.** What used to be a separate "who has filled it" strip
under the sheet (captures, gaps, a changed command) is the timeline's pips. Moments past where the work has
reached show the parts still to come: what each will add is drawn in its colour, hatched, toward the goal.

**3. New inks, far apart.** The sheet's ground is black slate, not navy. Today is stone: dim, a thin solid line.
The goal is chalk: bright, a dashed line, no fill. What is built is filled in a part's colour: a wash while it is
being built, solid with dark words once it has landed. What a part still to come will add is its colour as a dashed
line over a fine hatch. Red is still only what is outside the contract. The layers differ in lightness and in how
they are drawn (thin solid, dashed empty, filled, hatched), so they read without hue; and a part's colour never
stands alone: its number in the order work arrives is on every tab, frame, step, arrow and barrier it colours.

**4. Six pigments, further apart:** azurite `#4f9dff`, malachite `#35c98a`, tyrian `#b58cff`, madder `#ff6fb5`,
chartreuse `#c9dc3a` (it was orpiment yellow, too near gold and chalk) and turquoise `#22cfe0`.

**5. Four more contracts,** each drawn as a proposal, formed, accepted and part built, and each standing on the
field as a design in its own scenes:

| contract | family | its sheets | scenes |
|---|---|---|---|
| Common Frame: a planet that crosses the ring | a shape, of new kinds | the world as surveyed (a figure: its orbit, its disc and its features); its row in the sim (code shape); what Bosun reads (request and answer); asking Bosun about it (in conversation); a side effect, the system's fingerprint | `planet`, `planet-mid` |
| Common Frame: 60 frames while flying | a measure | frame time on a named leg and machine, with the band and a step for each part; how far the picture moves from today's; a side effect, a new setting | `flight`, `flight-mid` |
| Savecraft: a guessed link code takes nothing | a scenario | every way a stranger takes a player's saves; who calls whom to link a machine; two side effects, the link call's answers and the store's columns | `ato`, `ato-mid` |
| Orrery: many epics never crush a host | a shape, with no interface | who decides when a gate starts; 28 gates at once, step by step; what `orrery pools` prints; what the store keeps; the slice gates run in; what the Pools service answers | `backend`, `backend-mid` |

**6. A field per project.** The top level is the project directory, so another directory's work never stands on
orrery's field. Common Frame and Savecraft each have a field of their own: Common Frame's holds the planet and the
flight with their conversations (Aether, Crucible), two landed designs (Bosun's memory with Juno, the giants'
rings with Retort) and two with no conversation, in three clusters (Worlds, Rendering, Bosun); Savecraft's holds
the link-code fix with Vulcan, a landed Commander lookup with Fermentation and two with no conversation, in two
clusters (Accounts & linking, Game tools). The project card's list shows each with its real field as a minimap and
its counts, and a click switches: the field draws back and the other comes forward, and the card changes. Every
project's field is a whole field, with panes, work and blueprints. Addresses: orrery's are plain; another
project's are the same under `p:<project>/` (`#p:commonframe/field`). The scenes stay as entry points and open in
their own project's field.

Two kinds of sheet are new, for the planet: **a world** (shapes on a figure, each a region, with what is there
today drawn once underneath) and **in conversation** (turns, each a region, so an answer is chalk until the part
that teaches it lands). A measure can now say that less is better; its band is then at the bottom.

### After his review of the blueprints (Dec 4)

His questions: the squares inside the steps; epics listed apart from the steps; "landed · nothing here"; when each
step landed and what it did; pin 1 sitting rightmost; the parts list underneath; "held as it is". Then, on a first
set of rules with counts and bans: "These limits seem arbitrary… It should have 'straightforward readability' and
'good contrasting color use in-theme with Orrery' as rules it judges against, with an easy way to screenshot and
view the epic visually. I don't care what is shown as long as it can turn into a blueprint ghost and be advanced
epic-by-epic." The rules are in `BLUEPRINT-RULES.md`: one requirement, two judged criteria, a loop, and guidance.

What changed, and what it replaces above:

- **Epics are the timeline's steps, and the only list of them.** The "N parts" list under the sheets is gone. A
  step shows the epic's number and colour, its title (which opens the epic), how it stands, the day it landed, and
  one plain sentence of what it did, or will do.
- **That sentence is a new role.** After each landing a model reads the landing's diff and writes one sentence of
  what the epic did; before it, the contract's drafter writes what it will do. The timeline says so, small, at its
  right. The engine has no such step today.
- **No capture pips, and no "nothing here".** A step says a capture is missing, or that its command changed, in
  words, only when that happened. The arrow keys still step a capture at a time.
- **Every epic changes something on some sheet.** Hosts push gained "Hosts, on the phone" for Android's
  last-heard, which had no sheet.
- **No standing "Held as it is".** Nothing outside the contract changes; nothing lists it. A change outside is a
  red box over the folio when it happens. What no capture checks is a line of the record.
- **Pins are numbered on each sheet from the top left,** and the title block lists them in that order. A pin
  keeps its own name underneath, so his words on it still reach the right one.
- **The drafter checks its own drawing.** A sheet can carry its check: the picture of its first draft, the picture
  of the draft that reached him, what a judge found hard to read and hard to tell apart, and what was changed.
  It is one press on the sheet ("How it was checked") and one block in the conversation, before the card. Drawn
  for the planet's world sheet, whose first draft had two labels on each other.
- **Any sheet opens as a picture:** the whole sheet over the window with its criteria and legend. In the product
  this is the picture the drafter and the judge looked at.
- **A legend stands at the foot of every sheet.**

How I held my own sheets to the two criteria: every frame named in the notes was rendered and read, and what was
hard to read was changed (the orbit that filled like a planet, pins on words, tabs under pins, a step's count that
said nothing). That is the same loop, by hand.

### The overview, settled (Dec 4): an epic graph over tracks

He chose the grid and asked for it reworked; the story layout and the compare buttons are gone. His words: "we
want to design interfaces first and then land epics as they can, and epics might arrive out of sequence"; "the fact
that all blueprints seem to move together is confusing — they don't"; "the individual blueprints don't seem to
change all that much"; "clicking into one, the screen is totally different"; and "seeing epics as a DAG of some
sort, which are waiting on each other and which feed into what." This replaces the section after it.

- **Time is columns, not a line.** Today; then one column for each landing, in the order they landed whatever the
  plan said; then one column, "now", holding every epic in flight; then the plan in layers ("next", which can
  start, and "after", which waits); then the goal. A moment is no longer a place on a line: it is how far each
  epic has got. Round 9's Android lands before its inbox band; the planet has two epics in flight at once.
- **An epic's number and colour are fixed at acceptance,** by start order. Arrival never renumbers.
- **The epic graph is the band across the top,** on those columns. Each epic is a node: number, colour, title,
  and how it stands in a word and in its look: landed (solid), building (washed, a white ring), can start
  (outlined), waits on "…" (dashed). An arrow runs from each epic to every epic that starts after it, solid once
  the first has landed and dashed while it has not. An arrow that must pass other nodes goes under them on a lane
  of its own. Start orders are the designs' real ones; the planet's, the flight's and Savecraft's are invented.
- **Rows are tracks.** Each blueprint is a line from today to the goal. Where an epic changes that sheet there is
  a station; where it doesn't, the line passes through. Choosing a column lights its stations and nothing else
  changes. A thin line runs down each column from its node through its stations.
- **A station is the change itself:** a close-up of what that epic changed on that sheet, never smaller than half
  size, with one sentence for that sheet ("added a band for each group, and the page"). The ends of a track are
  the whole sheet, small: as it is today and as the goal draws it.
- **The interface epic is a skeleton.** What it changes becomes a solid, empty outline in its colour; a later epic
  fills it. The planet has one, "The shapes everything else fills", which fixes the row and the tools' answers.
- **Opening a blueprint grows its track in place.** Its line and stations stay where they were, the drawing opens
  under it, and the other tracks fold to thin lines with a small mark where each station was. Esc folds it back
  the same way (380 ms each way).
- **Hovering a node lights its arrows and its stations, and a station lights its node.**
- **A design with more columns than fit pans sideways,** with the tracks' names held at the left, and opens with
  where the work is in view. The contract stage's twelve epics are drawn this way (5 landed, 4 in flight, 3
  waiting); it has no blueprints here, so it is the graph alone.

For the phone: `B.contract(d, o)`; `o.at` is a column's key (`today`, `p:<epic>`, `now`, `f:<layer>`, `goal`) and
`o.here` is `B.hereOf(d)`, a map of epic to how many of its captures have happened. `B.sheet` takes `prog`, `here`
and `today`. New: `B.columns(d)`, `B.colOf`, `B.full`, `B.hereOf`; gone: `B.atOf`, `B.moments`, `B.stops`, `B.key`,
`view`. In `sheets.js` a region's `at` is which of its own epic's captures shows it; a sheet has `did`; a design
may have `iface`; `restyled` is `{ part, at }`. After drawing, the client must fit each station to its change and
draw the graph's arrows (`fitStations` and `wire` in the desk's `app.js`); both measure the page.

Weakest here: a station's close-up shows the first of a large change, not all of it; the graph band is tall when
several epics are in flight; a folded track's marks are small; arrows under a busy graph take reading.

### After his third review (Dec 4): the track is the progress, and many steps stay readable

Kept as it was before this: `alchemy-v17/`. What changed, and why:

- **Nothing on the slate describes the slate.** The counts in the head ("4 epics · 5 blueprints"), the line saying
  who writes a station's sentence, the sentence about the column shown, the captions about how a sheet is
  captured or why it is drawn only, "The newest is shown", each track's bar and "3 of 7 built", and a sheet's
  number are gone. What a mark means is under `?`, in the blueprint language, and nowhere else. A measure still
  says what it measures, because the figure cannot be read without it.
- **A track's line is its progress.** Solid as far as its last landed station, washed from there through what is
  being built, dashed after. A finished track is solid to the goal. A sheet nothing captures has a double line,
  explained only under `?`.
- **A close-up shows the change and little else.** Inside it, what that column's epics did not change is faint.
- **An epic's pane opens at that epic's column,** so "its share of the blueprints" shows what it changed, and not
  whatever is being built now.
- **Large pins are the small size on a sheet drawn under 0.8 of its size,** so they do not cover the words beside
  them; the title block still says which matter most.
- **Only the chosen column shows close-ups.** Every other station is its epic's number on the line, and a track
  with no station in the chosen column is one line high. Tracks are in order: what an epic in flight changes,
  then what is to come, then what is done. Ten tracks fit one screen with three of them tall (`big-tracks`).
- **Many steps are compressed by distance from now, and only as far as needed to fit.** Where every column fits,
  nothing changes. Where they do not: first, an epic away from now is its number and a short title, with the
  rest as its tip; then groups fold, the farthest from now first. The landings of one week are one group, with
  its dates, a count and its epics' numbers; the plan's layers after the next one are one group. A group opens
  when pressed and stays open until it is folded. The chosen column stands out of its group, whole, with the
  rest of the group folded on either side of it, so a landed design, whose work stands at its last landing,
  still folds. What still does not fit pans by whole columns, and the chosen column is brought into view. There is no fixed number of columns at
  which this starts: the test is the pane's width.
- **Arrows on a compressed slate** stand only into epics that have not landed, and to or from a folded group
  once; an arrow between two landed epics is drawn while either is pointed at. The arrows leaving one node share
  a lane.
- **A large design, invented:** "Three moons for Epsilon Eridani b" on Common Frame's field. Twenty epics (an
  interface epic first; nine landed over two weeks, two being built, three that can start, six waiting in two
  layers) and ten blueprints: a world, a code shape, two requests, a conversation, two command outputs (one a
  side effect), a config file, a schema, and a system map that nothing captures.
- **An address with a landing's column never chose it.** `+bp:at=p:<epic>` was cut at its second colon when the
  address was read, so it fell back to where the work is. Fixed in `parse()`.

For the phone: `B.view(cols, o)` gives what is shown of `B.columns(d)`: columns, and groups `{ k: 'group', key,
kind: 'past' | 'next', of: [columns] }`; `view.many` says it is compressed, `view.near` is the next layer, and
`view.opened` maps each column of a group he opened to the group's key; a group's key is its week's (or
`g:next`), and two folded groups share it when the chosen column stands between them. `o.unfold` is the list of groups he opened
and `o.w` the room in px, which is what decides the compression, so a phone's width compresses sooner. A past
column carries `when` and `inv`. `B.colOf(cols, at, only)` takes the epic whose pane it is.
`W.SHORT[epic]` is an epic's short title. `W.BP['cf-moons']` and the design
`cf-moons` on `W.FIELDS.commonframe` are new; it is no longer in `loose`. Sheets no longer carry `nolive`, and
only a measure carries `how`. Actions: `bpunfold:<key>`. The route takes `unfold=<key>|<key>`.

Weakest here: the graph band is tall when the next layer holds three whole nodes in a narrow column; with twenty
epics six colours repeat, so the number carries the identity and the colour only groups; a week with many
landings is still a wide group once opened; the arrows from a group say that something in it is waited on, and
which one only on hover.

### After his fourth review (Dec 4): two ends, shadows on the way, an epic in place, a road that scrolls

Kept as it was before this: `alchemy-v18/`. His words: "'The goal — not yet reached' is stupid. Both the beginning
and end need to be called out better and be more obviously clickable. All steps should have shadows on the way,
with the goal obvious, so we know what is currently building, what is built, and where we are going." "This still
has 'named: The conversation's...' on the bottom. Who is that for?" "Drilling into an epic gives a disjoint
left-golden-glow indentation." "'Not judged yet' is a super unhelpful status… each and every line we add to this is
A) not repetitive, B) reveals the maximum amount of information possible (especially relative to other events or
sequences), and C) is not repetitive." "'Landed' 'Landed' 'Landed (HERE)' are not useful status messages." "I like
the collapsing behavior but it should also just turn into a longer window that the user can mousewheel or arrow
through… with maybe little bubbles indicating stuff that's further down."

What changed, and why:

- **Today and the goal are pillars.** Each is one column from the top of the slate to its foot, held in place
  while everything between them scrolls: Today in stone at the left, the goal in chalk at the right, wider and
  brighter, with dashed chalk edges, which is the goal's ink everywhere else. At the head of each is a card that
  looks pressed-able (a raised card, a glass, a bright edge under the pointer) and the whole pillar is pressed.
  Down each pillar is every blueprint whole: as it is today, and, larger, as the goal draws it in the colours of
  the epics that add to it. So the goal is the largest thing on the slate and shows all of what is being built.
  Its card is its name, and once it is reached, the day. "Not reached" is gone.
- **Every station is a shadow.** A station used to be the epic's number on the line, and a picture only in the
  chosen column. Now wherever an epic changes a sheet the track carries the changed part of the sheet, small:
  solid in the epic's colour once landed, washed while it is built, a dashed ghost while it is to come. Reading a
  track left to right is today, what was built, what is being built, what is still a ghost, the goal.
- **State is in the marks, and words say only what a mark cannot.** Every line on the slate, in the pins and in
  an opened epic was read against that, and against "not repetitive" and "relative to other events":

  | where | was | now |
  |---|---|---|
  | a landed epic | "landed Dec 4" | "Dec 4 · 1 day after Android · put a band for each group over the inbox, and pins and billed seats on a new page". Where it stands among the landings is "first", "before <an earlier epic of the plan that had not landed>", "same day as …" or "N days after …". What it did is written to say what its title does not; the wireframe's sentences that only restated a title were rewritten |
  | an epic being built | "building" | what is being done to it now (and, until the fifth review, "4 of 10 proven") |
  | an epic that can start | "can start" | nothing; its outline says it |
  | an epic that waits | "waits on "<whole title>"" | "after Records and Web held card" |
  | a lost capture | "a capture is missing" | "its second batch kept no capture" |
  | the goal | "reached" / "not reached" | a count of pins that hold, until the fifth review took it away; now its name, and "reached Dec 5" |
  | Today | "as captured Nov 26" | "Nov 26" |
  | a column's head | TODAY, LANDED, NOW, NEXT, AFTER, THE GOAL, and a "here" tag | gone. The top edge is solid, white or dashed, and a white tick marks where the work is |
  | a folded group | "LANDED · Nov 23 – 27 · 4 landed", "AFTER · 2 layers · 6 waiting" | its dates, or "later", over its epics' numbers: filled is landed, outlined is not |
  | a pin | "not judged yet", "holds", "failed its last judging" | when it will be judged ("judged when ⑨ System map lands", "judged at the next batch of ④ Head"), or what stops it ("can't be judged: nothing captures this phone screen yet"), or since when it has held ("since ④'s third batch, Dec 5"), with where it failed before |
  | several pins of one sheet | the same words on each | said once over them: "All since ④'s third batch, Dec 5"; each pin keeps only its own |
  | a region's tip | "landed", "changed, not landed", "still to come" | the day it landed, "built so far, in a batch", "to come" |
  | a design's kicker with nothing in flight | "not building" | what is next: "next: Inbox band and Android" |
  | a design's bold opening | "3 of 4 parts landed.", "All 6 parts landed today." | nothing: the graph under it shows it |
  | a finished design's kicker | "landed" | when: "finished Dec 5" |
  | a landed epic whose pin failed | nothing | the pin, by name, as one line (a count of them, until the fifth review) |
  | a task in the engine's record | "done", "building", "waiting" on each of twelve | a tick, a lit row, plain |
  | an opened epic | a kicker "Building", "Landed as <tag>.", "Starts after …", "Part 3 of 12", "2 of 5", "Named: …" | none of them |

- **An epic opens in place.** The condensed design header, the "Part N of M" line, the list of parts and the
  epic's own page under them are gone, with their gold-edged indent. Pressing an epic's title grows its node where
  it stands in the graph, the same move as opening a track: its column widens to 400 px, the node holds the
  epic (title, what it is, Now, what is next), every other epic becomes a short node at less than half strength,
  the tracks it changes come first and the rest step back. Esc or its cross folds it. Pressing another epic
  swaps them. There is one page for a design now, at every depth.
- **The road is a window.** Folding by distance from now stays. What still does not fit no longer pans by whole
  columns under a cut edge: Today and the goal hold still and the road scrolls between them, by the wheel over
  the epic graph and by `←` `→`, which bring the column they choose into view. Under each end a bubble appears
  while columns are beyond that edge: how many epics are there by how they stand ("3 landed"; "2 building · 9 to
  come") and each one's number on its colour, filled, washed or outlined. Pressing it scrolls there. An end casts
  a shadow on what has scrolled under it. At the end of the road the wheel scrolls the page again, so the graph
  never traps the wheel.
- **"Named: …" is nowhere on a pane.** What a piece was first named, where that differs from its title, is in the
  tip of its "rename" control, in a design's, an epic's and a conversation's head alike.
- **A node's words run its whole width.** The number stands at the head of the title and the words wrap under
  it, so a 100 px column holds a title in three lines where it took five.

Fixed on the way: a pin on a sheet nothing captures showed a gold tick while its line said it was not judged (it
shows none now, and the goal does not count it); the head's "What is next" said it had not started while it was
being built; the slate's line overran its right edge by 2 px, which gave every slate a scroll bar.

For the phone:

- There is no separate epic page to port. `B.contract(d, o)` takes `o.only`, the epic opened in place, and
  `o.card`, the HTML its grown node holds (`panels.js` builds it: sigil, title, description, Now, what is next).
  On 412 px the grown node should be the full width of the road, with the other epics above and below it as
  short nodes, not beside it.
- The pillars are 96 and 160 px here. On a phone that is most of the screen. They need their own form: two
  narrow sticky edges that hold only each track's thumbnail, with the two cards in the graph's head; or the ends
  as the first and last stop of a horizontal swipe. Either way they must stay in view and stay pressable.
- The road scrolls by touch, sideways, and the bubbles are its only sign of what is beyond: make them thumb
  sized. `bubbles(slate)` in the desk's `app.js` fills them after layout from the nodes' classes; `bppan:-1|1`
  scrolls. `B.view(cols, o)` still decides the folding from `o.w`, so a phone folds sooner and scrolls more.
- A station is a shadow at every size: `.bst.shd` with `.g-set`, `.g-wash` or `.g-plan`, and `.bcrop.mini`
  fitted by `fitStations`. A phone's track is narrower; a shadow under about 60 px wide stops reading as the
  sheet and should fall back to the epic's number in the same three inks.
- The words: a node's line comes from `says(p)` in `graph` and a pin's from `judged()`, which returns `{ own,
  when }`; the title block says a shared `when` once (`.pwhen`). The phone should use both as they are, and must
  not add a state word beside a mark.
- Gone, and to be dropped from the phone's copies: the condensed design (`.cond`, `.dsec`/`.esec` split, `.drow`,
  `.sibb`, `.siblist`, action `sibs`), `.named`, `.pdoing`, the column heads (`.bct`, `.bend`, `.bend2`),
  `.bst.dot`, `VSAY`, `F.progOf`, `P.work`'s `at.sibs`. New: `.bendc`, `.bub`, `.bfold`, `.bn.grown`, `.bea`,
  `.bex`, `.bew`, `.btr.off`, `.btr.ends`, `.bnums`, `.pwhen`, `.under-l`, `.under-r`; `S.bp.pan` is the road's
  scroll and is forgotten when an epic opens or folds.

Weakest here:

- **A node away from the chosen column is 100 px wide,** and a landed epic's line (day, order, what it did) is
  five to seven lines of 11 px there. It reads, and it is tall. Round 9's four epics fit; a fifth would fold them
  to short nodes, whose lines are only in their tips.
- **The goal's card is only its name.** What the goal adds is the thumbnails under it. A design with no
  blueprints has nothing there.
- **A column cut by an end** at the far side of the window is shaded, and still half a word.
- **"Today" is dated** with the day it was captured, which for a design in flight is days ago. It is the name he
  uses; the date is the only sign that it means "before any epic".
- **The shadow of a small change is small.** A one-line change on a tall sheet is a thin bar in its epic's colour.
- **Arrows on a compressed slate** still cross a folded group on their way past it.

### After his fifth review (Dec 4): nothing counts, and the slate can have the whole window

Kept as it was before this: `alchemy-v19/`. His words: "'8 of 9 pins' — where did this come from and why and what
does it mean? More label cruft." And: "I agree this is too small. Why are we constraining it to the size it is?
Let's keep the current design which looks good but imagine giving it more space."

**Nothing counts.** A count that stands for a state is a label, and the marks already say it.

| where | was | now |
|---|---|---|
| the goal's card | "8 of 9 pins hold", "9 pins to hold", "7 epics to go", "reached Dec 5 · 10 of 11 pins hold" | its name. Once it is reached, "reached Dec 5" |
| an epic being built | "… · 4 of 10 proven" | what is being done to it |
| a landed epic with a pin that does not hold | "1 pin can't be judged", "1 pin failed" | a pin that failed names itself, in its own words, one line: "failed: A host that can't be read shows its name and no meters, never 0%". A pin that can't be judged says so on its sheet only |
| pins that share a line | "All 4 since …" | "All since …" |
| a region two epics changed | "Changed by 2 epics" | "Changed in turn", and their titles |
| a design's kicker with more than two epics next | "next: 3 epics" | their names |
| the engine's record, folded | "3 planner turns · 12 tasks" | "planner turns · tasks" |

Left as they were, because each is a value beside its own meter or a number he asked for: the two bars in an
opened epic's Now ("tasks 7 of 11", "proven 4 of 10"); the bubbles ("3 landed", "2 building · 9 to come"); "Let's
begin · starts all 4"; and, on the field, a plate's "3 of 4 landed" and Building now's rows. The field's are the
same kind of ratio as the goal's was. They are outside the overview and were not changed here; they are his call.

The "failed:" line is drawn where a pin is failing: round 9's head after its first batch (`ov-pin-failed`,
`full-pin-failed`), with the same pin crossed on its sheet (`bp-pin-failed`). By its third batch the pin holds, and
its sheet says both.

**The whole window** (as first drawn; the sixth review, below, replaced its header, its strip and its sizes by mode).
"Whole window" at the head of "Epics and blueprints", or `F`. The slate is not redrawn: the
same pillars, nodes, shadows, close-ups and tracks, laid out in the window's width instead of two thirds of it.

- **From beside the field,** the field fades and the pane widens over it. **From work,** the conversation narrows
  to a strip 250 px wide at the right: its seal, code, state and title, which are one button that opens it out
  again, over its composer, so he can still talk. Esc, or the button at the top left that names where he came
  from, puts it back. Esc still closes what was opened last first: a track, an epic, then the whole window.
- **What steers the design and its description step aside too,** so the slate starts under the top row.
- **The transition** moves each column of the graph and each cell of a track from the place it had to the one
  it has now, over the same 460 ms the pane takes; what is folded at one width and open at the other fades in.
- **What the width buys.** Round 9 at 1440: a landed epic's line runs two or three lines where it ran five to
  seven; the column where the work is, is 305 px where it was 190; all five tracks are in view where two were. At
  1920 by 1080 the column is 430 px. The three moons at 1440 show a week of landings open, each with its shadow
  on every track; at 1920 all twenty epics, none folded.
- **How.** The least widths decide what folds, and they are nearly the same as beside the field, so more room is
  more columns. A whole node needs 150 px here (100 beside the field), so a design shows whole nodes only where
  their lines have room. Spare room goes first to the two ends, up to a share of the width, then to the columns.
  A close-up may be 132 px tall and is only as tall as the change it shows. An opened drawing is a quarter
  larger.

For the phone: nothing here is for a phone, which has no width to give. Two things carry over. No count stands
for a state anywhere (`graph()`'s `broke(p)` is the only words about pins outside a sheet). And `SIZE` in
`blueprint.js` is now a table by mode (`side`, `full`), read through `view.z`; a phone should add its own row
there (`phone`) with its own least widths, and not fork `B.view`. `B.contract` takes `o.full`; the action is
`bpfull`, the address `+bp:full=1`; `P.talk` takes `o.strip`; `P.work`'s `at.work.full` is the name of what he
came from. New classes: `.bov.full`, `.talk.strip`, `.shead`, `.stt`, `.sopen`, `.backb`, `.bfail`; `--tl` on
`.bov` is the width of a track's name, which the stone pillar is held against.

Weakest here:

- **Beside the strip at 1440 the gain is smaller:** 1144 px, and a landed line runs three to five lines.
- **The strip is mostly empty.** Its seal, title and "Open" are at its top and its composer at its foot, with
  nothing between. What the conversation last said could stand there; it is not drawn.
- **Sending from the strip is not drawn,** as it is not in the conversation's own pane: the reply would arrive
  out of sight, and the strip's state ("working") is the only sign of it.
- **The twenty-epic design's short nodes do not widen at 1920:** the ends take the spare room first, and nine
  landed epics stay 84 px wide beside a 250 px goal.
- **A design with six whole columns** (hosts push) only just fits at 1440, at 150 px each: its lines run four.
- **The way in is one button and one key.** Nothing opens the slate wide by itself, so the first look at a
  design is still the small one.

### After his sixth review (Dec 5): the pane is the slate

Kept as it was before this: `alchemy-v20/`. His words: "'Full' view is good, but this window still has a ton of
dead space and I'm wondering why? … if the most important thing on this pane is the blueprint, why isn't it 100%
of the space, with the title and conversation on the blueprint itself, and maybe a separate button to show the
contract as a modal?" And then: "No, not the full view canvas. The 2/3 view too."

The dead space came from a pane laid out as a page: a header, a steered-by row, a description, a label, an alert,
then a slate as tall as its contents, then a record. Now, in every layout (beside the field, in work, the whole
window):

- **The pane is the slate.** The epic graph and the tracks run from the pane's top edge to its foot and from
  side to side. Nothing is stacked over them or under them.
- **The slate fills the height.** What the graph and the tracks do not need is shared among the tracks: three
  shares to a track with a close-up, whose close-up grows with it; two to each track when today or the goal is
  chosen; one to a thin track. Round 9's five tracks fill every layout. With more tracks than fit (the moons'
  ten) each keeps its least height and the slate scrolls.
- **What else the pane needs floats where the slate is empty by its structure.**
  - The **title card** stands in the slate's top left corner, over the head of the tracks' names, which nothing
    else uses: the way back, "Whole window" and close; plate and state; title; the steering conversation's seal
    and code as a chip. The description is its tip.
  - **"The contract"** is at the foot of the tracks' names, with Find and "?" where there is no field. It opens
    a card over the window with everything that used to stack above: the description, Steered by with Ask about
    this, and the record (decisions, start order, how, what no capture checks). The title's "rename" is there.
  - **A change outside the contract** floats over the foot of the road while it stands. The last track keeps
    that much of its foot clear, so on a slate that fits it covers nothing; on a longer slate it is its label,
    a red pill, until he presses it.
  - Nothing floats on the goal: it is the largest thing on the slate and stays whole.
- **The conversation, by layout.** Beside the field the card's chip opens it, as Steered by did. In work it
  keeps its own pane, the matched pair. In the whole window it floats: a chip under the goal's card (seal, code,
  state, title) that opens, on a press or on the first letter he types, into a panel over the slate's right
  edge. The slate never reflows for it. It replaces the 250 px strip.
- **An opened drawing is as large as the pane's width allows,** up to half as large again, and is centred.
- **Esc,** in order: the contract in words; the open conversation; an opened track; an opened epic; the whole
  window.
- **The slate's sizes follow the pane's width, not a mode.** Under 1180 px it is narrow; over, roomy. So beside
  the field at 1920 it has the roomy sizes without anything being pressed.

**Does the whole window still earn its place?** Recommended: keep it, as the same pane at full width and nothing
more. It is no longer a different view: one press widens the pane and one puts it back. What it buys is width
alone, and width is what the slate is short of: with the whole window at 1440 round 9's landed lines run two or
three lines (five to seven beside the field), the column where the work is, is 300 px (190), an opened drawing is
1.5 times its size (1.04), and the moons open a week of landings (none). Height it no longer buys, since every
layout now fills its height. The one thing that differs there is the conversation, which has no pane to keep and
so floats. If that is one behaviour too many, the alternative is to drop the whole window and let the divider
in work go further; I would not, because beside the field there is no divider and the field's third is the only
width to take.

Chosen against the brief, and easy to reverse: in the whole window the title card does not carry the steering
conversation's seal and code, because that conversation's chip, with the same seal and code, is on the same
screen under the goal. Everywhere else the card carries it.

For the phone: a phone's sheet window is already the whole screen, so the idea is one it has. What carries over:
`B.contract` now returns the slate alone, with no head and no record; it takes `o.corner` (what stands in the
top left corner) and `o.atGoal` (what stands under the goal's card), and its sizes come from `o.w` through
`SIZE` (`side`, `wide`). `B.record(d)` gives the record as a list, for whatever shows the contract in words.
`strayed` is `.strays` with a `pill` state the client sets. The opened drawing takes `o.zfit`. The client must
size the tracks to the pane after drawing (`fill` in the desk's `app.js`) and draw the arrows before that
(`wire`), since their lanes add to the graph's height. Gone: `.whead`, `.wbody`, `.phd`, `.dsec`, `.wh`,
`.wkmini`, `.brec`, `.bback`, `.bps > .sec`, the conversation strip (`o.strip`, `.talk.strip`), `SIZE.full`,
`.bov.full`. New: `.tcard`, `.tcs`, `.tcb`, `.cfoot`, `.cchip`, `.bcon`, `.bconc`, `.bareb`, `.strays`,
`.bov.wide`, `.btr.last`, actions `bptalk`, `bpcon`, `bpban`.

Weakest here:

- **A track's height is bound by its column's width.** A wide, short sheet (a page's header) is drawn at half
  size to fit a 190 to 430 px column, so when its track grows the close-up shows more of the sheet around the
  change, not a larger change. The height is filled, and it is filled with context.
- **With more tracks than fit, the slate scrolls under the card's corner and the foot,** and a name can stand
  half under "The contract". The moons do at every size but the whole window at 1920, where six of ten show.
- **The graph does not stay in view** when a long slate is scrolled; the columns' heads go with it.
- **The title card is narrow** (168 px of words beside the field): a long title runs three lines and a long
  state two.
- **A design with no blueprints** is a graph at the top of an otherwise empty pane.
- **The red card at two thirds** is four lines tall, and takes that much of the last track's foot.
- **Typing a letter to talk** shares the keyboard with `F`, `M` and the digits, which keep their meanings, so
  a sentence cannot begin with those.

### After his seventh review (Dec 5): the pane is the thing from the field, and two keys

Kept as it was before this: `alchemy-v21/`. His words: "I'm fine keeping the full view, but the default should be
the 2/3 view. I also think the color/styles here are not as good as they could be and there's too little
differentiation now that shows that this is a thing on the field. So the containing item should be more obvious.
I think the title in the upper left should move or be more obvious too … I want to get rid of most keyboard
shortcuts, they are kind of surprising … I find myself trying to type in chat boxes and instead triggering
annoying keyboard shortcuts."

**Two keys.** Esc closes or steps back, everywhere. The left and right arrows step the timeline, and only while
the timeline itself has the focus. Every other shortcut is gone: `/`, `?`, `F`, `M`, `[` `]`, the digits (scenes,
and a question's options), a code's letters, Space, Alt, `h`, `$`, `l`, Ctrl+Z, typing to talk in the whole
window, the arrows on the divider, and moving a piece by the arrow keys. Each was already a press, or is one now:
the field's three lenses, which were held keys, are three buttons at its bottom left (Machines, Spend, Detail),
pressed on and pressed off. No key fires while a text field has the focus; `keys.mjs` types a sentence beginning
with each of eighteen former keys into six fields and presses each in four layouts, and nothing changes. Two
things went with the keys and have no press: undoing a change after its toast has gone, and moving a piece
without a pointer.

**The pane is the thing from the field.** All four together:

- **Material.** The pane is a sheet of blueprint paper, ruled in squares, lying on the field's stone hexes with
  the field showing round its edges.
- **Frame.** The design's ring is the pane's frame: one segment for each epic, clockwise from the top left
  corner, in the epic's colour, numbered where it begins; solid once landed, a wash that is solid as far as its
  batches have got while it is built, a thin dashed line before. It is the plate's rim, opened out.
- **Unfolding.** Opening beside the field, the pane grows out of the plate where the plate stands, from the
  plate's hexagon to the sheet, and the beam stays on its edge. Closing folds it back into the plate.
- **Lift.** A deep shadow, and a 6 px margin of field all round.

**The title is a tab** on the pane's field-facing edge, in the pane's own paper, at the plate's height: plate
and state, title, the steering conversation's seal and code. The beam lands on it. The floating card is gone;
what was its top row (the way back, "Whole window", close) is the slate's top left corner. Where there is no
field (work, the whole window) the tab has no edge to stand out from and is tucked into that corner.

**Three papers,** on `compare.html`, each with round 9 beside the field, the plate unfolding, a track opened,
the goal chosen and all of it landed:

| | dark slate, refined | classic blueprint | drafting table |
|---|---|---|---|
| ground and lines | today's black slate; stone dimmer, chalk brighter | navy, ruled and lined in pale cyan | warm dark paper, cream ink |
| an epic's colour | six quieter colours; a wash on the graph, solid on a sheet | solid fills with dark words; orange, emerald, lilac, pink, amber, lime (none blue or cyan) | a coloured pencil: hatched close once landed, wide while built |
| readability | the best for words; nothing to relearn | words on a solid node read at once; the lines are clear | the weakest: a hatch under words costs them, and a hatched thumbnail reads as texture first |
| contrast, in Orrery's theme | its ground is nearest the field's, so the material says least | the strongest separation from the field and between today, goal and built; the loudest, and navy is new to the palette | warm against the cool field separates well; built and to-come differ only in how close the hatch is |

**Recommended: classic blueprint.** His complaint is that the pane does not read as a different thing from the
field, and it is the one paper that answers that by itself: a navy sheet on dark stone cannot be taken for the
field, and its solid fills make "what is built" the brightest thing on it, which is what the slate is for. Its
costs are that it is loud beside the field's own colours and brings a blue the palette does not have. The
refined slate is the safe choice and the easiest to read, and leans wholly on the frame, the tab and the lift to
say it is a thing. The drafting table has the most character and reads worst; I would not take it without
dropping the hatch under every word, at which point it is the slate in brown.

For the phone: nothing here is for a phone except the papers and the palette, which are shared.
`B.PAPERS` holds the six epic colours for each paper and `B.paper(name)` chooses one; the CSS for each is under
`.app[data-paper="…"]` in `blueprint.css`, and every line colour on the slate now comes from `--bp-today`,
`--bp-goal`, `--bp-ground`, `--bp-dark` and `--bp-edge`, so a paper is five variables and a palette.
`B.frame(d, w, h)` draws the ring as a frame; a phone's sheet could wear it the same way. The slate is focusable
(`tabindex="0"`). `P.tab(m, d, lay)` is the title; `P.work` no longer draws it beside the field. Gone:
`.tcard`, `summon`, `flyTo`, `stepwork`, `move`, `S.typed`, `S.move`, `SCENES`, every `<kbd>` but Esc's.
New: `.ptab`, `.ptabw`, `.bframe`, `.fr`, `.lensb`, `compare.html`, the address key `paper`, `?hold=<ms>`.

Weakest here:

- **The frame's segments are equal lengths,** one per epic, so with twenty epics each is short and its number
  small; and a segment says how far an epic is, not how much of the pane is its work.
- **The tab covers 150 px of the field** beside the pane, and the field's room is that much narrower.
- **In work and in the whole window the tab is not a tab:** it is the same content in the slate's corner,
  because there is no field-facing edge.
- **The unfold scales the whole pane,** so partway through its words are small and squeezed; it reads as
  growing out of the plate, not as paper unfolding.
- **Two actions lost their only route** when their keys went (above).
- **The arrows need the timeline focused,** and the only sign is a thin brass line round the slate.
- **The papers change the slate, not the conversation's pane or the field,** so with the classic paper the
  design is navy beside a conversation that is not.

### After his eighth review (Dec 5): the field's pieces, settled

Kept as it was before this: `alchemy-v22/`. His words: "Epics should always be drawn, with their symbol and color
noticeable. If they grow too small their hexes can grow artificially bigger. … the computation is right. And yes
about ordering around epics. … When zoomed out or zoomed in, the 'area' for each design should still appear and be
labeled for geographic memory. … I'm still fine with designs being circles that sit among raised hexes. Those hexes
can have a 'pop' color compared to the area background color, but otherwise should be identical. … Individual epics
and designs should both indicate their progress on the field in a standardized way, maybe a closing circle? And
indicate when they are being worked on, perhaps a pulse effect of some sort? … let's just do this all on dark slate
refined."

- **The paper is the dark slate, refined.** The classic and drafting papers, the switch (`+bp:paper=`), `?hold`
  and `compare.html` are gone.
- **The pane's frame is plain:** a thin line, the shadow and the lift. The segmented ring and its numbers are
  gone; the design's progress is the closing circle round the sigil on the title tab.
- **One progress mark:** a closing circle on every design and every part, and on the tab. It replaces the
  design's segmented rim, the six blueprint vessels round the plate, and the liquid that rose in a part.
- **One "being worked on" mark:** a pulse for each real event, which the prototype already had (a step, a batch,
  a landing). What was removed is everything that said "building" without an event: the standing glow and the
  bright ring. Between events a part cools, so a stall is still.
- **A part is its colour and its sigil,** in the blueprint's own three inks (dashed outline, wash, solid), and
  never smaller on the screen than can be told: parts, designs and seals have a least size.
- **A design's hexes are the same everywhere** and wear the pop of their area's colour; they no longer change
  with its state.
- **Rods are neutral metal,** not the state's colour and not the area's.
- **Parts stand round the plate.** The start-order computation is unchanged. Parts that start after nothing are
  arrayed round the plate, right and left by turns; dependents stand a step further out in the direction of what
  they start after; rods run straight. The suite now works out the direct start-order edges from the data and
  asserts the field's rods, the graph's arrows and the timeline's layers are exactly those. Writing that check
  showed the graph had been drawing every "starts after" the data lists, implied ones too; it draws the direct
  ones now, as the field does.
- **Every design has an area,** tinted and edged, inside its cluster's, and named at every zoom: by its title
  near, by two or three words far off.
- **Ctrl+Z is back,** and never fires in a text field.
- **Dragging.** His words: "dragging conversations should work. It shouldn't drag the whole field-area, which
  should be possible only from the title of the field-area." What was wrong: pieces could be moved only on the
  plain field. In every other scene (every `mid/…` address he was given) nothing moved, and a drag on a seal
  panned the whole field. Pieces now move wherever the field is not a replay. A seal carries its conversation and
  what it steers, never its cluster. A cluster is picked up by its name alone, which is drawn as a handle and
  lifts; its menu moves it a step at a time without a pointer. A design can be picked up by its title as well as
  its plate. The stone pans, inside an area as outside.

Decided here, and his to overrule: **a design whose parts have all landed still folds them into itself.** "Always
drawn" is taken to be about zoom. Unfolding every landed design would put some three hundred more hexes on the
hundred-design field.

For the phone: `F.done(x)` is how far a part or a design is (0 to 1) and `F.ring(f, r)` draws the closing circle;
`F.area(d)` is the area's short name; a design's area is an item `{ t: 'cells', cls: 'area' }`; a rod item
carries `from`. `F.rim`, `B.lugs`, `B.share`, `B.frame`, `B.PAPERS` and `B.paper` are gone. The layout is in
`grow()` in `field.js`: `p.rel` is still a cell relative to the plate, and `p.ways` is one straight run. The
least sizes are `LEAST` in `view.js`; a phone, which is always far off, needs them more than the desk does. The
server would have to send a short area name with each design's title.

Weakest here:

- **With a hundred designs in view most areas have no name.** There is not the room: a name is written only
  where it lies clear, and the rest come back as he moves nearer.
- **The short names are the heads of titles** ("EVERY EPIC HAS", "A JUDGE SEES") and read badly; a model should
  write them.
- **Straight rods cross.** On the twenty-epic design the outer tiers' rods cross each other and pass under
  other parts; the old lanes, which bent round them, are gone.
- **One root means one direction.** Most designs have a single epic that starts after nothing, so their parts
  still run to the right; "round the plate" shows only where there are two or more.
- **Dashed rods are heavy** near to: a dark backing under a dashed line reads as a chain.
- **Landed designs fold their parts** (above).

### After his ninth review (Dec 5 and 6): near final

Kept as it was before this: `alchemy-v23/`.

- **Areas hold still when something is selected.** A cluster, a design's area and a cluster's name keep their
  colour and strength; only pieces and words outside the lineage step back.
- **One title block, which moves with the layout.** Beside the field it is the tab on the pane's field-facing
  edge, where the beam lands, and now carries close and "Whole window" too. In work and in the whole window it
  is docked in the slate's corner and brings the field with it: a live picture of the place the design stands.
  The picture is not a second drawing: the field's own stage is seated in that box with its camera on the design
  (`seat` and `cropCam` in `app.js`), so it cannot drift from the field, and a pulse shows in it. It is the way
  back to the field. The tracks' names' column widens to 204 px to hold it. The controls corner, the step arrows
  and Play are gone.
- **"Today" is "Start · ‹date›",** the capture before the first epic, which is what it always was. No glass.
- **The goal's head is ordinary type.** The dashed chalk pillar carries the emphasis. No glass.
- **The lenses reach every piece.** Machines: an epic says where it runs or ran, a design wears a ring split
  by machine and says the split, a conversation says its host. Spend: an epic's own cost, a design's sum, a
  conversation's; tokens on a subscription, dollars on a billed account (Savecraft's is billed here). Both are
  also at the foot of a slate, where they write under each epic in the graph. The engine records a step's host,
  not an epic's, and no cost per epic; every landed epic's host and every figure is invented.
- **Progress traces the shape's own outline:** round a hexagon's six sides for an epic, in its own colour;
  round the circle for a design, each epic's share in that epic's colour. The gold arc and the separate circle
  round a hex are gone, so a part's edge is no longer its state: its fill is (tint, wash, solid).
- **The knot sits on its cord,** found each frame in `view.js` as the point of the curve that is the drawn
  circle's radius from its end. The cord runs on into the plate. The knot is not a handle; untying is in the
  design's menu. The machine letter on a seal or a part shows only under the Machines lens.

Fixed on the way: the slate was laid out while its pane's width was still animating, so a banner measured at
the old width could end over the last track after entering work; it is laid out at the final width now.

For the phone: the docked block's picture needs the field's stage to be movable into a box; on a phone, where
a sheet is always full screen, the same picture is the natural way back to the field. `F.trace(x, r)` replaces
`F.ring`; `F.hostOf(p)`, `F.costOf(x)`, `F.costSays(n, m)` and `F.split(d)` are what the lenses read;
`W.BILLED` lists the projects billed in dollars. A knot item carries `on` (its cord) and no place of its own.
`B.contract` takes `o.dock`, `o.lens` and `o.model`. Gone: the scrub controls (`.tctl`, `bpplay`, `S.playing`),
`.tc1`, the knot's drag, `.corona`. The server would have to send, per epic, the host of its steps and its
cost in tokens or dollars.

Weakest here:

- **The picture of the field is small** (188 by 86 px). It shows round 9 whole; of the twenty-epic design it
  shows the plate and its nearest four epics, and nothing says the rest is off its edge.
- **Beside the field the slate's top left corner is empty** now that the controls are gone: 130 by 200 px over
  the tracks' names.
- **The docked block and the foot together take the names' column,** and with ten tracks the foot's two rows
  of buttons cover a track's name until he scrolls.
- **A design's progress in many colours** reads as a pie of who did what; how far the whole is, is the length
  of the gap.
- **Under a lens a node's line replaces what the epic did,** so the two cannot be read together.
- **Hosts and costs are invented,** and a landed epic that ran on two machines is drawn as one.

### After his tenth review (Dec 7): a seal moves alone, cords on top, one progress colour

Kept as it was before this: `alchemy-v24/`.

- **A seal moves alone.** His words: "I cannot move a conversation by itself, it moves all its designs/epics
  too. That's wrong." Dragging a seal moves that conversation and nothing else; the designs it steers stay, and
  its cords stretch after it. This overrides the rule, held since the sixth version, that a seal carries its
  lineage. Filing a conversation into a cluster from the cluster's menu moves it alone too. Moving a whole group
  is the cluster's name's job. (There is no keyboard move and no Move item on a seal's menu to change: both went
  with the keys.)
- **Cords are drawn over what they cross.** He saw a cord pass under a plate's hex in Firefox. It was not
  Firefox: cords were the first things painted on the field, under every piece, so the last stretch of every
  cord ran under its own design's raised hexes in every browser (`cord-before-firefox`). Chromium showed the
  same. Cords are now painted after the pieces, from the seal's edge to the design's circle, where the knot is,
  so they cover the hexes and nothing of a cord lies over a seal's face or a design's. Verified in a stock
  Firefox 160, driven over WebDriver BiDi (`firefox.mjs`; Playwright's own Firefox is not installed here), on
  thirteen scenes, and by a check in both browsers that nothing is painted over a cord between its ends.
- **Progress is one colour.** His words: "The epic ring being multicolored is confusing." Every progress
  outline, on a part, a design and the title block, is the same chalk white over the dim track. An epic's own
  colour is its fill and its number, and never how far it is.
- **The slate's top left corner, beside the field, says where the design stands,** in up to three lines:
  Now, Next, Would bring it to you. Three ways of writing them are drawn, to compare:

  | | Now | Next | cost |
  |---|---|---|---|
  | `corner-lines` (drawn by default; recommended) | who is on each epic in flight, where, since when | the stages it still has to pass | reads as a sentence; three or four short lines per epic in a 130 px column |
  | `corner-stages` | each epic's six stages, the one it is in lit, and its age | (the unlit stages are what is next) | the most compact, and a mark with no words until he learns it |
  | `corner-step` (the coordinator's wording, taken literally) | the step itself | the epics that can start, by name | both are already on the timeline: the step under the node's title, the names in the next column |

  The brief gave the third as its example and asked that no line repeat the timeline; the two cannot both be
  had, so the default follows the rule and the literal reading is there to look at.

For the phone: `carriedBy` in the desk's `app.js` is the one place that says what moves with what. A cord item
may carry `loose` (it ends at a place, not a design); the view trims every other cord to its seal's edge and its
design's circle (`span` in `view.js`). `--a-progress` is progress's colour. `P.work`'s `at.corner` picks the
corner's wording, for the wireframe only.

Weakest here:

- **A seal moved far from its designs leaves long cords across the field,** and its cluster stretches or
  splits to follow, since clusters are made by nearness.
- **The corner's lines are for a design with something in flight.** A proposal, a design that has not started
  and a finished one leave it empty.
- **In a 130 px column each line wraps to two or three.** With two epics in flight (`corner-lines-moons`) the
  corner is full.
- **Progress in chalk white is the colour of the goal's chalk and of a "now" node's ring,** so white means three
  nearby things.
- **Firefox was shot at rest and through three gestures, not through the whole suite:** 13 scenes against
  Chromium's 430.

### After his second review (Dec 4), superseded by the sections above


"The relationship between different blueprints and the blueprint window is entirely unclear… Blueprints are
INCREDIBLY important: they record both how the epic has gone and what we plan to do. We have to somehow show more
about what blueprints are done and which are upcoming, and a timeline of work through the design."

A design's blueprints now open as **all of them at every step**, and one sheet is opened from there. Two layouts are
drawn for him to compare, switched by two buttons in the header that exist only in this wireframe (`bp:view=a`,
`bp:view=b`).

- **A, the grid (recommended by the main conversation).** The design's steps run across the top: Today, each epic
  with its sentence, the goal. Under them is one row for each blueprint, with the sheet as it stands at each
  step. A row read across is how one blueprint fills; a column read down is what one epic did across the design.
  A step is pressed to move every row to that moment; a cell opens that sheet at that moment; Esc comes back.
- **B, the story.** The steps run down the page, with a white line where the work has reached: done above it,
  planned below. Each step shows only the sheets that epic changes, each as it stands when the epic is done, with
  how much it adds. Today and the goal show every sheet. It reads as a log of the work; it is taller, and a
  blueprint's whole history is not on one line.
- **An opened sheet** keeps the design's steps over it, without thumbnails, so the drawing starts higher, and a
  row of tabs for its sibling sheets. "All blueprints" and Esc go back.
- **The legend is gone from the sheets.** The blueprint language is one reference under `?`: every ink, mark, pin
  and step, with a worked example drawn by the same code. `BLUEPRINT-RULES.md` gives the drafting model the same
  reference (`B.LANGUAGE`, `W.BP_EXAMPLE`).
- **A bug: the arrow keys took two presses a step.** They moved one capture at a time, and an epic with a passed
  batch and a landing is two captures, so the first press changed the moment and nothing he could see. They now
  move one step: a landed epic's landing, a building epic's latest batch, an epic to come's plan. Play walks the
  same stops.

For the phone: `B.contract` takes `open` and `view`; new `B.stops`, `B.stopOf`, `B.language`; actions `bpcell`,
`bpclose`, `bpview`; `bpstep` moves a step; classes `.bov`, `.bgrid`, `.bl`, `.bc`, `.bstory`, `.bsr`, `.bsc`,
`.bhere`, `.bback`, `.blang`; `.bleg` and the timeline's thumbnails on an opened sheet are gone; `sheets.js` has
`W.BP_EXAMPLE` and `W.BP['bp-example']`.

### Decided here

- **An ordinary day in the two new fields is part built.** The planet, the flight and the link-code fix each stand
  with one part being built, so the field shows them alive; `#planet`, `#flight` and `#ato` show each as it was
  proposed.
- **A scene belongs to its project.** `#planet` opens in Common Frame's field without saying so, and the address
  gains `p:commonframe/` once he moves.
- **A code is a project's own.** Vulcan steers Savecraft's fix; orrery's field may use Vulcan too.
- **Reorganize is on orrery's field only,** where its proposals are drawn. "Since you last looked" is each
  project's own.
- **A part's number and colour follow the order its work arrives,** which is the order of the frames. For a
  proposal that is start order. The parts key says so. Before, round 9's parts were coloured in start order and
  its captures ran in another, so the frames would have counted 1, 2, 4, 3.
- **The same moments stand on every sheet of a design,** so changing sheet keeps the moment, and a part that adds
  nothing to a sheet still has its frame there, quieter, saying "nothing here".
- **With no moment chosen, a design stands where its work has reached; a proposal, and a design nothing has been
  built of, at its goal.** A proposal at "today" would open on an empty sheet.
- **At a past or present moment the unreached goal is chalk, with no part named.** Only a moment past where the
  work has reached draws a part's share ahead of it. So "now" never claims who will do what; the future does.
- **A pin shows no verdict later than where the work has reached.** Looking ahead never invents a ruling.
- **The folio's tabs lost their thumbnails.** The frames are the thumbnails, and two rows of them pushed the sheet
  further down.
- **Tabs sit at a region's lower left,** clear of the pins, which stand on corners at the right.
- **A row keeps its place when it isn't drawn** (a call, a line of text), so a pin stays on the thing it is about
  at every moment.
- **Hookshot's measure and the login gate are gone.** Flight and Savecraft are the measure and the scenario now.
  The goal nothing shows is the planet's "It should feel lonely out there".
- **Digits no longer pick a layer.** `←` and `→` step the timeline; digits are the wireframe's scene keys again.

### Weakest points

- **The sheet starts lower.** The timeline is about 150 px tall. In work at 1440 by 900 a proposal's sheet begins
  near 640 px, so the first screen is the timeline and the top of the drawing. The frames could fold to the rail
  alone once he knows a design; that is not drawn.
- **Two steps and a sentence each make the timeline taller.** With the sentence a step is four or five lines; the
  timeline is about 200 px, and the sheet starts lower still.
- **The check is drawn for one sheet,** and its first draft is staged from a real mistake of mine.
- **The phone has not taken this.** `../alchemy-mobile/` still holds its own earlier copies of `blueprint.js`,
  `sheets.js` and `blueprint.css`, with the Before / Blueprint / Now switch and its old examples, and works as it
  did. What it must change to take the new files is listed under "Shared data". A timeline for a 412 px screen
  needs designing: six frames don't fit, and its sheet window is built around the old switch.
- **Frames are small.** At two thirds a frame's thumbnail is about 130 by 38 px: it reads as how full the sheet
  is, not as the drawing. Text sheets read as bars.
- **Tabs crowd dense sheets.** On the web header every region has a number at its lower left, between two rows.
- **The world sheet is a diagram, not the planet.** How it looks from orbit is a still for his eye, and that still
  is not drawn here.
- **The planet, every measured figure and the Savecraft flaw are invented,** and so is everything else on the two
  new fields (the landed designs, the designs with no conversation, the clusters' names). What is real under each
  is listed below. The cards of nix-config, gambit, Hookshot and mirror still have no field.
- Pins are still placed by hand, and the pair of pictures for a restyled sheet is still two empty frames.

### Real and invented, in the four new contracts

- **The planet.** Real: what a planet is in Common Frame's code (a row in `World.cs` with a name, a gravitational
  parameter, an `Orbit` and a `BodyAppearance` of kind, radius and seed); the four feature kinds and their
  relations (`betweenPlates`, `drainsInto`); what Bosun's bodies and features tools return; scripted Bosun turns
  under `gameplay/`; the ring where the aether begins; D21's naming rule and that Bosun says "Captain"; D14's rule
  that no model decides at runtime. Invented: Epsilon Eridani f and everything about it; `planets_hash` as a
  script expectation; the new script's name.
- **Flight.** Real: the backdrop showcase's profile flies named legs (Orion to Carina is one) and reports
  `frame_ms_p99_flight` and `pair_mean_abs_diff`; it runs on gnomon; `ClipmapBudgetVoxels` exists. Invented: every
  figure, the four parts and `DustMarchScale`.
- **Savecraft.** Real, from `worker/src`: a daemon registers with no login and gets a six-digit link code good for
  20 minutes; a signed-in account that posts the code to `/api/v1/source/link` becomes the source's owner at once;
  saves pushed before linking are then handed to that account; the two probes listed as already failing (stub
  login outside development, a token with no expiry) are guards the code has. Invented: that nothing limits the
  tries, every probe, and the three parts. The repository says development there has stopped.
- **Host capacity.** Real: its three contracts, their order and tags; every pin restates a requirement of
  `host-admission` or its neighbours; the three things that won't be built are lines of its R3 (no refusal, no
  count of tries, no fixed headroom); the slice's name and weight; the 5 s sample. Invented: batch counts, the
  queue's two rows, wire names in the Pools answer, the `shared_by` column.

## The thirteenth version: three layouts, and contracts as blueprints

The owner: "The 1/3 contract/epic look is not great… At lower sizes it's very hard to distinguish. I actually
wonder if it's just not worth seeing the field anyway, like seeing it in the middle is nice visually but actually
seems redundant or not useful." He agreed to drop the field between two panes.

**1. Three layouts and no others.** The field. One pane and the field: a design, a part or a conversation at two
thirds, with the beam and the lit lineage as before. Work: a piece and the conversation that steers it at 60 / 40
with a divider he drags, and no field. In work the project card's minimap stands in the piece's top corner with
the open lineage lit and the open pieces ringed; a click on it, or Esc, goes back to the field with the camera on
the piece. The needs-you band crosses the top of the whole window.

**2. No unmatched pair.** A piece and a conversation are open together only when that conversation steers the
piece. Opening a piece the open conversation doesn't steer switches the pair to the piece and its own conversation
(or the piece alone if nothing steers it). Opening a conversation that doesn't steer the open piece closes the
piece. Each switch leaves a one-line toast, "Closed: <title>", with Undo. Matching, "Open X instead", the grey
Steered by, the lit marks and the bridge through the field are removed; Steered by and Steers are plain links.

**3. A peek.** A piece named in another conversation's transcript is looked at from its chip: a small card to read
and put away. It never opens a second pane.

**4. Contracts are blueprints.** The blueprint designer's fork is folded in as the content of the design's and the
part's pane: the folio of sheets, Before / Blueprint / Now, pins with a title block, the three families (a shape, a
measure, a scenario), what won't be built under a red hatch, the Held strip, fill by part, forming and revising,
the proposal, and the plate's vessels on the field. What it replaces is gone: the contract in sentences, the
requirement tiles, the parchment picture, and the proposal's bullets.

### Decided here

- **In work the field's corner controls move into the piece's top row:** the minimap at the left, Find and "?"
  beside the pane's close. Reorganize, the project switcher and Building now are the field's and are one Esc
  away. A work layout with field controls floating over two panes would have covered content on both.
- **Esc in work goes back to the field** (after it has closed whatever was opened last). A pane's own close
  closes that side only, and the other stands beside the field again.
- **The divider keeps the piece at 42% of the window or more and the conversation at 480 px or more,** returns to
  60 / 40 on a double click, and moves with the arrow keys. 480 px is the width the conversation's head was
  drawn to wrap at; narrower, its buttons ran into its own words. The split he set is kept from one pair to the next. Swapping the sides is not drawn.
- **The piece wins a disagreement.** A link to a piece with a conversation that doesn't steer it opens the piece
  with its own conversation.
- **Undo of a switch opens exactly what was open,** by going back to that address.
- **The peek card has no "open" on it.** He asked for read and dismiss. To go to the piece he uses Find or the
  field, and the switch rule applies.
- **A chip for a piece this conversation steers still opens it,** at the left, in work. Only a part or a design
  another conversation steers is looked at.
- **The design's own list of parts is the blueprints' key:** each part's mark in its colour, its title, and on one
  line how it stands and its description. It is headed "N parts". The fork's "Its parts" label is gone, and so is
  its row of titled chips in the condensed header, which ran to four rows: the header keeps "Part N of M · All N
  parts" and the list that folds open, now with each part's mark in its colour.
- **A part's mark is tinted wherever its design's blueprints are in view** (the key, the list of parts, a peek),
  and keeps its state's plain look in Building now and in sentences, where no sheet is beside it to key.
- **A design with no blueprints says so** in its pane. Only round 9 and hosts push have them, and the two that
  stand in their own scenes.
- **In work the design's plate and title are in the top row,** beside the minimap, and stay there as the design
  scrolls. Beside the field they head the pane as before.
- **Help in work stacks its sections** (work, the part, the blueprints, the conversation) and scrolls.
- **The conversation's head at 40% of 1440 is the narrow head** (576 px): it wraps and drops nothing. Dragged
  past 620 px it is the wide one.

### Fixed on the way

- A conversation opened by a direct link came up with its head folded: the transcript's own reflow as fonts
  arrived was read as his scroll. A scroll the page makes no longer folds anything.
- The fork's Held chips and the help's key rows shared a class name, which broke the key rows in help.
- Dead styles for rows that no longer exist were removed.

### Weakest points

- **The sheet starts about half way down.** In work at 1440 by 900, round 9's first sheet begins 505 px down and
  hosts push's, with six parts and seven sheets, 565 px down. Steered by, the description, the parts and the
  folio stand above it. Putting the design's title in the top row in work, and letting seven tabs share one row,
  took 70 and 185 px off; the fork had the same weakness and noted it.
- **Blueprints are drawn for two real designs.** Every other design's pane has a line where they would be.
- **A folded conversation head at 40% cuts a long title** with an ellipsis.
- **The toast in work lies over the foot of the piece's side** while it shows.
- **The minimap is 84 by 56.** The lineage reads as a few dots and two rings; it says where, not what.
- **Pins are placed by hand** in `sheets.js`. A model would have to place them clear of each other.
- **The proposal's first revision says "load and memory",** which are round 9's real words; the revision after his
  words on pin 1 is the four meters.
- The phone's side of work, the switch rule and the peek is the phone designer's; the shared files are in step.

### The rules

1. **A sheet is one artifact, drawn from regions.** A capture gives the engine an outline: one region to a line, each
   with a stable key. So every sheet here is a list of keyed regions and nothing is drawn from pixels. A region is a
   box on a page, a line of text, one call, one beat of a fault, one step of a measure or one path of a scenario.
2. **Each layer has its own ink.** A drafting sheet is a black slate ruled in squares, which nothing else in the
   product has, so a picture of the future cannot be taken for live interface.

   | ink | means |
   |---|---|
   | stone, thin and dim | what is there today. Dotted, struck and tagged when a part will take it away |
   | chalk, dashed, no fill | the goal: what will be and nothing has reached |
   | a part's colour, filled | that part built this region. A wash while the part is being built; solid once it lands |
   | a part's colour, hatched | that part hasn't started, and this is what it will add |
   | red | outside the contract: a hatch over what won't be built, and the mark for a change nobody asked for |

   Grey dots are a region that differs between two captures of the same commit: it "varies" and is never given to
   a part.
3. **A sheet is a timeline.** Today at the left, the goal at the right, a frame for each part between, in the
   order its work arrives. He stands at one moment and the sheet shows it (the fourteenth version, above).
4. **A criterion is a pin.** A numbered balloon stands on the region it is about. The two or three that matter most
   are large, and their words lead the title block under the sheet in large type. The rest are small and say theirs in
   small type. There is no table. A pin turns gold with a tick when a judge says it holds, is dashed with a cross
   when its last judging failed, and dotted with a question mark when the judge could not tell.
5. **A part has one colour and one number, and is never a colour alone.** Six pigments in the order work arrives
   (azurite, malachite, tyrian, madder, chartreuse, turquoise), clear of quicksilver, gold, peach, verdigris, chalk
   and red; from the seventh part they come round again, stippled. Wherever a part's colour is used its number is
   on it and its title is in reach: in the parts key, on its frame of the timeline, under each step of a measure,
   on each sealed path, and on the field under its cell.
6. **What won't be built is drawn, and said in red.** The thing is drawn as it would have looked, under a red hatch,
   with "Won't be built" and the plain reason beside it, and under that how it is checked: not seen in the captured
   runs; a word that is in no captured state; or "unchecked", with a dashed edge, where nothing can check it. The
   hatch stays red either way: it is what he decided, and the grey words are only how far the engine can stand
   behind it. A whole area left alone ("no server, proto or store change") is a line of the record, under How.
7. **Everything else is held as it is.** One calm strip counts the captures that must read the same after every part:
   other pages, command outputs, tables, requests. It is a count, never a drawing. What no capture reaches is listed
   there in grey as "not held by any capture".
8. **A side effect is a blueprint.** A changed log line, a new field, a migration: the model proposes each as its own
   sheet, marked "side effect", with a ghost and a target. He accepts it with the rest.
9. **A change outside every blueprint is red, and needs no judge.** It appears once, on the Held strip, naming what
   changed and the part that changed it, with two actions the engine carries out: hand it to the planner to put back,
   or keep it, which makes it a side-effect sheet.
10. **Every goal has something to show it is done.** A shape to capture, a number to measure, or a scenario to run. A
    goal with none is a sheet with a question, and the proposal cannot be begun while it stands; its button says why.
    The conversation offers what it could capture, measure or run, or to leave the goal out.
11. **Accepting starts everything.** The proposal is the blueprints, with "Let's begin" fixed at the foot of the pane.
12. **The record is one press down.** Decisions with who made them, start order, and limits on how ("no new
    dependency") are a short text layer under the sheets. Nothing in it is needed to accept.


### The kinds of sheet

Three families. Each is drawn in the field's language on the same ground with the same inks.

**A shape to capture**

| kind | drawn as | a region is |
|---|---|---|
| web page | boxes at their places, with the page's own words | an outline node |
| phone screen | the same inside a phone's frame | an outline node |
| terminal screen | lines of mono text in a dark frame | a line |
| command output | lines, `+` for what comes, `−` and struck for what goes | a line |
| request and answer | the request and the answer as wire text | a field path |
| who calls whom | lanes, and calls in order | one call |
| a fault, step by step | lanes with the fault in the first; steps, not seconds | one beat |
| config | the file's lines | a key path |
| schema | tables and columns | a table or a column |
| code shape | exported signatures | a symbol |

**A number to measure.** One axis. The ghost is today's spread on a fixed scene, as a small histogram and a dotted
line. The blueprint is a dashed band on the same axis. Each part is one step toward the band, measured at its tip, in
its colour and under its title, with a whisker for the spread of its repeated runs. A step smaller than its spread is
dashed grey, says "within noise" and "credited to no one", and does not move the line. A step backward is verdigris
and hatched, and says "a step back". A part not measured yet is a dashed outline reaching to the band. The scene, the
length judged and the number of runs are written under the sheet's name.

**A scenario to run.** A small map of what talks to what, inside its lines of trust. Each way in, and each place a
secret leaks, is a path with a scripted probe. The ghost is every probe that gets through today. The blueprint is a
dashed barrier across each. When a part's tip makes a probe fail, the barrier is drawn in that part's colour and the
node says "sealed: the probe fails" and by which part. A threat with no probe is grey and says "unchecked: nothing
probes it"; it is never sealed.


### What the engine can and cannot do, drawn honestly

From the engineering note on what a capture can and cannot give the engine. Each case below is drawn.

| case | how it is drawn | frame |
|---|---|---|
| the capture cannot run on the old code | a note on the sheet: "Today is drawn, not captured", and "drawn" on the Today frame | `bp-fault`, `backend-burst` |
| nothing in the project captures this kind yet (phone, terminal; later: traces, requests) | "Drawn target… It is never shown as built; its pins are still judged." Every part's share stays a plan, and its tab says "drawn only" | `bp-phone`, `bp-tui` |
| two parts changed one region | the newest value under stripes of both colours, and both titles in order in the title block | `bp-web` |
| the release resolved a conflict there | the same, ending "The release merged them." | `bp-api` |
| a region differs between two captures of the base | grey dots, "varies between captures" | `bp-cli` |
| style changed and the outline did not | "Restyled by <part>… looks aren't judged", and a pair of pictures for his eye | `bp-restyled` |
| a landing with no capture kept | a dashed pip on the part's frame; shown, the sentence says why, and the sheet is as the last capture left it | `tl-gap` |
| the capture command changed | a broken pip; "Earlier steps don't compare" | `tl-recut` |
| a pin not judged, or judged "could not tell" | "not judged yet", or a dotted pin | `bp-pour-done`, `tl-gap` |
| a region changed but its pin not yet ruled on | the region is filled; the pin stays a brass outline. Filled never means "matches" | `bp-pour-done` |
| what no capture reaches | "unchecked" in grey: under a won't-build, on an unprobed threat, and "not held by any capture" on the strip | `bp-wont-phone`, `ato`, `bp-stray` |

Blueprints belong to the design: web-head and web-inbox both fill "Inbox bands and the accounts page". A pin is a
requirement, a sheet and a region key; when a revision moves its region the pin shows "moved".


### Decisions the blueprint designer took, kept here

- **Leaders were tried and dropped.** Lines from each large pin to its words crossed each other and broke where
  the pane was narrow. The words now stand in a title block under the sheet, in the order of importance, at full size at
  every scale; the number ties them to the balloon. This is the parts list of an engineering drawing.
- **Pins and their words never scale.** A sheet is drawn at its own width and scaled to its room, so in a narrow
  pane and on the phone its own words are too small to read. Pins, the title block and "Won't be built" stay full
  size, and "Full size" shows the sheet at 1:1 to drag.
- **A proposal puts its blueprints before its parts.** The parts stand after the sheet, over the button that starts
  them. Once building, the parts key comes first, because the colours need it.
- **Filled is not judged.** Colour says a part changed a region. Only a pin says whether it is right. The first
  version of the engine can promise the first and not the second.
- **Peach is not used.** Nothing in a blueprint needs him as an emergency. A change outside the contract is red on the
  Held strip and waits for him calmly.
- **The folio is tabs with a cropped thumbnail and the sheet's whole name.** `[` and `]` move between sheets.


### Real and invented, in the blueprints

Real: both Orrery designs, their parts, start order, tags and dates up to Dec 3; every pin's words restate a real
requirement of `accounts-round9-*` or `host-*`; the phone's hidden meters and "no list price" are round 9's real
exclusions; the `--listen` flag kept for old units is `host-engine-work`'s rejected option; `orrery pools` output is
from the running daemon.

Invented, marked † where drawn: everything after Dec 3; batch counts and verdicts; what strayed; the log line; the
terminal screen; wire names in the request; the code shape's signatures; held counts for requests.

## The twelfth version: no part as a mark alone

The owner on the condensed header: "The header isn't good. 'Its parts' is redundant and duplicative. The epic
icons are confusing, we should always include title and a description when possible next to the icon."

- **The header's row of marks is gone, and the label with it.** The condensed design is now two lines: the design
  (plate, state, title, how much has landed), and "Part N of M, in start order · All M parts". The second line
  folds open a list of the design's parts over the part: one row each with its mark, title, state and one-line
  description. Picking a row swaps the part under the header. The header is the same height for four parts and
  for twelve.
- **A list was chosen over Previous and Next.** In a design of twelve he more often wants a named part than the
  neighbour, start order is a tree and not a line, and two buttons with titles would have widened the header at
  a third. The list costs one more click than a row of marks did and names everything.
- **The rule, everywhere on the desk:** a part's mark stands with its title, and with its description where
  there is room. What changed to meet it:
  - a design's own list of parts gained each part's description, and its heading counts them ("12 parts") in
    place of "Its parts";
  - a proposal's parts carry their marks in place of numbers;
  - a design's tip lost its row of state squares; its first line already says "3 building · 1 stalled · 5 of 12
    landed";
  - every marker at the field's edge (a beam's, a parent design's, what needs him) carries its piece's title, and
    seats itself where the title covers nothing. What needs him is now marked by the part's own mark in peach,
    not its conversation's seal, since the part is what the marker points to and opens;
  - the line that names a part as Space flies to it carries the part's mark.
- **Where there is no room for the description:** Building now's rows (they say what the work is doing, which
  is the more useful line in 320 px), chips inside a sentence, and markers. Each has the title.
- **The phone** has the same two bare marks: the tab at the field's edge (`V.edge` in `sheets.js`) is a mark and
  an arrow with no title, and a card's pager (`steps`, the row of dots for a design and its parts) is dots
  alone. Its rows, chips and cards carry titles already. Those are the phone designer's to change.
- No shared data changed.

## The eleventh version: a part opens under its design

(Its row of marks in the header was replaced in the twelfth version, above.)

The owner: "epics replace contracts in the left-hand view which is wrong: epics should be below designs, with
designs condensing to a header when you select the epic. They should show their relationship on the field as well."

The left pane is now a design's. Opening a part condenses the design to a header fixed at the pane's top (plate,
state, title, how much has landed, and its parts in start order as a row of marks with the open one boxed) and
opens the part under it. The header's first row opens the design out again; a mark in the row swapped only the part.
Condensing and opening out are animated: the plate and the title travel between their two places and sizes while
the section closes up or opens. On the field the open part's design wears a white bezel and a wider ring, and the
rods from it down to the part become a pale channel that carries the beam on. `INTERACTIONS.md` sections 6 and 7.

Decided here:

- **One pane, keyed by the design.** A part and its design are two levels of one pane, so moving between them
  never slides the pane out and in.
- **The beam runs to the part, and the rods carry it to the design.** Two beams from one pane would have read as
  two open things. Matched, the same rods are the bridge in the conversation's colour, as before.
- **The part scrolls under the header;** the header never scrolls away.
- **The camera holds part and design together only when their words stay clear** (at 0.85 or nearer). In a large
  design at a third it holds the part, and the design's mark stands at the room's edge where the lit rods leave.
- **Esc closes the pane from either level.** Going up a level is a click on the header.
- The contract's own content under the part did not change; a separate pass will replace it.
- No shared data changed.

## The tenth version: no bar, and a head that folds

The owner agreed two things after a discussion: the bar goes, and the conversation's head folds.

**No bar.** The field and the panes run to the window's top edge. What the bar held is either in a corner of the
field, over it on a translucent backing, or gone.

| the bar had | now |
|---|---|
| the project switcher, with arrows | the **project card**, top left of the field: a live minimap, the directory's name, one line of what it is. A click opens one card per project. No arrows. |
| the list card under it | **Building now**, folded out under the project card, in the same card |
| the finder field | **Find** `/`, a small button at the bottom left |
| "?" | beside Find |
| "spends from", three meters and "+4" | only inside the open switcher, on this project's card. Nothing about usage or spend stands at the top level. |
| "N building" | the count on Building now's fold line. Space still flies to each. |
| "N needs you" | no permanent place. A peach band across the top of the field while something does. |
| Reorganize (it was on the field) | top right of the field, quiet |

**The head folds.** Opening a conversation shows the whole head. Scrolling the transcript or starting to type folds
it to one row, and it stays folded until he clicks the row, its chevron, or presses `M`. It never reopens by
itself. The row keeps the seal with its working arc, code, state, title, context, "steers N" (lit with the match
mark when the panes match), a red chip for a meter at 90% or over, Find, More and close. Fold and unfurl are
animated.

### What was decided here

- **The corners belong to the field's room, not the window.** With panes open the card, Reorganize, Find and "?"
  stand in the corners of the field between the panes, so no pane ever covers them and he never hunts for them.
- **Building now is unfolded with no pane open and folded beside one.** A third of the window is too narrow for
  the card and the pieces both. Beside a pane it is one line, "N building", his to unfold; it folds again when he
  opens or closes something.
- **With no pane open the camera fits the field beside the card,** so nothing he came to see starts under it. When
  he pans or zooms, the field passes under the corners; their backing is 88% opaque and blurred so text under
  them does not read through.
- **What needs him is said once at the top level, by the band.** The peach section that used to head the list is
  gone: the band, the part's rings and the minimap's peach dot say it. The band stays while something else is
  open and steps aside only for the part it is about, whose pane carries the Ask.
- **Reorganize hides when it cannot act or would be covered:** in a scene, while he is reorganizing or creating,
  and behind the open switcher at a third.
- **Reconciling "the head never collapses" with the fold.** His complaint in the ninth version was a head that
  differed by width: icon buttons and a one-line Steers at a third. That stays fixed: the full head has every
  element at both widths, the buttons keep their words at both, and the rule for folding is one rule at every
  width. What changed is that the head now has two states, and reading or writing moves it to the smaller one.
- **At a third the title row is built in lines.** With the chevron added the title was squeezed to three lines
  beside the buttons. Now the seal, code and state stand beside the buttons, what it is doing and its directory
  take the next line, and the title the one after. Folded at a third the row is two lines: the title moves under
  the seal with the context and chips at its right. At two thirds nothing moved.
- **The folded row's red chip follows the live readings.** It names the meter and its value, appears when one
  crosses 90% and goes when it drops, without unfolding anything. The context keeps its own level colour.
- **`l` folds and unfolds Building now.** It used to switch between the short list and all conversations; that is
  the "All N conversations" button now.

### Weakest points

- The other four projects are invented: their descriptions, counts and minimaps. Their minimaps are blobs, where
  this project's is its real field.
- A project's one-line description for the closed card and its longer one are two fields here. A model would
  have to write both.
- Switching project is not drawn.
- Folded at a third the row is two lines, not one. Everything he asked the row to keep does not fit on one line
  in 480 px with worded buttons.

## The ninth version: the conversation pane

The owner: "Needs a focused redesign to make it look more lively. Also the header is missing components from the
current header: it uses load, which is wrong… Coloring is wrong and boring… The summary and title don't appear
sufficiently different from the conversation… I don't understand why in the conversation box at the bottom it has
the epic name… Let's actually fill in the conversations with conversation."

Studied first: today's `head.tsx`, `strip.tsx`, `titlerow.tsx`, `meter.tsx`, `usagereadout.tsx`, `reader.tsx`,
`lines.tsx`, `blocks.tsx` and `dock.tsx`; round 8's head (D7) and reader; round 9's account band (§4); and two real
sessions read from their JSONL. Frames of the old drawings are in `/tmp/round11/study/`.

### Today's head, element by element, and where each landed

| today | where it is now |
|---|---|
| Back (phone, pinned column) | the pane's close |
| project crumb: the directory's name, a place | the directory, in place blue, in the title row |
| host named after the project while the band is hidden | the machine's letter in the folded title row |
| title crumb | the title, with "rename" |
| work links after the title, "+n" | **Steers**: a block per design |
| state pill and glyph | the state word; yellow and moving while working; the arc on the seal |
| note under the row | the red note (`conv-failed`) |
| context meter: five blocks, percent, tokens of window | the end of the account band, as round 9 moved it; tokens of window in its tip |
| usage readout | the end of the account band |
| Find, with `/` | Find |
| More, and its six items | More, with the same six. "Hide the machine" is "Hide the meters", on `M`: lower-case letters fly to codes here |
| machine band: MACHINE, host, a meter per stat in its series colour, level colours | the machine band, with **cpu, memory, disk, net** and a trace per meter |
| a host that does not answer: down, no meters | the same (`conv-failed`) |
| folded head: the title row alone | folded: title row with machine letter, account and bare context |
| the phone's sheet band under the head | not on the desk; the beam does that job |
| (round 9, not built) the account band | the account band |

### What was decided

- **Lively, by data.** Each meter keeps a trace of its last readings and slides to each new one. A working
  conversation has a turning arc on its seal, three breathing dots by its state and a caret on its arriving reply.
  All of it runs only while the page is live; with reduced motion nothing loops. This sets aside "nothing moves by
  itself" for the head of an open conversation and for nothing else: the field still has no loops.
- **The bands are siblings that cannot be confused.** Same ground, same label column, same series colours and
  levels. The machine's meters are flowing bars with traces; the account's windows are counted blocks.
- **Levels.** Meters and windows: yellow from 75%, red from 90%. Context: 60 and 80, as today's client.
- **Head and transcript are two grounds.** The head is the dark instrument ground under the conversation's colour,
  closed by a brass edge and a shadow. The transcript is the lighter page ground in reading type. The description
  in the head is small and grey; nothing in the head is set at message size.
- **The composer is empty by default.** The piece's chip appeared there whenever something was open at the left,
  which he had not asked for. Now a tag appears only when he presses **Ask about this** on a pane's link, and it
  is labelled ABOUT and has a cross. A tag was chosen over putting the reference into the drafted text because he
  can see it, and remove it, without editing words.
- **A conversation's own question is ordinary.** It is drawn in its transcript in the conversation's colour, with
  options on number keys. It raises no band and no count; "needs you" stays for what cannot go on without him.
- **Tool lines take the system's five series colours by kind,** as SYSTEM.md gives them.
- **An edit opens to a diff.** Today's reader shows `+N −M` and the result text; the diff is the same content drawn
  as lines removed and added.

### After his review of the pane

- **The head never collapses.** It is the same at a third, at two thirds and full width; at a third it wraps. The
  icon-only buttons, the one-line Steers and the automatic fold at a third are gone. Folding stays as his own
  action, as "Hide the machine" is today.
- **A message from the phone** has the phone icon in place of the person icon, and says "from your phone" only in
  the icon's tip. Today's client writes the words beside YOU; the icon alone is quieter. This was the coordinator's
  recommendation and is his to drop. Which message came from the phone is invented.
- **Matching.** With both panes open the two either match or do not, and it reads at a glance: lit rows with one
  shared mark in both panes, both beams in one colour, and a bridge through the field along the real cord and rods;
  or nothing lit and "Open <code> instead". Steers blocks lost their resting tint so that lit can only mean matched.

### Real and not

Mars shows a real session about the host fleet from Dec 2 (`44035fa5`): every owner turn, reply, command and result
is quoted, and replies are shortened only by leaving out whole paragraphs or list items. Mars's own transcript is on
another machine and could not be read. Water shows the opening of its own session (`8928199f`). Times are local.
Invented, marked †: the meters' disk, net and cpu readings and their movement; context, usage and the pin; the "new
since you looked" rule's place; which sub-agent durations finished when; Venus's two options.

## The eighth version: what changed, and why

The owner: "it's not necessarily clear what conversation is driving what design and vice versa, which are among the
most important things to know."

1. **The beam never disappears.** It follows its piece on every frame. When the piece is out of the field's room the
   beam runs to the room's edge and ends in the piece's icon with an arrow toward it; clicking that flies there
   (`beam-edge`, `beam-edge-both`, `beam-narrow`, `beam-fly-mid`). This removes the last version's case where a
   conversation in the one-third field had no channel.
2. **Selecting lights the lineage.** The open piece's conversation, every design it steers and all their parts are
   ringed in the conversation's colour, with their cords and rods thickened; the rest falls to 18%. Hovering does
   the same more lightly (`light-design`, `light-hover`, `light-hover-other`).
3. **The linked piece is at the top of each pane.** A part's or design's pane has "Steered by" with the
   conversation's seal, code, state and title, and Open, which opens it in the other pane. A conversation's pane
   has "Steers" with a block for each design. A design with no conversation has "Start a conversation about
   this" there (`epic`, `conv`, `link-conv`, `link-design`, `design-loose`).
4. **A pane is one column at every width.** Head across the top, content underneath (`epic`, `conv`).
5. **A conversation with no transcript shows none** (`conv-empty`). Its description is in its head only.

Decisions taken:

- **The lineage is the conversation's whole family,** not only the path to the open piece. Opening one part lights
  its sibling designs too, because the question is what a conversation drives.
- **The ring is the conversation's colour,** so two lineages lit at once (a part open at the left and a different
  conversation at the right) can be told apart.
- **A design with no conversation lights itself and its parts,** ringed pale.
- **The beam's marker sits where the piece's direction meets the room's edge,** so the beam may cross the field to
  reach it (`beam-narrow`).
- **"Steers it" left the Now block** and the row at the foot of the pane; the link at the top says it.
- **Content under the head is held to 720 px** in a wide pane, so lines stay readable. The right of a two-thirds
  pane is then empty for a part with little to show; the pass on how contracts and epics look will use it.

## The seventh version: what changed, and why

1. **No legend and no key bar.** "?" in the bar, or the `?` key, opens help for what is on screen: the field's marks
   and keys, an open part's stages, and so on (`help-field`, `help-epic`, `help-both`). Nothing else teaches.
2. **Every piece has a title and a description, and nothing is created without both.** The create card drafts both
   from one line he types, lets him edit them, and keeps its button disabled while either is empty
   (`new-design-draft`, `new-design-blocked`, `new-conv-draft`). Every description was rewritten as a plain sentence
   saying what the thing is and why it exists. The last version's cuts are undone: a piece with no description is
   no longer allowed. Where this wireframe has written none (91 designs at scale), the real title stands, which is
   a sentence.
3. **Narration is cut.** Lines that said what the screen already shows, or explained the system, are gone: "Sulphur
   shapes it. It stays where you put it.", "Nothing moves until you accept.", "Its place in the field stays the
   same.", "Nothing here needs you.", "It keeps that name as pieces join and leave.", the foot notes in menus, the
   placeholder for asking Orrery about the project. Toasts say what happened ("Renamed.", "Started.") and stop.
4. **Creating from empty field is rebuilt.** A click draws a dotted line to the nearest conversation and offers "Ask
   <code> for a design here" or "Start a new conversation here", with symbol and colour picked on the spot or left
   random. Both run to completion (`new` to `new-design-done`, `new-conv` to `new-conv-done`). The old flow, where a
   new conversation proposed a place for its own design, is gone: he has already said where.
5. **Trails.** A translucent channel joins each open pane to its piece (`epic-conv`, `trail-mid`).
6. **Widths.** One pane takes two thirds; two take a third each, with the field between (`epic`, `conv`,
   `epic-conv`, `width-mid`). (Its two-column layout was wrong and is gone in the eighth version.)

### Trails: the reference, and what was taken from it

The owner pointed at the interfaces of current Star Trek. What could be found about them: the screen graphics for
Picard were made by Twisted Media with Michael Okuda and the art department, combining LCARS with "more complex and
modern 3D animations"; in that era LCARS moved partly to hovering, translucent holographic displays; Discovery's
bridge is known for working holographic displays in cool blue, which Strange New Worlds warmed with browns and reds
and gave more motion. No source describes the connecting channels themselves, so the design here is from the general
manner (translucent, coloured by what it belongs to, drawn out from a panel toward its subject), not from a
documented pattern.

What was built: one soft wedge with two thin edges, wide at the pane's edge (88 px) and closing round the piece. The
left one is pale, as building work is; the right one is the conversation's colour. It waits 300 ms for the pane to
arrive, reaches out in 460 ms, draws back in 260 ms, and is still otherwise. With both panes open the two channels
can cross, because a part usually stands to the right of its conversation; they stay readable because each is under
a fifth opaque.

Sources: [Twisted Media, Star Trek: Picard](https://twistedmedia.com/project/star-trek-picard/);
[Playback supervisor Todd Marks on Picard](https://warpfactortrek.com/playback-supervisor-todd-marks-on-star-trek-picard/);
[PLSN, Star Trek: Picard](https://plsn.com/archives/october-2022/star-trek-picard/);
[SlashFilm on LCARS](https://www.slashfilm.com/1773283/star-trek-lcars-meaning/);
[Variety on the Strange New Worlds bridge](https://variety.com/2022/artisans/news/starship-enterprise-resdesigned-star-trek-strange-new-worlds-1235326096/);
[StarTrek.com, Discovery's motion graphics](https://www.startrek.com/gallery/welcome-to-star-trek-discoverys-year-3188).

### Decisions taken in this version

- **Help follows the panes, not the pointer.** With a part and a conversation open it shows both sections.
- **Beside a lone conversation the list is its pill.** The field has a third of the window then, and the card would
  cover most of it.
- **Design descriptions show from scale 1.2, not 0.85,** because real sentences are longer than the old taglines and
  would run into what stands below. A conversation's shows from 1.45, above its title.
- **In a third of the window, the camera shows what has a pane.** Everything the open piece belongs to is shown if it
  fits with titles drawn; if not, the part or design and the conversation; if those stand too far apart, the part or
  design alone, and the conversation's beam ends in its marker at the edge.
- **The create card may lie over a pane** when the field's third is too narrow to hold it beside the place.
- **A new conversation's colour is his to pick** as well as its symbol. A code can carry a hue (`vitriol@3`).
- **A model drafts; the wireframe has two drafts.** For any other line the card keeps his words as the title and
  leaves the description empty, which shows the block (`new-design-blocked`).
- **Descriptions are edited only at creation.** Titles can be renamed in a pane; editing a description later is not
  drawn.

## The sixth version: what the owner's review changed

1. **"Asks you" and "held" are gone.** No piece, row or tip says either. Peach is kept for one thing: something that
   needs him, which is rare and is shown as an emergency (`needs`). The everyday field has none.
2. **Every screen says what is being built.** A building part says what the work on it is doing in plain words, who
   is doing it on which machine, when it last moved, and how far along it is in tasks and requirements proven. It
   wears a bright ring that reads from across the field. The list leads with "Building now" (`field`, `many`).
3. **One click opens.** A part or a design opens at the left; a conversation at the right. The peek is gone, and so is
   the conversation's "X directs" list. Either pane closes by itself (`epic`, `epic-conv`, `close-left`,
   `close-right`).
4. **The list is a card over the field's corner,** not a column (`field`, `list-all`, `list-off`).
5. **Tips carry content only.** Gestures are said once, in the key bar at the foot of the field.
6. **The copy was rewritten** through the owner's voice tool. Descriptions that repeated a title were cut then; the
   seventh version writes a real one for every piece instead.
7. **Accepting starts everything.** There is no "takes something away" category: no notch, no special words, no
   second question. A proposal is an ordinary design whose parts are moulds, and its card says what gets built
   (`accept`, `proposal`, `proposal-part`).

## Decisions taken, and why

- **A stalled part does not need him.** A part being built with no step running is drawn cold and dashed, says
  "stalled", and its conversation is told. It is listed last under Building now and is not counted as building. It
  offers "Hand it to the planner" and says nothing there needs him (`many-stalled`).
- **What needs him is an act that cannot be undone.** The drawn case (`#needs`, invented after Dec 1): a part is built
  and proven, and its release needs a host switched by hand, which interrupts three conversations. Both choices let
  the work go on; neither leaves a held state.
- **A proposal that is ready is calm.** It has a brass "Ready to begin" row under the project card and "ready to
  begin" on its plate. It is never peach and raises no band.
- **Progress is two counts,** tasks done of planned and requirements proven of total, because those are what the
  engine can stand behind. The six stages (Plan, Build, Gates, Judge, Review, Release) are shown in the part's pane.
  Planner turns and the task list are one click down, under "The engine's record" (`epic-engine`).
- **At the whole-field zoom a building part says one verb and an age** ("writing · 4 m"). The full step needs more
  room than a part's cell has there, and appears one notch of the wheel in. The list says it in full at every zoom.
- **A part's description shows only when he is close** (scale 1.45 and up; 1.9 for a building part, whose live step
  comes first).
- **An edited title sticks** until he hands it back; "rename" sits beside every title in a pane (`retitle`,
  `retitled`).
- **An epic cannot move between designs.** Its place is its start order.
- **A cluster name he sets survives membership changes.** "Add a piece" stays.
- **Reorganize has no "accept all".** Each proposal is accepted or skipped by itself.
- **Nearness (`LINK`) is one number, to be judged in use.**
- **Tying moves steering too,** behind a confirmation, with Undo. A design tied far away leaves its old cluster.
- **One verb for who runs a design: "steers".** "Directs" is gone from the copy.

## Copy

Every title, description, state phrase and UI sentence went through `joshify --register chat`. Its wording was kept
where it kept the meaning: contractions, digits, "Dec 1", "blocked", "manual", "gets rid of", "figured out". Where it
changed a meaning or returned nothing usable (it loops on fragments under about eight words, and it turned "a send to
an offline host" into "the email"), the draft stayed.

`parlor-score --register chat` does not rate this copy as the owner's voice: of 51 lines of eight words or more, none
scored over 0.90 and the mean was 0.02. Before the pass the mean was 0.08. One- and two-sentence factual labels are
not what the scorer was trained on, so the score was not chased; the lines were held to the voice guide's rules
instead (no negation reframes, no banned verbs, active voice, no drama).

In the seventh version every description was written again as a plain sentence: what the thing is, and why it
exists. "Know before you start a big batch" became "Estimates when each account will reach its limit at the current
rate, so a large batch isn't started on an account that can't finish it." All 75 written descriptions pass the voice
guide's `check_slop.py` with no hard-rule hit. They were not run through joshify: it drifts on single sentences, and
these have to be exact.

## Words

- **Every conversation, design and part has a title of five to seven words.** A model writes it and keeps it current;
  his own edit sticks. A title is never cut, anywhere.
- **Every piece has a description of one or two plain sentences:** what it is and why it exists. Never a tagline.
- **The real name stays one click away,** as "Named: …" in the pane.
- **What the field writes depends on zoom.** The table is in `INTERACTIONS.md`, section 5. All Inter: a design's
  title is 13 px at the least, a conversation's 12.5, a part's 11. Codes and cluster names are Maple Mono.
- **A title and its lines have a halo, as on a map,** so a cord under them does not cut the words.
- **Every piece keeps cells for its words,** and placement counts them, so words never meet.

## Flat

- **The field is flat and has no edge.** The grid fills the view. Nothing skews, curves or recedes; every word is
  flat and crisp. The camera pans and zooms and does nothing else.
- **Height is hardly used, and never changes a shape.** Three things only, each a few percent of scale over a soft
  shadow: an opened lineage lifts (3%); a part that has not landed sits a hair above the stone (1%); a piece in his
  hand lifts. Landed work is flush, with no shadow, and a proposed part is a mould cut into the stone.
- **Not drawn: epics stacked as overlapping cards.** A design's parts are a tree of rods in start order, and a stack
  would hide exactly that order. The tree was fixed instead (below).

## Clusters

- **A cluster is made by where pieces stand, and by nothing else.** A conversation with the designs that stand by it
  is one unit; so is an unattached design. Units whose seals or plates stand within about six cells of each other
  are a cluster (`LINK`, 290 field units; it was 220 before pieces kept room for their words).
- **It is drawn on the grid, as the phone draws it.** The hex cells its pieces reach are tinted, its border runs
  along the grid's own edges, and its name sits on its upper border. The rule for which cells is the phone's
  (`../alchemy-mobile/model.js`): one cell around everything a piece keeps (its plate or seal, its words, its parts
  and theirs), and the cells under each cord and each nearness that holds it together.
- **A design tied to a far conversation splits off.** A design that stands further than about ten cells (`OWN`,
  450) from its
  conversation, and from every design that is with it, is a unit by itself. It clusters with what it stands among, or
  stands alone, and its cord crosses the border. The cluster is not stretched into a corridor to reach it
  (`retie-field`, `retie-epic`). A design's own parts are always inside its cluster.
- **A small model names it** from what its pieces share ("Host fleet", "Accounts & spend"). His own name and colour
  win, and survive pieces joining and leaving. If the cluster splits, the half holding the piece the name was stored
  against keeps it.
- **Moving a piece regroups, quietly.** While a piece is in his hand the cells follow it and a changed cluster says
  "naming…". When he lets go, the old cells and name fade out as the new fade in, once
  (`cluster-drag`, `cluster-mid`, `cluster-done`).
- **Touching the name** opens it: rename, six colours, "Let Haiku name it", and "Add a piece…", which sets a
  conversation (with its work) or an unattached design down at the cluster's rim, where it joins that cluster and no
  other (`cluster-menu`, `cluster-add`, `cluster-added`).
- **Reorganize suggests and never moves.** A model proposes concepts; each is shown as ghosts where pieces would
  stand, a dashed line from where they are, the cells the cluster would gain inside a dashed border marked
  "proposed" (on whichever border, upper or lower, is clear of titles), and one line of reason in the left pane. Accept one, all or none; each acceptance is its own Undo
  (`reorg`, `reorg-mid`, `reorg-all`).
- **Clusters replace carved region words,** which are gone.
- **Seen from furthest off** (`#scale`) the field is its clusters: six named constellations, and a code only for a
  conversation that stands alone.

### Desk and phone, cell for cell

`/tmp/round11/alchemy-mobile/parity.mjs` reports the two views identical, in the everyday field and at scale: the
same places (43 and 251), the same clusters with the same names and colours, the same tinted cells, and each name at
the same point. The sixth version changed no place and no footprint, so this still holds.

The phone's copy of `world.js` is now behind the desk's: the desk's has the sixth version's words and fields (listed
under "Shared data"), and the phone's has the fifth's. The phone's designer copies it across when the phone takes the
same review; nothing in it moves a piece.

Two later additions, both inside `clusters()` in `field.js`, which the phone does not need for parity today but
should take: a cluster's name is never stood on a piece or on a piece's own name, its own cluster's included
(`boxes`, `free`); and a landed part that tarnishes far from its plate keeps the cells under its rod, so it is not an
island (`#tarnish`). Nothing else in `field.js` changed shape.

## Building now: under the project card

Unfolded (the default with no pane open), the card is 320 px wide and as tall as its content: what is ready to
begin, what is building now, and the last change (`field`). "All N conversations" adds every conversation with its
designs (`list-all`). Folded, or beside any pane, it is one line under the project (`list-off`, `conv`).

## Many parts on one design

A tree that grows to the right, one tier per step of start order. Tiers are ordered by trying every arrangement, so
the contract stage's twelve parts have one crossing, which cannot be removed. A part stands level with what it starts
after, so most rods are straight. A rod that changes rows does it in a clear lane between tiers, on its own track,
never under a name. Rows are three cells apart and tiers four, so each part has two rows under it for its title and
a title's width to its neighbour; the lane runs to the left of the tier's titles.

## The pieces

1. **A conversation** is a bead with its **title** above it and its code under the title. The code is a handle,
   not a name. Codes come from thirty glyphs with thirty different silhouettes (planets, elements, substances,
   alchemical processes, and the laboratory's own things: Vulcan, Athanor, Crucible, Aether, Vitriol), in eight hues
   and two makes: glass, and jet with the glyph inlaid in the hue. The first
   fourteen given out are fourteen different looks. A code is never given again while its conversation or its history
   exists. When all thirty have been given they come round in another hue, marked: "Mars II". There is no limit.
2. **A design** is a plate of seven cells with a sigil. Its rim has one segment for each part.
3. **A part** (a contract and the epic that builds it) is one cell with its title under it, on up to three lines.
   A building part says under its title **what the work on it is doing**. No two pieces standing on the plate carry the same sigil.
4. **A cord** in the conversation's colour ties it to each design it directs. **Rods** are start order.
5. **A cluster** is a border round pieces that stand near each other (above).

## State

The table of every state and its look is in `INTERACTIONS.md`, section 5. In short: proposed is an empty mould; not
started is lead; building is quicksilver inside a bright ring, white when it just moved and cooling to pewter;
stalled is cold and dashed; landed is gold and flush; a failed live check is verdigris; needs you is peach inside two
peach rings.

**Nothing on the field moves by itself.** There is no looping animation there. One real move makes one pulse. (An
open conversation's head is the one place that shows live work by moving; see the ninth version.)
**Peach means only "needs you".**

## What he can do

Every control and gesture is in `INTERACTIONS.md`. The ones that carry the design:

- **Click to open.** A part or design at the left, a conversation at the right, each joined to its piece by a beam,
  with everything connected to it lit.
- **Click empty field to create,** with a title and a description.
- **Begin a proposal** from the field or from its card. It starts all of it.
- **Answer** the rare thing that needs him, from the band, the part or its conversation.
- **Space** flies to each part being built in turn.
- **Move, tie, untie, rename, regroup,** each with Undo.

## Dismissed work

It leaves the field. It keeps no cell and blocks nothing. The foot of "All N conversations" counts it ("Landed and
put away"), and `/`
finds it by name with its tag.

## At scale (`#scale`)

Twenty-seven real conversations and three invented; the project's 66 real designs and 34 real earlier epics as
designs of one; about 1,000 put away. Seen whole it is six named clusters; no title is drawn, because none would be
readable. He gets to one thing by its code, by `/`, by Space, or from the rows under the project card, where every row has its title and
description; then the camera is close and every piece is titled (`scale-summon`). With the wider footprints the field is about 5,200 by 3,000
field units.

## Shared data, and what changed in it (for the phone's designer)

`real.js`, `sigils.js` and `world.js` are shared: one file each, kept in both folders. `real.js` and `sigils.js` did
not change in the fifth version. `field.js` is the desk's; the phone's `model.js` mirrors the parts of it named here.

### Changed in the fourteenth version

**After his review (Dec 4), on top of what is listed below.** In `blueprint.js`: the timeline's steps carry a
sentence and no pips (`.tps` and `.tp` are gone; new `.td`, `.tby`); `B.key` is gone (a design with no blueprints
lists its epics itself); the Held strip is gone and only `.stray` remains; a pin has `no`, its number on its sheet
in reading order, beside `n`, its own name, and `B.pinNo(d, n, rev)` gives it; new `o.checking` and `o.pic` with
`o.W` and `o.H`, and actions `bpcheck` and `bppic`; new `.bcheck`, `.bleg`, `.bppic`. In `sheets.js`: each design
has `steps = { epic: [what it will do, what it did] }`; `held` is `unchecked`, a list of plain lines; a sheet may
carry `check = { drafts, notes: [[what, text]], fixed }` and its drawing function may take `draft`; hosts push has
a new sheet `hostsphone` and pin 11; a transcript item may be `{ k: 'check', design, sheet }`.

Three shared files changed on the desk and were **not** copied to the phone, which still runs on its own earlier
copies: `blueprint.js`, `sheets.js` and `blueprint.css`. `sigils.js`, `real.js`, `world.js` and `talk.js` did not
change and are still identical in both folders. Places and footprints did not change; `parity.mjs` reports the desk
and the phone identical (43 places and 251, the same clusters, cells and names).

To take the new files the phone changes these, and only these:

- **`B.contract(d, o, says)`**: `o.layer` and `o.keyLast` are gone. `o.at` is a moment (0 today, then each capture,
  and `caps.length` the goal) and `o.here` is new and required: `B.atOf(d)`, where the work has reached. With no
  moment chosen pass `at: here || B.of(d).caps.length`. `o.playing` marks Play as Stop.
- **`B.sheet(bp, d, sh, o)`** takes `at` and `here` in place of `layer`. A card of a proposed drawing passes
  `at: bp.caps.length, here: 0`.
- **Actions:** `bplayer` is gone. New: `bpstep:-1` and `bpstep:1` (the moment before and after), `bpplay`. `bpat`
  now takes a moment, the goal included. `bpoffer` reads the sheet to go to from the blocked sheet's `to`, not
  the name `paths`.
- **Markup and classes:** `.layers` and the `.series` strip (`.sgs`, `.sgr`, `.cm`, `.cms`, `.csay`) are gone.
  New: `.tline` (the timeline), `.tfs` (its frames, a row that pans), `.tf` (a frame: `k-now`, `k-part`, `k-goal`,
  `st-landed`, `st-building`, `st-tocome`, `on`, `here`), `.tth`, `.tn`, `.tnum`, `.ts`, `.tps`, `.tp`, `.tcap`,
  `.tctl`. Region states: `was` (and `goes`), `todo`, `plan`, `done` (and `set`), `same`, `varies`, `wont`. The
  folio's tabs have no thumbnail (`.fth` is only the transcript card's now). A changed region's `.tabs` hold
  numbers. New sheet kinds `world` (`.wld`, `.wsh`) and `talk` (`.tconv`, `.say`).
- **`B.order(d)`** is now the order work arrives (by first capture), and `B.tint` gives `{ hue, dots, n }`.
- **`sheets.js`**: `W.BP` is round 9, hosts push, `host-capacity`, `cf-planet`, `cf-flight` and `sc-link`;
  `deck-payoff` and `login-gate` are gone, with their scenes `measure`, `scenario` and `sealed`. A moment in
  `W.MOMENTS` may carry `offer` (every part is proposed), `when` (the day it was proposed) and `before` as a list
  of design ids. New scenes: `backend`, `backend-mid`, `planet`, `planet-mid`, `flight`, `flight-mid`, `ato`,
  `ato-mid`; the three `-mid` scenes change nothing and only point the camera. A sheet may carry `how` (one line on how it is captured; a measure's `m.scene` moved there), `to` on
  a goal nothing shows, and a measure `lower` and `dp`. A pin may carry `offer`. Three transcripts are new:
  `cfworld`, `cfflight`, `scsec`.
- **A field per project, in `sheets.js`.** `W.BP_DESIGNS` and `W.BP_CONVO` are gone. New:
  `W.FIELDS = { commonframe, savecraft }`, each `{ convos, designs, loose, since }` in the shapes `world.js` gives
  orrery's (`W.CONVOS`, a design with its `parts`, `W.LOOSE`, `W.SINCE`); a design's parts stand there as on an
  ordinary day. `sheets.js` also adds two entries to `W.PROJECTS` after orrery's, `{ name, path, line, desc }`
  with no `map`, `dots` or `count` (a project with no `map` has a field, and its card is drawn from it), and six
  names to `W.CLUSTERS`. A moment may carry `project`. `world.js` itself did not change.
- **`field.js`** (the phone's `model.js` mirrors it): `F.build(variant, ed, project = 'orrery')` builds that
  project's field from `W.FIELDS[project]`, or orrery's as before; what he made in the sitting carries `project`
  and stands only there. It reads `mo.offer`, `mo.when` and `mo.before` as a list. The model gains `project`,
  `since` (that project's "since you last looked") and `proposed` (the day a proposal was made, which `panels.js`
  reads in place of `W.ACCEPT.when`); another project's `shelf` is empty.
- **Routes** (the desk's `app.js`): an address may start `p:<project>/`; a scene's project comes from its moment.
  The phone will need its own form of the same.

### Changed in the thirteenth version

Four files are new to the shared set, and the phone's folder already holds byte-identical copies of all of them
(checked at the end of this round): `sigils.js`, `real.js`, `world.js`, `talk.js`, `blueprint.js`, `sheets.js` and
`blueprint.css` are the same in both folders.

- **New shared file `sheets.js`,** loaded after `blueprint.js`. It is data: `W.BP = { designId: { sheets, pins,
  caps, held, strayed, record } }` (the shape is described at its head); `W.BP_DESIGNS` and `W.BP_CONVO`, the two
  designs and the conversation that stand only in their own scenes; `W.MOMENTS = { scene: { design, say, parts } }`,
  how a design's parts stand in each scene; and it adds Sulphur's transcript, `W.TRANSCRIPT['7c0c46d4']`, whose
  items of kind `art` (`design`, `sheet`, `rev`) are the blueprint cards.
- **New shared files `blueprint.js` and `blueprint.css`,** the drawing. `sheets.js` reads `B.h` from `blueprint.js`
  as it loads, so `blueprint.js` comes first. Changed in `blueprint.js` since the fork: `B.key(d, says)` (it took
  three arguments) is the design's list of parts, headed "N parts", each with its description; new `B.atom(d, p)`,
  a part's mark in its colour; a pin never stands past its sheet's right edge; the folio's tabs are 112 px or
  more; the Held chips' class is `hc` (it was `hk`, which the help's key rows also used).
- **Load order** in `index.html`: `sigils.js`, `real.js`, `world.js`, `talk.js`, `field.js`, `view.js`,
  `blueprint.js`, `sheets.js`, `panels.js`, `app.js`.
- **`world.js`**
  - `W.ACCEPT` lost `card`; it is `{ design, when }`.
  - `W.WORK[part]` lost `says`, `why`, `plate` and `proofs`; it keeps `next`, `brings`, `bringsInv`, `turns`,
    `tasks`. The blueprints carry what those said.
  - `W.ASKS` gained Jupiter's transcript (`'00e75975'`), which names a part Mars steers, for the peek.
- **`field.js`** (the desk's; the phone's `model.js` mirrors it): `F.build` reads `W.MOMENTS` when `sheets.js` is
  loaded, and `ed.batch`, `ed.landed`, `ed.accepted`; a part may carry `batches`; `F.items` draws `B.lugs` on a
  plate. Places and footprints did not change, and the phone's `parity.mjs` reports the two identical.
- `sigils.js`, `real.js` and `talk.js` did not change.

### Changed in the tenth version

- **`W.PROJECTS`** was a list of names. It is a list of objects, this project first:
  `{ name, path, line, desc }` for this one, where `line` is the closed card's one line and `desc` a sentence or
  two; and `{ name, path, desc, count: [building, ready, needs you], map: [[x, y, rx, ry, hue]], dots: [[x, y, kind]] }`
  for each other, where `map` and `dots` are an invented minimap on a 100 by 66 sheet and `kind` is `b` building,
  `w` needs you or `c` a conversation. This project's counts and minimap come from the model.
- **`W.ACCOUNT`** lost `more` (the "+4" beside the bar's meters). Nothing reads it.
- Nothing else in the shared files changed. Places and footprints are as they were; `parity.mjs` reports the desk
  and the phone identical.

### Changed in the ninth version

- **New shared file `talk.js`**, loaded after `world.js`. `W.TRANSCRIPT = { conversationId: [item] }`. An item's
  `k` is `day`, `new`, `you`, `reply`, `think`, `tool`, `run` or `ask`:
  - `you`: `t` (time), `text`. `reply`: `t`, `md` (Markdown), `live`. `day`: `text`.
  - `tool`: `tool`, `input`; `result` (whole) with `clip` (lines shown before "Show all"); `code` (a language, for
    colouring); `open`; `err`; `running`; `done`; `who` (a sub-agent's name); for an edit, `add`, `rem` and
    `diff: [[sign, line]]`.
  - `run`: `calls: [tool item]`, `open`. `ask`: `q`, `options: [[title, detail]]`.
  - It is generated from the real sessions by `/tmp/round11/alchemy-tools/talk.py`.
- **`world.js`**
  - `W.HOSTS[..].m` is now `[name, percent, invented, text]` with names **cpu, memory, disk, net**. `load` is gone.
    vermissian's cpu is 96, not load 746.
  - `W.ACCOUNT` gains `group`. New `W.HEADS = { conversationId: { why, ctx: [tokens, window], usage, doing, runs } }`,
    with `''` as the default. New `W.ASKS`, merged into `W.TRANSCRIPT`.
  - `W.TALK` is gone; `W.NEEDS.talk` stays.
- **`sigils.js`**: new icons `person`, `phone`, `shell`, `doc`, `edit`, `agent`, `gear`, `server`, `pin`, `link`,
  `more`, `think`. A `you` item in `talk.js` may carry `phone: true`.

### Changed in the eighth version

Nothing in `real.js`, `sigils.js` or `world.js` changed. In `field.js`, every piece's drawing ends in a ring (class
`lin`), and a design and its parts carry `--lh`, their conversation's colour. For the phone: the parts that apply
are the lineage lighting on selection, the linked piece at the top of a card, and no repeated description in a
conversation with no transcript.

### Changed in the seventh version

Places, footprints, `LINK`, `OWN` and `grow` did not change. `real.js` did not change.

- **`sigils.js`**: `A.HUES` is exported. `A.code(id)` accepts a hue after `@`: `vitriol@3` is Vitriol in
  `A.HUES[3]`. A turn and a hue combine: `mars~2@5`.
- **`world.js`**
  - Every conversation's `now`, every `W.CONV_WORDS[id][1]`, and every drawn design's and part's `why` is now a
    plain sentence of what it is and why. None is empty. Parts of `principles-round2` and of `W.STAGE` gained a
    `why`.
  - `W.TYPED` is `{ text, nm, why, sig }`: a design asked of the nearest conversation, with the title and
    description a model drafts from `text`. `near`, `off` and `reason` are gone, because he says where.
  - New `W.TYPED_CONV = { text, title, now }`: the same for a new conversation.
- **`field.js`**
  - `design()` gives a design or part with no written description its real title as `why`, so nothing is without one.
  - A conversation's label on the field carries its description (`.ds`), shown from scale 1.45.

### Changed in the sixth version (after the owner's review)

Places did not change, and neither did `NAME`, `SEAL`, `OVER`, `PART`, `LINK`, `OWN` or `grow`, so the two views
still stand every piece on the same cell. `real.js` and `sigils.js` did not change.

**`world.js`**

| what | before | now |
|---|---|---|
| a conversation's `now`, `W.CONV_WORDS[id][1]` | always a sentence | was allowed to be `''`; never empty again from the seventh version |
| a drawn design's or part's `why` | always a sentence | the same |
| a part's `sealed`, a part's `waits` | "held", "asks you" | gone |
| a design's `waits` | "asks you: …" | gone. `shaping: 'three approaches recorded'` is a note on a design with no contract |
| a design's `fresh` | `'complete today'` | a when-word, `'today'`; drawn as "landed today" |
| a building part | `prog`, `of`, `holder`, `age` | adds `tasks: [done, planned]` and `step`, what the work is doing in plain words. `holder` is a role: `planner`, `implementer`, `gate`, `integrate`, `judge`, `reviewer`, `release`, or `''` for stalled |
| `W.WAITS` | three waits | gone |
| `W.NEEDS` | | `{ part, q, sub, as, then, talk }`: the one thing that needs him in `#needs`. `as` is how the part stands while it asks; `then[i]` what choice `i` sets it doing; `talk` what its conversation says |
| `W.ACCEPT` | `notch` | `notch` gone. `card: { part: [three criteria] }`. `when` is `'Nov 26'` |
| `W.WORK[part]` | `stands`, `who`, an `ask` on web-head with `adds` | `stands`, `who`, `adds` gone. The `ask` is on `fleet-skew-engine`. That part also has `turns: [[n, outcome, summary]]` and `tasks: [title]`, the engine's record |
| `W.TARNISH`, `W.STAGE.parts` | | carry `step` and `tasks` like any building part |

Dates are written "Dec 1", "Nov 26". Numbers are digits.

**`field.js`**

- `m.waits` is now `m.needs`, and holds only parts whose state is `wait`. `c.asks` follows it.
- New: `F.live(m)` (parts in flight, newest move first), `F.building(m)` (their count, without stalled ones),
  `F.ready(m)` (proposed designs), `F.stepOf(p)`, `F.whoOf(p)`, `F.progOf(p)`, `F.verbOf(p)`.
- `F.lineOf(d)` and `F.wordOf(p)` say the new state words. No part has a notch.
- What he has done in the sitting (`ed`) adds `titles: { id: text }` and `need`.

### The final shape (fifth version: titles and descriptions)

**Words, in `world.js`.** Every piece has three: a real name, a title, a description.

| piece | real name | title (5 to 7 words, never cut) | description (1 or 2 sentences) |
|---|---|---|---|
| a conversation in `W.CONVOS` or `W.ENDED` | `label` | `title` | `now` |
| a conversation in `REAL_MORE.convos` | its `label` | `W.CONV_WORDS[id][0]` | `W.CONV_WORDS[id][1]` |
| a design or part written in `W.DRAWN` | `REAL`'s `title` | `nm` | `why` |
| a design in `W.LOOSE`, `W.STAGE`, `W.TYPED`, an Ask's `adds` | none (invented) | `nm` | `why` |
| every other design, part and older epic | `REAL`'s `title` | `W.TITLES[id]` | `REAL`'s `title`, whole |

- `W.CONV_WORDS = { id: [title, description] }`, fourteen entries, one for each of `REAL_MORE.convos`.
- `W.TITLES = { id: title }`, 102 entries: every real design that `W.DRAWN` does not write, every part of
  `W.STAGE`, every epic of `REAL_MORE.old`, and each part of the other designs that have several parts. A part with no entry of its own takes its design's (`W.TITLES[part] ||
  W.TITLES[design]`). That happens only in designs of one part, so no two parts of one design share a title.
- `nm` used to be a short name of one to three words. It is now the title. `t` and `topic` are gone.
- Built, every conversation carries `label`, `title`, `now`; every design and part carries `nm` (title), `why`
  (description) and `real` (the real title, absent on invented pieces). `design()` in `field.js` fills them:
  `{ real: r.title, nm: W.TITLES[r.id], why: r.title, ...W.DRAWN[r.id] }`, and the same for each part.
- **A description exists only where one was written** and says more than the title (sixth version). Every title is
  checked by `/tmp/round11/alchemy-tools/words.js`: 255 pieces across the scenes, each five to seven words.

**Places, in `world.js`.** Written `at(column, row)`; odd rows stand half a cell right. All changed in this version.
Seals: Mars `at(9,-12)`, Jupiter `at(11,-2)`, Mercury `at(17,8)`, Sulphur `at(-14,-12)`, Saturn `at(-8,7)`, Ceres
`at(-14,7)`, Venus `at(10,11)`, Fire `at(6,8)`, Water `at(-1,9)`, Neptune `at(6,14)`, Salt `at(-8,22)`. `W.REORG`'s
moves, `W.STAGE.at` and `W.SCALE.groups[..].at` moved with them. `W.SCALE.seats` did not change.

**Footprints, in `field.js`.** The cells a piece keeps, as `[q, r]` from the piece's own cell. Nothing is set down
on a kept cell, so words never meet.

```js
const NAME = [[-3, 2], [-2, 2], [-1, 2], [0, 2], [1, 2], [-3, 3], [-2, 3], [-1, 3], [0, 3]];        // under a plate
const SEAL = [[0, 0], [-1, 0], [1, 0], [-2, -1], [-1, -1], [0, -1], [1, -1], [2, -1], [3, -1],
              [-1, -2], [0, -2], [1, -2], [2, -2], [3, -2]], OVER = [[1, -3], [2, -3]];              // a seal and over it
const PART = [[0, 0], [-1, 0], [-2, 0], [-2, 1], [-1, 1], [0, 1], [1, 1], [-2, 2], [-1, 2], [0, 2]]; // a part and under it
const foot = d => [...LUGS, ...NAME, ...standing(d).flatMap(p => PART.map(n => add(p.rel, n)))].map(c => add(d.at, c));
const sealFoot = c => [...SEAL, ...OVER].map(n => add(c.at, n));
const LINK = 290, OWN = 450;
```

- `NAME`: two rows under a plate, five cells and four, for a title on two lines, the state and the sentence.
- `SEAL`: the seal's row and the two rows over it, for a title on two lines and the code. `OVER` is the two cells
  the title's top reaches. Placement counts `SEAL` and `OVER`; a cluster's reach counts `SEAL` only.
- `PART`: the part, the run of its rod into it, and two rows under it for a title on three lines.
- `LINK` (290 field units, about six cells; it was 220): two units are near when a seal or plate of one stands
  within it of a seal or plate of the other. `OWN` (450, about ten cells; it was 400): a design further than this
  from its seal, and from every design that is with it, is a unit by itself.
- A cluster's cells: one cell around `SEAL` and around `foot(d)`, and the cells under each cord and each nearness.
- A cluster's name avoids these boxes (`boxes` in `clusters()`), in field units from a piece's centre: a seal
  `x ± 26, y ± 26` and its title `x ± 124, y - 106 to y - 28`; a plate `x ± 52, y ± 52` and its title `x ± 124,
  y + 58 to y + 150`; a part and its title `x ± 72, y - 26 to y + 100`. The name's half width is
  `6.4 × letters + 20`.
- `F.extent` (what the camera fits): a seal `x ± 128, y - 110 to y + 34`; a plate `x ± 128, y - 72 to y + 144`; a
  part `x ± 74, y - 30 to y + 104`; and 30 over each cluster's name.

**The tree, in `grow`.** Rows are three cells apart (`Math.round(n / 3) * 3`). The first tier stands five columns
from the plate, each later tier four from the last. A rod that changes rows runs along a track
`(2.1 + (row & 1) / 2) * HW` left of the part it enters, with 11 between tracks.

**What is drawn at each zoom,** by a class on the stage (`view.js`): `near` at scale 0.85 and up, `far` under 0.58,
`vfar` under 0.36. The table is under "Words" above.

**New in `field.js`, not needed for parity:** `F.wordsAt(m)` (where pieces and titles are, for placing a proposed
cluster's name); `F.clusterItems(k, cls, skip, avoid, span)`; labels of carried pieces take the class `carried`.


Changed in the fourth version and before:

- **`sigils.js`**
  - `A.CODE` is now thirty codes, each `{ name, hue, jet, g }`. Gone: `sol`, `luna`, `air`, `earth`, `antimony`,
    `nitre`. New: `ceres`, `neptune`, `vulcan`, `calcination`, `vitriol`, `aether`, `crucible`, `athanor` and more.
    (The third version's `hour`, `soap`, `month`, `oil` and `caput` are gone.)
  - Use `A.code(id)` in place of `A.CODE[id]`: it also resolves a later turn (`mars~2` is "Mars II").
  - `A.nextCode(used)` gives the next code for a set of codes that must not be given again.
  - `A.sealG(id)` and `A.sealSVG(id, size)` draw both makes. `A.defs()` must be in the page once.
  - New interface icons: `find`, `undo`, `move`, `check`.
- **`real.js`**: unchanged `REAL`. New `REAL_MORE = { convos, old }`, used only for the field at scale.
- **`world.js`**
  - Conversations: codes reassigned to the new set; `state` is now the server's (`working`, `idle`, `failed`).
    Whether one waits is worked out from `W.WAITS` (the model sets `asks`). `topic` is gone: the true name is shown.
  - Parts being built carry `holder` and `age` (minutes since it last moved). `W.STAGE` parts may carry `queued`.
  - `W.TILES` and `W.REGIONS` are gone. New: `W.ACCEPT`, `W.TARNISH`, `W.SINCE`, `W.SCALE` (gatherings by subject),
    `W.CLUSTERS` and `W.CLUSTER_HUES` (the names and colours a model gave), `W.REORG` (what Reorganize proposes).
  - Every place in the everyday field changed, so that real clusters form.
  - `W.HOSTS[..].m[0]` is `load`, not `cpu`; each host has a `hue` for the machines lens.
  - `W.WORK[..].who` may hold `{steers}`. An Ask's choice may hold `adds` (the part it starts) and `done`.
  - `W.TALK` turns may hold `strip` (ids), and `{id}` in text is a piece.

## What the server would have to send

- Per conversation: a code and a colour, never reissued together while its history exists; a title and a description,
  both required, drafted by a model; his own title, when he has written one.
- Per design and per part: a title and a description, both required; his own title.
- A draft call: from one line of his, a title and a description, for a design (from its conversation) or a
  conversation (from a small model).
- Per part being built: the live step in plain words; the role doing it and the machine; when it last moved; tasks
  done and planned; requirements proven and total; whether a step is running at all.
- Per part, one click down: planner turns with their outcomes, and tasks with their states.
- Per proposal: a few plain criteria per part, and a picture of what gets built.
- What needs him, as structure: the question, the two facts it turns on, the choices as actions, the recommendation.
- A log of state changes since he last looked.
- A proposed place and a short reason when a design is created.
- Tie, untie, move and rename as his actions, each undoable.
- Per cluster: a name and a colour from a small model; his own name and colour stored against it.
- Reorganize: a list of proposals, each a name, one line of reason, and the places it would move pieces to.
- Per project: its directory's name and path; a one-line description and a longer one, from a model; counts of
  parts building, proposals ready and things that need him; enough of its field to draw a minimap (cluster cells
  and colours, where its conversations and building parts stand); the account its directory is pinned to.
- Later: a live check's failure per released part; spend per part; a machine's queue.

## Real and invented

Real: every conversation, design, contract and epic id, real name, state, start order, tag and machine; the contract
stage's twelve contracts; `fleet-skew-engine`'s first three planner turns and its twelve task titles (read from the
engine); round 9's four contracts; what happened on Dec 1; load and memory per machine.

Invented, marked †: codes, sigils, places, cluster names and Reorganize proposals; who holds a part and when it last
moved; a stalled part; the thing that needs him in `#needs`; the failed live check; queues and spend; when he last
looked; the account's figures; disk and net; what he types; three of the thirty conversations at scale; the four
other projects' descriptions, counts and minimaps.

Written by hand here, and by a model in the product: titles, descriptions, each live step's wording, and each
proposal's criteria. They restate real content and are not marked.
