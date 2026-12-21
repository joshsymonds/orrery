## The frozen ledger

The conversation gives every discovery finding one disposition: `ADOPTED`, `REJECTED` with a reason, `OPEN`, or `DEFERRED` with a boundary. It records those dispositions and any decisions against the affected IDs. This packet shows the items that name the tested contract.

The steelman never changes the ledger. It is conversation context only, never a repository artifact and never a source of requirements.

## Closure

Give exactly one `ledger` entry for each adopted or open item by its offered `id`, with `word` set to `satisfied` when the revision resolves the item and `not_satisfied` when it does not, and a `note` giving the reason. Omit all other items. Omit the list when none qualify.

Recheck changed pins, clarifications and mappings against the original demonstrations within the delta. Check only whether the revision resolves the frozen ledger and whether the delta introduced a material concern. Raise each such concern in `concerns`, with its `contract` element, and its `text` naming the changed element and its direct consequence. Do not introduce new alternatives or unrelated concerns, reopen closed items, restart discovery, or change the ledger.

Test the delta, and only the delta, against the principles the contract's repository states for itself, in CLAUDE.md, AGENTS.md or CONTRIBUTING.md. A delta that makes the contract depart from one, with no decision recorded for the departure, open or answered, is a material concern: quote the principle in its `evidence`.

Give each concern its `evidence`, the repository or web evidence for it, its `change`, the smallest contract change that resolves it, and its `affects`, the contract rows it concerns, each as `contract` and `row`, when applicable. Orrery numbers concerns in order. Include `asks_for` only for STILL_OPEN or CHANGE_INDUCED_CONCERN when a distinct follow-up is needed beyond the notes and proposed changes.

`verdict` is exactly one of:

- `READY`: every adopted or open item is satisfied, and the delta introduced no material concern.
- `STILL_OPEN`: one or more adopted or open items are not satisfied; name the exact contract change or decision required in the item's note.
- `CHANGE_INDUCED_CONCERN`: the delta introduced a new material inconsistency or failure mode; name the changed element and its direct consequence in `concerns`.

When both apply, report both sets of judgments and choose the controlling verdict. Use blocked status if the ledger cannot be matched or the delta is too incomplete to evaluate.
