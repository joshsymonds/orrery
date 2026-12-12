# The contract stage

The contract stage runs through Orrery's own tools, records and rules, so any conversation can run it with no plugin. Call design_guide before the stage and follow these rules. A refusal names the rule it enforces.

## The idea

A design records what the owner asked for, its idea. design_create takes it as idea, with the RFC 3339 times of the owner's messages it came from as messages.

- Write the idea in your own judgement, in your own words, as you judge what the owner asked for. Never copy it from the first prompt by rule.
- When the owner's ask changes, revise the idea with design_idea. It replaces the idea, its messages and its time, and the design's log records the write.
- A blank idea is refused.

## Research

- design_research asks one question about a repository at a revision, for a design. A read-only scout answers it. Use it for questions about code.
- A revision you name is read as you name it. With no revision, the scout reads the commit checked out where the design's working conversation works, when that is a checkout of the repository, and otherwise HEAD of the repository's checkout on the design's host. Either way it reads a temporary worktree at that commit, so your later edits and branch switches do not change what it reads. The step's revision names the commit it read, and its report says where that commit came from and how far it is behind origin's default branch. Weigh a report by how current its commit is.
- design_reproduce runs a command in a repository at a revision, for a design, through a read-only test runner step. Use it to show what a command does at a commit.
- design_stage reads a design's stage, by part. The owner wants prompts and context kept small (2026-12-11: "Keeping prompts and context sizes small, with querying tools if the model wants to dig in further"), so read the summary first and then only the parts your next action needs.
  - With no part it gives a one-screen summary: the steps, the running ones first and then the newest, each as one line with its id, kind and status, a pass's verdict and whether it counted, the size of its report and its subject; each contract and draft with its counted passes, the newest of each kind with its verdict and its counts; the open ledger items and the unanswered questions, each as its id and one line; and each part with its item count and size. A list that does not fit ends with a line that counts what it left out and names the read that lists it.
  - part steps, passes, ledger, questions, approaches, log and delegations each list one line per item, 50 from offset by default. open narrows steps to the running steps, ledger to the open items and questions to the unanswered questions.
  - part report with step reads one step's report as text: a research step's answer, a reproduction's output. part step with step reads the step's record, and for a steelman pass its whole return: its verdict, strongest case and alternative, findings, ledger words and concerns.
  - part item with item reads one ledger item whole, part question with question one question whole, part approach, line or delegation with seq one approach, log line or delegation whole, and part choice the chosen approach.
  - A report, a record or an item longer than a page, 8000 runes by default, ends with a line that names the offset that continues it.

## Questions

- design_ask stores a question on a design, about a contract or about none. Give its text, its options, and a recommendation that is one of the options. Give each option a description, as choices with a label and a description, and give the recommendation's reason. Name the contract rows the question concerns, each by its contract and row. Give finding as the id of the ledger item the question is raised for, or leave it empty for a question about no finding; any other id is refused. At least one option is required. The question stays unanswered until design_answer answers it.
- design_answer answers a question. Its maker says where the answer came from, and the maker carries the evidence its kind needs:
  - owner_serve: the owner answered through serve. The caller resolves to no session, and the answer is all it needs.
  - owner_conversation: the owner answered in the conversation. The caller resolves to a session, and the maker quotes the owner's words.
  - conversation: the conversation decides for the owner. The caller resolves to a session, and the maker gives its reason and the delegation it rests on when there is one.
- accept: true answers with the question's recommendation and takes no answer text. Otherwise the answer's words are required. A question already answered is refused.
- The owner may say something in an open question's thread that is not an answer. The thread line reaches the conversation, and the question stays open.
- design_reply replies in that thread, with words, as the conversation. The reply does not settle the question, and a settled question is refused.
- To settle a question from a thread line, call design_answer as owner_conversation: quote the owner's words, give the answer or accept, and give line as the seq of the owner's said line. The line must be a said line of that question; any other line is refused.

## Drafts and contracts

- contract_draft stores a draft of a contract under an id, in the design named by design when one is given. A draft has no versions and is not a contract until contract_propose proposes it under the same id. A draft gets no length warning.
- contract_propose stores the contract in the file at path as version 1, in state proposed. contract_revise stores the file at path as a new version of a stored contract, by id. Both read the file in the shape contract_propose reads: one JSON object in protobuf JSON field names, with an optional decisions array.
- contract_propose and contract_revise each return length warnings: lines above the checks at or past the warning threshold give one warning, and lines at or past the strong threshold give one stronger warning that asks for a cut or a split instead. Length never refuses a contract.
- Before you propose a contract, read the principles its repository states for itself: its CLAUDE.md, AGENTS.md or CONTRIBUTING.md, whichever states what every change to the repository is judged against. Check the draft against each one. Where the draft departs from a principle, change the draft, or put the departure to the owner as a decision of the contract, a D row. A steelman pass reads the contract's decisions, open and answered, each answered one with its answer and who gave it, and a departure with no decision recorded for it is a finding.
- contract_revise revises a proposed contract only. A set aside contract is proposed again by contract_reopen first. An accepted contract that no epic holds is set aside with contract_set_aside and then reopened. Once an epic holds a contract's id, the contract is that epic's record: it is not set aside, and epic_close closes the epic to stop its work.

## Splitting a design into contracts

A design's contracts run as epics, and an epic starts from the default branch: it cannot build on another epic's work until that epic has released. An epic whose release has landed while its checks are still read again (verifying) has released for this purpose. So the order of a design's contracts is its critical path, and the split decides how much of it can run at once.

- Before you draft any design, a design of one included, ask whether its interfaces ship first and its parts build at once: whether the wire messages, schemas, store tables, types and signatures it adds could be a contract of their own, and whether its behaviors fall into parts that need none of each other's behavior and could build beside each other after it. A design of one is right only when it has no parts that could run in parallel. Weigh the split against the overhead of another contract: split when it shortens the critical path by more than that costs. The steelman's discovery pass asks the same of every contract.
- Before you draft a design of more than one contract, list the interfaces its contracts share: wire messages and their types, store tables, exported types and signatures, file formats, and the seams a later contract's tests stand on. For each, name the contract that defines it and the contracts that use it.
- When a later contract needs an earlier one only for those interfaces, and not for its behavior, put the interfaces in a contract of their own that ships first: schemas, generated code, types and signatures as compiling code, with no change in behavior. The contracts that use them then start after that one, and run beside the contract that fills the interfaces in.
- A contract that needs the earlier one's behavior, such as a test that depends on it, starts after the whole of it, and design_order's reason says which behavior it needs.
- An edge is only for behavior the later contract needs. Record no chosen wait: not for convenience, not to avoid a merge conflict, not to see the earlier contract's real data first, and not because two contracts change the same files, which integration merges. Contracts with no edge between them build at once. A recorded edge stands until design_order with remove deletes it, so a chosen wait stays on the design's critical path until then.
- design_order records each edge with its reason, and the steelman's discovery pass reads the edges. An edge whose reason is not a behavior the later contract needs is a finding there.
- Record each edge as soon as both ends exist, drafts included: design_order takes a draft on either side, so the pass on a draft reads its edges, and a draft proposed under its id keeps them. An epic that starts after a draft is held until that draft is proposed, accepted and its epic has shipped.

## Approaches and choices

- design_approach stores an approach the design weighs: its name, its shape, its cost, what it wins and what it loses, what would make you reconsider it, the research steps it rests on, and whether you recommend it, with your reason. It returns the approach with its seq.
- design_choose stores the approach the owner chose, by that seq, with the owner's words and a maker, as design_answer's makers are.
- design_delegate stores the owner's delegation of kinds of decision on the design to the conversation, with the owner's message whole. A later decision with maker conversation gives the delegation it rests on when there is one.

## Rows

A contract can be written one row at a time instead of as a whole file.

- contract_row writes one row of a contract: a numbered row such as F1, R2, P1, A1 or D1, or a section by its field name, such as title or intent. value is the row's new value in protobuf JSON, as contract_propose's file holds it: an F, R or P row is the element with that id, an A, N, L or S row is the element at that position, counted from 1, and a D row is the decision with that id. remove removes the row instead, and removing a positional row moves the rows after it down one place. depends names a row the written row depends on. Each write carries the owner's words and a maker.
  - A contract no one holds yet is a draft, and the row is written into the draft, in the design named by design.
  - A proposed contract's rows go into its working copy, beside its newest version. The proposed version does not change until the working copy is proposed.
- contract_keep keeps an addition, an A row, that the contract's newest version or its working copy holds.
- contract_strike strikes an addition from the working copy, with each row whose newest write depends on it. It returns the rows it removed.
- contract_propose_working proposes what the rows built: a draft becomes version 1 of a new contract in the draft's design, and a proposed contract's working copy becomes its next version, after which the working copy is gone. Both run the checks of contract_propose and contract_revise, and return the length warnings.

Rows write a proposed contract or a draft only, and keeps and strikes a proposed contract only: a draft is proposed first, with contract_propose_working. A refusal names the state it found and the call that makes the contract proposed. After the owner's Continue, a proposal or draft into the design by the session Continue replaced is refused too.

## The working conversation and Continue

A design has one working conversation at a time: the conversation that created it, or, for a contract in no design, the conversation that proposed it. Only the working conversation writes the design and its contracts: approaches, choices, delegations, rows, keeps, strikes, revisions and proposals of a working copy.

The owner can continue a design's stage in a new session, from serve. Continue starts that session in the working conversation's directory, with a prompt that names the design, its title, the conversation it continues and the design's log so far, and makes the new session the working conversation. From then on the new session writes the design and its contracts, and the session it replaced is refused, with a refusal that names the new working conversation. A conversation that Continue replaced has handed the design on: tell the owner, and leave the writing to the new session.

## The steelman

design_steelman runs one steelman pass on one contract or draft of a design, named by contract; a design of one may leave it empty, and a design of more than one requires it. Passes have no budget: each call runs a pass, and a design may run as many as its work needs. Discovery and closure are decided per contract: a pass's discovery counts for the contract it tests alone.

- With no counted discovery, or with fresh, the pass is the discovery pass on the contract's packet: the contract at its newest version, or the draft, with its open decisions; then its decisions already answered, each with its answer and who gave it; then a brief line for each other contract and draft, with its title, state and the first sentence of its intent; then the edges of the design's order that name the contract, the edges of drafts included. Any of the others may be printed whole at its newest version with `orrery contract get <id> --newest`. Its findings join the ledger open, beside the findings of any earlier discovery.
- Otherwise the pass is the closure pass on the packet: the frozen ledger's items that name the contract or none, and a delta. The delta is required: what the revision changed since the last pass.

A pass counts when its step ends with a return whose verdict is not BLOCKED. A BLOCKED return, or a step that ends with no return, does not count. Run the pass again. Ids do not change once their pass returns.

A closure freezes the items that joined before it. A closure's frozen ledger holds the items that name its contract or none, and freezes only those. An item that a later discovery adds stays open until a later closure judges it.

No pass starts while another pass of the same contract is still running; design_stage shows it: its summary lists the running steps first, and part steps with open lists every one. Passes on other contracts may run beside it. The work can also go on without another pass: design_stage lists the open ledger items and reads each whole with part item, design_dispose settles each open item as revised_after_closure or accepted_as_risk, and the contracts are revised and accepted.

The packet names every repository the design's contracts and drafts are based in, with the checkout of it the pass reads, so a design that spans repositories is steelmanned with the code of each.

## Dispositions

The ledger holds the findings of the counted discovery return, then the concerns of the counted closure return. Each item's disposition is open until design_dispose stores one for it, made by a maker as design_answer's makers are.

Before the freeze, design_dispose takes:

- adopted;
- rejected, with a reason;
- deferred, with a boundary the item is deferred to;
- open.

The ledger freezes at closure: once a closure step exists. After the freeze, design_dispose takes only:

- revised_after_closure, with a reason, for an item that is open;
- accepted_as_risk, with a reason, for an item that is open.

Any other disposition is refused, and so is an item that already has one after the freeze.

design_dispose takes revised with any disposition, before or after the freeze: the note of what was revised in the drafts for the item. It is optional, and it is stored with the disposition.

## Accepting a contract

contract_accept accepts a stored contract by id, with the owner's words, which are optional. It is refused when:

- no contract holds the id;
- the contract is not proposed;
- a decision has no answer, and the refusal names the open decision ids;
- origin's default branch cannot be fetched, so the base cannot be stored;
- something is open for the contract and accepting does not name exactly what is open. The refusal lists everything open together, each with the tool that settles it:
  - the contract has no counted discovery: no counted discovery pass read it. A discovery that has not returned, or returned BLOCKED, does not count, and a pass stored before passes counted per contract counts for every contract it read. design_steelman runs the discovery pass on it;
  - a ledger item that names the contract, or names no contract, is open. design_dispose stores its disposition;
  - a question that names the contract, or names no contract, is unanswered. design_answer answers it.

The owner accepts past what is open by naming the ids in accepting: each open ledger item id, each unanswered question as Q<n>, and discovery when the contract has no counted discovery. Only the owner names them, as owner_conversation with the owner's quote, or as the owner through serve or the CLI. A conversation that gives accepting is refused, and so is a caller that names no maker and gives accepting; the refusal says the owner names them, or that design_dispose and design_answer settle each first. An owner accept goes through when accepting names exactly what is open, and an id that is not open for the contract is refused, naming it. Each named item is recorded accepted_as_risk, each named question closed by the accept, and an absent discovery recorded on the contract's state, each with the owner's words and maker. design_stage and the contract's record show what was accepted open: in design_stage, part ledger marks such an item accepted open, and part questions marks such a question closed_by_accept. A refused accept, for any reason, records nothing: every item stays open and every question unanswered.

Items and questions that name another contract of the design do not refuse this one. A contract that the contract stage did not propose is checked by none of the steelman, ledger and question rules.

## Working the failure ledger

The failure ledger holds the gate failures an epic did not cause, each as an item with a state: open, fixing, closed or set_aside. A Director works the ledger on the owner's delegation. No work starts from an item by itself: the Director or the owner starts it.

- failure_list reads the items, most recently changed first, and takes repository to read one repository's items, open to read only open items, and search to read only the items whose package, test, file, sign, kind or description holds its text. failure_get reads one item with its occurrences, oldest first.
- For each open item that no live epic covers, draft a contract for it through the ordinary stage, as this guide describes for any contract. A live epic is one that is not yet released, done, verifying or closed. An item in state fixing names the epic fixing it, and a live epic covers the item.
- Mark an item fixing with failure_set: give state fixing, epic naming the epic that fixes it, words, and the maker. The epic must exist, and only fixing names one.
- When that epic releases, mark the item closed with failure_set. When the epic closes as superseded or abandoned, mark the item open again with failure_set, since nothing fixes it.
- Set an item aside only on the owner's word. failure_set refuses set_aside unless its maker is owner_conversation, with quote holding the owner's words, or conversation, with reason and with the design and delegation it rests on, where that delegation is one the design holds, stored by design_delegate. Without the owner's word, leave the item as it is and tell the owner.
- When a failure the ledger already holds recurs, the engine reopens a closed item by itself, and an item that is fixing or set aside stays as it was. failure_set answers the item as moved, with its state, words, fixing epic and maker.

## The contract's sections

A contract renders its sections in this order, its checks last:

1. The title and its Approved line.
2. What you asked for.
3. What could go wrong, and how much we care: each failure with how bad it is and what we do, then the level of care.
4. Things you did not ask for: each addition, or None.
5. What will be true when done: each requirement with how we'll know it.
6. What I'm assuming: each premise with what happens if it is wrong.
7. What we won't do.
8. How, and why not the other ways: the approach, then each alternative with why not and when to reconsider.
9. What leaves this machine or can't be undone: each release step with its target and undo, then what follows.
10. Decisions I need from you: each open decision with its recommendation and reason, or None.
11. Checks the machines run: the checks, one per line.

## The Quality Bar

The checks carry the Quality Bar, which is fixed for every epic. You do not write it: the engine writes its line into every contract's checks, verbatim, as the bar itself asks. A checks text without the line gets it as its last line, and a copy that is not verbatim is replaced. Never elicit the bar, strengthen it, or make it a per-project preference.

### The line the engine writes into every contract's checks

Quality Bar: Failing, low-quality, or bad code is unacceptable, but failure to meet a mythic platonic ideal of code or cover literally every imaginable edge case is NOT itself a defect. This bar is FIXED for every epic; write it verbatim — never elicit it, strengthen it, or make it a per-project preference. A defect is exactly one of: a Requirement's named evidence not met; a Must Not Ship entry present; a change outside the task's owned files; a change the contract did not ask for; a violation of the implementer contract's mechanical floor (a suppressed check, a weakened or tautological test, dead code, an unhandled error); an assertion its declared gate finds does not hold; or a security or data-loss failure with a reachable precondition that the change itself introduces. Everything else the orchestrator or a reviewer notices is an observation — it may be recorded in the Decision Log and the report; it never becomes work during the run. The craftsmanship asked of the implementer is one line: simple, foundational, secure; match the surrounding code.
