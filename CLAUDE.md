# Orrery

Orrery is a harness for coding-agent sessions: session controls, provider and model integration, conversations, the
terminal, web, Android and desktop frontends, and a standalone MCP server. Conversations can start independent steps
through the step tools. It ships two binaries, `orrery` and `orreryd`.

How to build and test is in [CONTRIBUTING.md](CONTRIBUTING.md). The behaviour is specified in
[docs/reference.md](docs/reference.md), and [docs/architecture.md](docs/architecture.md) explains the processes and what
they share. Use `just preflight [BASE]` to catch formatting, lint and architecture issues together before submitting
edits. Pass the commit you started from as BASE. Keep mandatory checks intact.

## Verification

Start with what changed since the last applicable result, including inputs outside the tree and interactions introduced
by a merge. Name the behavior at risk and run the smallest check that can expose a regression. Reuse results whose
inputs and assertions still hold. Explain any broader run by the gap it closes.

## Principles

- **Judgements belong to the model.** Where Orrery asks a model to judge, such as whether a `done` needs the owner, give
  it the information it needs and carry out its answer. Prefer that to a fixed list of causes in code.
- **Every offered choice is carried out.** A question may offer only choices that Orrery performs when chosen.
- **Nothing specific to one repository in the engine.** Orrery runs sessions in other projects.
- **Small prompts, with tools to dig further.** Give a compact index and a tool for the detail.
- **Refuse only what is unsafe or the owner's to decide,** and say in the refusal what is possible instead.
