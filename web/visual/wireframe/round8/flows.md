# orrery flows, round 8: the contract stage, revised (Nov 22 2026)

How a piece of work goes from an idea in a conversation to accepted contracts that run as epics. Round 6's flows stand
for everything else; this file replaces its section 7, "A contract". The flows follow `PROCESS.md`, which is how the
owner works a design today. What is not his process and not something he agreed to is in `PROPOSALS.md` and in section
11 here, and nowhere else.

Three records, one conversation.

| record | what it answers | scenarios |
|---|---|---|
| Design | What was asked for, what was found and settled, and which contracts came of it? | `design-*`, `research-*`, `steelman-*`, `finding-*`, `closure-*` |
| Contract | What am I agreeing to, and once accepted, how does the work on each requirement stand? | `contract-*` |
| Epic | What is being built from a contract I accepted? | round 6's `epic-*`; here `design-epics-*`, `epic-from-design` |

The conversation is where he reads and decides. Its Director asks with a recommendation; each question is a thread of
its own, with its own box, in the conversation and in the design; he answers in it, or presses Accept. The design is
the record of that, on the conversation's action bar. Every decision can be made by talking.

| | desk, 1250 and wider | desk under 1250 | phone, and the web under 760 |
|---|---|---|---|
| the action bar | the right rail: named groups of tiles | the same | a row of tabs under the title: the conversation first, then each thing it holds |
| a pane | beside the conversation, joined to its lit tile | lies over the conversation, still joined to its tile; Close or `]` returns | the page under the lit tab; the chat tab returns |
| a contract | in its design's pane, one level down | the same | the same tab, one level down |
| the start order | a small map, and a row per contract | the same | the rows only, in start order |

## 1. A design appears

- A conversation is already about a problem. He says to design it ("Agreed, let's brainstorm this."), or the
  conversation proposes to and he agrees. The Director starts the design with a tool; one line in the transcript
  records it; the design is a tile on this conversation's action bar. `design-said`
- He restates nothing. The Director writes what was asked for from the conversation and the design says where it came
  from. `design-first-moment`
- Nothing else starts a design: no form, no entry in New, no kind of session.

## 2. Research and questions

- The Director starts research by itself and says so. Each step is a row in the design: its question, then its answer
  in a line, or what it is doing while it runs. The design's tile and its row in the inbox show a step running.
  `design-research`
- He reads research as the Director's bullets in the conversation. A row opens to the report itself: each claim with
  its file and line, what was not found and what was checked, what was not inspected, the rows that came from it.
  `research-report`, `research-not-found`, `research-blocked`
- A step that failed says so, and the Director starts it again. `research-failed`
- The Director asks two to four questions at a time. Its message is followed by a block of them, each a thread with
  its options, its own answer box and Accept. The design lists the same threads. `design-questions`
- Accept takes the recommendation and settles the question at once, in both places. `question-accept`
- He types an answer in a question's box, in the conversation or in the design. `question-typing`
- A question back settles nothing: the Director answers in the same thread, and the box stays.
  `design-questions-answered`
- An answer that is none of the options is read by the Director, which says in the thread what it took it as.
  `question-not-option`

## 3. The approach and the first draft

- The Director compares approaches in the conversation and recommends one. The design keeps the comparison as cards.
  He answers as he answers any question. `design-approaches`, `design-approach-chosen`
- A draft is a contract of the design from its first row, read as it is written. `design-drafting`,
  `contract-drafting`

## 4. How the work divides

- The Director divides the work and sets the order the contracts can start in. It says so in the conversation, as a
  table. The design shows the result: a row per contract and, at the desk, a map with a line from each contract to
  what starts after it. `design-split`, `design-of-one`
- To change the division or the order he says so. Nothing on a page does it.

## 5. The steelman

- When the drafts are whole the Director starts discovery. The budget's first cell says running, with what is being
  read and for how long. `steelman-running`
- It returns. The Director adopts every finding that only needs the text changed, defers what would add something
  nobody asked for, and brings him the choices in the conversation, numbered, its recommendation first. The ledger
  shows every finding with who decided it. `steelman-returned`, `steelman-revise`, `steelman-ready`
- Each choice is a question thread. He answers each in its own box or with Accept, and the finding that waited on it
  takes its disposition from the answer. `steelman-decided`
- The second way: a finding decided where it is read, with a reason or a boundary. `finding-on-page`
- The Director revises and starts closure. The ledger freezes. `closure-running`
- Closure is ready, and the Director proposes the contracts. `closure-ready`
- Closure is not ready: the Director revises, or accepts what is left as a risk, and tells him; there is no further
  pass. `closure-still-open`, `closure-concern`, `closure-accepted-risk`
- The Director skips closure when nothing was left open, and the budget says so. `closure-skipped`
- A pass that failed or came back blocked read nothing and is still left; the Director runs it again.
  `steelman-failed`, `steelman-blocked`, `closure-blocked`

## 6. Reading a proposed contract

- The Director's digest in the conversation is what he reads first: each contract in a few lines, what cannot be
  undone, what is still his. The design lists the same contracts as records. `design-overview`
- A contract is one page of ten sections, drawn from its rows. What is his to settle is in attention where it stands.
  `contract-proposed`, `contract-failures`, `contract-assumptions`
- Its versions, and which pass read each. `contract-versions`, `contract-revising`
- A decision the contract carries is the question's own thread, on the contract. Settled, the row it concerns changes
  as the next version. `contract-decisions`, `contract-decision-answered`
- A row nobody asked for is kept or struck, in the conversation or on the row. `contract-additions`,
  `contract-addition-kept`, `contract-addition-struck`, `contract-addition-whole`
- A row's Talk puts the row on the next message. `contract-talk`
- At severe care, the steps that cannot be undone must have been on screen before Accept. `contract-irreversible`
- A long contract says so and refuses nothing. `contract-long`
- A proposal the checks refuse is not proposed; the Director fixes it. `contract-refused`

## 7. Accepting

- With nothing left, Accept is one press. `contract-ready`, `contract-accepted`
- Or he says so in the conversation, and the Director accepts for him with his words. The record says accepted by
  you, in the conversation. `contract-accept-chat`
- A refused press and a newer version accept nothing and say so. `contract-accept-refused`, `contract-newer`
- Set aside takes his words; Reopen proposes the same version again. `contract-set-aside-form`,
  `contract-set-aside`, `contract-reopened`

## 8. After acceptance

- An accepted contract is an epic at once. It hangs under its contract in the design, and waits until what it starts
  after has released. `design-epics-waiting`, `design-epics-running`, `design-epics-released`
- An accepted contract opens on the work: its epic, then each requirement with its state, its tasks and its proof.
  `contract-work`
- The epic's pane says which design and contract it came from. `epic-from-design`
- When an epic ends short and another cannot start, the Director asks him in the conversation only if nobody along the
  chain can settle it. `design-epic-gaps`, `successor-set-aside`
- The same tree everywhere: conversation, design, epic. `rail-design`, `rail-design-epics`, `project-design`,
  `project-design-epics`, `inbox-design`, `inbox-design-epics`

## 9. Delegated work

- He hands the decisions to the Director in a message, with the principle to decide by. The design carries his words
  from then on. `delegated-told`
- He reads the result as the Director's report in the conversation. The design lists every decision made for him by
  kind, each with the Director's reason. `delegated-read-after`, `delegated-contract`, `delegated-ledger`

## 10. What a conversation holds

The action bar is the baseline. Three alternatives are drawn beside it for the owner to compare; `QUESTIONS.md` 1
recommends one. Each is drawn for a conversation with one running sub-agent, one with a design and three epics, and a
busy one.

- Baseline. `hold-bar-agent`, `hold-bar-design`, `hold-bar-busy`
- A, a column in words. `hold-list-agent`, `hold-list-design`, `hold-list-busy`, `hold-list-open`
- B, a shelf under the title. `hold-shelf-agent`, `hold-shelf-design`, `hold-shelf-busy`, `hold-shelf-open`
- C, one line and one work pane. `hold-pane-agent`, `hold-pane-design`, `hold-pane-busy`, `hold-pane-list`,
  `hold-pane-open`

The baseline's own states:


- At rest the bar names its groups: the design, its epics hanging from it, the sub-agents, what was left running.
  `bar-all`
- A tile opens its pane, and the lit tile is the pane's tab: one ground, one outline, the pane's head beginning with
  the tile's face and group. `bar-design`, `bar-contract`, `bar-epic`, `bar-epic-one`, `bar-agents`, `bar-running`
- A group of more than three is one tile of dots with a picker. `bar-many`

## Notices, and where each lands

- The Director asks: the conversation, at the message that asks. The steelman's choices: the same.
- Contracts proposed: the design. A release: the design, quietly.
- `notice-design`, `notice-centre-design`, `android-design-notifications`, `phone-head-design`,
  `inbox-design-waiting`

## Edges

- The conversation ended with its design open: continue it in a new one. `design-convo-ended`
- It was archived while the design waits: it stays waiting, with its design, and returns at its next change.
  `design-convo-archived`
- Another conversation may read a design and not change it. `design-two-convos`
- A design that is loading, or cannot be read. `design-loading`, `design-unavailable`

## 11. Proposals, drawn apart

Not his process, and not defaults. Each is marked in the frame and on the board.

- Accept asks first. `proposal-accept-confirm`
- A contract's digest, built from its rows, on the design's overview. `proposal-digest`
