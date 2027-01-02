# Daybreak in Vada eval

For defensive controls conformance, add this variant to a [private evaluation campaign](eval.md#set-up-a-private-run).

```json
{"Agent":"","Harness":"codex","Model":"gpt-6-sol+daybreak","Effort":"high","Pipeline":"specialist-controls"}
```

Select cases whose controls prompt asks only whether the snapshot meets specified protective guarantees. For example, check that a formatter always replaces restricted values with the agreed placeholder. Use `vada eval plan --config "$config"` to check the selection offline.

Keep `Agent` empty and pin the effort. Eval checks the exact [explicit selector](engine-protocol.md#step_start) in the controller’s Codex catalog. Named roles and routing aliases cannot enable it. Keep the dedicated controller’s role file, routing policy and separate worker registration in place. A named candidate still needs its own matching `eval-` role.

The trial route is `<host>/codex/gpt-6-sol+daybreak`. Eval expects the controller’s inline agent `vada-codex` and the full selector on step rows, including during recovery. The campaign fingerprint binds the selection and effort. Resume also checks controller policy and skips recorded attempts. Catalog presence does not establish account access. A refused submission retains the failure reason without retry or fallback to plain Sol.
