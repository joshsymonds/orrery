# Android role conversation verification

Use the combined checkout with the generated v1 Java lite bindings. The app consumes
`HeadlessSession` fields 33–37 and `HostStatusResponse.default_host` (5).

## Read back an isolated Electron action

On the host running the tagged disposable service, set `VADA_TEST_URL` to
`http://127.0.0.1:PORT` and `VADA_TEST_REPOSITORY_ID` to the opaque key of the held project.
The fixture also accepts the older `ORRERY_TEST_` prefix for each unset variable.
Use the same checkout for both reads. The JVM fixture adds the test owner and Android
device headers only to the loopback client. It disables redirects and proxies.

1. Before the web turns, run `nix develop .#android -c gradle -p android testDebugUnitTest --tests '*RoleJourneyTest.beforeElectron'`.
2. Use the web client to inspect and lift the hold. Confirm the service recorded the
   expected withdrawal once and the other project stayed unchanged. Wait for the reply.
3. Run `nix develop .#android -c gradle -p android testDebugUnitTest --tests '*RoleJourneyTest.afterElectron'`.

Require both named methods to report PASSED. They skip without the fixture inputs. The
ordinary suite runs `loopbackControl` against FakeVadaServer. The reads use ListHeadless
and the first WatchConversation snapshot, then disconnect so the service can restart.
The final check compares thread IDs, statuses and history, checks the new prompt and
reply and reopens with a fresh Android client. It compares every other listed Shipper
with the baseline. Include a second repository to demonstrate isolation. Keep the
scripted journey within the newest page of history. Inspect
`android/app/build/outputs/role-journey/{held,lifted}.json` against the fixture's expected
hold, owner text and answer. The service records establish the effect.

The tagged Go journey also supplies the early thread ID. Android marks the
early reply seen through the listed Shipper. Electron checks that read,
sends another question and marks the resulting reply seen. Android checks
the next reply is unread. In the final phase each client opens the joined
history through the original address and disconnects. A loopback fixture
records a conflicting checkout association. Each client resumes with its
saved cursor and checks only the original exchange survives, including
when paging back. The ordinary suite skips this fixture-only phase.

## Render and build for private handoff

Run `just android-test` from the combined checkout. This assembles the debug variant, runs
lint and exercises the JVM tests. `WorkspaceCaptureTest` renders native Inbox, Scheduler and Shipper
screens to `android/app/build/outputs/workspace/{roles,scheduler,shipper}-{320,360,390,412}.png`.
The narrow profile uses 1.3× text. Compare against the read-only compact v3 Inbox and chat.
These are Robolectric captures with synthetic data. They do not exercise device installation.

Record the checkout, APK size and SHA-256 alongside the passing result. Retain the exact
tested file for Josh privately. Debug signing can change the digest on another machine.

```sh
git rev-parse HEAD
apk=android/app/build/outputs/apk/debug/app-debug.apk
wc -c "$apk"
sha256sum "$apk"
```

This procedure stops before installation or distribution.
