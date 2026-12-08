# Round 11: the alchemical field on a phone

The phone is its own view of the field, built for a thumb. The desk's field, codes, sigils, lineages and clusters
are all here, and the data is the desk's (`real.js`, `sigils.js`, `world.js`, `talk.js` and `sheets.js` are copied
unchanged from `../alchemy/`, and so are the desk's blueprint drawing, `blueprint.js`, and its styles,
`blueprint.css`). The phone's own screens are in `screens.js` (it was `sheets.js`, the name the desk's sheet data
now has).

Open `index.html`. It is a working prototype for touch: tap, pan, pinch, hold, drag a sheet. On a desk it draws a
412 × 915 phone beside a list of scenes; a wheel stands in for a pinch.

- Every screen, control, gesture and state: `INTERACTIONS.md`.
- What he does with it, step by step: `JOURNEYS.md`.
- Screenshots, mid-transition frames and the scripts that took them: `/tmp/round11/alchemy-mobile/`.
- Routes are `<base>[/<over>]`; the full list is the first section of `INTERACTIONS.md`.

## The iteration after it (3 Dec): help on demand, real words, creation, trails

| He said | On the phone now |
|---|---|
| The legend "is dead space as soon as someone knows what it is". | Nothing stands on screen to teach. The first-run coach is gone. A "?" in the field's top bar, and in the head of a card, a cluster's sheet and a conversation, opens help for that screen: its marks, and what a finger does there (`help.png`, `help-card.png`, `help-conv.png`). |
| Nothing is created without a title and a description. | Making a conversation or a design takes one typed line and Draft; a model writes a title and a description; both can be changed; the button that makes the thing is off while either is empty (`f-new-drafted.png`, `f-design-drafted.png`, `f-new-undrafted.png`). A conversation for a design that has none is made the same way (`f-pluck.png`). |
| Each conversation has a description, seen on a click or zoomed in. | It is in the conversation's head, whole (`conv.png`), in its rows, and on the field under its title from 1.45 (`k-words-near.png`). Every design and part has one too; they are the desk's. |
| "What does verbiage like this add?" | Lines that told him what he could see are cut: the second line of every menu row, "The nearest clear place.", "It runs on ultraviolet, which has room.", "Mercury is shaping it.", and the new conversation's "its place" row. |
| A dotted line to the nearest conversation, "Ask Sulphur for a design here" or "Start a new conversation here", with colour and symbol. | "+" or a hold on empty field offers exactly those two, with the dotted line on the field (`here.png`, `f-hold-here.png`). A conversation's symbol and colour are two rows, chosen there (`f-new-code.png`). The words and steps are the desk's. |
| More obvious trails from a piece to its pane. | A translucent channel, in the desk's look, joins a piece to the sheet about it (`ask.png`, `menu.png`, `since.png`), runs up with a card (`f-card-trail.png`), and runs from a seal to its conversation's head (`f-conv-trail-field.png`). |

His fifth point, pane widths, is the desk's. On the phone a sheet or a conversation has the whole width.

## The newest (3 Dec): contracts as blueprints, a look, and no unmatched pair

The owner: a contract is a set of blueprints that fill in ("ghosts is a FANTASTIC idea… it shows you the final
blueprint, shows you the current shape, and each epic shows what changes on the actual blueprint as it arrives");
and the desk has three layouts and no unmatched pair.

| Decided | On the phone now |
|---|---|
| Contracts are blueprints. | A design's card is its blueprints: the folio, each sheet with Before, Blueprint and Now, pins and their title block, what won't be built, who has filled it, what is held, a change outside the contract with its two actions, the record, and a goal with nothing to show. A part's card has its share. The parchment picture, the contract in sentences, the proposal's bullets and the requirement tiles are gone (`proposal.png`, `b-proposal-sheet.png`, `b-series.png`, `b-part.png`). |
| A web sheet at phone width reads only as shapes. | **A sheet is read at full size through a window, under a map.** The map is the whole sheet at the card's width: shapes, colours, and each pin as a numbered dot. The window under it is the sheet at 1:1, as wide as the card; it slides sideways, and a white frame on the map says where it is. A touch on the map, a pin, or a row of the title block takes the window there. The title block and the pins are full size (`b-proposal-sheet.png`, `b-pin.png`). |
| No unmatched pair; Steered by and Steers are plain links. | The lit "open underneath" row and "Open Mars instead" are gone. A card stands over a conversation only when that conversation steers the piece. |
| A piece named in another conversation's transcript gets a peek. | A chip for a piece the conversation does not steer opens a look: mark, state, title, what is being done to it or its description, and who steers it. It has a close and nothing else (`conv-peek.png`). |

How it is built, which decides how well it matches: the phone calls the desk's own `B.contract` with the desk's own
`sheets.js`. Every word, pin, verdict, region, tint and rule on a sheet is the desk's code running. The phone adds
only room: the folio as one row, controls 48 high, the title block one pin to a row, captures a finger apart, the
goal's question down the page, and the map with its window.

Calls of mine in it:

- **Full size is how a sheet opens.** The desk opens a sheet fitted and offers "Full size". On a phone fitted is
  the unreadable one, so the phone opens at full size with the map, and the desk's own button, now reading "Fit",
  gives the fitted sheet.
- **The window slides sideways only.** It is as tall as its sheet (none is over 330), so the card scrolls down
  the page and the sheet across it, and the two never fight for one drag.
- **A pin always opens a note.** On the desk a pin goes into the composer when the conversation is beside it. On
  the phone the card covers the conversation, so the note opens under the sheet either way.
- **A change he makes in the blueprints is said on the card,** in a line over the card's foot with Undo: sending
  words on a pin, ruling on a stray change, taking or dropping an offer. The field's own toast is under the card.
- **A part's card follows the desk's order:** what is being done to it now, as one bold line under "Steered by";
  then its share of the blueprints; then stages, the machine and the engine's record. "Now" is lower than it was.
- **A look is a sheet over the conversation,** with a close and no other press, as the desk's peek has none.
- **The moments of filling are scenes** (`mid`, `done`, `hmid`, `measure`, `scenario`, `sealed`), as on the desk.
  The scene's note takes the project card's second line.

Fixed on the way: a card opened from another card kept the first card's scroll, so it could open half way down.
A card now opens at its top. And the glass itself can no longer be scrolled by anything.

Weak points of it:

- **The first sheet starts about 760 px down a proposal's card,** under the head, "Steered by", the sentence and
  the folio. The desk has the same weakness at 505.
- **The map is small.** At 0.42 it says where things are and what colour, not what they say.
- **Pins are close on the fitted sheet,** where their 48 dp presses overlap. The title block's rows are the sure
  way to a pin there.
- **A sheet nothing captures** (the phone screen, the terminal) is a drawn target on the phone as on the desk.
- **Work arriving is not animated.** He steps between captures; nothing pours.

## The round before (3 Dec): no part as a mark alone

His words, on the desk's header: "The epic icons are confusing, we should always include title and a description
when possible next to the icon." The rule: no part and no design appears as a mark alone.

| It was | It is |
|---|---|
| The marker at the field's edge was a mark and an arrow. | It carries its piece's title, whole, on the field's side of the mark, and sits where the title covers no piece (`edge-needs.png`, `k-beam-off.png`). |
| A card's pager was a row of dots. | A part's card stands under its design: the design's row (plate, state, title, how much has landed), then "Part 7 of 12, in start order · All 12 parts", which folds open a list of the parts with mark, title, state and description (`card.png`, `card-parts.png`, `card-parts-many.png`). This is the desk's condensed design. |

What my own audit of the phone found, and what I did:

- **The tree in a design's card** named 4 of a 12-part design's parts and drew the other 8 as marks alone
  (`many-design.png` as it was). It is gone. The card lists every part with its description, under "12 parts, in
  start order"; the picture of the tree is the field's, one press away by the target button.
- **The replay's row of dots** is gone. Its head already says "2 of 4".
- **The strip** gave a part's step without its title ("writing the host-call drive"). It now leads with the title.
- **A proposal's parts** had a number beside each mark. The number is gone, as on the desk.
- **A part's card** had its sigil in the head and its title three blocks further down, with the design's title
  beside the sigil. The title now stands straight under the sigil, and the design's title is in the design's row.
- **The rows of a design's parts** (its card, the lineage sheet) gained each part's description, on one line.
- Everything else already had its title: rows, chips, the about line, Find's rows, the widget's rows, the Ask.

Calls of mine in it:

- **A marker's title may make words step out.** The desk seats a marker where it covers nothing. A phone's field is
  often too full of words for a 200 px marker to find such a seat, so the marker then keeps clear of pieces, other
  markers and controls, and the words under it step out whole.
- **The design's band scrolls with the card.** The desk keeps it fixed. Fixed, it would hold about 100 px of a
  phone's card for good.
- **The field itself still thins its words.** From far off a part on the field is its mark without a title, as on
  the desk; the rule is for references to a piece, and the field is the piece. If he means the field too, that
  is a different change: fewer pieces drawn from far off.
- **Find's grid of seals** shows a conversation's seal with its code and no title. A code is a conversation's
  name, and the rule is about parts and designs, so I left it.

The audit now checks the rule on every still: each part's and design's mark outside the field must stand in a row,
chip, head or marker that carries a title, and its own title where the row leads to it. Taking a title out of a
row, a chip, a card's head or the design's row makes it report.

Three other things found while reading the frames, and fixed:

- **"load" stays in one place, on purpose:** the drawing of round 9's head as it was proposed on Nov 26, which
  said "load and memory". (It was a parchment sketch; since the blueprints it is the first revision of the
  sheet "A conversation's header, on the web", drawn by the desk's code.) Everywhere else the audit reports any
  label that is the word "load" alone, or "load" with a figure; a blueprint is the one exemption, and the audit's
  comment says why.
- **On a 360-wide phone the part being built opened half under the "?" button.** A framed piece now keeps clear of
  the column of round buttons.
- **In the lineage sheet a design's line broke before its separator** ("1 building" then "· 0 of 1 landed"). It is
  one line.

## Two rounds before (3 Dec): no top bar, the project card, the head as one row

His words: "usage/spend is just wrong to track in the upper bar", and for the head, "it collapses automatically and
you can touch it to unfurl it".

| Decided | On the phone now |
|---|---|
| The conversation header opens collapsed as one row; a tap pulls the full header down as a sheet; a scroll or a tap outside closes it. Never spend permanent height on the bands. | The head is one row, 86 of 915 px: seal, code, state, context, title, "steers 3", and a red chip for a meter at 90% or over. A tap pulls the whole head down over the transcript: what it is doing, its directory, its description, Steers, the machine band, the account band. Any touch outside puts it back (`conv.png`, `conv-head.png`, `conv-water.png`). |
| Usage and spend leave the top level. | The phone's top had none. The one line of it outside a conversation was "spends from" on the lineage sheet, which went in the conversation round. It is now in two places only: a conversation's account band, and this project's card in the project list. |
| The top pill becomes the project card, matching the desk. | Minimap, directory name, one line of what it is (`home.png`). A tap opens the projects: one card each, with minimap, name, path, description and counts for building, ready and needs you; this project's card has its directory's account (`projects.png`). The minimap and the cards are the desk's, from the shared `W.PROJECTS`. |
| Needs you stays at the head of the sheet. | Unchanged (`needs.png`). |

Calls of mine in it:

- **The whole row is the thing to press.** "steers 3" and the red chip are not buttons of their own. One target as
  wide as the title is easier to hit than three small ones, and the sheet it opens has Steers in it. The lineage
  button by the composer still raises everything it steers.
- **What it is doing and its directory are in the sheet,** where the desk keeps them in the row. A phone's row has
  room for the title or for them.
- **Any touch outside puts the head back, and does nothing else.** The transcript does not scroll under the veil
  from that touch, and a tap does not open the tool line it lands on.
- **The reason it could not start stays under the row,** as on the desk. Such a conversation has nothing said in
  it, so the line costs nothing.
- **The other projects' cards are not pressed.** Switching project is not drawn. The desk says so in a line when
  one is clicked; the phone leaves them plain.
- **A need in another project shows only on its card in the list** (mirror†, in peach), as on the desk. The phone's
  notification is what reaches him for it.
- **"N building elsewhere" is gone from the top.** The counts are on the cards in the list, and they are the
  desk's now; the phone's own invented counts are deleted.

One fault found while doing it: a conversation rested 16 px short of its end. The browser was moving the page as
type loaded and the app took that for his scrolling. The transcript now has the browser's anchoring off, and the
page is drawn again when a face of type arrives late.

## Three rounds before (3 Dec): the conversation screen

| He said | On the phone now |
|---|---|
| The conversation needs to look more lively. | Its meters move: a reading arrives every 2.6 s† and each bar slides to it while its trace steps on. A working conversation has an arc turning on its seal, dots by its state and a caret on the reply that is arriving (`conv.png`). |
| The header is missing parts of today's header, and "load" is wrong. | The head has every part of today's phone head and of the desk's new one: directory, state, what it is doing, Steers, the description, the machine band with **cpu, memory, disk, net**, round 9's account band under it, context and usage, Find and Hide in More. "load" is gone from every live screen; it stays only in the replay sketch of round 9's contract, which said it (`conv.png`, `conv-water.png`, `conv-failed.png`). |
| The colouring is wrong and boring. | Each meter and each window has its series colour, and takes yellow from 75% and red from 90%. Tool lines take the five series colours by kind. |
| The summary and title don't look different enough from the conversation. | Two grounds: a dark head under the conversation's colour, closed by a brass edge and a shadow, with nothing in it larger than the title; a lighter page in reading type under it. The description is small and grey. |
| (After his review of the desk's pane) The head never collapses. | Superseded the same day by the section above: the head is one row and the whole head is a sheet. |
| (The same review; superseded by "no unmatched pair", above) With two things open, they match or they do not. | A phone shows one at a time. A card that stood over a conversation said which: lit, with the desk's mark and "open underneath", or plain with "Open Mars instead" (those frames are gone). |
| Why does the box at the bottom have the epic's name? | It doesn't any more. An about line stands over the composer only when "Ask about this" on a card brought him there, labelled ABOUT, with a cross (`conv-about.png`). |
| Fill the conversations with conversation. | The desk's real transcripts, like for like with today's phone: his words, Markdown replies with a table, tool calls with results, code and a diff, runs, sub-agents, thinking, the day and new rules, a question with options (`conv-top.png`, `conv-mid.png`, `conv-diff.png`, `conv-run-open.png`, `conv-ask.png`). |

Calls of mine in it:

- **The head's height** went through three states this day: folded to two lines by me, whole after his review of
  the desk's pane, and one row after the decision above. Only the last is drawn.
- **A tool line is 48 px tall,** where today's phone draws it tighter. Every line that opens is a target, and a run
  of calls is already one line until he opens it.
- **"Ask about this" is the button at a card's foot.** It was "Ask Mars". The row at the card's top now opens the
  conversation bare. The desk has both on its link; a phone card has the foot under the thumb.
- **Help moves into More** on this screen, where Android keeps it, to leave the title its width.
- **No ✓ on a finished call,** though today's phone draws one: the transcripts keep results for some finished calls
  only, so a ✓ on those alone would mislead.
- **Times are on his words and on questions,** as on today's phone. The desk also puts them beside replies.
- **"· from your phone" is written out,** as on today's phone. The desk keeps it in the phone glyph's tip.
- **Steers chips are one line each** and the strip scrolls. They wrapped to three lines and made the head taller.

## And the one after that (3 Dec): beams, lineage, the linked conversation

| He said | On the phone now |
|---|---|
| The beam should always be visible, with the icon as an arrow when the piece is off screen. | A trail never disappears. With its piece out of view it runs to the edge of the field's room, where the piece's marker stands in its colour, with an arrow and (since the round above) its title; a press flies the field back (`k-beam-off.png`, `k-beam-back.png`). |
| Selecting should highlight everything connected. | What he opens is picked out: its conversation, designs, parts, cords and rods lit, each piece ringed in its conversation's colour, the rest drawn back to a fifth. It stays lit after a card or a conversation closes, until he taps the stone or opens something else (`k-picked.png`, `k-picked-conv.png`). The ring is the desk's. |
| The attached conversation, and the reverse, more prominent at the top. | A card has "Steered by" near its top (since the newest round, straight under its title): the conversation's seal, code, state and title, as one button that opens it (`k-link-card.png`). A design with none leads with "Start a conversation about this" (`k-link-none.png`). A conversation's head puts "Steers", the designs it drives, straight under its title and description (`k-link-conv.png`). The words are the desk's. |
| A 2/3 pane stacks vertically. | Desk only; noted in `INTERACTIONS.md`. |

Three calls of mine in it:

- **Where a sheet covers the field, the field cannot be panned,** so a piece can go out of view only under the
  replay's sheet, which leaves the field free. The edge beam is drawn there.
- **A card keeps a button to its conversation at its foot** as well as the row at its top. (Since the
  conversation round the two differ: the row opens it, and the foot says "Ask about this".)
- **What he opened stays picked out after it closes.** On a phone a card and a conversation cover the field, so the
  highlight would otherwise never be seen for them.

## The round before (3 Dec): what changed, and why

The owner reviewed the desk; the feedback applies here too.

| He said | On the phone now |
|---|---|
| "'Asks you' and 'Held' are useless states." | Neither exists. No piece says "held"; the wax mark is gone. Nothing says "asks you". |
| It should be rare and unmissable. | "Needs you" is one thing: a part that cannot go on without his call. The everyday field has none. One scene stands one up (`needs.png`), and there it is the only peach on any screen. |
| "It's not clear what epics are being worked on, or what the work is doing, from any screen." | Home leads with "Building now" (`home.png`, `many.png`). The field, the strip, a conversation's head, a design's card, a part's card, the widget and the tile all say it. See "What is being built". |
| No repeated help text. | No sheet or bar teaches a gesture. (The first-run coach of this round is gone too: see above.) |
| One tap opens. | A tap on a seal opens its conversation; on a plate or a part, its card. The peek is gone. |
| "Overall verbiage is incredibly sloppy." | Shared words are the desk's rewrite, taken from `world.js` and mirrored from its code. Phone-only words were rewritten. See "Words, and the voice check". |
| "If I say we should execute the contracts we execute them." | "Let's begin" starts every part of a proposal. |
| "We're overindexing on 'taking something away'." | The category is gone: no notch, no "takes away" rows or questions, no run of answers and no look-back. |
| A ready proposal is a calm row. | "Ready to begin", in plain ink, above "Building now" (`accept.png`). |
| The proposal card is a first-class screen. | A proposed design's card is the proposal: its title, the picture of what will be built, its sentence, then each part with three plain criteria, and one button (`proposal.png`). Its words and its parts' criteria are the desk's (`W.ACCEPT.card`). |
| The notices screen goes. Home stays the list over the field. | As drawn. |

## Home, and why

Home is the field with a list sheet over its lower half (`home.png`).

- **Top 45%: the field,** live. From a cold start it is framed on what needs him or is ready to begin; with
  neither, on the part that moved last of those being built, near enough to read what is being done to it.
- **Bottom 55%: one sheet.** In order: what needs him (rare; solid peach); a proposal that is ready to begin (calm);
  "Building now"; one quiet row for what changed since he looked; then every conversation, grouped under its
  cluster, with its code, state, full title and description.
- **Under the thumb: a dock** with Find and the one control that makes a conversation.
- The sheet has three heights. Dragged up it is the whole list (`list.png`). Dragged down it is a strip that says
  how much is being built and what the newest of that work is doing, and the field has the screen (`field.png`).

Why this and not a field alone: his record says what he does on the phone. He asks "where are we?" (38 times), he
loses track of which conversation is which, and he accepts or answers the rare thing that is his. "Where are we"
is now answered in words before he touches anything: the first rows of the sheet say which parts are being built
and what the work on each is doing. The picture above shows where that work sits. The code and the title in each
row say which conversation is which. A phone-wide field cannot name five parts in flight at once
(`many-low.png` names three), and a list cannot show a lineage. So the first screen carries both.

## What is being built

The model and the words are the desk's. `F.live(m)` is the parts in flight, the one that moved last first;
`F.building(m)` counts them without the stalled ones; `F.stepOf`, `F.whoOf`, `F.progOf` and `F.verbOf` say what the
work is doing, who is doing it on which machine and when it last moved, how far along it is, and the same in a
word. The phone mirrors them in `model.js` and draws them in these places:

| Place | What it says | Screenshot |
|---|---|---|
| Home, "Building now" | Title; "writing the host-call drive"; "implementer† on vermissian · 4 m"; a bar for tasks and a bar for requirements proven; "part of One stale host never freezes the engine" | `home.png`, `many.png` |
| The field | A bright ring on the cell. Far off: "writing · 4 m". Near: the step in full and who is doing it | `field.png`, `at.png`, `k-many-near.png` |
| The strip | "1 building" and the newest step | `field.png` |
| A conversation's head | The part's chip carries the step, who, machine and minutes | `conv.png`, `k-conv-chips.png` |
| A design's card and a lineage sheet | Each part's row: step, then who, machine, minutes, tasks and proven | `many-design.png`, `lineage.png` |
| A part's card | "Now": the step; who, machine, minutes and who steers it; six stages with the current one lit; the two bars; the machine's readings; the engine's record of planner turns and tasks, one press down | `card.png`, `k-build-record.png` |
| A cluster's head | "3 conversations · 1 building" | `list.png` |
| The widget and the tile | The same rows; "1 building" | `widget.png`, `tile.png` |

- **Progress he can trust** is two counts the engine has: tasks done of those planned, and requirements proven of
  those in the contract. Nothing is estimated.
- **A stalled part** (in flight, with no step running) is listed last, cold and dashed, says "stalled†: no step is
  running" and how long since it moved, and is not counted as building. Its card says its conversation was told, and offers "Hand it to the planner" (`k-stalled.png`, `k-handed.png`).
- **Five at once** is the contract stage as it stood on Nov 23 (`many.png`, `many-list.png`).

## What needs him, and what is ready

- **Needs him:** an act that is his and may not be undoable. The scene is the desk's: a part is built and proven,
  and its release cannot update vermissian, so it asks whether to switch the machine by hand (`needs.png`,
  `ask.png`). It shows as a solid peach row at the top of home, a flare on the part, a peach band over the strip
  when the list is folded (`needs-low.png`), a titled marker at the field's edge when the part is out of view, a count in every
  conversation's head, a band above the composer of its own conversation, the first line of its card, one
  notification, a peach widget row and a lit tile.
- **Each choice says whether it can be undone.** "Switch it now" cannot: the sheet that follows says so and offers
  no Undo (`f-answer-final.png`). "Switch when it's idle" can, until the machine goes idle (`f-answer-done.png`).
  After either, the part goes on doing what he picked, and is in "Building now".
- **Ready to begin** is not a need. A proposal is a calm row on home, a calm chip on the strip, a calm band in its
  conversation, a calm row in the widget and an unlit tile. It sends no notification.
- **The proposal card** (`proposal.png`, `proposal-360.png`): "A proposal · ready to begin"; the title; the
  picture; one sentence; "What gets built", four parts in start order, each a number, a sigil, a bold title and
  three criteria; "Ask Sulphur" and "Let's begin · starts all 4, in start order". A part's own card adds its
  contract (`proposal-part.png`).
- **"Let's begin"** pours quicksilver down the rods into every mould (`f-begin-mid1.png`, `f-begin-mid2.png`). The
  sheet then says which part is building and offers Undo until a part lands (`f-begin-done.png`).

## Decisions I made this round

These were mine to make. Each is drawn.

1. **A notification answers nothing.** What needs him is, by the desk's definition, an act that may not be undoable.
   One stray press on a lock screen must not carry it out. The grown notification shows the difference, the
   choices and the recommendation, and has one button, "Open" (`notify-open.png`). This is the owner's "a 'takes
   away' question isn't answered from the shade", kept for the one kind of question that is left.
2. **Orrery sends a notification only for a need.** Not for a ready proposal, a landing or a stall. The tray, the
   Since row and the widget carry those.
3. **A choice that cannot be undone offers no Undo.** It says "This can't be undone." on the choice and on the
   sheet after it. An Undo that does nothing would be a choice the engine does not carry out.
4. **The way back to an answer is the part's card.** With the run of answers and the look-back gone, the card of a
   part he answered in this sitting says "You answered: … See it, or undo" (`f-answered-card.png`).
5. **A proposed design's card is the proposal card.** There is no second screen for the same thing. The desk does
   the same in its design pane.
6. **Peach is only "needs you".** A ready proposal, its strip chip and its widget row are in plain ink. Counts of
   work being built are quicksilver.
7. **A stalled part is in "Building now" and is not counted.** Leaving it out would hide it; counting it would
   call it building. The desk's `F.building` does the same.
8. **The field opens near the newest work.** With nothing that needs him, the cold-start frame is the part that
   moved last, at 0.85, where the field says the step in full. It was the whole lineage, further off.
9. **A card has a "show it on the field" button.** One tap opens a card from a row; this is the way from the card
   to where the piece stands (`k-build-at.png`).
10. **A design's card lists its parts and draws no tree.** (It drew one until the rule that no part is a mark
    alone: in a design of twelve parts the tree could name four.)
11. **The phone does not draw the desk's "tarnish" scene** (a live check that fails after release), or editing the
    words of something that already exists. Neither was asked of the phone.
12. **Help is one sheet per screen, not one per control.** It lists the marks that screen draws and what a finger
    does on it, and nothing about any other screen.
13. **A trail ends at the middle of the sheet's top edge.** The desk's ends on a pane's side; a phone's sheet is
    below the field, so the channel reaches down to it. Over a card, which covers the field, it shows only while
    the card moves.
14. **"+" and a hold lead to the same two offers.** "+" uses a place in the middle of the view; a hold uses the
    place held. The old "its place · Choose" row is gone.
15. **The wireframe drafts for one line of each kind** (the desk's examples in `world.js`). Any other line becomes
    the title, and the description is left for him, which also shows the button staying off.
16. **Other projects are counted on their cards** by what is building, ready and needing him (`projects.png`). The counts are the desk's.

## The phone's rules

1. **One finger that moves pans, wherever it starts.** Nothing in the field is dragged. *Why:* a pan that dies on a
   piece makes a third of the screen dead, and a drag that moves a piece is how a slip rehomed running work on the
   desk.
2. **Two fingers zoom, about the point between them.** From the whole plate to 2.4×.
3. **One tap opens.** A seal: its conversation. A plate or a part: its card. A cluster's name: its sheet. A tap on
   stone makes nothing; making starts from the "+" in the dock or a hold on empty field.
4. **A tap that could mean two pieces is not guessed.** The field comes closer, about the finger, until the tap
   means one.
5. **Everything pressed is at least 48 dp.** A piece in the field answers to a finger 24 dp around it.
6. **Nothing is said only on hover, and nothing teaches itself.** Help is asked for with "?". A hold on a seal or a
   design opens its menu; a hold on empty field makes something there.
7. **One sheet at a time.** A card, an Ask, a menu and the list are the same sheet at different heights.
8. **What he must press is in the lower half.** Choices, "Let's begin", Undo, Find and its results.
9. **Words never lie on each other, on a piece, or half under the sheet.** A title is shown whole or not at all.
10. **Nothing moves by itself.** No loops, the flare included. One real change makes one motion.
11. **Peach means only "needs you".**
12. **Every change he makes says what it did and offers Undo,** unless it cannot be undone, and then it says that
    before he presses.
13. **The field is flat and has no edge.**
14. **A sideways swipe on a card or a step of the replay goes to its neighbour.** Each also has a button or a row.

## Words, and the voice check

- **Shared words are the desk's.** Titles, descriptions, steps, the Ask, the proposal's criteria and what a
  conversation says come from `world.js`. State words ("building", "not started", "needs you", "ready to begin",
  "landed today", "steers") mirror the desk's `field.js` and `panels.js` as the desk finished them on 3 Dec.
- **A title is never cut.** A test reads every title on eleven screens and finds none clipped (`k-words`).
- **Every conversation, design and part has a description:** a plain sentence saying what it is and why. They are
  the desk's rewrite. Where it wrote none, the description is the real title, which is a sentence, and a card then
  leaves out "Named …" so nothing is said twice. No row, card, sheet or label shows an empty line (`empties.mjs`
  scans 70 scenes and finds none).
- **On the field** a design's description shows from 0.85, a part's and a conversation's from 1.45, and a building
  part's from 1.9, after its step. The steps are the desk's.
- **Dates and numbers** are written the desk's way: "Nov 26", digits.
- **Phone-only words** (help, the strip, the ready and answered lines, the placing bar, the toasts, the menus,
  the widget, the tile, the notification) were rewritten by hand to the rules of
  `~/Personal/parlor/voice/SKILL.md`: plain verbs, contractions, no stale short names.
- **What the voice tools did with them:**
  - `check_slop.py` reports no hard-rule violation.
  - `joshify --register chat` cannot be used on one-line interface text. Of 18 lines, five came back with leaked
    control tokens or a line about the rewriting task, and four more changed the meaning or spoke in the first
    person. Per the skill, the drafts stand.
  - `parlor-score --register chat` scores interface lines near zero in any wording: 30 of 35 phone lines scored
    under 0.5, and a second wording of 14 of them brought none to 0.5. The desk's own rewritten lines score the
    same way (10 of 11 under 0.5). No register covers interface copy, as the skill says of résumé bullets. I did
    not chase the 0.90 gate.

## Clusters, and Reorganize

Unchanged from the last round. Both views stand every piece on the same cell and draw the same clusters on the
same cells: `/tmp/round11/alchemy-mobile/parity.mjs` reports 43 places, 4 clusters and 705 cluster cells in the
everyday field, and 251 places, 6 clusters and 3,540 cells at scale, with no difference.

- A cluster's name is pressed to rename or recolour it, or to add a piece (`cluster.png`, `cluster-name.png`,
  `cluster-add.png`).
- Reorganize draws Haiku's suggestion over the field, with a switch per suggested cluster; he accepts all or some,
  and Undo puts it back (`reorg.png`, `k-reorg-done.png`).
- A design tied to a far conversation splits from its old cluster; tying moves steering too, with a confirmation
  and Undo (`tie-confirm.png`, `k-split-done.png`).

## The reviewer's phone failures

Each was reproduced with real touches (`scenes.mjs`, scene `touch`), then driven to pass.

| It said | Now | Evidence |
|---|---|---|
| The first view shows 2 of 4 waiting pieces | Nothing waits. Home lists every part being built, whatever the field shows | `home.png`, `many.png` |
| Pinch pans; nothing zooms | A pinch from 60 to 220 px takes the scale from 0.47 to 1.74; back to 50 px, 0.40 | `touch-pinch-out.png`, `touch-pinch-in.png` |
| A swipe starting on a piece does nothing | A 140 px swipe that starts on a plate moves the field 140 px | `touch-swipe-on-plate.png` |
| A stray tap opens "new conversation" | A tap on stone changes nothing | `touch-stray-tap.png` |
| Hover tips do not exist | One tap opens the piece; a hold is the menu; "?" is help | `touch-tap-part.png`, `touch-hold-menu.png`, `help.png` |
| A 36 px slip rehomes running work, no undo | Nothing is dragged. Tying is by name, confirmed, and undone | `tie-confirm.png`, `f-tie-done.png` |
| Zero pieces are focusable | Every action has a tap path | all |

One fault found by the tests, and fixed in the prototype: a tap on a piece opened its card when the finger lifted,
and the click the browser sends after every tap could then land on the veil behind the card and close it again.
Which came first, the click or the card, was the browser's choice; under load the card came first in 5 of 65 runs.
The field now ignores the click that follows a touch it has already answered. A probe makes the late click on
purpose (scene `touch`, last line): against the old rule the card closes, against the new one it stays.

The tests wait on the page's own signals and on no clock: a tap is over when the lift (on the field) or the click
(elsewhere) has been handled and any change of route answered; a route is gone to when its hash change is
answered; a hold advances the page's clock past its 480 ms; mid-transition frames pause animations at a time.
The one duration is a 15 s guard that a passing run never reaches. Waiting on a signal also showed that one step
of the move test had been tapping a place off the glass, and so testing nothing; it now taps a taken place that
is in view. The touch and hold scenes passed 20 runs in a row with the audit running beside them.

An audit runs over every still scene at 412 and at 360 wide (scene `audit`): every pressable thing is at least
48 dp, nothing runs off the glass or is cut at a container's side, and no words lie on other words, names in the
field included. It reports nothing. It covers the scenes as they open, and eight more reached by a touch or a scroll
(the top and middle of a transcript, an opened run, a result shown whole, a card over another conversation); it does not sweep
every zoom. A tool call's input is cut to its line on purpose, as on today's phone, and the audit is told so.

The conversation has its own scenes (`scenes3.mjs`): the head and More (`c-head`), the transcript (`c-talk`), the
about line (`c-about`), a question it asks (`c-ask`) and what moves by itself (`c-live`). The harness opens the
page held still (`?still`), so no reading arrives in the middle of a probe. `c-live` opens it live with the page's
clock stopped, moves the clock 2.6 s at a time, and counts one reading each time.

## What Android must change

Today's screens are in `android/app/src/main/kotlin/io/github/joshsymonds/orrery/`.

| Today | Becomes |
|---|---|
| `Screen.Panes`: `InboxTree`, `InboxCard`, `InboxRows` | Home. A new field canvas above a list sheet that leads with "Building now" |
| `InboxTreeFilter` (the "waits on you" and "new" chips) | Gone. The tray exists only for a need; "new since you looked" is the Since row and its replay |
| `InboxCard` (a project's card) | A cluster's head in the list: its tint, its name, how much is building in it |
| `InboxHead` (New, Search, Hosts, Pools, Settings, the bell) | The dock: Find and "+". The rest moves behind the project card (not drawn) |
| `NoticesScreen` and its bell | Gone (his answer). The tray and the Since row replace it |
| `SessionScreen`, `Head`, `HeadTitle`, `CompactHead`, `Band`, `HeadAsks` | The conversation's head. The work links become Steers, whose building chips say what the work is doing. Today's compact head becomes the one row; the band becomes the whole head, a sheet pulled down from the row. `HeadAsks` becomes the one band above the composer. More gains Mark seen, Archive and Help |
| `HostMeters` (today on the hosts page only), `UsageBand` | The machine band in a conversation's head and on a building part's card, with cpu, memory, disk and net, a trace per meter, and readings as they arrive. The account band under it, as round 9 has it |
| `ConversationView`, `Lines`, `Blocks`, `MarkdownView` | The transcript, like for like. New: a result that is code is coloured, an edit opens to a diff, a tool line takes its kind's series colour and is 48 dp tall, and no ✓ is drawn |
| `Dock`, `DockStateLine`, `DockBox` | The dock, like for like. Its about line appears only after "Ask about this" |
| `PhoneSheet`, `WorkListSheet` | The card, and the lineage sheet |
| `EpicScreen`, `ContractScreen`, `ContractPage`, `DesignPage` | The card. For a part being built it opens on "Now": step, who, stage, tasks, proven. The rest of the record is one press further in |
| `ContractAcceptBar` | The proposal card and its one button |
| `Ask`, `AskModel`, `AskHost`, `QuestionCard` | The Ask sheet, for a need only. Each choice says whether it can be undone |
| `push/PushNotifier` | It pushes for every question today. It pushes only for a need; the expanded text is the difference, the choices and the recommendation; its one action opens the Ask |
| `EpicMark`, `Orrery`, `MiniOrrery` | The sigil and the rim |

New work with no counterpart today: the field canvas (pan, pinch, hit testing with a finger's reach, hold); sigils,
seals and clusters drawn from their parts; one motion per change; the cluster and reorganize sheets; an app
widget and a `TileService`.

## What the server would have to send, beyond the desk's list

- Per part in flight: the step in plain words, the role holding it, its machine, minutes since it moved, tasks
  done and planned, requirements proven and total. A part in flight with no holder is stalled.
- Per need: a stable key, so a notification, a tray row and an Ask are one item; and per choice, whether it can be
  undone and until when.
- Per design, its blueprints, as the desk lists them: sheets as keyed regions, pins, the series of captures, what
  is held, what strayed and the record. The phone asks for nothing more: it draws the same sheets.
- An undo for a beginning, while no part has landed.
- Per cluster: a stable id, its name, its tint and who named it.
- A suggestion as structure: for each suggested cluster, its name, its reason and the place meant for each piece.
- For a conversation's head, as the desk lists: per host cpu, memory, disk and net as they are read, with enough
  history for a trace; the account, its group, its windows and why the conversation has it; the conversation's
  context and usage. The phone also needs the tokens of the window as numbers, since it has no tip.

## Real and invented

Real and invented are the desk's (see `../alchemy/CONCEPT.md`). The phone adds, marked †: whether each choice of
the Ask can be undone; the counts for other projects; the notification's clock. In a conversation the desk's
marks apply: the meters' cpu, disk and net readings and their movement, the context, the usage, the pin, and
Venus's two options are invented; the transcripts are quoted from real sessions.

## Weak points

- **A phone cannot name every part in a dense tree.** In the contract stage's twelve-part design, parts stand two
  rows apart and a two-line title has room only from about 0.85. The field then names three of the five parts in
  flight (`many-low.png`); the list names all five.
- **The need drawn is one example.** One part, one question with two choices. A second need at once, or a need in
  another project, is not drawn.
- **The proposal card scrolls.** At 412 × 915 its head, its conversation, its sentence and the folio fit above the
  foot; the first sheet is a scroll away (`proposal.png`). "Let's begin" stays pinned.
- **Help is words, not a tour.** It does not point at the thing it explains.
- **The voice check does not fit interface copy.** See "Words, and the voice check". The phone-only words were
  judged by rule and by eye.
- **Inside a big cluster, seen whole, seals are small beads.** At 30 conversations the whole field names six
  clusters; Find's seal grid names all thirty.
- **The meters are a press away.** The row says only what has gone red. A machine at 80% is not in the row; he
  sees it when he pulls the head down.
- **The transcripts are two real sessions and one invented question.** Notices, engine folds, check rounds and the
  other items of today's reader are not drawn (`INTERACTIONS.md`, section 13).
- **Never run on a phone.** The touches are real touch events in headless Chromium at 412 and 360 wide. Frame rate
  with a hundred designs, the keyboard and a thumb's reach on a real device are unverified.
- **The widget and the tile are drawings** of what Android allows, not a build.
