# Command accounting for Warden

Local accounting implementation. This can ship independently of [verification sharing](verification-work.md) and [remote execution](remote-execution.md). This document grants no deployment, spending or monitoring privileges.

## First delivery

Use the existing attempt ledger and holder readings for [command results and time windows](../contract.md). Filter by authorized subscription before aggregating. The fleet view stays with Warden. The report ranks attempts by CPU and shows measurement coverage. Preserve gaps across samples and retries. Test with shared commands, fenced subscribers, failure, restart and discontinuous counters.

Leave interval splitting, additional network and GPU instrumentation, and broader owner access for later. Current terminal measurements cannot support exact partial-window attribution. Validate scope overhead and compare against a disposable workload before rollout.

## Question to answer

What consumed Vermissian's resources in the last hour, which callers benefited, and how did the cost compare with the estimate Warden saw?

## Start with one locally executed command

1. Trace a real submission through the existing request, grant, attempt, holder and terminal record. Extend the existing CommandMetrics and FleetFeedback paths. Keep a physical attempt as the unit of charge, even with many verification consumers. Keep queue, grant-held and execution intervals separate. Record the estimate as submitted, the actual placement and the reason for termination.
2. Use the existing holder scope for the process tree. Record elapsed wall time, CPU seconds, average busy cores, peak resident memory where available, cgroup memory peak with its actual semantics, and per-device block reads and writes. Capture final counters before teardown. Account for failed, interrupted and retried attempts separately. Identify resets and missing samples explicitly.
3. Add network RX/TX bytes only where attributable to that scope with existing authority. Check for helper traffic and namespace boundaries. Attribute GPU busy time and peak VRAM by process and device where supported. Distinguish device count from utilization. Never assign host totals to a job. Keep units, source, sample interval and missing dimensions visible. No packet contents or secret-bearing argv.
4. Show the owner time-window totals and top consumers. Use interval deltas for work spanning the window and mark incomplete coverage. Peaks are not additive. Give Warden compact estimate errors and a drill-down by attempt. Keep placement and responses to pressure with Warden.

## Proof and rollout

Begin with deterministic counter fixtures covering zero versus unavailable, overlapping jobs, reset, child exit, loss, restart and one execution shared by two callers. Check one real disposable local workload against independent scope readings. Check the last-hour report with a run crossing each boundary. Verify observer overhead and controller responsiveness before enabling more collection. Disable the new collection independently if it disturbs work. Retain historical records and the existing admission path.

Ship local accounting and the owner report first. Missing device or network telemetry must not block accurate CPU, memory and disk reporting. Escalate any new privilege requirement separately.
