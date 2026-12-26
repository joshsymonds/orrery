# Plans and evidence of a Release

[Shipping](shipping.md) · [Target design](project-publishers.md) · Running behavior, 25 December 2026.

A Release that was published is not always one that works. A Shipper can record what the Release owes, how it gets
there and what would show success, and then judge those claims from observations. A routine install needs none of this:
the Shipper publishes and returns.

## What a Shipper records

| Action | What it does |
|---|---|
| `plan` | Puts a plan in force: the outcome, steps with every resource they change, claims, and the reason. |
| `assure` | Judges one claim `met`, `failed` or `unknown`, with an explanation and the IDs of observations. |
| `capture` | Runs a read-only probe and returns the observation to cite. |
| `wait` with `until` | Ends the step and continues at that time, in Unix milliseconds, if the event was not reported before. |

Every plan and every assessment stays on the Release. The last plan is in force. These rules hold:

- **A plan grants nothing.** Grants, holds, windows and approvals are read for each write as before.
- **A write waits for the claims that its step `requires`.** The Shipper can still start and investigate. Putting back
  earlier software waits for no claim. When several steps change one resource, an operation names its `step`, so that a
  first share can run before the claim that only it can show. A write that names none, as a file write, waits for all.
- **`met` needs an observed result** or the owner's report. A role's own account is not enough. A probe that never ran
  shows nothing.
- **A failure counts until newer evidence answers it.** A new plan can leave the claim out, but the Release still shows
  it. It cannot drop the requirement that holds a resource back. A changed criterion gets its own claim ID.
- **`met` stays with the publication that showed it.** The next Release of the same Candidate keeps the assessments of an
  earlier one of its own. From a shared Release, or one that was taken back, it keeps only failures.
- **A new plan changes no receipt.** A Release that is withdrawn before it wrote leaves its plans to the next Release of
  the same Candidate.
- **A timed wait keeps its time** through a restart and ends once. A Delivered Design has no such wake.

## Four separate facts

Part `assurance` with a Candidate ID shows the plan in force, each claim with its evidence and any earlier contrary
judgement, why each step may not run now, the state of each resource, open waits, and what went wrong with other Releases
that open Designs of the repository hold. A Shipper, a Director and the owner can read it.

| Fact | Established by |
|---|---|
| Released | A confirmed effect at every destination |
| Health | The checks of the shipping policy |
| Assurance | The Shipper's judgement of its claims |
| Delivered | The Director's decision |

A failed or unknown claim does not undo Released. The Director reads it in the brief and must account for that Release to
fulfill the Design. Members of a shared Release read the same claims, and each Director hears when they change.

## Where dispatch and discovery join

These are the points that other parts of this Design use:

- **A [guarded operation](guarded-operations.md)** waits until the claims of its step are met. This is asked before the
  intent is recorded and again right before the trigger. Part `assurance` asks the same gates for each step and resource.
- **The file publisher** asks `delivery.Controller.permitStep` for each write.
- **`capture` is for observation.** Its brief says so, and nothing in Orrery can tell a probe from a trigger. A project
  that holds credentials on the host must keep them out of the reach of `capture`.
- **Prior failures** are a reading of other Releases, with the last effect and the observations that show it. They are not
  incident records.

Rules: `assurance.Plan`, `assurance.Assess`, `assurance.AwaitedBy`. Journeys: `TestShippingAssurance`,
`TestShipperReadsEveryHeldEffect`, `TestShorterPlanKeepsItsFailures`, `TestShipperPromotesOnlyHealthy`, `TestOperationWaitsForItsOwnStep`.
