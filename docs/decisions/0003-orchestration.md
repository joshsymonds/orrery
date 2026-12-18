# 0003 · Keep the agreement outside the agent's context

17 December 2026 · Agreed direction · [Decision index and source](README.md)

> Too, the Director will churn on its own context and get fixated on its own things. It will forget the contract and its plan.

## Decision

The Director owns the conversation, owner intent and combined fulfillment. The Planner reasons about the whole Plan, interfaces, dependencies, cost and elapsed time. A fresh Orchestrator can lead a Change, organize Tasks, review surprises and choose recovery. The Engineer owns a bounded assignment.

A long-lived conversation can drift. A fresh agent can also repeat old work if the handoff loses decisions. Give each invocation the reason it was called, the owner's relevant priorities, the effective agreement and Plan revisions, a brief account of progress and pointers to decisions, attempts, evidence and open questions. Keep the original agreement accessible for cumulative comparison.

## Consequences

Wake intelligence for a decision. Ordinary successful progress can advance through recorded state. If an approach stalls, show what changed and what was already tried so the responsible agent can reconsider. Avoid retry counts or automatic model promotion. Build shared interfaces first and overlap independent work.

Route material changes to acceptance or scope, irreversible choices and giving up to the owner. State what waits, show the difference and explain the available actions. Record the decision and the work it reopens.

These responsibilities can be combined for small work. Splitting one decision into several sessions is worthwhile only when it improves independence, focus or delivery. Measure context costs and actual cache reads before changing that balance.
