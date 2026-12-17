#!/usr/bin/env bash
# Proof runs the reviewed shell in one checkout and the web commands in
# another. Only link a missing tree, never replace a developer's packages.
set -euo pipefail
cd "$(dirname "$0")/.."

# flake.nix already links the locked derivation and builds without Node.
if ! command -v node >/dev/null && [[ -L web/node_modules && -d web/node_modules &&
    $(readlink -f web/node_modules) == /nix/store/*/node_modules ]]; then
    exit 0
fi

node <<'NODE'
const fs = require("node:fs");
const path = require("node:path");
function fail(reason) {
    console.error("web/node_modules: " + reason + ". Run scripts/in-devenv with the matching web lock.");
    process.exit(1);
}
const candidate = fs.readFileSync("web/package-lock.json");
const packages = Object.entries(JSON.parse(candidate).packages).filter(([key]) => key !== "");
if (!packages.length || packages.some(([key]) => !key.startsWith("node_modules/") ||
    key.split("/").some(part => !part || part === "." || part === ".."))) fail("invalid lock paths");
const existing = fs.lstatSync("web/node_modules", {throwIfNoEntry: false});
let root = path.resolve("web/node_modules");
if (!existing) {
    if (fs.lstatSync("web").isSymbolicLink()) fail("refusing to write through a linked web root");
    const reviewed = process.env.DEVENV_ROOT;
    if (!reviewed || !path.isAbsolute(reviewed)) fail("missing reviewed shell");
    const web = path.join(reviewed, "web");
    const lock = path.join(web, "package-lock.json");
    if (!fs.existsSync(lock) || !fs.readFileSync(lock).equals(candidate)) {
        fail("reviewed web lock differs from candidate");
    }
    // The reviewed directory contains per-package links. Resolve their
    // immutable store root so cleanup of either checkout is independent.
    const first = path.join(web, "node_modules", packages[0][0].split("/")[1]);
    if (!fs.existsSync(first)) fail("reviewed shell lacks locked packages");
    root = path.dirname(fs.realpathSync(first));
    if (!/^\/nix\/store\/[^/]+\/node_modules$/.test(root)) fail("expected locked Nix store packages");
}
for (const [key, pkg] of packages) {
    const file = path.join(root, key.slice("node_modules/".length), "package.json");
    if (!fs.existsSync(file) || JSON.parse(fs.readFileSync(file)).version !== pkg.version) {
        fail(key + " is missing or differs from the lock");
    }
}
if (!existing) fs.symlinkSync(root, "web/node_modules", "dir");
NODE
