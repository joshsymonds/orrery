# Interactions: the desk

Every screen, control, gesture and state of the alchemical field on the desk, as the prototype in this folder draws
it. This is what gets built. Where the prototype and this file disagree, the prototype is wrong and should be fixed.

Each row names the frame that shows it: `/tmp/round11/alchemy/<name>-desk.png`. Frames marked *mid* are held partway
through a transition. Things marked † are invented data.

## 1. Vocabulary

| word | meaning |
|---|---|
| conversation | a chat with a model. Drawn as a round seal with a code (Mars, Venus). |
| design | a body of work a conversation steers. Drawn as a plate of seven cells. |
| part | one contract and the epic that builds it. Drawn as one cell, in a tree of start order. |
| cord | ties a conversation to a design it steers. |
| rod | joins a part to the parts it starts after. |
| cluster | pieces that stand near each other. Tinted cells, a border, a name. |
| project card | the card at the field's top left: the project, its switcher, and Building now under it. |
| left pane | an opened design: its slate (its epic graph over its blueprints), which fills the pane. One of its parts opens in place: its node grows in the graph. |
| right pane | an opened conversation. |
| work | a design, or a design with one of its parts opened, together with the conversation that steers it, with no field. |
| blueprint, sheet | one drawing of a design's contract: a page, a command's output, a request, a measure, a scenario. |
| pin | one thing that must be true, as a numbered balloon on the thing it is about. |
| trail | a translucent channel from an open pane to its piece on the field. |

## 2. Screens

There are three layouts, and a design's pane can be given the whole window from two of them. The hash says what is
open.

**A field is one project directory's.** Three projects have a field here: orrery, commonframe and savecraft.
Orrery's addresses are plain (`#field`, `#design:<id>`). Another project's are the same addresses under
`p:<project>/`: `#p:commonframe/field`, `#p:commonframe/design:cf-planet`, `#p:savecraft/design:sc-link+conv:scsec`.
A scene is in its own project's field whether or not the address says so (`#planet` opens in Common Frame's), and
once he moves the address carries the project. A project with no field here falls back to orrery's.

| layout | what is open | hash | frame |
|---|---|---|---|
| **the field** | nothing | `#field` | `field` |
| **one pane and the field** | a design | `#design:<id>` | `bp`, `design` |
| | a part, under its design | `#epic:<part>` | `bp-epic`, `epic` |
| | a conversation | `#conv:<id>` | `conv` |
| **work** | a design or a part, and the conversation that steers it | `#design:<id>+conv:<id>`, `#epic:<part>+conv:<id>` | `work`, `work-epic` |
| **the whole window** | a design's pane, from either layout above | either, with `+bp:full=1` | `full-r9`, `full-talk` |

A place clicked on the field adds `+new:<q>,<r>` (`new`). A place in the open design's blueprints can be linked
with `+bp:key=value,…` (section 14).

Scenes for the wireframe only, each a state of the same screen: `#needs`, `#accept`, `#land`, `#many`, `#tarnish`,
`#scale`, and seven moments of a design's blueprints filling in: `#mid`, `#pour`, `#done`, `#hmid`, `#measure`,
`#scenario`, `#sealed`. Something opened inside a scene follows a slash: `#mid/epic:<part>`.

### A design's pane is the thing from the field

A design's pane has to read as the plate he pressed, opened out. Four things say so, in every layout:

| | what | frame |
|---|---|---|
| **material** | the pane is a sheet of blueprint paper: the dark slate, ruled in squares, where the field is stone hexes | `cv-r9` |
| **frame** | a plain frame: one thin line round the sheet, for containment. (The design's progress is not on the frame: it is the closing circle on the tab) | `cv-r9`, `cv-moons` |
| **unfolding** | opening beside the field, the pane grows out of the plate where the plate stands: from the plate's place, size and hexagon to the pane's own, over 560 ms. Closing, it folds back into the plate. The beam is on the pane's edge all the while. With reduced motion both are a cut | `unfold-mid`, `unfold-late`, `unfold`, `fold-mid`, `fold` |
| **lift** | the sheet lies 6 px in from the window's edges with the field showing round it, under a deep shadow | `cv-r9` |

**Its title is one block,** which moves with the layout and is never drawn twice. It holds the plate (small),
with the design's progress round its sigil (section 5); its state ("BUILDING", "NEXT: INBOX BAND AND ANDROID",
"FINISHED DEC 5", "READY TO BEGIN"); close; the title; the conversation that steers it as a chip, its seal and
code; and "Whole window". Pointing at it gives the design's description. There is no other controls corner.

| layout | where the block is | how it is tied to the field | frame |
|---|---|---|---|
| beside the field | a folder tab on the pane's field-facing edge, in the pane's own paper, 150 px wide, standing out into the field at the height of the plate | the beam from the plate lands on it. It keeps its place while the field is panned, and the field's room begins past it, so no piece stands under it | `cv-r9`, `cv-moons` |
| work, and the whole window | docked in the slate's top left corner, over the tracks' names, whose column is widened to hold it (204 px; 216 in a roomy pane) | it carries the field with it: a picture, 86 px tall, of the place the design stands, with its plate, its parts, its seal and the areas round them. It is the field itself, drawn by the field's own code with its camera on the design, so a pulse or a landing shows in it. The picture is the way back: a press on it ("‹ The field") returns to the field there, as Esc does in work | `cv-work-r9`, `cv-work-moons`, `full-r9`, `full-moons`, `crop-back` |

The picture shows all of a design, its parts and its seal where they fit at a size that can be told; for a design
of many parts it shows the plate and what stands nearest it. In the whole window the block's button is "‹ Beside
the field" or "‹ Beside <code>" in place of "Whole window", and the conversation's chip is under the goal's card
(below), so the block does not carry it.

All the rest of the pane is the slate: the epic graph over a track for each blueprint (section 14). What else
the pane needs floats on the slate, where the slate is empty by its own structure.

| floats | where | holds | frame |
|---|---|---|---|
| **where it stands** | beside the field, the slate's top left corner, over the tracks' names (in work and the whole window that corner holds the title block) | up to three short lines, each only when it has something to say, and none of them what the timeline already says. An epic is named by its number, on its colour. **Now**: who is working on each epic in flight, on which machine, and since when ("④ implementer on vermissian · 2 m"); the step itself is on its node. **Next**: the stages it still has to pass ("④ gates, judge, review, release"). **Would bring it to you**: what would; no line when nothing would. A design with nothing in flight has no lines | `corner-lines`, `corner-lines-moons`, `corner-lines-many` |
| **The contract** | the foot of the tracks' names; in work and in the whole window, where there is no field to hold them, Find, "?", **Machines** and **Spend** stand with it | opens the contract in words (below). The two lenses write on the slate's epics as they do on the field (section 5) | `cv-r9`, `cv-work-r9`, `lens-slate-machines` |
| a change outside the contract | the foot of the road, between the two ends, only while it stands (14.9) | what changed, by which epic, and its two actions | `cv-r9`, `bp-stray-pill` |
| Let's begin | the foot of the slate, in the middle, on a proposal | starts every part | `proposal` |

Two other ways of filling that corner are drawn to compare, each at an address the wireframe alone reads:
`+bp:corner=stages` draws Now as each epic's six stages with the one it is in lit, and its age (`corner-stages`,
`corner-stages-moons`); `+bp:corner=step` draws Now as the step itself and Next as the epics that can start, by
name, both of which the timeline also says (`corner-step`, `corner-step-moons`).

The block's chip, by layout: beside the field a press opens that conversation at the right, and the two are then
in work; in work it does nothing, since the conversation is the pane at the right, and says whose it is; in the
whole window it is under the goal's card.

**The slate fills the pane's height.** Whatever height the graph and the tracks do not need is shared among the
tracks: a track with a close-up takes three shares and its close-up grows with it; with today or the goal chosen
each track takes two, and its sheet on the chosen end grows; a thin track takes one. A track's line stays through
the middle of what it holds. Round 9's five tracks fill the pane in every layout (`cv-r9`, `cv-work-r9`,
`full-r9`). With more tracks than fit, each keeps its least height and the slate scrolls under what floats on it,
as it scrolls under the pane's edge (`cv-moons`, `full-moons`). A design with no blueprints is its graph, as tall
as the pane (`ov-stage`). A design with no contract yet has no slate: its card, and in the middle what it is and
who steers it (`design-shaping`, `design-loose`).

**The contract, in words** (`cv-contract`, `full-contract`, `cv-moons-contract`, `bp-record`). One press on "The
contract" opens a card over the window, and everything that used to stack above the blueprints is in it:

| in it | |
|---|---|
| head | the design's plate, "A design · <state>", its title with "rename" (whose tip says who titled it and what it was first named), and Close |
| what it is | in bold, only what the slate does not show: "Proposed on <date>." or "No contract yet…"; then the design's description |
| **Steered by** | its conversation: seal, code, state, title; **Ask about this**, which opens it with this piece tagged in the composer; **Open**, or "open at the right". A design with none: **Start a conversation about this** |
| the record | Decisions, Start order, How, and What no capture checks |

A press outside it, Close, or Esc puts it away.

### The whole window

The two-thirds view is the default, and this stays beside it. The same pane, as wide as the window: no field, and
nothing else about it changes. "Whole window" in the pane's corner (`full-enter-mid`, `full-enter`). Esc, or
the corner's "‹ Beside …", gives it back
(`full-leave-mid`, `full-leave`, `full-work-leave`). It is reached from beside the field and from work.

**Its conversation is not a pane here.** It floats over the slate's right edge, and the slate never reflows for
it.

| state | look | does | frame |
|---|---|---|---|
| folded | a chip under the goal's card, on the chalk pillar: its seal, code, state and title | a press opens it, with the cursor in its composer | `full-r9`, `full-moons` |
| open | a panel 480 px wide (36% of a narrower window), 10 px in from the window's top, right and foot, over the slate: the conversation as it is at the right in work, with its header folded to one row, what was said, and its composer with the cursor in it | its close, or Esc, folds it to the chip again | `full-talk-mid`, `full-talk`, `full-talk-typed`, `full-moons-talk`, `full-talk-esc` |

Esc closes what was opened last, in this order: the contract in words; the open conversation; an opened track; an
opened epic; then the whole window.

Over 460 ms each column of the graph and each cell of a track moves and widens from the place it had to the one it
has now, while the pane widens; a group that is folded at one width and open at the other fades in, and the arrows
come last (`full-enter-mid`, `full-work-enter-mid`). With reduced motion it is a cut.

**What a pane's width decides,** with nothing about the slate redrawn. A pane under 1180 px wide is narrow (beside
the field or in work at 1440); a wider one is roomy (the whole window; beside the field or in work at 1920):

| thing | narrow | roomy |
|---|---|---|
| the tracks' names | 130 px beside the field; 204 px where the title block is docked over them | 170 px; 216 px docked |
| a whole node | 100 px at least: round 9's landed lines run five to seven lines at two thirds of 1440 | 150 px at least, and stretched: two or three lines with the whole window at 1440 and at 1920 (`full-r9`, `full-r9-1920`); three or four beside the field at 1920 (`cv-r9-1920`). Its words are a size larger |
| the chosen column | 190 px at least | the largest share of what room is left: 300 px for round 9 with the whole window at 1440, 425 px at 1920 |
| a close-up | 88 px tall at least, at half size or more; it grows with its track, and is drawn up to half as large again where the change is small enough | 132 px at least |
| the two ends | 118 and 160 px | they grow first, to 9% and 13.5% of the width |
| what folds | by the pane's width: the twenty-epic design is three groups at two thirds of 1440 (`cv-moons`) | one week of landings open with the whole window at 1440 (`full-moons`); every epic at 1920 (`full-moons-1920`) |
| an opened epic | 400 px at least | 520 px at least (`full-r9-epic`) |

### One pane and the field

- The pane takes two thirds of the window and the field one third: a design or a part at the left (`bp`,
  `bp-epic`), a conversation at the right (`conv`). The change of width is animated.
- **The corners.** The project card, Reorganize, Find and "?" stand in the corners of the field's third
  (section 3).
- **The beam.** The pane is joined to its piece by a translucent channel: wide at the pane's edge, closing round
  the piece. A design's or a part's is pale; a conversation's is its own colour. It reaches out after the pane has
  arrived (`trail-mid`, `trail-conv-mid`) and draws back when the pane closes (`trail-out-mid`). Nothing about it
  loops.
- **A beam never disappears.** It follows its piece on every frame as the camera moves, by his hand or by itself
  (`beam-fly-mid`). When the piece lies outside the field's room, the beam runs to the room's edge and ends in a
  marker: the piece's icon in a ring of the beam's colour, an arrow toward where the piece lies, and the piece's
  title beside it on the room's side (`beam-edge`). A marker takes the nearest seat along its edge where neither
  it nor its title lies over a piece, a piece's words, another marker or a corner control. Clicking the marker
  flies the camera to the piece, and the beam goes with it (`beam-fly-mid`, `beam-fly-done`).
- **Selecting lights the lineage.** Everything connected to the open piece is lit: its conversation, every design
  that conversation steers, and all their parts. Each lit piece wears a ring in the conversation's colour, and the
  cords and rods between them are drawn thicker. Everything else, cluster tints included, falls to 18%
  (`light-mid`, `light-design`, `bp-epic`, `conv`).
- **Hovering says the same, more lightly.** With nothing open: the hovered piece's lineage stays at full strength
  with rings at half, and the rest falls to 45% (`light-hover`). With something open: the hovered lineage rises to
  80% beside the lit one (`light-hover-other`). Hovering a row under the project card or a link in a pane does the
  same.

### Work: a piece and its own conversation

Opening a piece's conversation from the chip on its tab, or one of a conversation's designs from its **Steers**,
puts the two side by side and takes the field away (`work-enter-mid`, `work-enter`, `work-from-conv`).

| thing | rule | frame |
|---|---|---|
| the split | the piece has the left 60% of the window and the conversation the right 40%. At 1440 the slate is 863 px wide | `work`, `work-epic`, `work-hosts` |
| the divider | a 12 px strip between them with a brass grip. Dragging it moves the split, and both sides are drawn again as it moves; the piece keeps at least 42% of the window and the conversation at least 480 px (so at 1440 the piece has between 605 and 960 px). A double click returns it to 60 / 40. With the keyboard, focus it and press the left or right arrow. The split he set is kept while he works and from one pair to the next | `work-drag-mid`, `work-dragged`, `work-dragged-wide`, `work-tight` |
| no field | no pieces, no beam, no lineage rings | `work` |
| back to the field | a press on the picture of the field in the title block, or Esc, closes both panes and shows the field with the camera on the piece that was open and its family; the piece pulses once | `work-back-mid`, `work-back` |
| Find, "?", Machines and Spend | at the foot of the tracks' names, with "The contract". Find opens over the window | `work-find`, `work-help` |
| closing one side | closing the conversation leaves the piece beside the field; closing the piece leaves the conversation beside the field. Each is one pane and the field again | `close-right`, `close-left` |
| what needs him | the peach band crosses the top of the whole window, and both panes begin under it. It steps aside only while the part it is about is the open one, whose pane carries the Ask | `work-needs`, `work-ask` |
| a toast | at the foot of the piece's side, clear of the tracks' names |
| where the piece's side is narrow | Find is its glyph. Nothing else changes | `work-dragged`, `work-tight` |

Reorganize, the project switcher and Building now are the field's, and are reached by going back to it.

### No unmatched pair

A piece and a conversation are open together only when that conversation steers the piece. There is no state in
which they do not belong to each other, so nothing on screen has to say whether they do.

| he opens | while this is open | what happens | toast | frame |
|---|---|---|---|---|
| a design or part | a conversation that does not steer it | the pair switches: the piece opens with its own conversation, in work | "Closed: <the conversation's title>" | `switch-piece-mid`, `switch-piece`, `switch-work` |
| a design or part that no conversation steers | any conversation | the conversation closes; the piece opens alone beside the field | "Closed: <the conversation's title>" | `switch-none` |
| a conversation | a design or part it does not steer | the piece closes; the conversation opens alone beside the field | "Closed: <the piece's title>" | `switch-conv` |
| a design or part | its own conversation | work, with no toast | | `work-from-conv` |
| a link to a pair that does not belong together | | the piece opens with its own conversation | | |

Every such toast has **Undo** (and Ctrl+Z), which opens again exactly what was open (`switch-undo`).

The tab's chip, **Steered by** in the contract, and **Steers** are plain links. The first two open the
conversation; while it is open Steered by says "open at the right" in grey where Open was, and keeps **Ask about
this**. Steers opens a design at the left; the row of the design that is open says "open at the left". None is
ever lit, marked or greyed.

**A design with no conversation** opens beside the field. **Start a conversation about this** opens the create
card; creating the conversation moves the two into work (`design-loose`, `design-begin`, `design-begun`,
`loose-begin`, `loose-work`).

### Rules that hold in every layout

- **There is no bar.** The field and the panes run to the window's top edge.
- **A pane is one column at every width.** Its head runs across the top: what it is, what it is linked to, its
  description. Its content is underneath.
- **A part is never shown as a mark alone.** Wherever a part is referred to (a row, a chip, a card, a marker at
  the field's edge, a line over the field) its mark stands with its title, and with its one-line description
  where there is room. The same holds for a design and a conversation. The only marks without words are the
  pieces on the field seen from far off, and the dots of a minimap.
- **A part has one colour within its design,** and its mark wears it wherever the design's blueprints are in view:
  dashed before it starts, washed while it is built, solid once it has landed (section 14).
- Nothing on screen explains itself. Help is asked for (section 3).
- **The left pane is a design's.** A part never takes its design's place: it opens in place, as its node grown
  in the design's epic graph, and Esc folds it back (sections 6 and 7).
- Under 760 px wide the desk is not drawn; the phone has its own view.

## 3. The corners of the field

Four things stand over the field, each in a corner of the field's own room: the room between the panes, so they
move with the panes' edges and are never covered. Each has a translucent backing; the field shows through.

| corner | control | does | frame |
|---|---|---|---|
| top left | the **project card** | names the project; opens the switcher; holds Building now (section 4) | `field`, `list-off` |
| top right | **Reorganize…** | a quiet button; opens the proposals at the left (section 11). From a part or a design it closes that pane first. Not shown in a scene, while he is reorganizing or creating, or behind the open switcher beside a pane. | `field`, `reorg-from-pane` |
| bottom left | **Find** | opens Find | `find` |
| bottom left | **?** | help for what is on screen. Esc or its close button shuts it. | `help-field` |
| bottom left | **Machines**, **Spend**, **Detail** | the field's three lenses, each pressed on and pressed off (section 5) | `field-machines`, `field-spend`, `field-alt` |

Beside one pane the same four stand in the same corners of the field's third (`bp-epic`, `conv`). In work there
is no field: Find and "?" stand at the foot of the slate's names (section 2), and the rest are the field's.

**The project card, closed.** One row: a live minimap of this field (each cluster as its tinted cells, a white dot
for each part building, a peach dot for one that needs him, a dot in its own colour for each conversation, a
small brass or gold dot for each design); the directory's
name; one line saying what the project is; a chevron. Its path is in its tip. A click opens the switcher.

**The switcher** (`projects`). The card widens and lists one card per project, this one first.

| on each project's card | |
|---|---|
| minimap | larger. For this project, the live field. |
| name, path | the directory's name; its path in mono |
| description | one or two sentences |
| counts | building, ready, needs you. A zero is grey; "needs you" above zero is peach. |

This project's card also carries **spends from**: the account its directory is pinned to and that account's
windows. This is the only place usage shows outside a conversation's head. There is no usage chip, meter or
percentage anywhere else at the top level.

A project with a field shows that field as its minimap, with its real counts. A project this wireframe has no
field for (nix-config, gambit, Hookshot, mirror) shows invented blobs.

| control | does | frame |
|---|---|---|
| a click on another project's card | switches to it: the switcher closes, the field draws back and the other project's field comes forward from a little way off (560 ms), seen whole, and the card's head changes to that project (360 ms). The address becomes `#p:<project>/field` | `projects-open`, `project-switch-mid`, `project-switched`, `project-back` |
| a click on a project with no field here | a line says it is not drawn in this wireframe | |
| a click on the card's head, or Esc | closes the switcher | |

Each project's field is a whole field: its own conversations, designs, parts and clusters, Building now, "since you
last looked" at the centre, Find, panes, work, and blueprints from its plates (`cf-field`, `sc-field`,
`cf-open-design`, `cf-open-conv`, `cf-work`, `cf-epic`, `cf-landed-design`, `cf-since`, `cf-find`,
`sc-open-design`, `sc-work`). A conversation's head names its own project's directory. What he creates stands in the
project he created it in. Reorganize is offered on orrery's field only: the other two have no proposals drawn.

**Needs you has no permanent place.** When something needs him a peach band runs across the top of the field, and
the project card and Reorganize step down under it (`needs`). When nothing does, there is nothing (section 9).

**Help** is one overlay whose content follows what is open. There is no legend and no key bar on screen.

| what is open | help shows | frame |
|---|---|---|
| the field alone | every state's mark; what a seal, plate, cord, rod and machine letter are; the field's gestures and keys | `help-field` |
| a design or proposal | the six inks of a blueprint, each with a swatch; what a pin is; the sheets' keys | `help-design`, `bp-help` |
| a part | the six stages and who works in each; what "tasks" and "proven" count; then the design's section | `help-epic` |
| a conversation | what sits under its title; that a named piece opens, or is looked at; the pane's keys | `help-conv` |
| work | how a piece and its conversation go together, the divider; then the sections for what is open. It scrolls | `work-help` |
| Reorganize | what is drawn, Accept, Skip | |

## 4. Building now

It folds out under the project card, in the same card. Its chevron folds and unfolds it.

| mode | shows | frame |
|---|---|---|
| unfolded (default with no pane open) | Ready to begin, Building now, Since | `field` |
| opened out ("All N conversations") | the same, then every conversation with its designs, then put-away work and machines | `list-all` |
| folded | one line under the project: "N building", and "N ready to begin" when there is one | `list-off` |

With no pane open the field keeps clear of the unfolded card: the camera fits the field beside it. Beside a pane
it is folded, so the field's third stays clear. He can unfold it there (`list-peek`); it lies over the field, and
folds again when he opens or closes something. In work it is not shown.

Sections, in order. A section with nothing in it is not drawn.

| section | a row shows | click | frame |
|---|---|---|---|
| Ready to begin (brass border) | a proposed design's title, "N parts proposed by <code>" | opens the proposal | `accept` |
| Building now | per part: title; what the work is doing; who, on which machine, how long ago; bars for tasks and proven; its design. "Nothing is building." when none is. | opens the part | `field`, `many` |
| Since <when> | the first change since he last looked, and how many more | replays them | `since` |
| Conversations | code, state; title; description on up to two lines. Under it, each design that is not all landed: title and state. | opens it | `list-all` |
| Unattached | each design with no conversation | opens it | `list-all` |
| Landed and put away | a count | opens Find | `list-all` |
| machines | each host; red if overloaded. Hover lights what runs there. | none | `list-all` |

- What needs him is not listed here. The band says it (section 9).
- A stalled part is listed last in Building now and is not counted in the number (`many`).
- Hovering any row lights its piece in the field and dims the rest (`hover-now`). Hovering a design's row also shows
  its tip beside the card (`hover-row`).
- Rows take focus with Tab. Enter opens.

## 5. The field

### Pieces and their states

**Two marks are the same on every piece.**

| mark | is | frame |
|---|---|---|
| **progress** | one mark, in one colour (chalk white) everywhere: it traces the piece's own outline, from the top, clockwise, over a dim track, and never leaves the shape. A part's runs round the edge of its hexagon, as far as its requirements are proven. A design's runs round its circle, as far as its parts' work adds up to. It is also round the sigil in the title block. An epic's own colour is its fill and its number: which epic it is, never how far | `field`, `field-close`, `cv-r9` |
| **being worked on** | a pulse, once, for each real event: a step moving, a batch passing, a capture, a landing. Nothing loops. Between events a part's edge cools from white to pewter with the minutes since it last moved, so a stalled part is still and cold | `many-beat-mid`, `field-pour-mid`, `land-1` |

**A part** is a hex in its own colour (its number's colour in the design's blueprints) with its sigil; its
progress is its edge. It is in exactly one state.

| state | look | words under its title | frame |
|---|---|---|---|
| proposed | an empty mould, dotted | "proposed", when near | `accept` |
| not started | a faint tint of its colour; sigil in its colour; its edge a dim track | none | `field` |
| building | its colour as a wash; white sigil; its edge part traced | what the work is doing | `field`, `many` |
| stalled† | building, but no step is running: cold and greyed, its track dashed | "stalled: no step is running" | `many` |
| needs you | filled peach, two peach rings, a "?" | "needs you" | `needs` |
| landed | solid in its colour, dark sigil; its edge whole | none | `field` |
| a live check failed† | verdigris | what the work on it is doing | `tarnish` |

**A design** is a circle, its progress round its edge and its sigil inside, sitting among seven raised hexes. The hexes
are the same on every design in every state, and take the pop of their area's colour (below). It takes its state
from its parts.

| state | look | line under its title | frame |
|---|---|---|---|
| shaping (no contract) | its edge an empty track | "shaping", with a note if it has one | `field` |
| proposed | every part a mould | "N proposed · ready to begin" | `accept` |
| open | its edge part traced | "N building · N stalled · N of M landed" | `field`, `many` |
| needs you | peach glow | "needs you" | `needs` |
| landed | its edge whole; its parts are folded into it | "landed <when>" if recent, else nothing | `field` |
| a live check failed† | that part alone unfolds, in verdigris | "a live check failed" | `tarnish` |
| unattached | a dashed edge, no cord | "no conversation" | `field` |

**Where a design's parts stand** (`field`, `big-field`, `many`). By start order, round the plate. A part that
starts after nothing stands beside the plate: such parts are arrayed round it, to its right and its left by turns,
spread over each side, clear of the title under the plate and the cord over it. A part that starts after others
stands one step further out, in the direction of what it starts after. A **rod** runs straight from each part it
starts directly after, or from the plate. Rods are one neutral metal everywhere, dashed until what they lead to
has begun: a rod says only "starts after", and wears no area's or state's colour.

The suite checks start order three ways on every design whose slate is in view with nothing folded: it works out
the direct start-order edges from the data alone and asserts that the field's rods, the overview graph's arrows
and the timeline's layers are exactly those (`edges` in `shoot.mjs`).

**A design's area** (`field`, `big-field`, `scale`). Every design has its own area on the field: the cells it and
its parts keep, with one cell more all round, tinted, inside a fine dotted edge. A cluster contains its designs'
areas: an area is a deeper tint of its cluster's colour, and its design's hexes are the pop of that colour. A
design in no cluster has a neutral area. The area is named at every zoom: by the design's title under its plate
while titles are written, and from further off by a name of two or three words in the same place ("ROUND 9",
"THREE MOONS"), which a model writes with the title (here it is the head of the title). A cluster's name stands on
its upper border and an area's under its plate, so the two do not meet; from furthest off, where a hundred designs
are seen at once, an area's name is written only where it lies clear of every piece and every other name, what is
being built first.

**Nothing is too small to tell.** A part, a design and a seal each keep a least size on the screen (a part's hex
13 px, a design's circle 17 px, a seal 12 px), however far off he is, so a part's colour and sigil can always be
made out. No zoom hides a part.

**A conversation** is `working` (a dashed ring turns round it), `idle`, or `could not start` (a red cross). Its seal
is tied to each design it steers by a cord. A cord is drawn over everything it crosses, the design's own raised
hexes among them, from the edge of the seal to the design's circle, where its **knot** is; both ends are found
again whenever the camera moves, so the knot is on the cord and the cord is whole at every zoom, in Chromium and
in Firefox (`field`, `big-field`; `firefox.mjs` in the tools folder shoots the same scenes in Firefox). The knot is not a handle. A piece's machine is not on it: its letter shows only
under the Machines lens.

**A cluster** is settled, "naming…" while a piece is in his hand, or proposed (dashed, in Reorganize).

### What is written at each zoom

| camera scale | design | part | conversation | cluster | frame |
|---|---|---|---|---|---|
| under 0.36 | its area's short name, where it lies clear | nothing; the part itself is drawn, at its least size | code only if it is in no cluster | name, larger | `scale` |
| 0.36 to 0.55 | its area's short name | nothing; the part itself is drawn, at its least size | code | name | `big-field` |
| 0.55 to 0.85 | title, state line | title; building parts add one verb and an age ("writing · 4 m") | title, code | name | `field` |
| 0.85 to 1.2 | same | building parts say what the work is doing | same | name | `field-near` |
| 1.2 to 1.45 | adds its description | building parts add who, machine and age | same | name | `epic` |
| 1.45 and up | same | parts that are not building add their description | adds its description, above its title | name | `field-close`, `field-close-conv` |
| 1.9 and up | same | building parts add their description too | same | name | `field-close-live` |

Every piece has a title and a description. Titles are never cut. A description is also shown whenever its piece is
opened, at the top of its pane.

### Gestures

| gesture | on | does | frame |
|---|---|---|---|
| hover | any piece | a tip with its content. Lights its whole lineage, lightly. | `hover-live`, `hover-epic`, `hover-design`, `hover-seal`, `light-hover` |
| click | a part | opens it in the left pane, under its design's header | `epic-mid`, `epic` |
| click | a design | opens it in the left pane | `design` |
| click | a conversation | opens it in the right pane | `conv` |
| click | Orrery's mark | replays what changed since he last looked | `since-mid`, `since` |
| click | a cluster's name | opens the cluster's menu | `cluster-menu` |
| click | empty field | the create card, there (section 11) | `new` |
| drag | a conversation | moves it, alone; its cords stretch after it | `move-seal-drag`, `move-seal-alone` |
| drag | a design | moves it with its parts | `cluster-drag` |
| drag a design onto a seal | | asks to tie it there | `tie-drag`, `tie-confirm` |
| drag | empty field | pans | |
| wheel | anywhere on the field | zooms about the pointer, 0.2 to 2.2 | `field-near` |
| right-click, or Shift+Enter on a focused piece | a conversation or design | its menu | `menu` |

- A part cannot be dragged. Its place is its start order.
- A drop is never refused. The piece settles on the nearest clear place, and the ghost shows that place during the
  drag.
- Tips carry content only. No tip names a gesture.

### Tips

| piece | tip |
|---|---|
| building part | state and design; title; what the work is doing; who, machine, age; bars for tasks and proven |
| other part | state and design; title; description if it has one; one fact (landed as a tag, or what it starts after) |
| design | "a design" and its state line (how many building, stalled, landed); title; description |
| conversation | code, state, machine; title; description |
| Orrery's mark | "What changed since you last looked" |

A tip sits above its piece, or beside it when there is no room above.

### Over the field

| thing | when | frame |
|---|---|---|
| the project card, Reorganize…, Find, ? | always, in the field's corners (section 3) | `field`, `conv` |
| the needs band | something needs him, unless its own part is what is open at the left. In work it crosses the whole window | `needs`, `needs-epic`, `work-needs` |
| a peach marker: the part's mark, an arrow, its title | what needs him is off screen. A click opens it. | `needs-far` |
| a beam's marker: the piece's mark, an arrow, its title | an open pane's piece is off screen. A click flies there. | `beam-edge` |
| a parent's marker, the same | an open part's design is off screen | `many-stalled` |
| a toast with Undo | after any change, and whenever opening one thing closed another. It says what happened and nothing more. | `ask-done`, `switch-conv` |
| help | he asked for it | `help-field` |

Lenses, each a button at the field's bottom left, pressed on and pressed off (Esc puts either away). Machines
and Spend are also at the foot of a design's slate where there is no field, and there they write the same line
under each epic's title in the graph, in place of what it did (`lens-slate-machines`, `lens-slate-spend`,
`lens-slate-moons`, `lens-slate-field`):

| button | shows | frame |
|---|---|---|
| Detail | on every piece, in place of its state line: n/m landed, n/m proven and who, the release tag, the machine | `field-alt` |
| Machines | where every piece runs, or ran. A part and a seal wear their machine's letter on its colour, and their line says "on vermissian" or, for a part that has finished, "ran on vermissian"; a part not started says so and steps back. A design wears a ring split by where its parts ran, and its line is the split: "vermissian 3 · gnomon 1". A bar at the foot counts what is running on each machine and what is idle or done | `lens-machines`, `field-machines`, `lens-machines-far` |
| Spend | what every piece has cost: tokens where the project's account is a subscription, dollars where it is billed. A part's own; a design's, the sum of its parts'; a conversation's own. What has not started has cost nothing. A bar at the foot sums designs and conversations. Every figure is invented† | `lens-spend`, `field-spend`, `lens-spend-billed` |

## 6. An opened design (left pane)

The left pane belongs to one design, and all of it is the design's slate: two thirds of the window beside the
field, the left 60% in work, or the whole window. Section 2 says what floats on it and where; section 14 is the
slate itself.

| thing | when | where | frame |
|---|---|---|---|
| the slate: the epic graph over a track for each blueprint | it has epics | the whole pane. A design with no blueprints drawn is the graph alone | `bp`, `work`, `many-design` |
| its tab: plate and state; title; the steering conversation's chip. And in the slate's corner: way back, "Whole window", close | always | the tab on the pane's field-facing edge (in the corner, where there is no field) | `cv-r9`, `work` |
| no conversation | it has none | the chip is "No conversation · Start one", which opens the create card for a conversation about this design (section 11) | `design-loose`, `design-begin`, `design-begun` |
| The contract | it has epics | the foot of the tracks' names; it opens the contract in words: description, Steered by, the record | `cv-contract`, `bp-record` |
| a change outside the contract | only when an epic changed something no sheet names | floating over the foot of the road (section 14.9) | `bp-stray` |
| **Let's begin** | proposed | floating at the slate's foot; starts every part (section 10) | `proposal` |
| no contract yet | it has no epics | no slate: the card, and in the middle its title, "No contract yet…", its description and Steered by | `design-shaping` |

Blueprints are drawn here for three real designs (round 9, hosts push and host capacity) and for four on other
projects' fields (section 14). Any other design shows its epic graph alone (`design`, `many-design`).

## 7. An opened part, in place in its design (left pane)

A part never replaces its design, and it is not another page. When a part is opened, from the field, from Building
now, from its title in the design's graph or from anywhere else, the left pane is still its design, whole, and the
part's node in the epic graph is grown in place (`bp-epic`, `work-epic`, `epic-grow`, `proposal-part`). It is the
same move as opening a track (14.1): the thing he pressed grows where it stands, and everything else steps back.

| what | how it stands with a part opened | frame |
|---|---|---|
| the part's column | 400 px or more wide, with a brass band; its node holds the part (below) | `epic-grow`, `epic-building` |
| every other epic | a short node, its number and two or three words, at less than half strength, and full strength under the pointer, with its whole title and its line as its tip. A press opens that one in its place | `epic-many`, `epic-sibling` |
| the tracks the part changes | first, at full strength, each with a close-up of what the part changed there and its sentence | `bp-epic`, `epic-building-low` |
| every other track | under them, at less than half strength | `bp-epic` |
| the two ends | as always (14.0) | |
| the road | scrolled so the part's column is in view; what that pushes out is in the bubbles (14.0) | `epic-building`, `big-epic` |
| Steered by, Ask about this | in the contract; they attach the part, not the design | `conv-about` |
| the Ask | in the grown node, under the part's description, when the part needs him (section 9) | `ask`, `work-ask` |

**The grown node.** In the part's colour, edged as its state is: solid once landed, washed in a white ring while
it is built, outlined when it can start, dashed while it waits.

| in it | when | content | frame |
|---|---|---|---|
| head | always | its number; its sigil; its title, with "rename"; a cross that folds it | `epic-grow` |
| description | always | its one or two sentences | `epic-grow` |
| Now | building, stalled, or a check failed | see below | `epic`, `epic-building`, `many-open` |
| what is next | building | what comes after this step; what would bring it to him | `epic` |
| one line | where it has something to say | landed: the day, where that falls among the other landings, and what it did (14.0). Waiting: "after <epics>". Building: only a capture that was not kept or was taken a new way | `epic-grow`, `bp-epic-landed`, `epic-inert` |

Nothing in it says how it stands in a word, and there is no "Named: …": what the part was first named is the tip
of "rename".

| he | then | frame |
|---|---|---|
| presses an epic's title in the graph, or opens a part from anywhere | its node grows from the box it had to the one it has now, the columns beside it close up, and the tracks reorder. 380 ms | `epic-grow-mid`, `epic-grow` |
| presses Esc, or the node's cross | it shrinks back the same way, and the design stands where its work is | `epic-fold-mid`, `epic-fold` |
| presses another epic | that one grows and this one shrinks, together | `epic-sibling-mid`, `epic-sibling` |
| chooses another column (a press on it, the arrow keys on the timeline, Start, the goal) or a station in another epic's column | the part folds, and the design stands at that column | `epic-leave`, `epic-station` |
| opens a part of another design | the pane changes over, as for any new piece | |

Esc folds an opened track first, then the part, then closes the pane (in work: goes back to the field). With
reduced motion every one of these is a cut.

**On the field, while a part is open beside it** (`epic`, `bp-epic`):

- the left pane's beam runs to the part;
- the part's design is marked as its parent: its plate takes a white bezel and a wider ring than the rest of the
  lineage wears;
- the rods from the design to the part, through any parts between them, are thickened and laid in a pale channel
  as wide as the beam's end, so the beam reads as carrying on from the part back to its design;
- the camera holds the part and its design together whenever both fit the field's room with their words clear.
  When they do not (a deep part of a large design), the lit rods run to the room's edge and the design's marker
  stands at that edge, at the nearest clear seat: its mark in a ring, an arrow toward it, and its title. A click
  flies to the design (`bp-epic`, `many-open`, `many-stalled`).
- a part that has landed in a design that has all landed is folded into its plate, so the beam runs to the plate
  (`bp-epic-landed`).

The **Now** block:

| line | content |
|---|---|
| what | the live step in plain words: "writing the host-call drive" |
| who | role, machine, age |
| stages | Plan, Build, Gates, Judge, Review, Release. Past ones gold, the current one white. |
| bars | tasks done of planned; requirements proven of total |
| machine | the host's cpu, memory, disk, net |
| the engine's record | closed by default, and it says what it holds, not how many. Open: planner turns with their outcome, and every task. A task's state is its look: gold with a tick once done, lit with a white edge while it is built, plain before (`epic-engine`). |

A stalled part's Now block is dashed and cold. It says how long since it last moved and that its conversation was
told, and offers one button, "Hand it to the planner" (`many-stalled`).

## 8. An opened conversation (right pane)

Two grounds, so the head never reads as a message. The **head** is dark, edged in the conversation's colour at the
top and in brass at the foot, with a shadow onto what is under it; it is set in labels, mono figures and meters. The
**transcript** is the page ground, in reading type, and scrolls under the head. The **dock** is fixed at the foot.

### The head

| row | content | frame |
|---|---|---|
| title row | the seal, with an arc that turns round it while the conversation works; code; state (`working` in yellow with three dots, `idle`, `could not start` in red); what it is doing now, while working; its directory; the title with "rename"; a **chevron** that folds and unfurls the head; **Find** (`/`); **More**; close | `conv-top` |
| note | only for a conversation that could not start: why, in red | `conv-failed` |
| **Steers** | one block per design: plate, title, state, **Open** (it opens at the left, and the two are then in work). A plain link: the block of the design that is open says "open at the left" where Open was (section 2). | `conv-top`, `work-from-conv`, `work-hosts` |
| about | its description. What it was first named, where that differs from its title, is the tip of "rename" | `conv-top` |
| **machine band** | the word MACHINE, the host's name, then four meters in a fixed order: **cpu, memory, disk, net**. Never "load". | `conv-top`, `conv-water` |
| **account band** | the word ACCOUNT; the account's mark, name and group (a press would open "Use another account for this directory"); its windows: 5h, 7d, Fable (or 1d, 7d, 31d spend for a billed account); why this conversation has it: `default`, or a pin glyph and the prefix that pins it; then, at the end, **context** and **usage** | `conv-top`, `conv-water` |

**A meter** (machine band): its name in its series colour (cpu sky, memory pink, disk flamingo, net sapphire); a trace
of its last twenty readings; a bar; its value. At 75% the bar, trace and value turn yellow; at 90% red and bold
(`conv-water`: vermissian's cpu). A reading arrives every 2.6 s and the bar slides to it while the trace steps on
(`conv-tick-mid`). With reduced motion the values change without sliding.

**A window** (account band): its name in its series colour, ten counted blocks, its percent. Blocks, where the
machine's bars flow: the two bands are siblings and cannot be mistaken. The same yellow at 75% and red at 90%.
The two bands' first columns are the same width, so meters and windows start on one line.

**Context**: five blocks of twenty and its percent; green under 60%, yellow under 80%, red from there. Its tip gives
tokens of the window. **Usage**: tokens on a subscription, billed dollars on a billed account; a press would open
the Usage panel.

**A machine that does not answer** is drawn down: its name struck through in red, "not answering", no meters
(`conv-failed`).

**More** holds: Open in a new window; Find in this conversation; Fold the header, or Unfurl the header; Mark
seen; Archive; What the marks mean (`conv-more`). None has a key.

**The head is the same at every width.** Alone beside the field, at two thirds, and in work, at 40%, it has every
element: the title row with the chevron, Find and More as full buttons, Steers as full blocks, the description,
the machine band and the account band. Where it is narrow (under 620 px, as at 40% of 1440) it wraps onto more
lines and drops nothing: the seal, code and state stand beside the buttons; what it is doing and its directory
take the next line; the title the one after; each design it steers takes its own line; the machine's four meters
stand two by two under the host's name; the account's windows take a line, and its reason, context and usage the
next (`work`, `work-hosts`, `work-dragged-wide`). Dragged wider, it is one line again (`work-dragged`).

**The head folds.** It has two states, full and folded, and the rule is the same at every width.

| | |
|---|---|
| opening a conversation | always shows the full head (`conv-top`, `head-unfurled`) |
| folds when | he scrolls the transcript (`head-fold-mid`, `conv-folded`), or types in the composer (`head-typing`); or he presses the chevron, or More > Fold the header |
| unfurls when | he clicks the folded row anywhere but a button, clicks its chevron, or More > Unfurl the header (`head-unfurl-mid`, `head-unfurled`) |
| never | unfurls by itself. Scrolling back to the top, sending, a reading going red: none of them reopen it. It stays folded until he asks, or opens another conversation. |

**The folded row** keeps, in this order: the seal, smaller, with its working arc still turning; code and state; the
title on one line, cut with an ellipsis if it must be; the context's blocks and percent; a chip "steers N"; a red
chip for each machine meter at 90% or over, naming it and its value (`head-red`: "cpu 96%"); the chevron, pointing
down; Find; More; close. The context's own colour carries its level (red from 80%). What it was doing, its
directory, "rename", Steers' blocks, the description and both bands are in the full head only. The red chips follow
the live readings, so one appears or goes while the head stays folded.

At two thirds the row is one line (`conv-folded`). Where the pane is narrow it is two: the seal, code and state
beside the buttons; under them the title, with the context and the chips at its right (`work-folded`,
`work-revised`). The buttons keep their words at both widths. "steers N" is a plain grey chip.

A scroll the page itself makes never folds the head: when what was said changes height under him (a font arrives,
the divider moves) it is put back where it was.

**The motion.** Folding: everything under the title row closes up into it over 320 ms while the row's chips fade
in and the chevron turns. Unfurling is the reverse over 380 ms. The transcript takes the room as it frees. With
reduced motion both are cuts.

### The transcript

One row per item: the time in a gutter at the left, then the item. Like for like with today's reader.

| item | drawn as | frame |
|---|---|---|
| day rule | the local day, centred between two hairlines | `conv-top` |
| new rule | "new since you looked", in lavender | `conv` |
| **you** | a block on raised ground with a mauve rail: person icon, YOU, then the words | `conv-top` |
| **you, from the phone** | the same block with a phone icon in place of the person icon. No words are added; the icon's tip, on hover or focus, says "from your phone". | `conv-phone` |
| **reply** | plain Markdown at the column's width: paragraphs, headings (sky), lists (sky markers), tables, bold, emphasis, inline code (flamingo on a well). | `conv-reply`, `conv-water-mid` |
| a piece it names | a chip: the piece's mark, title and state. A design or part this conversation steers opens at the left, as do other conversations at the right | `ask-conv` |
| **a piece another conversation steers** | its chip has a dashed edge and does not open the piece. A click hangs a small card under the chip: the piece's mark, state and design, title, what it is doing or its description, its bars, and "Steered by <code>, not by this conversation." The card's cross, Esc, the chip again or a click anywhere else puts it away. It never opens a second pane and never changes what is open | `peek`, `peek-work` |
| **a blueprint it attaches** | a card: the drawing small, "A BLUEPRINT" or "REVISION 2", the sheet's name, **Open**, which shows that sheet at that revision at the left | `work`, `work-revised` |
| his words on a pin | his turn carries a chip "on pin 1 · <sheet>" | `work-revised` |
| live reply | a reply still arriving ends in a yellow caret | `conv` |
| thinking | one dashed line, "thinking" | `conv-mid` |
| **tool call** | one line: its kind's icon in its series colour (search sky, change pink, run flamingo, read sapphire, delegate rosewater; an engine tool teal), the tool's name in blue, its input cut to one line. Then, when it has them: `+N −M` for an edit; a red ✗ if it failed; "running" in yellow; "finished · 6m" for a sub-agent. | `conv-top`, `conv-water-end` |
| its result | a call with a result is a button: it opens to the result in a well under the line, and folds again. A failed result is red. | `conv-run-open`, `conv-water` |
| a long result | shows its first lines (12, or the count the item carries) and "Show all N lines"; then "Show less" | `conv-mid`, `conv-result-all` |
| code in a result | syntax colours: keyword mauve, string green, number peach, call blue, type yellow, comment grey | `conv-mid` |
| **edit** | opens to its diff: removed lines on red, added on green, each with its sign in a gutter; code coloured | `conv-diff`, `conv-water-end` |
| **run** | three or more calls in a row are one line: "4 tool calls", the tools with their counts, a trail of one dot per call (grey ok, red failed, yellow running). It opens to a line per call, each opening to its own result. | `conv-top`, `conv-run-open` |
| **sub-agent** | a tool call of kind delegate: its name, what it is for, "running" or "finished · 9m" | `conv`, `conv-water-end` |
| **a question it asks** | a block in the conversation's colour: ASKS, the question, one button per option with its number key. Picking one says it as his turn. It is the conversation's own question and is not "needs you": no peach, no band, no count. | `conv-ask`, `conv-ask-done` |

A conversation with no transcript shows none (`conv-empty`).

### The dock

| row | when | content | frame |
|---|---|---|---|
| running under it | something runs under the conversation | one line each: icon, who, what it is for, how long | `conv` |
| needs band | a part of its needs him | the question, and Answer | `ask-conv` |
| state line | working | a yellow dot, "working", **Interrupt** (`Esc`) | `conv` |
| composer | always | "Say something to <code>", Send | `conv` |
| **About tag** | only when "Ask about this" on a part's or design's pane brought him here | a labelled tag in the composer: ABOUT, the piece's sigil and title, and a cross that removes it | `conv-about` |

Opening a conversation any other way (its seal, its row under the project card, "Open" on a link) puts nothing in
the composer, whatever is open at the left (`work-plain`). With a pin picked at the left the composer carries
"ABOUT · pin 1 · <design>" (section 14; `work-pin`). Sending a message is drawn only for his words on a pin.

## 9. Something needs him

Rare. Only an act that cannot be undone, giving up on a change, or a change of scope reaches him. Everything else the
model handles and reports. A stalled part, a failed check and a failed start do not need him.

When one does, all of these show at once (`needs`):

- a peach band across the top of the field: the question, one line of why where there is room, **Answer**. The
  project card and Reorganize step down under it. In work the band crosses the top of the whole window and both
  panes begin under it (`work-needs`);
- the project card's minimap shows a peach dot where it is;
- the part is filled peach inside two peach rings, and says "needs you"; so does its design;
- off screen, the part's marker stands at the field's edge in peach: its mark, an arrow toward it, and its title
  (`needs-far`);
- its conversation, when open, carries the question above the composer (`ask-conv`).

While its part is open at the left, the band and the marker step aside: the Ask is in the pane. With anything
else open, the band stays over the field (`needs-epic`).

Peach appears nowhere else in the product.

The Ask, in the part's pane (`ask`):

| line | content |
|---|---|
| question | the question, and which conversation asks |
| the difference | two short facts side by side |
| choices | one button each, worded as the action it starts; under each, what follows |
| recommendation | last |

A click on a choice carries it out. The peach drains, the part pulses once, the band goes and the corners step
back up, and a toast says what is now happening, with Undo (`ask-mid`, `ask-done`, `ask-done-field`).

## 10. A proposal

A design whose parts are proposed. It is ordinary: nothing about it is urgent, and nothing in it is marked special.

1. It appears under the project card as "Ready to begin", calm, in brass (`accept`).
2. On the field its parts are empty moulds in start order, and "Let's begin" sits under them (`accept`).
3. Opening the design gives the proposal: its blueprints first, with Both in place of Now (the ghost and the
   target together, since nothing is built), then its parts, and **Let's begin · starts all N** fixed to the foot
   of the pane over a blurred edge, at every scroll (`proposal`, `proposal-foot`).
4. Opening a mould grows that part in place in the graph, with the tracks it will change first
   (`proposal-part`).
5. A goal with nothing to show it is done blocks the button, and the foot says why (section 14; `planet-blocked`).
6. **Let's begin**, on the field or in the pane, starts all of it. Quicksilver runs down the rods; the first part
   is building at once and the rest stand ready behind it; the pane becomes the design's and the sheets keep the
   revision he accepted (`accept-mid`, `accept-done`, `proposal-begin`).

Accepting cannot be partial, and there is no second question after it. What matters about a proposal has to be
readable in its blueprints.

## 11. Other flows

**Since you last looked** (`since-mid`, `since`). From the Since row under the project card, or Orrery's mark. Each change pulses on its
piece in turn, then a card lists them. Hovering a sentence lights its pieces; a chip opens its piece.

**Getting to something.**

| way | does | frame |
|---|---|---|
| Find | by title, description, real name or code. Landed work that was put away is found too. Enter opens the first. | `find`, `scale-find` |

**Creating from empty field.** Nothing is created without a title and a description: not a conversation, not a
design, and so no contract or epic, since those come from a design.

1. He clicks empty field. A dotted line runs from that place to the nearest conversation, and a card beside the
   place offers two things (`new`):
   - **Ask <code> for a design here**, which hands the design to that conversation;
   - **Start a new conversation here**.
2. Either way the card asks one line: "What should it build?" or "What is it about?" (`new-design`, `new-conv`).
   For a conversation it also offers a symbol and a colour, each with a "random" choice that is the default; the
   ghost seal on the field takes what he picks.
3. **Draft.** A model writes a title and a description from his line and the card shows both, editable
   (`new-design-draft`, `new-conv-draft`). The conversation drafts for a design; a small model for a conversation.
4. **Create** or **Start** is disabled while either field is empty, and an empty field is outlined red
   (`new-design-blocked`). Enter does the same as the button.
5. A design appears where he clicked, tied to its conversation, and opens at the left (`new-design-mid`,
   `new-design-done`). A conversation appears where he clicked and opens at the right (`new-conv-mid`,
   `new-conv-done`). Esc, or a click elsewhere, at any step leaves nothing behind.

**A conversation for a design that has none** (`design-loose`, `design-begin`, `design-begun`). "Start a
conversation about this" in the design's pane opens the same card at the draft step, with a place beside the
design, the design's title, and a drafted description. The same rule holds: no title or no description, no
conversation. Once it is started, the design and its new conversation are in work (`loose-work`).

**Moving** (`move-seal-drag`, `move-seal-alone`, `moved-seal-alone`, `move-seal-in-scene`, `cluster-title-hover`, `cluster-move-drag`, `cluster-moved`,
`cluster-move-menu`, `area-pan`). Pieces move on every field as it stands and at every moment of a design's
filling; only a replay of something that happened, and the field at scale, are fixed.

| he drags | what moves | what does not |
|---|---|---|
| a conversation's seal | that conversation, alone. Its cords stretch to follow it | the designs it steers and their parts, which stay where they are; the cluster it stands in |
| a design, by its plate or by its title | the design and its parts | |
| a cluster, by its name | everything in it, each keeping its place among the others | |
| the stone, inside an area or out of it | nothing: the field pans | |
| a part | nothing: its place is its start order | |

Moving a whole group is the cluster's name's job, and nothing else's. A cluster is picked up only by its name. The name is a handle: it wears a small move mark, takes a grab cursor,
brightens under the pointer, and lifts (larger, edged white, over a shadow) while everything in it is in his
hand. A press on it without a drag opens its menu, which has **Move everything in it** with four buttons, a step
each, for moving it without a pointer. Whatever is set down takes the nearest clear place, and every move leaves
a toast with Undo (and Ctrl+Z); setting something down where it was moves nothing and says nothing.

**Tying** (`menu-tie`, `tie-drag`, `tie-confirm`, `tie-mid`, `retie-field`). Drag a design onto a seal,
or the menu's "Tie to…". A confirmation says which conversation will steer it, which building parts go with it, and
that its place stays. Steering moves with the tie. A design tied to a conversation far away leaves its old cluster.

**Untying** (`untie-menu`, `untied`). The design's menu has "Untie from <code>"; the knot is not grabbed. The design keeps its
place.

**Renaming** (`retitle`, `retitled`). "rename" beside a title in any pane turns it into a field. Enter or Save keeps
it. An empty title is not kept. His title stays until he clicks "hand back", which lets the model write it again.

**Clusters** (`cluster-drag`, `cluster-mid`, `cluster-done`). They form from nearness alone.
Moving a piece regroups them: old cells and name fade out as the new fade in.

| control in a cluster's menu | does | frame |
|---|---|---|
| name field, Rename | his name for it. It survives pieces joining and leaving. | `cluster-renamed` |
| six swatches | its colour | `cluster-renamed` |
| Let Haiku name it | hands the name back. Shown only when he has named it. | |
| Add a piece… | lists every conversation and unattached design outside it. Picking one puts it inside; a conversation goes alone, and what it steers stays where it is. | `cluster-add`, `cluster-added` |

**Reorganize** (`reorg`, `reorg-mid`, `reorg-some`, `reorg-all`, `reorg-from-pane`). The left pane lists proposals; the field shows each
as ghosts, a dashed line from where the piece is, and a dashed border. Each has Accept and Skip. Nothing moves until
he accepts one. There is no "accept all".

**Undo** (`undo`, `switch-undo`). Every change leaves a toast with Undo, and so does every opening that closed
something else. Undo on the toast, or Ctrl+Z, undoes the last one, and the one before it, back to the start of
the sitting. Ctrl+Z never fires while a text field has the focus.

**Work moving** (`land-1`, `land-3`, `many-beat-mid`). A real move warms its part and pulses it once. A landing turns
it solid and flush and closes its circle; a pulse runs home along the rods; when the last part lands, the parts
fold into the design, whose circle closes.

Nothing moves by itself. There are no looping animations. With reduced motion, every change is a cut.

## 12. Keys

There are three. His words: "I find myself trying to type in chat boxes and instead triggering annoying keyboard
shortcuts."

| key | does | when |
|---|---|---|
| **Esc** | closes what was opened last, or steps back: help, a card he is looking at, the switcher, a menu, a lens, a pin's note, the contract in words, a conversation open over the whole window, an opened track, an opened part, the whole window; then, in work, back to the field at the piece; beside the field, the pane. On the bare field, back to the whole of it. In a text field it leaves the field | everywhere |
| **`←` `→`** | the column before, the column after; the road scrolls to keep it in view | only while the timeline itself has the focus: he pressed on it, or tabbed to it. A thin brass line round the slate says it has |

| **Ctrl+Z** | undoes his last change, and the one before it, back to the start of the sitting | everywhere but in a text field, where it is the field's own undo |

Nothing else is bound, and **no key fires while a text field has the focus**: the composer, Find, a pin's note, a
title, the create card. `keys.mjs` in the tools folder checks it: a sentence beginning with each key that was once
a shortcut is typed into each of six fields, and each is pressed with nothing focused in four layouts; nothing
changes.

What a browser gives is kept, since it is not a shortcut: Enter in a text field sends or saves that field; Enter
on a focused piece or button presses it; Tab moves the focus.

Every action a key once did is a press:

| was | is now |
|---|---|
| `/` | **Find**, at the field's bottom left; at the foot of the tracks' names in work and in the whole window; in a conversation's head |
| `?` | **?**, beside each Find |
| `F` | **Whole window**, in the pane's corner |
| `M` | the chevron in a conversation's head, or a click on its folded row |
| `[` `]` | a track's name, or one of its stations, opens that track |
| Space | a row of Building now opens that part; the band's **Answer** opens what needs him |
| a code's letters | Find |
| `l` | the chevron on Building now |
| Alt, `h`, `$` (held) | **Detail**, **Machines**, **Spend**, at the field's bottom left: pressed on, pressed off |
| `‹` `›` and Play, in the slate's corner | a press on the column itself; the arrow keys on the timeline. Play is gone |
| 1, 2, … on a question | the option's own button |
| a letter, in the whole window | the conversation's chip under the goal |
| arrows on the divider | drag it |
| "Move with the arrow keys" | drag the piece |
| 1 to 0 (wireframe only) | the scene's address |

## 13. Not drawn

These are needed and are not in the prototype.

- Sending a message, and a conversation's reply arriving; queued and sending messages.
- Find in a conversation: its field and its marks. The button is drawn.
- The Usage panel, and "Use another account for this directory". Their buttons are drawn.
- A billed account's band (1d, 7d, 31d spend; usage in dollars), and a limited account's line.
- Transcript items of today's reader that are not drawn: notices, engine folds (Brief, Engine), check rounds, event
  and cron blocks, step cards, design record lines and question threads, the compaction rule, the interrupted line.
- The fields of nix-config, gambit, Hookshot and mirror. Clicking one of them says it is not drawn. Reorganize on
  Common Frame's and Savecraft's fields. Work that spans two projects.
- Putting landed work away, and bringing it back.
- Steering by hand: pause, stop, kick, retry. He says these to the conversation. Only "Hand it to the planner" is
  drawn, on a stalled part.
- A proposal that carries a real decision. It would use the Ask block of section 9 inside the proposal card.
- Editing a description after creation. Only titles are edited in place.
- The model's draft arriving. The card shows it at once.
- Blueprints for any design but round 9 and hosts push (and the two that stand only in their scenes). Every other
  design says so in its pane.
- Swapping the sides in work, so the conversation has the wider one. The divider reaches 42% for the piece.
- On the phone, work and the blueprints: the phone's designer has those.
- A conversation that could not start has a look and a tip but no pane content of its own.
- The engine's record for any part but `fleet-skew-engine`.

## 14. A contract as its blueprints

A design's contract is drawn. It is a few sheets, each one real artifact; an epic graph across the top; under it a
track for each sheet, from today to the goal, with a station wherever an epic changes that sheet; and what must be
true is a numbered pin on the thing it is about. The rules and the reasons are in `CONCEPT.md` and
`BLUEPRINT-RULES.md`. This section is every control and state. It is the same in a design's pane and in an epic's,
beside the field and in work.

A place in the blueprints can be linked: `+bp:key=value,…` with `sheet` (a sheet's id; it opens that track), `at` (a
column: `today`, `p:<epic>` for a landing, `now`, `f:<layer>`, `goal`), `unfold` (a group to show opened:
`g:<its first epic>` for a week of landings, `g:next` for the plan's later layers; several joined by `|`), `rev`,
`note` (a pin, with its note open) and `text`.

Seven designs have blueprints. Three are Orrery's own and real, on orrery's field: round 9, hosts push, and host
capacity (a change with no interface; scenes `backend`, `backend-mid`). Four are invented and stand on their own
projects' fields, part built on an ordinary day: on Common Frame's, a new planet (`#p:commonframe/design:cf-planet`;
as proposed, `#planet`), 60 frames while flying (`#p:commonframe/design:cf-flight`; `#flight`) and three moons, the
large one, with twenty epics and ten blueprints (`#p:commonframe/design:cf-moons`); on Savecraft's, a guessed link
code (`#p:savecraft/design:sc-link`; `#ato`). `#planet-mid`, `#flight-mid` and `#ato-mid` are the ordinary day with
the camera on that design.

### 14.0 The overview: the epic graph over the tracks

What a design's pane is (section 2 says how it fills the pane and what floats on it). One slate, with nothing
written on it about itself: no
counts, no captions about how it is drawn. Those are under "?".

**State is in the marks. Words say only what a mark cannot,** and no two lines on the slate say the same thing.
Nothing here prints "landed", "building", "can start" or "not judged yet": a node's edge and fill, a station's
ink, a track's line and a pin's balloon say those. What is written is a day, how one step stands to its
neighbours, what a step did, or what it waits on. **Nothing counts.** No ratio stands for a state: the goal does
not say how many pins hold, and an epic does not say how many of its requirements are proven. A gold pin holds and
a plain one does not yet, on its sheet. A pin that failed names itself, in its own words, on its sheet and as one
line on the epic that broke it.

**The two ends** (`ov`, `big`, `end-hover`, `end-goal`, `end-today`). Start and the goal are two pillars, from the
top of the slate to its foot. They are held in place: the road between them scrolls, and they do not. Each is
named at its head in the same type as an epic's title, at the same size; the pillars carry the emphasis, the
goal's the more. Neither has a glass or any other mark: the whole pillar is pressed.

| end | look | says | press |
|---|---|---|---|
| Start, at the left | a stone pillar: a faint stone ground between two thin stone lines. Down it, on every track, that blueprint whole and small, as it stood | "Start · Nov 26": the day of the capture before the first epic. It is fixed, and is not today | anywhere on it chooses the start: the pillar turns brass, and every track is the height of its sheet |
| The goal, at the right | a chalk pillar, the wider and the brighter: a pale ground between two dashed chalk lines. Down it, every blueprint whole as the goal draws it, in the colours of the epics that add to it, larger than at the start | "The goal"; once it is reached, "The goal · reached Dec 5" | anywhere on it chooses the goal, the same way |

A thumbnail on a pillar opens that track there (14.1). The pillar's head brightens under the pointer.

**The road,** between the ends, left to right, shared by the graph and every track:

| column | holds |
|---|---|
| landed | one column for each landing, in the order they landed, whatever the plan's order |
| now | one column holding every epic being built, stacked. A white tick on its top edge marks where the work is |
| next | the next layer of the plan |
| after | the layers that follow it, a column each |

One column is chosen: the one he pressed. With none pressed, a design stands where the work is, or at its goal if
nothing has been built; with a part opened (section 7) it stands at that part's column. The chosen column is the
wide one, with a brass band down every track.

**Compression, then a longer window** (`big`, `ov-stage`, `ov-hosts`). Where the road fits between the ends, all
of it is shown whole. Where it does not, it is compressed by distance from now, and only as far as it must be:

| step | what changes |
|---|---|
| 1 | an epic away from now is its number and a short title of two or three words; its whole title and its line are its tip, and it is whole again in the chosen column. "Now" and the next layer stay whole |
| 2 | groups fold, the farthest from now first. The landings of one week are one group: its dates and its epics' numbers. The plan's layers after the next one are one group: "later" and their numbers. The chosen column stands out of its group, whole, with the rest of the group folded on either side of it |
| 3 | what still does not fit is beyond the window, and the road scrolls to it |

| control | does | frame |
|---|---|---|
| the wheel, over the epic graph | scrolls the road sideways. At either end of the road the wheel scrolls the pane again, as it does anywhere else | `big-wheel`, `big-wheel-end`, `big-wheel-past` |
| a press on a column; `←` `→` while the timeline has the focus | choose that column, or the one before or after; the road scrolls to keep the chosen column in view | `big-step`, `big-step-right` |
| a bubble under an end | appears only while columns are beyond that edge of the window. It says how many epics are there by how they stand, and wears each one's number on its colour: "3 landed", "2 building · 9 to come". A number is filled once landed, washed with a white edge while built, outlined before. A press scrolls most of a window that way | `big-bubble`, `big-bubble-right` |
| press a folded group | opens the whole of it into its columns, short nodes each; its first column carries "fold". It stays open until he folds it | `big-group`, `big-after`, `ov-stage-group` |
| "fold" | folds it again | `big-group-folded` |
| choose a column inside a folded group | that column stands out of the group, whole and wide; the rest of the group stays folded beside it | `big-col`, `big-step`, `ov-hosts` |
| choose a column inside a group he opened | it widens where it stands | `big-group-col` |

The road opens with where the work is, and the column after it, in view, and then stays where he left it. It
rests with a column beginning at the window's left edge. An end that columns have scrolled under casts a shadow on
them, so a column cut at an edge reads as running under it.

**The epic graph** (`ov`, `ov-plan`, `ov-proposal`, `ov-planet`, `ov-stage`, `big`):

| thing | look | its line, under its title |
|---|---|---|
| a node | an epic: its number on its colour (fixed at acceptance) at the head of its whole title | |
| landed | a solid edge and a wash | the day; where that falls among the other landings ("first", "before Inbox band" where it landed ahead of an earlier epic of the plan, "same day as Android", "1 day after Android"); what it did, in words its title does not already say ("added 2 tables and a seat kind to the store, and the account to serve's log"); and, only when it happened, "its second batch kept no capture" or "captured a new way since its second batch", and each of its pins that failed, by name, a line each: "failed: A host that can't be read shows its name and no meters, never 0%". A design with no blueprints gives its tag in place of what it did |
| building | a wash inside a white ring | what is being done to it now, and the same note about a capture; "needs you" when it does; "stalled: no step is running". Then each of its pins that failed, by name (`ov-pin-failed`, `full-pin-failed`) |
| can start | an outline | nothing: its title says what it will do |
| waits | a dashed outline | "after Records and Web held card": the epics it waits on that have not landed |
| a live check failed | as landed | what failed |
| an interface epic | a heavier edge | |
| a short node | the number and the short title, in the same edge and wash. Its tip is its whole title and its line. Pressing it anywhere chooses its column, where it is whole and its title opens the epic | |
| a number in a group or a bubble | the epic's number on its colour: solid if it has landed, outlined if it has not | |
| an arrow | from an epic to each epic that starts after it: solid once the first has landed, dashed while it has not. Straight across to the next column. Past other nodes it runs under them; the arrows that leave one node share a lane. To or from a folded group it is drawn to the group, once. On a compressed slate only the arrows into epics that have not landed stand; an arrow between two landed epics is drawn while either is pointed at | |
| a column's line | thin, from under its nodes down through every track to its stations | |

**A track** for each blueprint (`ov`, `ov-planet-low`, `big-tracks`). Tracks are in order: those an opened part
changes, then those an epic in flight changes, then those an epic still to come changes, then those that are done.

| thing | look |
|---|---|
| its name, at the left | its kind's mark and its whole name; "side effect" where it is one |
| its line | from today to the goal, and it is the track's progress: solid as far as its last landed station, washed from there through what is being built, dashed after that. A finished track is solid to the goal. A sheet nothing captures has a double line |
| its ends | on the two pillars: the whole sheet as it is today, and, larger, as the goal draws it |
| a station | wherever an epic changes this sheet, a **shadow** of the change: the changed part of the sheet, small, with the epic's number on it. Solid in the epic's colour once it has landed; washed while it is being built; a dashed ghost while it is to come. In a folded group, one shadow of everything the group's epics did to the sheet, with their numbers |
| a station in the chosen column | the shadow grown to a close-up, at half size or more, with what its epics did not change faint around it; under it each epic's number and one sentence of what it did or will do on this sheet |
| no station | the line passes through: that epic changes nothing here |
| a thin track | a track with no station in the chosen column is its name, its line and its shadows, one line high |

| control | does | frame |
|---|---|---|
| press a node or a column's head; `←` `→` on the timeline | chooses that column: it widens, its shadows become close-ups and the tracks it does not touch go thin | `ov-step`, `big-next`, `big-next-tracks`, `big-goal` |
| press a node's title | opens that epic in place (section 7) | `epic-grow` |
| hover or focus a node, or a number in a group | its arrows and its stations light; the epics at the far end of its arrows stay in view; the rest dim | `ov-hover-node`, `ov-stage-hover`, `big-hover` |
| hover a station or a number on a track | its epic's node and arrows light, and that epic's number on every other track | `ov-hover-station`, `big-hover-number`, `ov-hosts-hover` |
| press a station, a number on a track, a track's end or its name | opens that track in place, at that column (14.1) | `ov-open`, `big-open` |

A design with no blueprints drawn shows its graph alone, between the two ends (`ov-stage`, `ov-stage-group`).

### 14.1 An opened track

The track he pressed stays where it is, with its line and its shadows, and brightens. The drawing opens directly
under it, edge to edge, across the pillars, as large as the pane's width allows up to half as large again, and
larger still (to 1.7) where the pane has height left over (`cv-r9-open`, `full-r9-open`, `full-moons-open`,
`full-r9-open-1920`). "Fold it back" is in the drawing's head, beside Picture. Every other track goes thin. It grows over 380 ms, the other tracks' heights and the drawing's
moving together (`ov-grow-mid`), and "Fold it back", Esc, or the track's name folds it the same way (`ov-fold-mid`,
`ov-back`). A number on a thin track, or a track's name, opens that one in its place
(`big-open`, `big-open-system`, `big-open-map`).

### 14.2 A sheet's head, and the lines under it

| control | does | state |
|---|---|---|
| kind and name | "WEB PAGE · A conversation's header, on the web" | "· side effect" where it is one |
| revision `‹ 1 of 2 ›` | steps through the drawing's revisions | proposals only, on a sheet his words have revised; the end button is dim |
| Full size / Fit | draws the sheet at 1:1 inside its frame, to drag sideways; Fit returns | only where the room is under 80% of the sheet's width (`work-dragged`) |
| How it was checked | opens, over the drawing, the drafter's own check of this sheet: the picture it took of its first draft, the picture of the draft that reached him, what the judge found hard to read and hard to tell apart, and what was changed | on a sheet that carries its check (`check`) |
| Picture | the whole sheet over the window, as large as it allows, with its criteria. A click outside, Close or Esc puts it away | every sheet (`picture`, `picture-text`) |

A sheet has no legend and no caption about how it is drawn. "?" shows the blueprint language: every ink, mark, pin,
node, line and group, with a worked example (`language`). The drafting model is given the same reference.

Under the head, when they apply:

| line | when | frame |
|---|---|---|
| what a measure measures, in a line: its fixed scene, machine and runs | a measure | `flight-mid` |
| "Restyled by <epic>; looks aren't judged." with Show / Hide the two pictures | an epic changed style files and left the outline alone | `bp-restyled` |
| "REVISED" and one sentence of what changed | a revision after the first, on a proposal | `bp-revised`, `planet-revised` |

A sheet nothing captures says so by its track's double line, by never showing anything as built, and by its
pins, which say they can't be judged (`bp-phone`, `bp-tui`, `big-open-map`).

### 14.4 Its regions

A sheet is drawn at its own width (900 units for a page) and scaled to its room: 1.0 at two thirds of 1440, about
0.9 in work at 60%. Its pins and the words under it never scale.

How a region looks depends on the moment shown and on where the work has reached.

| state of a region | look | when |
|---|---|---|
| stays as it is | stone, dim, a thin line | every moment |
| there at the start | stone, a thin solid line, a faint ground | at the start |
| there at the start, and goes | stone, dotted, its words struck. A tag says where it goes ("moves into the account band") or "goes" | after the start, until the moment a part removes it |
| the goal, not reached at this moment | chalk: a bright dashed line with no fill; `+` on a line of text | after the start, until the moment a part adds it |
| added by a part still to come | that part's colour as a dashed line over a fine hatch, with its number in an outlined tab | a moment past where the work has reached |
| a skeleton | a solid, empty outline in an interface epic's colour, with its number | from that epic's landing until a later epic fills it |
| built by a part being built | that part's colour: a solid line and a wash, with its number in a filled tab | from the moment its batch passed |
| built by a part that has landed | filled solid in that part's colour, with dark words | from its landing |
| changed by two parts | the newest value under stripes of both colours, with both numbers | from the second |
| varies between captures | grey dots, "varies between captures" | every moment |
| won't be built | the thing drawn, under a red hatch; "WON'T BE BUILT", why, and how it is checked | after the start |
| won't be built, and nothing can check it | the same with a dashed edge and "unchecked: …" | after the start |

The three layers differ in value and in how they are drawn, not only in hue: today is dim and thin, the goal is
bright, dashed and empty, and what is built is filled. A part's number stands on everything in its colour.

| kind | a region is | frame |
|---|---|---|
| web page, phone screen | a box at its place, with the page's own words; the phone's inside a phone's frame | `col-here`, `bp-web`, `bp-phone` |
| terminal screen, command output, request and answer, config, schema, code shape | a line of text: `+` for what comes, `−` and struck for what goes | `bp-tui`, `backend-pools`, `ato-mid-answer`, `backend-slice`, `backend-cost`, `planet-row` |
| in conversation | one turn: who speaks and what is said. An answer that goes is struck; an answer that comes is chalk until its part lands; a tool it reads is a mono line | `planet-ask`, `planet-mid-ask` |
| who calls whom | one call: an arrow between lanes; thin stone today, dashed chalk for the goal, thick in a part's colour once built, with the part's number at its tail | `backend-mid`, `ato-mid-link`, `bp-seq` |
| a fault, step by step | one beat in its lane; the fault's lane is white; steps, not seconds | `backend-burst`, `bp-fault` |
| a world | one shape on a figure: an orbit, a disc, a belt, a basin. An outline until a part makes it, then filled in that part's colour, with its name and one line beside it on a leader | `planet`, `planet-mid` |
| **a number to measure** | one step toward a band on one axis. The start is a histogram and a stone line; the goal a chalk dashed band; each part a step in its colour over its number and title, with a whisker for the spread of its runs. A step smaller than its spread is dashed grey, "within noise", "credited to no one". A step away from the band is verdigris and hatched, "a step back". A part to come is an outline in its colour reaching the band, "still to come". Moment by moment the value climbs: "at this moment: 21.6 ms". Less can be better: the band is then at the bottom | `flight`, `flight-mid`, `flight-mid-1`, `flight-drift` |
| **a scenario to run** | one path on a small map of what talks to what, inside its lines of trust. The start is every probe that gets through; the goal a chalk dashed barrier across each; a part to come shows its barrier hatched in its colour and "still open: to be sealed"; a sealed path has its barrier solid in a part's colour and "sealed: the probe fails" with the part's number and title. A threat with no probe is grey, "unchecked: nothing probes it", and is never sealed | `ato`, `ato-today`, `ato-mid`, `ato-revised` |

### 14.5 Pins and the title block

| thing | look | press |
|---|---|---|
| a large pin | a 34 px balloon with its number, on its region; 22 px where the sheet is drawn under 0.8 of its size, so it does not cover the words beside it | opens a note on it, or puts it into what he is writing (14.8) |
| a small pin | a 22 px balloon | the same |
| no ruling yet | brass outline | |
| holds | gold, with a tick | |
| failed its last judging | pewter, dashed, with a cross | |
| the judge could not tell | dotted, with a question mark | |
| picked | a brass ring | press again to let go |
| not the opened part's | a quarter as bright | |

Pins are numbered on each sheet from 1 in reading order, from the top left. Pins are not drawn at the start. A pin shows
no verdict later than where the work has reached: a judge has ruled only on what is built. A pin on a sheet nothing
captures never shows a verdict. A pin's tip gives its words, what the title block says of it, and which requirement
of which part it is.

The title block is under the sheet, at full size at every scale. In number order: a large pin has 16 px bold words,
a small pin 13 px. A pin's balloon says how it stands, so the line under its words says only the rest (`bp-done`,
`ov-open`, `bp-phone`, `planet-mid`):

| the pin | its line |
|---|---|
| holds | "since ④ landed, Dec 4" or "since ④'s third batch, Dec 5": the capture at which a judge first passed it, named by its epic's number and which of that epic's batches it was. Before that, where it failed first: "failed at its first batch" |
| failed, or the judge could not tell | at which capture, and "judged at the next batch of ④ Head" while its epic is still being built |
| no ruling yet | when there will be one: "judged at the next batch of ④ Head", or "judged when ⑨ System map lands"; at an earlier column than the work has reached, "first judged at ④'s third batch, Dec 5" |
| can't be judged | what stops it: "can't be judged: nothing captures this phone screen yet" |

What two or more pins of the sheet share is said once, over them: "All since ④'s third batch, Dec 5", "Both
since …", or, for some of them, with their numbers: "Pins 2, 3 since …". Each pin then keeps only what is its own. After its line a large pin says how
it will be seen ("on its own host and on another"), and "moved" if a revision moved its region. Then, at a small
scale, each thing that won't be built, with its hatch; and each region more than one epic changed, with its stripes, "Changed in turn" and their
titles in order, and "The release merged them." where it did. What is drawn there is what the later one made.

A region's tip names each epic that changes it and, for each, the day it landed, "built so far, in a batch",
"fixed its outline" or "to come".

### 14.6 A goal with nothing to show it is done

A sheet with a dashed grey edge: "NOTHING SHOWS THIS IS DONE", the goal in his words, the conversation's question,
and what it offers (`planet-blocked`).

| control | does | frame |
|---|---|---|
| an offer ("Bosun's first words name nothing else within 4 AU") | adds it where it belongs (here: a ninth pin on the conversation with Bosun), removes this sheet, shows that sheet with "new" on its tab | `planet-offered` |
| Leave this goal out | drops the goal and this sheet | |

While one stands, Let's begin is dim and the foot says "1 goal has nothing to show it's done".

### 14.8 Forming: his words on a pin, and a revision arriving

| step | what happens | frame |
|---|---|---|
| the conversation checks its own drawing first | before the card, a block in its transcript: "CHECKED ITS OWN DRAWING · 2 drafts", what a judge found hard to read and hard to tell apart in the picture of its first draft, and what it changed | `check-work` |
| the conversation attaches a sheet | a card in the transcript: the drawing small, "A BLUEPRINT", its name, Open | `work`, `check-work` |
| he presses a pin, beside the field | a note opens under the pin: "ON PIN 1 · its words", a box, Cancel, "Send to Sulphur" (dim while empty). Enter sends; Esc cancels | `bp-pin` |
| he presses a pin, in work | the composer at the right gains "ABOUT · pin 1 · <design>" with a cross, and takes the cursor; Enter sends | `work-pin` |
| he sends, before acceptance | his turn in the transcript, marked "on pin 1 · <sheet>"; the reply; a "REVISION 2" card | `work-revised` |
| the revision arrives | the sheet is drafted again from the left behind a bright rule (900 ms); then "REVISED" and "revision 2 of 2" fade in; the sheet's tab says "new"; the pin whose region moved says "moved" | `bp-revise-mid`, `bp-revised`, `work-revised` |
| he sends, after acceptance | "Sent to the planner, about pin 1." with Undo. The engine kicks the planner, naming the pin | |

Work is where forming belongs: the drawing and the conversation that revises it are both in view.

### 14.9 A change outside the contract

Nothing outside the contract changes. That is the default and nothing lists it. When a part does change something
no sheet names, it is said once, in a red-edged card that floats over the foot of the road, between the two ends,
only while it stands: "CHANGED OUTSIDE THE CONTRACT", what changed, and "by" the epic's number and title. The last
track keeps its foot clear for it, so on a slate that fits its pane it covers nothing (`cv-r9`, `full-r9`). On a
slate longer than its pane it is its label alone, a red pill at the road's foot, and a press on the label opens
it and closes it (`bp-stray-pill`, `bp-stray-open`).

| control | does | frame |
|---|---|---|
| Hand it to the planner | it goes; "Handed to the planner to put back." with Undo | `bp-stray`, `cv-banner-gone`, `full-banner-gone` |
| Keep it as a side effect | it goes; a new side-effect track joins the others and opens, with what went; "Kept. It's a side-effect blueprint now." with Undo | `bp-stray-kept` |

It shows only at a moment at or after the change. Red here is "outside the contract"; it is never peach. What
no capture checks is in the contract in words, under "What no capture checks" (`bp-record`).

### 14.10 Work arriving

| moment | on the sheet | on the field | frames |
|---|---|---|---|
| a batch passes | each region it changed fills from the left in the part's colour, 620 ms each, 110 ms apart, left to right; its edge is white while it fills | the part's cell pulses once; its colour runs home along its rods (700 ms); its circle and the design's close a little further | `bp-pour-mid`, `bp-pour-done`, `field-pour-mid` |
| a part lands | a sheen crosses each of its regions (640 ms, 70 ms apart) and the wash is solid after | its cell flashes white and turns solid; its circle closes; a gold pulse goes home, and the design's circle closes that much | `bp-land-mid`, `bp-land-done` |
| the last part lands | the same | the field's own landing: the design's circle closes and its parts fold into it | `land-1`, `land-3` |

With reduced motion each is a cut. Nothing repeats. In work only the sheet's half is seen.

### 14.11 On the field

A design's blueprints are not drawn on its plate: the six vessels round it are gone, and so is the segmented rim.
What the field says of a design's work is the trace round its circle, and round each part's edge (section 5). A part's hex wears
the same colour its number has in the blueprints: a dashed outline before it starts, a wash while it is built,
solid once it has landed (`field-mid`, `bp-epic`).

### 14.12 What the server would have to send

Per design: its sheets in order, each with a kind, a name, whether it is a side effect, whether anything captures
it, whether its ghost was captured or drawn, and its revisions with one sentence each. Per sheet and revision: its
regions, each with a stable key, its place or its text, and whether it stays, goes, comes, varies or won't be built
(with why and how that is checked). Per pin: a number, a requirement, a part, a sheet, a region key, its words,
whether it is one of the few that matter most, and its verdicts by capture. Per design: the series of captures in
order (the base; each passed batch and each landing, with its part; whether bytes were kept; whether the command
changed), and for each capture and region, which part's own diff touched it. For a part that has not started: which
regions its contract says it will change, so a moment still to come can be drawn. What is held: counts by kind, what no
capture reaches, and each change outside every sheet with the part that made it. The record: decisions with who
made each, start order, limits on how. His words on a pin, as a row write before acceptance and a kick to the
planner after.

Per epic, for the overview: a short title of two or three words beside its title, written when the epic is planned;
the day it landed; which epics it starts after; and, for each sheet it changes, one sentence of what it will do
there and, once it has landed, one of what it did, written from the landing's diff. What a landed epic's line says
about order ("first", "before Inbox band", "1 day after Android") the client works out from those days and the
plan's order; the server sends no such words. Per capture: the day, so a pin can say since when it has held.
The model that writes what an epic did is told to say what the epic's title does not: the fact it added, or what
it left for the others. A sentence that restates the title is a wasted line.
