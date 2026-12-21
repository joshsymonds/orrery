# 0007 · Defer broader Warden allocations

17 December 2026 · Deferred · [Decision index and source](README.md)

The discussion considered letting Warden authorize resources for a coherent assignment covering several commands. This might reduce repeated scheduling decisions. It also raises questions about new child workloads, host placement, changes in contention and when authority ends.

Keep current admission, budgets, holds, placement and accounting. First remove duplicate physical work and measure what remains. Separate time in admission from queueing, execution, evidence collection and reviewer waits. Count a shared Warden decision once and retain its links to all affected work.

Revisit if repeated admission for distinct necessary work still materially delays delivery. A proposal should explain how scope, revocation, recovery and accounting work across hosts before any authority changes.

## 20 December 2026 · Scoped amendment

Owner, after the [provider timing investigation](../research/2026-12-20/provider-gates.md),
“Fix all of these.” Ten writer commands took more time awaiting launch than
executing. Warden approved all ten. The long wait before the writer had a
different cause in planning and baseline work.

Allow Warden to cover one finite, ordered sequence of fully specified writer
commands on the originating member. Warden chooses the duration. Every command
still needs a separate submission, live authority and capacity check, and its
own accounted grant. A restart forgets unused approvals. Broader allocations,
open-ended command families and portable grants remain deferred.
