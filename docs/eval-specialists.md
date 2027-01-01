# Isolated Discovery specialists

In a [native campaign](eval.md#plan-offline), give each specialist its own variant.
For example, compare two profiles on rigidity using this `Variants` value.

```json
[
  {"Agent":"eval-a","Harness":"muse","Model":"model-a","Effort":"high","Pipeline":"specialist-rigidity"},
  {"Agent":"eval-b","Harness":"muse","Model":"model-b","Effort":"high","Pipeline":"specialist-rigidity"}
]
```

Use exactly `specialist-conformance`, `specialist-rigidity`, `specialist-controls`,
`specialist-performance` or `specialist-parsimony`. Each uses the corresponding
`Input.Specialists` prompt and read-only scope from `five`. A missing or blank
selected prompt fails planning. The other four prompts are optional for this variant.
Run `vada eval plan --config "$config"` to check the budget. Each variant uses one
step per selected Discovery packet per repeat. Two variants on three packets with
two repeats need 12 steps.

Include all sibling packets in the corpus. Complete selections pool by Candidate,
profile, pipeline and repeat. A failed sibling keeps the group from grading.
Partial selections stay separate under `specialist-<axis>-packet`. Blind exports
use the neutral brief. Check free text for identifying details before sharing.

Compare the same specialty on identical cases and repeats. The pipeline identifies
the assignment. Findings can concern other axes, and overall recall includes other
opportunities. Use the assigned axis's metrics for specialty comparisons.
Historical Discovery remains a five-worker comparison. These trials cover Discovery
only and cannot establish Materiality, correction or Closure quality.
