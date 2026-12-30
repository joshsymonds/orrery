#!/usr/bin/env bash
# Real go test -exec, race, coverage merge, CPU records and socket checks in a tiny module.
set -euo pipefail
unset VADA_WORKSPACE_CACHE_KEY
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$(dirname "$0")/.."
mkdir -p "$work/repo"/{scripts,testdata,internal/{integration,delivery,enginehost}}
cp scripts/{coverage.sh,coverage-resume.py,test-budget.sh,test-deadline.sh} "$work/repo/scripts/"
cd "$work/repo"
git init -q
echo '{}' >testdata/test-budget.json
echo 'module example.org/fixture' >go.mod
printf 'test-artifacts/\ncoverage*.out\n' >.gitignore
export RUN_LOG="$work/events" GOMAXPROCS=2
for name in integration delivery enginehost; do
    echo "package $name
func Answer() int { return 42 }" >"internal/$name/value.go"
    cat >"internal/$name/value_test.go" <<GO
package $name
import ("os"; "testing"; "fmt"; "path/filepath"; "strings")
func TestAnswer(t *testing.T) {
    f, err := os.OpenFile(os.Getenv("RUN_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
    if err != nil { t.Fatal(err) }
    fmt.Fprintln(f, "$name")
    f.Close()
    if "$name" == "delivery" {
        err = os.MkdirAll(filepath.Join(os.Getenv("TMUX_TMPDIR"), fmt.Sprint("tmux-",os.Getuid())), 0700)
        if err != nil { t.Fatal(err) }
    }
    if prefix := os.Getenv("CHECK_LDFLAGS"); prefix != "" && !strings.HasPrefix(os.Getenv("NIX_LDFLAGS"), prefix) {
        t.Fatal("unexpected linker flags", os.Getenv("NIX_LDFLAGS"))
    }
    if Answer() != 42 { t.Error("wrong answer") }
}
GO
done
# Like TestWatchIdleReply, the delivery test depends on a separately built
# fleet helper. Changing the helper does not change the delivery test binary.
mkdir -p scripts/delivery/fleet internal/redact
echo 'package redact
const Value = "first"' >internal/redact/marker.go
echo 'package main
import "example.org/fixture/internal/redact"
const marker = "original" + redact.Value' >scripts/delivery/fleet/watch.go
sed -i 's/!= 42/!= 0/' internal/integration/value_test.go
git add .
git -c user.name=Test -c user.email=test@example.org commit -qm initial
run() {
    : >"$RUN_LOG"
    local code=0
    scripts/coverage.sh "$1" >"$work/output" 2>&1 || code=$?
    if [[ "$code" != "$2" || "$(sort "$RUN_LOG" | xargs)" != "$3" ]]; then
        cat "$work/output" >&2
        echo "expected $1 exit $2 and packages '$3', got $code and '$(sort "$RUN_LOG" | xargs)'" >&2
        exit 1
    fi
}
all='delivery enginehost integration'
run all 1 "$all"
grep -q 'wrong answer' "$work/output"
sed -i 's/!= 0/!= 42/' internal/integration/value_test.go
git -c user.name=Test -c user.email=test@example.org commit -qam correction
run resume 0 integration
grep -q 'coverage: 100.0%' "$work/output"
grep -q 'packages run=1 reused=2' "$work/output"
[[ $(wc -l <test-artifacts/test-budget.record) == 3 ]]
sort coverage.out >"$work/resumed"
run all 0 "$all"
sort coverage.out | cmp - "$work/resumed"

# Scheduled captures use disposable repositories, even on the same worker.
# Keep the Go toolchain cache outside the fixture cache.
(
    export XDG_CACHE_HOME="$work/cache"
    export VADA_WORKSPACE_CACHE_KEY="$(printf 'a%.0s' {1..64})"
    # devenv puts a checkout-specific path under a regular file on the
    # linker search path. A real library directory must survive unchanged.
    touch "$work/first-devenv-shell-env" "$work/second-devenv-shell-env"
    mkdir -p "$work/real-devenv-shell-env/lib"
    export CHECK_LDFLAGS="-rpath $work/real-devenv-shell-env/lib"
    export NIX_LDFLAGS="-rpath $work/first-devenv-shell-env/lib $CHECK_LDFLAGS ${NIX_LDFLAGS:-}"
    git clone -q "$work/repo" "$work/first"
    git clone -q "$work/repo" "$work/second"
    cd "$work/first"
    git checkout -q HEAD^
    run all 1 "$all"
    cd "$work/second"
    export NIX_LDFLAGS="${NIX_LDFLAGS/first-devenv-shell-env/second-devenv-shell-env}"
    rm -rf "$work/first"
    run resume 0 integration
    grep -q 'packages run=1 reused=2' "$work/output"
    sort coverage.out | cmp - "$work/resumed"
    # A fresh run must actually test, and a failed package loses its pass.
    sed -i 's/!= 42/!= 0/' internal/delivery/value_test.go
    run all 1 "$all"
    cd "$work/repo"
    run resume 0 delivery
    git clone -q "$work/repo" "$work/third"
    cd "$work/third"
    sed -i 's/original/revised/' scripts/delivery/fleet/watch.go
    run resume 0 'delivery integration'
    grep -q 'packages run=2 reused=1' "$work/output"
    sed -i 's/first/next/' internal/redact/marker.go
    run resume 0 'delivery integration'
    export VADA_WORKSPACE_CACHE_KEY="$(printf 'b%.0s' {1..64})"
    run resume 0 "$all"
)
# Corruption cannot stand in for measured coverage or a passing test.
slot=$(printf 'internal/delivery' | sha256sum | cut -d' ' -f1)
truncate -s 15 ".git/vada-coverage/$slot.gz"
# A new assertion must run even after a complete pass.
sed -i 's/!= 42/!= 0/' internal/enginehost/value_test.go
run resume 1 'delivery enginehost'
# No successful fragment can stand in for a changed fixture or a failed package.
echo changed >internal/integration/input.txt
run resume 1 "$all"
run resume 1 enginehost
sed -i 's/!= 0/!= 42/' internal/enginehost/value_test.go
printf 'func Uncovered() { println("never executed") }\n' >>internal/enginehost/value.go
# The integration package builds external commands. Delivery is independent.
run resume 1 'enginehost integration'
grep -q 'coverage 75.0% is below 80% threshold' "$work/output"
# Move an existing statement. An old zero-count block must not survive.
sed -i 's/return 42/return  42/' internal/enginehost/value.go
run resume 1 'enginehost integration'
grep -q 'coverage 75.0% is below 80% threshold' "$work/output"
# The server reads the node sources, even files omitted by Go's build.
mkdir -p internal/{server,node}
echo 'package node' > internal/node/_extra_test.go
cat >internal/server/scan_test.go <<'GO'
package server
import ("os"; "testing"; "strings")
func TestScan(t *testing.T) {
    data, err := os.ReadFile("../node/_extra_test.go")
    if err != nil || strings.Contains(string(data), "forbidden") { t.Fatal("node scan failed") }
}
GO
sed -i '/^func Uncovered/d' internal/enginehost/value.go
run resume 0 'enginehost integration'
echo '// forbidden' >>internal/node/_extra_test.go
run resume 1 ''
grep -q 'node scan failed' "$work/output"
echo 'coverage-resume-test: passed'
