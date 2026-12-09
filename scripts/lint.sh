#!/usr/bin/env bash
# Runs golangci-lint on the checkout it runs in, over the package patterns it is given (none lints ./...). `just lint`
# and scripts/check-changed.sh run it.
#
#   scripts/lint.sh [PATTERN...]
#
# devenv's GOFLAGS carry -trimpath, which keeps a checkout's directory out of the build cache's keys, so every checkout
# at the same source shares what it compiled. For a cgo package the shared entry is the processed cgo source, whose
# //line directives name the checkout that first built it. golangci-lint opens the files those directives name, so a
# lint in another checkout reads a file that was deleted with its checkout (godot: "no such file or directory").
#
# This script drops -trimpath from GOFLAGS for lint alone. The checkout's directory then goes into each key, and lint
# reads only the checkout it runs in. go build and go test keep -trimpath and the shared cache. The cost is that lint
# compiles the module's packages again for each checkout, rather than reusing the entries of another checkout.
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
