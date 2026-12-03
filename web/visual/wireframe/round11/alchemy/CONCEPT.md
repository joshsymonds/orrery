# Round 11, concept: the alchemical field (tenth version: no bar, and a head that folds)

The project is a flat, edgeless field of cut stone with Orrery's mark at its centre. Conversations stand on it as
beads, each under a title with its code. The work they steer hangs from them on cords, as plates and cells that begin
as empty moulds, fill with quicksilver, and land as gold. The field's first job is to show which work is being built
right now and what that work is doing.

Open `index.html`. It is a working prototype of the desk. Every screen, control, gesture and state is listed in
`INTERACTIONS.md`, which is what gets built. Journeys: `JOURNEYS.md`. Screenshots: `/tmp/round11/alchemy/`.

Earlier versions: `../alchemy-v1/` (first), `-v2/` (flat, with motion), `-v3/` (perspective; rejected), `-v4/`
(clusters), `-v5/` (titles and descriptions), `-v6/` (work moving toward shipping), `-v7/` (an IDE: help on demand,
required words, creation, trails, pane widths), `-v8/` (beams, lineage, links), `-v9/` (the conversation pane), `-v10/` (matching; the last version with a bar).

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
