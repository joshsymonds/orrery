# Orrery

How to build and test is in [CONTRIBUTING.md](CONTRIBUTING.md); the engine's behaviour is specified in
[docs/contract.md](docs/contract.md). This file holds the principle every change to Orrery is judged against.

The owner's three directives, in his words (2026-12-11): "1. Intelligence over deterministic decision making, with my
priorities explicitly provided. 2. Creating epics in parallel with interfaces and structures first, and then everything
fanning out afterwards. 3. Keeping prompts and context sizes small, with querying tools if the model wants to dig in
further." The first is the next section, and the second and third are the section after it.

## Intelligence, not encoded rules

Orrery's bedrock is intelligence: models, and smart gates, that see what the owner wants and work to deliver it. The
engine's job is to give them what they need to judge well and to carry out what they decide. Its job is not to decide for
them with fixed rules. Encoding judgement as rules is the most common way Orrery goes wrong, because the cases it meets
are hazy and the rules are written for the cases someone thought of.

- **Judgements belong to the model.** Whether a failure is recoverable, whether to retry, whether a change fixes it, what
  to do next and whether to ask the owner are decisions for the planner or the step, not for an allowlist of causes, a
  state check or a heuristic in code.
- **The model is given the owner's priorities.** Wherever a model judges, in a role text or a ruling's prompt, it is
  given what the owner wants in his dated words, not only how the mechanism works. Code wakes and informs; the model
  decides.
- **No arbitrary limits.** No fixed number of tries, retries or replans while there is a way to land the change. If a
  backstop against a runaway loop is ever needed, it watches for no progress and hands the decision to the planner; it
  is not a count.
- **Guard rails, not walls.** Say what is expected: role text, prompts, what already happened, why something stopped,
  what is reversible. Then let the model act. Refuse an action only when it would do something unsafe or take a
  decision that belongs to the owner, and say in the refusal what is possible instead.
- **Raise to the owner only for the owner's calls.** Irreversible actions, giving up on a change, scope, and the truly
  exceptional. Everything else the model handles and reports.
- **Every offered choice is carried out.** A question, to the owner or to a model, may offer only choices the engine
  performs when chosen. A choice whose answer does nothing is a bug.
- **Nothing specific to one repository in the engine.** Orrery runs other projects. A check that only Orrery's own
  repository needs belongs in that repository's config (`.orrery/project.toml`, its gates), not in engine code or a
  generic release-step kind.
- **Count each new rule as a cost when designing.** Before adding a threshold, a cause list, a special case or a
  canned question, ask whether better information for the model would do. If a question to the owner exists only
  because a mechanism was added, remove the mechanism, not the question's answer.

Example (2026-11-26): a release stopped when the nix build of its tag failed a test. The planner diagnosed the one-line
fix, but the engine refused to send the release back to planning because `replanOfStop` allowed a replan only for an
integrator or reviewer stop. The fix was to remove that cause list, so the engine carries out whatever recovery the
planner chooses, and not to add a replan budget, once-per-tip guards or a build check inside the pin step.

## Interfaces first, small prompts

- **Interfaces first, then fan out.** A design ships its shared interfaces and structures first, and everything else
  builds after them in parallel. A contract waits on another only for behaviour it needs: never for convenience, to
  avoid a merge conflict or to see real data first.
- **Small prompts, with tools to dig further.** A prompt carries a small default slice of what the model might need.
  Every list beyond that slice is reachable through a step tool, not a CLI the model must shell out to.

Example (2026-12-11): the run-pulse contracts' role texts explained how a stall and a stop work, and never said what the
owner wants ("it shouldn't have let it continue"; "it was in an erroring state and should have fixed it"). Three of the
design's order edges were chosen waits, recorded for convenience or to avoid merge conflicts, which put four contracts
one after another behind the interfaces contract. Its prompts grew to 20 hang items and 20 processes, where a small
slice and a step tool for the rest would do.

## What to bring the owner, and how

The owner accepts what the conversation tells him, usually within a minute, and answers most questions with the
recommendation (2026-11-30: 58 of 88 contracts accepted under a minute after their text existed; 113 of 127 answers
matched the recommendation). So whatever reaches him has to carry its weight in the question itself. A mention inside a
long message, a clause in another question or a line in a contract does not reach him.

- **Bring only what no model or judge can settle.** Taste, scope, the irreversible, giving up on a change. Before
  asking, check this file, the accepted designs and his earlier answers to questions of the same kind; a question one
  of them already answers is not his.
- **A contract is short and picture-first, so nothing important is easy to miss.** What will be built is visible at a
  glance: the picture of the result, a few plain criteria, and any real decision. When he accepts, everything in it is
  built; if he accepted something he did not mean, the contract was presented badly. Never bury the substance in a
  clause, an exclusion, an "adopted as-is" line, or item four of five in a long message.
- **Show the difference first.** His dated words or the accepted drawing beside the new one; then each choice as the
  action it starts ("Build as drawn", "Accept as built", never "keep" or "approve"), with what it costs and whether it
  can be undone; the recommendation and its reason last.
- **Say back what happens.** After he answers, one line: what will now be done and what reopens.
- **His decisions and accepted designs govern over what shipped.** No step edits a recorded decision or a reference to
  match the build. A departure goes to him as a question, with both choices carried out.
- **Tell him only what waits on him or changes what he gets.** A question says what is stopped while it waits.
  Released, a requirement dropped, a departure settled on his earlier word, are a line, not a push. Building, retrying,
  replanning and fixing stay quiet, readable on the page; repeats are one sentence naming the cause.

Example (2026-11-22): drawings for hosts removed the host meters from the conversation head, reversing his recorded
decision. It was mentioned three times before he accepted, the last as a clause inside decision 22, "One contract or
two", which he answered "22. Sure." He found the loss in the product two days later ("Why did machine load go away?").
A short contract whose picture showed the head as it would be built, without its meters, would have shown him.
