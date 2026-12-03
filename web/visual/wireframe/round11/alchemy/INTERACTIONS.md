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
| left pane | an opened part or design. |
| right pane | an opened conversation. |
| trail | a translucent channel from an open pane to its piece on the field. |

## 2. Screens

The app is one screen: the field, with up to two panes over it. The hash says what is open.

| what is open | hash | left | right | frame |
|---|---|---|---|---|
| nothing | `#field` | nothing | nothing | `field` |
| a part | `#epic:<part>` | the part | nothing | `epic` |
| a design | `#design:<id>` | the design | nothing | `design` |
| a conversation | `#conv:<id>` | nothing | the conversation | `conv` |
| a part or design, and a conversation | `#epic:<part>+conv:<id>` | the part or design | the conversation | `epic-conv` |
| a place clicked | `…+new:<q>,<r>` | as before | as before | `new` |

Scenes for the wireframe only, each a state of the same screen: `#needs`, `#accept`, `#land`, `#many`, `#tarnish`,
`#scale`. Something opened inside a scene follows a slash: `#many/epic:<part>`.

Rules that hold on every screen:

- **There is no bar.** The field runs to the window's top edge, and so do the panes. The controls stand in the
  field's own corners, over it, and stay there whatever panes are open (section 3; `field`, `epic`, `conv`,
  `match`).

- The left and right panes open and close apart from each other. Closing one never closes the other
  (`close-left`, `close-right`).
- **Widths.** One pane open takes two thirds of the window and the field one third (`epic`, `conv`). Both open:
  thirds, the part or design, the field, the conversation (`epic-conv`). Every change of width is animated
  (`width-mid`).
- **A pane is one column at every width.** Its head runs across the top: what it is, what it is linked to, its
  description. Its content is underneath. Nothing sits side by side.
- The field is always visible beside the panes, and the camera moves so what is open sits in that room. If
  everything the open piece belongs to fits there with titles drawn, all of it shows; if not, the pieces that have
  panes show.
- **Beams.** Each open pane is joined to its piece by a translucent channel: wide at the pane's edge, closing round
  the piece. The left one is pale; the right one is the conversation's colour. It reaches out after the pane has
  arrived (`trail-mid`, `trail-conv-mid`) and draws back when the pane closes (`trail-out-mid`). Nothing about it
  loops.
- **A beam never disappears.** It follows its piece on every frame as the camera moves, by his hand or by itself
  (`beam-fly-mid`). When the piece lies outside the field's room (he panned or zoomed away, or the field is a
  third wide and the piece stands elsewhere), the beam runs to the room's edge and ends in a marker: the piece's
  icon in a ring of the beam's colour, with an arrow toward where the piece lies (`beam-edge`, `beam-edge-both`,
  `beam-narrow`). Clicking the marker flies the camera to the piece, and the beam goes with it (`beam-fly-mid`,
  `beam-fly-done`). With both panes open, each beam does this by itself.
- **Selecting lights the lineage.** While a part, design or conversation is open, everything connected to it is
  lit: its conversation, every design that conversation steers, and all their parts. Each lit piece wears a ring in
  the conversation's colour, and the cords and rods between them are drawn thicker. Everything else, cluster
  tints included, falls to 18% (`light-mid`, `light-design`, `epic`, `conv`). With a part or design and a
  conversation open, both lineages are lit.
- **Hovering says the same, more lightly.** With nothing open: the hovered piece's lineage stays at full strength
  with rings at half, and the rest falls to 45% (`light-hover`). With something open: the hovered lineage rises to
  80% beside the lit one (`light-hover-other`). Hovering a row under the project card or a link in a pane does the same.
- **Matching.** With both panes open, they either match or they do not: the piece at the left is steered by the
  conversation at the right, or by another one.

  | | matching (`match`, `match-design`) | not matching (`unmatched`, `unmatched-part`) |
  |---|---|---|
  | left pane's **Steered by** | lit: a 2 px edge and a fill in the conversation's colour, a glow, and the mark, a link glyph with "open on the right", where Open was | unlit: grey edge, no fill, its seal greyed, its code grey; the button reads **Open <code> instead** |
  | right pane's **Steers** | the block of that design is lit the same way and carries the same mark: "open on the left", or "its part is open on the left" | no block is lit |
  | the two beams | both in the conversation's colour, and bridged: the cord from the seal to the design, and the rods on to the open part, become a wide channel in that colour, so one band runs from pane to pane through the field | the left beam is pale, the right in its conversation's colour, and nothing joins them |
  | lineage | one family lit, in one colour | two families lit, each in its own conversation's colour |

  Steers blocks are quiet (grey edge, no fill) unless one matches, so a lit block always means a match. When the
  panes fall into a match, from either side, both marked rows flash once together and the mark lands on each as the
  bridge thickens: opening the conversation from the left pane (`match-left-mid`), opening a design from the right
  pane (`match-right-mid`), or "Open <code> instead" (`match-instead-mid`, `match-instead`).
- Nothing on screen explains itself. Help is asked for (section 3).
- Opening a part or a design replaces whatever was in the left pane. Opening a conversation replaces whatever was in
  the right pane.
- Under 760 px wide the desk is not drawn; the phone has its own view.

## 3. The corners of the field

Four things stand over the field, each in a corner of the field's own room: the room between the panes, so they
move with the panes' edges and are never covered. Each has a translucent backing; the field shows through.

| corner | control | does | frame |
|---|---|---|---|
| top left | the **project card** | names the project; opens the switcher; holds Building now (section 4) | `field`, `list-off` |
| top right | **Reorganize…** | a quiet button; opens the proposals at the left (section 11). From a part or a design it closes that pane first. Not shown in a scene, while he is reorganizing or creating, or behind the open switcher at a third. | `field`, `reorg-from-pane` |
| bottom left | **Find** `/` | opens Find | `find` |
| bottom left | **?** | help for what is on screen. Esc, `?` or its close button shuts it. | `help-field` |

With one pane or two the same four stand in the same corners of the narrower field (`epic`, `conv`, `match`).

**The project card, closed.** One row: a live minimap of this field (each cluster as its tinted cells, a white dot
for each part building, a peach dot for one that needs him, a dot in its own colour for each conversation, a
small brass or gold dot for each design); the directory's
name; one line saying what the project is; a chevron. Its path is in its tip. A click opens the switcher.

**The switcher** (`projects`, `projects-third`). The card widens and lists one card per project, this one first.

| on each project's card | |
|---|---|
| minimap | larger. For this project, the live field. |
| name, path | the directory's name; its path in mono |
| description | one or two sentences |
| counts | building, ready, needs you. A zero is grey; "needs you" above zero is peach. |

This project's card also carries **spends from**: the account its directory is pinned to and that account's
windows. This is the only place usage shows outside a conversation's head. There is no usage chip, meter or
percentage anywhere else at the top level.

A click on another project's card would switch to it (not drawn: a line says so). A click on the card's head, or
Esc, closes the switcher.

**Needs you has no permanent place.** When something needs him a peach band runs across the top of the field, and
the project card and Reorganize step down under it (`needs`). When nothing does, there is nothing (section 9).

**Help** is one overlay whose content follows what is open. There is no legend and no key bar on screen.

| what is open | help shows | frame |
|---|---|---|
| the field alone | every state's mark; what a seal, plate, cord, rod and machine letter are; the field's gestures and keys | `help-field` |
| a part | the six stages and who works in each; what "tasks" and "proven" count; the pane's keys | `help-epic` |
| a design or proposal | how its parts are listed; what beginning a proposal does; the pane's keys | `help-design` |
| a conversation | what sits under its title; that a named piece opens; the pane's keys | `help-conv` |
| a part or design and a conversation | both sections | `help-both` |
| Reorganize | what is drawn, Accept, Skip | |

## 4. Building now

It folds out under the project card, in the same card. `l` folds and unfolds it.

| mode | shows | frame |
|---|---|---|
| unfolded (default with no pane open) | Ready to begin, Building now, Since | `field` |
| opened out ("All N conversations") | the same, then every conversation with its designs, then put-away work and machines | `list-all` |
| folded | one line under the project: "N building", and "N ready to begin" when there is one | `list-off` |

With no pane open the field keeps clear of the unfolded card: the camera fits the field beside it. While any pane
is open it is folded, so the narrower field stays clear. He can unfold it there (`list-peek`); it lies over the
field, and folds again when he opens or closes something.

Sections, in order. A section with nothing in it is not drawn.

| section | a row shows | click | frame |
|---|---|---|---|
| Ready to begin (brass border) | a proposed design's title, "N parts proposed by <code>" | opens the proposal | `accept` |
| Building now | per part: title; what the work is doing; who, on which machine, how long ago; bars for tasks and proven; its design. "Nothing is building." when none is. | opens the part | `field`, `many` |
| Since <when> | the first change since he last looked, and how many more | replays them | `since` |
| Conversations | code, state, machine tab; title; description on up to two lines. Under it, each design that is not all landed: title and state. | opens it | `list-all` |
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

**A part** is in exactly one state.

| state | look | words under its title | frame |
|---|---|---|---|
| proposed | an empty mould, dotted | "proposed", when near | `accept` |
| not started | lead, dashed | none | `field` |
| building | quicksilver, a bright ring, a glow, a machine tab. White when it just moved, cooling to pewter. The fill rises with requirements proven. | what the work is doing | `field`, `many` |
| stalled† | building, but no step is running: cold, dashed, no ring | "stalled: no step is running" | `many` |
| needs you | filled peach, two peach rings, a "?" | "needs you" | `needs` |
| landed | gold, flush, no shadow | none | `field` |
| a live check failed† | verdigris | what the work on it is doing | `tarnish` |

**A design** takes its state from its parts.

| state | look | line under its title | frame |
|---|---|---|---|
| shaping (no contract) | dashed rim | "shaping", with a note if it has one | `field` |
| proposed | every part a mould | "N proposed · ready to begin" | `accept` |
| open | rim: one segment per part, in that part's metal | "N building · N stalled · N of M landed" | `field`, `many` |
| needs you | peach glow | "needs you" | `needs` |
| landed | gold rim; its parts fold into the rim | "landed <when>" if recent, else nothing | `field` |
| a live check failed† | one rim segment verdigris; that part alone unfolds | "a live check failed" | `tarnish` |
| unattached | dashed, no cord | "no conversation" | `field` |

**A conversation** is `working` (a dashed ring turns round it), `idle`, or `could not start` (a red cross). Its seal
carries the tab of the machine it runs on.

**A cluster** is settled, "naming…" while a piece is in his hand, or proposed (dashed, in Reorganize).

### What is written at each zoom

| camera scale | design | part | conversation | cluster | frame |
|---|---|---|---|---|---|
| under 0.36 | nothing | nothing | code only if it is in no cluster | name, larger | `scale` |
| 0.36 to 0.55 | nothing | nothing | code | name | |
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
| click | a part | opens it in the left pane | `epic-mid`, `epic` |
| click | a design | opens it in the left pane | `design` |
| click | a conversation | opens it in the right pane | `conv` |
| click | Orrery's mark | replays what changed since he last looked | `since-mid`, `since` |
| click | a cluster's name | opens the cluster's menu | `cluster-menu` |
| click | empty field | the create card, there (section 11) | `new` |
| drag | a conversation | moves it with everything it steers | `move-seal-drag` |
| drag | a design | moves it with its parts | `cluster-drag` |
| drag a design onto a seal | | asks to tie it there | `tie-drag`, `tie-confirm` |
| drag | a knot, off its plate | unties the design | `untie-drag` |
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
| design | "a design" and its state line; title; description; one pip per part |
| conversation | code, state, machine; title; description |
| Orrery's mark | "What changed since you last looked" |

A tip sits above its piece, or beside it when there is no room above.

### Over the field

| thing | when | frame |
|---|---|---|
| the project card, Reorganize…, Find, ? | always, in the field's corners (section 3) | `field`, `match` |
| the needs band | something needs him, unless its own part is what is open at the left | `needs`, `needs-epic` |
| an edge seal with an arrow | what needs him is off screen | `needs-far` |
| a beam's marker with an arrow | an open pane's piece is off screen | `beam-edge` |
| a toast with Undo | after any change. It says what happened and nothing more. | `ask-done` |
| a line of guidance | flying to a piece, or moving one by keys | `summon`, `move-keys` |
| help | he asked for it | `help-field` |

Lenses, each held while its key is down:

| key | shows | frame |
|---|---|---|
| Alt | on every piece, in place of its state line: n/m landed, n/m proven and who, the release tag, the machine | `field-alt` |
| h | machines: each piece that runs something takes its machine's colour; the rest dim; a bar counts runs per machine | `field-machines` |
| $ | spend today on each piece† | `field-spend` |

## 6. An opened part (left pane)

One column. The head, across the top:

| block | when | content | frame |
|---|---|---|---|
| bar | always | back to its design; close | `epic` |
| title | always | sigil; state; title with "rename" | `epic` |
| **Steered by** | always | its conversation: seal, code, state, title; **Ask about this**, which opens it with this piece tagged in the composer; and one of three ends: **Open** (no conversation is open), the lit mark "open on the right" (its own is open), or **Open <code> instead** (another is open). See Matching, section 2. Hovering it lights that conversation's lineage. | `epic`, `match`, `unmatched`, `conv-about` |
| standing | not building | one sentence: proposed; landed as a tag; what it starts after | `epic-inert`, `epic-landed` |
| description | always | the sentence | `epic` |
| real name | it differs from the title and the description | "Named: …" | `epic` |

Underneath, in this order. A block is drawn only when it applies.

| block | when | content | frame |
|---|---|---|---|
| the Ask | it needs him | see section 9 | `ask` |
| Now | building, stalled, or a check failed | see below | `epic`, `many-open` |
| what is next | building | what comes after this step; what would bring it to him | `epic` |
| What gets built | proposed | three plain criteria, bold | `proposal-part` |
| picture of the future | proposed or accepted, and drawn | the page or behaviour, in ink on parchment | `proposal-part`, `epic` |
| The contract | drawn for it | the contract in plain sentences; why | `epic` |
| How you will know | drawn for it | each requirement: R-number, a pictogram, one line, proven or not | `epic` |

The **Now** block:

| line | content |
|---|---|
| what | the live step in plain words: "writing the host-call drive" |
| who | role, machine, age |
| stages | Plan, Build, Gates, Judge, Review, Release. Past ones gold, the current one white. |
| bars | tasks done of planned; requirements proven of total |
| machine | the host's load, memory, disk, net |
| the engine's record | closed by default. Open: planner turns with their outcome, and every task with done, building or waiting (`epic-engine`). |

A stalled part's Now block is dashed and cold. It says how long since it last moved and that its conversation was
told, and offers one button, "Hand it to the planner" (`many-stalled`).

## 7. An opened design (left pane)

One column. The head, across the top:

| block | when | content | frame |
|---|---|---|---|
| title | always | close; its plate; "A design · <state>" or "A proposal · ready to begin"; title with "rename" | `design` |
| **Steered by** | it has a conversation | as for a part | `design`, `link-design` |
| **Start a conversation about this** | it has none | opens the create card for a conversation about this design (section 11) | `design-loose`, `design-begin`, `design-begun` |
| standing | always | "N of M parts landed.", "All N parts landed <when>.", "No contract yet…", or "Proposed on <date>." | `design`, `design-landed`, `design-shaping` |
| description, real name | as for a part | | `design` |

Underneath:

| block | when | content | frame |
|---|---|---|---|
| **Let's begin** | proposed | starts every part, in start order | `proposal` |
| What gets built | proposed | each part, numbered in start order: title and three plain criteria; the picture under the part that has one. A part's block opens that part. | `proposal`, `proposal-foot` |
| Its parts | accepted | each part in start order: title; what it is doing or the one fact of its state; for building parts, who and how far | `design`, `many-design` |

## 8. An opened conversation (right pane)

Two grounds, so the head never reads as a message. The **head** is dark, edged in the conversation's colour at the
top and in brass at the foot, with a shadow onto what is under it; it is set in labels, mono figures and meters. The
**transcript** is the page ground, in reading type, and scrolls under the head. The **dock** is fixed at the foot.

### The head

| row | content | frame |
|---|---|---|
| title row | the seal, with an arc that turns round it while the conversation works; code; state (`working` in yellow with three dots, `idle`, `could not start` in red); what it is doing now, while working; its directory; the title with "rename"; a **chevron** that folds and unfurls the head; **Find** (`/`); **More**; close | `conv-top` |
| note | only for a conversation that could not start: why, in red | `conv-failed` |
| **Steers** | one block per design: plate, title, state, **Open** (it opens at the left). The block of what is open at the left is lit and marked instead (Matching, section 2). | `conv-top`, `link-conv`, `match` |
| about | its description; "Named: …" | `conv-top` |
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

**More** holds: Open in a new window; Find in this conversation (`/`); Fold the header, or Unfurl the header (`M`);
Mark seen (`x`); Archive; Keys (`?`) (`conv-more`).

**The head is the same at every width.** At two thirds and at a third it has every element: the title row with
the chevron, Find and More as full buttons, Steers as full blocks, the description, the machine band and the
account band. At a third it wraps onto more lines and drops nothing: the seal, code and state stand beside the
buttons; what it is doing and its directory take the next line; the title the one after; each design it steers
takes its own line; the machine's four meters stand two by two under the host's name; the account's windows take
a line, and its reason, context and usage the next (`conv-third`, `conv-third-open`, `match`).

**The head folds.** It has two states, full and folded, and the rule is the same at every width.

| | |
|---|---|
| opening a conversation | always shows the full head (`conv-top`, `head-unfurled`) |
| folds when | he scrolls the transcript (`head-fold-mid`, `conv-folded`), or types in the composer (`head-typing`); or he presses `M`, the chevron, or More > Fold the header |
| unfurls when | he clicks the folded row anywhere but a button, clicks its chevron, presses `M`, or More > Unfurl the header (`head-unfurl-mid`, `head-unfurled`) |
| never | unfurls by itself. Scrolling back to the top, sending, a reading going red: none of them reopen it. It stays folded until he asks, or opens another conversation. |

**The folded row** keeps, in this order: the seal, smaller, with its working arc still turning; code and state; the
title on one line, cut with an ellipsis if it must be; the context's blocks and percent; a chip "steers N"; a red
chip for each machine meter at 90% or over, naming it and its value (`head-red`: "cpu 96%"); the chevron, pointing
down; Find; More; close. The context's own colour carries its level (red from 80%). What it was doing, its
directory, "rename", Steers' blocks, the description and both bands are in the full head only. The red chips follow
the live readings, so one appears or goes while the head stays folded.

At two thirds the row is one line (`conv-folded`). At a third it is two: the seal, code and state beside the
buttons; under them the title, with the context and the chips at its right (`conv-third-folded`). The buttons keep
their words at both widths.

**Folded and matched.** When the piece at the left is one this conversation steers, "steers N" is filled in the
conversation's colour and carries the link glyph, the same mark as the left pane's Steered by (`match-folded`).
When it is not, the chip is a grey outline (`unmatched-folded`).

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
| **reply** | plain Markdown at the column's width: paragraphs, headings (sky), lists (sky markers), tables, bold, emphasis, inline code (flamingo on a well). A piece it names is a chip that opens the piece. | `conv-reply`, `conv-water-mid` |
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

Opening a conversation any other way (its seal, its row under the project card, "Open" on a link) puts nothing in the composer, whatever
is open at the left (`epic-conv`). Sending a message is not drawn.

## 9. Something needs him

Rare. Only an act that cannot be undone, giving up on a change, or a change of scope reaches him. Everything else the
model handles and reports. A stalled part, a failed check and a failed start do not need him.

When one does, all of these show at once (`needs`):

- a peach band across the top of the field, between the panes: the question, one line of why where there is
  room, **Answer**. The project card and Reorganize step down under it;
- the project card's minimap shows a peach dot where it is;
- the part is filled peach inside two peach rings, and says "needs you"; so does its design;
- off screen, its conversation's seal stands at the edge with an arrow (`needs-far`);
- its conversation, when open, carries the question above the composer (`ask-conv`).

While its part is open at the left, the band and the edge seal step aside: the Ask is in the pane. With anything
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
3. Opening the design gives the proposal card: the button, then what gets built (`proposal`, `proposal-foot`).
4. Opening a mould gives that part's card: three criteria, the picture, then the contract (`proposal-part`,
   `proposal-part-plain`).
5. **Let's begin**, on the field or on the card, starts all of it. Quicksilver runs down the rods; the first part is
   building at once and the rest stand ready behind it (`accept-mid`, `accept-done`, `proposal-begin`).

Accepting cannot be partial, and there is no second question after it. What matters about a proposal has to be
readable in its criteria and its picture.

## 11. Other flows

**Since you last looked** (`since-mid`, `since`). From the Since row under the project card, or Orrery's mark. Each change pulses on its
piece in turn, then a card lists them. Hovering a sentence lights its pieces; a chip opens its piece.

**Getting to something.**

| way | does | frame |
|---|---|---|
| type a code's first letters | flies to that conversation; Enter opens it | `summon` |
| Space | flies to the next part being built; Enter opens it | `step` |
| `/` | Find: by title, description, real name or code. Landed work that was put away is found too. Enter opens the first. | `find`, `scale-find` |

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

**A conversation for a design that has none** (`design-loose`, `design-begin`, `design-begun`). "Start one" in the
design's pane opens the same card at the draft step, with a place beside the design, the design's title, and a
drafted description. The same rule holds: no title or no description, no conversation.

**Moving** (`move-seal-drag`, `move-keys`). Drag; or the menu's "Move with the arrow keys", then arrows, Enter to
place, Esc to put back.

**Tying** (`menu-tie`, `tie-drag`, `tie-confirm`, `tie-mid`, `retie-field`, `retie-epic`). Drag a design onto a seal,
or the menu's "Tie to…". A confirmation says which conversation will steer it, which building parts go with it, and
that its place stays. Steering moves with the tie. A design tied to a conversation far away leaves its old cluster.

**Untying** (`untie-drag`). Drag the knot off the plate, or the menu's "Untie from <code>". The design keeps its
place.

**Renaming** (`retitle`, `retitled`). "rename" beside a title in any pane turns it into a field. Enter or Save keeps
it. An empty title is not kept. His title stays until he clicks "hand back", which lets the model write it again.

**Clusters** (`cluster-drag`, `cluster-mid`, `cluster-done`, `cluster-keys-mid`). They form from nearness alone.
Moving a piece regroups them: old cells and name fade out as the new fade in.

| control in a cluster's menu | does | frame |
|---|---|---|
| name field, Rename | his name for it. It survives pieces joining and leaving. | `cluster-renamed` |
| six swatches | its colour | `cluster-renamed` |
| Let Haiku name it | hands the name back. Shown only when he has named it. | |
| Add a piece… | lists every conversation and unattached design outside it. Picking one puts it inside, with its work. | `cluster-add`, `cluster-added` |

**Reorganize** (`reorg`, `reorg-mid`, `reorg-some`, `reorg-all`, `reorg-from-pane`). The left pane lists proposals; the field shows each
as ghosts, a dashed line from where the piece is, and a dashed border. Each has Accept and Skip. Nothing moves until
he accepts one. There is no "accept all".

**Undo** (`undo`). Every change leaves a toast with Undo. Ctrl+Z undoes the last one, and the one before it, back to
the start of the sitting.

**Work moving** (`land-1`, `land-3`, `many-beat-mid`). A real move warms its part and pulses it once. A landing turns
it gold and flush; a pulse runs home along the rods; when the last part lands, the parts fold into the rim.

Nothing moves by itself. There are no looping animations. With reduced motion, every change is a cut.

## 12. Keys

| key | does |
|---|---|
| Space | fly to the next part being built; or open what needs him |
| Enter | open the focused piece; open what was flown to; Draft, then Create, in the create card |
| Shift+Enter | the focused piece's menu |
| Esc | close what was opened last: help, the switcher, a card or menu, then the left pane, then the right. On the bare field, back to the whole of it. |
| `/` | Find |
| `?` | help for what is on screen; again to close |
| `l` | fold or unfold Building now |
| letters | fly to the conversation whose code starts with them |
| Alt, `h`, `$` | hold for detail, machines, spend |
| `M` | in a conversation: fold or unfurl its head |
| 1, 2, … | answer a conversation's question with that option |
| Ctrl+Z | undo |
| Tab | move focus through pieces and rows |
| arrows | while moving a piece by keys |
| 1 to 0 | wireframe only: jump between scenes |

## 13. Not drawn

These are needed and are not in the prototype.

- Sending a message, and a conversation's reply arriving; queued and sending messages.
- Find in a conversation: its field and its marks. The button is drawn.
- The Usage panel, and "Use another account for this directory". Their buttons are drawn.
- A billed account's band (1d, 7d, 31d spend; usage in dollars), and a limited account's line.
- Transcript items of today's reader that are not drawn: notices, engine folds (Brief, Engine), check rounds, event
  and cron blocks, step cards, design record lines and question threads, the compaction rule, the interrupted line.
- Another project's field. The switcher and every project's card are drawn; clicking another project says it is
  not drawn.
- Putting landed work away, and bringing it back.
- Steering by hand: pause, stop, kick, retry. He says these to the conversation. Only "Hand it to the planner" is
  drawn, on a stalled part.
- A proposal that carries a real decision. It would use the Ask block of section 9 inside the proposal card.
- Editing a description after creation. Only titles are edited in place.
- The model's draft arriving. The card shows it at once.
- The contract, picture and requirements of any part but two (`fleet-skew-engine`, `accounts-round9-web-head`), and
  criteria for any proposal but round 9.
- A conversation that could not start has a look and a tip but no pane content of its own.
- The engine's record for any part but `fleet-skew-engine`.
