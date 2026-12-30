# Field recipient proof

Run in the checkout being verified, with the integration test dependencies from CONTRIBUTING.md.
Keep the verbose output with the revision and record any local edits. The runner prints HEAD.

```sh
scripts/field-proof/run
FIELD_PROOF_DRIVER="$PWD/scripts/field-proof/web-client.mjs" scripts/field-proof/run
```

The first run uses generated Go clients and reloads a saved request from disk.
The second needs Node, chromium, esbuild and the locked web/node_modules.
It bundles web/src/client.ts, uses a fresh Chromium profile, discards the accepted
Start response inside fetch, reloads a blank test page and replays the saved
request through a new client. The test owns this persistence and replay.
Neither run proves Field UI behavior, draft recovery, model discovery, late
response handling across tabs, nor phone or Electron behavior.

A Go overlay adds one test to internal/integration for this process only. Its
TestMain isolates providers, builds local binaries, and prepares a temporary
store. The test uses two private tmux servers, a loopback controller and node,
a disposable Git repository, and the integration delivery peer. Two paused
Designs originate in different sessions. The decision is the first owner
prompt. The test reads both bindings privately, watches the target via serve,
and checks the receiving peer before and after moving that session. A separate
Claude protocol peer holds the ordinary turn active until interruption.
The log distinguishes client prompt IDs from provider write UUIDs. Compare
the queued prompt ID with Say and the returned cancellation text with the
peer's second user packet. A launch line counts a provider process.

## Drive the combined UI

Point FIELD_PROOF_DRIVER at an absolute executable. The driver runs once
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
