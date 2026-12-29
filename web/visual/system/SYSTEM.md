# The Vada design language

One spec, three clients: the web at the desk, the web under 760 px, and the Android app. Lengths are px on the web and
dp (sp for type) on Android, with the same numbers. `tokens.json` is the source; `gen-tokens.mjs` writes `tokens.css`.
`just tokens` runs it and writes four files: `tokens.css`, `web/src/tokens.css`, `web/src/tokens/rules.ts` and
`OrreryTokens.kt` in the Android theme package.

## 0. The moves

1. **Four inks, five sizes, eight spaces, three radii.** Everything on screen picks from these.
2. **A colour has one of three jobs.** A role means one thing (peach: this waits on you). A series tells things
   apart and means nothing. Prose and code have their own. A quantity is never peach.
3. **Four shapes in a conversation**: Block, Line, Rule and Ask. A new item kind is one of them.
4. **The words never move.** The middle is a conversation; the right is its rail, a tile per thing it started, and each
   tile opens its own panel beside it. The transcript is the past and keeps one line for each.
5. **State lives with its controls**, and is drawn once, on the dock.
   The dock is three things: the state, your queue, the input.
6. **One loud thing.** A page has at most one, and it is the Ask.
7. **A page has an order and no empty sections.** What does not exist yet is not drawn.
8. **Every control says what it does, and an element names itself once.** A label where there is room; a tip with
   its key where there is not. No caption explains another element.

## 1. Colour

Vada Broadcast uses a dark ground and six colour bands. A component names a role, a series or a prose colour, never
a hue.

### Surfaces and lines

| token | Palette | is |
|---|---|---|
| `surface.side` | crust | The inbox column. A log inside a well. |
| `surface.well` | mantle | Sunk: code, a tool's result, a block from someone else, the dock. |
| `surface.page` | base | The page, at every width, on every client. |
| `surface.raised` | surface0 | Lifted: your block, the open row, a button, a chip, an option. |
| `surface.pressed` | surface1 | A pressed control; a tip. |
| `surface.overlay` | mantle | A panel, a menu, a notice, a sheet: always with a `line.firm` outline. |
| `line.soft` | surface0 | Hairlines and dividers. |
| `line.firm` | surface1 | A control's or an overlay's outline; a Line's thread. |
| `line.glyph` | overlay0 | Strokes that are not text. Never a text colour. |

A tint is a role or a series colour at `alpha.tintFill` (0.10), outlined at `alpha.tintLine` (0.35). A Block's ground
is its rail's tint over a well.

### Ink

| token | Palette | on the page | for |
|---|---|---|---|
| `ink.1` | text | 17.3:1 | Content: a reply, your words, a title. |
| `ink.2` | subtext0 | 10.3:1 | Supporting words: a seen row's title, a description. |
| `ink.3` | overlay2 | 8.2:1 | Meta and machinery: a tool line, an age, a count, a label. |
| `ink.4` | overlay1 | 6.5:1 | Only what repeats or is not information: the gutter's time, a placeholder, a disabled control. Never on `surface.raised`. |

Nothing is dimmed with opacity. Pending is a dashed rail; not reached is not drawn.

### Roles

| role | Palette | means | appears as |
|---|---|---|---|
| `you`, `focus`, `primary` | mauve | Yours: you said it, your hand is here, the one action. | Your block's rail; the focus outline; Send, Answer. |
| `attention` | peach | It waits on you. | The Ask; a waiting glyph; "6 wait on you". |
| `live` | yellow | Running now. | The spinner; a running call's rail and clock; the dock's rail while working. |
| `ok` | green | It worked. | A done glyph, an ok chip. Never a tick per successful tool. |
| `bad` | red | It failed. | A failed tool, a bad chip, an error line. |
| `halt` | maroon | Cut short. | Interrupting, interrupted by you, cut off; stderr. |
| `engine` | teal | The engine said it. | An event block's rail. |
| `ref` | blue | A name you can open. | A tool's name; a link. |
| `new` | lavender | New since you looked. | The unseen dot, the new rule, an unseen row's age. |
| `mark` | yellow | A find match. | Find highlights only. |
| `place` | sapphire | A directory. | A directory's name in the inbox, a title row, a notice. |

### Series, prose, code

| token | Palette | for |
|---|---|---|
| `series.1` to `series.5` | sky, pink, flamingo, sapphire, rosewater | Telling things apart, in order, and nothing else: one host stat from the next, the kinds of tool (search, change, run, read, delegate), a section's mark. |
| `prose.heading`, `prose.marker` | sky | A heading, a list's marker and a quote's bar in a reply. |
| `prose.code` | flamingo | Inline code. |
| `syntax.*` | mauve keyword, green string, peach number, blue call, yellow type, sky operator, overlay2 comment | Code in a code block. Roles do not apply inside one. |

### State

One table for the glyph, the dock and the phone.

| state | colour | glyph | the dock says |
|---|---|---|---|
| working | `live` | spinner | working, the tool, a clock |
| waiting | `attention` | filled `?` | waiting on you |
| held | `attention` | `‖` | held |
| limited | `ink.3` | `‖` | waiting on a limit, and when it resets |
| done | `ok` | ringed tick | done, and when |
| interrupting | `halt` | ringed `!`, pulsing | interrupting…, a clock |
| interrupted (the server's state) | `halt` | ringed `!` | cut off: the server restarted mid-turn |
| done, after your interrupt | `halt` | ringed `!` | interrupted by you, and when |
| failed | `bad` | ringed cross | failed, and why |
| stopped | `ink.3` | square | stopped |
| idle | `ink.3` | hollow ring | nothing |
| unreachable | `ink.3` | dashed hollow ring | unreachable: `<host>` does not answer |

Stopped is grey because you stopped it. Unreachable is not stopped: nothing was stopped, the host does not answer, so
what the session is doing is not known, and it is drawn as a dashed ring worded for the host. Held and limited share a
drawing and differ in colour: held waits on you; limited waits on a usage limit and asks nothing.

**Level** (a quantity): ok green, warn yellow, crit red. A host stat's level is the server's; at ok it keeps its
series colour, and at warn or crit its value and bar take the level's. The context is ok below 60 percent, warn below
80, crit from there, drawn as five blocks of twenty.

## 2. Type

**Inter** sets the reading text: `small`, `body`, `title` and `display`. **Orrery Mono** (Maple Mono) sets the label and the code level: `label` and `code`. Italic is for emphasis and thoughts.

**DM Sans** sets web and desktop headings at weight 900. Tab titles use 700 and switch to 900 on selection.
The heading face keeps the size and line height of the underlying type level.

| token | size / line | weight | for |
|---|---|---|---|
| `type.label` | 12 / 16 | bold, caps, tracked 0.06em | Section heads, a block's label, a meter's name. |
| `type.small` | 13 / 18 | regular | Machinery and meta: a tool line's name and counts, a second line, a chip, a button, the strip. |
| `type.code` | 13 / 18 mono | regular | Code blocks, inline code, a command, a tool line, an id and a gutter time. |
| `type.body` | 15 / 22 | regular | Reading text, your words, a row's title, an input, an option's name. |
| `type.title` | 18 / 24 | bold | The page's title. |
| `type.display` | 28 / 34 | bold | One per page. |

Bold is allowed at `small` and `body` for emphasis. There are no other sizes.

## 3. Space, size, radius

`space`: 2, 4, 8, 12, 16, 24, 32, 48.

`size`: a hairline is 1; a rail is 3, always; a glyph and an icon are 16; a control is 32 high at the desk and 48 on
touch; a control inside a line (a `Ctl`) is 24 on both; a gauge is 24; a meter's bar is 48 by 4.

`radius`: 4 for a key cap, a chip, inline code; 8 for a row, a block, a button, a field, a well; 12 for an overlay, the
Ask, the dock. `round` for a pill, a dot, a filter chip. A block is square on its rail's side.

Fixed uses: a block's padding is 8 by 12; lines in a run touch; items in a turn are 12 apart; a turn starts 32 below
the one before; a page's side padding is 24 at the desk and 16 on the phone.

## 4. The spine

Every conversation item hangs from the reading column's left edge.

| on the spine | means |
|---|---|
| nothing | The reply: the only plain full-width text. |
| a 3 px rail in a role's colour | A Block: someone said something. The rail and the label share a tone: `attention` when it asks, else the speaker. |
| a 3 px `live` rail | The thing running now. |
| a 1 px thread | A Line: machinery. |
| a dashed 3 px rail | Not yet: a queued message, an event still held, a message being sent. |

The dock's left edge is the same rail in the state's colour. A Block's ground is tinted in its rail's colour, and its
label is led by an icon for its kind. An inbox row never has a rail.

## 5. Elevation and layers

Flat, except an overlay, which takes `surface.overlay`, a `line.firm` outline and `elevation.overlay`. Layers, low to
high: page, sticky, flyout, menu, notices, panel. Notices sit under the title row and never over it.

## 6. Motion

Press 120, state 200, layout 280, drill 320, all ease-out `(0.2, 0, 0, 1)`; leave 200 ease-in `(0.4, 0, 1, 1)`. A drill
moves 16. Loops: spin 1100 linear, pulse 1800 between full and a quarter, blink 1100. With reduced motion every move
is one 100 ms step and loops hold still. No component uses a raw duration.

## 7. Layout

- **Desk** (760 and wider): the inbox, the conversation, a rail. The inbox is expanded (340, or 316 under 1250) or
  collapsed to a rail 64 wide, as you leave it, and nothing of it lies over the page; its head is the Vada ribbon.
  Collapsed, each project is a tile with its name set sideways, and a tile opens its project's flyout beside the rail. The
  right rail, 64 wide, is what the conversation started, in groups each named
  once (agents, running); a tile opens its own panel between the conversation and the rail, one at a time and
  at one width, and is lit while it is open. Under 1250 a panel lies over the conversation. A page is a title row, a scrolling area and a foot. Reading text is one column 88 characters wide with a 6-character time gutter. Other pages keep to
  1120. A conversation's head is its title row, with the context before Find and More, then the machine band on
  surface.side; under a 900 head (breakpointHeadNarrow) the context's name drops to its tooltip.
- **Phone** (under 760, and Android): one page at a time. A conversation's header (title, ask lines, tiles) folds to one line of badges while you read back, stays folded when you hide it, and is gone while you type;
  folded, it turns peach when something asks. No gutter: a turn's time is in its block's label line.
  Controls are 48 high and key caps are not drawn. A menu or a confirm is a sheet. A conversation's tiles are a strip
  under its title row, each opening its list as a sheet.
- **Time is written three ways**: a clock `14:31` for when something happened today (a date before today), an age `5d`
  `3h` `12m` for how long ago, a running clock `1:16` for something live.

## 8. Components

Names are story names: `Component/State`. The web catalogue draws each component in each state.

### Primitives

| component | states |
|---|---|
| Kbd | Default, Active, Attention. Not drawn on touch. |
| Button | Default, Quiet, Primary, Danger; Hover, Pressed, Focused, Disabled |
| IconButton | Back, Close, More, Send; WithTip |
| ConfirmButton | Rest, Asking. On touch, Asking is a Sheet. |
| Tip | Default |
| Field | Empty, Filled, Focused, Error |
| Chip | Neutral, Ok, Bad, Attention, Live, Engine |
| FilterChip | Off, On |
| StateGlyph | Working, Waiting, Held, Limited, Done, Interrupted, Interrupting, Failed, Stopped, Unreachable, Idle |
| Pill | Neutral, Live, Attention, Ok, Engine; WithGlyph |
| Meter | Ok, Warn, Crit; NoBar; Stacked (touch) |
| ContextMeter | Ok, Warn, Crit; Bare |
| SectionHead | Plain, Attention, WithRest |
| InlineNote | Quiet, Error, Ok |
| Ctl | Interrupt, Resume, SendNow, IconOnly, Disabled. A control inside a line, 24 high on both clients. |
| Menu | Open; Two (each item a conversation: its title, then what it is doing) |
| Switch | Off, On |
| ListItem, Sheet, Toast | touch |

### Shell

| component | states |
|---|---|
| Inbox | Expanded, Collapsed, Flyout; FilterWaiting, FilterNew, Search, Archived; Loading, Empty, Error, NoMatch |
| Dir | a project: Open, Folded, FoldedWaiting, OtherHost, Unreachable. A card: its head is the project's name and path and opens its page; its conversations hang from a line under it. A card on a host that does not answer reads unreachable, and so do its conversations. |
| ConvoRow | Plain, FromShell. A conversation's row |
| Project | the page behind a Dir's head: its conversations with what each last said |
| Rail | InboxRail (a tile per project, and a project's flyout beside it), WorkRail (named groups of what the conversation started) |
| Tile | Mark, Lit, Project, ProjectWaiting, ProjectNew, Current, SubAgents, LeftRunning, New |
| InboxRow | Working, WaitingQuestion, Done, CutOff, Failed, Stopped, Unreachable, Idle; Unseen, Open, Cursor, Hover, MenuOpen |
| StepRow | Running, Held |
| TitleRow | Conversation, InboxHidden, Subpage, Pane, WithError, UnreachablePane; phone: Folded |
| HostsView | AllReachable, UnderLoad, OneUnreachable. Opened from the inbox head. Every host the server lists, one row each: its name as a HostLabel, its load and its memory as Meters, and whether it answers. A host that does not answer reads unreachable beside its name, with its glyph, and draws no numbers |
| HostLabel | Inline, CardHeading. The host a pane, a session or a step runs on, with the host's icon: inline on its own row, or once on a card's heading. Beside it the word unreachable when the host does not answer |
| WorkRail | the right rail, in groups each named once: agents, running. Up to three things show as tiles; more is one tile of dots (one per thing, in its colour) that opens a RailPicker. Empty when nothing is started |
| RailPicker | what a tile of dots opens: each thing in the group and its state; choosing one opens its panel |
| SidePanel | a list opened from its tile, beside the conversation (Agents, Running); the thing inset as a card with its colour on the top edge; over the conversation under 1250 |
| TileStrip | touch: the same tiles under the title row |
| CompactHead | touch: the header folded to one line of the rail's badges, the same whether scrolling folded it or you did: Quiet, Asking (peach, names what asks) |
| Notice | AsksYou, Failed; InTheCentre |
| NoticeCentre | Days, Empty |
| Panel | New (Empty, Working, Results, Form, NoResults, Error), KeyList |
| Starter | Prompt, Loading, Several, None, Failed, TypedFolder. Starting a session takes over from New: a prompt first, then where it runs. Its ranked proposals are a dropdown under the prompt, the top one preselected, each a folder with its host; or a host and a folder typed, the host chosen from the reachable hosts only. A panel on the desk, a sheet on touch. |

Every pane, session and step draws its host, also when there is only one host: where rows are grouped by host and folder it is drawn once on the card heading, and everywhere else inline as a HostLabel.

### Conversation

| component | states |
|---|---|
| Reader | Loading, Empty, Following, ScrolledUp, Finding |
| YouBlock | Default, FromPhone, Sending |
| EventBlock | Default |
| StepEndBlock | Ok, Failed, Stopped |
| Reply | Default, Live |
| ToolLine | Done, Failed, Running, Open, OpenFailed |
| ToolRun | Closed, Open, Running |
| ThinkingLine | Closed, Open |
| TaskLine | Finished, Failed, Stopped |
| NoticeLine | Default, Error |
| Rule | Day, New, Interrupted, Compaction, CompactionOpen |
| Ask | Session, Permission; Sending, Error, Stale, Unanswerable, Answered, Settled; Later (put off with Not now), Decline (its More) |
| Dock | Done, Working, Waiting, Interrupting, InterruptedByYou, EventsWait (after your interrupt, how many events wait until you speak), CutOff, Failed, Stopped, Shell; Focused, WithQueued, PaneQueue, QueuedCancelled, About, SendError; StepRunning, StepHeld, StepConfirm |
| FindBar | Matches, NoMatch |
| QuickKeys | Default, Flash, NotSent. Android only. |
