//go:build proofreplay

package integration_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const replayModule = "github.com/joshsymonds/orrery"
const replayShared = "internal/push/testdata/epic_payloads.json"

func replayRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Adapt only the project-specific module and shared input names. The module
// lives in a remote-free Git repository and has no external dependencies.
func replayCheckout(t *testing.T, e coverageEdit, control string) coverageRepo {
	return replayCheckoutWithDeclaration(t, e, control, replayRead(t, "../../.orrery/proofs.toml"))
}

func replayCheckoutWithDeclaration(t *testing.T, e coverageEdit, control, declaration string) coverageRepo {
	r := newCoverageRepo(t)
	write := func(path, body string) { stepReadoptWrite(t, filepath.Join(r.dir, path), body) }
	script := func(path, body string) {
		write(path, "#!/usr/bin/env bash\nset -euo pipefail\n"+body+"\n")
		if err := os.Chmod(filepath.Join(r.dir, path), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path := range strings.Lines(stepReadoptGit(t, r.dir, "ls-files")) {
		path = strings.TrimSpace(path)
		if strings.HasSuffix(path, ".go") || path == "go.mod" || strings.HasSuffix(path, ".kts") {
			data := replayRead(t, filepath.Join(r.dir, path))
			write(
				path,
				strings.NewReplacer("example.invalid/replay", replayModule, sharedCoverageInput, replayShared).
					Replace(data),
			)
		}
	}
	write(replayShared, "{}\n")
	write(".orrery/proofs.toml", declaration)
	write(".gitignore", "web/build/page/\nweb/build/*.mjs\nweb/src/catalog/\nandroid/app/build/\n")
	write("nix/local.nix", "{}\n")
	write("flake.nix", "{ }\n")
	for _, file := range []string{"flake.lock", "devenv.lock"} {
		write(file, `{"nodes":{"nixpkgs":{"locked":{"rev":"local"}}}}`+"\n")
	}
	write("docs/architecture.md", "See base.Value\n")
	// Broad runs of the current catalog also execute the real guide reader.
	// Keep the historical change list and inventory untouched.
	write("CONTRIBUTING.md", "orrery plan trace, proof_get, Proofs.Get\n")
	write("internal/integration/proof_guide_test.go", replayRead(t, "proof_guide_test.go"))
	write(
		".orrery/project.toml",
		"gate = \"check\"\nkinds = [\"push-main\",\"tag\",\"command\",\"command\",\"command\"]\n",
	)
	write(".orrery/proof-stages.toml", "gate = \"check\"\n")
	write("internal/enginehost/parity_test.go", `package enginehost
import ("os";"strings";"testing")
func TestCompositionGateParity(t *testing.T){
 stages,err:=os.ReadFile("../../.orrery/proof-stages.toml");if err!=nil{t.Fatal(err)}
 project,err:=os.ReadFile("../../.orrery/project.toml");if err!=nil{t.Fatal(err)}
 if !strings.Contains(string(project),strings.TrimSpace(string(stages))){t.Fatal("missing gate")}
}
`)
	release := "internal/enginehost/TestOrreryReleaseStepsProjectFileAccepted_test.go"
	write(release, `package enginehost
import ("testing";"os";"strings")
func TestOrreryReleaseStepsProjectFileAccepted(t *testing.T){
 b,err:=os.ReadFile("../../.orrery/project.toml")
 if err!=nil || strings.TrimSpace(string(b))!="gate = \"check\"\nkinds = [\"push-main\",\"tag\",\"command\",\"command\",\"command\"]"{t.Fatal(string(b),err)}
}
`)
	if control == "missed_reader" {
		stepReadoptGit(t, r.dir, "rm", "-f", release)
	}
	value := "package base\nfunc Value() int {return twice(21)}\nfunc twice(n int) int {if n<0{return 0}; x:=n+n; return x}\n"
	if control == "coverage_drop" {
		value += "func Untested() int { return 0 }\n"
	}
	write("internal/base/value.go", value)
	write("internal/base/value_test.go", `package base
import "testing"
func TestValue(t *testing.T){ if Value()!=42 {t.Fatal(Value())} }
`)
	write("testdata/test-budget.json", `{"internal/base":1}`)
	for _, name := range strings.Fields("test-deadline test-budget test-budget-test check-nix-pin box-cache box-cache-test verify/gate-tail verify/gate-tail-test") {
		path := "scripts/" + name + ".sh"
		body := replayRead(t, "../../"+path)
		if name == "test-deadline" {
			body = "if [[ -n ${TMUX_TMPDIR:-} ]]; then mkdir -p \"$TMUX_TMPDIR/tmux-$UID\"; fi\n" + body
		}
		script(path, body)
	}
	script("scripts/check-doc-cites.sh", `grep -Fx 'See base.Value' docs/architecture.md
grep -F 'func Value()' internal/base/value.go`)
	write(".golangci.yml", `version: "2"
linters:
  default: none
  enable: [govet, ineffassign]
`)
	script("scripts/lint.sh", `echo golangci-lint run "$@"
export TMPDIR=$(mktemp -d)
trap 'rm -rf "$TMPDIR"' EXIT
export GOLANGCI_LINT_CACHE="$TMPDIR/cache"
`+replayRead(t, "../../scripts/lint.sh"))
	script("scripts/lint-test.sh", `scripts/lint.sh ./internal/base | grep -Fx 'golangci-lint run ./internal/base'`)
	if control == "script_failure" {
		script("scripts/lint-test.sh", "echo broken-lint >&2; exit 23")
	}
	script("scripts/lint-cache-test.sh", `go vet ./internal/base
go vet ./internal/mid`)
	script("scripts/lint-moved-checkout-test.sh", `d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
cp -r go.mod internal scripts .golangci.yml "$d"
(cd "$d"; scripts/lint.sh ./internal/base)`)
	script("scripts/check-changed-test.sh", `git diff --name-only HEAD^ HEAD | grep -Fx scripts/go-test-report.sh
go test -json ./internal/base | jq -se 'any(.[]; .Action=="pass" and .Test=="TestValue")'`)
	script("scripts/test-deadline-test.sh", `export ORRERY_TEST_CPU_FILE=$(mktemp)
trap 'rm -f "$ORRERY_TEST_CPU_FILE"' EXIT
"$PWD/scripts/test-deadline.sh" bash -c 'exit 17' && exit 1 || test "$?" = 17
grep '^\. ' "$ORRERY_TEST_CPU_FILE"`)
	script("scripts/gate-remote-test.sh", `test -z "$(git remote)"
test "$(git archive HEAD go.mod | tar -xO)" = "$(cat go.mod)"`)
	script("scripts/role-parity-test.sh", `grep -F 'roles' internal/store/schema.sql
grep -F 'roles' internal/store/query.sql`)
	for _, name := range []string{"tmux", "holder"} {
		write("internal/"+name+"test/cmd/"+name+"reap/main.go", fmt.Sprintf(`package main
import ("os";"fmt")
func main(){
 const path=".orphan-%s"
 if err:=os.WriteFile(path,[]byte("orphan"),0600);err!=nil{panic(err)}
 if err:=os.Remove(path);err!=nil{panic(err)}
 fmt.Println("removed",path)
}
`, name))
	}
	write(
		"justfile",
		"reap-test-tmux:\n    go run ./internal/tmuxtest/cmd/tmuxreap\nreap-test-holders:\n    go run ./internal/holdertest/cmd/holderreap\n",
	)
	write("internal/store/migration.sql", "CREATE TABLE roles (id INTEGER PRIMARY KEY);\n")
	write("internal/store/schema.sql", replayRead(t, filepath.Join(r.dir, "internal/store/migration.sql")))
	// Exercise the Python reader against the reduced store without a database.
	write("internal/store/postgres/schema_test.py", `from pathlib import Path
import unittest

class SourceTest(unittest.TestCase):
    def test_schema(self):
        self.assertIn("CREATE TABLE roles", Path("internal/store/schema.sql").read_text())
`)
	write("internal/store/query.sql", "-- name: GetRole :one\nSELECT id FROM roles WHERE id = ?;\n")
	// Keep SQL generator output in a separate module so the coverage boundary
	// is determined by the hand-written fixture, independent of sqlc version.
	write("internal/store/sqlcgen/go.mod", "module example.invalid/sql\n\ngo 1.23\n")
	write("sqlc.yaml", `version: "2"
sql:
  - engine: sqlite
    schema: internal/store/schema.sql
    queries: internal/store/query.sql
    gen:
      go:
        package: sqlcgen
        out: internal/store/sqlcgen
`)
	write("internal/store/fresh_test.go", `package store
import ("testing";"os";"bytes")
func TestStoreFreshSchemaMatchesMigrations(t *testing.T){
 b,err:=os.ReadFile("migration.sql");if err!=nil{t.Fatal(err)}
 if os.Getenv("ORRERY_WRITE_FRESH_SCHEMA")=="1"{if err:=os.WriteFile("schema.sql",b,0600);err!=nil{t.Fatal(err)}}
 got,err:=os.ReadFile("schema.sql");if err!=nil||!bytes.Equal(bytes.TrimSpace(got),bytes.TrimSpace(b)){t.Fatal(string(got),err)}
}
`)
	write("proto/example.proto", "syntax = \"proto3\";\npackage sample;\nmessage Input { string id = 1; }\n")
	write("proto/buf.yaml", "version: v2\nlint:\n  use: [BASIC]\n  except: [PACKAGE_DIRECTORY_MATCH]\n")
	script("tools/buf", replayBuf)
	write("web/tsconfig.json", `{"compilerOptions":{"target":"es2022","strict":true}}`)
	write("web/src/a.ts", "export const answer = 42;\n")
	write("web/src/a.test.ts", `import {answer} from './a'
if (answer !== 42) throw Error("answer")
`)
	script("scripts/gen-stories.sh", `mkdir -p web/src/catalog
for name in registry components; do echo "export {answer} from '../a'" > web/src/catalog/$name.gen.ts; done`)
	script("scripts/build-web.sh", `mkdir -p "$1"
esbuild web/src/a.ts --bundle --outfile="$1/main.js"
echo '<script src="main.js"></script>' > "$1/index.html"
echo 'body{}' > "$1/style.css"
sha256sum "$1/main.js" > "$1/build.txt"`)
	write("observability/rules.yml", "groups:\n- name: local\n  rules:\n  - record: local_sum\n    expr: sum(local)\n")
	write("observability/orrery-rules.test.yml", `rule_files: [rules.yml]
tests:
- input_series:
  - series: local
    values: '42'
  promql_expr_test:
  - expr: local_sum
    exp_samples:
    - labels: local_sum
      value: 42
`)
	write("android/app/src/test/kotlin/Example.kt", "class Example\n")
	script("tools/nix", replayAndroid)
	for _, argv := range [][]string{{"sqlc", "generate"}, {"tools/buf", "generate"}, {"tools/buf", "generate", "--template", "buf.gen.android.yaml"}, {"tools/buf", "generate", "--template", "buf.gen.web.yaml"}} {
		cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
		cmd.Dir = r.dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %v %s", argv, err, out)
		}
	}
	// Every package emits a real test event, including leaf binaries. A
	// race-only witness makes dropping -race detectable in the raw streams.
	listing := coverageGo(t, r.dir, "list", "-f", "{{.ImportPath}} {{.Name}}", "./...")
	for line := range strings.Lines(listing) {
		fields := strings.Fields(line)
		pkg := strings.TrimPrefix(fields[0], replayModule+"/")
		if pkg == "internal/gen" {
			continue
		}
		write(
			pkg+"/race_test.go",
			fmt.Sprintf(
				"//go:build race\n\npackage %s\nimport \"testing\"\nfunc TestRaceBuild(t *testing.T){t.Log(\"race enabled\")}\n",
				fields[1],
			),
		)
	}
	stepReadoptGit(t, r.dir, "add", ".")
	stepReadoptGit(t, r.dir, "commit", "-m", "local readers")
	stepReadoptGit(t, r.dir, "tag", "v1.1.0")
	r.base = stepReadoptGit(t, r.dir, "rev-parse", "HEAD")
	if e.path == sharedCoverageInput {
		write(replayShared, "{\"changed\":true}\n")
		stepReadoptGit(t, r.dir, "commit", "-am", "fixture only")
	} else {
		r.edit(t, e)
	}
	return r
}

const replayBuf = `if [[ $1 != generate ]]; then exec "$REPLAY_BUF" "$@"; fi
cd "$(dirname "$0")/.."
grep -F 'message Input' proto/example.proto
hash=$(sed '/^$/d' proto/example.proto | sha256sum | cut -d' ' -f1)
case ${3:-go} in
go) mkdir -p internal/gen
printf '//go:build race\n\npackage gen\nimport "testing"\nfunc TestRaceBuild(t *testing.T){t.Log("race enabled")}\n' > internal/gen/race_test.go
for ext in pb connect; do printf 'package gen\n// %s\n' "$hash" > internal/gen/input.$ext.go; done;;
buf.gen.web.yaml) mkdir -p web/src/gen; echo "export const hash='$hash'" > web/src/gen/input.ts;;
buf.gen.android.yaml) d=android/app/src/main/java/io/github/joshsymonds/orrery/gen
mkdir -p "$d"; for ext in java kt; do echo "// $hash" > "$d/Input.$ext"; done;;
*) exit 2;;
esac`

const replayAndroid = `if [[ $1 == --version ]]; then echo reduced-local; exit; fi
test "$1 $2 $3 $4 $5 $6" = 'develop .#android -c gradle -p android'
d=android/app/build
shared=$(sed -n 's|.*file("../../\(.*\)").*|\1|p' android/app/build.gradle.kts)
grep -F 'inputs.file(shared)' android/app/build.gradle.kts
case $7 in
assembleDebug) mkdir -p "$d/outputs/apk/debug"; tar -cf "$d/outputs/apk/debug/app.apk" android/app/src "$shared";;
lintDebug) grep -Fx 'class Example' android/app/src/test/kotlin/Example.kt
mkdir -p "$d/reports"; echo '<issues/>' > "$d/reports/lint-results-debug.xml";;
test) jq -e 'type=="object"' "$shared"
grep -F 'message Input' proto/example.proto
jq -e '.nodes.nixpkgs.locked.rev' flake.lock
grep -Fx '{ }' flake.nix
sha256sum "$shared" proto/example.proto flake.nix flake.lock android/app/src/test/kotlin/Example.kt android/app/src/main/kotlin/io/github/joshsymonds/orrery/ui/A.kt
mkdir -p "$d/test-results"
echo '<testsuite><testcase name="SharedInputs"/></testsuite>' > "$d/test-results/local.xml";;
*) exit 2;;
esac`
