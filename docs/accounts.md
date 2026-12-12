# LLM accounts, groups, pins and routes

This document specifies the LLM accounts orrery sends requests under, the groups they sit in, the directory pins and the default that choose the account a request uses, and the route registry the gateway serves: the seats a request may be sent to, the contexts that pick a seat, the bindings inside each context, and the default context. It is the reference the accounts-pins epic builds to, and the round 9 web and Android epics consume it. It defines what is stored, who writes and who reads each part, how a request picks its account, which rules a change must pass, and which questions the owner is asked.

It does not define how the screens look, how the limits probe samples a limit, or how the gateway's request code is organised. Those belong to the epics that build them. Code is named by symbol, never by line.

## Terms

- **Account**: one LLM account orrery may send a request under. Each account is of one kind.
- **Subscription account**: an account of kind `subscription`. It holds a token, and a forward seat sends that token.
- **Billed account**: an account of kind `billed`. It names one metered inject or sigv4 seat, and has no token and no key. Its seat serves the requests its directories send to forward seats.
- **Group**: an owner-named set of accounts, with a colour and a place in the order. An account is in one group or in none.
- **Default account**: the account every directory with no pin uses. Unset, it is the caller's own login.
- **Pin**: a directory and the account it sends to. A pin holds its directory and every directory under it.
- **Directory**: the directory a request resolves to, as section "The directory a request resolves to" defines it.
- **Limited**: a subscription account is limited on a claim when its current reading of that claim has status `rejected`. Current means section 3.2 of usage.md.
- **Headroom**: an account has headroom on a claim when its current reading of that claim exists and its status is not `rejected`.
- **Failover**: a limited account's requests going on another subscription account of its group, until the limit lifts.
- **Limit question**: the owner's question about a limited account that has no failover target, because its group, if it has one, has no account with headroom on the limited claim.
- **Seat**, **context**, **binding** and **route registry**: as the sections on routes below define them.

## Owners and interfaces

`orreryd` is the one writer of the store. Every write to an account, a group, a pin, the default, a limit answer or the route registry runs in orreryd, and nothing else opens the store for writing.

`orrery serve` reads accounts, groups, pins, the default, limit questions and routes from the store and the ledger, through `store.Reader` and `ledger.Reader`. It answers each read itself, with the resolver in `internal/accountroute`. It forwards each write to orreryd over the engine `Accounts` service on orreryd's session socket, and waits for orreryd's answer before it replies. Serve never writes the store or the ledger.

`orrery gateway` on 127.0.0.1:4110 reads the route registry, the account routing state and the account tokens in one read, `store.Reader.RoutesSnapshot`. For each request that may fail over, it also reads the limit readings the ledger holds, through `ledger.Reader.Readings`. It writes the request rows and the seat key fingerprints to the ledger.

| Interface | Symbol | Used by |
| --- | --- | --- |
| Public accounts | `proto/orrery/v1/accounts.proto: Accounts`, with `Add` (which takes a seat as well as a token), `List`, `Rename`, `Remove`, `AddGroup`, `RenameGroup`, `RecolourGroup`, `OrderGroups`, `RemoveGroup`, `SetGroup`, `SetDefault`, `LimitQuestions` and `AnswerLimit` | clients of `orrery serve`: the accounts and groups screens, the account band, the limit question |
| Public pins | `proto/orrery/v1/pins.proto: Pins`, with `List`, `Put` (with `from`), `Remove` and `Resolve` | clients of `orrery serve`: the directory pin flow and the account band's reason |
| Public routes | `proto/orrery/v1/accounts.proto: Routes`, with `Get` and `Replace` | clients of `orrery serve`, through the routes screen |
| Writer | `proto/orrery/engine/v1/accounts.proto: Accounts`, with `AddAccount` (which takes a seat as well as a token), `RenameAccount`, `RemoveAccount`, `AddGroup`, `RenameGroup`, `RecolourGroup`, `OrderGroups`, `RemoveGroup`, `SetAccountGroup`, `SetDefault`, `PutPin`, `RemovePin`, `AnswerLimit` and `ReplaceRoutes` | `orrery serve` only, on orreryd's session socket; never on the public orrery serve API |
| Notice key | `proto/orrery/v1/notice.proto: NoticeKey.account` | the in-app notices, for a limit question |
| Tables | `internal/store/migrations/00096_llm_accounts.sql`, then `internal/store/migrations/00171_account_pins.sql` (section "Tables and the carry-over") | orreryd writes them; `store.Reader` reads them |
| Routing read | `store.Reader.RoutesSnapshot` | the gateway |
| Resolver | `internal/accountroute` | the gateway, orreryd and `orrery serve`. It holds the rules for directories, pins, the default, failover, headroom and the limit question. It opens no store. |

The engine service has no read rpc. Reads come from the store and the ledger, and writes go to orreryd. A read that the owner's clients need, such as `Pins.Resolve` or `Accounts.LimitQuestions`, is answered by serve through the resolver, so that the rules are written once.

## Account

An account has these fields.

- **id**: opaque, 32 lowercase hex characters, minted by orreryd when the account is added. A caller never chooses it. Stored as `llm_accounts.id`.
- **name**: as the owner gave it. Required. Rename changes it and nothing else.
- **kind**: `subscription` or `billed`. Stored as `llm_accounts.kind`. Section "Kinds" says what each kind takes.
- **provider**: a subscription account's provider is `anthropic`, and Add refuses any other. A billed account's provider is the name of the service its seat bills, as the owner gives it. It is free text and required.
- **plan**: free text. It may be empty, and is stored as `''` when none is given.
- **token**: the bearer a `claude setup-token` run prints, pasted by the owner. It is for a subscription account only. It must start `sk-ant-oat`, which is what `claude setup-token` prints. An `sk-ant-api` API key is refused as one, and any other token that does not start `sk-ant-oat` is refused as not a setup-token. Required on a subscription account, and kept as given. It is stored in plain text in the `token` column of `llm_accounts` in orrery.db. A billed account stores `''`. Encryption is deferred. When it lands, this section changes with it.
- **seat**: a billed account only. The id of the one metered inject or sigv4 seat the account names. Stored as `llm_accounts.seat`, and `''` on a subscription account.
- **group**: the group the account is in, or none. Stored as `llm_accounts.group_id`, NULL when the account is in none.
- **fingerprint**: a subscription account's is the first 12 lowercase hex characters of the SHA-256 of its token, computed by orreryd when the account is added. A billed account's is its seat's key fingerprint, which the ledger holds and usage.md section 2.3 defines. It is empty until the gateway has read the seat's key. It is the only thing any list or answer shows of a token or key.
- **created**: the unix second orreryd stored the account, as `llm_accounts.created`.

### Kinds

An account's kind is subscription, with a token, or billed, naming one metered inject or sigv4 seat, with no token and no key.

- **Subscription**: Add takes a token and no seat. The provider is `anthropic`. The token rules below apply.
- **Billed**: Add takes a seat and no token. The seat must be a seat in the stored route registry that is a metered inject seat (`billing` is `metered`) or a sigv4 seat. No other billed account may name that seat. A billed account has no token and no key of its own. The seat holds its credential, as seats do: an inject seat reads its key from its environment file, and a sigv4 seat signs with its AWS profile.
- Add refuses a request that gives both a token and a seat, and one that gives neither.

The rules that keep the token where it belongs are these.

1. No rpc returns a token. Add, List and Rename, and their engine forms, carry the account without its token. Remove answers with no account.
2. No error and no log line carries a token. An error names an account by its id and its name.
3. The one token read this spec defines is `store.Reader.RoutesSnapshot`, and only the gateway calls it.
4. A stored token goes only to `https://api.anthropic.com`. Only a forward seat sends an account's token, and Routes.Replace admits a forward seat only when its upstream is exactly that URL. The limits probe reads no token. It pins its request to the account with the `X-Orrery-Account` header, and the gateway supplies the token.

The account operations are these.

- **Add** takes a name, a provider, a plan, and either a token or a seat. It checks that the name is present. For a subscription account it checks that the provider is `anthropic`, that the token is present with no interior whitespace, and then that the trimmed token starts `sk-ant-oat`: a token that starts `sk-ant-api` is refused as an API key, and any other token is refused as not a setup-token. The token check runs after the name, provider and whitespace checks. For a billed account it checks that the provider is present and that the seat meets the kind rule above. orreryd mints the id, computes the fingerprint of a subscription account, stores the row and returns the account without its token.
- **List** returns every account, created ascending and then by id, each with its kind, group, seat, provider, plan, fingerprint and created time. Serve reads it from the store, and reads a billed account's fingerprint from the ledger.
- **Rename** gives the named account a new name and returns it as it stands. An id that names no account is refused.
- **Remove** deletes the named account. It refuses an account that the default or a pin names, or that a standing limit answer names as the account it is for or the account it sends to. The refusal names the default, the pin directories or the answer, and the account stays stored. The owner first moves the default, the pins or the answer, then removes the account.
- **SetGroup** puts the named account in the named group, or in no group when the group is `''`. It refuses an unknown account and an unknown group. It returns the account as it stands.

## Account groups

A group has these fields.

- **id**: opaque, 32 lowercase hex characters, minted by orreryd when the group is added. Stored as `account_groups.id`.
- **name**: a name no other group has, compared without regard to case. Required, and stored after trimming surrounding whitespace.
- **colour**: a colour from blue, teal, green, lavender, maroon and rosewater. Two groups may share a colour. Stored as `account_groups.colour`.
- **place in the order**: the group's position among the groups. Stored as `account_groups.position`. The groups are listed in position order, and the clients draw a labeled divider between one group and the next.

The group operations are these.

- **AddGroup** takes a name and a colour, and places the group last in the order.
- **RenameGroup** gives the named group a new name, under the name rule above.
- **RecolourGroup** gives the named group a new colour.
- **OrderGroups** takes the ids of every group in the order wanted. It refuses a list that names a group twice, names an unknown group, or leaves a group out.
- **RemoveGroup** deletes the named group. It refuses a group that an account is in, and the refusal names the accounts. The owner first moves those accounts with SetGroup, then removes the group. The groups that remain keep their order.
- **SetGroup** is the account operation above.

An account in no group is ungrouped. An ungrouped account never fails over (section "Failover and headroom").

## The default account

The default account, unset meaning the caller's own login, is the account every directory that no pin holds uses. Its value is one of these.

- A stored account, subscription or billed.
- Unset, `''`, which means the caller's own login: a forward seat sends the caller's own credential, as it does when no account is named.

**SetDefault** takes an account id, or `''` to unset the default. It refuses an id that names no account. It stores the value in `account_default`, and the default changes for every directory no pin holds. A running session moves to the new default on its next request, once the gateway has re-read the default (section "When a change applies").

## Directory pins

A pin has these fields.

- **directory**: an absolute, clean path: it starts with `/`, has no empty, `.` or `..` segment, and has no trailing slash, except that `/` itself is a clean directory. A client that offers `~` expands it to the owner's home directory before the pin is put. Stored as `account_pins.directory`.
- **account**: a stored account, subscription or billed. Stored as `account_pins.account`.

A pin holds its directory and every directory under it by whole path segments. A pin on `/work/acme` holds `/work/acme` and `/work/acme/api`. It does not hold `/work/acmeco`, because that is not under `/work/acme` by a whole segment. The longest holding pin wins: a pin on `/work/acme` wins over a pin on `/work` for `/work/acme/api`. The default account holds the rest, so a directory no pin holds uses the default.

The pin operations are these.

- **List** returns every pin, ordered by directory.
- **Put** takes a directory, an account and `from`. `from` is the account the directory's pin names now, or `''` when the directory has no pin of its own. Put is a compare-and-set: it applies only while the directory's pin still names `from`. Otherwise it is refused and names the account the pin now holds, and the owner's client asks again. An undo is a Put that names the account the pin held before as the account, and the account the pin now holds as `from`.
- **Remove** deletes the named directory's pin, so the directory falls back to the next holding pin or to the default. It refuses a directory with no pin of its own.
- **Resolve** takes a directory and answers the account the directory uses and the reason, which is the pin's directory or `default`. It reads the pins and the default as the store holds them at the call, and its live fallback is the default: a directory no pin holds is answered with the default read at that same call. The gateway does not call Resolve. It resolves from its snapshot, within the interval in section "When a change applies."

The engine writer's **PutPin** and **RemovePin** apply Put and Remove for serve, with the same rules, and orreryd checks each against the store it writes.

### Directory pin flow

The client's pin flow offers the directories orrery knows, from the store's directory listing, and offers each parent of the conversation's directory up to `~`. The rules above decide what a pin holds. A Put with `from` set to `''` on a directory that already has a pin is refused by the compare-and-set, so the client reads the pin first and offers to remove it or to move it.

## The directory a request resolves to

The gateway resolves each request to one directory, or to none. It takes the first of these that applies.

1. **An orrery call's directory.** Orrery's own calls about a conversation, the summaries and the done-judge calls, name its directory in the base URL they send requests to. The directory is a leading `/dir/<path-escaped directory>` segment of the path, before any `/ctx/<name>` segment. The escaped directory is one segment, so a slash inside the directory never ends the segment. The gateway reads the segment in its escaped form. A directory's own `/ctx/` names no context, because the segment is read whole. The segment is honoured only from a loopback peer. From any other peer the gateway removes the segment from the path, never sends it upstream, and takes no directory from it. The segment applies to every path the gateway serves, the model listing included. Only orrery's own calls gain the segment. No session's base URL or settings change.
2. **A conversation's directory.** The request's Claude session is looked up in the store. An orrery session that carries it gives the directory: a pane's cwd (`internal/paneregistry/entry.go: Entry.Cwd`), a headless session's directory (`internal/store/migrations/00002_engine_sessions.sql: sessions.dir`), or a step's workspace (`internal/store/migrations/00004_steps.sql: steps.workspace`). For a step, the directory is its workspace, not its worktree. The lookup reads the store and returns no token.
3. **On a miss, the working directory the system prompt names.** When no orrery session carries the request's Claude session, the gateway reads the working directory the request's system prompt names, the value of its `Primary working directory:` line. When that directory is a step's worktree, the directory is that step's workspace.
4. **None.** When none of these gives a directory, the request has no directory. The default account holds it.

The directory is cleaned, and it is recorded on the request row as `directory` (usage.md section 2). `pinned_by` and `resolved_account` record the pin decision, and section "How a request picks its account" gives the rest.

### Conversations counted

A conversation, for every count an account or a directory shows, is a session of the serving host only: a session the host whose gateway serves the request holds. A session on another host is not counted.

## How a request picks its account

The gateway decides a request's account in this order, after the context and the seat the caller's model and subagent marks choose (section "Context"). It records each decision on the request row (usage.md section 2).

1. **Header pin.** When the request carries the `X-Orrery-Account` header, the account the header names is the account. Its `pinned_by` is `header`, and its resolved account is that account. The header is honoured only from a loopback peer, only for a stored subscription account, and only on a forward seat. A header that fails one of these is refused, as the gateway refuses it today, before anything is sent upstream. A header pin never fails over.
2. **Directory.** Otherwise the account is the pin that holds the request's directory, or the default. Its `pinned_by` is that pin's directory, or `default`. This is the resolved account.
3. **Limit.** When the resolved account is a subscription account and it is limited on a claim, the gateway takes the first of these that applies:
   a. A standing answer (section "The owner's question") for the account, the claim and its reset. The request runs on the answer's account, or on the resolved account when the answer waits. The reason is `answer <claim> until <reset>` when the request runs on another account.
   b. A failover target (section "Failover and headroom"). The request runs on it, and the reason is `failover <claim> until <reset>`.
   c. Neither. The request stays on the resolved account, the reason is `''`, and the limit question is raised when none is open (section "The owner's question").
4. **Otherwise** the request runs on the resolved account, and the reason is `''`.

The account a request runs on is the one steps 1 to 4 chose. Its reason is `''` when it runs on its resolved account, and the reasons above otherwise.

Then the seat is chosen and served:

5. **Seat.** When the account the request runs on is billed and the seat the context chose is a forward seat, the billed account's seat is the seat the request goes through. A context's inject or sigv4 seat is kept as the context chose it.
6. **Caller key.** A request whose seat is inject or sigv4, which includes a billed account's seat, presents the caller key before anything is read or sent upstream, as the gateway checks it today. A failed check ends the request there.
7. **Thread.** Only Anthropic keeps a thread, the conversation Claude Code's `thread` field asks the server to hold, so an inject or sigv4 seat refuses a request whose `thread` is a continue. A continue carries only the messages after the message it names, with no system or tools. The refusal is a 400 `invalid_request_error` whose `details.error_code` is `thread_unsupported_request`, and Claude Code answers it by resending the turn with the whole conversation and sending that model no thread for the rest of the session. Any other request to such a seat is sent without its `thread` field. A forward seat sends the field as the caller did.
8. **Serve.** The seat serves the request after the caller-key check. A forward seat sends the token of the subscription account the request runs on. A request that runs on no account, the caller's own login, passes the caller's own credential through.

The request row records the account it runs on as `account`, and the directory, the pin and the reason. Section 4 of usage.md says how the row names its account.

## Failover and headroom

**Headroom.** An account has headroom on a claim when its current reading of that claim exists and its status is not `rejected`. The reading is current under usage.md section 3.2, judged from the readings the ledger holds when the request starts. An account with no current reading of the claim has no judged headroom, and is not a failover target.

**Limited claim.** A limited subscription account is limited on each of its claims whose current reading is `rejected`. When it is limited on more than one, the limited claim is the one with the latest reset, and a reading with no reset counts as the latest. The request's reason names that claim, and the question names it.

**Failover target.** The target of a limited account is the subscription account of the same group, other than the limited account, that has headroom on the limited claim and has the most of it. Most headroom is the lowest utilization. An account whose reading gives no utilization ranks after every account that gives one. Ties go to the earlier-created account, and then to the lower id. When no account qualifies, there is no target.

**Until the limit lifts.** A failover holds while the limited claim's reading is current. When the limit lifts, the requests return to the resolved account by the rules above.

**Never on its own.** A limited account's requests go to a failover target only from its own group. They never go on their own to a billed account or to an account of another group. An ungrouped account never fails over. A header pin and the caller's own login never fail over.

The reason of a failover request is `failover <claim> until <reset>`, where `<reset>` is the limited reading's reset in unix seconds, or `none` when the reading names no reset.

## The owner's question

**When it is raised.** The question is raised for a subscription account that is limited on a claim, when there is no failover target for it, and when no standing answer exists for its account, claim and reset. An ungrouped account has no group with headroom, so it is raised for too: the owner decides whether it waits or moves to another account. The check that raises the question is orreryd's, through the resolver, from the readings.

**What it says.** It is a notice keyed by `NoticeKey.account`. That key is the account's id and its reset, joined by `@`, as `<account id>@<reset>`. The reset is in unix seconds, and it is `0` when the limited claim names no reset. The notice names the account, the limited claim and its reset, and its choices.

**Its choices.** Each choice is one of these, and `Accounts.LimitQuestions` lists the same choices:

- each other account with headroom on the limited claim that failover may not take: an account of another group, an ungrouped account, and a billed account. Billed accounts are marked. A billed account carries no limit claims, so it always has headroom;
- waiting until the reset.

**Answering it.** `Accounts.AnswerLimit` takes the question's key and an account id, or `''` to wait. The account must be one of the choices the question offers at the time of the answer. Otherwise the answer is refused and names the question's state. The answer is stored in `account_limit_answers` for the limit it was given for: the account, the claim and the reset.

**Each choice is carried out.**

- **An account.** While the limit holds, the requests that resolve to the limited account and are not header pinned run on the chosen account, with the reason `answer <claim> until <reset>`.
- **Waiting.** While the limit holds, the requests stay on the limited account, and failover does not move them, even when the group gains headroom. Their reason stays `''`.

**Withdrawn.** The question is withdrawn once the limit lifts or the group has headroom, and it is withdrawn when it is answered. Group headroom ends it because failover then takes the requests. A withdrawn question ends its notice and leaves `Accounts.LimitQuestions`. An answer stops applying when its limit lifts, because it is for that limit alone, and a later limit on the same account is a new question.

## When a change applies

- Groups, kinds, billed seats, pins, the default and limit answers are read in `RoutesSnapshot`. A change to any of them applies within the gateway's re-read interval, `gateway.DefaultInterval` in `internal/gateway/gateway.go`. A failed re-read keeps the last snapshot.
- Failover and headroom come from the readings at each request, so they change at the next request that reads them. The limit question follows the readings as orreryd reads them.
- A session moves to a new pin or default on its next request after the re-read.

## Seat

A seat has an `id` and an `auth_mode`. The id follows the id grammar in the validation section. The auth mode is `forward`, `inject` or `sigv4`. Each mode takes only some fields.

| Field | forward | inject | sigv4 |
| --- | --- | --- | --- |
| `upstream` | yes, exactly `https://api.anthropic.com` | yes | no |
| `model` | yes | yes | yes |
| `cache_ttl` | yes | no | no |
| `max_input_tokens` | yes | yes | yes |
| `strict_structured_output` | yes | no | no |
| `billing` | no | yes | no |
| `api_key_env_file` | no | yes | no |
| `speed` | no | yes | no |
| `insecure` | no | yes | no |
| `strip_cache_control` | no | yes | no |
| `aws_profile` | no | no | yes |
| `aws_region` | no | no | yes |
| `model_map_env_file` | no | no | yes |
| `strip_betas` | no | no | yes |

A field a mode does not take must be empty, `false` or `0` when a registry is replaced. A registry that sets one is refused.

What the fields mean:

- **upstream**: the URL a seat's requests are sent to.
- **model**: the model the seat sends for. On an inject seat it is the model the request is rewritten to, and it is required on an inject seat that is a subagent destination. On a sigv4 seat it is the model looked up in the model map in place of the one the request names.
- **cache_ttl**: the prompt-cache lifetime a forward seat asks for, `1h` or empty.
- **max_input_tokens**: the largest input the seat sends, in tokens. `0` when none is set. Never negative.
- **strict_structured_output**: `true` when a forward seat enforces strict structured output.
- **billing**: the billing class an inject seat declares, `subscription`, `metered` or `self_hosted`. Forward and sigv4 seats derive their class from the credential or the AWS account, so they take no billing field. A billed account names a seat whose billing is `metered`, or a sigv4 seat.
- **api_key_env_file**: the name the gateway validates against the environment-variable grammar, `^[A-Za-z_][A-Za-z0-9_]*$`. It is taken only by an inject seat. The gateway reads the key the file holds, and no other process does.
- **speed**: the speed tier an inject seat asks for, `fast` or empty.
- **insecure**: `true` allows an inject seat's upstream to be plain http on a host that is not loopback.
- **strip_cache_control**: `true` removes the cache-control markers from an inject seat's requests.
- **aws_profile**: the AWS profile a sigv4 seat signs with. Required on sigv4. Lowercase letters, digits, dashes, dots and underscores only. An example is `example-profile`.
- **aws_region**: the AWS region a sigv4 seat signs for. Required on sigv4. Lowercase letters, digits and dashes only.
- **model_map_env_file**: the name of the environment variable whose value is the path of a JSON file mapping the model ids a caller may name to Bedrock model ids. Required on sigv4. A sigv4 seat sends a request to the Bedrock model the map gives for the seat's model, or for the request's model when the seat names none; a request with no model, or a model the map has no entry for, is refused (`gateway.Gateway.bedrockTarget`).
- **strip_betas**: the anthropic-beta flags a sigv4 seat removes from its requests. A JSON array in the store, `[]` when it removes none.

Examples, with invented hosts and names:

```json
{"id": "example-forward", "auth_mode": "forward",
 "upstream": "https://api.anthropic.com", "model": "", "cache_ttl": "1h"}

{"id": "example-inject", "auth_mode": "inject",
 "upstream": "https://models.example.test", "model": "example-model",
 "billing": "metered", "api_key_env_file": "EXAMPLE_API_KEY"}

{"id": "example-sigv4", "auth_mode": "sigv4", "aws_profile": "example-profile",
 "aws_region": "example-region-1", "model_map_env_file": "EXAMPLE_MODEL_MAP",
 "strip_betas": ["example-beta"]}
```

## Context

A context has these fields.

- **id**: the id a request names. It follows the id grammar.
- **default_seat**: the seat the context's requests go to when no binding names another. Required, and it names a seat.
- **models**: the model bindings, a map from a model selector to a seat id. Each selector is non-empty and each seat exists.
- **subagents**: optional. Unset means the context keeps no subagent routing. Set, it has its own `default_seat` (required, naming a seat), an `agent_types` map from an agent type to a seat id, and a `models` map from a model selector to a seat id. The gateway applies these to the requests it marks as subagent traffic, after the context's `models`: a request whose model a `models` selector binds goes through that selector's seat whether or not it is marked, as patchbay's selection does, and a marked request the selectors do not bind takes the subagents' `agent_types` binding for its agent type, then their `models` binding for its model, then their `default_seat`.

A context has no account. Which account a request uses is decided by its directory, its pin and the default, as section "How a request picks its account" says. The context's account and Routes.SetContextAccount are retired (section "Tables and the carry-over").

## Binding

A binding is one selector mapped to one seat inside one context. A binding has a scope, which says what the selector names.

- `model`: a model name. It is a key of the context's `models`.
- `subagent_agent_type`: a subagent's agent type. It is a key of the subagents' `agent_types`. It must be header-observable: 1 to 256 bytes of printable, non-space ASCII.
- `subagent_model`: a model name for subagent traffic. It is a key of the subagents' `models`.

The store keeps a binding as one row of `route_bindings`, keyed by context, scope and selector. A context keeps one binding per scope and selector, so a repeated binding is the same row. The seat a binding names must exist.

## default_context

The registry's `default_context` is the id of the context a request names by none. It must name a context in the same registry, so Routes.Replace refuses a registry that names none. It is stored in the one row of `route_registry`.

Before any registry is stored, `route_registry` has no row and the registry reads empty: no seats, no contexts, and `default_context` set to `''`. Routes.Get returns that empty registry.

## Validation Routes.Replace applies

Routes.Replace stores the whole registry or refuses it whole. The rules below are ported from the gateway's registry validation in patchbay, `internal/registry/validate.go` at 4c28c9f, and the registry rules run in the order listed. The first failed rule refuses the registry. Each rule that is not a port from the gateway is marked (orrery).

1. **Ids.** A context id, a seat id and the default context id each match `^[a-z0-9][a-z0-9-]*$`. An id is refused when it is empty, and a seat id or context id that appears twice is refused. (orrery: the duplicate rule, because the store keys each by id.)
2. **Default context.** `default_context` names a context in the registry.
3. **Seat fields by mode.** Each seat's `auth_mode` is `forward`, `inject` or `sigv4`. Each field the seat sets is one its mode takes, as the table in the seat section says. (orrery: the mode rule as a whole. The gateway refuses these pairings one field at a time.)
4. **Upstream.** For a forward or inject seat, `upstream` is an absolute URL with a scheme and a host. It has no user information, no query and no fragment. Its scheme is `https`, or `http` only for the host `127.0.0.1` or `localhost`. An `http` upstream on any other host needs `insecure`, and `insecure` is refused for an `https` upstream and for a loopback `http` upstream. A sigv4 seat sets no `upstream`, because its endpoint comes from `aws_region`.
5. **Forward seats.** `upstream` is exactly `https://api.anthropic.com`. The seat sets no `api_key_env_file` and no AWS field.
6. **Inject seats.** `api_key_env_file` is set and matches `^[A-Za-z_][A-Za-z0-9_]*$`. `model`, when set, does not contain `claude` in any letter case. `billing` is set, and it is one of `subscription`, `metered` or `self_hosted`.
7. **Sigv4 seats.** `upstream` is empty, `api_key_env_file` is empty, and `insecure` is false. `aws_profile`, `aws_region` and `model_map_env_file` are each set and non-empty after trimming. `aws_region` uses only lowercase letters, digits and dashes. `aws_profile` uses only lowercase letters, digits, dashes, dots and underscores.
8. **Speed and billing.** `speed` is `fast` or empty, and only an inject seat sets it. `billing` is only an inject seat's field, and an inject seat sets it.
9. **strip_betas.** Only a sigv4 seat sets it.
10. **cache_ttl.** `cache_ttl` is `1h` or empty, and only a forward seat sets it. The gateway also refuses it alongside `strip_cache_control`. Here a forward seat takes no `strip_cache_control`, so rule 3 refuses that pairing.
11. **max_input_tokens.** Never negative.
12. **Context models.** Each `models` selector is non-empty and names a seat. An inject seat is never bound to a selector that contains `claude` in any letter case.
13. **Context default seat.** `default_seat` names a seat.
14. **Subagents.** When a context has `subagents`, its `default_seat` names a seat, and each seat it routes to is a valid subagent destination. Each `agent_types` key is a header-observable agent type, 1 to 256 bytes of printable, non-space ASCII, and names a seat. Each `models` selector is non-empty and names a seat.
15. **Subagent destinations.** A subagent destination that is an inject seat needs a non-empty `model`, and that `model` does not contain `claude` in any letter case.
16. **Billed seats.** Each billed account's seat is a seat of the registry that is a metered inject seat or a sigv4 seat. The registry is refused when it drops such a seat or changes it to another kind, and the refusal names the billed account. (orrery: a billed account must keep a seat to serve it.)

A refusal names the context, the seat, the selector or the account at fault, and never a token. Because the registry carries no token, a refusal cannot carry one.

## Importing a routes file

`orrery routes import FILE` stores a routes file as the route registry. The file is the registry JSON document that patchbay reads: `default_context`, and `seats` and `contexts` as objects keyed by id. Its seat and context members are the ones this document defines, and a context's `subagents` takes `default_seat`, `agent_types` and `models`. A routes file carries no token and names no account: a context's `account` is no longer a member, so a file that names one is refused. `import` takes no flags: a help flag after it prints the usage and exits 0, and any other flag in place of `FILE` exits 2 and reads no file (`cmd/orrery.routesCommand`).

The command parses the file, then calls `Accounts.ReplaceRoutes` on orreryd's session socket. orreryd holds the parsed registry to the rules above, and replaces every stored route in one write. A file the parser or those rules refuse stores nothing, and the stored routes stay as they were. The parser refuses the whole file when:

- a member name repeats within one object, so a repeated name cannot silently shadow the value above it;
- data follows the registry document;
- a required member is missing;
- a member has the wrong type; or
- a member orrery does not store is present. That covers `extra_body`, `max_output_tokens` and `capture_bodies`, which patchbay reads and orrery does not keep, a context's `account`, which is retired, and any other member that is not one of this document's.

On success the command prints the number of seats and contexts the store holds, and exits 0. A refusal prints its error and exits 1.

## Tokens and the gateway

`store.Reader.RoutesSnapshot` reads, in one read transaction that writes nothing, the route registry, the routing state of every account (its kind, its seat and its group), the pins, the default, the standing limit answers, and the token of every stored account. `internal/store/routes_snapshot.go` reads the tokens with `internal/store/queries.sql: ListLLMAccountTokens`, which reads every stored account, not only the accounts a context names. The gateway serves each request from that one snapshot, and a request that runs on no account carries no token.

The gateway sends each token it reads only to `https://api.anthropic.com`, as the forward rule requires. `RoutesSnapshot` is the one token-bearing read this spec defines. A later epic that needs a token another way must add that read to this document before it ships, and it holds that read to the token rules above.

The limits probe reads no token. It pins each request it sends with the `X-Orrery-Account` header (`internal/enginehost/limitprobe.go: limitProbePinHeader`), and the gateway takes the account's token from the snapshot. A probe pins subscription accounts only, since a billed account has no token to pin. The probe therefore needs no read of its own, and this spec adds none for it.

## Tables and the carry-over

Migration `internal/store/migrations/00171_account_pins.sql` adds these, and changes the tables it names.

- **`account_groups`**: one row for each group, with `id`, `name`, `colour` and `position`. `name` is unique without regard to case, and `colour` is one of the six colours above.
- **`account_pins`**: one row for each pin, keyed by `directory`, with the `account` it sends to.
- **`account_default`**: one row, with an `id` that is 1, and `account`, which is `''` for the caller's own login. With no row, the default is unset.
- **`account_limit_answers`**: one row for each standing answer, keyed by `account` and `reset_at`, with the `claim` it answers and the `choice`, which is the account the requests run on, or `''` for waiting. `reset_at` is `0` when the limited claim names no reset.
- **`llm_accounts`**: gains `kind`, which is `subscription` for every existing account; `seat`, which is `''` for a subscription account; and `group_id`, which is NULL for an account in no group and otherwise names an `account_groups` row. A billed account stores `''` in `token` and `fingerprint`. No seat is named by more than one billed account.

The migration also carries the routes over. The default context's account becomes the default, when that context names one, and the other contexts' accounts are dropped. Then `route_contexts.account` is dropped. Cutover leaves every context's account unset, so the default starts unset, and each forward seat sends the caller's own login until an account is made the default or pinned.

Routes.SetContextAccount is retired, and so is the `account` field of a route context in the public and engine protos, which the change reserves. Route contexts keep their seats, bindings and subagents as before.

## Who produces and consumes each part

| Part | Produced by | Consumed by |
| --- | --- | --- |
| Account (id, name, kind, provider, plan, fingerprint, group) | accounts screen, through Accounts.Add, Rename, Remove and SetGroup | round 9 web and Android accounts band, pin flow and groups sheet; inbox band, which shows usage per account by id, name and fingerprint and never by token; gateway, through `RoutesSnapshot`; limits probe, which pins subscription accounts |
| Account token | accounts screen, through Accounts.Add | gateway, through `store.Reader.RoutesSnapshot`, only for a forward seat |
| Billed seat (on a billed account) | accounts screen, through Accounts.Add, from a seat in the route registry | gateway, which serves a directory's forward-seat requests through it; billed spend reads, which group spend by it (usage.md section 6.1) |
| Group and its order | groups sheet, through Accounts.AddGroup, RenameGroup, RecolourGroup, OrderGroups, RemoveGroup and SetGroup | round 9 web and Android, which sort the band, the popover and the page by group with a labeled divider; gateway, for failover membership |
| Default | the default row of the accounts screen, through Accounts.SetDefault; the existing Use action, until the round 9 clients ship, sets the default in place of a context's account | gateway, through `RoutesSnapshot`; `Pins.Resolve`; round 9 web and Android, for the default chip |
| Pin | pin flow, through Pins.Put and Pins.Remove | gateway, through `RoutesSnapshot`; `Pins.List` and `Pins.Resolve`, for the account band's reason |
| Limit reading | gateway in `Finish` and the limits probes (usage.md section 3) | the resolver, for headroom and limited claims; `Accounts.LimitQuestions`; the inbox band |
| Limit question and its notice (`NoticeKey.account`) | orreryd, through the resolver, from the readings | round 9 web and Android notices; `Accounts.LimitQuestions` |
| Limit answer | `Accounts.AnswerLimit`, from the question's notice or list | gateway, through `RoutesSnapshot`; `Accounts.LimitQuestions`, which lists no answered question |
| Seat (route registry) | accounts and routes screens, through Routes.Replace; cutover, which imports routes.json once through the same rules | gateway, through `RoutesSnapshot`; the Accounts.Add seat choice, which lists the metered and sigv4 seats |
| Context and binding | accounts and routes screens, through Routes.Replace; cutover | gateway, through `RoutesSnapshot` |
| Default context | accounts and routes screens, through Routes.Replace; cutover | gateway, through `RoutesSnapshot` |

Cutover leaves every context's account unset when it imports routes, so each forward seat sends the caller's own login until a default or a pin names an account. Cutover then moves traffic to the gateway.

## Out of scope

This document is the spec only. It leaves to the later epics the gateway's request handling, the accounts, groups, pins and routes screens, the account band and the head's meters, the limits probe's sampling, the inbox band and the cutover import. It does not define the usage view, which usage.md's reads serve. Token encryption is deferred, and this spec changes no patchbay code.
