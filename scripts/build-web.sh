#!/usr/bin/env bash
# Assemble the page, including the separate Mermaid document and the pinned
# renderer from the Nix environment. Only a diagram loads the renderer.
# Hash the entry script (with an empty build) and the diagram code together.
# Host.Status reports build.txt so an older page can detect the change.
set -euo pipefail

if [ "$#" -ne 1 ]; then
    echo "usage: scripts/build-web.sh <output directory>" >&2
    exit 2
fi

cd "$(dirname "$0")/.."
out=$1

rm -rf "$out"
mkdir -p "$out"
cp web/src/index.html "$out/index.html"
cp web/diagram/* "$ORRERY_MERMAID"/* "$out/"
bundle() {
    esbuild web/src/main.tsx web/src/style.css \
        --bundle --minify --format=esm --outbase=web/src --outdir="$out" \
        "--loader:.ttf=file" "--asset-names=[name]" --log-level=warning "--define:ORRERY_PAGE_BUILD=\"$1\""
}
bundle ""
build=$(cat "$out"/main.js "$out"/diagram.{html,js} "$out"/mermaid.min.js | sha256sum | cut -d' ' -f1)
bundle "$build"
printf '%s\n' "$build" >"$out/build.txt"
