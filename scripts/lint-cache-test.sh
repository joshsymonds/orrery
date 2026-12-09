#!/usr/bin/env bash
#
# Tests that golangci-lint and go vet never read another checkout's files through a cgo package. cgo writes a package's
# source directory into its generated files' //line directives, and under -trimpath every checkout reuses the same build
# cache entries, so a cgo package whose output is not keyed by its directory would hand a second checkout the first
# checkout's generated file, which names a file the first checkout may since have deleted. The fixture is a module with
# a cgo package and a package that imports it, written into a temporary directory and copied from there. The cases run
# golangci-lint and go vet in copies that share one temporary Go build cache and one golangci-lint cache, with the
# repository's GOFLAGS. Each case is its own function and prints one PASS or FAIL line. The last cgo case checks that every
# cgo package of this checkout carries the `#cgo CFLAGS: -I${SRCDIR}` line that keys its output by directory. The cases
# that check sharing with an unchanged module use a second fixture without cgo, since golangci-lint analyses a cgo
# package again in each copy: its key names the directory.
#
# Usage: scripts/lint-cache-test.sh   (exits 0 when every case passes; run it in the devenv shell, which sets GOFLAGS)

set -euo pipefail

if [ -z "${GOFLAGS:-}" ]; then
    echo "lint-cache-test: GOFLAGS is unset; run it in the devenv shell, as just lint-cache-test does" >&2
    exit 1
fi

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
root="$(mktemp -d)"
trap 'rm -rf -- "$root"' EXIT
export GOCACHE="$root/gocache" GOLANGCI_LINT_CACHE="$root/lint-cache"

failures=0
pass() {
    echo "lint-cache-test: PASS $1"
}
fail() {
    echo "lint-cache-test: FAIL $1: $2"
    failures=$((failures + 1))
}
# show prints a case's captured output, indented under its FAIL line.
show() {
    sed 's/^/    /' "$1"
}

# write_fixture <dir>: the fixture module. pkg is the cgo package, and use imports it.
write_fixture() {
    mkdir -p "$1/pkg" "$1/use"
    printf 'module example.com/fixture\n\ngo 1.27.3\n' >"$1/go.mod"
    # golangci-lint refuses to start while another run on the machine holds its lock, and the fixture's runs have their
    # own cache, so they may run beside the others.
    printf 'version: "2"\n\nrun:\n  allow-parallel-runners: true\n\nlinters:\n  default: standard\n' \
        >"$1/.golangci.yml"
    printf '  enable:\n    - godot\n' >>"$1/.golangci.yml"
    cat >"$1/pkg/cgo.go" <<'EOF'
package pkg

/*
#cgo CFLAGS: -I${SRCDIR}
static int add(int a, int b) { return a + b; }
// add returns the sum of a and b.
*/
import "C"

// Add returns the sum of a and b, computed in C.
func Add(a, b int) int { return int(C.add(C.int(a), C.int(b))) }
EOF
    cat >"$1/use/use.go" <<'EOF'
package use

import "example.com/fixture/pkg"

// Twice returns a doubled through pkg.
func Twice(a int) int { return pkg.Add(a, a) }
EOF
}

# lint_and_vet <dir> <out>: golangci-lint and go vet over the module in <dir>, their output in <out>. It fails when
# either does.
lint_and_vet() {
    (cd "$1" && golangci-lint run ./... && go vet ./...) >"$2" 2>&1
}

# write_plain_fixture <dir>: the fixture module with no cgo package. pkg is plain Go, so golangci-lint keys its results by
# content alone: a second copy reuses them and runs no analyzer, where a cgo package is analysed again in each copy.
write_plain_fixture() {
    write_fixture "$1"
    rm -f -- "$1/pkg/cgo.go"
    cat >"$1/pkg/pkg.go" <<'EOF'
package pkg

// Add returns the sum of a and b.
func Add(a, b int) int { return a + b }
EOF
}

# lint_then_delete <dir> <out>: copies the fixture to <dir>, lints and vets it, which must pass, then deletes it.
lint_then_delete() {
    cp -r "$root/fixture" "$1"
    lint_and_vet "$1" "$2" || return 1
    rm -rf -- "$1"
}

# add_ignored_file <dir>: adds a file the build ignores to the module's pkg. golangci-lint keys its results on each
# package's source files and the ones the build ignores, not on the directory, so an identical copy would replay the
# first copy's results and never open its own cgo file. The ignored file misses that key, and golangci-lint analyses the
# copy as a checkout with an empty lint cache does, while the Go build cache still matches the first copy's entries.
add_ignored_file() {
    printf '//go:build ignore\n\npackage pkg\n' >"$1/pkg/ignored.go"
}

# shared-cache-after-first-copy-deleted: a copy lints and vets clean and is deleted. A second copy sharing both caches
# lints and vets clean too, and reads nothing of the deleted copy.
case_shared_cache_after_first_copy_deleted() {
    local name=shared-cache-after-first-copy-deleted two="$root/two" out="$root/out"
    if ! lint_then_delete "$root/one" "$out"; then
        fail "$name" "the first copy did not lint and vet clean"
        show "$out"
        return
    fi
    cp -r "$root/fixture" "$two"
    add_ignored_file "$two"
    if ! lint_and_vet "$two" "$out"; then
        fail "$name" "the second copy did not lint and vet clean"
        show "$out"
        return
    fi
    if grep -qF -e 'no such file or directory' -e "$root/one" "$out"; then
        fail "$name" "the second copy read the deleted first copy"
        show "$out"
        return
    fi
    pass "$name"
}

# reports_godot_finding <dir> <out>: golangci-lint in <dir> reports a godot finding in pkg/cgo.go and opens no missing
# file. Its output is in <out>.
reports_godot_finding() {
    if (cd "$1" && golangci-lint run ./...) >"$2" 2>&1; then
        return 1
    fi
    ! grep -qF 'no such file or directory' "$2" && grep -qE '^pkg/cgo\.go:[0-9]+:[0-9]+: .*\(godot\)$' "$2"
}

# godot-finding-in-second-copy: both copies carry the same godot finding in their cgo file. The shared build cache keys
# a cgo file's output by its text, so the second copy's cgo output is the first copy's unless its directory is in the
# key. The first copy reports the finding and is deleted. The second copy must report it in its own pkg/cgo.go without
# opening a file of the deleted copy.
case_godot_finding_in_second_copy() {
    local name=godot-finding-in-second-copy finding="$root/finding" one="$root/one-finding"
    local two="$root/two-finding" out="$root/out-finding"
    cp -r "$root/fixture" "$finding"
    sed -i 's/computed in C\.$/computed in C/' "$finding/pkg/cgo.go"
    if ! grep -qF 'computed in C' "$finding/pkg/cgo.go" || grep -qF 'computed in C.' "$finding/pkg/cgo.go"; then
        fail "$name" "the finding was not put in the fixture's cgo file"
        return
    fi
    cp -r "$finding" "$one"
    if ! reports_godot_finding "$one" "$out"; then
        fail "$name" "the first copy did not report the godot finding in pkg/cgo.go"
        show "$out"
        return
    fi
    rm -rf -- "$one"
    cp -r "$finding" "$two"
    add_ignored_file "$two"
    if ! reports_godot_finding "$two" "$out"; then
        fail "$name" "the second copy did not report the godot finding in its own pkg/cgo.go"
        show "$out"
        return
    fi
    pass "$name"
}

# repo-cgo-packages-key-by-directory: every cgo package of this checkout has a #cgo CFLAGS line naming ${SRCDIR}, so its
# cached output is keyed by this checkout's directory. See internal/store/sqlitestats.go.
case_repo_cgo_packages_key_by_directory() {
    local name=repo-cgo-packages-key-by-directory listing line dir f missing="" paths
    local -a words
    local template='{{if .CgoFiles}}{{.Dir}}{{range .CgoFiles}} {{.}}{{end}}{{"\n"}}{{end}}'
    if ! listing=$(cd "$repo" && go list -f "$template" ./...); then
        fail "$name" "go list ./... failed"
        return
    fi
    while IFS= read -r line; do
        [ -n "$line" ] || continue
        read -r -a words <<<"$line"
        dir=${words[0]}
        paths=()
        for f in "${words[@]:1}"; do
            paths+=("$dir/$f")
        done
        grep -qE '^#cgo CFLAGS: .*\$\{SRCDIR\}' "${paths[@]}" || missing="$missing ${dir#"$repo"/}"
    done <<<"$listing"
    if [ -n "$missing" ]; then
        fail "$name" "cgo packages without a #cgo CFLAGS line naming \${SRCDIR}:$missing"
        return
    fi
    pass "$name"
}

# reports_unused <dir> <file> <out>: golangci-lint in <dir> fails, and reports an unused function in <file> with its line and
# the unused linter. Its output is in <out>. <file> is a regular expression.
reports_unused() {
    if (cd "$1" && golangci-lint run ./...) >"$3" 2>&1; then
        return 1
    fi
    grep -qE "^$2:[0-9]+:[0-9]+: .*\(unused\)\$" "$3"
}

# unchanged-second-copy-has-no-stages: a plain copy lints and vets clean and is deleted. A second copy of the unchanged
# module shares the cache, lints clean in verbose mode, and its analyzers run no stage.
case_unchanged_second_copy_has_no_stages() {
    local name=unchanged-second-copy-has-no-stages one="$root/plain-one" two="$root/plain-two" out="$root/out-plain"
    cp -r "$root/plain" "$one"
    if ! lint_and_vet "$one" "$out"; then
        fail "$name" "the first copy did not lint and vet clean"
        show "$out"
        return
    fi
    rm -rf -- "$one"
    cp -r "$root/plain" "$two"
    if ! (cd "$two" && golangci-lint run -v ./...) >"$out" 2>&1; then
        fail "$name" "the second copy did not lint clean"
        show "$out"
        return
    fi
    if ! grep -qE 'analyzers took [^ ]+ with no stages' "$out"; then
        fail "$name" "the second copy ran analyzers on the unchanged module"
        show "$out"
        return
    fi
    pass "$name"
}

# dependent-change-in-second-copy: a plain copy lints and vets clean and is deleted. A second copy adds an unused function
# to use, which imports pkg, and lint reports it with its file, line and linter, though the first copy linted clean.
case_dependent_change_in_second_copy() {
    local name=dependent-change-in-second-copy first="$root/plain-first" two="$root/plain-dependent"
    local out="$root/out-dependent"
    cp -r "$root/plain" "$first"
    if ! lint_and_vet "$first" "$out"; then
        fail "$name" "the first copy did not lint and vet clean"
        show "$out"
        return
    fi
    rm -rf -- "$first"
    cp -r "$root/plain" "$two"
    printf '\nfunc helper() int { return 1 }\n' >>"$two/use/use.go"
    if ! reports_unused "$two" 'use/use\.go' "$out"; then
        fail "$name" "the second copy did not report the unused function in use/use.go"
        show "$out"
        return
    fi
    pass "$name"
}

# dependency-change-in-second-copy: a plain copy lints and vets clean and is deleted. A second copy adds an unused function
# to pkg, which use imports, and lint reports it in pkg/pkg.go, though the first copy linted clean.
case_dependency_change_in_second_copy() {
    local name=dependency-change-in-second-copy first="$root/plain-first-dep" two="$root/plain-dependency"
    local out="$root/out-dependency"
    cp -r "$root/plain" "$first"
    if ! lint_and_vet "$first" "$out"; then
        fail "$name" "the first copy did not lint and vet clean"
        show "$out"
        return
    fi
    rm -rf -- "$first"
    cp -r "$root/plain" "$two"
    printf '\nfunc helper() int { return 1 }\n' >>"$two/pkg/pkg.go"
    if ! reports_unused "$two" 'pkg/pkg\.go' "$out"; then
        fail "$name" "the second copy did not report the unused function in pkg/pkg.go"
        show "$out"
        return
    fi
    pass "$name"
}

# two-copies-lint-at-once: two copies of the plain module lint at the same time, against one cache that neither has filled,
# and both finish clean.
case_two_copies_lint_at_once() {
    local name=two-copies-lint-at-once a="$root/plain-a" b="$root/plain-b" shared="$root/lint-cache-at-once"
    local pa pb ra=0 rb=0
    cp -r "$root/plain" "$a"
    cp -r "$root/plain" "$b"
    (cd "$a" && GOLANGCI_LINT_CACHE="$shared" golangci-lint run ./...) >"$root/out-a" 2>&1 &
    pa=$!
    (cd "$b" && GOLANGCI_LINT_CACHE="$shared" golangci-lint run ./...) >"$root/out-b" 2>&1 &
    pb=$!
    wait "$pa" || ra=$?
    wait "$pb" || rb=$?
    if [ "$ra" -ne 0 ] || [ "$rb" -ne 0 ]; then
        fail "$name" "the copies exited $ra and $rb"
        show "$root/out-a"
        show "$root/out-b"
        return
    fi
    pass "$name"
}

write_fixture "$root/fixture"
write_plain_fixture "$root/plain"
case_shared_cache_after_first_copy_deleted
case_godot_finding_in_second_copy
case_repo_cgo_packages_key_by_directory
case_unchanged_second_copy_has_no_stages
case_dependent_change_in_second_copy
case_dependency_change_in_second_copy
case_two_copies_lint_at_once

if [ "$failures" -gt 0 ]; then
    echo "lint-cache-test: $failures failed"
    exit 1
fi
