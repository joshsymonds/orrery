# Orrery on Linux

Orrery Desktop opens the real web UI from your Orrery service. It needs Wayland,
Nix with flakes and a reachable service running the matching web build. It
doesn't start a daemon or a preview server. The ordinary web address still
opens in a browser.

## Install into a separate profile

From a trusted checkout at the release you want, run

```sh
profile="${XDG_STATE_HOME:-$HOME/.local/state}/orrery-desktop/profile"
mkdir -p "$(dirname "$profile")"
nix profile add --profile "$profile" .#orrery-desktop
"$profile/bin/orrery-desktop" --version
```

The package includes an icon and a desktop entry under
`$profile/share/applications/io.github.joshsymonds.Orrery.desktop`.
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
config="${XDG_CONFIG_HOME:-$HOME/.config}/io.github.joshsymonds.Orrery"
mkdir -p -m 700 "$config"
printf '%s\n' https://orrery.example.ts.net > "$config/service"
"$profile/bin/orrery-desktop"
```

For a single launch, set `ORRERY_URL` to override the file and
`ORRERY_PROFILE` to choose a separate local profile (default
`default`). Use a distinct profile per login even on the same service.
The app isolates storage by origin and profile under that config directory.
If access fails, restore connectivity or login access, then select Reconnect.
Links to other sites are blocked. Open trusted external destinations
separately in your browser.

## Update and roll back

Close the app. From the same checkout at the new release, run
`nix profile upgrade --profile "$profile" --all` and check the version again.
Run `nix profile rollback --profile "$profile"` to return to the previous
generation, then relaunch. This changes only the client. It doesn't roll
back service data or your local profile. Back up private profile data while
the app is closed before changing versions.

## Optional niri rule

The Wayland app-id is `io.github.joshsymonds.Orrery`. On Gnomon, if you want
the desktop visible behind transparent panes even in fullscreen, add this
window rule yourself to a niri build supporting the option.

```kdl
window-rule {
    match app-id=r#"^io\.github\.joshsymonds\.Orrery$"#
    clip-fullscreen-backdrop-to-window true
}
```

Blur is optional. Enable background blur for this same match only if your
compositor supports it and you prefer a softened background. Solid panes
work without either setting.
