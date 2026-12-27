#!/usr/bin/env bash
# Run in scripts/in-devenv. No arguments uses the synthetic desktop service.
# For the two-client test use ask, then lift with ORRERY_TEST_URL and
# ORRERY_TEST_REPOSITORY_ID set to the isolated fixture.
set -euo pipefail
umask 077
cd "$(dirname "$0")/../.."
bundle_shipper() {
  esbuild web/desktop-test/shipper.ts --bundle --platform=node --outfile="$1" --log-level=warning
}
# The Go journey owns its temporary directory across both Node processes.
if [[ $# == 2 && $1 == bundle ]]; then
  bundle_shipper "$2"
  exit
fi
root=$(mktemp -d /tmp/orrery-roles.XXXXXXXX)
trap 'rm -rf "$root"' EXIT
if [[ ${1-} == ask || ${1-} == lift ]]; then
  bundle_shipper "$root/shipper.cjs"
  node "$root/shipper.cjs" "$1"
  exit
fi
[[ $# == 0 ]] || { echo "usage: $0 [ask|lift|bundle FILE]" >&2; exit 2; }
export ARTIFACTS=${ARTIFACTS:-$(mktemp -d /tmp/orrery-role-shots.XXXXXXXX)}
echo "Synthetic Electron captures in $ARTIFACTS"
scripts/build-web.sh "$root/page"
go build -o "$root/service" ./scripts/desktop-service
esbuild desktop/main.ts desktop/preload.ts --bundle --platform=node --external:electron --outdir="$root/app"
esbuild web/desktop-test/roles.ts --bundle --platform=node --packages=external --outfile="$root/roles.cjs"
export NODE_PATH=$PWD/web/node_modules
# Use the same private display and profile as the desktop tests, without
# depending on the lab compositor or an installed desktop profile.
electron=(/nix/store/*-electron-[0-9]*/bin/electron)
xvfb=(/nix/store/*-xvfb-run-*/bin/xvfb-run)
export ELECTRON=${ELECTRON:-${electron[0]}}
unset DISPLAY WAYLAND_DISPLAY WAYLAND_SOCKET NIRI_SOCKET DBUS_SESSION_BUS_ADDRESS XAUTHORITY SWAYSOCK TMUX
unset ELECTRON_RUN_AS_NODE NODE_OPTIONS
export HOME=$root XDG_RUNTIME_DIR=$root XDG_CONFIG_HOME=$root/config XDG_DATA_HOME=$root/data XDG_CACHE_HOME=$root/cache XDG_STATE_HOME=$root/state TMPDIR=$root
export ORRERY_TEST_TAB_DIR=$root/tabs
"${xvfb[0]}" -a -s '-screen 0 1280x900x24 -nolisten tcp' dbus-run-session -- node "$root/roles.cjs" "$@"
