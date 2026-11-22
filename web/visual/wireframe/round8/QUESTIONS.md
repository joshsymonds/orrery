# Round 8: what only the owner can decide

Each has its options and a recommendation. The drawings follow the recommendation, so a different answer changes the
scenarios named.

## 1. What is the structure above the epic called?

It is "design" in every drawing, provisionally.

- **design** (as drawn). Says what it is: the thing that is designed before it is contracted. It shares a word with
  the design language and "design system", which live in the same repository.
- **plan**. Collides with the planner, a plan's tasks and Claude's plan mode.
- **brief**. Collides with a step's brief and a task's brief.
- **proposal**. Fits before acceptance and reads wrong once its epics are building.

Recommendation: **design**. It is your word for it, and the collision is with documents, not with anything on screen.

## 2. Does a steelman pass that failed, or came back blocked, use up the budget?

The decision is one discovery and at most one closure. It does not say what a pass is when it read nothing.

- **No: it is still left** (as drawn). A step that crashed and a verdict of blocked both examined nothing. The cell
  says so, and the pass can be run again once the missing part is written. `steelman-blocked`, `steelman-failed`,
  `closure-blocked`
- **Yes: any return uses it.** Simpler to enforce. A design whose discovery came back blocked would then be accepted
  with no steelman at all.
- **A failed step no, a blocked verdict yes.** Blocked is the steelman's own word and it did run.

Recommendation: **no, for both**. The budget exists to stop a second opinion being shopped for, and a pass that read
nothing gave no opinion.

## 3. Who may start a steelman pass?

- **Either of you** (as drawn). The conversation starts it when you have agreed the design in words, or in a goal-file
  run; you can start it from the design. Starting asks first. `steelman-run-confirm`, `closure-confirm`
- **Only you.** The conversation can never spend a pass by mistake. A goal-file run then needs an exception.
- **Only the conversation.** No control on the page; you say "run it".

Recommendation: **either**, with the confirm on your side and a rule on the conversation's: outside a goal-file run it
starts a pass only after you have said so.

## 4. Do rows keep one id across the whole design?

- **Yes: R1 to R11 for the design, and a contract holds some of them** (as drawn). A row that moves keeps its id, so
  the ledger and every "from" mark stay true. A contract can then hold R4, R5, R6 with no R1. `row-move`, `row-moved`
- **No: each contract numbers from R1**, as contracts do today. Familiar. A move renumbers, and a finding that says
  "R6" has to be rewritten.

Recommendation: **yes**. Also: may a failure or an assumption be held by more than one contract (as drawn, F3 is in
two)? Recommendation: yes, so a contract's level of care cannot be lowered by moving a failure out of it.

## 5. What does the length signal measure, and where does it turn?

- **Lines of rows and prose above the checks; yellow from 41, red from 61** (as drawn). The same count Gambit used, so
  41 is where the old cap was. `contract-long`
- **Rows.** Easier to count and to explain; one long row passes.
- **Other thresholds.**

Recommendation: **lines, 41 and 61**, as settings you can change.

## 6. Must the steps that cannot be undone have been on your screen before Accept, at every level of care?

- **Whenever a step has no undo** (as drawn). `contract-irreversible`
- **Only at severe care**, as round 6 drew it.
- **Never: the confirm's red line is enough.**

Recommendation: **whenever a step has no undo**. A limited-care contract can still send something that cannot be
called back.

## 7. Is Accept two presses everywhere?

- **Yes: Accept, then the confirm with the recorded line** (as drawn). `contract-accept-confirm`, `phone-accept`
- **One press at the desk, the confirm on the phone only.**
- **One press everywhere**, as round 6 drew it.

Recommendation: **two everywhere**. And a notification never accepts, on either client.

Also on type: Inter's bold is drawn at 600, since 700 is heavy at 13 and 15. The mono has only 400 and 700 and keeps
700. If you would rather have one number, say which.

## 8. What happens to contracts that exist without a design?

- **Each becomes a design of one** when designs ship (recommended). One way to draw a contract.
- **They stay as they are**, drawn as round 6 draws them, until accepted or set aside. Two contract pages for a while.

Recommendation: **a design of one**, made by the migration, with no research, questions or ledger.

## 9. When what an epic waits for cannot release, may you start it anyway?

- **Yes, from its row, after a confirm** (as drawn): "Start it without pilot-push…" takes that start-after off.
  `design-epic-gaps`, `successor-set-aside`
- **No.** The only ways on are to reopen or rerun the predecessor, or to set the waiting one aside.

Recommendation: **yes**. The order was a judgement about what depends on what, and you are the one who can say it no
longer holds.

## 10. Does the phone get the map of the start order?

- **No: the rows, in start order, each naming what it starts after** (as drawn).
- **Yes, drawn top to bottom.** Three contracts in one wave do not fit 412 wide without shrinking the words.

Recommendation: **no**.
