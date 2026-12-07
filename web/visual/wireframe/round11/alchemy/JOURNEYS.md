# Journeys through the field

Ten things the owner really does, taken from his transcripts, walked through this design. Each names the frames that
show it (`/tmp/round11/alchemy/<name>-desk.png`). Every control they use is defined in `INTERACTIONS.md`.

What the transcripts show, in short. He opens with a complaint or an idea, not a command. He asks for status far more
than anything else ("Are these going or are you waiting for something here?", "And now?"). He accepts in the
conversation, in seconds ("Good. Begin."). He runs several conversations at once and loses track of which is which.
A conversation that steers epics checks on them every 30 minutes, and still one planner "went silent for 36 minutes".

## 1. "What's being built right now?"

1. The field opens, to the window's top edge. One part wears a bright ring, and says "writing · 4 m". Under the
   project card, Building now says the same part in full: writing the host-call drive, implementer on vermissian,
   4 m, 0 of 12 tasks, 0 of 5 proven. (`field`)
2. Each part being built is a row under the project card; a press opens it. (`field`, `hover-row`)
3. With five in flight, Building now ranks them by who moved last, and the stalled one is last and cold. (`many`)
4. One notch of the wheel in, each building part says its step under its title. (`field-near`, `field-close-live`)

## 2. "Where is this one?"

1. He clicks the part. The left pane opens in two thirds of the window, and all of it is the part's design: its
   slate, edge to edge, with its title on a tab at the pane's field-facing edge and the part opened in place. In the design's
   epic graph its node is grown wide, and holds its title, what it is, and Now:
   the live step, the six stages, two bars and the machine. Every other epic of the design is a short node beside
   it, stepped back. A pale beam runs from the pane to the part, and on along the rod to its design, which is
   ringed as its parent. Mars, its three designs and this part are ringed red; everything else recedes.
   (`epic-mid`, `trail-mid`, `epic`, `epic-scrolled`)
2. He opens the engine's record: three planner turns and twelve tasks, the one being built lit.
   (`epic-engine`)
3. The Mars chip on the tab opens Mars at the right, and the two are in work: the design, with the part
   opened in it, at the left in 60% of the window, Mars in 40%, and no field. Mars's pane lists the three designs
   it steers; one click opens any of them at the left. (`work-plain`, `work-from-conv`, `work-epic`)
3a. Beside the field he pans away. The beam ends at the field's edge in its piece's icon, an arrow and its title;
   a click flies back. (`beam-edge`, `beam-fly-mid`, `beam-fly-done`)
4. He closes either side by itself, and the other stands beside the field again. (`close-left`, `close-right`,
   `trail-out-mid`)
5. Esc, or the cross on the grown node, folds the part: its node shrinks back to its place in the graph and the
   design stands where its work is. Pressing an epic's title grows that one, the same way. (`epic-fold-mid`,
   `epic-fold`, `epic-grow-mid`, `epic-grow`, `design`, `many-design`)
6. With a part opened he presses another epic of the twelve: that one grows as this one shrinks. The tracks the
   opened part changes come first; the rest step back. (`epic-many`, `epic-sibling-mid`, `epic-sibling`,
   `epic-building`, `epic-building-low`)

## 3. "Accept these and let's begin."

Nov 26: four round 9 contracts, accepted 82 seconds after the link. `#accept` replays it.

1. "Ready to begin" is the first row under the project card, in brass. Four moulds stand in start order. (`accept`)
2. He reads the proposal as drawings: five sheets, the conversation's header first, with what is there now in
   grey, what will be in blue, and "list price" under a red hatch as what won't be built. Each thing that must be
   true is a numbered pin. Its four parts stand under the sheet. (`proposal`, `proposal-foot`, `bp-wont-phone`)
3. He opens one mould: that part, with the two sheets it changes. (`proposal-part`)
4. **Let's begin.** Quicksilver runs down the rods. The first part is building; the rest follow. Nothing else is
   asked. (`accept-mid`, `accept-done`, `proposal-begin`)

## 4. "Something needs me." (rare)

1. A peach band crosses the top of the field, the project card steps down under it, and the part stands in two
   peach rings. With something else open, the band stays: over the field, or across the whole window while he is
   in work. (`needs`, `needs-far`, `needs-epic`, `work-needs`)
2. **Answer** opens the part: the question, the two facts, two choices as actions, the recommendation. (`ask`)
3. Its conversation says the same in its own words, beside it. (`ask-conv`, `work-ask`)
4. He picks. The peach is gone and the work goes on. (`ask-mid`, `ask-done`, `ask-done-field`)

## 5. "Did something go wrong?"

1. A part with no step running is cold and dashed, and says "stalled". Its pane says its conversation was told and
   that nothing there needs him. (`many`, `many-stalled`)
2. A landed part whose live check failed turns verdigris and unfolds from its design. (`tarnish`, `tarnish-open`)

## 6. "I have been away. What happened?"

1. The "Since yesterday" row under the project card, or Orrery's mark, replays each change on its piece and then lists them.
   (`since-mid`, `since`)
2. He watches a part land: gold, flush, a pulse home, the rim closes. (`land-1`, `land-3`)

## 7. "Start new work."

1. He clicks empty field. A dotted line runs to the nearest conversation, with two choices. (`new`)
2. **Ask Jupiter for a design here.** He types what it should build. Jupiter drafts a title and a description; he
   can change either; Create is dead while one is empty. (`new-design`, `new-design-draft`, `new-design-blocked`)
3. The design appears where he clicked, tied to Jupiter, and opens. (`new-design-mid`, `new-design-done`)
4. Or **Start a new conversation here.** He picks a symbol and a colour, or leaves them random, and types what it
   is about. A title and description are drafted. (`new-conv`, `new-conv-draft`)
5. The conversation appears where he clicked and opens. (`new-conv-mid`, `new-conv-done`)
6. A design with no conversation gets one from its own pane, by the same card. (`design-loose`, `design-begin`,
   `design-begun`)

## 7a. "Which conversation drives this?"

1. He hovers a seal. Its designs and their parts stay bright, ringed in its colour; the rest dims. (`light-hover`)
2. He clicks a design. The same, stronger, and the pane names its conversation at the top. (`light-mid`,
   `light-design`)
3. With Mars open he hovers Jupiter: Jupiter's family rises beside Mars's. (`light-hover-other`)
4. A conversation with nothing said yet opens empty. (`conv-empty`)

## 7b. Reading a conversation

1. He opens Mars. The head is an instrument panel: working, its three designs, ultraviolet's cpu, memory, disk and
   net moving, the account's windows, context and usage. Under a hard edge, what was said. (`conv`, `conv-top`,
   `conv-tick-mid`)
2. He reads down: his turn, its reply, a run of four calls, a result, code, a long reply with a table.
   (`conv-mid`, `conv-reply`, `conv-run-open`, `conv-result-all`)
3. An edit opens to its diff; a sub-agent is running under the conversation. (`conv-diff`, `conv`)
4. Water, on a hot machine with a pinned account and a nearly full context. (`conv-water`, `conv-water-mid`,
   `conv-water-end`)
5. In work the same head, whole, at 40% of the window; it wraps and drops nothing. (`work`, `work-hosts`,
   `work-folded`)
5a. One of his turns came from his phone: its icon says so. (`conv-phone`)
6. "The contract", then "Ask about this", tags the composer with the part; a cross takes it off. (`conv-about`)
7. Venus asks a question of its own; he presses 2. (`conv-ask`, `conv-ask-done`)
8. He opens More. One that could not start says why. (`conv-more`, `conv-failed`)
9. He scrolls down, or starts to type: the head folds to one row and stays folded. The row still says working,
   the context, what it steers, and a meter gone red. A click on the row or its chevron unfurls it.
   (`head-fold-mid`, `conv-folded`, `head-typing`, `head-red`, `head-unfurl-mid`, `head-unfurled`)

## 7c. Working on one thing: a piece and its conversation

1. From a design he opens its conversation (or from the conversation, the design). The field leaves, and the two
   stand side by side, 60 / 40. (`work-enter-mid`, `work-enter`, `work`, `work-epic`)
2. He drags the divider to give the drawing, or the conversation, more room. (`work-drag-mid`, `work-dragged`,
   `work-dragged-wide`, `work-tight`)
3. "‹ Field" in the design's corner, or Esc, takes him back to the field at that piece. (`work-back-mid`,
   `work-back`)
4. He opens something this conversation does not steer, from Find. Both sides change to that piece and its own
   conversation, and a line says what closed, with Undo. (`work-find`, `switch-work`, `switch-piece-mid`,
   `switch-piece`, `switch-undo`)
5. From a design he opens some other conversation. The design closes, and a line says so. A design nothing steers
   opens alone beside the field. (`switch-conv`, `switch-none`)
6. A reply names a part another conversation steers. Its chip shows a small card to read and put away; nothing
   else opens. (`peek`, `peek-work`)
7. "?" says how work goes, and what the marks in front of him mean. (`work-help`)

## 7d. Reading a contract as its blueprints

1. He opens round 9 while it is being built. Two pillars stand at the ends of the slate: "Start · Nov 26", in stone,
   at the left, and the goal, in chalk, wider and brighter, at the right. Down each is every blueprint, whole and
   small: as it stood before the first epic, and as the goal draws it. Between them is the road: a column for each landing in the order
   they landed, then "now" with the epic being built under a white tick. An arrow runs from each epic to the ones
   that start after it. (`bp`, `ov`, `col-here`, `work`)
2. No epic says "landed". Its solid edge says that. Under its title it says the day, where that falls, and what
   it did: "Nov 27 · first · added 2 tables and a seat kind to the store"; "Dec 3 · before Inbox band · first to
   show the account band, on the phone"; "Dec 4 · 1 day after Android · banded the inbox by group; pins and seats on
   a new page". The one being built says what is being done to it. Nothing counts pins: the
   goal's card is its name, and once it is reached, the day. (`ov`, `ov-done`, `ov-plan`, `ov-proposal`)
3. Under the graph is a track for each of its five blueprints. Wherever an epic changes a sheet there is a shadow
   of the change on the track: solid once landed, washed while built, a dashed ghost while to come. In the chosen
   column the shadow is a close-up with one sentence. Each track's line is how far that sheet has got: solid to
   its last landing, washed where the head is building, dashed from there to the goal. The phone's header, which
   nothing captures, has a double line. (`ov`, `ov-plan`, `ov-done`, `ov-proposal`)
4. He presses the goal: the pillar turns brass and every track shows its whole sheet as the goal draws it. He
   presses Start for the same of what was there. He presses another column, an earlier landing or the plan; once
   he has pressed on the timeline the arrow keys step a column at a time. (`end-hover`, `end-goal-mid`,
   `end-goal`, `end-today`, `col-today`, `col-past`, `col-tocome`, `col-goal`, `col-step`,
   `col-arrive-mid`, `ov-step`)
5. He points at an epic. Its arrows and its stations light, and the rest dims. (`ov-hover-node`,
   `ov-hover-station`)
6. He presses a station. That track opens in place: the drawing under it, each built region in its epic's colour
   with the epic's number, and a gold tick on each pin a judge has passed. Under the drawing one line says what
   the pins share, "All since ④'s third batch, Dec 5", and a pin keeps only what is its own: "failed at its
   first batch". A pin on the phone's sheet says it can't be judged, and why. The other tracks go thin. Esc folds
   it back, and another track's name opens that one in its place. (`ov-open`, `ov-grow-mid`, `ov-fold-mid`, `ov-back`,
   `bp-next`, `bp-early`, `bp-done`, `bp-phone`)
7. A capture that was not kept, or was taken a new way, says so on its epic: "its second batch kept no capture".
   A sheet an epic restyled says so under its head. (`col-recut`, `bp-restyled`)
8. The other kinds: a page, a phone screen that is drawn only, a schema, who calls whom, a fault step by step, a
   request, a command's output, a config file, a code shape, a terminal. (`bp-web`, `bp-phone`, `bp-schema`,
   `bp-seq`, `bp-fault`, `bp-api`, `bp-cli`, `bp-config`, `bp-code`, `bp-tui`, `work-hosts`)
9. An epic changed something no blueprint names. It is said in red over the slate; he hands it back or keeps it as
   a side effect. With a track opened the red card is its label, until he presses it. (`bp-stray`, `bp-stray-pill`,
   `bp-stray-open`, `bp-stray-kept`)
10. He presses an epic's title. Its node grows in place and holds the epic; the tracks it changes come first, with
    close-ups of what it changed, and the rest step back. Esc folds it. (`bp-epic`, `bp-epic-landed`, `ov-epic`,
    `work-epic`)
11. Work arrives: a batch fills its regions from the left; a landing sets them. On the field the plate's cells
    fill like vessels. (`bp-pour-mid`, `bp-pour-done`, `bp-land-mid`, `bp-land-done`, `field-mid`,
    `field-pour-mid`)
12. "?" shows the blueprint language: every ink, mark, node, line, end and bubble, with a worked example.
    (`language`)

## 7d-2. The pane is the thing from the field

0. He presses round 9's plate. The pane grows out of the plate: a hexagon the plate's size, widening and
   squaring into a sheet of blueprint paper that settles over two thirds of the window, with the field showing
   round its edges. The beam stays on its edge as it comes. Then a tab comes out from that edge at the plate's
   height: the plate, "BUILDING", close, the title, Sulphur's seal and code, and "Whole window"; the beam lands
   on it. Closing folds the
   sheet back into the plate. (`unfold-mid`, `unfold-late`, `unfold`, `fold-mid`, `fold`)
1. The sheet has a plain frame and a deep shadow. The tab's plate wears the design's progress round its edge:
   three quarters round, in the one chalk white that progress has everywhere. In the slate's top left corner
   are three short lines of where the design stands: who is working on the head and since when, the stages it
   still has to pass, and what would bring it to him. (`corner-lines`, `corner-stages`, `corner-step`) Inside the frame the pane is the slate, from its top edge to its
   foot: no header, no label, no controls corner. Its five tracks fill the pane: the two the head is changing are tall, with
   their close-ups grown to show the sheet around the change, and the three that are done share the rest. A red
   card floats over the foot of the road: something changed outside the contract. "The contract" is at the foot
   of the tracks' names. (`cv-r9`)
2. He presses "The contract". A card opens over the window: what the design is, who steers it (with Ask about
   this and Open), then Decisions, Start order, How and What no capture checks. Esc puts it away. He hands the
   stray change to the planner and the red card goes. (`cv-contract`, `cv-moons-contract`, `cv-banner-gone`)
3. He opens a track. The drawing opens under it, as wide as the pane; the other tracks go thin; the red card
   becomes its label. He opens an epic, and its node grows in the graph. (`cv-r9-open`, `bp-stray-pill`,
   `cv-r9-epic`, `cv-r9-goal`)
4. The three moons have ten tracks. They do not fit the pane, so each keeps its least height and the slate
   scrolls under the card and the foot. (`cv-moons`, `cv-moons-open`)
5. The tab's chip opens Sulphur at the right, and the two are in work. The design's pane is the same sheet at
   60%. With no field for it to stand out into, the title block is docked in the slate's corner, and brings the
   field with it: a small live picture of round 9's plate, its four epics and Sulphur's seal, on their green
   area. A press on the picture goes back to the field there. Find, "?", Machines and Spend join "The
   contract" at the foot. (`crop-back`, `lens-slate-machines`)
   (`cv-work-r9`, `cv-work-r9-open`, `cv-work-moons`, `cv-work-moons-open`)
6. "Whole window": the same pane as wide as the window. Each column and each track's cells move out to
   their new places. A landed epic's line runs two or three lines where it ran five to seven; the column where
   the work is, is 300 px where it was 190. An opened drawing is half as large again. (`full-enter-mid`,
   `full-enter`, `full-work-enter-mid`, `full-r9`, `full-r9-goal`, `full-r9-open`, `full-r9-epic`, `full-moons`,
   `full-moons-open`, `full-needs`)
7. There Sulphur is a chip under the goal's card: seal, code, state, title. He presses it: a panel opens over
   the right edge of the slate with what was said and the composer, the cursor in it. He types; no key he types
   does anything but write. The slate does not move. Esc folds it to the chip. (`full-talk-mid`, `full-talk`,
   `full-talk-typed`, `full-talk-esc`, `full-moons-talk`, `full-contract`, `full-contract-esc`,
   `full-banner-gone`)
8. Esc again puts the pane back where he came from: beside the field, or beside Sulphur. (`full-leave-mid`,
   `full-leave`, `full-work-leave`)
9. On a 1920 by 1080 screen every layout has room: beside the field the pane is 1280 px, round 9's lines run
   three or four and its tracks are taller; with the whole window they run two or three, the column where the
   work is, is 425 px, and the three moons show all twenty epics. (`cv-r9-1920`, `cv-r9-open-1920`,
   `cv-moons-1920`, `cv-moons-open-1920`, `cv-work-r9-1920`, `cv-work-r9-open-1920`, `cv-work-moons-1920`,
   `cv-work-moons-open-1920`, `full-r9-1920`, `full-r9-open-1920`, `full-moons-1920`, `full-moons-open-1920`,
   `full-talk-1920`, `full-contract-1920`)

## 7e. Forming a contract

1. In work with Sulphur he presses pin 1 on the proposal. The composer takes "about pin 1". He says the meters
   should be the machine's own. (`work-pin`)
2. Sulphur revises: the sheet is drafted again, "revision 2 of 2", and the pin says "moved". The transcript gains
   a revision card. (`work-revised`, `bp-revise-mid`, `bp-revised`)
3. With no conversation open the same press opens a note on the pin. (`bp-pin`)

4. Before a drawing reaches him the conversation has checked it: it took a picture of its first draft, a judge
   said what was hard to read and what couldn't be told apart, and it revised. He sees that as one block in the
   transcript and one press on the sheet, and opens any sheet as a full-size picture. (`check-work`, `check`,
   `picture`, `picture-text`)

## 7f. Four more contracts, each formed, accepted and part built

1. **A new planet in Common Frame.** He asks for a reason to go out to the ring. The conversation proposes
   Epsilon Eridani f: the world as surveyed, its row in the sim, what Bosun reads, how Bosun answers, and one
   side effect, the system's fingerprint. The proposal stands at its goal, each part's share hatched in its
   colour. One goal, "It should feel lonely out there", shows nothing and blocks Let's begin; he takes the offer
   and it becomes a pin. He says the plain should be an impact scar and the world is drafted again. He begins.
   Part built, the orbit is solid blue and the surface a green wash. (`planet`, `planet-work`, `planet-today`,
   `planet-ask`, `planet-row`, `planet-reads`, `planet-hash`, `planet-blocked`, `planet-offered`, `planet-pin`,
   `planet-revise-mid`, `planet-revised`, `planet-begun`, `planet-mid`, `planet-mid-ask`, `planet-mid-row`,
   `planet-mid-epic`, `planet-field`)
2. **Flight at 60 frames a second in Common Frame.** A measure: the slowest frame in 100 on a named leg on gnomon,
   a band at 16.7 ms and under, a step for each part. Part built, one step is real, one a step back, one within
   noise and credited to no one. A second sheet holds the picture within 0.5% of today's. (`flight`,
   `flight-today`, `flight-mid`, `flight-mid-1`, `flight-mid-goal`, `flight-drift`, `flight-quality`,
   `flight-field`)
3. **A guessed link code in Savecraft.** A scenario: four ways a stranger takes a player's saves, each with a
   probe that gets through today, and one nothing probes. He asks about a code read off a stream and a sixth path
   is added. Part built, two paths are sealed and one is sealed at its part's tip. (`ato`, `ato-today`,
   `ato-revised`, `ato-link`, `ato-mid`, `ato-mid-link`, `ato-mid-answer`, `ato-mid-store`, `ato-work`,
   `ato-field`)
4. **Host capacity, a change with no interface.** Who decides when a gate starts, a burst of 28 step by step,
   what `orrery pools` prints, what the store keeps, the slice gates run in, and what the Pools service answers.
   (`backend`, `backend-today`, `backend-mid`, `backend-burst`, `backend-pools`, `backend-cost`, `backend-slice`,
   `backend-list`, `backend-done`, `backend-work`, `backend-field`)

## 7g. Another project

1. On orrery's field he opens the project card. Common Frame and Savecraft are there, each with its own field as
   a minimap and its counts. (`projects-open`)
2. He clicks Common Frame. Orrery's field draws back and Common Frame's comes forward: four conversations in three
   clusters, the planet and the flight both part built. The card says commonframe. (`project-switch-mid`,
   `project-switched`, `cf-field`)
3. He opens the planet from its plate, then the flight with Crucible in work. (`cf-open-design`, `cf-work`,
   `cf-epic`)
4. The centre tells him what changed there since he looked. (`cf-since`)
5. He switches to Savecraft, opens the link-code fix beside Vulcan, and goes back to orrery. (`sc-field`,
   `sc-work`, `project-back`)

## 7h. A design with twenty epics and ten blueprints

1. On Common Frame's field he opens "Three moons for Epsilon Eridani b": twenty epics, nine landed, two being
   built. Start and the goal stand at the two ends. The road between them is compressed: the landings are two
   groups, one for each week, each with its dates and its epics' numbers; "now" is whole, with the two epics being
   built, and so is the next layer, with the three that can start. (With the whole window, more of it is open:
   7d-2.) The plan's later layers do not fit the window:
   a bubble under the goal says "6 to come" and wears their six numbers. (`big-field`, `big`)
2. Ten tracks. The three that the epics in flight change show a close-up and a sentence each. The other seven are
   thin: a line with a shadow of each change, solid for the landed weeks and a dashed ghost for what is to come,
   in order: what is moving, what is to come, what is done. The system map, which nothing captures, has a double
   line. Down the goal's pillar is every sheet as it will be. (`big-tracks`)
3. He turns the wheel over the epics. The road scrolls under the two ends, which stay; a bubble under Start
   counts what has gone out at the left, "3 landed", and the one under the goal what waits at the right, "2
   building · 9 to come". At the end of the road the wheel scrolls the page again. He presses a bubble and the
   road goes most of a window that way. (`big-wheel`, `big-wheel-end`, `big-wheel-past`, `big-bubble`,
   `big-bubble-right`)
4. He presses the older group. It opens into four columns of short nodes: "Shapes", "Three rows", "Orbits", "Ring
   gap". Pointing at one gives its whole title, the day it landed and what it did. "fold" puts the group back.
   (`big-group`, `big-group-tracks`, `big-group-folded`)
5. He presses on the timeline and steps left from now with `←`, or follows an address to the day the cracked ice landed. That column stands
   out of its week, whole and wide, with the rest of the week still folded on either side of it, and its tracks
   show what it changed. He steps right with `→` past the next layer: the road scrolls to keep the column he is on
   in view. In a group he has opened, the column he chooses widens where it stands. (`big-step`, `big-col`,
   `big-col-tracks`, `big-step-right`, `big-group-col`)
6. He chooses the next layer: four tracks show what the three epics that can start will add. He opens the later
   layers. He presses the goal: every sheet, as the goal draws it. He presses Start. (`big-next`,
   `big-next-tracks`, `big-after`, `big-goal`, `big-today`)
7. He points at an epic being built. Inside the groups, the numbers of the epics it started after light, and the
   number of the one that waits on it. (`big-hover`, `big-hover-number`)
8. He opens a track: what the features tool returns, then the world, then the system map as its goal draws it.
   (`big-open`, `big-open-system`, `big-open-map`)
9. He opens one epic of the twenty. Its node grows in the "now" column; the other epic being built is a short
   node over it, the weeks beside it step back, and what no longer fits is in the bubbles. In work beside Retort
   the pane is narrower and the road scrolls sooner. Each of the other sheets opens the same way. (`big-epic`,
   `big-work`, `big-open-rows`, `big-open-bodies`, `big-open-ask`, `big-open-land`, `big-open-rings`,
   `big-open-save`, `big-open-hash`)

## 7i. Reading the field's pieces

1. Every design is a circle among seven raised hexes, the same everywhere, in the pop of its area's colour. Its
   progress runs round its own edge in chalk white, the same on every piece: round 9's is a quarter round; a
   landed design's is whole. Each part is a hex in its own colour with its sigil, and its progress runs
   round its own six sides: a faint tint before it starts, a wash while it is built, solid once landed. A cord's
   knot sits on the cord where it meets the design's circle, at every zoom. (`field`, `field-near`, `field-close`)
2. Round a plate, the parts that start after nothing stand beside it, to its right and left by turns; what starts
   after them stands further out the same way. Rods are plain grey metal, dashed until what they lead to has
   begun. (`field`, `many`, `big-field`)
3. Each design has its own tinted area with a fine dotted edge, inside its cluster's. From far off the titles
   go and each area keeps a short name under its plate: "ROUND 9", "THREE MOONS", "60 FRAMES". The parts are
   still drawn, no smaller than he can tell. With a hundred designs in view, a name is written only where it
   lies clear. (`big-field`, `cf-field`, `scale`)
4. A reviewer finishes its turn: that part pulses once, and nothing else moves. A stalled part is cold and still.
   (`many`, `many-beat-mid`, `many-stalled`, `field-pour-mid`, `land-1`, `land-3`)
4a. He selects a conversation: the pieces and words outside its lineage step back, and every area keeps its
   colour. (`select-areas`)
4b. Machines: every piece wears its machine's letter and says where it runs or ran; a design wears a ring split
   by machine. Spend: every piece says what it has cost, in tokens, or in dollars on Savecraft's billed account.
   The same two are at the foot of a slate, and write under each epic there. (`lens-machines`,
   `lens-machines-far`, `lens-spend`, `lens-spend-billed`, `lens-slate-machines`, `lens-slate-spend`,
   `lens-slate-moons`, `lens-slate-field`)
4c. Untying a design is in its menu. (`untie-menu`, `untied`)
5. Ctrl+Z undoes his last change; in a text field it undoes his typing, as it does anywhere. (`undo`)

## 8. "Which one is that?"

1. Every piece has a title, whole, and a description: on hover, in its pane, and on the field when he is close.
   (`hover-live`, `hover-epic`, `hover-design`, `hover-seal`, `field-close`, `field-close-conv`)
2. Find finds anything by title, description, real name or code. (`find`)
3. A title that reads wrong, he renames. It sticks. (`retitle`, `retitled`)
4. "All 10 conversations", under the project card, has every conversation with its designs. (`list-all`,
   `hover-row`)

## 9. Arranging the field

1. He drags a conversation by its seal. It moves alone: the designs it steers stay where they are, and its
   cords stretch after it. (`move-seal-drag`, `move-seal-alone`, `moved-seal-alone`, `move-seal-in-scene`)
1a. He points at a cluster's name: it is a handle. He drags it, and everything in the cluster comes with it, each
   in its place; set down, a line says so, with Undo. Dragging the stone inside the cluster pans. Without a
   pointer, the name's menu moves it a step at a time. (`cluster-title-hover`, `cluster-move-drag`,
   `cluster-moved`, `cluster-move-menu`, `area-pan`)
2. He ties a design to another conversation. A confirmation says steering goes with it. (`menu`, `menu-tie`,
   `tie-drag`, `tie-confirm`, `tie-mid`, `retie-field`)
3. He unties one, and undoes it. (`untie-menu`, `untied`, `undo`)
4. Clusters follow where things are. He renames one, recolours it, files a conversation into it.
   (`cluster-drag`, `cluster-mid`, `cluster-done`, `cluster-menu`, `cluster-renamed`,
   `cluster-add`, `cluster-added`)
5. Reorganize, at the field's top right, suggests; he accepts one at a time. (`reorg`, `reorg-mid`, `reorg-some`,
   `reorg-all`, `reorg-from-pane`)

## 10. Six months on

Thirty conversations, a hundred designs. Seen whole it is six named clusters. He reads the rows under the project
card, or searches. (`scale`, `scale-list`, `scale-find`)

## 11. "Which project am I in, and what about the others?"

1. The project card, at the field's top left, names the directory and says what the project is, beside a live
   minimap of it. (`field`, `conv`, `bp`)
2. He clicks it. One card per project: minimap, path, description, and counts for building, ready and needs you.
   His own also says which account its directory spends from. (`projects`)

## Detail and help, on demand

Detail, Machines and Spend, three buttons at the field's bottom left, write each over the field until pressed
again. (`field-alt`, `field-machines`,
`field-spend`) Building now folds to one line under the project. (`list-off`, `list-peek`) "?" says what the marks on this screen mean, and its keys.
(`help-field`, `help-epic`, `help-design`, `bp-help`, `help-conv`, `work-help`)
