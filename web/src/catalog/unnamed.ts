// The stories that bear no round-6 name, each with the round-6 component or scenario that draws it and the frontend epic that
// draws that. An entry is keyed by a story's name, or by an export's kebab name when the export is not a round-6 component
// and no story of it bears a name: that entry covers every story of the export. A component's stories are listed one by one.
// names.test.ts checks the table against the registry and round6.json.

import type { UnnamedEntry } from "./names";

export const unnamed: Readonly<Record<string, UnnamedEntry>> = {
  // ---- whole exports: the export is not a round-6 component, and each of its stories is unnamed ----

  // App draws each kind of page at an address: the inbox, the archive, a session, a pane, a step, an epic, a contract, a
  // phase, a worker session. The inbox page stands for them.
  "desktop-tabs": { replacement: "inbox-home", epic: "F2" },
  "desktop-workspace": { replacement: "inbox-home", epic: "F2" },
  "usage-strip": { replacement: "inbox-home", epic: "F2" },
  "usage-detail": { replacement: "inbox-home", epic: "F2" },
  app: { replacement: "inbox-home", epic: "F2" },
  "reply/diagram": { replacement: "Reply", epic: "F3" },
  // Mark draws the Orrery mark, the symbol the rail and the title row open on.
  mark: { replacement: "Tile", epic: "F2" },
  // RailLineage draws a project's lineage under its tile on the collapsed inbox's rail: a pill per conversation, a pill per design,
  // and a mark for each contract or epic. The rail's tiles stand for it.
  "rail-lineage": { replacement: "Tile", epic: "F2" },
  // ReaderHead draws a conversation's head, titled, or with where.
  "reader-head": { replacement: "TitleRow", epic: "F3" },
  "jump-to-latest": { replacement: "convo-lines", epic: "F3" },
  // TitleParts draws a title's directory and line, with either alone, and a line that holds a link.
  "title-parts": { replacement: "TitleRow", epic: "F3" },
  // Delivery links a Design and its Changes through one versioned agreement. The contract block and the
  // requirement's evidence are the corresponding round-6 surfaces.
  "change-agreement": { replacement: "ContractBlock", epic: "F4" },
  "design-delivery": { replacement: "ContractBlock", epic: "F4" },
  "delivery-work": { replacement: "ContractBlock", epic: "F4" },
  "read-error": { replacement: "ContractBlock", epic: "F4" },
  "run-log": { replacement: "EvidenceRun", epic: "F4" },
  // OutputTails draws a command's output tails: both, stdout only, stderr only.
  "output-tails": { replacement: "epic-evidence", epic: "F4" },
  // EpicWidget draws the reader's tool-call card: the live card of an epic a tool call created, under the conversation's tool call.
  "epic-widget": { replacement: "convo-epic", epic: "F3" },
  // UsageRailTile draws the account in use as two rings on the collapsed inbox's rail, above New. Round 6 draws no usage tile,
  // and the rail's tiles stand nearest.
  "usage-rail-tile": { replacement: "Tile", epic: "F2" },
  // UsagePopover draws an account's windows beside the collapsed rail, where its usage tile opens it. Round 6 draws no usage
  // popover, and the inbox page stands nearest.
  "spend-foot": { replacement: "inbox-home", epic: "F2" },
  "usage-popover": { replacement: "inbox-home", epic: "F2" },
  // AccountsPage draws the accounts and routes page at #/accounts, as App draws the pages at its addresses. The inbox page
  // stands for it.
  "accounts-page": { replacement: "inbox-home", epic: "F2" },
  // AccountsTable draws the accounts table of the accounts and routes page, which round 6 does not draw. The inbox page
  // stands for it, as it does for AccountsPage.
  "accounts-table": { replacement: "inbox-home", epic: "F2" },
  // AccountAdd draws the Add account form under the accounts table, which round 6 does not draw. The inbox page stands for
  // it, as it does for AccountsPage.
  "account-add": { replacement: "inbox-home", epic: "F2" },
  // RouteContexts draws the contexts section of the accounts and routes page, which round 6 does not draw. The inbox page
  // stands for it, as it does for AccountsPage.
  "route-contexts": { replacement: "inbox-home", epic: "F2" },
  // RouteSeats draws the seats table of the accounts and routes page, which round 6 does not draw. The inbox page stands for
  // it, as it does for AccountsPage.
  "route-seats": { replacement: "inbox-home", epic: "F2" },
  // AccountsNarrow draws the accounts and routes page under 760px, which round 6 does not draw. The inbox page stands for it,
  // as it does for AccountsPage.
  "accounts-narrow": { replacement: "inbox-home", epic: "F2" },
  // UsageBand draws the usage band under the inbox head: each account's 5h, 7d and Fable windows and its reset, which round 6
  // does not draw. The inbox page stands for it.
  "usage-band": { replacement: "inbox-home", epic: "F2" },
  // QuotaRows draws the provider meters in the inbox band and its expanded detail.
  "quota-rows": { replacement: "inbox-home", epic: "F2" },
  // RenameField draws the Rename field over the inbox: the conversation's title in a field, with Save and Cancel, and a refusal's
  // reason under them. Round 6 draws no rename field, and the inbox page stands nearest, for the page the field opens over.
  "rename-field": { replacement: "inbox-home", epic: "F2" },
  "desktop-labels": { replacement: "TitleRow", epic: "F3" },
  // Regions draws a sheet of a contract's blueprints at a moment: its regions in their states, pins and title block. Round 6
  // draws a contract as a block in the transcript, and the contract block stands nearest, as it does for DesignBlock.
  regions: { replacement: "ContractBlock", epic: "F3" },
  // Scenario draws a scenario to run at a moment: its zones and nodes, and each path from its node with its barrier (round 11,
  // INTERACTIONS 14.4). Round 6 draws no scenario sheet, and the contract block stands nearest, as it does for Regions.
  scenario: { replacement: "ContractBlock", epic: "F3" },
  // ActivityLines draws what runs under a conversation as lines above its composer, with a count past three. Round 6
  // draws each running thing as a task line in the transcript, and no line above the composer.
  "activity-lines": { replacement: "TaskLine", epic: "F3" },
  // WorkLink draws what a conversation is working on as plain links in its title row, after the title, with a "+n" control
  // for the rest. Round 6 names what a conversation steers in its rail's tiles, and no link in the title row.
  "work-link": { replacement: "TitleRow", epic: "F3" },
  // HeldCard draws the held card at the desk: the design, contract or epic held open, as a rounded card set into its
  // conversation on the right. Round 6 draws a conversation's epics and contract as its Work cards.
  "held-card": { replacement: "WorkCard", epic: "F4" },
  // HeldSheet draws the held thing where the desk's card does not fit, as a sheet over the conversation. Round 6 draws a
  // panel for a thing as a sheet.
  "held-sheet": { replacement: "Sheet", epic: "F4" },
  // DesignCard draws a design held at the desk: its state, then its contracts in position order, each with its state. Round 6
  // draws a design's contracts as Work cards, and no design's record.
  "design-card": { replacement: "WorkCard", epic: "F4" },
  // DesignWorkCard draws a design on its project's page as one card, a line for each of its contracts or epics (round 8,
  // section 4). Round 6 draws a project's contracts and epics as a Work card each.
  "design-work-card": { replacement: "WorkCard", epic: "F4" },
  // DesignsList draws the list of all a conversation works on, which "+n" in its title holds as a card: each design a block
  // headed by its tab, its epics in its well, then what it steers with no design. Round 6 draws a conversation's things as
  // its Work cards.
  "designs-list": { replacement: "WorkCard", epic: "F4" },
  // DesignFace draws a design's face: a grid of one dot per contract in its tone, or the design's mark with none. Round 6 draws
  // no design, and the rail's tiles, which draw a thing's face, stand nearest.
  "design-face": { replacement: "Tile", epic: "F3" },
  // EpicHeadCommands draws an epic's commands in its head: Pause, Resume, Stop… and its steering, with Stop's question in
  // place. Round 6 draws them in the epic's title row.
  "epic-head-commands": { replacement: "TitleRow", epic: "F4" },
  // ContractWork draws an accepted contract's work by requirement: the epic's door, then each requirement with its state,
  // its tasks and its proof. Round 6 draws an accepted contract as its document, and no work by requirement.
  "contract-work": { replacement: "contract-accepted", epic: "F4" },
  // ContractBand draws the band under a held contract's head: its design's pin and a chip for each of the design's
  // contracts (round 8, contractBand). Round 6 draws an epic's pin over a task's record, and EpicPin stands nearest.
  "contract-band": { replacement: "EpicPin", epic: "F4" },
  // ContractFoot draws the foot of a contract's page in each state round 8 draws it (acceptBar): what is left and Accept,
  // the set-aside form, and what was done. Round 6 draws the contract waiting to be accepted, which stands for it.
  "contract-foot": { replacement: "contract-to-accept", epic: "F4" },
  // DecisionLine draws the line under a contract's title: its care, decisions open, length, record, who made it, the
  // conversation that wrote it, its versions, start order and epic. Round 6 draws it in the contract waiting to be accepted.
  "decision-line": { replacement: "contract-to-accept", epic: "F4" },
  // VersionsTable draws a contract's versions with the steelman pass that read each. Round 6 draws the versions alone.
  "versions-table": { replacement: "contract-versions", epic: "F4" },
  // AfterChips draws what a contract starts after, as chips met or broken. Round 6 draws no start order; Chip stands nearest.
  "after-chips": { replacement: "Chip", epic: "F4" },
  // RatingChip draws a failure's rating, or a contract's level of care, as a chip in its tone. Chip stands for it.
  "rating-chip": { replacement: "Chip", epic: "F4" },
  // ByMark draws who made a change of a contract: the owner in the app or in the conversation, or the Director for him.
  // Round 6 says who accepted a contract in its accepted line.
  "by-mark": { replacement: "contract-accepted", epic: "F4" },
  // QuestionThread draws one design question with its own thread, its own answer box and Accept, in the conversation and in the
  // design. Round 6 draws the Ask alone, with no thread and no box of its own.
  "question-thread": { replacement: "Ask", epic: "F3" },
  // WhoTag draws one of the three makers a design's record names, you, the Director or orreryd, as a tag of one shape (round 8,
  // DECISIONS.md F4). Round 6 draws no maker's tag; its Chip stands nearest.
  "who-tag": { replacement: "Chip", epic: "F4" },
  // DesignEndedBar stands where an ended conversation's dock was while a design it worked is still open, and continues the
  // design in a new conversation (round 8, design-convo-ended). Round 6 draws the Dock's ended state, which stands nearest.
  "design-ended-bar": { replacement: "Dock", epic: "F3" },
  // DelegatedBanner heads a design, or a contract decided under it, with the owner's delegation and what the Director did
  // under it (round 8, delegated-told). Round 6 draws no delegation; its InlineNote stands nearest.
  "delegated-banner": { replacement: "InlineNote", epic: "F4" },
  // DecidedForYou lists every decision the Director made for the owner, one table per kind (round 8, delegated-read-after).
  // Round 6 draws no such list; its RequirementTable stands nearest, for a table of rows.
  "decided-for-you": { replacement: "RequirementTable", epic: "F4" },
  // DesignSteelman draws a design's steelman: its budget's two cells in words, each discovery and closure pass, and the ledger
  // of its findings with who decided each. Round 6 draws no design's steelman; its stage track stands nearest, for the budget.
  "design-steelman": { replacement: "Track", epic: "F4" },
  // DesignPage draws a design's page: its stage strip, what the Director decided for you, its contracts, its steelman, its
  // approach, its questions, its research and its log. Round 6 draws no design's page, and its stage track stands nearest,
  // for the strip.
  "design-page": { replacement: "Track", epic: "F4" },
  // UsagePanel draws a conversation's Usage panel in the right rail: its list total, its four token kinds, and its model-and-agent
  // rows. Round 6 draws no usage panel, and ListPanel stands nearest, for a rail panel in the same frame.
  "usage-panel": { replacement: "ListPanel", epic: "F4" },
  // EpicUsageSection draws an epic's Usage section on its page: each session's row, its model, requests, cache write tokens
  // and list cost, with a bar. Round 6 draws no epic's usage, and TaskTable stands nearest, for the epic's table of tasks.
  "epic-usage-section": { replacement: "TaskTable", epic: "F4" },
  // UsageReadout draws a conversation's usage in its title row: the word usage and the session's list total, lit while the
  // Usage panel is open. Round 6 draws no usage readout, and TitleRow stands nearest, for the title row it sits in.
  "usage-readout": { replacement: "TitleRow", epic: "F3" },
  // SheetHead draws a sheet's head in a design's blueprints: its kind and name, its revisions, its check and its Picture, and the
  // lines under it (round 11, section 14.2). Round 6 draws a held thing as a Sheet panel, which stands nearest.
  "sheet-head": { replacement: "Sheet", epic: "F4" },
  // Sheet draws a sheet whole at a revision and a column: its head, its regions in their states, its pins and its title block
  // (round 11, section 14.2). Round 6 draws a held thing as a Sheet panel, which stands nearest. Its three stories are listed by
  // name, since Sheet is itself a round-6 component.
  "sheet/round-9-head-mid": { replacement: "Sheet", epic: "F4" },
  "sheet/round-9-head-done": { replacement: "Sheet", epic: "F4" },
  "sheet/round-9-store-done": { replacement: "Sheet", epic: "F4" },
  // SheetSmall draws a sheet small, for a track or a transcript card (round 11, section 14.2). Round 6 draws a held thing as a Sheet
  // panel, which stands nearest.
  "sheet-small/round-9-head-small": { replacement: "Sheet", epic: "F4" },
  // SheetCloseUp draws the regions a named epic changed at half size or more, with the rest of the sheet faint around them (round
  // 11, section 14.4). Round 6 draws a held thing as a Sheet panel, which stands nearest.
  "sheet-close-up/round-9-head-changed": { replacement: "Sheet", epic: "F4" },
  // DesignSheets draws a design's sheets, a tab for each, the chosen sheet whole, and new on a sheet that gained a pin or a
  // revision since the viewer last looked (round 11, section 14.2). Round 6 draws no design's sheets, and Sheet stands nearest.
  "design-sheets/round-9": { replacement: "Sheet", epic: "F4" },
  // BlueprintLanguage draws the blueprint language section by section, each entry with its swatch, and the worked example as a Sheet
  // (round 11, INTERACTIONS 14.2). Round 6 draws no blueprint language, and Sheet stands nearest.
  "blueprint-language/all-sections": { replacement: "Sheet", epic: "F4" },

  // Pins draws a sheet's pins, each a numbered balloon on its region, its look the standing it has at the moment (round 11,
  // INTERACTIONS 14.5). Round 6 draws an epic's pin over a task's record, and EpicPin stands nearest.
  pins: { replacement: "EpicPin", epic: "F4" },
  // TitleBlock draws the title block under a sheet: each pin's words and its line, then what won't be built and what two parts
  // changed (round 11, INTERACTIONS 14.5). Round 6 draws a contract's requirements with their states, and RequirementTable stands
  // nearest.
  "title-block": { replacement: "RequirementTable", epic: "F4" },
  // Talk draws a conversation sheet: one turn for each region, who speaks and what is said, an answer that goes struck and one
  // that comes in chalk until its part lands (round 11, INTERACTIONS 14.4). Round 6 draws a conversation's turns as Reply and
  // YouBlock, and Reply stands nearest.
  talk: { replacement: "Reply", epic: "F4" },
  // Calls draws a who-calls-whom sheet: an arrow between lanes for each call, with the number of its part at its tail (round 11,
  // INTERACTIONS 14.4). Round 6 draws no sheet of lanes, and Sheet stands nearest, for a panel of a drawn thing.
  calls: { replacement: "Sheet", epic: "F4" },
  // Fault draws a fault sheet step by step: one beat in its lane for each region, at its step and across its span (round 11,
  // INTERACTIONS 14.4). Round 6 draws no fault, and Sheet stands nearest, for a panel of a drawn thing.
  fault: { replacement: "Sheet", epic: "F4" },
  // World draws a world sheet: each region's shape on a figure, an outline until a part makes it, with its name and a line on a
  // leader (round 11, INTERACTIONS 14.4). Round 6 draws no figure, and Sheet stands nearest, for a panel of a drawn thing.
  world: { replacement: "Sheet", epic: "F4" },
  // Measure draws a number to measure: one axis from low to high, with a histogram, a band and a step for each part that moved
  // it (round 11, INTERACTIONS 14.4). Round 6 draws no axis, and Gauge stands nearest, for a number and its state.
  measure: { replacement: "Gauge", epic: "F4" },
  // Arriving draws a sheet of a contract's blueprints as its Field.Watch events move it on: a batch fills the regions it changed, and
  // a landing crosses them with a sheen (round 11, INTERACTIONS 14.10). Round 6 draws a contract as a block in the transcript, and the
  // contract block stands nearest, as it does for Regions.
  arriving: { replacement: "ContractBlock", epic: "F3" },
  // BlockedGoal draws a goal with nothing to show it is done: a sheet with a dashed grey edge, the goal in the owner's words, the
  // conversation's question, and each offer, which the owner presses to answer (round 11, INTERACTIONS 14.6). Round 6 draws no goal with
  // nothing to show it, and Sheet stands nearest, for the sheet it is drawn in.
  "blocked-goal": { replacement: "Sheet", epic: "F4" },
  // PinNote draws the note under a pin beside the field: ON PIN and its words, a box, Cancel, and Send to the conversation's code
  // (round 11, INTERACTIONS 14.8). Round 6 draws no note on a pin, and Sheet stands nearest, since the note is drawn under a sheet.
  "pin-note": { replacement: "Sheet", epic: "F4" },
  // FormingSheets draws a design's sheets as he presses a pin on them and a revision arrives: beside the field, in work, and the
  // revision wiped in on the clock or cut (round 11, INTERACTIONS 14.8). Round 6 draws no design's sheets, and Sheet stands nearest.
  "forming-sheets": { replacement: "Sheet", epic: "F4" },
  // AccountsRound9, HostsPush, HostCapacity, CfPlanet, CfFlight, CfMoons and ScLink draw each sheet of a design's blueprints at its
  // start, at each capture of its record's series and at its goal, from the fixtures (round 11, INTERACTIONS 14.4). Round 6 draws no
  // design's sheets, and Sheet stands nearest.
  "accounts-round9": { replacement: "Sheet", epic: "F4" },
  "hosts-push": { replacement: "Sheet", epic: "F4" },
  "host-capacity": { replacement: "Sheet", epic: "F4" },
  "cf-planet": { replacement: "Sheet", epic: "F4" },
  "cf-flight": { replacement: "Sheet", epic: "F4" },
  "cf-moons": { replacement: "Sheet", epic: "F4" },
  "sc-link": { replacement: "Sheet", epic: "F4" },
  // Scenes draws the sheets of a design together at a moment the contract cites: round 9's #mid, #pour and #done, hosts push's #hmid,
  // and each design's #planet, #flight, #ato and #backend with its -mid (round 11, INTERACTIONS 14.4). Round 6 draws no scene of a
  // design, and Sheet stands nearest.
  scenes: { replacement: "Sheet", epic: "F4" },
  // Frames draws Common Frame's planet once its offer is accepted, the sheet the offer's pin lands on saying new (round 11,
  // INTERACTIONS 14.6). Round 6 draws no design's sheets, and Sheet stands nearest.
  frames: { replacement: "Sheet", epic: "F4" },
  // BlockedLine draws a turn that blocked the conversation as one line in the transcript: blocked, the turn's blocked time, then
  // the longest call's tool, label and time. Round 6 draws a tool call as its line, and a blocked turn's longest call is one.
  "blocked-line": { replacement: "ToolLine", epic: "F3" },

  // ---- single stories of round-6 components, each the component in a state round 6 does not draw ----

  // HappeningList draws the history of the holder epic, and an empty history.
  "happening-list/holder": { replacement: "HappeningList", epic: "F4" },
  "happening-list/empty": { replacement: "HappeningList", epic: "F4" },
  // TitleRow draws a crumb and a state, a blocker, and a page's commands.
  "title-row/crumbs-and-state": { replacement: "TitleRow", epic: "F3" },
  "title-row/blocker": { replacement: "TitleRow", epic: "F3" },
  "title-row/with-commands": { replacement: "TitleRow", epic: "F3" },
  // StateGlyph draws broken, a ring cracked through, for a failed row and an unbound pane: round 6 draws no such state.
  "state-glyph/broken": { replacement: "StateGlyph", epic: "F2" },
  // ConvoRow draws a conversation that holds what it opened, its block the tab and its row and the open row necks: round 6
  // draws a conversation's row and what it steers, and no held thing.
  "convo-row/held": { replacement: "ConvoRow", epic: "F4" },
  // ConvoRow draws round 8's design blocks (section 4): what a design asks with its running steps before its contracts, its
  // epics after acceptance with what the start order holds them for, and a design that owns nothing. Round 6 has no design.
  "convo-row/design-asks": { replacement: "ConvoRow", epic: "F4" },
  "convo-row/design-epics": { replacement: "ConvoRow", epic: "F4" },
  "convo-row/design-owns-nothing": { replacement: "ConvoRow", epic: "F4" },
  // RunRow draws a thing running for a conversation or a design as a small row in the tree (round 8, D11, D13): round 6 drew
  // running things as a rail's tiles and its list panel, which round 8 replaced.
  "run-row/agent": { replacement: "ConvoRow", epic: "F4" },
  "run-row/shell": { replacement: "ConvoRow", epic: "F4" },
  "run-row/step": { replacement: "ConvoRow", epic: "F4" },
  // RunningCard draws a running thing held open as a card, what it is for and what it is doing (round 8, D11). Round 6
  // listed running things in ListPanel beside the conversation.
  "running-card": { replacement: "ListPanel", epic: "F4" },
  // DesignBlock draws a design's record in the transcript as one line, by its kind (round 8, section 4): an answer, a
  // delegation, a steelman pass, a contract proposed or accepted, a refused write. Round 6 has no design, and its contract's
  // block in the transcript stands nearest.
  "design-block": { replacement: "ContractBlock", epic: "F3" },
  // HostLabel's heading state is its card-heading form, the host a card's rows are grouped under: round 6 names it CardHeading,
  // and this story bears the name heading.
  "host-label/heading": { replacement: "HostLabel", epic: "F2" },
  // HostLabel's down state is the host beside the word unreachable, which round 6 draws within InboxRow's Unreachable state, so
  // HostLabel stands for it.
  "host-label/down": { replacement: "HostLabel", epic: "F2" },
};
