# Vada on Linux

Vada Desktop opens the real web UI from your Vada service. It needs Wayland,
Nix with flakes and a reachable service running the matching web build. It
doesn't start a daemon or a preview server. The ordinary web address still
opens in a browser.

## Install into a separate profile

From a trusted checkout at the release you want, install `vada-desktop`
into a dedicated Nix profile.

```sh
profile="${XDG_STATE_HOME:-$HOME/.local/state}/vada-desktop/profile"
mkdir -p "$(dirname "$profile")"
nix profile add --profile "$profile" .#vada-desktop
"$profile/bin/vada-desktop" --version
```

The package includes an icon and a desktop entry under
`$profile/share/applications/io.github.joshsymonds.Vada.desktop`.
Launch the binary directly, or make `$profile/share` available on your
session's XDG_DATA_DIRS for desktop discovery. The entry runs the absolute
store executable. Nothing changes your default browser, autostart or compositor.

## Connect

Use only a service you trust to read saved tabs and drafts. Replace the
example origin with your own Tailscale HTTPS origin. Connect to the tailnet
with a login allowed by the server. The service's existing web device
registration and access checks still apply. Never put a token, login,
path or query in this file. Plain HTTP is limited to loopback for local use.

```sh
config="${XDG_CONFIG_HOME:-$HOME/.config}/io.github.joshsymonds.Vada"
mkdir -p -m 700 "$config"
printf '%s\n' https://vada.example.ts.net > "$config/service"
"$profile/bin/vada-desktop"
```

For a single launch, set `VADA_URL` to override the file and `VADA_PROFILE`
to choose a separate local profile (default `default`). Use a distinct
profile per login even on the same service.
The app isolates storage by origin and profile under that config directory.
If the server is unreachable, Vada checks again every second and opens
your workspace as soon as the inbox responds. **Reconnect** retries immediately.
If the server refuses access, check your Tailscale login and device access
before selecting **Reconnect**. A temporary interruption to tab sync leaves
the current conversation open and clears its notice when sync resumes.
Click a web link in a conversation to open it in your default browser.
Middle-click and keyboard activation work too. Vada keeps your conversation
open and blocks automatic popups, links containing login credentials and
non-web destinations.

## Update and roll back

Close the app. From the same checkout at the new release, run
`nix profile upgrade --profile "$profile" --all` and check the version again.
Run `nix profile rollback --profile "$profile"` to return to the previous
generation, then relaunch. This changes only the client. It doesn't roll
back service data or your local profile. Back up private profile data while
the app is closed before changing versions.

## Optional niri rule

The Wayland app-id is `io.github.joshsymonds.Vada`. On Gnomon, if you want
the desktop visible behind transparent panes even in fullscreen, add this
window rule yourself to a niri build supporting the option.

```kdl
window-rule {
    match app-id=r#"^io\.github\.joshsymonds\.Vada$"#
    clip-fullscreen-backdrop-to-window true
}
```

Blur is optional. Enable background blur for this same match only if your
compositor supports it and you prefer a softened background. Solid panes
work without either setting.

## Reading and layout

An empty window shows Inbox automatically. It takes no tab and returns
when you close or move the last tab. Choose **New window** from the window
menu to start another window at Inbox. Saved tabs and drafts return on restart.

The tab bar sits along the bottom of the window. A brighter fill, outline and
thick top edge mark the selected tab, including when it’s pinned.

Open the tab picker on Android with the same login and controller to see
your conversation and Inbox tabs in order. Closing a tab on either device
closes it on both, usually within two seconds. Each device remembers its
own selection, reading position and drafts. Android lists a split once
and lets you choose either conversation.

Click **+** to open an Inbox tab. Conversations already open in this window
use their tab color in Inbox. Select one to go straight to its pane, with
its draft and reading position intact. The temporary Inbox goes away.
Pick any other conversation and the Inbox tab becomes its reader in place.
Pin Inbox to keep it open, or middle-click a row to open a background copy.

Archiving closes the conversation once the server confirms it. A split
keeps the other conversation open. Archiving the last conversation in a
tab closes even a pinned tab. To close a pinned tab manually, unpin it first.
The **Recently closed** list keeps the closed tab and its draft.

New tabs and duplicates use different colors until the window has used all
six. The tab title and conversation header match the accent. Right-click
a tab to change or clear its color, duplicate it, label it or pin it.

A blue dot marks unread activity. A square means work has stopped.
The square is blue and filled when there’s new activity to read and
outlined once you’ve read it. When a conversation is waiting for you,
its tab and the top edge of its pane glow slowly in peach. The glow stays
steady with reduced motion. Putting off the conversation silences the glow.

**Waiting for you** filters Inbox to conversations needing a reply. In a
conversation, the same count in the tab bar opens a list. Choosing an item
selects its existing pane in this window or opens a new tab.

Routine alerts collect under the Inbox bell without interrupting your work.
Open a notice or choose **Mark all read** to acknowledge alerts. Focusing a
window leaves them unread. Send failures still appear beside the draft.

Use the conversation's **⋯** to show the optional Inbox sidebar, find text,
set the background or close one side of a split. Pick **Split conversation**
from the tab menu, drag the divider to resize and double-click it to center.
The usage strip shows percent used, the next known reset and, when space
allows, the seven-day billed total. A number beside a provider counts stored
accounts that passed their latest access check. Providers without recorded
checks have no badge. Click the strip to see each stored account once,
including accounts with failed or missing checks.

The strip prefers a provider's current account, then the routing default.
When neither is marked, it prefers the most recently observed usable
verified reading. For native Codex this is a quota sample, not a count of
logins. Open **Window details and billing** for the other observations,
including reports whose account could not be verified.

Shell rows show the command for both Codex and Claude. Press a row to see its original invocation and available output, including while the command runs.

Sending a message returns that pane to the latest turn and follows replies.
Scrolling up pauses following, and other copies keep their own reading positions.
While following, each tab displays a recent page. Scroll up to bring earlier
rows back into view. **Find in this conversation** searches the whole loaded
transcript, including rows outside that page.

New tabs show the desktop through an 80% Vada tint (#121419) when transparency is available.
**Background** in the tab or conversation menu changes the current pane.
Choose the swatch or enter a six-digit hex color. **Vada** resets the tint.
Lower opacity reveals more of the desktop. Text stays fully opaque.
Gnomon applies Kitty’s blur through niri to the desktop behind the window.
**Set as default for new tabs** leaves existing tabs alone. **Use default**
applies the saved choice to this pane. Duplicate tabs copy their source.

Ctrl+T opens a new Inbox tab, Ctrl+W closes the selected tab and
Ctrl+Shift+T reopens the last tab you closed. Meta also works for these
three shortcuts. Ctrl+Tab moves forward and Ctrl+Shift+Tab moves back in tab order.
Meta+Shift+] and Meta+Shift+[ do the same. On Gnomon, keyd translates
the Command keys to those Control shortcuts. Escape interrupts the active
turn from its composer.

In a conversation, Page Up and Page Down scroll by a screen with a little
overlap, even while typing a reply. Scroll up to see **Jump to latest**
above the composer. Click it or press End to follow new messages again.
At the bottom, End keeps its normal text editing behavior. These controls
also work in the browser and on Android with a physical keyboard.

Scrolling back to within a few lines of the bottom resumes following.
The latest message stays in view as the composer grows.

Use `mermaid` code fences for diagrams. Write LaTeX math inline with
`$…$` or `\(…\)`, or on its own with `$$…$$`, `\[…\]` or a
`math`, `tex` or `latex` code fence. The reader renders equations locally
with KaTeX. Unsupported expressions and invalid diagrams show their source.

Open the **⋯** menu at the right of the tab bar and use **Text size** to
adjust the reading size from 14 to 24 px. Click the number to reset to 18 px.
The preference applies across windows in this desktop profile and service.
Browser settings stay separate.

## Visual checks

Run `scripts/in-devenv -c 'scripts/test-linux-desktop appearance'` on a host
with the pinned niri build and desktop test dependencies. It uses the packaged
app with synthetic conversations and prints the directory of PNG captures.
Review the inbox, menus, tabs, split views and narrow windows at actual size.
The automated checks cover pane width, horizontal overflow, toolbar alignment
and reading size across a reload. Inspect the images for clipping, contrast
and spacing as well.
