# Vada

[Install the standalone Linux Wayland app](docs/linux-desktop.md) to use the served Inbox in native windows.

Vada is a harness for coding-agent sessions. Follow Claude Code panes in tmux,
run conversations and standalone steps on your hosts, and use the terminal, web,
Android or desktop client to see what is working, waiting or finished.

Use [manual delivery](docs/delivery/operator.md) on a private controller to agree a
Design, inspect work and evidence, or pause execution. The [specification](docs/delivery.md)
describes the responsibilities from agreement to observed fulfillment.

![vada tree: projects with panes marked working, waiting, or done, and a preview of the selected pane](docs/img/tree.png)

Each host's `vada node` watches Claude Code's session registry and transcripts
and updates the pane's tmux options. `vada tree` and `vada list` read those
options. The controller, `vadad`, routes notices to your desk or phone. With
`--sessions`, it runs headless conversations and steps on the hosts they name.
Conversations can start steps through the [MCP tools](docs/engine-protocol.md#14-step-tools).

## Architecture

Vada ships two binaries. `vada` is the command-line client, and `vada node`
is the host agent that runs on every machine that runs work, the controller's own
included. The node binds the local daemon socket and `notices.sock` and runs the
machine's sessions and steps. `vadad` stores its state in PostgreSQL 18 and
serves sessions over `sessions.sock`. `vada serve` reads the store and forwards
control calls to `vadad`, and the web page and the Android app reach it over
Connect. The package keeps `orrery` and `orreryd` as compatibility aliases.

The controller connects over a private local Unix socket. Provision the database
before starting sessions. The [PostgreSQL README](internal/store/postgres/README.md)
covers the connection file and the schema.
The independent request ledger stays in SQLite.

```mermaid
flowchart LR
  subgraph tmuxSrv ["tmux server on each machine"]
    pane["Claude Code in a pane"]
    opts["tmux pane options (@orrery_*)"]
  end
  hook["vada hook cron"]
  node["vada node per machine: daemon socket and notices.sock"]
  holder["vada holder per session, on its host"]
  child["provider process"]
  sess["vadad sessions.sock services"]
  store[("PostgreSQL 18 on the controller")]
  router["notice router"]
  desk["desk stream notices.sock on each machine"]
  pushes["Web Push publisher"]
  relay["push endpoint"]
  serve["vada serve Connect over HTTP"]
  page["web page in a browser or vada-desktop"]
  app["Vada for Android"]

  pane -- "hook JSON on stdin" --> hook
  hook -- "cron RPC via sessions.sock" --> sess
  pane -- "registry and transcript" --> node
  node -- "state writes" --> opts
  node -- "reports to the controller" --> sess
  sess -- "work in each host's inbox" --> node
  node -- "start say answer stop" --> holder
  holder -- "stdin writes and stdout frames" --> child
  sess -- "pane notices" --> router
  router -- "desk notices" --> desk
  router -- "phone notices" --> pushes
  pushes -- "encrypted message" --> relay
  relay --> app
  sess -- "rows and events" --> store
  serve -- "reads events, sessions and host reports" --> store
  serve -- "calls panes and work through each host's inbox" --> sess
  page -- "Connect" --> serve
  app -- "Connect" --> serve
```

Arrows point the way data moves. `vadad` is the store's only writer, so
`vada serve` reads the store and never writes it. The diagram leaves out
the CLI; [docs/architecture.md](docs/architecture.md) has the full
component diagram, the sequence of one turn, and the data model.

## Quick start

Clone [Vada](https://github.com/joshsymonds/vada) and run `devenv shell` at the
repository root (see [CONTRIBUTING.md](CONTRIBUTING.md#dev-shell)).
This example starts a private tmux server and sets a synthetic pane state directly.
No provider, daemon, database or running Vada installation is needed. Normally
the node writes the state; plain `vada hook` no longer reports pane events.

```sh
(
  set -eu
  unset TMUX TMUX_PANE
  d=$(mktemp -d)
  socket="$d/tmux.sock"
  trap 'tmux -S "$socket" kill-server 2>/dev/null || true; rm -f -- "$socket"; rmdir "$d"' EXIT
  tmux -S "$socket" -f /dev/null new-session -d -s demo
  tmux -S "$socket" set-option -p -t demo: @orrery_state working
  go run ./cmd/vada -S "$socket" list --json
)
```

`vada list --json` prints one object per pane. For the demo pane, `state` is
`working` and `session` is `demo`. The field list is in
[section 3 of docs/reference.md](docs/reference.md#3-vada-list---json).

## Install

Add `inputs.vada.url = "github:joshsymonds/vada";` to your flake. Pass that input
to Home Manager as `vada`. The example uses `programs.vada`, an alias for
`programs.orrery`. Existing configurations can keep their input and option names.

```nix
{ vada, ... }:
{
  imports = [ vada.homeManagerModules.default ];

  programs.tmux.enable = true;

  programs.vada = {
    enable = true;
    # remoteHost = "example-host";  # SSH host that `p` opens sessions on
    roots = [
      {
        path = "Work";
        depth = 2;
      }
    ];
  };
}
```

The module installs `vada` and the `p` launcher, and it sources the tmux plugin
through `programs.tmux.extraConfig`, which is why tmux must be enabled. It does not
start `vadad` and does not register hooks. Register `vada hook cron` for the cron
tools yourself; the settings are in
[Claude Code hook settings](docs/reference.md#claude-code-hook-settings).

The module's options are `enable`, `package`, `remoteHost`, `roots` and `roles`.
`roots` lists directories relative to your home directory for the `p` picker, and
`roles` defines each named role's harness, model, effort, prompt and tools.
[section 11 of docs/reference.md](docs/reference.md#11-commands-and-configuration)
documents the files they write.

The host node is `programs.vada.node`. On the controller's own machine, set
`programs.vada.node.sessionSocket` to the absolute path of the controller's
`sessions.sock`: the node then runs in its controller form, with no relay and no
secret. Every other machine runs the remote form, which needs `addresses`,
`relayPort`, `agentPort` and `secretFile`. [The module's options](docs/reference.md#home-manager-module)
are listed in section 11.

## Daily use

`vada help` prints this card, with the live tmux prefix when a server is reachable. `vada help --html` writes it as a static page.

```text
Vada daily use

p
  p             attach the most recently active session, then open the tree
  p .           the session for the current directory, else the picker to resume or start fresh
  p PATH        the session for directory PATH (one with / or ..), else the picker to resume or start fresh
  p WORD        a session named WORD, else the known directory named WORD (several: choose one), else the picker
  p new NAME    create project directory NAME and a session for it (--root DIR sets the parent)
  p WORDS...    open the picker with WORDS as the intent, over known directories and the roots' directories

tmux
  prefix Space  open the tree in a popup
  prefix s      open the shell popup for the current pane's directory

terminal
  your key      bind a key to p in your terminal settings. Vada sets no terminal shortcuts

tree
  j, down       move the cursor one row down
  k, up         move the cursor one row up
  n             move to the next unseen row after the cursor, wrapping around
  /             start filter input. Typed text sets the filter. Backspace deletes its last character, Enter keeps the filter, and Esc clears it
  enter         switch the client to the row's pane, mark the pane seen, and close the tree
  x             mark the row's pane seen; the tree stays open
  c             add a window running `claude` to the row's session, started in the row's directory; the tree stays open
  s             open the shell popup for the row's directory, and close the tree
  N             close the tree and run the picker for the row's directory; the picker's choice switches the client
  X             close the row's pane after a y/N prompt, asking twice for a working Claude pane
  D             close every session of the row's project and its shell session after a prompt listing them
  ?             show every key
  esc, q        close the tree
```

The picker lists directories from live sessions, archived panes, headless sessions
and step workspaces. It also lists the children of `$HOME/Personal` and directories
under the roots in `programs.vada.roots`. See the [roots file](docs/reference.md#roots).

## Phone service and Android app

`vada serve` exposes the pane list, pane screens and input over HTTP, along with
headless sessions and notices, so a phone can read and drive them. It
listens on a loopback address and sits behind a proxy such as `tailscale serve`,
which sets the login header that `--allow-login` checks. Each request also carries
the `X-Orrery-Client` header that the server requires. Notices reach the phone as
encrypted Web Push messages. [section 12 of docs/reference.md](docs/reference.md#12-http-api)
documents the routes, the guard headers, push registration and the Web Push payload.

The Android app lives under `android/`. It is a Kotlin and Jetpack Compose app that
shows the pane list and each pane, headless sessions with their conversations,
and settings. The server address is a setting the app keeps, and push
uses UnifiedPush.

Only debug builds are produced. The tree has no release variant and no signing key
or keystore.

```sh
just android-test     # assemble the debug APK, then run Android lint and the JVM unit tests
just android-install  # build the debug APK and install it on the phone
```

Both recipes enter the Android dev shell themselves. `just android-install` needs
the phone paired and connected with adb first.

Set `VADA_DEFAULT_SERVER` before running `just android-install` to supply a default
address for fresh installs. The recipe passes it to Gradle as `vada.defaultServer`.
The recipe still accepts `ORRERY_DEFAULT_SERVER` if `VADA_DEFAULT_SERVER` is unset.
Direct Gradle builds also accept the older `orrery.defaultServer` property.
An address saved in Settings takes precedence over the build default. If neither
is set, the app asks for the server.

## Build and check

The Go toolchain and the other tools come from the devenv shell (`devenv shell`).
[CONTRIBUTING.md](CONTRIBUTING.md) covers the dev shell, the `just` recipes, lint and
coverage, generated code, and test conventions. Running `just` with no argument
lists the recipes.

- `just check-changed` is the fast check for work in progress. It runs the checks that your changes can affect.
- `just check` is the full check. CI runs it; no git hook does.
- `nix flake check` evaluates and checks the flake, and `nix build` builds the packages.

## Documentation

- [Software delivery](docs/delivery.md) specifies the intended roles, durable state, model handoffs, evidence and completion boundary.
- [docs/architecture.md](docs/architecture.md) explains the processes, what they share, and how a session's state, a headless turn and a step move between them.
- [CONTRIBUTING.md](CONTRIBUTING.md) covers the dev shell, the `just` targets, lint and coverage, generated code, and test conventions.
- [docs/reference.md](docs/reference.md) is the reference: wire formats, option values, file modes and exit codes. Its command lines are in [section 11](docs/reference.md#11-commands-and-configuration) and its HTTP API is in [section 12](docs/reference.md#12-http-api).
- [docs/engine-protocol.md](docs/engine-protocol.md) records what the Claude Code stream-json protocol does, as a live recording showed it, and specifies the step tools.
- [docs/provider-sessions.md](docs/provider-sessions.md) covers Google Antigravity and Meta Muse Code sessions, [docs/accounts.md](docs/accounts.md) the LLM accounts and [docs/usage.md](docs/usage.md) the usage ledger.

## License

MIT. See [`LICENSE`](LICENSE).

The bundled Vada Mono fonts (`android/app/src/main/res/font/vada_mono_*.ttf`) are
a subset of Maple Mono NF, distributed under the
[SIL Open Font License](android/app/src/main/res/raw/vada_mono_ofl.txt).
