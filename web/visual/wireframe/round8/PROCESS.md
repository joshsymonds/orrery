# How the owner actually works a design

Written before any drawing was changed, from his transcripts and from the records his brainstorms left. Every claim
cites where it comes from. Round 8 draws this process and nothing else; what I would change is in `PROPOSALS.md`.

## Sources

Transcripts are Claude Code `.jsonl` files under `~/.claude/projects/`. A citation is the file's letter, the line
number in the file, and the first eight characters of the message's uuid: `[D2 L4251 9504336e]`. A message he typed
while a turn was running is stored as a queued entry with no uuid: `[C L580 queued]`. Quotes keep his typing.

| letter | file | what it is |
|---|---|---|
| D1 | `-home-joshsymonds-Personal-orrery-worktrees-design-system/68790524-e88f-4715-b138-50d5da1ef1e8.jsonl` | the first round-6 Director, Nov 18 to 20 |
| D2 | `-home-joshsymonds-Personal-orrery/b73c19a4-612d-42df-b332-9034939fb613.jsonl` | the second Director, Nov 20 to 22 |
| G | `-home-joshsymonds-Personal-gambit--claude-worktrees-proportion-repairs/c52949fa-035d-4647-baea-81ad1760a08d.jsonl` | the brainstorm that made the readable contract, Sep 20 |
| T | `-home-joshsymonds-Personal-orrery/f40fb123-8685-4103-9b96-93ba69e8ac7d.jsonl` | "the inbox tidies itself", Nov 22: one design, two contracts |
| S | `-home-joshsymonds-Personal-orrery/33e9bd34-08c4-42d6-b548-ae86eb9771e1.jsonl` | styling diagnoses that became two contracts, Nov 22 |
| C | `-home-joshsymonds-Personal-orrery/d331e8b8-e7d2-4ddd-9e46-478c11b63d21.jsonl` | bringing Gambit into Orrery, and his review of round 8, Nov 22 |
| E | `-home-joshsymonds-Personal-orrery/b280d69f-3b3e-407d-866b-6e898c10f08e.jsonl` | an earlier Director, Nov 16 to 18 |
| N | `-home-joshsymonds-Personal-orrery/ac5ed3d1-e570-441c-8ee6-3ce1b8b32c6d.jsonl` | the say-now and no-step-wait contracts, Nov 18 |
| A | `-home-joshsymonds-Personal-orrery/3fc99549-fae3-4715-b116-a1c01c86ac5e.jsonl` | the web foundation epics, Nov 18 |
| H | `-home-joshsymonds-Personal-decohered/10889ac8-2c91-4959-9a25-519005447d7e.jsonl` | the Hookshot Director, Nov 13 to 22 |

Records are under `~/.gambit/`, cited as path and line: `orrery-0668c87/orrery-legible-epics/decisions.md:19`.
`ROUND6-BRIEF.md` and `watch/prompt.md` are in `~/.gambit/orrery-0668c87/`. Round 6's `DECISIONS.md` is in this
repository at `web/visual/wireframe/round6/`; its left columns are his notes.

Counts over the records were made on 2026-11-22 with `grep` over `~/.gambit/*/*/decisions.md` (260 files) and
`~/.gambit/*/*/design-ledger.md` (113 files).

## 1. How a design starts

It starts inside a conversation that is already about the thing. There is no start screen, no form, and no kind of
session.

- He has said so twice. Before round 8: "Just an existing kind of session, it just uses MCP tools to invoke the
  contract. It can appear in the right like other action bar items." `[C L580 queued]`. After it: "I DON'T want a new
  type of session type for Design. It's something you can do in any session and Epics are linked to it, but you don't
  start a 'Design session' or a 'Regular session.'" `[C L2230 63c9ab18]`.
- Most often it follows a discussion. He had the Director walk through a finished epic piece by piece
  `[D2 L3982 0eef785b]`, then, a quarter of an hour later: "Agreed, let's gambit:brainstorming this."
  `[D2 L4251 9504336e]`. After research on unreadable contracts: "Yeah let us gambit:brainatorming this properly
  (sincd we have good research done already). Epic goal is adding in standard of care…" `[G L2080 f70d91e9]`. Also
  `[E L11587 3a29ba1a]`, `[C L1836 5f699cf2]`.
- Sometimes the first message states a problem and leaves the choice open: "…I need some good way to have sessions
  automatically move themselves off when I'm done or when I appear to be done. Maybe worth brainstorming?"
  `[T L4 f269df02]`. The conversation decided to: "I'll start the brainstorming flow" `[T L28 6a71caee]`.
- Sometimes he asks for diagnoses first: "I'm not telling you to fix this. I want diagnoses, and then we'll do a fix
  epic." `[S L533 66a96688]`.
- Sometimes the Director starts them itself for a backlog he approved: "Good, agreed. Let's commit and begin writing
  and planning all epics." `[D1 L2195 727bb924]`.
- He never restates the idea for the record. The Director takes it from the conversation and picks the name
  `[D2 L4326 f829fca7]`, `orrery-0668c87/orrery-legible-epics/decisions.md:1`.

## 2. Research

- The Director starts it at once, by itself, and says so: "I've dispatched five read-only scouts against current main,
  and their results will arrive as events" `[D2 L4379 bd1dcf0a]`; "The scout is running. I'll wait for its report
  before asking you anything, so the questions come with the facts behind them." `[D1 L2346 7c594100]`.
- He reads research as the Director's summary in chat, a few bullets with file and line as each scout returns:
  `[D2 L4454 5b2a1c0d]`, `[D2 L4485 d3a6d2e0]`, `[D2 L4504 d1b81dc9]`, `[T L350 f9694cb6]`.
- In the sessions read he never asks to open a scout's report or a packet file.
- He could not see the steps running, and said so: "Are you sure the steelman is running? I'm not sure I see it."
  `[T L748 3e7ceab5]`. The reason given: the inbox draws a step only under a listed epic, and a design's record is not
  listed until it is accepted, so "every brainstorming-stage step is hidden from the inbox" `[T L771 4fbf5699]`.

## 3. Questions

- The Director asks in prose, in the chat, two to four at a time, numbered. Each has its options and "I recommend…"
  with the reason: `[D2 L4379 bd1dcf0a]`, `[D1 L2363 8020603f]`, `[T L314 0e05bd71]`, `[G L2133 f3b70096]`.
- Questions go out while research still runs and stay open while the Director does other work: "The four questions
  above are still open for you." `[D2 L4399 c1854567]`.
- He answers all of them in one message, by number, in a few words each:
  - "1. Agreed. / 2. I'm fine with it answering questions as Director, and bubbling up only clear or total catastrophes
    to me directly. / 3. Releasing should not be deterministic … How does it work now? / 4. However many."
    `[D2 L4549 53560fb5]`
  - "1. A and B, I'm fine with a Haiku check on it too… / 2. Sounds good… / 3. Yes, hiding. / 4. Probably reasonable…"
    `[T L354 3ac93744]`
  - "D1. Agreed. / D2. Definitely agreed." `[T L557 1c717369]`; "1. Agreed with B. / 2. Yes, they go away…"
    `[T L650 ff166b5a]`; "All as you say" `[D1 L2368 7319c353]`; "Yes to all." `[S L1065 24f1234e]`; "Agreed."
    `[S L1341 1cfbef14]`; "Your recommendation carries both questions." `[G L2270 2b7f37fd]`.
- An answer is often none of the options. It is a new direction ("1. Planner rule only. Not all epics are gonna be the
  same…" `[D2 L4596 99f9c852]`), both options at once ("A and B" `[T L354]`), or a question back ("How does it work
  now?" `[D2 L4549]`; "2. Explain this more?" `[E L11587 3a29ba1a]`; "2. What is Dismiss here?" `[D1 L95 f5c55e3b]`).
- The Director says back what it took: "All four settled: 1. Interface wave: a strong planner rule…"
  `[D2 L4598 956921a2]`; "Your answers, restated:…" `[G L2153 893414da]`; "Recorded:…" `[D1 L2371 0105fa94]`.
- He does not want a Director to use the blocking question tool: "do not use the question tool since it blocks you from
  directing in this pane" `[H L9846 6e03dbc7]`; "Do not use the AskQuestion tool or block the main thread here"
  `[E L6593 26713ff6]`.
- After the second version of round 8 he asked for more than one message can give: "is it possible to have a text box
  in the design view, AND a similar text box in the conversation view? … a sub-conversation … so I don't have to answer
  like: 1. Yes. 2. Yes. … Might also be nice just to have an 'Accept' button that does the same thing."
  `[C L2290 d4bc3c81]`. That is a wish for the product, not how he has worked so far.
- On controls: when the Director proposed "Decisions get real option buttons with the recommended one marked" on the
  page `[C L310 b7827613]`, he answered "6. Seems reasonable." `[C L580 queued]`. After round 8 he ranked them: "the
  Director can present the questions to you as well (or tell you to find the design questions in the design). Either way
  it should have tools to resolve the design questions via chat, not just via button presses." `[C L2230 63c9ab18]`.

## 4. Approaches and the design

- Presented in chat. Approaches A, B, C with the recommended one first and why the others lose
  `[D1 L2382 e50f8ded]`, `[G L2153 893414da]`. Then the design, as a short list of requirements under each epic's
  name, followed by "Four decisions:" `[D2 L4586 4047bd8c]`.
- He answers the same way as any question round `[D2 L4596 99f9c852]`.

## 5. Splitting, and the order epics start in

- The Director proposes the split in chat as a table: epic, scope, main code, then the order `[D2 L4564 acffed94]`.
  His whole input was "4. However many." `[D2 L4549 53560fb5]`. Another time: "run both at once and reconcile style
  changes. They should not overlap." `[S L1101 8e55513e]`.
- The Director splits again by itself when a contract runs past the line limit, and tells him after: "I split
  feature-branch in two so each contract fits the 40-line cap." `[D2 L4907 88d2a356]`; after he had agreed: "The
  changes from the plan you agreed: Feature-branch split. Even tightened, it ran 51 lines…" `[D2 L5497 1ffc4ad2]`.
  Delegates do the same: `Hookshot-0440738/longshot-port/decisions.md:2`, `ROUND6-BRIEF.md:47-48`. 164 of the 260
  decision logs mention the line limit.
- The order is said in chat ("planner-graph waits on feature-branch" `[D2 L4907]`) and kept by the Director: an epic
  that must wait is "marked held in the ledger" `[D2 L5497]`, and a timer creates it when the epics it comes after have
  released (`watch/prompt.md`, and the tick's item 4 at `[D2 L4385 0c480398]`).
- He has never moved a requirement between contracts or drawn an order himself. What he has said about the result:
  "29, Jesus. Can we break them up to land more simultaneously? This is just way too many to do sequentially."
  `[D1 L5631 fcfec267]`. After round 8: "a 'split' screen is also totally useless UX. It's something a Director should
  handle in conversation." `[C L2230]`.
- He raised the level above the epic himself: "we might need to split a contract into multiple parts, hmm. Do we need a
  structure ABOVE an epic that we work from and identify?" `[C L580 queued]`. The records already share one ledger
  across several contracts: `orrery-0668c87/orrery-contract-record/design-ledger.md:3`,
  `orrery-0668c87/inbox-tidies-itself/design-ledger.md:3-4`.

## 6. The steelman

- It runs by itself. The Director starts discovery when the packets are drafted and does not ask: "All six fit.
  Dispatching one steelman pass per packet." `[D2 L4874 8bac651b]`; `[T L542 2e76dd88]`;
  `orrery-0668c87/orrery-legible-epics/decisions.md:12`. After round 8: "What is the 'Run discovery' button doing there?
  No no, this must be handled automatically from the Director." `[C L2230]`.
- He does sometimes ask for one in words, as a check on an idea: "Let's steelman this against Astra and see what it says"
  `[G L285 0ef781f0]`; "No no. Please steelman it first with Astra; let's sanity check ourselves." `[G L1815 5aa00b61]`;
  "Do we still steelman these? When or where does that happen?" `[E L2203 00cc59dd]`.
- When it returns, the Director sorts the findings. It adopts by itself every finding that only needs the text
  changed: "I'll adopt every finding that needs only a packet edit." `[D2 L5155 3f36923e]`; "I'll fix the other seven
  as the reviewer suggests" `[S L1337 d42f7db5]`; "I'm adopting these from the code:" `[T L646 d77b8211]`.
- It brings him only the choices, numbered, its recommendation first, for every contract at once: "Here are the
  decisions, with my recommendation first. Reply 'all recommended' or change any by number." `[D2 L5155]` (nineteen
  decisions for six epics); "Decisions, both epics together:" `[S L1337]`; "Two decisions for you:" `[T L646]`.
- He answers in one message: "Agreed on all. Begin implementation." `[D2 L5289 a052793f]`; "1. Agreed with B. / 2. Yes,
  they go away…" `[T L650 ff166b5a]`; "Agreed." `[S L1341 1cfbef14]`; "Looks good, let's implement this."
  `[G L331 35e374ae]`.
- The ledger is the Director's. Across the 113 ledgers the dispositions are 980 adopted, 26 rejected, 17 deferred; 14
  lines mark one as a person's decision, as in "D1 ADOPTED (person decision)"
  (`orrery-0668c87/inbox-tidies-itself/design-ledger.md:3`). He sees it, if at all, as a table in chat
  `[G L2349 ff8fd8a3]`.
- Closure is the Director's call too. It runs it ("starting the steelman's one closure pass on the revised pair"
  `[T L720 8d9cc247]`) or skips it ("I'm skipping the closure call rather than spending one on a ledger with nothing
  open." `[G L2349]`). When closure is not ready, the Director revises and tells him the budget is spent: "These were
  the last revisions; the closure pass doesn't get a second round." `[T L820 57a363e2]`;
  `orrery-0668c87/orrery-legible-epics/decisions.md:16-17`. Twelve logs record an accepted risk.
- Verdicts in the logs, by number of files that name each: needs decision 258, change-induced concern 135, ready 86,
  revise 57, still open 52, blocked 1.

## 7. Reading a contract

- What he reads before deciding is the Director's digest in chat: each contract's name and level of care, one line per
  requirement, what cannot be undone, and what is left for him. `[T L744 c313c20f]`, `[T L820 57a363e2]`,
  `[D2 L4586 4047bd8c]`, `[D2 L5497 1ffc4ad2]`.
- Sometimes the whole document is printed in chat for acceptance: `[E L1252 aece7fb1]`, `[N L853 1dfd1c8c]`,
  `[G L2349 ff8fd8a3]`. The Director's own description, which he did not correct: "you read these in Claude Code"
  `[G L2365 d465d03b]`.
- He opens the contract's page in Orrery as well: "The contract page has the same problem. It has no padding and is
  quite ugly." `[S L265 queued]`.
- The document he approved is the one in use: one document, headings that are questions, plain language, tables. "This
  seems immediately more understandable, interesting, and readable" `[G L2270 2b7f37fd]`.
- On length: "two pages is probably excessive. The longer this is the more likely I am to just scan it."
  `[G L2332 c37de990]`; "38 lines is fine." `[G L2352 12b90882]`; and two months later: "I am on the fence about the
  40-line limit. Sometimes I love it and sometimes I hate it." `[C L580 queued]`.
- What he turned down as ways to make it readable `[G L2164 85803667]`, `[G L2169 acd85e32]`:
  - a decision sheet above the contract: "this proposed decision sheet does not help that";
  - a line budget set by tier, and the tier names: "I do not like line budget set by tier";
  - marks on each line for where it came from (`[proposed: cost]`, `[irreversible]`): "Confusing, why not just say it
    in English or something? Or use a table that shows risks?";
  - a "Read first" head listing the mines by id: "The 'read first' you proposr is illegible and still useless."
- He expects the contract to come through the Director's chat: "the contract has be talked through. Maybe we somehow
  surface the contract UI stuff through the director chat? I'm more and more envisioning the director receiving widgets
  it can show somehow." `[E L1256 d797c0f1]`. Round 5 drew that as cards in the conversation
  (`web/visual/wireframe/round5/flows.md:41-43`); round 6 moved the contract to the rail after his note that in-chat
  cards get lost (`web/visual/wireframe/round6/DECISIONS.md:251`).
- A change after acceptance belongs in the contract: "Why not have amendments in the actual contract so that everything
  sees it properly? … we need a single unified view here." `[A L1859 f839ca7b]`.

## 8. Acceptance

- In chat, in a few words: "Yes, accepted." `[N L878 39c8c2d0]`; "Accepted." `[N L2390 9e0e8517]`; "Yes accepted."
  `[E L11856 a158e0a2]`; "I accept everything here." `[E L1444 b5b68b3a]`; "Yes, I accept everything."
  `[D1 L3227 77ec62f7]`; "Ah, I checked this before bed. Contracts accepted." `[H L9893 1f3acf0b]`.
- One message often settles the steelman's decisions and accepts at once: "Agreed on all. Begin implementation."
  `[D2 L5289 a052793f]`. What is then written can differ from what he saw; the Director reports the differences after
  `[D2 L5497 1ffc4ad2]`.
- In Orrery's app, since a contract became a record. The Director offers both ways: "accept both in Orrery or tell me
  to accept them here." `[T L820 57a363e2]`. He used the app: "You accepted `inbox-tidies-itself` at version 1"
  `[T L828 c6785465]`; "accepted by the owner at version 1 in Orrery's app"
  (`orrery-0668c87/orrery-legible-epics/decisions.md:19`, `orrery-0668c87/orrery-readable-pages/decisions.md:15`).
  Those two were proposed at 08:50:40 and accepted at 08:51:52 (`…/orrery-legible-epics/decisions.md:18-19`): 72
  seconds for two contracts. The page was where he pressed Accept. The reading had happened in chat.
- Acceptance can be held for him: "Morning list: Accept deck-memory and deck-pipeline. Decide deck-memory's one added
  row" `[H L9889 0ea91852]`.
- A row he did not ask for is settled in the same replies: "Sure yes, add it." `[H L9846 6e03dbc7]`; "owner settled:
  keep every row of Things you did not ask for" (`…/orrery-legible-epics/decisions.md:14`).

## 9. Delegation: what "goal file" has meant

- He hands the contract stage to the Director with a principle to decide by:
  - "Accept the steelmen decisions in the manner you think I'd want to do so (increasing stability and making UX more
    obvious). Accept all contracts and begin work on the epics." `[D1 L2387 e7779681]`
  - "When the steelman returns, accept the findings reasonably and then begin running it along with your other epics."
    `[N L1300 09f4ed53]`
  - "When the new contract is finished accept it, answering steelman problems yourself with the answers that make this
    have higher FPS and making it stable, and then start dispatching agents to accomplish it." `[H L25432 queued]`
  - standing orders repeated in a Director's check-ins: "accept contracts sensibly on his behalf" `[E L12108 239fb7e1]`.
- The goal file is the Director's own brief to a sub-agent, not something he runs. `ROUND6-BRIEF.md:3-6`: "running
  Gambit's brainstorm stage in goal-file mode. The owner has delegated every contract-stage decision to you … Never ask
  the owner anything; decide, and log each decision with its reason." The record then reads "ACCEPTED on the goal file
  drafts/longshot-goal.md by the Director's delegate (orchestrator longshot-contract), standing in for the owner"
  (`Hookshot-0440738/longshot-port/decisions.md:1`). 105 of the 260 decision logs were accepted this way. His reaction
  to the entry point in round 8: "What is 'Run a goal file' and why is it related to this?" `[C L2230]`.
- He reads the result as the Director's report in chat: "All 29 contracts are written and accepted on your behalf, with
  every steelman finding decided toward stability and obvious UX." followed by Running, Queued, Needs you and Problems
  found `[D1 L3222 73551a9c]`. His reply: "Yes, I accept everything." `[D1 L3227 77ec62f7]`.
- After that he inspects by asking, not by reading each contract: "Do all the epics correctly and completely encode the
  behavior of the UI prototypes? Is that a requirement of them…" `[D1 L5697 1dbe1b26]`. That question is what found 25
  requirements the delegates had given screenshot evidence, against his rule `[D1 L5720 4315be92]`.
- He minds a decision recorded as his that he did not make: "I never answered a question." `[D2 L3982 0eef785b]`. The
  record had the Director's answer labelled "owner" `[D2 L4485 d3a6d2e0]`. He then set the order of who answers:
  "implementer => orchestrator => director => Josh. Someone along the chain should know what to do, and if not I see
  it." `[D2 L4569 3bf82a37]`. The contract that came of it names three makers: "you, the Director, or orreryd"
  `[D2 L4586 4047bd8c]`.

## 10. After acceptance

- The Director creates the epics and reports which run and which wait `[D2 L5497 1ffc4ad2]`, `[T L867 e6e6074d]`.
- He follows them by asking the Director: "Are we pushing forward all epics that we can be pushing forward currently?"
  `[D2 L2808 48f25fb7]`; "What design epics are going here and why? Also why are some of them red or yellow in random
  places" `[D2 L11007 df35ee63]`.
- And by glancing: "he glances at the inbox (desk and phone) to see which epics need him and what each is doing, opens
  an epic to understand where it stands and why, and answers a question from its notification without opening the app",
  which he confirmed with "Yep" (`orrery-0668c87/orrery-legible-epics/decisions.md:3`).
- He has already chosen how an epic shows its work in terms of the contract: a mark with "one segment per Requirement
  in contract order, tones proven/in-flight/held/failed/not-reached"
  (`…/orrery-legible-epics/decisions.md:8-9`, `…/orrery-legible-epics/epic.md:32-34`), replacing the gauge everywhere
  (`…/orrery-legible-epics/design-ledger.md:6`). After round 8 he asked for more of the same: "There needs to be an
  obvious link between a design and its child epics. It should also have a view of work that is being done from the
  contract perspective. Epics should become children to designs probably in the inbox." `[C L2230]`.
- He does not expect epics to stop for him: "Why are these epics stopped and appear to be asking for a decision from me?
  I thought we prevented epics from stopping to ask my opinion unless none of the orchestrator or director could solve
  the problem." `[D2 L11246 25af5d75]`.

## 11. What he has complained about

| complaint | where |
|---|---|
| A contract he approved held a costly thing he missed: "Was that in the contract I approved and I just didn't see it?" | `[G L6 555a6f8c]` |
| "the problem is the huge size of the requirement document. I didn't read it closely enough" | `[G L200 14a761b5]` |
| "the final epic itself is unreadably dense, incredibly long, and can be filled with mines that I miss even on reading it" | `[G L2164 85803667]` |
| An overbuilt standard of care accepted in one word | `[G L1793 27a8b617]` |
| A "read first" head and per-line marks were "illegible and still useless" and "Confusing" | `[G L2169 acd85e32]` |
| The question tool blocks the Director | `[H L9846 6e03dbc7]`, `[E L6593 26713ff6]` |
| An answer recorded as his that he never gave | `[D2 L3982 0eef785b]` |
| Epics stopping to ask him | `[D2 L11246 25af5d75]` |
| He could not see the steelman running | `[T L748 3e7ceab5]` |
| Too many epics in sequence | `[D1 L5631 fcfec267]` |
| An epic's page: "insanely huge summaries that are filled with data that is uninteresting"; events he cannot open; agent names instead of what a step is for | `[S L4 0a5a186e]`, `[S L616 c5704202]` |
| The contract page "has no padding and is quite ugly"; notifications for answering questions "seem totally unusable" | `[S L265 queued]` |
| A pane on the right does not read as belonging to the conversation or the bar: "it is unclear that the right-hand stuff is a child or related to the left"; "it's impossible to determine that a pane on the right is linked to the action bar, the double line is confusing and not sufficient" | `[D1 L1321 99092806]`, `[C L2230 63c9ab18]` |
| A card in the transcript where an epic was created scrolls away | `web/visual/wireframe/round6/DECISIONS.md:251`, `:284` |
| Screenshots nobody asked for | `[D1 L2079 e1cd2b4a]` |
| Round 8 itself: "this just seems to have little to do with how my actual process of reading designs and interacting with agents works … I am fine suggesting improvements to it but they cannot be snuck in via designs." | `[C L2230 63c9ab18]` |

## 12. Where he is when he does this

- At the desk: Claude Code panes and Orrery's web client in Firefox `[D2 L8975 04222836]`.
- On the phone: Orrery's Android app on a Pixel `[D2 L7103 676a65f0]`; he glances at the inbox there and answers from a
  notification (`…/orrery-legible-epics/decisions.md:3`).
- Away: he delegates before leaving and reads the morning list after: "I am going to bed. Until I wake up … Push all
  epics towards completion and hold items for me to answer tomorrow morning." `[H L9846 6e03dbc7]`.

## What this means for the drawings

1. A design appears because a conversation starts working on one. Nothing starts it but words.
2. The conversation is where he reads and decides. The Director's numbered questions, its digest of each contract and
   its report of what it did are the reading matter. His one-line reply settles several things at once, and the record
   has to take them from his words.
3. The design, which is the subject in the conversation's head, is the record of that: what was asked and answered, what the steelman found and how
   each finding was handled, the contracts and their order. It is read at a glance far more than it is operated.
4. Research and both steelman passes run without him and must be visible while they run.
5. Controls on the page that he has agreed to (options on a decision, Keep and Strike, a disposition on a finding,
   Accept) come second to saying it in chat, and every one of them must also be possible in chat.
6. Who decided is always said, in the three names already in use: you, the Director, orreryd. Work he delegated shows
   his own words of delegation and marks each decision as the Director's.
7. After acceptance the link runs both ways between a design and its epics, and the work is shown by requirement.
