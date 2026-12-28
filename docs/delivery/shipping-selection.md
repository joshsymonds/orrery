# Shipping selection

**Library behavior · 25 December 2026.** `internal/delivery/selection` says which accepted work should ship next to
one destination of one repository, when, and why. It is a pure Go package. It reads records, returns a decision and
writes nothing. The [shipping controller](shipping.md) keeps its state, calls it for each target and checks it again
before each write. Assembly, acceptance of the assembly and the external effect belong to the controller.

A decision covers membership and timing. **It is never authority to publish and never acceptance of a combination.**

## Calling it

| Call | Use |
|---|---|
| `selection.Decide` | Project the queue, keep or freeze the batch, and return a `Decision` and the next `State`. |
| `selection.Check` | Say whether the rules let some work write to one destination now, for a publication or a rollback. |
| `selection.Validate` | Check timing again immediately before each external effect. A refusal is a `selection.RefusedError`. |
| `selection.Finish` | End the frozen batch as `released` or `dissolved`. |

For each target the caller:

1. Loads its `State`, every Design that may share the target with full history, and the current policy, instructions,
   grants and relations. Include closed Designs while other work depends on what they published.
2. Calls `Decide`, and commits the returned `State` before acting. Serialize this per target. The same input gives the
   same answer, so a crash before the commit loses nothing.
3. Sets a timer for `Wake` when it is set. A zero `Wake` means only a new record can change the decision. Call `Decide`
   again after any relevant record changes.
4. On `proceed`, establishes acceptance of the exact assembly and its own authorization, calls `Validate` with current
   records, and then acts. Pass the base the assembly was accepted on and the base just read back.
5. Calls `Finish` once the outcome is established. A batch whose Designs all hold confirmed receipts for the target
   ends without it.

`State` survives a JSON round trip. It holds the first readiness and fixed deadline of each revision, the frozen batch,
the batch counter and the Changes shipped. `Met` adds required Changes that shipped where these records do not show it,
such as from a closed Design or to other destinations. Use the repository path exactly as the agreements spell it.

## Ready and Coming

A retained Candidate keeps the latest Review of its original generation. Each constituent Change must still
point to that Candidate. Review approval records acceptance immediately. The controller can then
start the current project's local release checks. A pending or failed local check keeps the Candidate out of
**Ready** without changing the Review conclusion.

**Ready** is work in publication scope whose current Candidate has an accepting Review and passing local release
checks. Entries are ordered by first readiness. An entry can still have blockers. **Coming** is other work on its way to
the target, with what it lacks. An arrival is uncertain unless a relation gives a time that has not passed.

| Blocker | What removes it |
|---|---|
| `work`, `review`, `check` | Engineering, a favorable Review or a passing check |
| `agreement` | Assessment or retention under the current agreement, or the Change's current Candidate |
| `scope` | A Candidate without Changes agreed only through acceptance |
| `execution` | Resuming the Design |
| `authority` | A current grant for this destination |
| `publisher` | A publisher in the project's policy |
| `hold`, `window` | Time, or the owner |
| `dependency`, `conflict`, `limit` | The required work, a corrected Candidate or a higher limit |
| `member`, `base` | Dissolving the batch, or accepting a new assembly |

When several Designs accepted the same commit, unblocked entries merge and count once against the limit. If one of the
Designs is blocked, its entry stays separate and does not stop the others. Only identical commits merge. A commit that
contains another is not detected, because the package does not read Git.

`Obligations` lists what every open Design of the repository still owes at any destination: acceptance, release or the
Director's fulfillment. An acceptance-only Change is never queued for publication. No batch settles fulfillment.

## Judgements it is given

Selection infers no relationship. A responsible role names each one with a source, and the caller passes it in.

| Relation | Effect |
|---|---|
| `requires` | Ships in the same batch as the other Change or after it. Never times out. Record both directions for work that must ship together. |
| `companion` | May wait for the other Change until its own deadline. |
| `conflicts` | The two never share a batch. |

A companion holds work back only while it can still arrive in time. The wait ends at once if the companion's Design is
paused or closed, if it is not bound for this target, if it is expected after the deadline, if it conflicts or if the
batch has no room. `Companions` explains each answer.

## Policy and instructions

A `selection.Policy` has a version and a scope of a repository, a destination or both. The most specific one applies
whole. It sets the publisher, the longest wait in seconds, the batch limit and the daily windows with their time zone.
The tightest effective limit among the entries applies after owner instructions. The presence of interface checks
has no bearing on batch size. Without a policy the defaults are no wait, unlimited batches and open hours.
Publication still needs a publisher or an effective delivery mandate.

A `selection.Instruction` is an owner's instruction, scoped to a repository, destination, Design or Change and to a
time range. For each setting the most specific scope wins, then the latest. Every hold in force applies. **An
instruction without a reference to the owner's authority can only hold work.** Its other settings are listed as
ignored. `ignoreWindows` is the exception for shipping outside the windows. `Rules` names the source of each setting.

A `selection.Grant` can narrow or add authority with an expiry. The latest applicable grant replaces what the Design's
own record grants, so an expired one blocks even if the agreement still names the destination.

## How a batch is chosen

1. Work with a blocker is set aside. So is work whose requirements cannot all ship together.
2. The first group is the one that may ship soonest, then the oldest. With a target-wide window this is the oldest.
3. If a plausible companion is named for that group, the target waits until the group's deadline. Younger work waits
   with it, for no longer than that. Otherwise nothing waits, and a lone Candidate freezes immediately.
4. The group's companions join, then other eligible work by age, within the limit. Work joins only if it does not
   delay the first group. Work still waiting for its own companion stays out.
5. Membership freezes. Later arrivals go to the next batch.

The deadline is first readiness plus the wait in force when the work was first seen ready. It can move earlier and never
later, including after a restart, a repeated check, a new policy or a longer instruction. Use a hold to delay work.

A batch can freeze while the window is closed. The action is then `scheduled` and `Wake` is the next time that every
window, hold and grant permits the whole batch. A target has one frozen batch at a time. The controller keeps the
frozen batch of work that it sets aside, and gives it back later. An urgent exception for other work needs the scheduled
batch to be dissolved first.

A member that is superseded, withdrawn or found to conflict blocks its batch. Record the conflict or hold **before**
dissolving, or the next decision selects the same batch again. Dissolved members keep their first readiness.

## Evidence

Run `scripts/in-devenv -c 'go test -count=1 ./internal/delivery/selection'`. The tests use only the exported API and a
fake time. They save the state as JSON between calls, so every decision follows a restart. Journeys 1, 2 and 4 publish
to a disposable local file.

| Journey | Test | Shown here | Left to the combined journeys |
|---|---|---|---|
| 1 | TestJourneySingleton | Immediate selection, one installation, no second selection | Zero builds and reviews by the controller, health evidence |
| 2 | TestJourneyCompanion | Late companion joins, both freeze, a third cannot | Acceptance of the assembly, one Release linked to both Designs |
| 3 | TestJourneyStalledCompanion | Original deadline across restarts, next opening, each blocked effect | Real timers and process restarts |
| 4 | TestJourneyMovedBase | Stale base refused, conflict recorded, unrelated work ships, correction needs acceptance | Routing the conflict to one Engineer |
