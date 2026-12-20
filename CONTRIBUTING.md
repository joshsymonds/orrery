# Contributing to orrery

This file explains how to work on orrery as the tree stands: the dev shell, the `just` targets, the lint and coverage standard, CI, generated code, the remote gate box, the test conventions, and how fixtures are recorded. The commands named here are recipes in `justfile`, scripts in `scripts/`, or tools the dev shell provides. Running `just` with no argument lists the recipes.

## Delivery changes

Read [Design, agreement and delivery](docs/designs.md) before changing how work starts, recovers or completes. Follow a Change back to the canonical Requirement with `orrery plan proof --change ID --requirement R2`. Use `orrery plan history --contract ID` to distinguish owner decisions from delegated revisions. `orrery change get ID` shows the local execution.

Use `orrery plan trace --change ID --requirement R2` or `proof_get` with `{"change":"ID","requirement":"R2"}` to [trace a claim to a run](docs/designs.md#trace-a-claim-to-a-run). Test the generated [Proofs.Get](proto/orrery/v1/proofs.proto) transport with scoped pages and refused reads. Keep the CLI, both MCP tables, web and Android on the same inspection protocol.

Keep [Delivery](proto/orrery/v1/delivery.proto) consistent across the daemon, public Connect service, CLI, MCP tools and clients. A Change is still called `Epic` in existing protobuf and store identifiers. Keep those wire spellings and historical records intact. Exercise rejection of a stale decision and failure during a multi-Change start: neither may leave a partial start. Check a restart with a held dependent and a replan with a shipped member. Verify the combined result against the actual delivered revisions, including a stale-proof case.

## Dev shell

The Go toolchain comes from a devenv shell. `devenv.nix` imports `devenv-base.nix`, and `devenv.yaml` pins nixpkgs. Enter the shell with:

```bash
devenv shell
```

The shell provides the Go 1.27 toolchain, golangci-lint, buf, sqlc, goose, just, tmux, rsync, Python 3, the protoc plugins for Go and Connect, and the web tools (node, esbuild, typescript).

- Go's module and build caches live under `$HOME/.cache/orrery`, shared by every checkout on the machine. `GOFLAGS` carries `-trimpath`, so a package compiled in one checkout is reused by every other at the same source. Without it Go keys each compiled package by its checkout's directory, and each new worktree rebuilds the module. File paths in stack traces and test output are module paths, such as `github.com/joshsymonds/orrery/internal/store/store.go`.
- cgo writes each package's source path into its generated files' `//line` directives, and `-trimpath` keeps that path out of the build cache's keys, so without help one checkout's cached output names another checkout's files. A cgo package therefore names `${SRCDIR}` in a `#cgo CFLAGS` line, which keys its output by its directory, and `just lint-cache-test` checks that every cgo package does.
- golangci-lint's cache is shared by every checkout on the machine, under `$HOME/.cache/orrery/golangci-lint` beside Go's caches (`GOLANGCI_LINT_CACHE`). It keys each package's results by the package's content, not by its checkout path, so a checkout reuses another's results only for a package whose source and dependencies match, and a change in any checkout is analysed and reported. Two checkouts may lint at once. A cgo package's key names its directory (see above), so it, and the packages that import it, are analysed again in each checkout. `just lint-cache-test` checks the sharing against a fixture module.
- The shell sets `SHELL` to bash. Tests that attach tmux clients through script(1) run their command with `$SHELL`.

`scripts/in-devenv` runs its arguments in bash with the devenv environment loaded from `.devenv-shell-env.sh`:

```bash
scripts/in-devenv -c "go test ./internal/store/..."
```

The script regenerates that snapshot with `devenv print-dev-env` when the snapshot is missing or older than `devenv.yaml`, `devenv.lock`, a top-level `*.nix` file or `web/package-lock.json`, whose packages the snapshot links into `web/node_modules`. `scripts/in-devenv --refresh` and `just refresh-env` regenerate it unconditionally. The justfile sets `scripts/in-devenv` as its shell, so every recipe runs in the devenv environment. `just check` therefore works without an entered shell, as long as `just` and `devenv` are on `PATH`.

The flake's only dev shell is `.#android`, for `x86_64-linux`. It holds the Android SDK (platform 37.0, build-tools 36.0.0, platform-tools 37.0.1), Gradle 9 and JDK 17. `just android-test` and `just android-install` enter it themselves. Use `nix develop .#android` to work in it directly.

The nixpkgs revision is written as a literal in both `devenv.yaml` and `flake.nix`, and the two must match. `just bump-nix [REF]` moves both literals, refreshes both locks with their own tools, regenerates the snapshot and runs `pin-check`. Do not edit the locks by hand. `pin-check` compares the two lock files with each other. It does not compare the two literals.

## Just targets

### Gate

Choose checks by the behavior that could have changed since the last verified revision. This applies at release too.
For example, a change to one query may need its store tests and the affected caller's regression test. Inspect the
dependencies before selecting a gate. A broadly imported package can make `check-changed` run most of the repository.
Reuse applicable results, explain remaining gaps and run a full gate only when required or justified by those gaps.
Verify what was deployed separately.

- Writers can run `just preflight [BASE]` for feedback before submitting a change. It uses the same base and working tree as `check-changed`, including untracked files. Pass the task start commit to focus on your edits. It checks pins, shows formatting diffs for edited Go files, lints directly edited Go packages and runs applicable architecture scans and documentation checks. It collects independent failures without rewriting files or clearing gate reports. It skips the importer suite and cannot satisfy a Done gate.
- `just check` is the full gate. It runs, in order: `reap-test-tmux`, `reap-test-holders`, `pin-check`, `doc-cites`, `lint`, `lint-cache-test`, `proto-lint`, `proto-breaking`, `cover`, `sqlc-diff`, `gen-diff`, `web-check`, `web-page`, `alert-check`, `gate-remote-test`, `lint-test`, `role-parity-test`, `box-cache-test`, `test-deadline-test`, `test-budget-test`, `gate-tail-test` and `postgres-test`. CI runs the full gate.
- `just check-changed [BASE]` selects checks conservatively from the changes since `BASE`. `BASE` is the first non-empty of the argument, `ORRERY_GATE_BASE` (which `orreryd` sets to a step's start commit for a step's gate) and the merge base of `HEAD` and `origin/main`. An `ORRERY_GATE_BASE` that is not an ancestor of `HEAD` fails the run. Go lint and race tests run on the packages that changed and on every package that imports them, through its own code or its tests'. A changed file that is not Go, such as an embedded role text or a testdata fixture, selects the package of the nearest directory above it that holds Go files. A selected `cmd/orrery` or `cmd/orreryd` also selects `internal/integration`, and `cmd/orrery` selects `internal/tmuxconf`, whose tests build and run those binaries. A selected `cmd/orrery` also selects every package whose test variant depends on `internal/holdertest`, whose `holdertest.Main` go installs `cmd/orrery` for its tests; that dependency is read from `go list`, so a new such test is selected without an edit. A change to `go.mod`, `go.sum`, `sqlc.yaml`, `internal/store` SQL, `proto/`, or the toolchain (`flake.nix`, `flake.lock`, `devenv.nix`, `devenv-base.nix`, `devenv.yaml`, `devenv.lock`, `.golangci.yml`, `justfile` or `scripts/in-devenv`) selects every package. The repo-wide scans, the tests that read files the import graph does not reach, such as `TestHostSeam`'s scan of the engine packages' sources and the scans of `web/`, `android/`, `docs/` and `.orrery/project.toml`, run when what they read changed and their package is not selected; `scripts/check-changed.sh` lists them. The run has no wall-clock budget of its own, and each tested package's CPU time is checked against its baseline, advisorily. See [Test time budgets](#test-time-budgets). `doc-cites` (when `docs/` or a Go file changed), `sqlc-diff`, the proto checks, `gen-diff`, the web checks, `alert-check`, `android-test` (when `android/` changed) and the script self-tests run when their inputs changed. `pin-check` always runs. It does not measure coverage. A change's integration and release run the Done gates its verification choice picks, every Done gate when the choice falls back, and a gate declared `always` on every run.
- The `check` and `check_changed` gates that `.orrery/project.toml` declares name no machine. They run `just check` and `just check-changed` on the machine `orreryd` places each of them on: the one with room among those its runner reaches, its own host included (see [The remote gate box](#the-remote-gate-box)).
- `just lint` runs `golangci-lint run` on the whole tree through `scripts/lint.sh`, without `-trimpath`, because with it a later checkout of the same sources is handed an earlier checkout's cgo output, whose paths name the earlier checkout, which may be deleted. See [Lint and coverage](#lint-and-coverage).
- `just cover` runs the tests with the race detector and fails below 80% total coverage. See [Lint and coverage](#lint-and-coverage).
- The gates record their tests. `.orrery/project.toml` declares `[reports.check]` and `[reports.check_changed]`, for the `check` and `check_changed` gates, each with format `go-test-json` and a path under `test-artifacts/`: `test-artifacts/check.json` and `test-artifacts/check-changed.json`. When `ORRERY_GATE_REPORT` is set to the gate's path, `just cover` and `just check-changed` empty that report after they reset `test-artifacts/`, then append the `go test -json` stream of each of their test runs to it, the repo-wide scans included. The console prints the text go test prints without `-json`, rebuilt from the stream by `scripts/go-test-report.sh`, and go test's exit status is kept. Without the variable they run go test as before and write no report. The engine reads the report after the gate and records its tests against the run, and `scripts/gate-remote.sh` passes `ORRERY_GATE_REPORT` to the command on the box and copies the report back.
- `just proto-lint` runs `buf lint` in `proto/`.
- `just proto-breaking` runs `buf breaking` against the newest tag that does not point at `HEAD`. It fails when no such tag exists, so a clone without tags needs `git fetch --tags`. CI fetches tags.
- `just sqlc-diff` runs `sqlc diff`. It fails when `internal/store/sqlcgen` does not match `internal/store/queries.sql` and the migrations.
- `just gen-diff` regenerates everything, then fails when the output differs from what is committed. See [Generated code](#generated-code).
- `just pin-check` fails when `devenv.lock` and `flake.lock` resolve nixpkgs to different revisions.
- `just doc-cites` fails when `docs/` cites code by `file:line`, and when a Go symbol a doc cites, such as `store.Store.ParkEpic` or `cmd/orreryd.startSessions`, is no longer declared (`internal/doccites`). Cite the enclosing symbol instead, and cite what a renamed symbol became. A doc's history section, from its Freeze heading on, is not checked, since it names removed symbols on purpose. `check-changed` runs it when `docs/` or a Go file changed.
- To measure session persistence during a proof burst, run `go test -tags measure,sqlite_preupdate_hook,libsqlite3 ./internal/store -run '^TestMeasureSessionPersistence$' -v -count=3` in the dev shell. It uses a disposable store with full durability, 252 large manifests, a cold index and 91 proof appends across two Changes. Compare the reported p99 times for storing client messages and engine prompts with 250 ms and 500 ms respectively. These measure the store only. Run on representative storage and check disk pressure before comparing results.
- `just web-check` typechecks `web/` with `tsc`, bundles every `*.test.ts` and `*.test.tsx` under `web/src` with esbuild, and runs the bundles with `node --test`. Among them, `web/src/domassert.test.ts` parses every test file under `web/src` with `@babel/parser` and fails, naming each file and line, on an `assert.equal`, `strictEqual`, `notEqual`, `notStrictEqual`, `deepEqual` or `deepStrictEqual` call whose actual or expected value is `document.activeElement` or a `.querySelector(…)` or `.closest(…)` result: node:assert formats a failing call's values in full, and a happy-dom node formatted that way walks its whole window until memory runs out. Compare a node with `assertNone` or `assertSame` from `web/src/testdom.ts`, or compare a boolean such as `el === null`. The lint runs at the gate, after a test has run, so `installTestDom` also wraps node:assert's equal family (`guardNodeAsserts`): a call handed a DOM node, or an array or plain object holding one, is decided there, two nodes deep-equal when `isEqualNode` says so, and a failing one prints a short message naming each node by the start of its `outerHTML`, so no failing node assert takes the machine's memory, whatever runs it. A failure's stack starts at the test's call, not in the wrapper. Each test has a 120-second hang limit, and the whole run none. See [Test time budgets](#test-time-budgets). It runs offline, using the `web/node_modules` that the shell links from nix.
- `just web-page` bundles the web page into `web/build/page`, the directory the flake package embeds. `scripts/build-web.sh` holds the bundle command, and the flake calls it too.
- `just alert-check` runs `promtool test rules` on `observability/orrery-rules.test.yml`.
- `just gate-remote-test` tests `scripts/gate-remote.sh` against a fake box, with no AWS and no network. Its cases wait on files, FIFOs and inotify events, and its runs reconnect on a fake clock (`ORRERY_GATE_CLOCK`), so a loaded machine only slows it; one guard of 1500 s ends a hang. `just box-cache-test` tests `scripts/box-cache.sh` against a fixture checkout with stub `go`, `nix` and `nix-store`, and no Nix store. `just test-deadline-test` tests `scripts/test-deadline.sh`, and `just test-budget-test` tests `scripts/test-budget.sh` with synthetic numbers.
- `just role-parity-test` checks the registry against the step arguments, names in flight and the release report using fixture files and a temporary SQLite store. `check-changed` selects it for changes to `scripts/role-parity.sh`, `scripts/role-parity-test.sh` or `internal/store/schema.sql`. On the controller, `scripts/role-parity.sh` checks the deployed registry and reads the store read-only; `--since-release` also checks the running build, steps and service log.
- `just reap-test-tmux` stops tmux servers that tests started and outlived. `check` and `check-changed` run it first. See [Test conventions](#test-conventions).
- `just reap-test-holders` kills the `orrery holder` processes that tests started and whose test binaries are gone. `check` and `check-changed` run it first. See [Test conventions](#test-conventions).

### Journeys

Run `just journeys delivery-proposal` for an offline delivery from a new owner request through private publication and combined fulfillment. See [Running and extending Journeys](docs/journeys.md) for prerequisites, focused proofs, timing and failure diagnosis.

### Generation and setup

- `just generate` regenerates the store's typed queries, the Go API, the Android client and the web client from `proto/` and the SQL. See [Generated code](#generated-code).
- `just refresh-env` rebuilds `.devenv-shell-env.sh` now, even when it is fresh.
- `just remote-test-budget-update` re-measures every package's test CPU time on the machine `orreryd` places it on (`orrery command run --limit 3600 -- just test-budget-update`) and rewrites `testdata/test-budget.json`. `just test-budget-update` does the same on this machine. See [Test time budgets](#test-time-budgets).
- `just bump-nix [REF]` moves the nixpkgs pin. `REF` is a 40-character revision, or a branch name that `git ls-remote` resolves on github.com/NixOS/nixpkgs. It defaults to `nixpkgs-unstable`. It needs the network.

### Android

- The web and Android conversation readers share `ActivityPresentation.kt`. After changing it run `scripts/in-devenv -c scripts/activity-js.sh` to regenerate `web/src/activity.gen.mjs` and its declarations. Commit both files. The web tests check their source hash and exercise the compiled code. Android compiles the same source directly.
- `just android-test` assembles the debug APK, then runs Android lint and the JVM unit tests in `android/`. CI runs it when `android/`, `proto/`, `flake.nix` or `flake.lock` changed. `just check` does not run it.
- `just android-install` builds the debug APK and installs it on a connected device with `adb install -r`. The phone must be paired and connected first.
- `just android-font` regenerates the Orrery Mono font files (Regular, Bold and Italic) in `android/app/src/main/res/font/`. It subsets Maple Mono NF from the flake's pinned nixpkgs and renames it, because the OFL reserves the Maple Mono name.

### Remote gate box

- Heavy commands run through `orrery command run --limit S -- COMMAND ARGS...`, which queues the command, places it on a machine and records it. Example: `orrery command run --limit 1800 -- just check-changed`.

See [The remote gate box](#the-remote-gate-box).

### Engine and screenshots

- `just engine-accept [ARGS]` reruns the Claude Code protocol probes live against the `claude` on `PATH`. The probes spend Haiku turns on your sign-in, so this target is not part of `just check`. Pass `-probe NAME` to run one probe, and `-keep DIR` to keep the raw output in `DIR`, outside the checkout. It writes no fixtures and exits 1 when a probe fails its checks. See [Fixtures](#fixtures).
- `just sandbox-test` runs an agent gate's test run in its sandbox under this machine's own `systemd-run`, as a transient service of the user's systemd manager, and checks that it writes its worktree and its own cache and nothing outside them, cannot read orrery's state directory, a secret under `/run` or the home's `.ssh`, cannot write the home, sees no other process, has no network but loopback and has no variable the sandbox did not give it. Its test has the `systemd` build tag, so it is never part of `check`: CI and a sandboxed test run have no user manager to start it.
- `just delivery-rehearsal` checks [delivery outcomes and work counts](docs/proof-replay.md#delivery-rehearsal), including PostgreSQL restart and real check processes with scripted decisions. The tagged daemon scenarios are opt-in.
- `just measure-restart-cost` measures how soon a restart over a large store serves `sessions.sock`. It runs `TestMeasureRestartCost`, which has the `measure` build tag, so it is never part of `check`. Run it on an idle machine, because load inflates the store writes it times.
- `just tui-shots` regenerates `docs/img/tree.png`. It builds `cmd/orrery`, starts the made-up fixture in `docs/tui/fixture.sh` on a private tmux server, and renders it with VHS under `devenv --profile tui-shots shell`. The image is replaced only when the rendered frame shows every project and pane label of the fixture. The `tui-shots` profile adds VHS, ttyd and ffmpeg, which the default shell does not carry.
- `just catalog [HOST] [PORT]` serves the web story catalog at `127.0.0.1:8123` by default, and rebuilds it on each edit. See [Web stories and the catalog](#web-stories-and-the-catalog).
- `just shoot NAME... [--width W]...` writes a PNG of each named story at each width, under the `visual` profile's Chromium. It has no default: with no name it exits 1. See [Web stories and the catalog](#web-stories-and-the-catalog).

## Lint and coverage

`.golangci.yml` configures golangci-lint v2, and `just lint` runs it on the whole tree through `scripts/lint.sh`, without `-trimpath`, because with it a later checkout of the same sources is handed an earlier checkout's cgo output, whose paths name the earlier checkout, which may be deleted. Concurrent worktrees can lint in parallel with the shared content-keyed cache. The configuration enables many linters. Some are relaxed for test files and for `cmd/` (the `exclusions` block). These are the rules most likely to reject new code:

- `forbidigo` rejects `fmt.Print*`, `print`, `println`, `panic`, `time.Sleep`, `runtime.Gosched`, and identifiers ending in `V2`, `v2`, `Old`, `Deprecated`, `Legacy` or `Compat`, and identifiers beginning with `Old`. It reports `time.Sleep` and `runtime.Gosched` in test files and `cmd/` too; the `exclusions` block of `.golangci.yml` relaxes its other messages there. Delete replaced code instead of renaming it.
- `depguard` rejects the standard `log` package outside files named main.go, and `math/rand` outside test files. Use `log/slog` and `math/rand/v2`.
- `errcheck` rejects discarded errors (`_ = f()`) and unchecked type assertions. `fmt.Fprint*` and `Close` on files are excluded.
- `wrapcheck` rejects returning an error from another package without wrapping it.
- `godox` rejects `TODO`, `FIXME`, `XXX`, `HACK`, `BUG` and `OPTIMIZE` comments.
- `nolintlint` requires each `//nolint` to name one linter and give a reason. `funlen`, `gocognit` and `golines` may omit the reason.
- `gochecknoglobals` and `gochecknoinits` reject package-level variables and `init` functions.
- `ireturn` rejects returning an interface unless it is on the allow-list in `.golangci.yml`, such as `error` or `io.Reader`.
- Size and complexity limits, as `.golangci.yml` sets them: `funlen` 100 lines and 50 statements, `cyclop` max-complexity 30 (package average 10), and min-complexity 20 for `gocognit`, 15 for `gocyclo` and 5 for `nestif`. A function at or past a linter's threshold may be reported, so keep well under each.
- `mnd` rejects magic numbers outside its ignore list.
- `tagliatelle` requires camelCase JSON tags and snake_case YAML tags. `musttag` requires tags on values passed to `encoding/json`.
- `sloglint` requires static log messages, snake_case keys and no global logger.
- `godot` requires declaration comments to end with a period.

Formatting is part of the same configuration. `goimports` groups imports from `github.com/joshsymonds/orrery` apart from the rest, and `golines` wraps at 120 columns. `golangci-lint fmt` applies both, and `golangci-lint fmt --diff` shows the changes without writing them.

`just cover` runs `go test -count=1 -race -covermode=atomic -coverpkg=./... ./...`, with the flags that write the coverage profile and the test artifacts, and with the deadline wrapper described below. `-coverpkg=./...` attributes coverage across packages, so a test counts toward every package it exercises. The recipe then:

- drops the lines under `/cmd/` and `/internal/gen/` from the profile, because entry points and generated code are not counted;
- computes one total over the rest of the code with `go tool cover -func`, and fails when it is below 80.0%;
- fails when a tmux `-L` socket is left in the run's private tmux directory, so a test that leaves its server running is caught.

The run has no wall-clock budget. A run slowed by a loaded machine still passes; `go test -timeout=8m`, a hang guard more than twice the slowest passing binary, ends a hang, and its panic names the running tests. The coverage profile is written to `coverage.out` and `coverage.cov.out`, and each test's artifacts to `test-artifacts/`. All three are git-ignored.

## Test time budgets

No test run has a wall-clock budget: a run is red because a test failed, never because the machine was busy. Two limits end a hang, each long enough that no passing run reaches it, and name the hung test. The Go binary limit is 8 minutes, so a hung binary panics and names its running tests, and a gate with a hang inside one 10-minute shell call still has room for lint, build and the rest of the gate. A CPU budget per Go package is advisory: it reports a package whose tests grow expensive and never fails a run.

| Limit | Where | Value | Override |
| --- | --- | --- | --- |
| One Go test binary | `just cover`, `just check-changed` and `just test-budget-update` | 8 min, `go test -timeout=8m` | none |
| One web test | `just web-check` | 120 s | none |
| CPU time of one Go package | `just cover` and `just check-changed` | its baseline, plus 15% or 5 CPU seconds | `just remote-test-budget-update` |

`cover` and `check-changed` run each Go test binary through `scripts/test-deadline.sh` for the CPU record, with no deadline of their own. A binary still running at `go test`'s timeout panics and names its running tests. `go test` kills a binary a minute past its own `-timeout` whatever `-test.timeout` the `-exec` program passes, so the guard is set on `go test` itself. A hung test panics with its name and stacks while one 10-minute shell call still has room for lint, build and the other checks, so a gate with a hang inside it still ends with the names. A hang outside any test is ended by the gate that runs the check.

Recorded Go gates split the available CPU count across package and test parallelism.
The outer invocation of `scripts/test-deadline.sh` preserves explicit Go settings.
For disposable PostgreSQL clusters it selects writable tmpfs at `/dev/shm` when
space, available memory and visible cgroup limits permit. It estimates 1 GiB of
scratch per concurrent package and as much additional memory. This estimate
does not reserve space. Set `ORRERY_TEST_PG_TMPDIR` to choose the directory
explicitly. Test clusters use a 256 MiB WAL checkpoint target. The running
controller's database settings are unchanged.

The launcher records its effective settings and scratch selection on stderr.
The fixture locks a private, marked directory through postmaster exit.
Later runs reclaim abandoned, unlocked fixture directories after checking
ownership and process state. Unmarked directories remain untouched.

The 8-minute guard is more than twice the slowest passing binary on either machine, so no passing run is expected to reach it. The slowest binary is `cmd/orreryd` on both. Cover's per-binary wall time is mostly contention among its parallel instrumented binaries, so it grows with the load on the machine:

| Machine | Cores | Load at start | Slowest binary | Next slowest |
| --- | --- | --- | --- | --- |
| Gate box `orrery-gate-erv` | 64 | 39.68 (122.88 over 5 min, 162.37 over 15) | `cmd/orreryd`, 203.2 s | `internal/integration`, 151.8 s |
| 32-core fallback machine `vermissian` | 32 | 23.58 | `cmd/orreryd`, 234.4 s | `internal/node`, 194.2 s; `internal/integration`, 187.4 s |

Both slowest binaries are under 240 s, half the 8-minute guard.

`check-changed` has no wall-clock budget of its own. It runs `pin-check`, lint, the Go tests, the repo-wide scans the change selects, and whichever of the doc, web, proto, SQL, alert, script and Android checks the change selects, each to its end, and the gate that runs it is what ends a hang. A passing run ends with `check-changed: OK after <n>s`, where `<n>` is its elapsed seconds. A `proto/` change that reaches the Android client regenerates its code under `android/`, which `gen-diff` keeps committed, so it selects `android-test` too.

`web-check` runs `node --test --test-timeout=120000`. A test still running after 120 seconds fails with its name; the suite as a whole has no limit. A test that needs a timeout to fire uses a short one: the child runs in `web/src/main.test.tsx` and `web/src/testwait.test.ts` set their own `--test-timeout` of a few hundred milliseconds.

### CPU budget per package

`cover` and `check-changed` set `ORRERY_TEST_CPU_FILE`, and `scripts/test-deadline.sh` then appends one line per test binary to `test-artifacts/test-budget.record`. The line holds the package directory and the user plus system CPU seconds of the binary and the processes it waited for, such as `internal/store 158.420`. CPU time is used rather than wall time because it changes little when the machine is loaded, while a package's wall time under load is mostly waiting.

`testdata/test-budget.json` is the baseline. It maps each package directory to its CPU seconds under the gate's full test run, the `go test -count=1 -race -covermode=atomic -coverpkg=./... ./...` that `cover` runs. After a passing test run, `cover` and `check-changed` run `scripts/test-budget.sh check` over the record: `cover` checks every package, and `check-changed` only the packages it tested. `check-changed` runs the same tests without coverage, which costs 1% to 10% less CPU per package (about 6% in total), so its packages have that much more room under the same baseline. A package's budget is its baseline plus the larger of 15% and 5 CPU seconds. The check prints:

- `test-budget: internal/store 212 cpu-s > 160 (+33%)` for a package over its budget: it used 212 CPU seconds against a baseline of 160, 33% more. The line is a report, and the check still passes.
- `test-budget: internal/store 330 cpu-s > 160 (+106%), over twice its baseline` for a package over its budget and over twice its baseline. The line is a report, and the check still passes.
- `test-budget: internal/new 12 cpu-s, no baseline` for a package the baseline does not list. This is a report, and the check still passes.
- a last line that counts the packages checked, or the packages over twice their baseline.

A package the baseline lists but the run did not test is not mentioned.

The check also writes these lines to `test-artifacts/test-budget.lines` (`scripts/test-budget.sh check --lines`), and the gates print them again as their last output. `just check` prints the file after its last check, and `check-changed` prints its budget lines again, followed by its `check-changed: OK after …` line, after the checks that follow its Go tests. A gate keeps only the tail of each output stream, 4 KiB for a node check and 8 KiB for a step gate, and the checks after `cover` print far more than that. Orrery's own `test_parsimony` reviewer, declared in `.orrery/project.toml`, reads the budget lines from the gate output.

The baseline is measured on the gate box, where a change's `check` and `check-changed` run. The same tests take more CPU time on some machines than on others. A 32-core workstation measured 20% to 80% more per package than the 64-core box, about 40% in total, so a full `cover` or `check-changed` there reports the largest packages over budget without failing.

When a change makes a package's tests cost more on purpose, or after the tests got cheaper, re-measure with `just remote-test-budget-update` and commit the new `testdata/test-budget.json` with the change. It runs `just test-budget-update` through `orrery command run --limit 3600`, wherever `orreryd` places it, takes the baseline from the run's output, and writes it here. `just test-budget-update` runs `cover`'s `go test` twice, keeps each package's lower figure, and writes the file, one package per line, sorted, to one decimal. It measures the machine it runs on, so run it directly when you want that machine's figures. A run that fails writes nothing.

## Verification when main moves

Owner (2026-12-17) asks us to test only the deltas that could change the result.
For a manual release, compare the candidate with the version already tested and inspect any merge resolutions.
Reuse applicable results and run focused checks for affected behavior, shared dependencies and interactions.
A new release on main alone does not call for another full gate. Explain any broader rerun by naming the risk
or required gate. Keep mandatory Change gates and fresh evidence requirements intact.

## CI

There are no local git hooks. Consult the results already available from tasks, candidate gates and CI before scheduling another run.

CI is `.github/workflows/ci.yml`. It runs on pushes to `main` and on every pull request, as three jobs that run in parallel:

1. `check` runs `TMPDIR=/tmp just check` after installing the pinned devenv CLI. On the same clean revision it runs the [remaining Journeys](docs/journeys.md#gate-selection), reusing the recorded smoke results.
2. `flake` runs `nix flake check`.
3. `android` runs `just android-test`, only when `android/`, `proto/`, `flake.nix` or `flake.lock` changed since the base commit or the pull request's base.

A push can pass the hook and still fail CI's flake or Android job.

## Generated code

Each generated file starts with a header that names its generator. Do not edit generated files by hand. Change the input and run `just generate`.

| Input | Output | Generator |
| --- | --- | --- |
| `proto/orrery/v1/*.proto` and `proto/orrery/engine/v1/*.proto` | `internal/gen/orrery/` | buf with protoc-gen-go and protoc-gen-connect-go (`proto/buf.gen.yaml`) |
| `proto/orrery/v1/*.proto` | `android/app/src/main/java/io/github/joshsymonds/orrery/gen/` | buf with Java lite and connect-kotlin (`proto/buf.gen.android.yaml`) |
| `proto/orrery/v1/*.proto` | `web/src/gen/` | buf with protoc-gen-es (`proto/buf.gen.web.yaml`) |
| `internal/store/queries.sql` and `internal/store/migrations/` | `internal/store/sqlcgen/` | sqlc (`sqlc.yaml`) |

The proto files carry no `go_package` option. Managed mode in `proto/buf.gen.yaml` sets it from a prefix.

`just gen-diff` runs `generate`, then fails when:

- a tracked file under `internal/gen` differs from the git index. Stage the regenerated files with `git add internal/gen` before you run it. Untracked files under `internal/gen` are not checked.
- the Android or web output differs from `HEAD`. Commit it. Staged changes are not enough, because these two trees are compared with `HEAD`.
- the Android or web output has untracked files.

`gen-diff` does not check `internal/store/sqlcgen`. `just sqlc-diff` does. After a `gen-diff` failure, the working tree already holds the regenerated files.

After changing `proto/`, run `just generate`, then `just proto-lint`, `just proto-breaking` and `just check`.

### Commands that rewrite tracked files

A read-only step, such as a verifier or a judge, must not run these, because each one writes files that git tracks:

- `just generate`, and every recipe that runs it: `just gen-diff`, `just check` (through `gen-diff`) and `just check-changed` when `proto/` changed (it runs `gen-diff` then). `generate` writes the generated code the table above lists and `internal/store/schema.sql`.
- `just tokens`, which writes `web/visual/system/tokens.css`, `web/src/tokens.css`, `web/src/tokens/rules.ts` and `OrreryTokens.kt` from `web/visual/system/tokens.json`.
- `just test-budget-update` and `just remote-test-budget-update`, which rewrite `testdata/test-budget.json`.
- `just bump-nix`, which rewrites `devenv.yaml`, `flake.nix`, `devenv.lock` and `flake.lock`.
- `just android-font`, which rewrites the fonts under `android/app/src/main/res/font/`.
- `just round6-names`, which rewrites `web/src/catalog/round6.json`, and `just tui-shots`, which rewrites `docs/img/tree.png`.
- `golangci-lint fmt`, which rewrites Go files with the configured formatters, and `golangci-lint run --fix`, which applies the linters' fixes. `just lint` runs neither.

`just web-check`, `scripts/gen-stories.sh` and the catalog recipes write only ignored files: `web/build/` and `web/src/catalog/*.gen.ts`.

Proof commands can run in a fresh checkout from a different checkout's devenv shell. Before generating stories or building the page, `scripts/ensure-web-modules.sh` links missing `web/node_modules` to the reviewed shell's immutable Nix packages offline. Both locks must match and installed versions must agree with the candidate lock. Existing entries are never replaced. If a checkout lacks the right packages, enter its own shell with `scripts/in-devenv --refresh -c 'just web-check'`. Run `scripts/in-devenv -c 'bash scripts/web-proof-test.sh'` to exercise isolated builds and refusal cases.

## The remote gate box

Heavy commands run through `orrery command run --limit S -- COMMAND ARGS...`, so they leave your machine's cores alone. The verb queues the command, places it on a machine and records it; for example, `orrery command run --limit 1800 -- just check-changed` runs a check. `orreryd` sets `ORRERY_GATE_DEST` to the machine it placed the command on, and `scripts/gate-remote.sh` is the transport that sends the command there. It is transport only: it chooses no machine, and with `ORRERY_GATE_DEST` unset or empty it runs nothing and exits 2 with a line that names `orrery command run`. A gate no longer names the box: `orreryd` sends each check to a machine with room, the box or its own host, as the runner that names the box gives it (see Placement under Fleet in `docs/contract.md`). The command runs from the top of your git work tree as it stands, with `scripts/in-devenv` on that machine, through a systemd user scope, and its output streams back.

What a run sends and where it runs:

- It pushes `HEAD`, `origin/main` and every tag into the box's object store, with `--no-verify`, so no hook runs.
- It syncs the work tree with rsync. Files that are not git-ignored are sent, whether or not they are committed, and `.git` and `.worktrees/` are not. The box's checkout gets `HEAD` as its index, plus your staged changes.
- The box has no slots. It starts the command as soon as its checkout is ready, and no run waits on the box for another run there. The box runs every check `orreryd` places on it: a gate waits in `orreryd`'s queue until a machine its runner reaches has room for its cores, memory, GPUs and video memory, by the sizes of the runs already granted there, and then runs at once (see Placement under Fleet in `docs/contract.md`). A run that sets `ORRERY_GATE_DEST` by hand, rather than going through `orrery command run`, is not queued and not counted.
- When `ORRERY_RUN_INFO` names a file, as it does for a gate `orreryd` runs, the run writes what it measured there: `machine`, `instance` and `load_start` before the command, and after it `run_usec`, `cpu_usec` and `peak_bytes`, the command's run time and its scope's CPU time and memory peak on the box, `cpus` and `mem_bytes`, the box's size, and `load_end`. `orreryd` sizes the next gate of that command from them, and keeps the box's size in `fleet_machines`.
- The run lives on the box apart from its ssh connections. When a connection drops while the box stays up, the script reconnects and shows the rest of the output from where it stopped, then the run's own exit status, so a dropped connection costs no run.
- On a box that mounts the fleet S3 cache at `~/.cache/fleet` (the `orrery-gate` class's `cache = true`), the command runs under `scripts/box-cache.sh run ~/.cache/fleet/box`, so a fresh box starts from what an earlier box built. It restores the Go module and build caches, and golangci-lint's cache, before the command, keyed by `go.mod`, `go.sum` and the Go version, and saves them after a command that exits 0 when the restore missed. `just android-test` adds Gradle's caches (keyed by `flake.lock` and the `android/` build files) and the `.#android` shell's Nix store paths, the unfree Android SDK no public cache holds (keyed by `flake.nix` and `flake.lock`), through `scripts/box-cache.sh android`. Entries are content-keyed tars that are never replaced, and a cache step that fails only warns: the cache never fails a gate. `ORRERY_BOX_CACHE_ROOT` on the box names another cache root, and empty runs without one.
- The command's exit status is the run's. Exit 75 is an environment result: the box went away (a spot interruption), the connections stayed down for `ORRERY_GATE_COLLECT_SECS` seconds (default 120), or the run was killed on the box. It is never a test failure. Run again. A change's gates read it as the gate's own word that its environment failed: a triage weighs it with the rest of the failure and decides whether the gate runs again, a step's gate that exits 75 goes back to its session, and a capture that exits 75 at the same commit for the same reason as an earlier run of it goes to the planner: the script's last line, which ends `(exit 75)`, is that reason, read without its numbers, hosts and ids (see `docs/contract.md`). `orrery gate` and `orrery run` exit 78, not 75, for a gate or command that cannot run as configured, such as an unknown gate or an undeclared pool, since running again changes nothing.

Finding the box: `ORRERY_GATE_DEST` is the only box. A run whose destination does not answer, cannot be prepared or cannot set up its checkout ends with exit 75 and a line naming it; nothing runs on this machine instead. The header of `scripts/gate-remote.sh` lists the rest of its environment variables and exit codes.

## Test conventions

These conventions are enforced by the lint configuration, the recipes, or a test, except a bullet that says only reviewers check it.

- Tests run with `-count=1`, so a cached pass never hides a rerun. `cover` and `check-changed` both pass it.
- A focused run, `-run` on one test or a few, takes a short `-timeout`, such as `2m`, instead of the 8-minute hang guard of the gates, and runs inside the dev shell so that `GOFLAGS` carries the build tags the store needs: `scripts/in-devenv -c "go test -count=1 -timeout=2m -run '<Name>' ./internal/build/"`. A focused run that times out is a hang, not a slow test. Its panic names the test that was running and prints every goroutine, so read the dump for that test and for the wait it is blocked on, and fix that wait or the code it waits for. Do not rerun it with a longer `-timeout`, which only hides the hang.
- The `cover` and `check-changed` recipes run the tests with `TMUX` and `TMUX_PANE` unset.
- The `cover`, `check-changed` and `test-budget-update` recipes run Go tests with `TMPDIR=/var/tmp`, the same short path used by the reviewed Go runner. A stray `/tmp/.git` would otherwise make capture and fleet receipt fixtures appear to be inside a repository. A `t.TempDir()` path carries the test name, and a unix socket made in it must fit in sun_path's 108 bytes; a dev shell such as `nix develop` sets a longer `TMPDIR` (`/tmp/nix-shell.XXXXXX`), which pushed the sockets of long-named tests past that limit.
- A test that starts a tmux `-L` server stops it with `tmuxtest.Stop`, which kills the server and removes its socket. A test that leaves a socket behind fails `cover`.
- A test that starts a session or a step under `orrery holder` stops every holder it starts before it ends, with `holder.Clear` on the holder's directory or a stop of its session. A manager's `Close` detaches a session under a holder scope or on another host and leaves its holder running, so such a test stops those holders after the `Close`, as `stopHolders` and `holderRoot` in `internal/enginehost` do. A holder detaches from the test binary and would run on until its directory is removed. The `TestMain` of each package that runs holders is `holdertest.Main`, which fails the run when a holder from its build of `orrery` is still running once the tests end, names each one, and kills it. A test binary that is killed or times out runs no leak check, and `just reap-test-holders` kills its holders: Main installs `orrery` into `orrery-holder-bin-<pid>-<digits>` under the temporary directory, and a holder run from such a build, under `/var/tmp`, the former `/tmp` location or the reaper's own `TMPDIR`, whose test binary `<pid>` is gone is an orphan (`holdertest.Reaper`). Each gate gives these packages a fresh shared build directory with `ORRERY_TEST_HOLDER_DIR`. They build once and hard-link the binary into their private directories. Standalone tests still build privately. The leak check and the reaper open a pidfd for a holder and read its command line again before they kill it, so a pid reused meanwhile is never signaled.
- `just reap-test-tmux` stops the servers of test binaries that were killed or timed out. It recognises a server by its `-L` name, `orrery-<word>(-<word>)*-<pid>-<hex>`, such as `orrery-test-<pid>-<hex>`, and stops it only when the test binary `<pid>` is gone. Name a test's server in that form so an orphan can be recognised.
- Tests that start processes write their logs under `t.ArtifactDir()`. `cover` and `check-changed` pass `-artifacts -outputdir test-artifacts`, so the logs survive a failed run.
- `thelper`, `tparallel` and `usetesting` apply to tests. Helpers call `t.Helper()`, and tests use `t.TempDir()` rather than `os.TempDir()`.
- Test files are exempt from a list of linters, among them `errcheck`, `wrapcheck`, `funlen`, `cyclop`, `gocognit` and `gosec`, and from `forbidigo`'s messages other than `time.Sleep` and `runtime.Gosched`, which it still reports in test files. The `exclusions` block of `.golangci.yml` has the full list.
- Recorded and hand-written test data use invented values only: `/home/user/project` for paths, `example-*` for names, `example.test` for email addresses, `192.0.2.0/24` for IPv4 addresses, and the fixed UUID form `00000000-0000-4000-8000-00000000000N` for ids. `TestEngineHoldsNoPrivateDetail` (`internal/engine/leak_test.go`) scans every file under `internal/engine`, testdata included. It fails on any other home path, a tailnet host name, an IPv4 address outside 127.0.0.0/8 and 192.0.2.0/24, an email address outside `example.test`, a UUID outside the fixed form, an `sk-ant-` token, or a `msg_` id. It prints each finding with its file and line.
- Golden files hold the expected output of some tests: `internal/cli/testdata/list.golden.json`, `internal/help/testdata/card.golden` and `page.golden`, `internal/tmuxconf/testdata/plugin.golden`, and the five frames in `internal/tui/testdata/`. No test has a flag or environment variable that rewrites a golden file. To change one, write the new output into the file yourself. `checkGolden` in `internal/tui/tui_test.go` expects the frame followed by one newline.
- The help card is checked in two more places. `TestHelpPrintsCardWithServerPrefix` in `internal/integration` compares the output of `orrery help` with `card.golden`. `TestReadmeDailyUseMatchesCard` in `internal/help` requires the `Daily use` block of `README.md` to equal `help.Card`. Changing the card therefore means changing `README.md` too.
- A test waits on a signal, never on time. A wait blocks on a one-slot wake channel, `make(chan struct{}, 1)`, that the notifier sends to without blocking, so a signal sent before the wait is held for it. Four notifications serve: `Store.ListenEpicsChanged`, which calls a listener with the changes a store write moved and returns a stop func the wait defers; `interpret.Config.Drives`, which is told each host drive's start and end as a `DriveEvent`; `Keeper.OnQueued`, which is told the host and id of each item the Keeper queues in a host's inbox; and `fleetagent.Config.RecordsRemoved`, which is told the id of each Work whose records the agent removes. A fake's own signal serves too. The wait's loop checks its condition, then selects on the wake and `waittest.Guard(t)`, and checks the condition again after each wake, so it reads its condition once per signal. The guard is the wait's only duration: `waittest.Guard` reserves up to `waittest.GuardReserve` before the test binary's deadline to report what stalled. If less than twice that time remains when a wait starts, the guard splits the remaining time between the wait and diagnostics. A wait for goroutines to block uses `Wait` from `testing/synctest`, inside a `synctest.Test` bubble. A test counts a wait's reads of its condition, never the time the wait takes. There are no sleeps, `runtime.Gosched` spins or polling loops in a test, and lint refuses `time.Sleep` and `runtime.Gosched` in test files and `cmd/`. Not yet converted: `waittest.Until` and `waittest.UntilIdle`, which poll a ticker, and the other ticker and `time.After` waits in the suite. A new wait does not copy them. The shape of a wait is information for reviewers; lint enforces only the ban on `time.Sleep` and `runtime.Gosched`.
- A migration's test starts from the version just before the migration. It reaches that version by stepping the newest migrated store down through the migration's own `Down` (and the `Down` of any newer migration above it), then runs the migration's `Up` and checks the result. It never walks up from an older version. The test is deleted once a release has run the migration on the live store, which a `v*` tag holding the migration's file shows: `git tag --contains <the commit that added the file>` lists such a tag. This is information for reviewers; nothing in the engine checks it.

## Web stories and the catalog

A story draws one state of a web component. The story catalog shows every story, and `just shoot` writes screenshots of the stories it is named. The catalog is built from the `*.stories.tsx` files under `web/src`.

### Where stories live and how they are named

A component's stories go in `<file>.stories.tsx` beside its `.tsx`: the stories of `inboxrow.tsx` are in `inboxrow.stories.tsx`. The file exports one `Stories` record (the type in `web/src/catalog/story.ts`) per exported component, named exactly as the component's export, so `export const InboxRow: Stories` holds the states of `InboxRow`. Each key of the record is a state in kebab case, and each value is a function that returns the element for that state.

A story's name is `component/state`. The component part is its export's name in kebab case, so the `working` state of `InboxRow` is `inbox-row/working`. `kebab` and `storyName` build the name, and `catalogStories` throws when an export is not a record of functions, when a state is not kebab case, or when two stories share a name.

Round 6 is the reference the catalog's names follow, so a story's name takes a round-6 name. It is either the kebab form of a `Component` and `State` in `web/src/catalog/round6.json`, so `InboxRow/WaitingQuestion` is `inbox-row/waiting-question`, or `page/<round-6 scenario id>`. A story whose state round 6 has no name for is listed in `web/src/catalog/unnamed.ts`, with its round-6 replacement and the frontend epic (F1 to F6) that draws it. A component whose stories export takes its round-6 name, so the composer's and the step box's stories export `Dock`; its coverage is kept through the table in `web/src/catalog/coverage.ts`. After editing round 6, run `just round6-names` to rewrite `round6.json`.

`app.stories.tsx` exports two records. `App` holds the routes, named `app/<route>`, and `Page` holds the scenarios, named `page/<scenario>`. Each of its stories is drawn by `PageStory` (`web/src/catalog/pagestory.tsx`) at the address the story gives, over the in-memory fixture transport. `PageStory` reads the rows, changes and host the way `main.tsx` does.

### How to add one

Build a story's props from the slices in `web/src/fixtures/`. `shippedSlices` in `slices.ts` holds one field for each answer the fixture transport gives, and a component's rows can be read from them with `rowsFrom`, as `inboxrow.stories.tsx` does.

- Give any `now` prop as `Date.parse(liveEpoch) / 1000`, with `liveEpoch` from `web/src/fixtures/clock.ts`. Do not use `Date.now()`, so the times a story draws stay at the fixtures' instant.
- Give clients as `createFixtureTransport().clients`. The fixture transport answers each read from the slices and absorbs each write. Every other call is refused and recorded, and the page then draws a `data-story-failure` element that names it. A story must make no call the fixture refuses.
- Nothing needs registering. `scripts/gen-stories.sh` writes `web/src/catalog/registry.gen.ts`, which imports every `*.stories.tsx` under `web/src`. The file is git-ignored, and the recipes that read it regenerate it first, so there is no list to edit.

A short stories file, trimmed from `card.stories.tsx`:

```tsx
import type { Stories } from "./catalog/story";
import { EpicWidget as Card, epicCallsOf } from "./card";
import { createFixtureTransport } from "./fixtures/transport";

const clients = createFixtureTransport().clients;
const calls = epicCallsOf(clients, () => {}, () => {}, 0);

export const EpicWidget: Stories = {
  // working is a change that is building, with its steps running.
  working: () => <Card epic="orrery/orrery-followups" calls={calls} />,
  // unavailable is a change the fixtures hold no detail for, so its read fails and the card says so.
  unavailable: () => <Card epic="orrery/no-such-epic" calls={calls} />,
};
```

### Checking stories

`just web-check` runs `scripts/gen-stories.sh` before it typechecks, so the registry it checks is current. To see a story drawn, use `just catalog` or `just shoot`. A page story that calls something the fixtures do not serve draws its failure element, and `just shoot` fails that story.

### `just catalog`

`just catalog [HOST] [PORT]` builds the catalog into `web/build/catalog` and serves it at `127.0.0.1:8123` by default. It rebuilds on each edit. A new `*.stories.tsx` file needs a restart, because the registry is generated when the recipe starts.

The index lists every story by name, each name a link to its hash. The hash selects a story, and the index frames it at 1600, 1000 and 412 wide. `?story=<name>` draws one story alone, which each frame loads, and a name the catalog does not hold draws a failure element.

### `just shoot`

`just shoot NAME... [--width W]...` builds the catalog as `just catalog` does, then writes a screenshot of each named story at each width into `web/build/shots/<component>/<state>-<width>.png`. It runs under the `visual` devenv profile, which supplies the Chromium that playwright-core drives. The driver is `web/src/shoot/shoot.ts`.

- A `NAME` is `component/state`, naming one story, or a bare component, naming every state of that component. `inbox-row` names all five states of `InboxRow`.
- `--width W` may repeat. Without it the width is 1600. A width must be a positive integer.
- Motion is frozen at the fixtures' instant. The page's clock is paused at `liveEpoch`, and CSS animations and transitions are turned off.
- A run overwrites the shots it writes and keeps every other shot under `web/build/shots`, so shoots run one after another leave all their shots.
- It never shoots every story by default. Running it with no name exits 1.
- A story that draws its failure element, raises a page error, or has not settled within 10 seconds fails the run with exit 1.
- An unknown name, or a bad width, exits 1 with a message, and writes no screenshot.

For example, this writes four screenshots: the `waiting-question` and `answered` states at 1600 and at 412 wide.

```bash
just shoot inbox-row/waiting-question inbox-row/answered --width 1600 --width 412
```

## Fixtures

Only one set of fixtures is recorded: the Claude Code stream-json probes in `internal/engine/capture/testdata/`. The other `testdata` directories under `internal/` hold golden files, fake programs and JSON payloads that were written by hand.

Each of the six probes (`two-turns`, `interrupt`, `mode-change`, `question`, `permission-allow` and `permission-deny`) has two fixtures. `<probe>.in.ndjson` holds the lines the host sent, and `<probe>.out.ndjson` holds the lines Claude Code printed. `docs/engine-protocol.md` records what the probes show, and its section 1 describes how they run.

To record new fixtures you need a signed-in `claude` on `PATH`. Recording spends Haiku turns on your sign-in. Each probe runs with your real `HOME`, so your own plugins, skills and agents load. Keep the raw directory outside the checkout:

```bash
go run ./internal/engine/capture/cmd/enginecapture record -raw DIR
go run ./internal/engine/capture/cmd/enginecapture sanitize -raw DIR -out internal/engine/capture/testdata
```

`record` takes `-probe NAME` to record one probe. It creates the raw directory with mode 0700 and its files with mode 0600. The raw directory also holds each probe's stderr, which is not sanitised, and nothing in `.gitignore` excludes it. Delete it when you are done.

`sanitize` reads the raw output of every probe in the raw directory and writes both fixtures of each one. Both streams of a probe share one sanitiser, so an id has the same made-up value in each. The rules keep only allow-listed values. Any other string becomes `redacted`, any other number becomes 0, and any other boolean becomes false. Ids become `<prefix>_<n>`, numbered from 1 for each probe. Keys of some objects, such as the answer to a question, become `key_<n>`. Lines of type `rate_limit_event` are dropped. `docs/engine-protocol.md`, section 1, lists the rules, and `internal/engine/capture/sanitise.go` implements them.

Three tests in `just check` hold the fixtures to this:

- `TestFixturesResanitiseUnchanged` (`internal/engine/capture/sanitise_fixtures_test.go`) fails when running the sanitiser over the committed fixtures changes them.
- `TestFixturesDecodeAsWireMessages` (`internal/engine/capture/fixtures_test.go`) fails when a fixture line does not decode to a declared wire message.
- `TestEngineHoldsNoPrivateDetail` (`internal/engine/leak_test.go`) scans the fixtures for private detail, as described under [Test conventions](#test-conventions).

To run only these after recording, use:

```bash
scripts/in-devenv -c "go test -count=1 -run 'TestFixtures|TestEngineHoldsNoPrivateDetail' ./internal/engine/..."
```

`just engine-accept` is the live check. It reruns the probes against the `claude` on `PATH` and checks each probe's stdout. It writes no fixtures.

`docs/tui/fixture.sh` builds the made-up tmux world that `just tui-shots` captures. Its projects and panes are invented, and the image is published, so do not add real project names or paths to the fixture.
