# Linux desktop captures

From the repository root, run the independent check with

```sh
scripts/in-devenv -c 'scripts/test-linux-desktop harness'
```

Use a Linux worker with the repository development shell, Git objects for
the reference studies, the project's web dependencies (including
`playwright-core`), Chromium, Python 3, D-Bus and Nix with flakes enabled.
The worker’s x86_64 Nix store must contain xvfb-run with `-d` for independent
displays, X11 libraries including
XTest, Mesa 26.1 EGL with software rendering and a matching niri build.
The runner checks the executable SHA-256 and version against
`nix/desktop-test.nix` for revision
`9655ace6bffda46529b857782f2570c598de039f`. A different compositor or an
unavailable nested output fails the capture.

The harness builds the web page and starts the production HTTP handler on
loopback with a temporary store, synthetic login, accounts and device
registration. It checks browser admission and refusal, then uses a synthetic
Chromium window to check the actual niri app ID, floating rule, pointer
and keyboard input, movement and revealed background pixels. The rule for
`io.github.joshsymonds.Vada` sets `clip-fullscreen-backdrop-to-window true`.
A deliberately omitted assertion must be rejected. Expect four DesktopHarness
PASS lines, the compositor revision and a sanitized report summary.

## Installed scenarios

Replace `harness` with `package`, `tabs`, `labels`, `restore`, `panes`, `focus`,
`appearance` or `combined`. Run each mode separately on the integrated revision. These
require the corresponding scenario module and the `vada-desktop` flake
output. Each invocation builds from the checkout, installs into a private
Nix profile and launches the installed desktop entry. The independent
harness does not cover the installed scenarios.

Run `appearance` for the synthetic Conversations list, reader and strip at
different sizes. Compare the conversation.png capture with the same fixture on the
base revision. The scenario closes the retained Field before comparing
reader-only tab counts, colors and widths.

Run `panes` to check the Field background before opening a reader and
after restarting the isolated client. The test moves flat colors and
four-pixel stripes behind the window. It enables blur only in the private
niri configuration and compares stripe contrast inside the board and
reader, with Background dismissed. Inspect `field-stripes.png`,
`field-frost.png`, `field-solid.png` and `field-default.png` for the grid
and marker text. Compare `reader-before.png` and `reader-after.png` for
the same conversation opened through Conversations and then reselected
from its marker. The windowed and fullscreen checks use the original rule
and flat colors.

The `Inbox reference` assertion compares the marker result with measurements
from the base Inbox. Both use session `sample` at 720×480 in the fresh
profile's default theme with Desktop tint `#243148` at 50% and reduced motion.
Both captures have controls dismissed and the composer focused. The Candidate
keeps the Field tab throughout.
Compare the two `reader.json` files for computed typography, spacing and
boxes (x, y, width, height in CSS pixels), median red, four-pixel stripe
contrast and sharp text edges. The raw sample precedes marker reselection.
Compare the frosted `reader-inbox.png` with `reader-after.png` in the
reader area. Tab strips differ between releases.

To reproduce the Inbox reference, run this from the Candidate root on
the same Linux worker. It copies only the test probe and striped backdrop
into a disposable base worktree. The runner selects the Inbox probe by
the exact base commit.

```sh
(
  set -eu
  base=$(mktemp -d)
  git worktree add --detach "$base" 130480accc3dd44cf3a0726a65d7e8ad2691ab55
  trap 'git worktree remove --force "$base"' EXIT
  cp web/desktop-test/panes.ts web/desktop-test/backdrop.py "$base/web/desktop-test/"
  (cd "$base" && scripts/in-devenv -c 'scripts/test-linux-desktop panes')
)
```

The `focus` scenario sends tab shortcuts through the nested compositor to
the installed client. Meta+Shift+[ and Ctrl+Shift+Tab select the previous
tab. Meta+Shift+] and Ctrl+Tab select the next. Gnomon's keyd translates
the Command chords to the Control chords before the app sees them.
Cycling wraps in visible order, including pins, and focuses the selected
conversation's composer. The browser keeps its own tab shortcuts.

Scenarios use `web/desktop-test/api.ts`. Controls travel over pipes.
For example, hold `Sessions.ListHeadless`, issue a request, observe the
increase in `calls`, seed a changed or empty list and fetch it before
releasing the earlier snapshot. Reseeding can also publish an external
rename to a conversation stream. Use `failNext` to break a watch and
`Inbox.Receipt` to delay acknowledgement while inspecting `Inbox.Delivery`.
Synchronize on observations and releases. Elapsed time cannot prove success.

Unknown or missing modes, rejected controls, outstanding holds or failures,
and undeclared, duplicate, false or missing assertions fail the run.
Check the exit status even when individual assertions passed.

## Isolation and reports

The runner creates a private home, XDG directories, session bus and Xvfb
display hosting niri. Input and screenshots target this nested session.
No host desktop configuration or preview server is needed. The runner
closes clients and services and removes the temporary workspace on exit.
Study rendering verifies the committed wireframe trees and substitutes
synthetic artwork for wallpaper.

The printed private directory under `/tmp` retains `report.json` once the
runner starts. It records attempt ID, Git and niri revisions, environment,
assertion results, stage, filtered interactions, comparison measurements
and runner resource usage. On failure inspect the stage, unproved assertions
and bundle location in the output. Setup can fail before a report exists.
The harness also saves synthetic movement frames as `before.png` and
`after.png`. Keep assertion names static. Never export client profiles,
credentials, device IDs, drafts, raw requests or personal imagery.

## Combined installed journey

Run `scripts/in-devenv -c 'scripts/test-linux-desktop combined'` on Gnomon.
The capture moves a pinned split tab, restarts the isolated process without
closing its windows, then checks restoration against reordered sessions and
a held list response. It exercises delivery, Escape, compositor pixels and
normal window closure while a separate browser stays connected. Expect five
DesktopCombined PASS lines and exit zero after cleanup. The revision and
installed executable path accompany the compositor revision and sanitized
report summary. Run the six individual modes separately for their matrices.

The live client uses the conversation reader.

## Paired upgrade and rollback

Use matching desktop and service builds. The service supplies the renderer.
The current preload advertises ordered startup after snapshot and pending
transfer delivery. Opening this renderer on the previous host should show
an update and relaunch message before tab writes or journal recovery.

For rollback testing, preserve the complete isolated profile before upgrading,
including local storage and the native window file. The older host cannot
read the new tab owner and pending draft fields. Restore the matching older
pair with a separate copy of its pre-upgrade profile. Retain the upgraded
profile separately so newer unsent work remains available in the current pair.

Version 1 native tabs have no account field. When a scoped Field journal,
reading anchor or pending reply identifies the tab, first launch under a
different account must leave it private. Check a Director copy as well as
an ordinary reader. Conflicting evidence or unavailable storage leaves
the tab parked. For native-only v1 data with no scoped evidence, the
first verified account in that service and profile adopts the tab once.
Close a secondary window while the other account has pinned and recently
closed tabs there. Reopen the profile as the original owner and verify its
drafts, reading positions, pins and closed tabs in the surviving window.
