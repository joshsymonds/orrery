# Field recipient proof

Run in the checkout being verified, with the integration test dependencies from CONTRIBUTING.md.
Keep the verbose output with the revision and record any local edits. The runner prints HEAD.

```sh
scripts/field-proof/run
FIELD_PROOF_DRIVER="$PWD/scripts/field-proof/web-client.mjs" scripts/field-proof/run
scripts/field-proof/run --all
```

The first run uses generated Go clients and reloads a saved request from disk.
The second needs Node, chromium, esbuild and the locked web/node_modules.
It bundles web/src/client.ts, uses a fresh Chromium profile, discards the accepted
Start response inside fetch, reloads a blank test page and replays the saved
request through a new client. The test owns this persistence and replay.
These two runs cover transport and recipient behavior only.

Use `--all` with FIELD_PROOF_DRIVER unset and a current page built by
`just web-page`. It runs both proofs plus the built UI journey from
`web/field-test/drive.mjs` in one Go test process. The tests share a binary
build and migrated database template. Each gets its own seeded database,
project, processes and peers. Each browser driver launches fresh Chromium.
The desktop journey uses the Claude default. The 390×844 dark Chromium touch run
types a native Claude model ID that the controller also lists as a Codex alias.
The driver checks the exact pair in Start and the Claude peer checks the launch model.
Check Electron separately.

A Go overlay adds three tests to internal/integration for this process only. Its
TestMain isolates providers, builds local binaries, and prepares a temporary
store. Each test uses two private tmux servers, a loopback controller and node,
a disposable Git repository, and the integration delivery peer. Two paused
Designs originate in different sessions. The decision is the first owner
prompt. The test reads both bindings privately, watches the target via serve,
and checks the receiving peer before and after moving that session. A separate
Claude protocol peer holds the ordinary turn active until interruption.
The log distinguishes client prompt IDs from provider write UUIDs. Compare
the queued prompt ID with Say and the returned cancellation text with the
peer's second user packet. A launch line counts a provider process.

## Drive the combined UI

For a single custom run, point FIELD_PROOF_DRIVER at an absolute executable. The driver runs once
in the fixture home with PATH, HOME and TMPDIR. Resolve assets relative to
your script. Read one Stage per line from stdin and return the matching
Receipt as one JSON line on stdout, as defined in hooks.d.ts. Log diagnostics
to stderr and exit successfully after close. A failed assertion should exit
nonzero. The driver replaces all client sends. Keep the independent Go watches
and receiving peer assertions enabled.

* On open, use the supplied loopback origin. Serve the built page assets there
  via Playwright routing, pass only its public RPCs to serve with the supplied
  synthetic login in Tailscale-User-Login, and block other destinations.
  Use only the fixture Claude harness and project.
* For each reply, capture the reader watch and actual Say session and prompt
  IDs. Return after Say acceptance. The fixture completes the turn and moves
  the target between replies. Waiting for the answer before returning deadlocks.
* For start, lose the first successful response, reload, and report the IDs
  observed on acceptance and recovery. Check the UI's requests, edits and
  attribution in your driver. The fixture checks actual peer inputs.
* Return from queue after Say acceptance. The fixture waits for the corresponding
  queued watch entry before asking for interrupt. Return the actual interrupt
  response texts. Close the browser at close.
