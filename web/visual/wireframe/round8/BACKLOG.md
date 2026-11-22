# Round 8: what the drawings need that the server does not have

Every place a drawing shows data or offers a control that Orrery cannot serve today, each tied to the scenarios that
need it. It is a list of needs, not a plan: the order and the split into contracts are for the design that builds it.

## What exists today

Checked on `main` at 7f2ae3c3f.

- `orrery.v1.Contracts`: `List`, `Get`, `Accept`, `SetAside`, `Reopen` (`proto/orrery/v1/contracts.proto`). A contract
  has an id, repository, title, care, state (proposed, accepted, set aside), version, open decision count and the
  conversation that wrote it. A version holds the whole contract body, its decisions, words, writer, time, and the rows
  and sections it changed. A state change holds who, the session, words and time.
- A decision is `id, question, options (names only), recommendation, reason, row, answer`. Nothing answers one: the
  answer arrives only inside the next revision.
- Tools: `contract_propose` and `contract_revise` take a whole contract from a file; `contract_accept`,
  `contract_set_aside`, `contract_reopen`, `contract_get`, `contract_list` (`internal/stepmcp/contracttools.go`). The
  server's checks refuse a propose or a revise to the caller, and keep nothing of the refusal.
- Keep and Strike on the web and on Android put "Keep: …" or "Strike: …" on the composer (`web/src/contract.tsx`).
  Whether the section that cannot be undone was read is kept by the client.
- `epic_create` takes an accepted contract. Epics have `Move` and `Continue` and one steering conversation. Nothing
  orders one epic after another.
- Research and the steelman run as read-only steps under Gambit's contracts and return Gambit's JSON; nothing ties a
  step to a design, and the ledger is a file under `~/.gambit`.

## Server

### B1. The design record

A design: id, repository, name, what was asked for (the words, and whether they came from you or a goal file), its
stage, its state (open, set aside, with words), the conversation that works it, created and changed. `Designs.List`,
`Get` and a watch. Set aside and reopen for a whole design.

Scenarios: `design-first-moment`, `design-overview`, `design-of-one`, `design-set-aside`, `design-loading`,
`design-unavailable`.

### B2. Starting one

A start call that takes a directory, the words and "as a design"; the same from a running session (a tool, and a
public call for the More menu); and from a goal file by path, checked before anything starts. The rules of the stage
reach the session from Orrery when a design is attached to it: the ten sections, the ratings, the fixed quality bar,
when to ask and when to run the steelman. That text lives in Gambit's `skills/brainstorming` today.

Scenarios: `start-project`, `start-new`, `start-form`, `start-starting`, `start-refused`, `start-in-convo`,
`start-convert`, `start-said`, `start-goal`, `start-goal-missing`.

### B3. Research on a design

A research step belongs to a design: its question, its state (running, returned, blocked, failed), and its return as
fields: the answer or NOT FOUND, each claim with its file and line or with what was looked for and the command that
looked, what was not inspected, a reproduction command and whether it was run, why it is blocked or failed. The rows
of the design that cite a report link to it. Run again for a failed one. The return's schema is Gambit's
`contracts/schemas/scout.json` today.

Scenarios: `design-research`, `research-report`, `research-not-found`, `research-blocked`, `research-failed`.

### B4. Questions, and answering one

A question on the design: id, text, options each with what it does, the recommendation and its reason, the rows it
concerns and the contract they are in. A tool to ask. **A call to answer**: an option or free text, from any client and
from a notification's action, recorded with who answered (you or the conversation), when, and the reason or words. The
conversation is told as an event. A question an answer leaves stale is refused with why. Today's `ContractDecision`
has option names only, no "by", and no call.

Scenarios: `design-questions`, `design-question-picked`, `design-question-other`, `design-questions-answered`,
`contract-decisions`, `contract-decision-answered`, `split-proposed`, `steelman-needs-decision`, `goal-running`.

### B5. Approaches

The approaches compared: each with its shape, cost, why it wins or where it loses, when to think again, the research it
rests on; which is recommended; a call to choose, with who chose. It may be a question whose options carry those
fields.

Scenarios: `design-approaches`, `design-approach-picked`, `design-approach-chosen`.

### B6. Rows, drafts and working copies

The largest item. A contract's rows are data the conversation writes one at a time, with ids that are unique across the
design and never reused. A contract is **drafting** until first proposed and has no version. After that a change is a
**working copy** over the last version, and becomes the next version when proposed. The server's checks run on a
propose, and **what they refuse is kept** against the row or section it names, so a client can draw it there. The
record says which section was written last.

Today a propose or a revise replaces the whole body from a file, every write is a version, and a refusal is returned
to the caller and forgotten.

Scenarios: `contract-drafting`, `contract-failures`, `contract-assumptions`, `contract-revising`, `contract-refused`,
`contract-versions`.

### B7. Where a row came from

On a row: the question or finding that shaped it; the research report it rests on when that report said NOT FOUND;
whether its rating was inferred; who decided it; where it moved from; which other contracts hold it. On a version: who
wrote it, including you, and which steelman pass read it. Rows a version changed exist today (`changed_rows`).

Scenarios: `contract-proposed`, `contract-versions`, `row-moved`, `goal-contract`, and every Read these first.

### B8. Keep and Strike

An added row has an id and names the rows that exist only because of it. Calls to keep and to strike, by you or by the
conversation with its reason. Strike removes the row and its dependants and makes a version.

Scenarios: `contract-additions`, `contract-addition-kept`, `contract-addition-struck`, `contract-addition-whole`.

### B9. Setting a rating

A call for you to set a failure's rating; the level of care follows. `contract-failures`.

### B10. The steelman's passes

Discovery and closure as records on the design: state, step, verdict, each returned field (strongest case, strongest
alternative, decisions, coverage, what was not inspected, the delta closure was given, its required action), and the
exact versions the pass read. The budget enforced: one discovery, at most one closure, with a failed or blocked pass
not counted (QUESTIONS 2). Calls to start each, for you and for the conversation; closure refused while a contract is
a draft; "go on without closure". The return's schema is Gambit's `contracts/schemas/steelman.json` today.

Scenarios: `steelman-not-run`, `steelman-run-confirm`, `steelman-cannot-run`, `steelman-discovery-running`,
`steelman-needs-decision`, `steelman-ready`, `steelman-revise`, `steelman-blocked`, `steelman-failed`,
`closure-confirm`, `closure-running`, `closure-ready`, `closure-blocked`, `closure-skipped`.

### B11. The ledger

Findings as records: id, impact, evidence, the smallest change, the contracts and rows affected. A disposition call:
adopt, reject with a reason, defer with a boundary, open; by you or by the conversation with its reason. The ledger
frozen when closure starts, or at the first acceptance. Closure's word on each finding. Concerns closure raises, as
records with C ids. A call for what closure left: have it revised, or accept it as a risk with words. Which versions
made an adopted finding's change.

Scenarios: `finding-dispose`, `finding-defer`, `finding-open`, `ledger-disposed`, `closure-still-open`,
`closure-concern`, `closure-risk-form`, `closure-residual`, `goal-ledger`.

### B12. What is left, and Accept's refusals

The server says what stands between a contract and acceptance, as a list a client draws: discovery has not returned; a
finding that affects it is open; something closure left is unsettled; a question that concerns it is unanswered; an
added row is undecided; the checks refuse it; it is being revised; a step with no undo has not been shown to you.
`Accept` refuses on any of them with the same words, and on a version older than the newest. The "shown to you" mark is
kept by the client today; kept on the server it holds across the desk and the phone.

Scenarios: `contract-before-steelman`, `contract-proposed`, `contract-irreversible`, `contract-ready`,
`contract-accept-confirm`, `contract-accept-refused`, `contract-newer`, `phone-accept`, `phone-accepted`.

### B13. Start-after, and epics that wait

Edges on the design: from, to, the reason, who drew it. Calls to add and remove one; a loop refused. Accept creates the
epic, steered from the design's conversation. **Orrery holds an epic until every epic it starts after has released.**
An epic whose predecessor was set aside, ended with gaps or was stopped is "cannot start", and asks the owner; a call
to start it without that predecessor. `Epics.List` carries the design, what an epic waits for, and that state.

Scenarios: `design-overview`, `edge-add`, `edge-added`, `contract-accepted`, `design-epics-waiting`,
`design-epics-running`, `design-epics-released`, `design-epic-gaps`, `successor-warned`, `successor-set-aside`.

### B14. Splitting and moving

Calls to move a row to another contract, to hold a failure or an assumption in one more, and to split rows off into a
new contract. After a move, a check that says when a row's evidence is built by another contract, so the client can
offer the start-after.

Scenarios: `split-proposed`, `split-by-hand`, `row-move`, `row-hold`, `row-moved`.

### B15. Length

The server counts a contract's lines of rows and prose above the checks, and the rows of each section, so every client
shows the same number. The two thresholds are settings.

Scenarios: `contract-long`, `design-overview`, `split-proposed`, `split-by-hand`.

### B16. The design's log

Append-only: time, who (you, the conversation, Orrery), what, the ids it touched, the reason or words. Served with the
design. Decided without you is this log, filtered.

Scenarios: every design page; `goal-read-after`.

### B17. A goal-file run

Start from a file. The session knows nobody is asked, and the dock can say so. Every decision call requires a reason
when the conversation makes it, and records the conversation as who. A mark per decision for "you have looked at
this", kept per owner on the server, and a call to mark them all.

Scenarios: `goal-running`, `goal-read-after`, `goal-ledger`, `goal-contract`.

### B18. One conversation per design

The design names the conversation that works it; a write from any other is refused, naming who works it. A tool to
take a design over and a public call to move it, inside a project; its epics follow. "Continue in a new conversation"
starts a session with the design and its log. Archiving a session that works an open design returns that fact, so the
client can ask first.

Scenarios: `design-two-convos`, `design-handover`, `design-taken-over`, `design-convo-ended`, `design-convo-archive`.

### B19. In the transcript, and to the conversation

A conversation item kind for a design's lines: started, asks, steelman returned, proposed, accepted, set aside, moved,
refused, decided. An event to the conversation for each thing you do to the record yourself.

Scenarios: `start-said`, `edge-added`, `row-moved`, `contract-decision-answered`, `contract-addition-struck`, and every
conversation beside a design.

### B20. Notices and pushes

Kinds: a question (with its options by name, answerable from the push), the steelman returned, a contract waits, a
contract is ready, an epic cannot start; and, quiet, the next epics started, a goal-file run finished, the steelman
came back blocked or failed.

Scenarios: `notice-design`, `notice-centre-design`, `android-design-notifications`.

### B21. What the lists carry

`Designs.List` carries, per design, what a row draws without a `Get`: its stage and state, how many things wait on you
and of what kind, and each contract's name, state, version and what it needs. The rail, the band, the inbox and the
project's page are filters of it.

Scenarios: `rail-design`, `rail-design-epics`, `inbox-design`, `inbox-design-epics`, `inbox-design-waiting`,
`project-design`, `project-design-epics`, `phone-head-design`.

### B22. Contracts that exist already

A contract proposed before designs existed has none. See QUESTIONS 8.

### B23. Nothing from Gambit

The stage's rules (B2), the research and steelman roles with their return schemas (B3, B10), and the ledger (B11) move
into Orrery. No drawing reads `~/.gambit`, a Gambit skill or a Gambit file.

## Clients

### T1. Two faces in the tokens

`tokens.json` gains a reading face and a face per type level: Inter at 13/18, 15/21, 18/24 and 28/34; mono kept for
the label and for a machine small and body; a read measure of 70ch; the bold weight (QUESTIONS 7). `gen-tokens.mjs`
writes them for the web and Android, and Android needs an Inter subset in `res/font`. `css/type.css` here is the
stand-in.

### T2. Icons

`design`, `steel`, `lock`, `arrow`, `eye`, `file`, `after`, `box`, `boxOn`, `ruler`: the paths are at the end of
`js/icons.js`.

### T3. What today's clients change

- The rail's `contract` group becomes `design` (`web/src/work.ts`, `WorkModel.kt`, `TileStrip.kt`).
- The contract page is drawn from rows with flags and Read these first, and Keep, Strike and a decision become calls
  (`web/src/contract.tsx`, `contractrecord.tsx`, `ContractScreen.kt`, `ContractRecord.kt`).
- Accept gains its confirm.
- The design's page, the start forms and the design's lines in a transcript are new.
