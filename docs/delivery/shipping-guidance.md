# Release guidance

[Shipping](shipping.md) · Running behavior, 25 December 2026. The design is in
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
recognizes are masked, and a file that is not text keeps only its Git identity.

## For the Shipper

The brief names the documents. Part `guidance` has the texts, with their commits, blobs and reasons:

| `id` | Answer |
|---|---|
| none | Every selection of the Releases in scope, without texts |
| `CANDIDATE` | The selection in force. `newer` lists the documents that a refresh would change now. |
| `CANDIDATE/PATH` | One document |
| `CANDIDATE/guidance-1` | An earlier selection |

```json
{"refreshGuidance":{"reason":"Main replaced the trigger","reassess":["/srv/everyone/app"]}}
{"refreshGuidance":{"path":"docs/deploy.md","use":"branch","reason":"The new workflow is on this branch"}}
{"refreshGuidance":{"path":"docs/deploy.md","text":"Dispatch blue, then green.","reason":"Both edits apply"}}
{"refreshGuidance":{"path":"RELEASE.md","reason":"It covers the announcement"}}
```

- A refresh compares again and adds a selection. If nothing changed, the one in force stays.
- `path` with `use` or `text` decides about one document. `path` alone adds a tracked file. A decision holds while both
  versions stay what they were.
- `reassess` names pending destinations that the change affects. Nothing is written there until the Shipper publishes
  to it again. Other destinations go on, and a destination with a confirmed receipt is refused.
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
| `Release.reassessing` | Destinations that `permit` refuses until `publish` names them |

Texts are stored once per digest beside the outputs of the record that carries out the Release. Members of a shared
Release have the same selections and read the texts from there.

## Limits

- Nothing watches the source revisions. `newer` shows a change when somebody inspects, and no Shipper is started for it.
- If the policy's `base` names a branch, any commit there, prose included, still moves the base of an unshipped Release.
  It then needs a new [combination](shipping.md#combinations) and its acceptance.
- A Release that is withdrawn before it wrote anything takes its selections with it. The next one selects again.
- If the revisions cannot be read, the Release goes on without guidance, and the history says so.

## Evidence

| Journey | Test |
|---|---|
| Director setup | `TestConversationGuide`, with a scripted peer. It shows that the tools suffice and that nothing runs. It does not measure whether a model finds the hidden migration. |
| Fresh Shipper | `TestShippingGuidanceHandoff`, on a second host |
| Guide selection | `TestSelectPerDocument`, `TestDecisionCoversItsVersions`, `TestReconciledGuidanceIsKept` |
| Policy and permission | `TestGuidanceGrantsNothing`, `TestGrantExpiresInTheQueue`, `TestHoldAfterIntent` |
