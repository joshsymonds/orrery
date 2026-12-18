# 0005 · Delegate work within an accountable Task

17 December 2026 · Proposed · [Decision index and source](README.md)

> How is D not just B? Or what is the difference here?

The discussion compared parallel implementation after shared interfaces (B) with a frontier lead directing implementation (D). They can coexist. Decomposition determines which work can run independently. Supervision determines who resolves ambiguity. Choose these separately.

## Proposal

Let a Task owner delegate a bounded investigation, scenario or patch without commissioning another independently integrated Task for every contribution. Give each assignment a clear interface, allowed work, relevant references and return expectations. Preserve attribution, workspace isolation, admission, authorization and cost records. The Task owner remains responsible for integrating the result and meeting every check.

For example, one engineer could establish an adapter interface, failing conformance examples and a working reference. Other engineers could implement adapters concurrently, write local tests first and return patches. Independent review challenges interactions across adapters. For a scheduler race, diagnosis and implementation may be best kept together.

## Decision needed

Every handoff can consume more time than it saves. Independent Tasks remain useful when work needs its own integration boundary or recovery. Try [comparing engineering strategies](0008-engineer-selection.md) before creating a new execution primitive. Prefer an existing Task when the lighter arrangement offers no measured advantage.
