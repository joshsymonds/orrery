#!/usr/bin/env bash
# Tests scripts/ensure-web-modules.sh and the page build. Run it from the devenv shell: it copies the build scripts into
# a checkout with no web/node_modules.
set -euo pipefail
cd "$(dirname "$0")/.."
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
unset ORRERY_WEB_NODE_MODULES
mkdir -p "$scratch"/{scripts,web}
cp scripts/{gen-stories,build-web}.sh "$scratch/scripts/"
if [[ -e scripts/ensure-web-modules.sh ]]; then
    cp scripts/ensure-web-modules.sh "$scratch/scripts/"
fi
cp -r --parents android/app/src/main/res/font "$scratch/"
cp -r testdata "$scratch/"
mkdir "$scratch/desktop"
cp desktop/state.ts "$scratch/desktop/"
cp -r web/{src,diagram,package.json,package-lock.json,tsconfig.json} "$scratch/web/"
cd "$scratch"

scripts/gen-stories.sh
tsc --noEmit -p web
echo 'isolated Node types resolved'
echo 'import { create } from "@bufbuild/protobuf"; console.log(typeof create)' >web/probe.js
esbuild web/probe.js --bundle --platform=node --outfile=probe.cjs --log-level=warning
[[ $(node probe.cjs) == function ]]
echo 'isolated dependency bundle passed'
[[ -L web/node_modules && $(readlink web/node_modules) == /nix/store/*/node_modules ]]
echo 'linked modules from the shell'

unlink web/node_modules
scripts/build-web.sh page
[[ -s page/main.js && -s page/build.txt ]]
echo 'unlinked page build passed'
link=$(stat -c %i web/node_modules)
# Recreate the flake build's prelinked tree and toolchain without Node.
mkdir tools
for tool in bash cat dirname readlink rm mkdir cp esbuild sha256sum cut; do
    ln -s "$(command -v "$tool")" "tools/$tool"
done
DEVENV_ROOT=/absent PATH="$scratch/tools" bash scripts/build-web.sh prelinked
[[ $(stat -c %i web/node_modules) == "$link" ]]
cmp page/build.txt prelinked/build.txt
echo 'prelinked build preserved'

unlink web/node_modules
cp web/package-lock.json lock
node -e 'const p = require("./web/package-lock.json"); p.packages["node_modules/preact"].version = "0.0.0"; console.log(JSON.stringify(p))' >changed
mv changed web/package-lock.json
if scripts/build-web.sh bad 2>err; then exit 1; fi
grep -q 'lock' err
[[ ! -e web/node_modules && ! -e bad ]]
# A matching lock beside the wrong installed packages is also insufficient.
mkdir -p stale/web
cp web/package-lock.json stale/web/
ln -s "$DEVENV_ROOT/web/node_modules" stale/web/node_modules
if DEVENV_ROOT="$scratch/stale" scripts/build-web.sh stale-page 2>err; then exit 1; fi
grep -q 'preact' err
[[ ! -e web/node_modules && ! -e stale-page ]]
echo 'mismatched packages refused'
mv lock web/package-lock.json
mkdir -p untrusted/web/node_modules
cp web/package-lock.json untrusted/web/
if DEVENV_ROOT="$scratch/untrusted" scripts/build-web.sh missing 2>err; then exit 1; fi
[[ ! -e web/node_modules && ! -e missing ]]
mkdir untrusted/web/node_modules/@babel
if DEVENV_ROOT="$scratch/untrusted" scripts/build-web.sh unsafe 2>err; then exit 1; fi
[[ ! -e web/node_modules && ! -e unsafe ]]
echo 'failed preparation blocked execution'
mkdir web/node_modules
echo owned >web/node_modules/mine
if scripts/build-web.sh incomplete 2>err; then exit 1; fi
[[ $(cat web/node_modules/mine) == owned && ! -e incomplete ]]
echo 'unrelated content preserved'
