#!/usr/bin/env bash
#
# Runs `golangci-lint run` with the arguments it is given. The justfile's lint recipe and scripts/check-changed.sh both
# lint through it.
#
#   scripts/lint.sh [PACKAGE...]
#
# It is the one run that leaves -trimpath out of GOFLAGS, which devenv-base.nix sets to -trimpath and the tags. Every
# other GOFLAGS word is kept. The devenv shares GOCACHE across worktrees, and -trimpath keeps the checkout's directory
# out of the cache keys. golangci-lint loads a cgo package through `go list -compiled`, and the cgo-generated files that
# cache keeps carry //line directives naming the absolute directory of the checkout that compiled the package first. So
# under -trimpath another checkout's lint reads those files at that old path, and godot fails with "parse input file"
# (exit 3) once that checkout is gone. Without -trimpath the directory is in the key, so a lint reads its own checkout's
# cgo files. Tests and builds keep -trimpath and the shared cache.
set -euo pipefail

read -ra words <<<"${GOFLAGS:-}"
flags=()
for word in "${words[@]}"; do
    [ "$word" = -trimpath ] || flags+=("$word")
done
GOFLAGS="${flags[*]}"
export GOFLAGS

exec golangci-lint run "$@"
