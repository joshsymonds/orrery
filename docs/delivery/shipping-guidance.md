# Release guidance

[Shipping](shipping.md) · Running behavior, 26 December 2026. The design is in
[Which instructions travel with a Release](project-publishers.md#which-instructions-travel-with-a-release).

A project can explain its own delivery in `.orrery/delivery.md`. When a Release gets its first Shipper, Orrery selects
the instructions that apply and records them on the Release. Every later Shipper continues from that record, on any host.
**Guidance is context. It grants nothing.** The [policy](shipping.md#the-policy-file), grants, holds, approvals and
checks are read where they always were, and `.orrery/shipping.json` is never guidance, even if a guide links to it.

## What is selected

The guide and each file it links to are compared by themselves, on the integration branch and the revision being shipped,
since their common base. A shared Release uses the assembled revision. A linked file adds no further links.

| Since the common base | `source` |
|---|---|
| Neither or both have the same content | `both` |
| Only the integration branch changed it | `main` |
| Only the shipped revision changed or introduced it | `branch` |
| Both changed it, differently | `undecided`, with both texts, until the Shipper decides |
| The Shipper wrote its own words | `reconciled` |
| Neither tracks it | `missing` |

The age of a commit decides nothing, and an unrelated commit changes nothing. The integration branch is the policy's
`base`, or else the default branch of `origin`, `main` or `master`. Of a local branch and its remote-tracking branch, the
one that contains the other counts, and the published one if they diverged. Orrery does not fetch. Credentials that it
recognizes are masked, and a file that is not text keeps only its Git identity. For a source over 64 KiB the selection gives its size and blob ID without reading its contents.
Keep the guide that links to other files within this size so Orrery can follow its links. A guide preview lists
linked sources even when their texts would exceed 64 KiB. Name a linked file explicitly to request its text.

## For the Shipper

The brief names the documents. Part `guidance` has the texts, with their commits, blobs and reasons:

| `id` | Answer |
|---|---|
| none | Every selection of the Releases in scope, without texts |
| `CANDIDATE` | The selection in force. `newer` lists the documents that a refresh would change now. |
| `CANDIDATE/PATH` | One document |
| `CANDIDATE/guidance-1` | An earlier selection |
| `CANDIDATE/guidance-1/PATH` | One document of that selection |

A selection of several documents previews up to 64 KiB of text in total. The remaining entries keep their
sources and digests. Request one path for its stored text, including after the branches have moved.

```json
{"refreshGuidance":{"reason":"Main replaced the trigger","reassess":["/srv/everyone/app"]}}
{"refreshGuidance":{"reason":"The dispatch takes the same input","resume":["service:api"]}}
{"refreshGuidance":{"path":"docs/deploy.md","use":"branch","reason":"The new workflow is on this branch"}}
{"refreshGuidance":{"path":"docs/deploy.md","text":"Dispatch blue, then green.","reason":"Both edits apply"}}
{"refreshGuidance":{"path":"RELEASE.md","reason":"It covers the announcement"}}
```

- A refresh compares again and adds a selection. If nothing changed, the one in force stays.
- `path` with `use` or `text` decides about one document. `path` alone adds a tracked file. A decision holds while both
  versions stay what they were.
- `reassess` names what the change affects: destinations, and resources such as `service:api` that a pending
  [guarded operation](guarded-operations.md) changes or that the audience needs. Nothing is written there until the
  Shipper decides. An operation waits as a whole if any of its resources is named. Other work goes on, and what already
  has its receipt is refused. The pause outlasts restarts, permissions and the Shipper.
- The Shipper decides in one of three ways. It publishes to the file destination again. It proposes a new transition for
  the resource, with `replaces` if one is pending. Or it names the resource in `resume`, and the pending operation goes on
  as it was planned. To repeat a proposal is no decision. Holds, permissions, windows and claims apply as before.
- `resume` is refused if the instructions changed once more. Refresh without it and read them first.
- If a Shipper ends and leaves an operation paused, the owner gets an incident that offers another Shipper. This holds
  after everything owed was published too.
- A refresh starts no Review and changes no Candidate, receipt or Observation.

## For the owner and a Director

A project can be explored without a Design or a policy. `orrery delivery guide` answers the owner, and the tool
`delivery_guide` a conversation or a commissioned Director.

```sh
echo '{"repository":"/srv/src/app","revision":"feature"}' | orrery delivery guide
jq -Rs '{repository:"/srv/src/app",proposal:.}' guide.md | orrery delivery guide | jq -r .proposal.patch
```

The first call shows what a Release of `feature` would get. `include` adds other tracked files, such as workflows and the
scripts they start. With `proposal`, the complete text of a guide, the answer has a patch against the integration branch
and lists links that name nothing tracked. Somebody with write access applies it. Neither call writes, fetches or starts
anything. The [setup skill](../../skills/orrery-delivery-setup/SKILL.md) says how to investigate.

## For other parts of the controller

| Call | Use |
|---|---|
| `Controller.planGuidance` | Record the first selection on a Release. Launching any Shipper calls it. It does nothing if one exists. |
| `Controller.refreshGuidance` | The Shipper's action |
| `guidance.Select`, `guidance.Changed` | Compare revisions without a record |
| `Release.reassessing` | Destinations and resources that are paused. `permitStep` and `permitTransition` refuse them. `publish`, the first proposal of a transition that changes one, and `resume` end the pause. |
| `ReleaseGuidance.reassess`, `resume` | The decisions, each on the selection that it was made with |

Texts are stored once per digest beside the outputs of the record that made the selection, which `ReleaseGuidance.record`
names on a copy. Members of a shared Release read the texts from there, also in a Release of their own that takes over.

## Limits

- A pause recalls no command that was already handed over. Its result is still read.
- A pause does not hold a transition that `restores` or `reverses` another. One that is pending is refused in `reassess`,
  and can be replaced.
- Nothing watches the source revisions. `newer` shows a change when somebody inspects, and no Shipper is started for it.
- If the policy's `base` names a branch, any commit there, prose included, still moves the base of an unshipped Release.
  It then needs a new [combination](shipping.md#combinations) and its acceptance.
- A Release that is withdrawn before it wrote anything keeps its selections. The next Release of the same Candidate
  continues from them and does not select again, so its Shipper gets the instructions in force at the first selection.
  To take up a later change, the Shipper refreshes the guidance, which compares again and adds a selection.
- If the revisions cannot be read, the Release goes on without guidance, and the history says so.

## Evidence

| Journey | Test |
|---|---|
| Director setup | `TestConversationGuide`, with a scripted peer. It shows that the tools suffice and that nothing runs. It does not measure whether a model finds the hidden migration. |
| Fresh Shipper | `TestShippingGuidanceHandoff`, on a second host. For guarded operations `TestReassessmentHoldsAGuardedTrigger`, `TestReassessmentReplacesAGuardedTrigger`, `TestReassessmentHoldsAQueuedResource` and `TestReassessmentAfterThePermit`. |
| Guide selection | `TestSelectPerDocument`, `TestDecisionCoversItsVersions`, `TestReconciledGuidanceIsKept` |
| Policy and permission | `TestGuidanceGrantsNothing`, `TestGrantExpiresInTheQueue`, `TestHoldAfterIntent`, `TestResumeKeepsTheOtherChecks` |
