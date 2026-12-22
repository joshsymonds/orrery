# Correcting a delivered combination

22 December 2026 · [Delivery rebuild C2](../../plans/delivery-rebuild.md) · base `fb5d0fb34`

Run the comparison on a clean checkout in the Linux development environment. The launcher uses private PostgreSQL, controllers, owner clients, processes, Git origins and scripted model responses. `ORRERY_JOURNEY_OUTPUT` selects a parent for the private reports. Use the individual case command to isolate one failure.

```sh
scripts/test-journeys prove delivery-fulfillment
scripts/test-journeys case delivery-citations
just preflight fb5d0fb34
```

## What can be cited

`delivery-citations` uses two independently reviewed Changes shipped together at the same commit. The Director reads the snapshot before assessment, then collects four fulfillment measurements. It offers the older snapshot with current citations, another Change's run, the same run twice and only one of two required runs. Each decision must fail for its own reason. Read back the state, Plan, agreement version and pending sequence after each attempt. Only then submit the complete judgment. Retrieve the filed record by snapshot through the owner API and compare authority, released revisions, evidence and verdicts with the current record.

The four refusal probes add eleven commands to `commission-grouped`. Three read the summary and claims. Each refusal takes one decision and one status read. The private observer originally accepted duplicate citations. The controls at `c4b57edb4` and `d2768d12c` also distinguish multiple witnesses for one measurement from ambiguous specifications and require the saved judgment itself.

## Evidence under a changed peer

`3a6ddf65f` reproduces a store defect with an explicit peer source on a measurement made outside a delivery snapshot. Changing that peer's revision demoted the observation from joint to local and left it citable. The ordinary project reporter supplies peer identities at fulfillment, where the snapshot already protects the combination. This is a store input test. It does not establish that the reporter emitted the problematic input during the provider trial.

Fable identified a second ambiguity. A manifest can resolve a source by digest without identifying which revision of a named peer was used. `6ad45789c` reproduced credit for that source. `77e6cc7e3` checks every named peer, including partial combinations. A differing revision or a digest without the peer's revision prevents citation. The rest of the existing manifest, applicability and judgment checks still apply.

`TestDeliveryProofCorrectedPeer` uses a PostgreSQL fixture to change a released revision within one Plan. Only the store test simulates the revision change in the database. File a successful judgment on two observations first. Changing the receiver must clear both verdicts, refuse the old snapshot and preserve the first judgment by snapshot. The corrected receiver supplies a new observation. Its producer's local pre-delivery observation still counts when it has no peer input, for three observations total. A named peer that changed, or a measurement bound to the earlier delivery snapshot, needs one more observation, for four total. Both positive and negative citations of the stale run are refused. Count the observation records before and after correction.

A new Plan changes the authority of the combination. Earlier proof-graph records stay with that Plan. The same-Plan controls do not authorize copying observations between Plans. Legacy after-release results identify the individual release. The Director still has to inspect the combination under [each Change's pinned requirements](../../designs.md).

