# Orrery design record (frozen)

Status: **frozen**. Task T1 of epic `orrery-0668c87/orrery-design-record` defines this record. Later epics build on the names and rules below. A change to any name or rule here is a change to the record and needs its own decision.

A design is the set of contracts that one conversation works, in the order they start. A contract can start after another contract of its design, and its epic then waits, held, until that contract ships. This file defines the design, its membership, its starts-after edges, the held epic, the state phrase that tells a design's progress, where each piece is reached, and which later epic uses each. It defines no screen: the stage's client contracts draw the tree.

This record builds on the contract record of [docs/contract.md](contract.md): its `contracts` table, its states `proposed`, `accepted` and `set_aside`, and the epic phases named in its Epics section. This record uses those names as they are.

## 1. Designs

A design has four parts:

| Part | Value |
|---|---|
| `id` | non-empty text. A contract or a design holds it, and no two hold the same id (section 2). |
| `title` | non-empty single-line text. |
| `conversation` | the sessions row of the conversation that called `design_create`. |
| `contracts` | the design's contracts, in position order (section 2). They may sit in more than one repository. Each contract keeps its own repository, and the design has none. |

`design_create` takes `id` and `title`. It stores the design with the caller's sessions row as its `conversation`, and it answers the design read back (section 6). Its refusals are checked in the order shown, and nothing is stored when one holds:

| Code | When | Message |
|---|---|---|
| `permission_denied` | the caller resolves to no session | `caller: resolves to no session` |
| `invalid_argument` | `id` is empty | `id: empty` |
| `invalid_argument` | `title` is empty | `title: empty` |
| `already_exists` | a contract or a design holds `id` | `id: <id> is already held by a contract or a design` |

## 2. Membership

A contract describes one coherent outcome that can be delivered and verified independently, at any size. Keep the owner's summary short and picture-first, and retain the detail needed to verify the outcome. Separate outcomes can warrant separate contracts. Within one outcome, build shared interfaces and structures first and run tasks in parallel except where one needs another's work. Task parallelism alone calls for no extra contracts or starts-after edges.

- A contract belongs to at most one design. It joins a design when `contract_propose` names that design in its `design` argument. No other call joins a contract to a design or moves it, so membership is set once, at proposal.
- A contract's position is the order in which it joined its design, counted from 1. The first contract to join a design has position 1. Contracts do not leave a design, so a design's positions run 1, 2, ... N with no gaps.
- A contract proposed with no design reads as a design of one. That design is not stored. Its `id` is the contract's id, its `title` is the contract's title in its newest version, its `conversation` is the sessions row that proposed the contract, and its `contracts` is that one contract at position 1.
- Contracts and designs share one id namespace. `design_create` refuses an id that a contract holds. `contract_propose` refuses an id that a design holds. A design of one has its contract's id, so no explicit design can take it.
- A draft is a contract that `contract_draft` has stored and `contract_propose` has not yet proposed. A draft that names a design joins it as a draft: it is not one of the design's `contracts` and has no position. `contract_propose` of a drafted id proposes it under the same id into the draft's design, and a propose that names another design is refused as `invalid_argument` (`enginehost.contractService.proposeDesign`). The draft is deleted in the write that stores the contract (`store.Store.ProposeContractInDesign`).

`contract_propose` takes an optional `design`, the id of an explicit design. An empty `design` means no design, so the contract reads as a design of one. It is refused as `ProposeContract` refuses any proposal (see [docs/contract.md](contract.md), Epics, Contracts), and also by these checks, in this order:

| Code | When | Message |
|---|---|---|
| `not_found` | `design` names a design that is not stored as an explicit design, which includes a contract's id | `design: no design <design>` |
| `already_exists` | `id` is held by a design | `id: <id> is already held by a contract, an epic or a design` |

## 3. Starts-after edges

The edge "contract C starts after contract A" is stored as the pair (C, A). A is a predecessor of C. An edge joins two members of one design. A member is a contract of the design or a draft that joins it (section 2), so C and A may each be either, and a design's order can be recorded before its contracts are proposed (`store.memberDesignOf`). Both members may sit in different repositories.

`design_order` takes `design`, `contract` (C), `after` (A), an optional `reason`, why C starts after A, and an optional `remove`. Without `remove` it adds the edge (`store.Store.AddDesignEdge`), and refuses it in this order, storing nothing when one holds (`enginehost.orderRefusal`):

| Code | When | Message |
|---|---|---|
| `invalid_argument` | `design`, `contract` or `after` is blank | `<field>: empty` |
| `not_found` | `design` names no explicit design | `design not found` |
| `failed_precondition` | `contract` is not a member of `design`, or `after` is a member of no design. An edge to a contract that is a design of one is refused here, and so is an edge to a draft that names no design. | `contract <id> is not in design <design>: contract not in design` |
| `failed_precondition` | `after` is a member of another design | `contract <C> of design <design> starts after contract <A> of design <other>: starts-after edge across designs` |
| `failed_precondition` | `contract` and `after` are the same, a self edge, or `after` already starts after `contract`, directly or through a chain of edges, so the new edge would close a cycle. The chain may run through drafts. | `design <design>: <C> -> <A> -> ... -> <C>: starts-after edges form a cycle` |

- An edge with a draft on either side is the contract's once the draft is proposed: the contract takes the draft's id, so the write that proposes it writes no edge, and the contract starts after what the draft started after, and is a predecessor of what started after the draft.
- An edge never names a member that has left its design. A draft leaves its design when `contract_draft` writes it again into another design or into none, and that write deletes its edges, on both sides, in the same transaction (`store.Store.DraftContract`). The store's propose deletes them the same way for a draft it proposes into another design or into none (`store.Store.ProposeContract`), which the propose call itself refuses for another design (section 2). No call deletes a draft otherwise.
- Adding an edge that is already stored with no reason changes nothing. The call succeeds and writes nothing.
- Adding an edge that is already stored with a reason replaces the edge's reason with it. The call succeeds and changes nothing else.
- Each edge is served with its reason by `design_get` and `design_list`, and the reason is "" for an edge ordered with none.
- With `remove` set, `design_order` deletes the stored edge (C, A) and ignores `reason` (`store.Store.RemoveDesignEdge`). Removing an edge that is not stored is `not_found`, with a message that names both contracts: `design <design>: contract <C> does not start after contract <A>: no such starts-after edge`. An unknown design is `not_found` too. A removed edge can be added again.
- An order that adds edges logs the design's line `ordered`, and one that removes them logs `unordered`, each with the ids C and then each A (`enginehost.designService.order`).
- When C's epic is held, the write that removes an edge appends to that epic the decision `held-unordered`, made by the caller's conversation, whose text names A and the design. The decision moves the epic, so the write wakes the held check (4.4).
- An edge is read when its contract's epic is created (4.2), and again at each check while that epic is held (4.1): an edge added while the epic is held holds it on that predecessor too, and a removed edge holds it no more. No edge changes an epic that has started.
- `design_order` answers the design read back (section 6), as it now stands: with an added edge in the `after` and `starts_after` of the contract or draft that starts after, and without a removed one.

## 4. Held epics

### 4.1 Predecessors and their state

The predecessors of contract C are the contracts A with an edge "C starts after A". Each predecessor is in one of three states, read at each check:

| State | When |
|---|---|
| shipped | its contract's epic (the epic with the same id) has phase `released`, `done` or `closed_shipped` (`store.ShippedPhase`, the one definition of shipped that the hold at creation, the start and the state phrase read) |
| under way | not shipped, its contract is not `set_aside`, and its epic is live or held: the engine works it on with no call. A live phase is any phase but a closed one, `held`, `ended_with_gaps`, `done`, `released` or `stopped`, so a `clean` epic is under way, since its release begins at once (`store.LivePhase`). A held predecessor waits on its own predecessors, and its own steering conversation hears about them. |
| stopped short | anything else: its contract is `set_aside`, it has no epic (its contract proposed or accepted, or still a draft), or its epic is in `ended_with_gaps`, `stopped`, `closed_superseded` or `closed_abandoned` (`store.PredecessorStoppedShort`). |

A predecessor that is still a draft has no contract state: it reads as the state `draft`, since the time the draft was first written, which a later write of the draft does not move (`internal/store/queries.sql: ListPredecessorStates`). It has no epic, so the epic that starts after it is held until the draft is proposed, accepted and its epic has shipped.

Stopped short says only that the predecessor needs a call before it can ship. It is not a judgement that it will not ship: an epic that ended with gaps can be released, a stopped release resumed, a contract with no epic given one. Whether the held epic waits, starts or closes is the steering conversation's call (4.3). An epic an owner had ended in `met_at_base` reads as `closed_shipped` since migration `00155_drop_met_at_base_park.sql`, so it is shipped. The state is read again at each check.

### 4.2 Epic creation

`epic_create` of an accepted contract C runs the checks it runs for any epic, except that the request's `base` is not stored on a held epic (see below). Then:

- When C has no predecessor, or every predecessor is shipped, the epic starts exactly as it does now: phase `accepted`, its created trigger runs a planner turn, and nothing in that path changes.
- Otherwise the epic is stored in phase `held`, with `created` and `changed` the time of the call, and `phase_at` set as for any phase write. A held epic:
  - stores no base. Its base is set when it starts (4.4).
  - settles its steerer as `CreateEpic` settles it.
  - keeps its created trigger pending. No planner turn runs on it, and no build runs, since a build needs a base.
  - gets the question of 4.3 at the first check when a predecessor has stopped short.

### 4.3 The held question

While a held epic has a predecessor that has stopped short, its steering conversation gets a question, with label `held` and two choices (`interpret.Runner.tellHeld`):

- `start` starts the epic now (4.4), whether or not its predecessors have shipped.
- `close` closes the epic abandoned, as `CloseEpic` with kind `abandoned` closes it (`closed_abandoned`), with an empty `by`.

The question's text names the epic and every predecessor: its contract, its contract state and when that state was written, and its epic's phase and when the epic entered it, or that it has no epic. A predecessor that is still a draft is named as a draft, with when it was first written (`interpret.predecessorsNow`). Before that list it has one sentence, `Stopped short: ...`, that names the stopped-short predecessors alone in the same way (`interpret.stoppedShortNow`). It says what each choice does, and that while the question is open the epic stays held, starts on its own once every predecessor ships, and gets a new question when a predecessor stops short anew (`interpret.heldQuestionText`).

Each check that finds a predecessor stopped short decides on the stopped-short predecessors alone. It asks when the epic has no held question, when that question was overtaken, or when that question does not carry the `Stopped short:` sentence the check would write now. Since the sentence names when each state was entered, a check that reads the same state again asks nothing, a predecessor under way that moves between live phases asks nothing, and a predecessor that stops short anew, even in a state it was in before, is asked about, whether the last question is open, answered or overtaken. The ask names the newest held question it was decided on, its seq and state, and stores nothing when that question has moved since, as an answer of `start` written between the check's read and its write moves it, so such an answer is never replaced (`store.ErrHeldQuestionMoved`); the next check reads it. No count and no once-per-epic rule limits the questions. An epic has at most one open held question: a new held question overtakes the open one in the write that opens it, with the why `held question Q<n> replaces it` (`store.Store.AskHeldEpic`). A check that finds no predecessor stopped short asks nothing, and overtakes an open held question, whose premise no longer holds, with the why `no predecessor has stopped short of shipping now: <predecessors>` (`store.Store.OvertakeHeldQuestion`). An answer of `other` is recorded as any answer is and keeps the epic held.

When the epic leaves `held` by any other write, its open held question is closed unanswered, as `overtaken`, with orreryd's decision `overtaken:Q<n>` and a tell to the steering conversation that it takes no answer: a start once its predecessors shipped overtakes it in the start's write, and a `CloseEpic` overtakes it as a close overtakes every open question. An answer to an overtaken question is refused.

A held epic whose predecessor never ships leaves `held` through a `start` or `close` answer, a `CloseEpic`, or the removal of that predecessor's edge (section 3), after which it waits only on the predecessors left (4.4). A removed predecessor is no longer read, so a held question that named it as stopped short does not stay open on its account: the next check overtakes the question when no predecessor left has stopped short, asks a new one when the stopped-short predecessors left differ from those the question names, and the start overtakes it when the epic starts. Both choices are carried out: `close` closes the epic in the answer's write (`store.answerHeldQuestion`), and `start` starts it at the next check (4.4).

### 4.4 Start

A held epic starts, moving from `held` to `accepted`, in any of these cases:

- Its last predecessor ships. The shipping write runs a check, and the check starts the epic.
- Its newest held question is answered `start`.
- A check at orreryd's start finds that every predecessor has shipped, which happens when a predecessor shipped while orreryd was down.
- The edge of a predecessor that has not shipped is removed (section 3), and every predecessor left has shipped, or none is left. The removal's write moves the held epic, and the check it runs starts the epic (`interpret.startsHeld`).

To start, orreryd reads origin's default branch, the branch origin's `HEAD` names, with `git ls-remote --symref origin HEAD` as the release reads it, and fetches it on the host the epic lives on, so the epic's base is the newest commit of that branch when the start runs (`enginehost.FetchOriginHeadOn`). The fetch also records the branch in the checkout's `refs/remotes/origin/HEAD`. The `held-start` decision names the base and why the epic started: every contract it starts after had shipped, it had no starts-after edge left once its every edge was removed, or the `start` answer to its held question (`interpret.heldStartWhy`). The base, the phase `accepted` and `phase_at` are written in one write, and the created trigger then runs its planner turn as it does for any epic that has a base. A `start` answer and an automatic start use the same fetch. If the fetch fails, nothing is written. The epic stays held, and a `start` answer that could not start it is kept and tried again at the next check, which the held retry arms on the runner's timer. When a retry fails with the same error, normalized as the no-progress backstops normalize a failure, and with the epic's predecessors and held question unchanged since the last try, the steering conversation is told once for that failure: the error, that the engine keeps trying, and what fixes it. A different failure is told once it repeats, and a start forgets the failure. No count decides the tell (`interpret.Runner.heldStartFailed`, `interpret.heldFailureKey`).

### 4.5 Survival

The hold, its held question and each start are stored. An orreryd restart leaves a held epic held, with its question open if it is open. At orreryd's start, each held epic gets a check, so a held epic whose predecessors all shipped while orreryd was down starts, and a held epic with a predecessor that stopped short gets a question when its predecessors changed since its newest held question, or it has none (4.3). A started epic stays started.

### 4.6 Epics with no predecessor

An epic with no predecessor starts exactly as before. The held phase, the check at each predecessor's change, and the start rule apply only to an epic whose contract has predecessors when the epic is created. A held epic whose every edge is removed has no predecessor left, and starts at the next check (4.4).

## 5. The state phrase

Each design has one phrase, which serve gives. The phrase reads the design's **live** contracts: those whose state is `proposed` or `accepted`, not `set_aside`. A contract's epic is the epic with its id. An epic is **ended** when its phase is one of `clean`, `ended_with_gaps`, `released`, `done`, `stopped`, `closed_superseded`, `closed_shipped` or `closed_abandoned`.

The counts are:

- N: the live contracts.
- A: the live contracts whose state is `accepted`.
- R: the live contracts whose epic is shipped (4.1, `store.ShippedPhase`).
- H: the live contracts whose epic is held.
- E: the live contracts that have an epic.

The phrase is the first row that applies, checked in this order:

| # | Phrase | Applies when |
|---|---|---|
| 1 | `no contracts yet` | the design has no contracts |
| 2 | `set aside` | every contract is `set_aside` |
| 3 | `held: a predecessor stopped short` | some live contract's epic is held and has a predecessor that has stopped short (4.1) |
| 4 | `drafting: A of N accepted` | some live contract is `proposed` |
| 5 | `released` | every live contract's epic is shipped |
| 6 | `building: R of N released` | some live contract's epic exists and is neither held nor ended |
| 7 | `waiting: H held` | some live contract's epic is held |
| 8 | `accepted: E of N started` | anything else |

The phrase is computed from the stored state at each read, so the same stored state always gives the same phrase.

## 6. Where each piece is reached

### 6.1 The design read back

Every call that answers a design answers this shape: `id`, `title`, `conversation`, `phrase` (section 5), and `contracts`. Each contract, in position order, has `id`, `repository`, `position`, `state` (`proposed`, `accepted` or `set_aside`), `epic` (its epic's phase, or empty when it has none), and `predecessors` (the ids of its predecessors by edge).

The read back also holds the design's `drafts`, apart from its `contracts`, in the order they were first written and then by id. Each draft has its `id`, `title` and `repository`, and its predecessors by edge. The engine serves a member's predecessors as `after`, their ids, and `starts_after`, the same ids each with the edge's reason, and either may name a contract or a draft (`proto/orrery/engine/v1/design.proto: StoredDesignDraft`, `enginehost.storedDesignOf`). Serve's `Designs.List` and `Designs.Get` serve the same two fields on each of the design's drafts (`proto/orrery/v1/designs.proto: DesignDraft.after`).

### 6.2 MCP tools

| Tool | Arguments | Answers | Engine call |
|---|---|---|---|
| `design_create` | `id`, `title` | the design read back | `Designs.CreateDesign` |
| `design_get` | `id` | the design read back. The id of a contract answers that contract's design of one. An unknown id is `not_found`: `design: no design <id>`. | `Designs.GetDesign` |
| `design_list` | none | every design, explicit and of one, ordered by `id` | `Designs.ListDesigns` |
| `design_order` | `design`, `contract`, `after`, `reason` (optional), `remove` (optional) | the design read back, after the edge and its reason are stored, or, with `remove`, after the edge is deleted (section 3) | `Designs.OrderDesign` |
| `design_stage` | `design`, and optionally `part` with `step`, `item`, `question`, `seq`, `open`, `offset` and `limit` | with no `part`, the one-screen summary of the design's stage, at most 6000 bytes: its steps, the running ones first, the counted passes of each contract and draft, the open ledger items and the unanswered questions, each as one line. With `part`, one part of the stage: a list with one line per item, or one step's record, one step's report, one ledger item, one question, one approach, one log line, one delegation or the choice, paged by `offset` and `limit` (see [design_stage](engine-protocol.md#design_stage)) | `Stage.GetStage` |
| `contract_propose` | its arguments, with `design` | a short acknowledgement of the contract `ProposeContract` stores (section 2): its id, state, version and open decisions, then what changed; `contract_get` reads the stored contract | `Contracts.ProposeContract` |

### 6.3 Engine Designs service

`orrery.engine.v1.Designs` is declared in `proto/orrery/engine/v1/design.proto`. It is served on the session socket beside `Epics` and `Contracts`, with the same socket mode and Connect rules, and implemented in `enginehost.designService`. Its calls are `CreateDesign`, `GetDesign`, `ListDesigns` and `OrderDesign`, each with the arguments and answer of section 6.2. `CreateDesign` reads the caller's sessions row as `CreateEpic` does, for `conversation`.

### 6.4 Serve

Serve's Connect API has the service `orrery.v1.Designs` with two calls, `List` (`POST /orrery.v1.Designs/List`) and `Get` (`POST /orrery.v1.Designs/Get`). `List` answers every design, explicit and of one, ordered by `id`. `Get` answers one design by its id, with the read back of section 6.1, and an unknown id is `not_found`. Both read through the store's read-only reader, as `Contracts.List` and `Contracts.Get` do.

### 6.5 The `designs` fields

- `Sessions.ListHeadless` answers each headless session with a `designs` field. It holds the designs whose `conversation` is that session, explicit and of one, each as a design summary: `id`, `title` and `phrase`.
- The Epics list (`Epics.List`) answers each epic with a `designs` field. It holds one entry, the design that the epic's contract belongs to, as a design summary.

## 7. Which later epic uses each piece

| Epic | Uses |
|---|---|
| `orrery-stage-tools` | designs (`design_create`, `design_get`, `design_list`, `design_order`), membership (`contract_propose`'s `design`), and starts-after edges |
| `orrery-stage-records` | designs, membership and starts-after edges, as the rows of section 8 |
| `orrery-stage-web-tree` | the Designs list and get, the `designs` fields, and the state phrase |
| `orrery-stage-android-tree` | the Designs list and get, the `designs` fields, and the state phrase |
| the held and pages successors of `orrery-stage-web-tree` and `orrery-stage-android-tree` | the Designs list and get, the `designs` fields, and the state phrase |
| the next design | held epics (section 4). It is the first design whose epics are held. |

This design's own epics are started by hand by the Director, so they are not held, and none of them uses the held phase.

## 8. Stored rows

- `designs`: `id` (the primary key), `title`, `conversation` (the sessions row id) and `created` (unix seconds).
- `design_contracts`: `contract` (the primary key, the contract's id) and `design`, with `position`, unique within `design`. A contract with no row here is a design of one.
- `design_edges`: `contract` and `after`, the primary key. Each row joins two members of one design, each a contract or a draft, by id. The table has no reference to `contracts`, so a row holds a draft's id and is the contract's once the draft is proposed under it. The write that adds it checks membership and the cycle rule of section 3 in the same transaction.
- `contract_drafts`: `id`, the primary key, and `design`, the design the draft joins, empty for none. The write that moves a draft out of a design deletes the `design_edges` rows that name it (`internal/store/queries.sql: DeleteEdgesOutsideDesign`).
- A held epic is an `epics` row with phase `held` and no base. Its held question is an epic question with label `held`.
- Each write that adds a design, a member or an edge, or removes an edge, is one transaction.

## 9. Magnum

The owner unfroze this record for Magnum (his call 1 of 2026-12-07). Sections 1 to 8 stand until stage 3 (`orrery-0668c87/magnum-retire`) rewrites this record as built. This section says what Magnum changes for designs, names each Magnum part with the stage 2 epic that fills it in and the path it owns, and says what stage 3 deletes. The contract record, [docs/contract.md](contract.md) section 14, names the same parts with their tables, fields and calls in full.

### 9.1 What Magnum changes for designs

- **Every contract has a design.** Until `magnum-cutover` (stage 2, its R4) runs, a contract proposed with no design reads as a design of one and is not stored (section 2). That migration stores a design for each such contract, under the contract's id, and the store stops making a design of one.
- **A design has words, a mark and a place.** Migration `00209_magnum_columns.sql` adds `description`, `sigil` (the drawn mark), `area_name` (the short name of the design's area) and `place` (where it stands on the field) to `designs`. A design's `conversation` may be empty. Stage 2: `magnum-server` gives each design its words, mark and area name, and moves its place.
- **A design's contract is blueprints.** A design's contract is a set of blueprints, `orrery.v1.BlueprintRecord`: its sheets, with their revisions and regions, its pins, captures, diffs, verdicts, landing sentences and strays. The contract is written as the slim record `orrery.engine.v1.SlimContract`, which stands beside today's `EpicContract` until stage 3.
- **Epics have numbers.** Each epic of a design has a fixed `number`, its place in start order within the design counted from 1, and a `colour_index`. It also stores a `short_title`, a `description`, a `sigil` and, once it has shipped, a `landing`. Stage 2: `magnum-contract-stage` numbers and colours the epics that `Designs.Begin` starts, and `magnum-cutover` gives the same to the epics made since, by its rule.

### 9.2 Designs calls

- `orrery.v1.Designs` (`proto/orrery/v1/designs.proto`) gains `Begin`, which starts every part of a proposed design in one call, or none. Stage 2: `magnum-contract-stage`, served from `internal/server`. It answers unimplemented until then.
- The calls `List`, `Get`, `Answer`, `Say`, `Continue` and `Dispose` stay until stage 3, which deletes `Continue`.
- `orrery.engine.v1.Designs` (section 6.3) is unchanged by Magnum.

### 9.3 Magnum's parts, the stage 2 epic that fills each in, and its path

The serve services are `Projects`, `Field` (with `Field.Watch`), `Blueprints`, `Designs.Begin` and `Usage.FieldTotals`. The engine's are `Drafting`, `Strays` and `Changes`. Each part, its epic and its path:

| Part | Stage 2 epic | Path it owns |
|---|---|---|
| `orrery.v1.Projects`, `List` | `magnum-server` | `internal/server` |
| `orrery.v1.Field`: `Get`, the arrangement calls, `Draft`, `ReorganizeList`, `ReorganizeAccept`, `ReorganizeSkip`, `Undo` | `magnum-server` | `internal/server`, and the field tables below |
| `orrery.v1.Field`: `Watch`, `Since`, `Looked` | `magnum-stall-pulse` | `internal/server` and the change feed |
| `orrery.v1.Blueprints`: `Get`, `Picture`, `ResolveStray` | `magnum-diff-judge` | `internal/server` |
| `orrery.v1.Blueprints`: `Language`, `Comment`, `Offer`; `orrery.v1.Designs`: `Begin` | `magnum-contract-stage` | `internal/server` |
| `orrery.v1.Usage`: `FieldTotals` | `magnum-server` | `internal/server` |
| engine `Drafting`: `PutSheet`, `PutRevision`, `Pin`, `MarkWontBuild`, `Picture`, `JudgeReadability` | `magnum-contract-stage` | `internal/enginehost` |
| engine `Drafting`: `Capture` | `magnum-capture-verify` | `internal/enginehost` |
| engine `Strays`: `Settle` | `magnum-diff-judge` | `internal/enginehost` |
| engine `Changes`: the epic and design changes, `epic_changes` and `design_changes` | `magnum-stall-pulse` | `internal/enginehost` and `internal/server` |
| the blueprint record, `orrery.v1.BlueprintRecord`: sheets, revisions, regions, pins | `magnum-contract-stage` | `internal/store` and its tables |
| the blueprint record: captures and landing sentences | `magnum-capture-verify` | `internal/store` and its tables |
| the blueprint record: diffs, verdicts and strays | `magnum-diff-judge` | `internal/store` and its tables |
| `orrery.v1.FieldEvent` (`capture_taken` is appended by `magnum-capture-verify`) | `magnum-stall-pulse` | `internal/store` and the `field_events` table |
| the slim contract, `orrery.engine.v1.SlimContract`, and Let's begin | `magnum-contract-stage` | `internal/contracttext` and `internal/stepmcp` |
| the evidence item's `sources` (`EvidenceSource`) | `magnum-diff-judge` | `internal/enginehost` |
| the evidence item's `after_release` mark, and its after-release captures | `magnum-capture-verify` | `internal/enginehost` |
| the `[blueprints]` table of the project file | `magnum-capture-verify` runs its commands; `magnum-printers` declares orrery's | `internal/gates` |
| the outline grammar, and `orrery blueprint check` | `magnum-printers` (the printers); `magnum-diff-judge` (the diff, attribution and alignment) | `internal/blueprint/outline` and `cmd/orrery` |
| the fixtures, from the round 11 wireframe | none: they are final, and the stage 2 epics test against them | `testdata/magnum` and `scripts/magnum-fixtures.mjs` |
| the web shell: `field`, `arrange`, `slate`, `work`, `conv` and `hud` | `magnum-web` | `web/src/magnum/` |
| the web shell: `blueprint` | `magnum-blueprint-renderer` | `web/src/magnum/blueprint/` |
| the Android shell: the routes and the `field`, `cards`, `conversation`, `ask`, `surfaces` and `arrange` packages | `magnum-android` | `android/app/src/main/kotlin/io/github/joshsymonds/orrery/magnum/` |

The new tables and columns are each in an area query file under `internal/store/queries/`, which sqlc reads beside `internal/store/queries.sql`. `blueprints.sql` holds the blueprint tables of sheets, revisions, regions and pins; `captures.sql` the captures, diffs, verdicts, strays and landing sentences; `field.sql` the field's places, clusters, events, looked marks, piece words and Reorganize; `pieces.sql` the columns of designs, epics, sessions, epic questions and evidence captures; `evidencehost.sql` the evidence capture's host; and `epics.sql` the epic's number, colour and landing. Contract 14.4 lists each table and column with its migration and its stage 2 epic.

The stage 2 epics are `magnum-server`, `magnum-stall-pulse`, `magnum-diff-judge`, `magnum-contract-stage`, `magnum-capture-verify`, `magnum-printers`, `magnum-blueprint-renderer`, `magnum-web`, `magnum-android` and `magnum-cutover`. `magnum-cutover` also serves every Magnum call from the store, swaps the web page's and the phone app's entries to Magnum, and deletes the old pages in the same release.

### 9.4 What stage 3 deletes

Stage 3, `magnum-retire`, deletes `EpicContract` and today's records, calls and code, once both clients have swapped. For designs that is `Design.state` and `Design.of_one`, the design state phrase of section 5, and `Designs.Continue`. Its full list is contract 14.9. The old web and Android pages are not stage 3's: `magnum-cutover` deletes them at the swap, in stage 2. Stage 3 also makes this record read as built, and deletes the sections its deletions made untrue.

### 9.5 An epic is accomplished once it is verified

An epic is accomplished only once it is released and verified on the running system, with its evidence logged. Stage 1 builds the mechanism, which contract 14.10 specifies in full:

- An evidence item marked `after_release` is read after release, and its requirement is not required to be green before release.
- The check runs as the release's last step. It captures each such requirement on the controller at the released commit and keeps the output and the judge's ruling as the evidence.
- A check holds, or it fails and stops the epic with the judge's findings, waking the planner. Or it cannot be told yet, and the epic enters `verifying`, which is not a stop, until the planner chooses when the check is read again.
- The epic's landing is the moment it would have ended `released` or `done`. It is stored once and never moved, and from it the epic counts as released for the epics that start after it.
- The epic is accomplished when every such check holds, and an epic with no such requirement ends as it does today.
