# Round 8 as built: what the web client still lacks (2026-11-27)

Five read-only audits compared every round 8 scenario (D1–D22) with the web client on branch `web/inbox-round8-pass`
(checkpoint `2740a0d37`), from source: the wireframe's `js/` and `css/` against `web/src`, and `proto/orrery/v1` for
what the server sends. Nothing here was rendered by the auditors. **[server]** marks a gap whose data no RPC serves today.
Android was not audited.

Owner decisions that stand against the wireframe, so are not gaps: the subject band, goal line included, is gone
(2026-11-26, "remove the whole band"); D22 (seam, line-and-fold motion, two-line epic summaries, design head of short
name + summary, no contract count or state line).

## 1. Heads, cards and sheets (shared)

- Held card head: a design by its short name (`designName(id)`), not `design.title`; a contract's or epic's parent crumb
  by the design's short name; a second line of state pills toned by state (design: "research · 4m", "4 questions for
  you", "1 of 4 released", "2 building", "steelman: discovery · 3:12", "decisions delegated"...; contract: "proposed ·
  v1 · 6m", "proposed · nothing left", "being revised", "refused by the checks", "accepted · v2 · its epic is building",
  "set aside", "accepted for you · v1"); the contract's doc mark tinted by state, and an accepted contract's mark its
  epic's rim. One head: the page under it draws no second title row.
- Phone sheet head: the design's dot-grid face and "working on", "‹design› /" parent link, the pills line, and for a
  contract the band of the design's contract chips under it. The sheet hides the inner page's crumbs and host strip, as
  the card does.
- Title row: Find and More are raised buttons with words ("Find /", "More"); on the phone Back and More are raised (D7).
  The machine band leads with "machine" and draws cpu/ram/disk/net meters. On the phone the folded head is the title row
  alone: no line of asks or badges (D9); the machine row shows when open and the host is named only when it is folded.
- Work link in the title: a design's face is a grid of one dot per contract toned by state (the design icon while it
  has none), named by its short name; an epic's face is its rim. "+N" opens the list of all the conversation's designs
  as a held card (tab with face, name, "design", state words; asks under it; epics in a well), not a dropdown.
- A real design with one contract is drawn (tree, title link); only the stand-in design whose id equals its one
  contract's id is dropped.

## 2. The design page

- Lede: "What you asked for" on the owner's rail, the idea, "written by the Director from this conversation, 13:02",
  then a "Worked in · ‹conversation› ›" door. **[server]** the idea and its source.
- Stage strip: words under every reached stage and the current one, wrapping ("3 back · 1 running · 1 blocked", "4
  asked · 0 settled", "discovery running · 3:12", "0 of 4 accepted"...); the current stage's tone is attention when the
  design waits on him, live otherwise; Research stays current while scouts run with questions out; on the phone a line
  under the strip ("**Research** · starting").
- Now: a section with a sentence and the needs list (icon, ids, text, act "Go to them ›" / "Read and decide ›",
  linking to #questions or the contract). The sentence is composed by the client from the record.
- Section heads: icon and hue per section (Contracts doc/4, Approach gear/5, Questions question/3 and attention while
  open, Research search/1, Log retry/1, Steelman steel/2, Decided for you agent/engine) and counts in words.
- Research: one table row per step: state glyph, the question in bold, a second line (one-line answer / what it does /
  "Blocked: …" attention / "The step failed: …" bad / "NOT FOUND. …" attention), end chips ("not found", "started
  again"), time or running clock, chevron. One row opens at a time, lit, to its report: Answer; Evidence as file:line in
  the link colour then the source text; NOT FOUND evidence with "checked: `cmd`"; Not inspected; Reproduction; Blocked;
  Failed; Became. Reproduce steps are drawn; a blocked scout reads blocked. **[server]** a running scout's current
  read, the failure reason and end time, "Became", the link to the step that restarted it.
- Approach: raised cards in columns (recommended primary hairline, chosen focus hairline, others well-ground ink-2),
  uppercase label-face fact names; "From research" as chips with the search icon and the step's subject; before a
  choice "Put to you in the conversation 13:28. The Director goes on with the recommended one unless you say otherwise."
  and the count; after it "Chosen by you · 13:31" with his words once.
- Contracts ("Contracts and their epics" after acceptance, count in words): an order map at the desk (nodes by start
  order, toned by state, dashed while drafting, edges met green / broken dashed attention, each a link); a table with
  heads ('', contract, care, starts, ''); each row a link: doc mark toned (an epic's rim after acceptance), name and
  vN, the title, a blocker line in attention ("1 decision · 1 added row · read “can't be undone”", "starts after
  pilot-push, which is set aside"), care chip (severe red, serious yellow, limited plain) with a length meter when long,
  "starts first" or after-chips (met: check and ok; broken: attention), a toned state pill ("being drafted", "proposed
  · nothing left", "building", "waits for change-feed", "released v0.47.0", "ended with gaps", "cannot start"), a
  chevron; after acceptance the epic's full row with its running steps in a well under it; the set-aside row dimmed; the
  note "The Director set this division and this order. To change either, say so in the conversation." **[server]** the
  release version; drafts (`contract_drafts`).
- Questions: open first, then settled. Open thread head "ASKS YOU · Q1 · the Director · 13:04 · office-alerts", a state
  chip ("the Director answered you" attention / "the Director is reading your answer" live), "also in the
  conversation". Options with a/b key caps, bold name, recommended chip. Foot: a one-line box, an icon-only Send
  (primary only with a draft), and "Accept: ‹recommended option›" (primary while the box is empty). Thread messages: a
  who tag (the Director's in engine colour), "13:21 · in the conversation", body-size text, the owner's on his rail.
  Settled line: "YOU SETTLED" / "THE DIRECTOR SETTLED" (engine) on the ok rail, the id, the short question, the answer
  in bold, "· 13:19", then how ("you accepted the recommendation, in the conversation", "from your answer in the
  design: “…”"), then "N messages about it". **[server]** option descriptions and "Why:", "concerns R1" chips, a
  question back that settles nothing and the Director's reply in the thread, where an answer was given, what the
  Director took an off-option answer to mean.
- Log: newest first with "N earlier" fold; columns time (small mono), who tag, a sentence with bold ids ("Settled
  **Q1**: as guessed. You accepted the recommendation."), the reason under it (his words on his rail). **[server]**
  log lines for design create, design order, and a pass's return.
- Loading: "Loading ‹name›…" alone in the card. Unavailable: "The server could not read this design's record. Nothing
  was lost; it is the reading that failed." with "Try again" (`refetchDesign`).
- Conversation ended with the design open: a bar where the dock was ("ended · 2d ago", "This conversation has ended,
  and ‹design› is still open: … Continue it in a new conversation, which starts with the design and its log.",
  primary "Continue in a new conversation" calling `Designs.Continue`); the page's door "· ended 2d ago", pills, a hint
  row with the same button (a cmdbar on the phone).
- Delegation: a banner as the page's first element (engine rail and fill, "Decided for you by the Director", "Delegated
  by you · 13:58" and his words, then what was done under it and "What it decided, with its reasons ›"); "Decided for
  you" as one table per kind (Questions it settled, Findings it decided, Added rows it kept or struck, Contracts it
  accepted or set aside): id chip, what, what it chose (engine bold) and why, a link to the row. The same banner on a
  delegated contract. **[server]** the contract of a kept or struck added row.
- Steelman: a "Steelman" section head with its note ("discovery used · 2 findings wait on you", attention variant).
  Budget cells: left ("1 left · the Director runs it when the drafts are whole", "1 left · after discovery"), running
  with its clock, used ("✓ used 14:20 · ‹verdict›", done when READY), blocked (red: "came back blocked 14:11 · still 1
  left"), unused (lock + the reason from the "closure skipped" log words). Pass lines ("**Discovery** ◌ is reading … ·
  3:12" live; "returned [verdict chip] 14:20 · read …", verdict chips toned with icons). Discovery's return: "Strongest
  case for this design" and "Strongest alternative, and when it wins" blocks, "Evidence and coverage" (served in
  `DesignStep.report`). Closure sub-head, "What it was told changed" (the delta, from the log), its verdict, end lines
  ("The steelman is finished. Both passes are used.", the revised / accepted-risk / skipped variants). Ledger head
  "Ledger, frozen · 6 findings · 3 adopted · 1 deferred · **2 wait on you**", frozen time and why (closure started /
  skipped). Findings: well ground, rail attention when open and engine when the Director decided; id chip, impact, lock
  when frozen, disposition chip toned with icon (open, adopted, rejected, deferred, and words for revised after closure
  and accepted as a risk); "Adopted by the Director · 14:20" (engine) with its reason; "Smallest change", "Affects",
  "Evidence", Closure chip (satisfied / still open / a change raised a concern) and note, "After closure" row; settled
  findings fold; concerns the changes raised under their own sub-head; on an open finding "Talk about this finding"
  (the composer's About). Blocked passes say so with what blocked them. **[server]** what a pass read, the return time,
  "Not inspected", closure's "What it asks for", blocked-on text, the finding↔question link ("Waits on Q5"), affected
  rows, a concern's evidence and change, the revised line, and disposing a finding from the page (`Dispose` is
  engine-only).

## 3. The contract page

- Band under the head: the design pin (icon, bold short name, "proposed · 0 of 4 accepted", its blocker in attention,
  "open the design ›") and a strip of one chip per contract of the design (name, short state, the current one marked;
  after acceptance led by the epic's rim).
- Decision line: "Level of care [chip] set by [F2]"; length as the `Meter` from `ContractsGetResponse.length` (ok, warn
  "· long", crit "· very long", with its title), not counted in the client; record words "v1 · proposed 15:03, after
  the steelman's closure" / "v2 · proposed 15:07 · no steelman pass read v2" (from `read_by` and the steps); a by-mark
  "Accepted by you · 15:04" (or "· in the conversation", or "by the Director … for you, under your words of …") from
  `ContractStateChange.maker`, never "the session", then his words; "written by the Director in ‹conversation›" with
  the chat icon and a link; the versions toggle with a chevron; start order chips ("after [change-feed]" / "starts
  first"); "its epic · building · 0 of 3 proven" with the pools icon. **[server]** a start-after reason.
- Versions table: a fifth column "steelman" ("read by discovery" / "read by closure" / warn "no pass read it").
- Foot: what is left from `get.left` (decisions, carried design questions, undecided added rows, unread irreversible,
  revising, refused), "N left: … Each can be said in the conversation."; Accept offered only when nothing is left (today
  it is offered with an added row or a carried question open — a correctness bug); order Talk (touch) · Set aside…
  (quiet) · Accept, "Accept v1" when enabled; errors and notes inside the bar with a warn icon ("Not accepted: …
  Nothing changed."; "v2 arrived while you were reading v1. Nothing was accepted. Read what changed, then accept." with
  a primary "Read v2"); ready: ok note "Nothing is left to settle. Accept here, or say so in the conversation.";
  accepted: ok note "Accepted, and frozen at v1, in the app." with the by-mark and "Open its epic"; revising: "The
  Director is revising v1. Accept opens again when v2 is proposed."; set aside: "Set aside 15:10. Nothing was built."
  with the by-mark and Reopen (retry icon); reopened: a note at the body's top and "v1 · set aside 15:10 · reopened 15:40".
- Set aside form: "Set ‹name› aside?", the explanation (with the successor sentence from `after`), "Why, in your
  words" over a text area, "Keep it proposed" (quiet) and "Set aside" (danger, disabled until there are words); on the
  phone the bar opens a sheet with the same.
- Revising (`get.working`): rows being revised, written or removed with a dashed live rail and a live chip; the pill;
  the foot. Refused (`get.refusals`): the draft drawn from its rows, the bad pill, "not proposed · refused 15:03", the
  refused row's bad rail and reason, "Still being drafted…" — and no "contract unavailable" when the first proposal
  was refused.
- Decisions: the count and attention include carried design questions; every decision drawn as a question thread
  (§2); "None. Settled:" ok note above settled threads. **[server]** answering a `ContractDecision` from the page.
- Additions: columns ['', what, why, cost, ''] with the A1 id chip and "at R4"; an undecided row on the attention rail
  with "Asked in the conversation 15:03. Say “keep it” or “strike it” there, or press here."; kept/struck replace the
  buttons with a chip (check / cross) and "Kept by you · 15:09" plus his words; "not decided" on a frozen contract;
  "Nothing was added. Every row traces to something you said."; Talk on addition rows.
- Rows: requirement evidence in code (F3) and its conclusion drawn; care note "Level of care: **severe**" toned with
  "set by [F2]"; release steps head "2 steps · 1 cannot be undone", undo "none: cannot be undone" bad chip, "you read
  this", "Then:"; checks as a keyed list with the fixed Quality bar line; "changed in vN" on rows only, never section
  heads; struck rows ink-4 in both cells. **[server]** failure verbs ("prevent:"), premise survives/cannot survive,
  separate test and command fields, the keyed checks beyond Quality bar, a rated-by line on a failure.
- Tables inside the card follow the card's own width: a container query on the held card switches them to the phone
  table under 760 of it (heads hidden, wide cells spanning).
- "Can't be undone" read: `contracts.shown()` is called and `get.shown` read, so the read survives a reload and the
  server's `left` clears.
- Accepted contract's work: "The work" head (pools icon, "1 of 4 requirements proven"); the epic as a large rim, bold
  name, pill, sentence, "open the epic ›"; requirement states with icons and tones (proven ok, being worked live, held
  on you attention, failed bad, not reached); tasks with pips, name and doing; separate red and green proof cells (from
  Epics.Get runs); row notes.
- Dock About line names the contract: "about **office-alerts R4** · …".

## 4. The inbox, rail, project page and activity

- Design block: what the design asks, under its summary ("each contract has something for you", "2 questions open");
  its own running steps (scouts, steelman) as rows before its children; released epics quiet at the foot. Contract
  blockers name what is left ("1 decision · 1 added row · a step that cannot be undone").
- Epic words: "released v0.47.0" **[server: version]**, "ended with gaps", "waits for office-alerts and pilot-push"
  (grey rim), "cannot start: pilot-push ended with gaps".
- A design that owns nothing: "started just now", "researching", "4 questions for you"; its conversation row turns to
  waiting while questions are open.
- Waiting chip narrows a design's children too; an archived conversation's design still waits and is counted.
- Rail: epic marks are rims (ended ones ink-4); the conversation's mark opens it; the tab holding the open thing is on
  the bracket's ground to the rail's edge; running things and design steps in the tab.
- Project page: one design card per design (tab with icon, name and toned state pill; now sentence; a line per child
  with mark, name, toned state words, start order, chevron; asks with Open; foot "started 13:02 · 4 contracts" and
  "Open the design"), not a card per child. **[server]** context on a row.
- Activity: design steps (scouts, steelman) as lines above the composer first, with their clocks; a shell's what in
  mono; only the opened line is lit. Opening a running thing is a held card (Fold back, glyph, "running", "‹who› ·
  ‹what›", pill with clock; "What it is for" with the brief and "Started by this conversation's turn at 14:20…"; "What
  it is doing") with a row under its conversation in the tree, not the round-6 side panel. No duplicate task line at
  the reader's foot; a failed task line's end in bad. **[server]** a sub-agent's own tool lines; pane activity.
- Transcript: design records as one-line blocks (rail and icon by kind, label "Design" / "Answered" / "Recorded" /
  "Steelman" / "Delegated", text, "· more", the slug or id as a link with a chevron); epic events led by the epic's rim;
  a research step's end named by its subject; design tool lines shown compactly ("design_steelman discovery · the four
  drafts 3:12"); the refused line for a second conversation ("This conversation cannot change ‹design›: another
  conversation works it."). **[server]** design-start, split and pass-return events.

## 5. Notices

- Rail and lead icon toned by state (attention peach, ok green); icons steel / doc / check by kind; actions "Open the
  conversation" (primary on attention), "Read", "Open", then a quiet "Dismiss"; the notice's own title; centre rows bold.
  **[server]** design notices (questions asked, steelman back, contracts proposed, released, cannot start), the design
  key on a notice, landing at the asking message.

## 6. Motion

- A move to another conversation also fades the machine band and the send box (flows 10a).
- The phone's band under the head arrives over `move-state`.

## 7. What the server must add (collected)

Design: the idea and its source; log lines for create, order and a pass's return; design-start / split / pass-return
transcript events; drafts. Steps: end time, failure reason, what a step is reading / read. Questions: option
descriptions and reasons, the rows a question concerns, a question back that settles nothing and the Director's reply,
where an answer was given, the reading of an off-option answer. Steelman: "Not inspected", closure's "What it asks
for", blocked-on text, finding↔question link, affected rows, a concern's evidence and change, the revised line,
`Dispose` on the web service. Contracts: start-after reasons, failure verbs, premise survival, test/command fields,
keyed checks, answering a `ContractDecision`, the contract of a delegated keep/strike. Epics: the release version.
Notices: design kinds and keys, the asking message. Activity: a sub-agent's tool lines; pane activity. Rows: context.
