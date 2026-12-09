#!/usr/bin/env bash
# Runs golangci-lint on the checkout it runs in, over the package patterns it is given (none lints ./...). `just lint`
# and scripts/check-changed.sh run it.
#
#   scripts/lint.sh [PATTERN...]
#
# devenv shares one Go build cache between every checkout and sets GOFLAGS -trimpath, so a cache key names no checkout.
# For a cgo package the shared entry is the processed cgo source, and its //line directives name the checkout that first
# built it. golangci-lint opens the files those directives name, so a lint in another checkout reads a file that was
# deleted with that checkout (godot: "no such file or directory").
#
# This script drops -trimpath from GOFLAGS for golangci-lint alone and keeps the -tags. Without -trimpath, Go puts each
# non-GOROOT package's directory into its action ID ("dir <p.Dir>", cmd/go buildActionID), so a checkout's own packages
# are never read from another checkout's entries. The stdlib and the module cache's packages keep their directories
# across checkouts, so they stay shared and warm. go build and go test keep -trimpath and the shared GOCACHE. The
# GOLANGCI_LINT_CACHE that devenv sets is per checkout already, and this script leaves it as it is.
set -euo pipefail

flags=""
for flag in ${GOFLAGS:-}; do
    if [ "$flag" != -trimpath ]; then
        flags="$flags $flag"
    fi
done
GOFLAGS=${flags# }
export GOFLAGS

exec golangci-lint run "$@"
