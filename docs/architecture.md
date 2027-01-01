# Vada architecture

This document explains how Vada works in this tree: which processes run, what they share, and how a Claude Code session's state, a headless session's turn and a step move between them. It is written for an engineer who reads the code next. Links name the Go, Kotlin or TypeScript symbol or package that carries each behaviour, and point at the file that defines it.

Wire formats, option values, file modes and exit codes live in [the reference](reference.md). This document points there instead of repeating it. [The engine protocol findings](engine-protocol.md) record what the Claude Code stream-json protocol does, as a recording showed it.

## Evaluation

[Native campaigns](eval.md) run in the CLI. The private evaluator keeps historical evidence, trial records and grading
separate from each candidate. It uses the existing Steps and Changes services on an isolated controller and reads
attributable charges from its usage ledger. Production Delivery defaults and publication state are unchanged.

## Software delivery

The [delivery responsibilities](delivery/state.md) can span sessions. The controller serves the
[private operations](delivery/operator.md) alongside the [steps](#steps) it uses for execution. The local
session listener uses the Unix peer and holder records to identify the caller. The fleet relay exposes
Delivery actions and inspection for roles, and requires a node-verified session for Control. The controller
checks the current generation, execution intent and responsible invocation before accepting a decision.

The separate `Designs` service accepts conversational submissions and scoped reads on the session socket
and the fleet relay. The node verifies the caller against its local holder, replacing any supplied
attestation. The relay identifies the node and the controller checks the session's host and kind.
The controller records owner provenance at prompt intake. A conversational Director cites that message
when choosing draft, agreement or implementation for each Design. An appointed Director instead
references the latest owner message on its assigned Design. New agreements use the same generation,
Git retention and scheduling rules as the private owner command.

The [project Shipper](delivery/shipping.md#before-the-first-design) and
[Scheduler](delivery/fleet-scheduling.md) share the verified Git project identity. For one message
covering both, the Shipper records the project, words and requested changes before applying them.
The Scheduler records its own decision against the same message and project. Each can recover a
committed decision after interruption. A conversational START with publication owed records the
resolved audience, limits and a generation-specific delivery mandate. The controller checks current
repository limits again for each source before delegated dispatch and confirmation.

[Design Review](delivery/operator.md#optional-design-review) reserves six parallel Review tasks on the
draft operation. The controller verifies owner excerpts against the conversation and project quotations
against the base. Only those excerpts reach the independent acceptance brief. The Director can await
the sealed steps and record one synthesis. A change to the proposed commitments commissions two
fresh scope Reviewers. The Director resolves their concerns before adopting that revision.
The Design keeps these Findings
apart from Candidate Review. Revising the draft retires obsolete tasks. The current agreement retains
its own execution authority and fulfillment path.

Each Design has a PostgreSQL version and a protobuf record. The controller serializes decisions on one Design.
A write commits the decision, the roles or notices it makes due, and the operation receipt together. The
controller wakes on startup, on those commits and on step updates. It reads open Designs, looks up the
reserved step ID before starting work and delivers a notice with the same prompt ID on recovery.
The step record holds the provider execution. The Design retains its references, work and interpretation.
A session transcript can disappear without taking the agreement or the next responsibility with it.

For [durable commands](delivery/durable-execution.md) the Design records ordered obligations,
attempt identity, conditions and batch membership. An independent local worker holds a filesystem
lease and writes private progress and receipts. The controller can die on either side of process
creation. A persistent acceptance marker prevents duplicate starts. Open Design scans recover missed
notifications. An unavailable receipt can leave the outcome uncertain. The source approval and
private binding snapshot are separate from model-visible evidence.

[Scheduling](delivery/fleet-scheduling.md) adds a versioned PostgreSQL fleet ledger and roster.
A Design or ordinary session plan records the consumer. The ledger admits the physical attempt.
The source host and Git common directory identity group linked checkouts for scheduling policy.
Remote snapshots report both common and worktree directory identities. For a
[configured checkout](command-placement.md#schedule-from-a-new-project), the source node also
verifies committed inputs. The controller matches the checkout and revision to the snapshot.
Submitting a Design with `repository: "."` separately retains its Git base for the Shipper
and preserves the original scheduling identity. The approved worktree
retains its separate environment, private input permissions and spending account. A private order pins the
source and an optional claim identifies equivalent work. Both local and remote placements use
the command node's staging, acceptance lease, preparation, cancellation and receipt operations.
The node acknowledgment starts accounting. Cleanup releases the reservation. The retained
result store checks project permission again before serving another consumer.

The controller records an Engineer's [capture wait](delivery/operator.md#verification-during-assembly)
against the logical operation. The physical attempt can have other consumers. A contribution arriving
first can transfer the pending wait to the next assembler. Completion then updates that Engineer
without starting another. A Director handoff for stranded work is keyed to the return in Design
history, so replaying reconciliation does not create another turn.

An Engineer and each Implementer work in linked Git worktrees. The controller checks ancestry and ownership
and retains exact revisions under Git refs. Static Reviewers share a read-only checkout of the assembled
commit on each host. Experiments and writers keep separate worktrees. [Bounded Review](delivery/bounded-review.md) stores assignments, mapped ranges, coverage gaps and outcomes
in the Design. The controller joins sealed returns, using the same step IDs
after restart. Before routing a new correction batch, it checks the proposed obligations through the
same pair of independent Reviewers. A separate Reviewer adjudicates disputed corrections only.
Each scope Reviewer records expectations before it can read the comparison. Both receive restricted
views of the subject without upstream rationales, ratings or sibling reports. Publication records intent before installation, then records destination observations. A restart
cannot infer success from an attempt. For [shipping across Designs](delivery/shipping.md) each repository
has one more record, its lane, which serializes release decisions. The controller commits a batch there first, then
its Release in the record that ships it, then the receipt in every member Design. Each step finds what an earlier
one did, so a restart can repeat all of them. The Director records fulfillment against actual Releases. Closed records
remain readable by ID and leave the recovery scan once outstanding executions are accounted for.

A [delegated Shipper](delivery/operator.md#delegate-delivery) uses the same command workers as verification,
in a fresh checkout of the accepted revision. The controller binds each attempt to the Release batch and its
source Designs' effective owner instructions. The lane retains explicit repository mandates and withdrawals
after their recording Designs close. Submission and dispatch check the lane together with current Design records,
including decisions the lane has yet to retain. A separate successful
inspection supplies the Observation behind the Shipper's confirmation. The controller checks provenance and
ordering. The Shipper interprets the result. Privileged operations and independent supervision remain with
the execution host and the project.

## What Vada is

Vada is built as two binaries from this tree:

- `vada` ([`cmd/vada`](../cmd/vada/main.go)) is the client. Claude Code uses `hook cron` for cron tools. Plain `hook` discards stdin. People run its other subcommands, among them `tree`, `list`, `open`, `send`, `seen`, `session`, `tool`, `mcp`, `serve`, `events`, `notices`, `desk` and `node`.
- `vada node` is the host agent, and every machine that runs work runs one, the controller's own included. It binds the machine's daemon socket and `notices.sock`, applies session registry updates to local tmux panes, runs the machine's holders, sessions, steps and work, and takes that work from the controller. On the controller's machine it runs in the controller form (`--session-socket`), which dials the controller's `sessions.sock` directly, with no relay and no secret file. Every other machine runs the remote form, which reaches the controller through its relay: the node's own `sessions.sock` forwards each call there ([`hostrelay.Forward`](../internal/hostrelay/forward.go)). A call made while the controller cannot be dialed, as while `vadad` restarts, waits in the forwarder until the controller is back or its caller goes.
- `vadad` ([`cmd/vadad`](../cmd/vadad/main.go)) is the controller. It binds only `sessions.sock`, keeps a PostgreSQL store, routes notices to the desk and the phone, and sends each host its work through that host's inbox. With `--sessions` it also runs headless sessions and steps, each on the host it names. It drives no holder and no host work on its own machine, and no tmux there except to read and decline the questions of the controller's own panes. The reference's [vadad](reference.md#vadad) section names that exception.

## Components

```mermaid
flowchart LR
  subgraph tmuxSrv ["tmux server on each machine"]
    pane["Claude Code in a pane"]
    opts["tmux pane options (@vada_*)"]
  end
  hook["vada hook cron"]
  node["vada node per machine: daemon socket, notices.sock, panes and work"]
  holder["vada holder per session, on its host"]
  child["provider process"]
  sess["vadad sessions.sock services"]
  store[("PostgreSQL store")]
  router["notice router"]
  desk["desk stream notices.sock on each machine"]
  pushes["Web Push publisher"]
  relay["push endpoint"]
  serve["vada serve Connect over HTTP"]
  page["web page in a browser or vada-desktop"]
  app["Vada for Android"]
  cli["vada events and vada session"]

  pane -- "hook JSON on stdin" --> hook
  hook -- "cron RPC via sessions.sock" --> sess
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
  serve -- "reads events, sessions and host reports" --> store
  serve -- "calls panes and work through each host's inbox" --> sess
  serve -- "reports input through the node's daemon socket" --> node
  page -- "Connect" --> serve
  app -- "Connect" --> serve
  cli -- "Connect" --> serve
```

Arrows point the way data moves. The store has one writer, `vadad`. The serve process reads the store and never writes it, so every change to a session or a step passes through `vadad`. The controller's own machine has its node, which is a host like any other: its panes, sessions and work reach `vadad` through the node's reports and inbox, under the controller's one name, which is the name `hosts.toml` gives, or the machine's host name when the file sets none. The phone and the web page both reach `vada serve` over Connect, and `serve` runs on a loopback address behind a proxy.

## CLI and hook

A pane's state is read from `~/.claude/sessions/<pid>.json` and from the session's transcript, which Vada watches under inotify, so no hook event reports state. An entry that reads `busy` after its transcript shows the turn ended is held: Claude Code keeps the entry busy while a background agent, workflow or teammate runs, so the pane stays `working` with `@vada_held` set and no turn running, until the turn that task's end starts ends (`state.held`). The only hook the user's settings register is `vada hook cron`, which answers the cron tools (see [Claude Code hook settings](reference.md#claude-code-hook-settings)). Plain `vada hook` is a no-op kept for one release: it reads its stdin to the end, prints nothing, sends no frame and exits 0.

[`state.ApplyPane`](../internal/state/pane.go) maps each session registry update to a pane state:

| Registry status | Pane state |
|---|---|
| `busy` | `working` |
| `waiting` | `waiting` |
| `idle` or `shell` | `done` for a pane that was `working` or `waiting`; any other pane is left as it is |
| no entry for the pane | unsets the pane's state options |

The full rules, including what a pane stores as its question, are in [Pane state](reference.md#1-pane-state) and [Per-pane tmux options](reference.md#2-per-pane-tmux-options).

Commands that read or change tmux go through [`tmuxctl.Client`](../internal/tmuxctl/tmuxctl.go). It runs the `tmux` binary with an argument vector and never through a shell, and `-L` or `-S` selects the server. `vada mcp` serves the step, schedule, Goal and model tools to an agent session over MCP on stdin and stdout ([`stepmcp`](../internal/stepmcp/tools.go)).

## vadad and the store

The [`vadad` serve path](../cmd/vadad/main.go) opens the push store and the notice log, and serves `sessions.sock`, which is the only unix socket it binds. It binds no daemon socket and no `notices.sock`: each machine's `vada node` binds those, and the controller's node binds them on the controller's machine, beside `sessions.sock`, and dials it directly. Once the store is open, `vadad` renames each row stored under the machine's host name to the controller's one name, and names each row that reads no host, before anything reads them. It then attaches the store to the notices and the router. With `--sessions` it then starts the session services on `sessions.sock`, which listens only after the store is open. Shutdown runs the same steps in reverse, and the desk hub closes last, after the notices that post to it.

The store is a dedicated PostgreSQL 18 database on a private local Unix socket ([`store.Open`](../internal/store/store.go)). The reference's [Store](reference.md#store) section gives its location file and roles. [`store.ErrTooNew`](../internal/store/store.go) refuses a database whose schema the binary does not accept. The store has three kinds of reader and writer:

- The hosts' reports. Each host's pane rows come from its reports, the controller's own node's included: [`store.Store.SyncServer`](../internal/store/sync.go) syncs one host's panes on one tmux server in one transaction and deletes the rows of panes that are gone. It does not prune. No pane row is read from tmux by `vadad`. Once its start has succeeded, `vadad`'s tidy runs [`store.Store.Prune`](../internal/store/sync.go) every ten seconds, which prunes events older than 14 days, always keeping the newest, and the settled inbox rows and stale engine sessions past the same cutoff, in batches.
- The engine writer. [`enginehost.Writer`](../internal/enginehost/writer.go) is the one goroutine that stores headless session ops. It stores every queued op each tick, in one call, so sessions never hold the store's locks.
- Readers. `vada serve` uses a read-only PostgreSQL pool through [`store.NewPooledReader`](../internal/store/reader.go). Serve's reader holds connections to the store. Stop serve before restoring PostgreSQL. Stop vadad before replacing the database. This is the controller service that runs `vadad`. Start both after verifying the restored controller.

## tmux panes

A pane's state is stored in `@vada_*` options on the pane, set with `set-option -p`. The one session-scoped option is `@vada_dir`, which records a project session's directory. [Per-pane tmux options](reference.md#2-per-pane-tmux-options) lists each option, and the [data model](#data-model) below repeats the list with the store columns that mirror them. tmux owns the panes, so these options survive a restart of the node that writes them. Every reader on a machine, such as the tree and `vada list`, reads the same values from that machine's tmux server. `serve` reads each host's panes from the reports that host's node stored, and never from tmux.

The pane tree, which `vada tree` runs ([`tui.Run`](../internal/tui/tui.go)), groups panes by project and marks each with its state. Its keys are in [Tree keys](reference.md#tree-keys). `vada open` finds a project's session through `@vada_dir` and creates the session when none exists. Several other pieces act on panes on the machine the pane runs on:

- [`closer.Close`](../internal/closer/closer.go) archives each Claude pane before the pane closes, so the conversation can be resumed later. [`archive`](../internal/archive/archive.go) keeps those records.
- [`autoseen.Viewing`](../internal/autoseen/autoseen.go) marks a pane seen when it finishes while a client shows its window with input in the last 30 seconds.
- [`tmuxconf.Print`](../internal/tmuxconf/tmuxconf.go) prints the tmux plugin: the bindings for the tree and the directory shell, the status-line counts, the pane border, and the hooks that mark panes seen.
- [`summary.Summarizer`](../internal/summary/summary.go) runs `claude -p` with `VADA_SUMMARIZER` set, which writes each pane's summary and label. A `done` notice waits for the summary of the turn it ends.

## Placement and continuity

The controller keeps the conversation, Design and command records. Fleet nodes own the running holders,
checkouts and execution receipts. Choose the operation by what should move.

| Owner intent | What changes | What survives |
|---|---|---|
| [Move a conversation](session-placement.md) | Host or harness of the next turn | Conversation ID, messages, Goals, pending obligations and prior evidence |
| [Run a command elsewhere](command-placement.md) | Execution host of one operation | Caller placement, command ID and receipt across reconnection |
| [Place a Design](delivery/placement.md) | Host for new native role launches, preparation and checks | Agreement generation, retained commits, existing Review, authority and execution intent |

A host name alone cannot reproduce a working directory. [Workspace transfer](portable-workspaces.md)
preserves Git inputs independently of the source checkout. An ordinary move includes working changes.
Delivery starts a successor from its retained revision. Existing command attempts keep their original
hosts. A new placement never authorizes a second copy of a running command.

Verify the running revisions of the client, controller and participating nodes before using the
new operations. A node must understand both the command operation and the launch generation.
A node can go first only if it can still register and work with the running controller. Otherwise
coordinate the upgrade and verify that existing work keeps its original identity.

## Headless sessions

With `--sessions`, `vadad` runs Claude Code itself, each session on the host its row names. Each session is one `claude` process in stream-json mode, started with `-p`, `--permission-prompt-tool stdio` and the `bypassPermissions` mode ([`session.Command`](../internal/engine/session/command.go), [`holderhost.PermissionMode`](../internal/holderhost/local.go)). A question or permission request arrives as a stream event that the host answers. The session never waits on a terminal.

Each child runs under its own holder on its host, the process that `vada holder` runs ([`holder.Launch`](../internal/holder/launch.go)), which the host's `vada node` starts. The holder spools the child's stdout to disk and keeps the child's stdin open for writes from its node. The node attaches at an offset, acknowledges what it has consumed, and attaches again after a restart ([`holder.Reattach`](../internal/holder/reattach.go), [`holder.Spool`](../internal/holder/spool.go)). The controller never opens a holder's spool itself. [`enginehost.Manager`](../internal/enginehost/manager.go) owns the live sessions on the controller. It starts and resumes each session through its host's inbox, sends prompts, pumps each stdout line that the host's follow delivers into the store, and stops sessions that stay idle.

A headless session is in one of seven states. `working`, `waiting` and `done` are also pane states. `stopped`, `failed`, `interrupted` and `lost` belong to sessions only ([States](reference.md#states)).

### One turn

The sequence below follows one prompt from a client to the streamed reply. The web page and the phone send the prompt through `Control.Say`. `vada session say` sends the same call to the session socket directly. The prompt is stored before it is sent, and each stdout line is stored in one write with its consumed offset, so a crash stores a line completely or not at all.

```mermaid
sequenceDiagram
  participant C as Client page or CLI
  participant S as vada serve
  participant D as vadad Engine service
  participant M as session manager
  participant W as engine writer
  participant DB as store
  participant N as vada node on the session's host
  participant H as vada holder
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

`vada serve` answers HTTP on a loopback address. [`server.Listen`](../internal/server/server.go) refuses any address whose host is not a loopback IP literal. A proxy such as `tailscale serve` sets the `Tailscale-User-Login` header, and the guard in [`server.New`](../internal/server/server.go) admits only the logins that `--allow-login` names. Every Connect request must also carry the `X-Vada-Client` header ([`server.HeaderClient`](../internal/server/server.go)). The server sends no CORS headers, so a page on another origin cannot add that header. The guard runs before routing, and each refusal gets a 403 with no Connect response.

The services split by where their data lives:

- Read from the store: `vada.v1.Sessions` and `vada.v1.Events`. `Events` is the stream that clients resume from a cursor.
- Served from the store, the hosts' reports, tmux, local files or the daemon socket: `vada.v1.Panes` (every host's panes from the stored reports, and each pane's screen and transcript through that host's inbox), `vada.v1.Host` (each host's stats from its stored health), `vada.v1.Picker` (tmux on the controller's machine), `vada.v1.Presence` (input reports, sent to the controller's machine's daemon socket) and `vada.v1.Push` (subscriptions in `push.json`).
- Forwarded to `vadad` on `sessions.sock`: `vada.v1.Control`, `vada.v1.Schedules` and `vada.v1.Steps`. [`controlServer.Say`](../internal/server/control.go) is one example. It refuses a step id and forwards the call with a timeout.

The schema is in [`vada.v1`](../proto/vada/v1/vada.proto), with [`inbox.proto`](../proto/vada/v1/inbox.proto), [`notice.proto`](../proto/vada/v1/notice.proto) and the account and usage schemas beside it. The engine's own services, which `vadad` serves on its private socket, are in [`proto/vada/engine/v1`](../proto/vada/engine/v1/engine.proto). `just generate` writes the Go clients to `internal/gen`, the TypeScript clients to `web/src/gen` and the Kotlin clients to the Android source tree. `just gen-diff` fails when any of them drifts from the schema.

## Stream reconnect

[`Events.Watch`](../internal/server/events.go) is the stream that tracks changes across the tree. Each stored change has a `seq`, and a client asks for everything after the last `seq` it wrote. [`eventsServer.watch`](../internal/server/events.go) reads up to 100 events per store read, sends each one, and then waits until vadad's change feed reports a change before it reads again. Each stream subscribes before its first read, and all streams of a `serve` share one `Changes.Watch` call. When that call ends or fails, it is reopened after one second, and each stream reads once more from its own cursor. After a read that is not full, it also sends an `EngineText` for each open block whose text changed since the stream last sent it. Each send has a 10-second deadline, and a stream that cannot send ends alone.

Each store read is checked against the cursor before its events are sent. [`checkCursor`](../internal/server/events.go) answers `out_of_range` when the cursor is past the newest event, or when it is older than the log, which pruning makes possible after 14 days. When `serve` shuts down, each stream ends with `unavailable` and the message `serve is shutting down`, so a client knows to reconnect with its last `seq`.

The sequence below shows a stream that drops and resumes from its cursor.

```mermaid
sequenceDiagram
  participant P as Web page
  participant S as vada serve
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
- `vada events` reopens after an `Unavailable` end from the last `seq` it wrote, for as long as 60 seconds pass with no message. `vada session --url ... watch` also reopens from the last `seq` it wrote ([Connect API](reference.md#connect-api)).
- The Android session screen, in [`SessionScreen`](../android/app/src/main/kotlin/io/github/joshsymonds/vada/ui/SessionScreen.kt), reopens its conversation stream one second after any end, from the last delta it holds.

A stream keeps no state that a reconnect would lose. The store holds every event that a cursor can name, and a new stream sends the text of each unfinished block on its first caught-up read.

## Steps

A step is an agent loop that ends with a checked status. [`Steps.Start`](../internal/enginehost/step.go) checks the request, uses a named role or an [ad hoc provider assignment](provider-sessions.md), and starts one headless process of kind `step`. A read-only step runs in a detached worktree at its start commit, added by [`addReadOnlyStep`](../internal/enginehost/step.go). A writing step runs in a linked worktree, and the main working tree is never a step's workspace.

When a step returns, the mechanical checks run on the return and its commit, and a failed check is sent back to the step ([Step lifecycle](reference.md#step-lifecycle)). A step that a usage limit holds keeps its row. The owner's resume prompt, or the due pass once the limit's reset has passed, sends the step its resume prompt. A step's end goes back to the conversation or parent step that started it. A checked return establishes execution status; the [delivery model](delivery/interfaces.md) keeps that separate from a Review decision.

## Notices and push

A notice is a pane that turns `waiting` or `done`, a headless session that needs the owner, a usage limit, or an alert. [`route.Router`](../internal/route/route.go) decides where each notice goes, by rules in a fixed order ([Notice routing](reference.md#notice-routing)):

- A turn that ends while a background agent or workflow runs makes no `done`: the pane or headless session stays `working`, held, until the turn that task's end starts ends.
- A notice is held while its pane is watched, that is, while a client shows its window with input in the last 30 seconds, or while `serve` has read the pane in the last 30 seconds. The router checks again every five seconds.
- An unwatched `done` is judged first. [`donejudge.Judge`](../internal/donejudge/judge.go) asks Haiku whether the turn needs the owner. An answer of not needed sends a quiet desk notice and a silent push.
- A needed notice goes to the desk stream and the web page when the owner's web input is within the last two minutes. It goes to the phone after five minutes unseen. Otherwise it goes to the desk and the phone at once.

Each sink has its own transport:

- The desk. Each machine's `vada node` serves the desk stream on `notices.sock`, and it feeds the stream from the controller's `Fleet.WatchDesk`, which the controller's [`deskstream.Hub`](../internal/deskstream/deskstream.go) answers, so every machine's stream carries the notices of the whole fleet. `vada notices` relays it over ssh to the desk machine, and `vada desk` shows each notice with `notify-send` and plays its sound with `pw-play` ([`desk.Popup`](../internal/desk/popup.go)).
- The web page. The alert inbox ([`alertinbox.Inbox`](../internal/alertinbox/alertinbox.go)) holds the open alerts that open pages show, and the page reads them through `vada.v1.Inbox`.
- The phone. The alert inbox ([`alertinbox.Inbox`](../internal/alertinbox/alertinbox.go)) pushes each alert once to each subscription in `push.json`, through its relay, [`push.Publisher`](../internal/push/publish.go). Each payload is one RFC 8291 `aes128gcm` record. A seen on any device sends one clear push to each subscription that has the alert's push.

Every routing event is written to `notices.jsonl`, one JSON line per ping, silence, hold or route.

## Web page

The web page is a Preact application in [`web/src`](../web/src/main.tsx). [`start`](../web/src/main.tsx) loads the panes with `Panes.List`, the sessions and their seq with `Sessions.List`, the headless sessions with `Sessions.ListHeadless` and the host status with `Host.Status`. It opens `Events.Watch` from the newest `seq` and reloads only what an event can change ([`affectsOf`](../web/src/refresh.ts)): a session event reloads the rows, and an agent's streaming text reloads nothing. While the tab is hidden it fetches nothing and closes `Events.Watch`, and showing it reloads once and reopens it. It reports the age of the newest input through `Presence.Report`. That report is how the router knows the owner is at the desk. It reads the alert inbox with `Inbox.List` once at load, and again only after a failed read, and takes it through one `Inbox.Take` stream, which feed the notice stack, the notice centre and the bell, and it sends its seen acks as `Inbox.Ack` alerts ([In-app notices](reference.md#in-app-notices)). [`client.ts`](../web/src/client.ts) builds the Connect transport and sends the `X-Vada-Client` header on each call.

`scripts/build-web.sh` bundles the page with esbuild into `web/build/page`. The flake copies that directory into `internal/webui/dist`, and [`webui.FS`](../internal/webui/webui.go) embeds it, so the `vada` binary serves the page itself. `serve` returns `index.html` for `/` after the login check and sets a content security policy on each page response. The page's tests run in `just web-check`.

The page knows its own build. `scripts/build-web.sh` bundles the page once with an empty build, takes the sha256 of that `main.js` as the build, bundles it again with the build compiled in as `VADA_PAGE_BUILD`, and writes the build to `build.txt` beside it. `serve` reports that file in `Host.Status`, so a tab an earlier `serve` sent sees a build other than its own and reloads itself, once, at the first moment it is hidden and no text box on it holds unsent text ([`watchPageBuild`](../web/src/pagebuild.ts)).

## Android app

The Android app is Kotlin and Jetpack Compose, under [`android/`](../android/). [`VadaClient`](../android/app/src/main/kotlin/io/github/joshsymonds/vada/api/VadaClient.kt) wraps the Connect clients that `just generate` writes from the same schema, and sends the `X-Vada-Client` header on each call. The screens cover the pane list and pane, headless sessions and settings. [`SessionScreen`](../android/app/src/main/kotlin/io/github/joshsymonds/vada/ui/SessionScreen.kt) streams a session's conversation and reconnects as the web page does.

Push uses the UnifiedPush connector ([`PushSetup`](../android/app/src/main/kotlin/io/github/joshsymonds/vada/push/PushSetup.kt)). [`PushRegistration`](../android/app/src/main/kotlin/io/github/joshsymonds/vada/push/PushRegistration.kt) sends the endpoint and its keys to `Push.Register`. [`VadaPushService`](../android/app/src/main/kotlin/io/github/joshsymonds/vada/push/VadaPushService.kt) shows only messages that decrypted, and [`PushNotifier`](../android/app/src/main/kotlin/io/github/joshsymonds/vada/push/PushNotifier.kt) tags each notification by host and pane, so a clear can remove the matching one. The server address is a setting that the app keeps in its preferences, read through [`ServerSettings`](../android/app/src/main/kotlin/io/github/joshsymonds/vada/ServerSettings.kt).

## Data model

### Store tables

Selected tables in the controller PostgreSQL store are shown below. `sqlc` generates typed Go from [`queries.sql`](../internal/store/queries.sql) and the [query files](../internal/store/queries/).

| Group | Tables | What a row holds |
|---|---|---|
| Panes and sessions | `sessions` | One row per pane (`kind` empty), per headless session (`kind` `engine`) and per step (`kind` `step`). Ten option columns mirror the pane's options. |
| | `events` | The change log that `Events.Watch` reads. `seq` is the cursor. |
| | `engine_text` | The text so far of each open content block. |
| | `engine_rate_limits` | A session's rejected rate limit, which marks a step as limited. |
| | `due_resumes` | A limited step, its reset time, or for a limit with no known reset a probe row resumed on a limit reading or a backoff, and a state of `due` until its automatic resume is done. |
| Notices | `pending_notices`, `pending_notice_ids` | Notices that no rule has ended yet, with the phase each is in. |
| Schedules | `project_schedules`, `project_schedule_runs` | A project's schedules with their next due time, and the conversation each run started. |
| Steps | `steps` | Each step's prompt, schema, done value, owned paths, stage, checks and caller. |
| | `caller_events` | Delivery marks. The `pending_steps` view derives outstanding work from the step and its caller's marks. |
| Delivery | `deliveries`, `delivery_history`, `delivery_outputs` | One current snapshot per Design, append-only history and receipts by version, and separately stored Observation bodies. |

### tmux options

Each pane carries these options. Values are single-line, and an unset option reads as `""` ([Per-pane tmux options](reference.md#2-per-pane-tmux-options)).

| Option | Holds |
|---|---|
| `@vada_id` | The pane's row id in the store, minted once. |
| `@vada_state` | `working`, `waiting` or `done`. |
| `@vada_changed` | Unix seconds of the last state change. |
| `@vada_seen` | Unix seconds the owner last looked at the pane. |
| `@vada_question` | The question a waiting pane is asking. |
| `@vada_summary` | The one-line summary of the pane's work. |
| `@vada_label` | The pane's label. |
| `@vada_context` | The proxy context from the applicable stamp or session base URL. |
| `@vada_tool` | The newest open tool call from the transcript, as JSON. |
| `@vada_turn_start` | Unix seconds of the newest prompt, which moves on every prompt. |
| `@vada_claude_session` | The Claude Code session id. |
| `@vada_transcript` | The transcript path. |
| `@vada_command` | The name Claude Code runs under in the pane, read from `#{pane_current_command}` at each registry update that binds the pane. A pane whose foreground no longer matches it has lost its Claude. |
| `@vada_dir` | The project directory, set on the session rather than the pane. |

### Files on disk

Paths follow the XDG base directories, with the fallbacks that [`store.Path`](../internal/store/store.go) and [`protocol.SocketPath`](../internal/protocol/protocol.go) give.

| Path | Written by | What it holds |
|---|---|---|
| `$XDG_RUNTIME_DIR/vada/vadad.sock` | `vada node` on each machine | The daemon socket of that machine. It takes seen, read and input reports and sessions questions, one JSON line each. |
| `$XDG_RUNTIME_DIR/vada/notices.sock` | `vada node` on each machine | The desk stream. |
| `$XDG_RUNTIME_DIR/vada/sessions.sock` | `vadad --sessions` | The session services, at mode `0600`. The controller's node dials it, and each remote host's node reaches it through the relay. |
| `$XDG_STATE_HOME/vada/vada.db.postgres` | provisioning, read by `vadad` and `serve` | The store's location: its socket, database, and reader and writer roles. |
| `…/vada/ledger.db` | `vadad` and the gateway | The [usage ledger](usage.md) also stores execution observations. The gateway records HTTP attempts. The controller records holder, helper and step evidence and exposes the combined metrics once. |
| `…/vada/push.json` | `vada serve` (`Push.Register`, `Push.Unregister`), read by `vadad` | Web Push subscriptions. |
| `…/vada/notices.jsonl` | `vadad` | The notice log. |
| `…/vada/archive.jsonl` | the tree's `X` and `D` keys | Closed Claude panes, for resume. |
| `…/vada/holders/<session>/` | `vada holder` | `holder.sock`, `holder.lock`, `holder.json` (pids), `stdout-<offset>` segments and `exit.json`. |
| `…/vada/step-worktrees/` | `vadad` | Git worktrees for steps. |
| `$XDG_CONFIG_HOME/vada/role-definitions.toml` | the Nix module | Each role's harness, model, effort, prompt and tools. |

`…` stands for `$XDG_STATE_HOME` or, when unset, `$HOME/.local/state`. The controller's `vada/` directory holds `vada.db.postgres`. Each node keeps its own `vada/holders/` directory.

## Design decisions

Each row gives a decision, its reason, and the code that carries it. A reason is one that the package comments or the reference state, or the direct effect of the rule.

| Decision | Reason | Code |
|---|---|---|
| Pane state lives in tmux options on the pane's machine, and each host's node reports a copy to the controller. | tmux owns the panes, so the options outlive the node. The reports carry the same values to the controller, which keeps the rows in the store, so a restart of either leaves them as they were. | [`state.ApplyPane`](../internal/state/pane.go), [`store.Store.SyncServer`](../internal/store/sync.go) |
| Every host's panes and notices take one path, the controller's own node's included, keyed by host: the notice, the closure check, the summary, the done judge, the done view and autoseen. | A host's pane transition routes by the same rules whichever machine holds the pane, so none of these depends on where the pane runs. | [`cmd/vadad.relay.observeRemote`](../cmd/vadad/remotenotice.go) |
| The pane watcher excludes headless sessions and summarizers. | They carry environment markers and must not appear as interactive pane turns. | [Registry watcher](../internal/paneregistry/watch.go) |
| The store is an ordered change log with a cursor. | A client that drops a stream resumes from its last `seq`, and a server that restarts loses no event the store holds. | [`eventsServer.watch`](../internal/server/events.go), [`store.Reader`](../internal/store/reader.go) |
| `serve` reads the store and never writes it. | Only the daemon writes, so the rules and the locks for sessions and steps sit in one process. | [`store.NewReader`](../internal/store/reader.go), [`controlServer.Say`](../internal/server/control.go) |
| One goroutine stores the engine's ops. | Sessions never hold the store's locks. | [`enginehost.Writer`](../internal/enginehost/writer.go) |
| Claude runs in stream-json mode with permission requests sent to the host. | A question becomes an event that clients watch, and the host answers it through the session socket. | [`session.Command`](../internal/engine/session/command.go) |
| Each child runs under its own holder process. | The child's output is spooled to disk, and the node of the next start's machine attaches at its replay offset, which the controller follows. With `--holder-scope` the holder outlives a shutdown, and keeps its child however long vadad stays down, until the holder's directory under the state directory is removed or replaced. | [`holder.Launch`](../internal/holder/launch.go), [`holder.Reattach`](../internal/holder/reattach.go), [`holder.Run`](../internal/holder/holder.go) |
| An idle session stops after ten minutes, and its row keeps its state. | The stop ends the session's process and records nothing, so the next `Say` resumes the session from its Claude id. | [`enginehost.Manager`](../internal/enginehost/manager.go) |
| A notice goes to the desk while the owner is at it, and to the phone when away. | The desk window and the five-minute escalation keep the phone quiet while the owner is looking. | [`route.Router`](../internal/route/route.go) |
| A plain `done` is judged before it pings the phone. | A `done` does not always need the owner. The judge decides which ones need the phone, and an unneeded one goes out quiet. | [`donejudge.Judge`](../internal/donejudge/judge.go) |
| Push payloads are encrypted for each subscription. | A push relay sees only ciphertext. | [`push.Publisher`](../internal/push/publish.go), [`push.Encrypt`](../internal/push/encrypt.go) |
| The server admits only loopback addresses, named logins and client headers. | The surface is reachable only through the local proxy, and a cross-origin page cannot add the client header. | [`server.Listen`](../internal/server/server.go), [`server.HeaderClient`](../internal/server/server.go) |
| One proto schema generates the Go, TypeScript and Kotlin clients. | The clients share one source for each message's shape, and `gen-diff` fails when a generated client drifts from it. | [`vada.v1`](../proto/vada/v1/vada.proto) |
| A read-only step runs in a detached worktree at its start commit. | A checkout that moves during a read-only step fails its return, which is sent back to restore the checkout, so a reviewing step cannot change the tree it reviews unnoticed. A writing step never runs in the main working tree. | [`addReadOnlyStep`](../internal/enginehost/step.go) |
| A pane closes only after its Claude conversation is archived. | The archive keeps the session id, so `vada open` can resume the conversation after the pane is gone. | [`closer.Close`](../internal/closer/closer.go) |
| Every routing event is logged as one JSON line. | An owner can see after the fact why a notice was held, sent, or ended. | [`route.Log`](../internal/route/log.go) |

## Goal reconciliation

The controller keeps the Goal snapshot, version, operation fingerprints, history and event cursor in PostgreSQL.
An opening Goal and its execution commit together. Changes advance by compare-and-swap and publish a session change.
The execution ID ties provider observations in the usage ledger to the work window. The controller reads the existing
trace and never inserts a second spend record.

The cron scheduler runs the same reconciliation pass on startup, a wake or its next timer. The controller reads
turn boundaries and interruptions after the cursor and resolves a named child against its durable step end. A receipt
survives restart. A keyed continuation uses the existing prompt path. The recorded prompt determines the next
sequence number if a controller exits before saving a receipt. Goal accounting follows the opening write, explicit
worker reports and Goal continuations through the provider's answered writes. Independent turns remain separate.
A checked step needs explicit completion for success and can hand back a real blocker. A tool, CLI command or
authenticated conversation control reaches the same state transitions. Clients receive a compact projection
through the headless list and conversation stream.

[Session wakes](reference.md#session-wakes) share the cron scheduler and the existing caller event path.
A pending wait reserves only its selected results. The scheduler keeps the latest checked outcomes in the
schedule and reads only unfinished members again. It commits the decision and caller receipts together.
A Design wake whose authorization can still change retains provisional coverage until its prompt starts.
Cancellation releases outstanding results. Finished siblings can share one digest. The prompt sender and
the event cursor recorded before delivery distinguish a started event from an owner message or a discarded write.
For a Goal wait the same pass considers the result, the one-shot reconsideration time and wall expiry.
An actionable owner Goal transition and its pending notification commit together, so a normal reply
can reach the owner independently and restart can resume routing.

## Project schedules

`vadad` starts each due run of a [project schedule](reference.md#project-schedules) from one loop
([`enginehost.Schedules`](../internal/enginehost/schedules.go)). It shares nothing with the cron jobs of a session, which
wake that session and end with it. The loop sleeps until the next due time, a change or a minute, whichever is first.

Each run goes through the same `Manager.Start` as a conversation the owner starts. The start carries the run and the
schedule's next due time into the write that creates the session, so a run is either still due or has its conversation.
Nothing else is needed to survive a crash at that point, because a restart already goes on with every stored conversation.
The host is asked before the schedule's lock is taken. When the schedule changes meanwhile, the answer is dropped and
the host asked again.
