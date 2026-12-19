package project

import (
	_ "embed"
	"fmt"
	"strings"
)

//go:embed testdata/commission/deploy
var deploy string

// CommissionFiles exercises the native main and signed tag steps. Only
// project-specific commands know about the private installations.
func CommissionFiles(stages string) map[string]string {
	f := ParsimonyFiles()
	delete(f, "scripts/publish")
	f["scripts/deploy"] = deploy
	f["cmd/proofreport/main.go"] = proofReport
	delete(f, "scripts/proofreport/main.go")
	f["scripts/proof"] = strings.ReplaceAll(proofScript, "scripts/proofreport", "cmd/proofreport")
	// Keep the whole gate's report and CPU accounting. Measure the same
	// atomic profile and 80% floor as the parent project's coverage policy.
	f["scripts/check"] = strings.Replace(
		f["scripts/check"],
		`go test -count=1 -json -exec ./scripts/time-test "$scope" | tee "$report" || status=$?`,
		`if [[ $scope == ./... ]]; then
    go test -count=1 -json -covermode=atomic -coverpkg=./... -coverprofile=test-artifacts/coverage -exec ./scripts/time-test "$scope" | tee "$report" || status=$?
    if ((status == 0)); then
        awk '
            NR == 1 { atomic = ($0 == "mode: atomic"); next }
            /\/cmd\/|\/internal\/gen\// { next }
            { total += $2; if ($3 > 0) hit += $2 }
            END {
                if (!atomic || !total) { print "missing atomic coverage"; exit 1 }
                if (100*hit < 80*total) {
                    printf "coverage %d/%d statements below 80%%\n", hit, total
                    exit 1
                }
            }
        ' test-artifacts/coverage || status=$?
    fi
else
    go test -count=1 -json -exec ./scripts/time-test "$scope" | tee "$report" || status=$?
fi`,
		1,
	)
	f["main.go"] = cliMain
	f["greeting.go"] = cliBroken
	f["greeting_test.go"] = cliTest
	// take_main binds the exact project command and deadline. Point that
	// binding at this module's whole check, keeping every required phase.
	f[".orrery/proof-stages.toml"] = strings.Replace(
		stages,
		`argv=["scripts/in-devenv", "-c", "just check"], limit=1800`,
		`argv=["scripts/check"], limit=437`,
		1,
	)
	const proof = ".orrery/proofs.toml"
	f[proof] = strings.NewReplacer(`phases=["claim"]`, `phases=["claim","red","green"]`, `phases=["check"]`, `phases=["check","coverage","check-changed","shared-input"]`, "TestGreeting passes: greeting() returns hello", "TestGreeting passes: JSON preserves the supplied name").
		Replace(f[proof])
	const config = ".orrery/project.toml"
	_, gates, _ := strings.Cut(f[config], "[gates.check]")
	f[config] = `[release]
then = "The signed release on main is pinned and running on the controller and both workers."
[release.commands]
env = ["scripts/command-env"]

[[release.steps]]
step = "Fast-forward main"
target = "private origin main"
undo = "Push a revert"
kind = "push-main"
branch = "main"

[[release.steps]]
step = "Sign and publish the next patch"
target = "private origin version tag"
undo = "Publish a correcting version"
kind = "tag"
prefix = "v"
`
	for _, name := range []string{"pin", "controller", "workers"} {
		f[config] += fmt.Sprintf(`
[[release.steps]]
step = "Update %[1]s"
target = "private %[1]s"
undo = "Restore the previous %[1]s revision"
kind = "command"
on = "controller"
run = ["scripts/command-env","scripts/deploy","%[1]s","run","{candidate}"]
check = ["scripts/command-env","scripts/deploy","%[1]s","check","{candidate}"]
limit = 120
`, name)
	}
	// Like Orrery, the gate implementing a bound composition check uses
	// default placement. The changed-package gate retains its declared floors.
	whole, changed, _ := strings.Cut(gates, "[gates.check_changed]")
	f[config] += "\n[gates.check]" + strings.Replace(whole, "cores = 3\nmemory = \"768M\"\n", "", 1) +
		"[gates.check_changed]" + changed
	return f
}

const cliMain = `package main

import (
 "flag"
 "fmt"
 "io"
 "os"
)

var version string

func main() {
 if err := run(os.Args[1:], os.Stdout); err != nil {
  fmt.Fprintln(os.Stderr, err)
  os.Exit(2)
 }
}

func run(args []string, out io.Writer) error {
 flags := flag.NewFlagSet("greet", flag.ContinueOnError)
 machine := flags.Bool("json", false, "emit a JSON record")
 build := flags.Bool("version", false, "show source revision")
 if err := flags.Parse(args); err != nil { return err }
 if *build { _, err := fmt.Fprintln(out, version); return err }
 if flags.NArg() != 1 { return fmt.Errorf("expected one name") }
 return greeting(out, flags.Arg(0), *machine)
}
`

const cliBroken = `package main

import (
 "fmt"
 "io"
)

func greeting(w io.Writer, name string, machine bool) error {
 if machine {
  _, err := fmt.Fprintf(w, "{\"greeting\":\"hello\",\"name\":\"%s\"}\n", name)
  return err
 }
 _, err := fmt.Fprintln(w, "hello", name)
 return err
}
`

// CLIFixed uses the JSON encoder instead of interpolating unescaped input.
const CLIFixed = `package main

import (
 "encoding/json"
 "fmt"
 "io"
)

func greeting(w io.Writer, name string, machine bool) error {
 if machine {
  return json.NewEncoder(w).Encode(struct {
   Greeting string ` + "`json:\"greeting\"`" + `
   Name string ` + "`json:\"name\"`" + `
  }{"hello", name})
 }
 _, err := fmt.Fprintln(w, "hello", name)
 return err
}
`

const cliTest = `package main

import (
 "bytes"
 "encoding/json"
 "fmt"
 "testing"
)

func TestGreeting(t *testing.T) {
 name := "Ada \"A\"\nB"
 var buf bytes.Buffer
 if err := run([]string{"--json", name}, &buf); err != nil { t.Fatal(err) }
 var record map[string]string
 if json.Unmarshal(buf.Bytes(), &record) != nil || record["name"] != name || record["greeting"] != "hello" {
  t.Fatalf("invalid greeting record %q for %q", buf.String(), name)
 }
 for _,args:=range [][]string{nil,{"Ada","Bob"},{"--unknown"}} {
  if err := run(args, &buf); err == nil { t.Errorf("accepted %q",args) }
 }
 buf.Reset()
 if err:=run([]string{"--version"},&buf); err!=nil || buf.String()!=fmt.Sprintln(version) { t.Error("wrong version") }
}
`

// CLIExample is the extra regression for the original human-readable mode.
const CLIExample = `
func Example() {
 var buf bytes.Buffer
 run([]string{"Ada"}, &buf)
 fmt.Print(buf.String())
 // Output: hello Ada
}
`
