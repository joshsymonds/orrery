# Proposals: what I would change in his process

`PROCESS.md` is how the owner works a design today. The drawings follow it. Each item here is something I think would
serve him better and that he has not asked for or agreed to. None is drawn as the default. Two are drawn, as separate
scenarios in the board's last group, each marked as a proposal; the rest are words only.

What he has already agreed to is not here. It is in `DECISIONS.md` with the message that agreed it.

## P1. Accept asks first

**Today:** Accept is one press on the contract's page, or a few words in chat (`PROCESS.md` 8).

**Proposal:** on the page, Accept opens a confirm that says what acceptance does, when the epic starts, any step that
cannot be undone, and the line that will be recorded. In chat nothing changes.

**Why:** he accepted two contracts 72 seconds after they were proposed, having read the Director's digest and not the
page (`PROCESS.md` 8). The confirm puts the one thing that cannot be undone in front of him at the moment of the
press, in a sentence, which is the form he asked for when he turned down marks on lines ("why not just say it in
English") `[G L2169]`. It also guards a stray tap on the phone.

**Cost:** a second press on every acceptance. Drawn: `proposal-accept-confirm`.

## P2. The digest, drawn from the record

**Today:** what he reads before accepting is the Director's digest in chat: each contract's name and level of care,
one line per requirement, what cannot be undone, what is left for him (`PROCESS.md` 7). It is prose the Director
writes, and what gets written into the contract afterwards can differ from it `[D2 L5497]`.

**Proposal:** the design's overview can open each contract's row to the same digest, built by Orrery from the
contract's rows: its requirements in a line each, its steps that cannot be undone, its decisions left.

**Why:** it is the reading he already does, and drawn from the record it cannot disagree with the contract he then
accepts. It is also his own idea in another place: "surface the contract UI stuff through the director chat"
`[E L1256]`.

**Cost:** a second place to read the same thing. Drawn: `proposal-digest`.

## P3. Marks for what he has not looked at in delegated work

**Today:** when he delegates, he reads the Director's report and later asks questions; a problem in 25 delegated
requirements surfaced only because he asked (`PROCESS.md` 9).

**Proposal:** each decision the Director made for him carries a dot until its row has been on his screen, and the
design counts them.

**Why:** it turns "I should check what it decided" into a number that goes to zero.

**Cost:** a mark per owner, per decision, kept on the server; and one more thing asking for his eye. Not drawn. The
default marks who decided and shows the reason, with no dot and no count.

## P4. Strike removes what goes with the row, at once

**Today:** a struck row is removed by the Director when it revises, with "the evidence and commands that depended on
it" (Gambit's brainstorming skill, "The document").

**Proposal:** an added row names what exists only because of it, and Orrery removes those rows when it is struck,
without a turn.

**Why:** it works when the conversation has ended, and it cannot forget a dependant.

**Cost:** the Director must declare dependants correctly when it adds a row. Not drawn.

## P5. One id for a row across the whole design

**Today:** every contract numbers its own rows from R1, F1 and P1, and a ledger says "inbox-closure-check R3" when it
means another contract's row (`orrery-0668c87/inbox-tidies-itself/design-ledger.md:3`).

**Proposal:** number rows once per design.

**Why:** a finding or a decision that names a row would stay right if the Director later moves that row to another
contract.

**Cost:** contracts whose numbers have gaps. With splitting left to the Director in conversation, the case is rarer
than I assumed in the first drawing. Not drawn.

## P6. The steps that cannot be undone must have been on screen at any level of care

**Today:** the page asks for it only at severe care (`web/src/contracts.ts:51-53`).

**Proposal:** ask for it whenever a step has no undo.

**Why:** a limited-care contract can still send something that cannot be called back.

**Cost:** one more thing before Accept on some contracts. Not drawn. P1 covers most of it.

## P7. He chooses how a closure that was not ready ends

**Today:** the Director revises without another pass, or records the remainder as an accepted risk, and tells him
(`PROCESS.md` 6).

**Proposal:** offer him the two endings on the finding.

**Why:** an accepted risk is his risk.

**Cost:** a decision he has not wanted so far; he has said the Director should answer what it can `[D2 L4569]`. Not
drawn.

## P8. A notice when a delegated run finishes

**Today:** the Director's report is a message in its conversation, which reaches him as that conversation's ordinary
"done" (`PROCESS.md` 9).

**Proposal:** one quiet notice that says how many contracts were accepted for him and how many decisions were made.

**Why:** the report is easy to miss among other finished conversations.

**Cost:** a new kind of notice. Not drawn.

## P9. Reply to the Director from the notification

**Today:** a conversation that waits on him sends a notice, and he opens the conversation to answer (`PROCESS.md` 3,
12). The notices that carry option buttons are for an epic's question; of those he has said they "seem totally
unusable" `[S L265 queued]`.

**Proposal:** on Android, the notice for the Director's questions takes a typed reply in the shade, which is sent to
the conversation as his message.

**Why:** his answers are a line each ("1. Agreed. 2. Office and the pilots."), which is what a reply field in a
notification is for, and the Director already takes answers from his words.

**Cost:** he answers without the recommendations in front of him; the push shows only the first question. Not drawn.
The drawn notices open the conversation.
