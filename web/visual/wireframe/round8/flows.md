# orrery flows, round 8: the contract stage (Nov 22 2026)

How a piece of work goes from an idea in a conversation to accepted contracts that run as epics. Round 6's flows stand
for everything else; this file replaces its section 7, "A contract".

Three records, one conversation.

| record | what it answers | scenarios |
|---|---|---|
| Design | What did I ask for, what has been found and decided, and which contracts came of it? | `design-*`, `research-*`, `steelman-*`, `finding-*`, `ledger-*`, `closure-*`, `split-*`, `edge-*` |
| Contract | What am I about to agree to, and what in it should I look at twice? | `contract-*`, `row-*` |
| Epic | What is being built from a contract I accepted? | round 6's `epic-*`, and here `design-epics-*` |

A design is worked from exactly one conversation, an ordinary session. The conversation is in the middle and never
moves. The design is a tile on its right rail; the tile opens the design's page in the panel beside it; a contract of
the design opens in the same panel, with the design in a band at its top.

| | desk, 1250 and wider | desk under 1250 | phone, and the web under 760 |
|---|---|---|---|
| the design | a panel beside the conversation | the panel lies over the conversation; Close or `]` returns | the next page; its conversation is the bar at its foot |
| a contract | the same panel, one level down, with the design's band | the same | the next page; Talk about it raises the conversation as a sheet over the lower half |
| the start order | a small map, and a row per contract | the same | the rows only, in start order |
| a menu, a confirm, a form | under its control, or a panel | the same | a sheet |

## 1. Starting

Four ways in, one result: a design with your words in it, and a conversation that works it.

- **From a project's page.** New design here opens the start form with the directory filled in: what you want, and one
  switch, Work it as a design. Start is closed until there are words. `start-project`, `start-form`, `start-starting`,
  `start-refused`
- **From New.** One field, as before. A directory's results say what each would start: a design, an ordinary session,
  or a run from a goal file found there. A design is also found by name. `start-new`
- **From inside a conversation.** Make this a design is in the conversation's More, and saying it does the same. The
  form has a name and what you asked for, both filled from the conversation and yours to change. The conversation stays
  an ordinary session and gains the design's tile. `start-in-convo`, `start-convert`, `start-said`
- **From a goal file.** The form shows the file's first lines and says what a run means: nobody is asked.
  `start-goal`, `start-goal-missing`
- **The first moment.** What you asked for, a track with everything ahead, one sentence. Nothing else is drawn until it
  exists. `design-first-moment`

## 2. Exploring: research and questions

- The conversation starts research steps. Each is a row on the design from the moment it starts: its question, then its
  answer in a line. `design-research`
- A report opens under its row: the answer; one line per claim with its file and line; what was looked for and not
  found, with the command that looked; what was not inspected; and the rows of the design that came from it.
  `research-report`
- NOT FOUND is an answer. The assumption that rests on it says so wherever it is drawn. `research-not-found`
- Research only reads. A question that needs something run is blocked, with the command, not run. `research-blocked`
- A step that failed is not a report. It says so in red and can be run again. `research-failed`
- The conversation asks you two to four things at a time. A question is the Ask under Now: options with what each
  does, the recommended one marked with its reason, Something else for your own words. Pick, then confirm. You can also
  answer in the conversation, which records it as yours. `design-questions`, `design-question-picked`,
  `design-question-other`
- A settled question is one line that stays: who answered, the answer, your words. `design-questions-answered`

## 3. Choosing an approach

- Two or three approaches are drawn side by side with the same facts for each: its shape, its cost, where it wins or
  loses, when to think again, and the research it rests on. One is recommended. `design-approaches`
- Pick, then confirm. `design-approach-picked`
- The chosen one keeps its card; the others become "why not the other ways" in each contract.
  `design-approach-chosen`

## 4. Drafting

- From the first row, the design has a contract, named for the design. `design-drafting`
- The record is the document, so the draft is read while it is written. A section that is not written is not drawn; the
  one being written says so; a row being added is dashed until it is whole. A draft has no version and cannot be
  accepted. `contract-drafting`
- What could go wrong: each failure rated limited, serious or severe; the worst row sets the level of care. A rating
  the conversation inferred is marked, and you can set it from the row. `contract-failures`
- What it assumes: each assumption with where it was seen, and an if-wrong clause that opens with a verdict: what you
  asked for survives, or cannot. `contract-assumptions`

## 5. Splitting, and the order contracts start in

- The conversation proposes a split as a question, with the would-be contracts drawn under it: what each would hold,
  its care, its length, and what starts after what. The options are real alternatives. `split-proposed`
- The overview lists every contract in start order. At the desk the order is also a map. `design-overview`
- Change the order puts a cross on every start-after and an "after…" control on every row. A contract that would make a
  loop is closed in the menu and says why. `edge-add`, `edge-added`
- A row's More moves it to another contract. A requirement lives in one contract; a failure or an assumption may be
  held by a second, and the menu says what that does to the second's level of care. A row keeps its id. `row-move`,
  `row-hold`
- After a move, both contracts gain a version by you. If the move made one contract depend on the other, the row says
  what it now needs and offers that start-after. `row-moved`
- A contract's More splits it by hand: tick the rows that go. The form says the order, length and care that follow
  before you commit. `split-by-hand`
- A design with one contract is the same page, lighter. `design-of-one`

## 6. The steelman

One discovery pass on the agreed design. At most one closure pass on the revisions. The budget is two cells that say
in words whether each pass is left, running, used, or will not be used.

1. The contracts are proposed, v1 each. A proposed contract can be read and settled at once, but not accepted.
   `contract-before-steelman`, `steelman-not-run`
2. You or the conversation starts discovery. It asks first, and says which versions it will read.
   `steelman-run-confirm`, `steelman-cannot-run`, `steelman-discovery-running`
3. It returns one verdict.
   - **ready**: nothing to change. Closure will not be used. `steelman-ready`
   - **revise**: findings, each with its change. `steelman-revise`
   - **needs your decision**: findings, and decisions it asks of you, which arrive as questions.
     `steelman-needs-decision`
   - **blocked**: a part it needs is missing, named. Nothing was read; the pass is still left. `steelman-blocked`
   - The step itself can fail. Nothing was read; the pass is still left. `steelman-failed`
4. Under the verdict: the strongest case, the strongest alternative and when it wins, the decisions, the findings, what
   it read and did not.
5. Each finding gets one disposition from you. Adopt is one press. Reject needs a reason. Defer needs the boundary that
   reopens it. Open is the fourth, in attention, and blocks the contracts it affects. `finding-dispose`,
   `finding-defer`, `finding-open`
6. The conversation makes the adopted changes; each contract it touches gains a version, and each finding names the
   versions that settled it. `ledger-disposed`, `contract-versions`
7. Closure is offered beside the way on without it. `closure-confirm`, `closure-skipped`
8. From the moment closure starts the ledger is frozen. `closure-running`
9. Closure returns one verdict.
   - **ready**: every adopted finding says satisfied. `closure-ready`
   - **still open**: the finding and the exact change that would close it. `closure-still-open`
   - **a change raised a concern**: a new numbered concern, C1, drawn as a finding. `closure-concern`
   - **blocked**: nothing was checked; the pass is still left. `closure-blocked`
10. When closure was not ready no pass is left. What it left open ends one of two ways, chosen on the finding: have it
    revised, and the revision says no pass read it; or accept it as a risk, in your words. `closure-risk-form`,
    `closure-residual`

## 7. Settling a contract

- The page opens with the decision line, the contract's record, and Read these first: every row that deserves a second
  look, counted by kind, each the way to its row. `contract-proposed`
- Versions: when, who, what changed, and which pass read it. A changed row carries its version's mark and the question
  or finding it came from. `contract-versions`
- While the conversation revises, the changes are a working copy over the version you read, and Accept is closed.
  `contract-revising`
- Decisions are answered on the page. The answer is recorded at once as yours; the rows it changes arrive as the next
  version. `contract-decisions`, `contract-decision-answered`
- Things you did not ask for: Keep or Strike, a row at a time. Strike removes the row and what exists only because of
  it, at once. `contract-additions`, `contract-addition-kept`, `contract-addition-struck`, `contract-addition-whole`
- Talk, on any row, puts the row on the message. `contract-talk`
- A step with no undo is marked in red, counted in the section's head and in Read these first, and must have been on
  your screen before Accept opens. `contract-irreversible`
- Length is a meter. Long is a warning with a suggestion, never a refusal. `contract-long`
- A refusal from the server's checks is under the row or the section it names. `contract-refused`

## 8. Accept, set aside, reopen

- The bar at the foot says what is left. With nothing left it says so, and Accept is the page's one primary action.
  `contract-ready`
- Accept asks first: what acceptance does, when the epic starts, the step that cannot be undone, the line that will be
  recorded. `contract-accept-confirm`
- The server decides. A refusal, or a version that arrived while you read, accepts nothing.
  `contract-accept-refused`, `contract-newer`
- Accepted, the contract is frozen at its version and names its epic. `contract-accepted`
- Set aside takes your words. If another contract starts after this one, the form says so first.
  `contract-set-aside-form`, `successor-warned`, `contract-set-aside`
- Reopen proposes it again as it was. `contract-reopened`
- From the phone: the whole page, the same bar, the confirm as a sheet. A notification never accepts.
  `phone-accept`, `phone-accepted`

## 9. After acceptance

- An accepted contract becomes an epic at once, steered from the design's conversation. Orrery holds it until every
  epic it starts after has released. `design-epics-waiting`
- When one releases, what waited only for it starts by itself. `design-epics-running`, `design-epics-released`
- When what it waits for cannot release (it ended with gaps, or was set aside), the epic cannot start. That waits on
  you, and the row holds the ways on. `design-epic-gaps`, `successor-set-aside`
- Seen from the conversation's rail: the design's tile, then its epics among the conversation's epics. `rail-design`,
  `rail-design-epics`
- Seen from the project's page: one card for the design, a line per contract or epic. `project-design`,
  `project-design-epics`
- Seen from the inbox: the design under its conversation, its contracts or their epics under it. `inbox-design`,
  `inbox-design-epics`, `inbox-design-waiting`

## 10. A goal-file run

- The run is an ordinary conversation started by an event. It answers its own questions, and the transcript keeps a
  line for each. The dock says nobody is asked. `goal-running`
- Afterwards the design opens with what happened and Decided without you: every decision the conversation made, by
  kind, each with its choice and its reason, each marked until you have looked. `goal-read-after`
- The ledger's dispositions are the conversation's, with reasons. `goal-ledger`
- A contract it accepted says so on its decision line and its bar, and every row it decided is marked.
  `goal-contract`

## 11. What tells you

| what happened | at the desk | on the phone | it lands at |
|---|---|---|---|
| the conversation asks a question | a notice, a band line, the tile's `?` | a push with the options by name | the Ask |
| the steelman returned with findings | a notice, a band line | a push, Open | the ledger |
| a contract has things left for you | a notice, a band line | a push, Read | the contract |
| a contract is ready to accept | a notice, a band line | a push, Read | the contract |
| an epic cannot start | a notice, a band line, the row | a push, Open | the row |
| an epic released, the next started | a quiet notice | a silent push | the design |
| a goal-file run finished | a quiet notice | a silent push | Decided without you |

`notice-design`, `notice-centre-design`, `android-design-notifications`, `phone-head-design`

## 12. When something is in the way

- The conversation ended with its design open: where the dock was, Continue in a new conversation or Work it from
  another. Accept and Set aside still work. `design-convo-ended`
- Archiving a conversation that holds an open design asks first. `design-convo-archive`
- A second conversation can read a design and talk about it. A change it tries is refused with who works the design.
  Taking it over is deliberate and leaves a line in each conversation. `design-two-convos`, `design-handover`,
  `design-taken-over`
- A design can be set aside whole, with words, at any stage. `design-set-aside`
- A design that cannot be read says so and draws nothing from an old copy. `design-loading`, `design-unavailable`
