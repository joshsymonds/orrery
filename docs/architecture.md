# orrery architecture

For the intended design and its rationale, see [direction](direction.md) and [architectural decisions](decisions/README.md).

This document explains how orrery works in this tree: which processes run, what they share, and how a Claude Code session's state, a headless session's turn and a change move between them. It is written for an engineer who reads the code next. Links name the Go, Kotlin or TypeScript symbol or package that carries each behaviour, and point at the file that defines it.

Wire formats, option values, file modes and exit codes live in [the shared contract](contract.md), which is the behaviour reference. This document points there instead of repeating it. [The engine protocol findings](engine-protocol.md) record what the Claude Code stream-json protocol does, as a recording showed it.

## What orrery is

orrery is built as two binaries from this tree:

- `orrery` ([`cmd/orrery`](../cmd/orrery/main.go)) is the client. Claude Code runs its `hook` subcommand for each hook event. People run its other subcommands, among them `tree`, `list`, `open`, `send`, `seen`, `session`, `run`, `gate`, `plan`, `change`, `serve`, `events`, `notices`, `desk` and `node`.
- `orrery node` is the host agent, and every machine that runs work runs one, the controller's own included. It binds the machine's daemon socket and `notices.sock`, applies hook frames to the tmux server of its machine, runs the machine's holders, sessions, gates and work, and takes that work from the controller. On the controller's machine it runs in the controller form (`--session-socket`), which dials the controller's `sessions.sock` directly, with no relay and no secret file. Every other machine runs the remote form, which reaches the controller through its relay: the node's own `sessions.sock` forwards each call there ([`hostrelay.Forward`](../internal/hostrelay/forward.go)). A call made while the controller cannot be dialed, as while `orreryd` restarts, waits in the forwarder until the controller is back or its caller goes.
- `orreryd` ([`cmd/orreryd`](../cmd/orreryd/main.go)) is the controller. It binds only `sessions.sock`, keeps a SQLite store, routes notices to the desk and the phone, and sends each host its work through that host's inbox. With `--sessions` it also runs headless Claude Code sessions, steps, changes, pools and evidence runs, each on the host it names. It drives no holder and no host work on its own machine, and no tmux there except to read and decline the questions of the controller's own panes. The contract's [orreryd](contract.md#orreryd) section names that exception and the contract stage's git fetch of origin.

## Components

```mermaid
flowchart LR
  subgraph tmuxSrv ["tmux server on each machine"]
    pane["Claude Code in a pane"]
    opts["pane options at orrery"]
  end
  hook["orrery hook cron"]
  node["orrery node per machine: daemon socket, notices.sock, panes and work"]
  holder["orrery holder per session, on its host"]
  child["claude stream-json process"]
  sess["orreryd sessions.sock services"]
  change["change engine planner build interpreter"]
  store[("SQLite store orrery.db")]
  router["notice router"]
  desk["desk stream notices.sock on each machine"]
  pushes["Web Push publisher"]
  relay["push endpoint"]
  serve["orrery serve Connect over HTTP"]
  page["web page"]
  app["Android app"]
  cli["orrery events and orrery session"]

  pane -- "hook JSON on stdin" --> hook
  hook -- "one frame on the hook socket" --> node
  node -- "state writes" --> opts
  pane -- "registry and transcript" --> node
  node -- "reports: panes, seen, read, input, health" --> sess
  sess -- "work in each host's inbox" --> node
  node -- "start say answer stop" --> holder
  holder -- "stdin writes and stdout frames" --> child
  node -- "desk lines from WatchDesk" --> desk
  sess -- "pane notices" --> router
  router -- "desk notices" --> desk
  router -- "phone notices" --> pushes
  pushes -- "encrypted message" --> relay
  relay --> app
  sess -- "rows and events" --> store
  change -- "node runs and steps" --> sess
  change -- "rows" --> store
  serve -- "reads events, sessions and host reports" --> store
  serve -- "calls panes and work through each host's inbox" --> sess
  serve -- "reports input through the node's daemon socket" --> node
  page -- "Connect" --> serve
  app -- "Connect" --> serve
  cli -- "Connect" --> serve
```

Arrows point the way data moves. The store has one writer, `orreryd`. The serve process reads the store and never writes it, so every change to a session, a change or a pool passes through `orreryd`. The controller's own machine has its node, which is a host like any other: its panes, sessions and work reach `orreryd` through the node's reports and inbox, under the controller's one name, which is the name `hosts.toml` gives, or the machine's host name when the file sets none. The phone and the web page both reach `orrery serve` over Connect, and `serve` runs on a loopback address behind a proxy.

## CLI and hook

A pane's state is read from `~/.claude/sessions/<pid>.json` and from the session's transcript, which orrery watches under inotify, so no hook event reports state. An entry that reads `busy` after its transcript shows the turn ended is held: Claude Code keeps the entry busy while a background agent, workflow or teammate runs, so the pane stays `working` with `@orrery_held` set and no turn running, until the turn that task's end starts ends (`state.held`). The only hook the user's settings register is `orrery hook cron`, which answers the cron tools (see [Claude Code hook settings](contract.md#claude-code-hook-settings)). Plain `orrery hook` is a no-op kept for one release: it reads its stdin to the end, prints nothing, sends no frame and exits 0.

[`state.ApplyPane`](../internal/state/pane.go) maps each session registry update to a pane state:

| Registry status | Pane state |
|---|---|
| `busy` | `working` |
| `waiting` | `waiting` |
| `idle` or `shell` | `done` for a pane that was `working` or `waiting`; any other pane is left as it is |
| no entry for the pane | unsets the pane's state options |

The full rules, including what a pane stores as its question, are in [Pane state](contract.md#1-pane-state) and [Per-pane tmux options](contract.md#2-per-pane-tmux-options).

Commands that read or change tmux go through [`tmuxctl.Client`](../internal/tmuxctl/tmuxctl.go). It runs the `tmux` binary with an argument vector and never through a shell, and `-L` or `-S` selects the server. `orrery mcp` serves the step, change and evidence tools to a Claude session over MCP on stdin and stdout ([`stepmcp`](../internal/stepmcp/tools.go)).

## orreryd and the store

The [`orreryd` serve path](../cmd/orreryd/main.go) opens the push store and the notice log, and serves `sessions.sock`, which is the only unix socket it binds. It binds no daemon socket and no `notices.sock`: each machine's `orrery node` binds those, and the controller's node binds them on the controller's machine, beside `sessions.sock`, and dials it directly. Once the store is open and migrated, `orreryd` renames each row stored under the machine's host name to the controller's one name, and names each row that reads no host, before anything reads them. It then attaches the store to the notices and the router. With `--sessions` it then starts the session services on `sessions.sock`, which listens only after the store is open. Shutdown runs the same steps in reverse, and the desk hub closes last, after the notices that post to it.

The store is one SQLite file, `orrery.db`, opened in WAL mode with a 5-second busy timeout, the wait Litestream recommends for a database it replicates, since its checkpoints take the write lock ([`store.Open`](../internal/store/store.go), [`store.BusyTimeout`](../internal/store/store.go)). Its schema is the embedded goose migrations in `internal/store/migrations`, numbered `00001` through `00043`. [`store.ErrTooNew`](../internal/store/store.go) refuses a database that records a newer migration than the binary embeds, so an older binary never migrates a newer schema. The store has three kinds of reader and writer:

- The fleet's host reports. Each host's pane rows come from its reports, the controller's own node's included: [`store.Store.SyncServer`](../internal/store/sync.go) syncs one host's panes on one tmux server in one transaction and deletes the rows of panes that are gone. It does not prune. No pane row is read from tmux by `orreryd`. Once its start has succeeded, `orreryd`'s tidy runs [`store.Store.Prune`](../internal/store/sync.go) every ten seconds, which prunes events older than 14 days, always keeping the newest, and the settled inbox rows and stale engine sessions past the same cutoff, in batches.
- The engine writer. [`enginehost.Writer`](../internal/enginehost/writer.go) is the one goroutine that stores headless session ops. It stores every queued op each tick, in one call, so sessions never hold the store's locks.
- Readers. `orrery serve` uses a read-only PostgreSQL pool through [`store.NewPooledReader`](../internal/store/reader.go). Serve's reader holds connections to the store. Stop serve before restoring PostgreSQL. Stop orreryd before replacing the database. Start both after verifying the restored controller.

## tmux panes

A pane's state is stored in `@orrery_*` options on the pane, set with `set-option -p`. The one session-scoped option is `@orrery_dir`, which records a project session's directory. [Per-pane tmux options](contract.md#2-per-pane-tmux-options) lists each option, and the [data model](#data-model) below repeats the list with the store columns that mirror them. tmux owns the panes, so these options survive a restart of the node that writes them. Every reader on a machine, such as the tree and `orrery list`, reads the same values from that machine's tmux server. `serve` reads each host's panes from the reports that host's node stored, and never from tmux.

The pane tree, which `orrery tree` runs ([`tui.Run`](../internal/tui/tui.go)), groups panes by project and marks each with its state. Its keys are in [Tree keys](contract.md#tree-keys). `orrery open` finds a project's session through `@orrery_dir` and creates the session when none exists. Several other pieces act on panes on the machine the pane runs on:

- [`closer.Close`](../internal/closer/closer.go) archives each Claude pane before the pane closes, so the conversation can be resumed later. [`archive`](../internal/archive/archive.go) keeps those records.
- [`autoseen.Viewing`](../internal/autoseen/autoseen.go) marks a pane seen when it finishes while a client shows its window with input in the last 30 seconds.
- [`tmuxconf.Print`](../internal/tmuxconf/tmuxconf.go) prints the tmux plugin: the bindings for the tree and the directory shell, the status-line counts, the pane border, and the hooks that mark panes seen.
- [`summary.Summarizer`](../internal/summary/summary.go) runs `claude -p` with `ORRERY_SUMMARIZER` set, which writes each pane's summary and label. A `done` notice waits for the summary of the turn it ends.

## Headless sessions

With `--sessions`, `orreryd` runs Claude Code itself, each session on the host its row names. Each session is one `claude` process in stream-json mode, started with `-p`, `--permission-prompt-tool stdio` and the `bypassPermissions` mode ([`session.Command`](../internal/engine/session/command.go), [`enginehost.permissionMode`](../internal/enginehost/manager.go)). A question or permission request arrives as a stream event that the host answers. The session never waits on a terminal.

Each child runs under its own holder on its host, the process that `orrery holder` runs ([`holder.Launch`](../internal/holder/launch.go)), which the host's `orrery node` starts. The holder spools the child's stdout to disk and keeps the child's stdin open for writes from its node. The node attaches at an offset, acknowledges what it has consumed, and attaches again after a restart ([`holder.Reattach`](../internal/holder/reattach.go), [`holder.Spool`](../internal/holder/spool.go)). The controller never opens a holder's spool itself. [`enginehost.Manager`](../internal/enginehost/manager.go) owns the live sessions on the controller. It starts and resumes each session through its host's inbox, sends prompts, pumps each stdout line that the host's follow delivers into the store, and stops sessions that stay idle.

A session is in one of six states. `working`, `waiting` and `done` are also pane states. `stopped`, `failed` and `interrupted` belong to sessions only ([States](contract.md#states)).

### One turn

The sequence below follows one prompt from a client to the streamed reply. The web page and the phone send the prompt through `Control.Say`. `orrery session say` sends the same call to the session socket directly. The prompt is stored before it is sent, and each stdout line is stored in one write with its consumed offset, so a crash stores a line completely or not at all.

```mermaid
sequenceDiagram
  participant C as Client page or CLI
  participant S as orrery serve
  participant D as orreryd Engine service
  participant M as session manager
  participant W as engine writer
  participant DB as store
  participant N as node on the session's host
  participant H as holder
  participant K as claude process
  C->>S: Control Say with session id and text
  S->>D: Engine Say on sessions sock
  D->>M: Say claims the live session
  M->>W: Commit engine_prompt and state working
  W->>DB: one transaction
  DB-->>W: stored
  M->>N: write Work in the host's inbox, carrying the prompt write id
  N->>H: write frame carrying the prompt write id
  H->>K: user message on stdin
  K-->>H: stream-json lines on stdout
  H-->>N: out frames to the node
  N-->>M: follow Output reports through the controller
  M->>W: Put text blocks and the consumed offset
  W->>DB: one transaction per tick
  C->>S: Events Watch after the last seq
  S->>DB: read events after the cursor
  DB-->>S: engine_text and engine_block rows
  S-->>C: EngineText and EngineBlock messages
  K-->>H: result line ends the turn
  M->>W: Put engine_turn_ended and state done
  S-->>C: EngineTurnEnded message
```

[`Manager.Say`](../internal/enginehost/manager.go) returns once the session has accepted the prompt, not once the reply is complete. The reply reaches clients as events. An open content block is stored as an `engine_text` row, so a client can show its text before the block ends. A `Say` succeeds once its message is recorded: a transmit that fails after the record fails the session and leaves the message owed, so the session's next launch writes it. [`session.Session.Prompt`](../internal/engine/session/session.go) sends the message under the prompt's write id, and the holder answers a repeated id as a duplicate, so a retried prompt is not sent twice.

## Connect surface

`orrery serve` answers HTTP on a loopback address. [`server.Listen`](../internal/server/server.go) refuses any address whose host is not a loopback IP literal. A proxy such as `tailscale serve` sets the `Tailscale-User-Login` header, and the guard in [`server.New`](../internal/server/server.go) admits only the logins that `--allow-login` names. Every Connect request must also carry the `X-Orrery-Client` header ([`server.HeaderClient`](../internal/server/server.go)). The server sends no CORS headers, so a page on another origin cannot add that header. The guard runs before routing, and each refusal gets a 403 with no Connect response.

The services split by where their data lives:

- Read from the store: `orrery.v1.Sessions` and `orrery.v1.Events`. `Events` is the stream that clients resume from a cursor.
- Served from the store, the hosts' reports, tmux, local files or the daemon socket: `orrery.v1.Panes` (every host's panes from the stored reports, and each pane's screen and transcript through that host's inbox), `orrery.v1.Host` (each host's stats from its stored health), `orrery.v1.Picker` (tmux on the controller's machine), `orrery.v1.Presence` (input reports, sent to the controller's machine's daemon socket) and `orrery.v1.Push` (subscriptions in `push.json`).
- Forwarded to `orreryd` on `sessions.sock`: `orrery.v1.Control`, `orrery.v1.Steps`, `orrery.v1.Epics`, `orrery.v1.Evidence` and `orrery.v1.Pools`. `orrery.v1.Contracts` is split: its `List` and `Get` read the store, and its `Accept`, `SetAside` and `Reopen` are forwarded. [`controlServer.Say`](../internal/server/control.go) is one example. It refuses a step id and forwards the call with a timeout.

The schema is in [`orrery.v1`](../proto/orrery/v1/orrery.proto), with [`epics.proto`](../proto/orrery/v1/epics.proto) and [`notice.proto`](../proto/orrery/v1/notice.proto) beside it. The engine's own services, which `orreryd` serves on its private socket, are in [`proto/orrery/engine/v1`](../proto/orrery/engine/v1/engine.proto). `just generate` writes the Go clients to `internal/gen`, the TypeScript clients to `web/src/gen` and the Kotlin clients to the Android source tree. `just gen-diff` fails when any of them drifts from the schema.

## Stream reconnect

[`Events.Watch`](../internal/server/events.go) is the stream that tracks changes across the tree. Each stored change has a `seq`, and a client asks for everything after the last `seq` it wrote. [`eventsServer.watch`](../internal/server/events.go) reads up to 100 events per store read, sends each one, and then waits until orreryd's change feed reports a change before it reads again. Each stream subscribes before its first read, and all streams of a `serve` share one `Changes.Watch` call. When that call ends or fails, it is reopened after one second, and each stream reads once more from its own cursor. After a read that is not full, it also sends an `EngineText` for each open block whose text changed since the stream last sent it. Each send has a 10-second deadline, and a stream that cannot send ends alone.

Each store read is checked against the cursor before its events are sent. [`checkCursor`](../internal/server/events.go) answers `out_of_range` when the cursor is past the newest event, or when it is older than the log, which pruning makes possible after 14 days. When `serve` shuts down, each stream ends with `unavailable` and the message `serve is shutting down`, so a client knows to reconnect with its last `seq`.

The sequence below shows a stream that drops and resumes from its cursor.

```mermaid
sequenceDiagram
  participant P as Web page
  participant S as orrery serve
  participant DB as store
  P->>S: Events Watch after seq 41
  S->>DB: read up to 100 events after 41
  DB-->>S: events 42 to 44
  S-->>P: WatchResponse seq 42
  S-->>P: WatchResponse seq 44
  Note over S: serve shuts down or the store is busy
  S-->>P: stream ends with Unavailable
  Note over P: wait one second then reopen
  P->>S: Events Watch after seq 44
  S->>DB: read up to 100 events after 44
  DB-->>S: events 45 and 46
  S-->>P: WatchResponse seq 45
  S-->>P: WatchResponse seq 46
```

Each client handles its own reconnect:

- The web page, in [`start`](../web/src/main.tsx), reopens the stream one second after an `Unavailable` end, from the last `seq` it delivered. Any other end leaves the stream to the five-second poll, which reloads the rows and reopens the stream from the newest `seq` it reads.
- `orrery events` reopens after an `Unavailable` end from the last `seq` it wrote, for as long as 60 seconds pass with no message. `orrery session --url ... watch` also reopens from the last `seq` it wrote ([Connect API](contract.md#connect-api)).
- The Android session screen, in [`SessionScreen`](../android/app/src/main/kotlin/io/github/joshsymonds/orrery/ui/SessionScreen.kt), reopens its conversation stream one second after any end, from the last delta it holds.

A stream keeps no state that a reconnect would lose. The store holds every event that a cursor can name, and a new stream sends the text of each unfinished block on its first caught-up read.

## Change workflow engine

A [Design](designs.md) has one versioned agreement. The owner sees its acceptance criteria alongside the proposed Plan of Changes. The [Delivery service](../proto/orrery/v1/delivery.proto) reads the graph, authority, decision history and combined evidence by Design, contract or Change. The controller prepares each execution and commits the start as one transaction. A later Plan can keep existing work and add corrections without rewriting agreement history. The Director and Orchestrator judge revisions against the owner baseline and bring material departures back to the owner.

Each Change runs the following workflow in its own repository. The Plan orders Changes; each Change's planner orders tasks.

1. **Planning.** [`planner.Runner`](../internal/planner/runner.go) runs a planner turn for each pending trigger. The turn is a headless step under the planner's agent. Its return is the list of tasks and questions that [`planner.Parse`](../internal/planner/plan.go) decodes.
2. **Building.** [`build.Runner`](../internal/build/build.go) runs each open task in stages: red at the base, one implementer step, green at the commit, the review gates, and the verification of each finding. [`guard.Check`](../internal/guard/git.go) refuses a task commit that weakens the tests that requirements and other tasks rely on.
3. **Integrating.** The `integrate` node, which a plan holds, composes the accepted task commits, in order, onto the base with [`compose.Compose`](../internal/compose/compose.go). The change's branch then moves to the candidate. The [Workflows](contract.md#workflows) section of the contract gives the full rules.
4. **Reviewing.** The end-of-change reviewers ([`reviewers`](../internal/reviewers/reviewers.go)) give verdicts. Their findings go into a ledger that a closure check settles. A correction loop runs until the closure check passes or a round's plan plans no task; the built-in loop names no maximum.
5. **Concluding and releasing.** The conclude node ends the change as `clean` or `ended_with_gaps`. The release node runs the release steps, and every clean change starts its release at once.

Only the current Design Director judges the combined result. Hold and verification events go to that Design’s working conversation, with delivery tracked per recipient. The Director checks each canonical Requirement against the actual revisions delivered together. Fresh applicable evidence wakes verification on a new snapshot. A release or a passing local review cannot mark the Design fulfilled. A failed or uncertain verdict carries the reason and supporting evidence into recovery.

The order of these steps is a workflow, and a workflow is a file. [`workflow.Load`](../internal/workflow/load.go) reads `.orrery/workflows/<name>.yaml` from the repository, or the built-in `epic` when the file does not exist. The workflow's nodes are `plan` (holding `build` and `integrate`), `gate`, `evidence`, `owned`, `command`, `agent`, `review`, `closure`, `conclude`, `release`, and two structural forms, `loop` and `include`. The built-in `epic` runs red evidence at base, then a cost check of the first Done gate at base, then a plan, then a review, then a correction loop that runs until closure passes or a round plans no task, then conclude and release.

[`interpret.Runner`](../internal/interpret/runner.go) walks a change's nodes once per tick. For each node run it asks the node's kind for the next action. Each kind's `Decide` in [`kinds`](../internal/kinds/kinds.go) reads only the change's rows, so the same rows give the same action. The node runs and their checks are stored in `epic_node_runs` and `epic_node_checks`. The crash-point test in [`build`](../internal/build/crashpoint_test.go) kills a change's run at each action in turn, restarts the components over the same store, and compares the final rows with an uninterrupted run.

## Steps and gates

A step is an agent loop that ends with a checked status. [`Steps.Start`](../internal/enginehost/step.go) checks the request, resolves the agent the way Claude Code resolves `--agent`, and starts one headless process of kind `step`. A read-only step runs in a detached worktree at its start commit, added by [`addReadOnlyStep`](../internal/enginehost/step.go). A writing step runs in a linked worktree, and the main working tree is never a step's workspace.

While a step runs, a monitor reads its output on a schedule and returns a verdict ([`stepMonitorSchema`](../internal/enginehost/stepmonitor.go)). Backstops in [`stepwatch.go`](../internal/enginehost/stepwatch.go) ask the monitor when a step goes silent, a tool call runs long or the step passes its model limit, and the watch carries out each verdict: the step carries on, is nudged, or, when it is still looping or wedged after a nudge, ends. When the step returns `done`, the mechanical checks run first. Only then does a judge decide whether the return meets the task ([`stepJudgeInstruction`](../internal/enginehost/stepjudge.go)), for a step started through the Steps service. The build starts implementer steps unjudged because review gates and verifiers judge the work. [Proof verifier steps](contract.md#proof-inspection) also omit the generic completion judge. The proof caller validates their typed decisions against the evidence. A step that a usage limit holds keeps its row. The owner's resume prompt, or the due pass once the limit's reset has passed, sends the step its resume prompt.

A gate is a named check. [`gates.Resolve`](../internal/gates/resolve.go) finds the gate a name refers to in the `[gates]` tables of a change's gates file and of the project file. An argv gate runs under a grant of the pools it needs, in its own holder, and the holder kills it when its limit passes. `orrery gate` runs a gate from the command line through the same path that `orrery run` uses. An agent gate runs only as a read-only step.

## Pools

A pool is a named set of members that a machine offers to the projects on it. [`pools.Discover`](../internal/pools/discover.go) reads the machine file `pools.toml` and the project file `.orrery/project.toml`, and [`pools.Merge`](../internal/pools/config.go) joins them. Merge refuses a pool or a member that two files define. Each pool has a cap, the most members one project may hold at once, and commands that wake, check and admit each member.

[`grants.Broker`](../internal/grants/broker.go) runs in `orreryd`. Its `Acquire` call queues a request for every pool the request needs, and it streams the request's place in line until the request is granted. The grant lasts while that response stream stays open. A member's status command runs while a request waits on its pool, and the broker stores its live grants and owner holds through the store, so [`Broker.Restore`](../internal/grants/broker.go) can bring them back after a restart. Pools are kept per host: a pool is named by the host its definition names and its name, so each host's `gate` pool is its own pool with its own members. A hold on a member of a host keeps it out of that host's grants, and a hold on a granted member stops that grant. `orrery run`, `orrery gate`, `orrery run status` and `orrery hold` are the command-line forms. A granted command sees its members in `ORRERY_POOL_<NAME>`.

## Notices and push

A notice is a pane that turns `waiting` or `done`, a headless session that needs the owner, a change that needs the owner, a usage limit, or an alert. [`route.Router`](../internal/route/route.go) decides where each notice goes, by rules in a fixed order ([Notice routing](contract.md#notice-routing)):

- A turn that ends while a background agent or workflow runs makes no `done`: the pane or headless session stays `working`, held, until the turn that task's end starts ends.
- A notice is held while its pane is watched, that is, while a client shows its window with input in the last 30 seconds, or while `serve` has read the pane in the last 30 seconds. The router checks again every five seconds.
- An unwatched `done` is judged first. [`donejudge.Judge`](../internal/donejudge/judge.go) asks Haiku whether the turn needs the owner. An answer of not needed sends a quiet desk notice and a silent push.
- A needed notice goes to the desk stream and the web page when the owner's web input is within the last two minutes. It goes to the phone after five minutes unseen. Otherwise it goes to the desk and the phone at once.

Each sink has its own transport:

- The desk. Each machine's `orrery node` serves the desk stream on `notices.sock`, and it feeds the stream from the controller's `Fleet.WatchDesk`, which the controller's [`deskstream.Hub`](../internal/deskstream/deskstream.go) answers, so every machine's stream carries the notices of the whole fleet. `orrery notices` relays it over ssh to the desk machine, and `orrery desk` shows each notice with `notify-send` and plays its sound with `pw-play` ([`desk.Popup`](../internal/desk/popup.go)).
- The web page. The alert inbox ([`alertinbox.Inbox`](../internal/alertinbox/alertinbox.go)) holds the open alerts that open pages show, and the page reads them through `orrery.v1.Inbox`.
- The phone. The alert inbox ([`alertinbox.Inbox`](../internal/alertinbox/alertinbox.go)) pushes each alert once to each subscription in `push.json`, through its relay, [`push.Publisher`](../internal/push/publish.go). Each payload is one RFC 8291 `aes128gcm` record. A seen on any device sends one clear push to each subscription that has the alert's push.

Every routing event is written to `notices.jsonl`, one JSON line per ping, silence, hold or route.

## Web page

The web page is a Preact application in [`web/src`](../web/src/main.tsx). [`start`](../web/src/main.tsx) loads the panes with `Panes.List`, the sessions and their seq with `Sessions.List`, the headless sessions with `Sessions.ListHeadless`, the changes with `Epics.List` and the host status with `Host.Status`. It opens `Events.Watch` from the newest `seq` and reloads only what an event can change ([`affectsOf`](../web/src/refresh.ts)): a session event reloads the rows, a step session's event reloads the changes, and an agent's streaming text reloads nothing. Every five seconds it lists the changes again and asks `Epics.Get` only for each live change whose listed message changed, which a change's `revision` makes true of any change `Epics.Get` would show, and for the change the page shows. While the tab is hidden it fetches nothing and closes `Events.Watch`, and showing it reloads once and reopens it. It reports the age of the newest input through `Presence.Report`. That report is how the router knows the owner is at the desk. It reads the alert inbox with `Inbox.List` once at load, and again only after a failed read, and takes it through one `Inbox.Take` stream, which feed the notice stack, the notice centre and the bell, and it sends its seen acks as `Inbox.Ack` alerts ([In-app notices](contract.md#in-app-notices)). [`client.ts`](../web/src/client.ts) builds the Connect transport and sends the `X-Orrery-Client` header on each call.

`scripts/build-web.sh` bundles the page with esbuild into `web/build/page`. The flake copies that directory into `internal/webui/dist`, and [`webui.FS`](../internal/webui/webui.go) embeds it, so the `orrery` binary serves the page itself. `serve` returns `index.html` for `/` after the login check and sets a content security policy on each page response. The page's tests run in `just web-check`.

The page knows its own build. `scripts/build-web.sh` bundles the page once with an empty build, takes the sha256 of that `main.js` as the build, bundles it again with the build compiled in as `ORRERY_PAGE_BUILD`, and writes the build to `build.txt` beside it. `serve` reports that file in `Host.Status`, so a tab an earlier `serve` sent sees a build other than its own and reloads itself, once, at the first moment it is hidden and no text box on it holds unsent text ([`watchPageBuild`](../web/src/pagebuild.ts)).

## Android app

The Android app is Kotlin and Jetpack Compose, under [`android/`](../android/app/src/main/kotlin/io/github/joshsymonds/orrery/api/OrreryClient.kt). [`OrreryClient`](../android/app/src/main/kotlin/io/github/joshsymonds/orrery/api/OrreryClient.kt) wraps the Connect clients that `just generate` writes from the same schema, and it sends the same client header the web page sends. The screens cover the pane list and pane, headless sessions, changes, pools and settings. [`SessionScreen`](../android/app/src/main/kotlin/io/github/joshsymonds/orrery/ui/SessionScreen.kt) streams a session's conversation and reconnects as the web page does.

Push uses the UnifiedPush connector ([`PushSetup`](../android/app/src/main/kotlin/io/github/joshsymonds/orrery/push/PushSetup.kt)). [`PushRegistration`](../android/app/src/main/kotlin/io/github/joshsymonds/orrery/push/PushRegistration.kt) sends the endpoint and its keys to `Push.Register`. [`OrreryPushService`](../android/app/src/main/kotlin/io/github/joshsymonds/orrery/push/OrreryPushService.kt) shows only messages that decrypted, and [`PushNotifier`](../android/app/src/main/kotlin/io/github/joshsymonds/orrery/push/PushNotifier.kt) tags each notification by host and pane, so a clear can remove the matching one. The server address is a setting that the app keeps in its preferences, read through [`ServerSettings`](../android/app/src/main/kotlin/io/github/joshsymonds/orrery/ServerSettings.kt).

## Data model

### Store tables

Every table lives in `orrery.db`. The migrations under `internal/store/migrations` create them, and [`internal/store/queries.sql`](../internal/store/queries.sql) holds the queries that `sqlc` turns into typed Go.

| Group | Tables | What a row holds |
|---|---|---|
| Panes and sessions | `sessions` | One row per pane (`kind` empty), per headless session (`kind` `engine`) and per step (`kind` `step`). Ten option columns mirror the pane's options. |
| | `events` | The change log that `Events.Watch` reads. `seq` is the cursor. |
| | `engine_text` | The text so far of each open content block. |
| | `engine_rate_limits` | A session's rejected rate limit, which marks a step as limited. |
| | `due_resumes` | A limited step or change, its reset time, or for a limit with no known reset a probe row resumed on a limit reading or a backoff, and a state of `due` until its automatic resume is done. |
| Notices | `pending_notices`, `pending_notice_ids` | Notices that no rule has ended yet, with the phase each is in. |
| | `pushed_notices`, `pushed_epic_notices`, `pushed_alert_notices` | Kept in the schema; no push is recorded in them now, and each alert's push is kept in `alert_pushes`. |
| Pools | `grants`, `grant_members`, `holds` | Live grants, the members each holds, and owner holds. |
| Steps | `steps` | Each step's prompt, schema, done value, owned paths, gate, gate source, gate needs and model limit. |
| Changes | `epics`, `epic_failures`, `epic_additions`, `epic_requirements`, `epic_premises`, `epic_exclusions`, `epic_alternatives`, `epic_release_steps`, `epic_decisions` | The local execution specification and decisions. |
| | `epic_workflow_nodes`, `epic_node_runs`, `epic_node_checks` | The pinned workflow's nodes, each node run, and each check's result. |
| | `epic_triggers`, `epic_turns`, `epic_turn_decisions`, `epic_questions`, `epic_tells`, `epic_seen`, `epic_sessions` | Planner triggers and turns, questions, tells, the owner's seen mark, and the change calls each session made. |
| | `epic_tasks`, `epic_task_files`, `epic_task_requirements`, `epic_task_contributes`, `epic_task_test_changes`, `epic_task_reviews`, `epic_task_findings` | Each task, its files and requirements, its build reviews and findings. |
| | `epic_reviewers`, `epic_reviews`, `epic_review_verdicts`, `epic_ledger`, `epic_review_rounds`, `epic_closures`, `epic_review_holds` | The end-of-change review: its reviewers, verdicts, ledger, rounds and closures. |
| | `epic_gates`, `epic_gate_lists` | The gates a change defines, with their argv, limit, needs and agent, and the done and review lists that name them. |
| | `epic_release_runs` | Each release run's steps. |
| Evidence | `evidence_runs`, `evidence_artifacts` | Each evidence run and the artifacts it kept. The bytes are in blob files. |
| Contracts | `contracts`, `contract_versions`, `contract_states` | The contract record: each contract, its saved versions and its state changes. Rows only append. |
| Delivery | `delivery_agreements`, `delivery_plans`, `delivery_changes`, `delivery_decisions` | The owner baseline, Plan revisions, Change membership and decision trail. |
| Archives | `archived_notice_history_limits`, `archived_release_integrator_rounds`, `archived_met_at_base`, `archived_met_at_base_drops`, `archived_met_at_base_epics`, `archived_met_at_base_questions` | History a migration removed from a live table, kept whole with the time it was archived. No code reads them; each migration's Down puts its rows back. |

### tmux options

Each pane carries these options. Values are single-line, and an unset option reads as `""` ([Per-pane tmux options](contract.md#2-per-pane-tmux-options)).

| Option | Holds |
|---|---|
| `@orrery_id` | The pane's row id in the store, minted once. |
| `@orrery_state` | `working`, `waiting` or `done`. |
| `@orrery_changed` | Unix seconds of the last state change. |
| `@orrery_seen` | Unix seconds the owner last looked at the pane. |
| `@orrery_question` | The question a waiting pane is asking. |
| `@orrery_summary` | The one-line summary of the pane's work. |
| `@orrery_label` | The pane's label. |
| `@orrery_context` | The context name in the `/ctx/<name>` path of the base URL that the pane's last hook frame carried. |
| `@orrery_tool` | The tool a `PreToolUse` started and no end event has cleared, as JSON. |
| `@orrery_turn_start` | Unix seconds of the newest prompt, which moves on every prompt. |
| `@orrery_claude_session` | The Claude Code session id. |
| `@orrery_transcript` | The transcript path. |
| `@orrery_command` | The name Claude Code runs under in the pane, read from `#{pane_current_command}` at each registry update that binds the pane. A pane whose foreground no longer matches it has lost its Claude. |
| `@orrery_dir` | The project directory, set on the session rather than the pane. |

### Files on disk

Paths follow the XDG base directories, with the fallbacks that [`store.Path`](../internal/store/store.go) and [`protocol.SocketPath`](../internal/protocol/protocol.go) give.

| Path | Written by | What it holds |
|---|---|---|
| `$XDG_RUNTIME_DIR/orrery/orreryd.sock` | `orrery node` on each machine | The daemon socket of that machine. It takes hook frames, one JSON line each, and the reports that `serve` and the CLI send. |
| `$XDG_RUNTIME_DIR/orrery/notices.sock` | `orrery node` on each machine | The desk stream. |
| `$XDG_RUNTIME_DIR/orrery/sessions.sock` | `orreryd --sessions` | The session services, at mode `0600`. The controller's node dials it, and each remote host's node reaches it through the relay. |
| `$XDG_STATE_HOME/orrery/orrery.db` | `orreryd`, read by `serve` | The store, with its `-wal` and `-shm` files beside it. |
| `…/orrery/push.json` | `orrery serve` (`Push.Register`, `Push.Unregister`), read by `orreryd` | Web Push subscriptions. |
| `…/orrery/notices.jsonl` | `orreryd` | The notice log. |
| `…/orrery/archive.jsonl` | the tree's `X` and `D` keys | Closed Claude panes, for resume. |
| `…/orrery/holders/<session>/` | `orrery holder` | `holder.sock`, `holder.lock`, `holder.json` (pids), `stdout-<offset>` segments and `exit.json`. |
| `…/orrery/step-worktrees/`, `…/orrery/task-worktrees/`, `…/orrery/evidence-worktrees/`, `…/orrery/node-check-worktrees/` | `orreryd` | Git worktrees for steps, for each task's build, for evidence runs and for node checks. |
| `…/orrery/gates/` | `orreryd` for the logs; each machine's node for its gate holders | Gate holders, under `holders`, and gate logs, under `logs`. |
| `…/orrery/evidence/blobs/` | `orreryd` | Evidence bytes, named by their SHA-256. |
| `$XDG_CONFIG_HOME/orrery/roles.toml` | the Nix module | Which agent each role runs under. |
| `$XDG_CONFIG_HOME/orrery/pools.toml` | written by hand (the Nix module does not write it) | The machine's pools, read by each `run` and `gate`. |
| `.orrery/project.toml`, `.orrery/workflows/<name>.yaml` | the repository | Project pools, gates, reviewers, release and declared migrations, and workflow files. |

`…` stands for the state directory, the directory that holds `orrery.db`.

## Design decisions

Each row gives a decision, its reason, and the code that carries it. A reason is one that the package comments or the contract state, or the direct effect of the rule.

| Decision | Reason | Code |
|---|---|---|
| Pane state lives in tmux options on the pane's machine, and each host's node reports a copy to the controller. | tmux owns the panes, so the options outlive the node. The reports carry the same values to the controller, which keeps the rows in the store, so a restart of either leaves them as they were. | [`state.ApplyPane`](../internal/state/pane.go), [`store.Store.SyncServer`](../internal/store/sync.go) |
| Every host's panes and notices take one path, the controller's own node's included, keyed by host: the notice, the closure check, the summary, the done judge, the done view and autoseen. | A host's pane transition routes by the same rules whichever machine holds the pane, so none of these depends on where the pane runs. | [`cmd/orreryd.relay.observeRemote`](../cmd/orreryd/remotenotice.go) |
| The hook gives its frame 20 ms and drops it on a slow daemon. | A hook runs inside Claude Code, and a daemon that is slow or absent must not hold up the session. | [`hook.deliver`](../internal/hook/hook.go) |
| The summarizer's own events and headless sessions' hook events are not sent. | The summarizer's `claude` and each orrery-started session carry an environment marker that the hook checks, so neither is applied as a pane's turn. A headless session reports its state through its own stream. | [`cmd/orrery.runHook`](../cmd/orrery/main.go) |
| The store is an ordered change log with a cursor. | A client that drops a stream resumes from its last `seq`, and a server that restarts loses no event the store holds. | [`eventsServer.watch`](../internal/server/events.go), [`store.Reader`](../internal/store/reader.go) |
| `serve` reads the store and never writes it. | Only the daemon writes, so the rules and the locks for sessions, changes and pools sit in one process. | [`store.NewReader`](../internal/store/reader.go), [`controlServer.Say`](../internal/server/control.go) |
| One goroutine stores the engine's ops. | Sessions never hold the store's locks. | [`enginehost.Writer`](../internal/enginehost/writer.go) |
| Claude runs in stream-json mode with permission requests sent to the host. | A question becomes an event that clients watch, and the host answers it through the session socket. | [`session.Command`](../internal/engine/session/command.go) |
| Each child runs under its own holder process. | The child's output is spooled to disk, and the node of the next start's machine attaches at its replay offset, which the controller follows. With `--holder-scope` the holder outlives a shutdown, and keeps its child however long orreryd stays down, until the holder's directory under the state directory is removed or replaced. | [`holder.Launch`](../internal/holder/launch.go), [`holder.Reattach`](../internal/holder/reattach.go), [`holder.Run`](../internal/holder/holder.go) |
| An idle session stops after ten minutes, and its row keeps its state. | The stop ends the session's process and records nothing, so the next `Say` resumes the session from its Claude id. | [`enginehost.Manager`](../internal/enginehost/manager.go) |
| A notice goes to the desk while the owner is at it, and to the phone when away. | The desk window and the five-minute escalation keep the phone quiet while the owner is looking. | [`route.Router`](../internal/route/route.go) |
| A plain `done` is judged before it pings the phone. | A `done` does not always need the owner. The judge decides which ones need the phone, and an unneeded one goes out quiet. | [`donejudge.Judge`](../internal/donejudge/judge.go) |
| Push payloads are encrypted for each subscription. | A push relay sees only ciphertext. | [`push.Publisher`](../internal/push/publish.go), [`push.Encrypt`](../internal/push/encrypt.go) |
| The server admits only loopback addresses, named logins and client headers. | The surface is reachable only through the local proxy, and a cross-origin page cannot add the client header. | [`server.Listen`](../internal/server/server.go), [`server.HeaderClient`](../internal/server/server.go) |
| One proto schema generates the Go, TypeScript and Kotlin clients. | The clients share one source for each message's shape, and `gen-diff` fails when a generated client drifts from it. | [`orrery.v1`](../proto/orrery/v1/orrery.proto) |
| A change pins its workflow text and its sha256 at the base. | A later edit to the repository's workflow file does not affect an execution already running. | [`workflow.Load`](../internal/workflow/load.go) |
| Each node's decision is a pure function of the change's rows. | The same rows give the same action. The crash-point test checks that a kill and restart at each action reaches the rows of an uninterrupted run. | [`kinds`](../internal/kinds/kinds.go), [`TestCrashPointRestartsToTheUninterruptedRows`](../internal/build/crashpoint_test.go) |
| Integration writes refs by compare-and-swap. | A candidate is created only if its ref is absent, and the branch moves only from the commit it expects, so a concurrent move fails instead of being overwritten. | [`compose.Compose`](../internal/compose/compose.go) |
| A task commit that weakens tests is refused. | A build cannot pass by editing the tests that its requirements rely on. | [`guard.Check`](../internal/guard/git.go) |
| The planner does not resume a release its judge stopped with a verdict. | The planner grades its own change, so where it disagrees with the release judge it asks the steerer, and only the steerer or the owner resumes the release. | [`store.resumeReleaseByPlanner`](../internal/store/release_controls.go) |
| A read-only step runs in a detached worktree at its start commit. | A checkout that moves during a read-only step fails its return, which is sent back to restore the checkout, so a reviewing step cannot change the tree it reviews unnoticed. A writing step never runs in the main working tree. | [`addReadOnlyStep`](../internal/enginehost/step.go) |
| Gates and steps take members through a broker grant. | Projects on one machine take turns with the members they share, and a restart restores the grants that were live. | [`grants.Broker`](../internal/grants/broker.go), [`Broker.Restore`](../internal/grants/broker.go) |
| Pool files merge, and a pool or member that two files define is refused. | A grant always comes from one definition of a pool. | [`pools.Merge`](../internal/pools/config.go) |
| A pane closes only after its Claude conversation is archived. | The archive keeps the session id, so `orrery open` can resume the conversation after the pane is gone. | [`closer.Close`](../internal/closer/closer.go) |
| Every routing event is logged as one JSON line. | An owner can see after the fact why a notice was held, sent, or ended. | [`route.Log`](../internal/route/log.go) |
