#!/usr/bin/env bash
#
# Runs golangci-lint with the devenv's GOFLAGS minus -trimpath, so `scripts/lint.sh ARGS` is `golangci-lint run ARGS` with
# every other GOFLAGS word kept, the -tags word included. The devenv sets -trimpath for builds and tests, so their
# packages are shared across checkouts of the same sources in the Go build cache. For lint that sharing hands a later
# checkout the cgo output of an earlier one: cmd/cgo writes the generated files of internal/store with //line
# directives naming the checkout they were built in, and godot then opens that checkout's file, which fails once the
# checkout is deleted. Without -trimpath the cgo output is keyed by the checkout's directory, so it names a file in the
# checkout being linted. See scripts/lint-moved-checkout-test.sh.
set -euo pipefail

read -r -a words <<<"${GOFLAGS:-}"
flags=()
for word in "${words[@]}"; do
    if [ "$word" != -trimpath ]; then
        flags+=("$word")
    fi
done
GOFLAGS="${flags[*]}" golangci-lint run "$@"
