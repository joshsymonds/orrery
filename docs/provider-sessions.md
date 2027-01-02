# Google Antigravity and Meta Muse Code

Choose **Google Antigravity** or **Meta Muse Code** in the web or Android conversation starter. Select the host where you signed in. Leave Model blank for the provider default or enter an exact ID reported on that host. The command line uses the same fields.

```sh
echo '{}' | vada tool model_list
vada session start --host studio --harness antigravity --model gemini-4-neon-high . 'Review the parser'
vada session start --host studio --harness muse --model muse-ember-1.1 . 'Explain the failing test'
```

## Delegate from an existing conversation

Ask the conversation to have Neon review an edit or Ember write one. The MCP tool `model_list` takes no arguments and lists both local catalogs alongside the controller’s named agents and explicit Codex choices. Run it on the node where the session will work. It reads `agy models` and `muse exec --provider meta --contributor-mode off --list-models`. Read-only Antigravity and Muse agents receive the local lists at launch. Controller choices refresh on each call. Discovery costs no model turn.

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

The ad hoc assignment defaults to an object with string fields `status` and `result`. Supply a custom step schema when needed. Wait for the ordinary step notification and use `step_result`. The adapter requests a JSON answer, then Vada checks it against the step schema. The ordinary ownership and commit checks apply.

For repeatable assignments, add named profiles to the controller's role definitions and pass the name as `agent`. Neither registration changes the default for new conversations.

```toml
[neon]
harness = "antigravity"
model = "gemini-4-neon-high"
prompt = "Review the assignment against the agreed behavior."

[ember]
harness = "muse"
model = "muse-ember-1.1"
```

## Node setup

Install `agy` or `muse` on the node service's PATH. The versions used for the trials were 1.5.21 and 1.4.25 respectively. Sign in with the provider's own CLI in a dedicated private home. Run this from a neutral directory for the providers you want to enable.

```sh
state="${XDG_STATE_HOME:-$HOME/.local/state}/vada"
install -d -m 700 "$state/agy-home" "$state/muse-home"
HOME="$state/agy-home" agy acp --login
HOME="$state/muse-home" muse login
```

Keep credit overages off. Muse launches with Contributor mode off. The node does not forward login files to the controller. Upgrade the controller and node together. A node that only understands Codex native launches refuses the new harnesses.

Conversations and writing steps have node-user authority. Use trusted workspaces. Unmanaged project configuration and unsupported tool lists are refused at launch. Read-only work requires Linux user namespaces and Bubblewrap (bundled with the Linux package). Vada mounts the host filesystem read-only, grants writes to the provider home and the temporary session directory, and creates private terminals and a private process namespace. Muse uses restricted shell networking and reads protected mount points from a temporary overlay. Source builds require `bwrap` on PATH. The launcher fails closed when it cannot establish isolation. The assigned step receives the restricted Vada MCP server and its own session identity. User interaction goes through Vada tools or ordinary conversation messages. Provider-specific interactive dialogs are unsupported.

The holder runs a node adapter with `agy acp` or `muse serve` over stdio. The adapter owns pending messages, sends one turn at a time, and handles cancellation. A controller reconnect replays normalized output. A new process resumes the saved native thread on the same provider. The service stores that thread separately from Claude session IDs.

## Usage

The node reads the two CLIs' structured subscription commands on startup and every five minutes. Both bars show **percent used**. Google reports remaining fractions by model group. Muse reports a current window and a weekly window. A missing reading is distinct from zero and an epoch placeholder means the reset is unknown. A failed refresh marks retained data unavailable. A reading without another update becomes stale after ten minutes. Sources are labeled by host and group, without inferring a verified login or creating an account pin.

Google reports per-turn usage. Muse reports per-completion usage with cached input included. Vada separates cache reads and writes, keeps reasoning within output, and records each completion once across holder replay. It leaves unreported prices unknown.
