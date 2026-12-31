#!/usr/bin/env bash
# Run in scripts/in-devenv. No arguments uses the synthetic desktop service.
# For the two-client test use early, ask, then lift with VADA_TEST_URL and
# VADA_TEST_REPOSITORY_ID set to the isolated fixture.
set -euo pipefail
umask 077
cd "$(dirname "$0")/../.."
root=$(mktemp -d /tmp/vada-roles.XXXXXXXX)
trap 'rm -rf "$root"' EXIT
if [[ ${1-} == early || ${1-} == ask || ${1-} == lift || ${1-} == detach ]]; then
  # The assembler may supply a path in this journey's private temporary
  # directory to reuse the first build across fresh processes.
  bundle=${VADA_TEST_SHIPPER_BUNDLE:-$root/shipper.cjs}
  if [[ $1 == early || ! -f $bundle ]]; then
    esbuild web/desktop-test/shipper.ts --bundle --platform=node --outfile="$bundle" --log-level=warning
  fi
  node "$bundle" "$1"
  exit
fi
[[ $# == 0 ]] || { echo "usage: $0 [early|ask|lift|detach]" >&2; exit 2; }
# Check option parsing without starting a display.
xvfb=
for candidate in /nix/store/*-xvfb-run-*/bin/xvfb-run; do
  if [[ -x $candidate ]] && "$candidate" -d --help >/dev/null 2>&1; then
    xvfb=$candidate
    break
  fi
done
[[ -n $xvfb ]] || { echo "FAIL xvfb-run with -d support unavailable in /nix/store" >&2; exit 1; }
export ARTIFACTS=${ARTIFACTS:-$(mktemp -d /tmp/vada-role-shots.XXXXXXXX)}
echo "Synthetic Electron captures in $ARTIFACTS"
scripts/build-web.sh "$root/page"
go build -o "$root/service" ./scripts/desktop-service
esbuild desktop/main.ts desktop/preload.ts --bundle --platform=node --external:electron --outdir="$root/app"
esbuild web/desktop-test/roles.ts --bundle --platform=node --packages=external --outfile="$root/roles.cjs"
export NODE_PATH=$PWD/web/node_modules
# Use the same private display and profile as the desktop tests, without
# depending on the lab compositor or an installed desktop profile.
electron=(/nix/store/*-electron-[0-9]*/bin/electron)
export ELECTRON=${ELECTRON:-${electron[0]}}
unset DISPLAY WAYLAND_DISPLAY WAYLAND_SOCKET NIRI_SOCKET DBUS_SESSION_BUS_ADDRESS XAUTHORITY SWAYSOCK TMUX
unset ELECTRON_RUN_AS_NODE NODE_OPTIONS
export HOME=$root XDG_RUNTIME_DIR=$root XDG_CONFIG_HOME=$root/config XDG_DATA_HOME=$root/data XDG_CACHE_HOME=$root/cache XDG_STATE_HOME=$root/state TMPDIR=$root
export VADA_TEST_TAB_DIR=$root/tabs
"$xvfb" -d -s '-screen 0 1280x900x24 -nolisten tcp' dbus-run-session -- node "$root/roles.cjs" synthetic
