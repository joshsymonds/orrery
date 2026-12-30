# Vada

Vada is a harness for coding-agent sessions: session controls, provider and model integration, conversations, the
terminal, web, Android and desktop frontends, and a standalone MCP server. Conversations can start independent steps
through the step tools. It ships two binaries, `vada` and `vadad`.

How to build and test is in [CONTRIBUTING.md](CONTRIBUTING.md). The behaviour is specified in
[docs/reference.md](docs/reference.md), and [docs/architecture.md](docs/architecture.md) explains the processes and what
they share. Use `just preflight [BASE]` to catch formatting, lint and architecture issues together before submitting
edits. Pass the commit you started from as BASE. Keep mandatory checks intact.

## Software delivery design

[Software delivery](docs/delivery.md) is the agreed target, separate from the running harness. Read it before designing
or implementing delivery. Follow the linked state, communication and evidence specifications for the boundary you change.
Use Design, Blueprint, Change, Assignment, Candidate, Review, Release, Observation and Finding consistently. One Engineer
owns a Change and can implement directly or delegate to Implementers. Keep the agreement, status and knowledge durable;
keep model contexts replaceable. Record facts once, leave significance to the responsible model, and require a consumer
for every structured return field. Released records publication. Delivered ends the Design's mandate, including wakes.

## Verification

Deploy Vada as soon as required local checks pass and rollout prerequisites are met. Do not wait for hosted CI.
Keep hosted checks running in parallel. Investigate failures and verify the running revision and rollout health.

Start with what changed since the last applicable result, including inputs outside the tree and interactions introduced
by a merge. Name the behavior at risk and run the smallest check that can expose a regression. Reuse results whose
inputs and assertions still hold. Before each broad rerun, record the gap in prior results
and why a focused check cannot close it. Use `just cover-resume` or `just check-resume` for retries in the same
worktree or scheduled workspace captures by the same invocation on the same host. Use fresh runs for timing or
changed external inputs. See [resuming local coverage](CONTRIBUTING.md#resuming-local-coverage).

## Principles

- **Judgements belong to the model.** Where Vada asks a model to judge, such as whether a `done` needs the owner, give
  it the information it needs and carry out its answer. Prefer that to a fixed list of causes in code.
- **Every offered choice is carried out.** A question may offer only choices that Vada performs when chosen.
- **Nothing specific to one repository in the engine.** Vada runs sessions in other projects.
- **Small prompts, with tools to dig further.** Give a compact index and a tool for the detail.
- **Refuse only what is unsafe or the owner's to decide,** and say in the refusal what is possible instead.
