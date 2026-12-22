# Google Antigravity and Meta Muse Code

Choose **Google Antigravity** or **Meta Muse Code** in the web or Android conversation starter. Select the host where you signed in. Leave Model blank for the provider default or enter an exact ID reported on that host. The command line uses the same fields.

```sh
echo '{}' | orrery tool model_list
orrery session start --host studio --harness antigravity --model gemini-4-neon-high . 'Review the parser'
orrery session start --host studio --harness muse --model muse-ember-1.1 . 'Explain the failing test'
```

## Delegate from an existing conversation

Ask the Director to have Neon review a change or Ember implement a task. The MCP tool `model_list` takes no arguments and lists both local catalogs. Run it on the node where the session will work. It reads `agy models` and `muse exec --provider meta --contributor-mode off --list-models`. A read-only agent receives a snapshot taken at launch. Discovery costs no model turn.

Use `step_start` with a named `agent`, or give it a `harness` and optional `model` and `effort` for one assignment. These examples use illustrative directories and model IDs.

```json
{
  "host": "studio",
  "workspace": "/work/parser",
  "harness": "antigravity",
  "model": "gemini-4-neon-high",
  "readOnly": true,
  "prompt": "Review the parser for incorrect handling of empty input. Cite files and lines."
}
```

```json
{
  "host": "studio",
  "workspace": "/work/parser",
  "harness": "muse",
  "model": "muse-ember-1.1",
  "ownedPaths": ["parser.go", "parser_test.go"],
  "prompt": "Add an empty-input regression test and implement the fix."
}
```

The ad hoc assignment defaults to an object with string fields `status` and `result`. Supply a custom step schema when needed. Wait for the ordinary step notification and use `step_result`. The adapter requests a JSON answer, then Orrery checks it against the step schema. Existing ownership checks, placement and required gates apply.

For repeatable assignments, add named profiles to the controller's role definitions. The planner sees eligible profiles through their writer guides. Neither registration changes the Director default.

```toml
[neon]
harness = "antigravity"
model = "gemini-4-neon-high"
prompt = "Review the assignment against the agreed behavior."

[ember]
harness = "muse"
model = "muse-ember-1.1"
writer_guide = "Consider for a bounded edit with a focused regression check."
```

## Node setup

Install `agy` or `muse` on the node service's PATH. The versions used for the trials were 1.5.21 and 1.4.25 respectively. Sign in with the provider's own CLI in a dedicated private home. Run this from a neutral directory for the providers you want to enable.

```sh
state="${XDG_STATE_HOME:-$HOME/.local/state}/orrery"
install -d -m 700 "$state/agy-home" "$state/muse-home"
HOME="$state/agy-home" agy acp --login
HOME="$state/muse-home" muse login
```

Keep credit overages off. Muse launches with Contributor mode off. The node does not forward login files to the controller. Upgrade the controller and node together. A node that only understands Codex native launches refuses the new harnesses.

Trusted Directors and writers have node-user authority. Use trusted workspaces. Unmanaged project configuration and unsupported tool lists are refused at launch. Read-only work requires Linux Landlock support and `setpriv` with Landlock options. Writes are restricted to the provider home and temporary directory, with output to the null device allowed. The assigned step receives the restricted Orrery MCP server and its own session identity. User interaction goes through Orrery tools or ordinary conversation messages. Provider-specific interactive dialogs are unsupported.

The holder runs a node adapter with `agy acp` or `muse serve` over stdio. The adapter owns pending messages, sends one turn at a time, and handles cancellation. A controller reconnect replays normalized output. A new process resumes the saved native thread on the same provider. The service stores that thread separately from Claude session IDs.

## Usage

The node reads the two CLIs' structured subscription commands on startup and every five minutes. Both bars show **percent used**. Google reports remaining fractions by model group. Muse reports a current window and a weekly window. A missing reading is distinct from zero and an epoch placeholder means the reset is unknown. A failed refresh marks retained data unavailable. A reading without another update becomes stale after ten minutes. Sources are labeled by host and group, without inferring a verified login or creating an account pin.

Google reports per-turn usage. Muse reports per-completion usage with cached input included. Orrery separates cache reads and writes, keeps reasoning within output, and records each completion once across holder replay. It leaves unreported prices unknown.
