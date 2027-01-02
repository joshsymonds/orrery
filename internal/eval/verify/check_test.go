package verify

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

const hidden = `package fruit

import (
	"os"
	"testing"
)

func TestVadaCheck(t *testing.T) {
	if os.Getenv("GOPROXY") != "off" || os.Getenv("PRIVATE") != "" {
		t.Fatal("wrong environment")
	}
	if ns, err := os.Readlink("/proc/self/ns/net"); err != nil || ns == "host-network" {
		t.Fatal("expected a private network namespace")
	}
	if os.WriteFile("probe", nil, 0600) == nil { t.Fatal("writable sources") }
	if _, err := os.Stat("/src/.git"); !os.IsNotExist(err) { t.Fatal("exposed repository") }
	if Name != "pear" { t.Fatal("wrong fruit") }
}

func TestVadaPreserve(t *testing.T) {
	if Count != 1 { t.Fatal("wrong count") }
}
`

func addFile(path, body string) string {
	return fmt.Sprintf(
		"diff --git a/%[1]s b/%[1]s\nnew file mode 100644\n--- /dev/null\n+++ b/%[1]s\n@@ -0,0 +1,%d @@\n+%s\n",
		path,
		strings.Count(body, "\n"),
		strings.ReplaceAll(strings.TrimSuffix(body, "\n"), "\n", "\n+"),
	)
}

func change(name string, count int) string {
	return fmt.Sprintf(`diff --git a/fruit/value.go b/fruit/value.go
--- a/fruit/value.go
+++ b/fruit/value.go
@@ -1,3 +1,3 @@
 package fruit
-const Name = "apple"
-const Count = 1
+const Name = "%s"
+const Count = %d
`, name, count)
}

func example(rev string) bench.Case {
	gate := func(name string) []string {
		return strings.Fields(
			"go test -buildvcs=false -mod=readonly -count=1 -timeout=30s -v -run ^TestVada" + name + "$ ./fruit",
		)
	}
	return bench.Case{
		Input: bench.Input{Kind: "engineering", Revision: rev},
		Gold: bench.Gold{Oracle: &bench.Oracle{
			Patch: addFile("fruit/hidden_test.go", hidden), Failure: "wrong fruit",
			Check: gate("Check"), Preserve: gate("Preserve"),
		}},
	}
}

func repository(t *testing.T) (string, bench.Case) {
	t.Helper()
	return repositoryWith(t, nil)
}

func repositoryWith(t *testing.T, extra map[string]string) (string, bench.Case) {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "HOME=" + dir}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--quiet", "--template=")
	files := map[string]string{
		"go.mod":               "module example.test/demo\n\ngo 1.24\n",
		"fruit/value.go":       "package fruit\nconst Name = \"apple\"\nconst Count = 1\n",
		"fruit/helper_test.go": "package fruit\n",
		"fruit/testdata/input": "apple\n",
	}
	maps.Copy(files, extra)
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("-c", "user.name=example", "-c", "user.email=example@example.test", "commit", "-qm", "base")
	rev := git("rev-parse", "HEAD")
	if err := os.Remove(filepath.Join(dir, "fruit/value.go")); err != nil {
		t.Fatal(err)
	}
	return dir, example(rev)
}

func TestAllowlist(t *testing.T) {
	for name, edit := range map[string]func(*bench.Case){
		"missing":  func(c *bench.Case) { c.Gold.Oracle = nil },
		"kind":     func(c *bench.Case) { c.Input.Kind = "discovery" },
		"revision": func(c *bench.Case) { c.Input.Revision = "HEAD" },
		"empty":    func(c *bench.Case) { c.Gold.Oracle.Check = nil },
		"command":  func(c *bench.Case) { c.Gold.Oracle.Preserve[0] = "sh" },
		"flag":     func(c *bench.Case) { c.Gold.Oracle.Check[3] = "-mod=mod" },
		"experiment": func(c *bench.Case) {
			c.Gold.Oracle.Check = append([]string{"env", "GOEXPERIMENT=jsonv2"}, c.Gold.Oracle.Check...)
		},
		"other target": func(c *bench.Case) { c.Gold.Oracle.Preserve[9] = "./another" },
		"traversal":    func(c *bench.Case) { c.Gold.Oracle.Check[9], c.Gold.Oracle.Preserve[9] = "./../fruit", "./../fruit" },
		"failure":      func(c *bench.Case) { c.Gold.Oracle.Failure = " " },
		"patch":        func(c *bench.Case) { c.Gold.Oracle.Patch = "" },
	} {
		t.Run(name, func(t *testing.T) {
			c := example(strings.Repeat("a", 40))
			edit(&c)
			if _, err := validate(c); err == nil {
				t.Fatal("accepted invalid oracle")
			}
		})
	}
}

// This stand-in reads the staged files but never executes them.
func fakeSandbox(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bwrap"), []byte("#!/bin/sh\nset -eu\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

const simulate = `
for arg do
	if [ "$arg" = /src ] && [ -z "${tree:-}" ]; then tree=$prev; fi
	prev=$arg
done
[ -f "$tree/fruit/hidden_test.go" ] && [ ! -e "$tree/.git" ] || exit 2
case "$*" in
	*"--unshare-all"*"--clearenv"*"--ro-bind "*"--tmpfs /tmp"*"GOPROXY off"*"GOWORK off"*) ;;
	*) exit 2;;
esac
case "$*" in
	*' test -buildvcs=false -mod=readonly -count=1 -timeout=30s -json -run ^TestVadaCheck$ ./fruit')
		test=TestVadaCheck; expected='Name = "pear"';;
	*' test -buildvcs=false -mod=readonly -count=1 -timeout=30s -json -run ^TestVadaPreserve$ ./fruit')
		test=TestVadaPreserve; expected='Count = 1';;
	*) exit 2;;
esac
echo "{\"Action\":\"run\",\"Test\":\"$test\"}"
if grep -q "$expected" "$tree/fruit/value.go"; then
	action=pass; code=0
else
	echo "{\"Action\":\"output\",\"Test\":\"$test\",\"Output\":\"wrong fruit\"}"
	action=fail; code=1
fi
echo "{\"Action\":\"$action\",\"Test\":\"$test\"}"
echo "{\"Action\":\"$action\",\"Package\":\"fruit\"}"
exit "$code"
`

func TestCheck(t *testing.T) {
	repo, c := repository(t)
	fakeSandbox(t, simulate)
	for _, test := range []struct {
		patch string
		want  Result
	}{
		{"", Result{Preservation: true}},
		{change("pear", 1) + addFile("fruit/new_test.go", "package fruit\n"), Result{Behavior: true, Preservation: true}},
		{change("pear", 2), Result{Behavior: true}},
		{change("plum", 2), Result{}},
	} {
		got, err := Check(t.Context(), c, repo, test.patch)
		if err != nil || got != test.want {
			t.Errorf("Check = %+v, %v, want %+v", got, err, test.want)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, "fruit/value.go")); !os.IsNotExist(err) {
		t.Fatal("source checkout changed")
	}
}

func TestBaseline(t *testing.T) {
	repo, c := repository(t)
	for name, script := range map[string]string{
		"already green":      strings.ReplaceAll(simulate, "pear", "apple"),
		"broken control":     strings.ReplaceAll(simulate, "Count = 1", "Count = 0"),
		"unexpected failure": strings.ReplaceAll(simulate, "wrong fruit", "private assertion"),
		"broken sandbox":     "echo private >&2; exit 1",
		"candidate preservation unavailable": strings.Replace(simulate, "if grep", `case "$tree/$test" in
			*/candidate/TestVadaPreserve) echo private; exit 1;;
		esac
		if grep`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			fakeSandbox(t, script)
			got, err := Check(t.Context(), c, repo, change("pear", 1))
			if err == nil || got != (Result{}) || strings.Contains(err.Error(), "private") {
				t.Fatalf("expected safe error, got %+v, %v", got, err)
			}
		})
	}
}

func TestProtected(t *testing.T) {
	repo, c := repository(t)
	fakeSandbox(t, simulate)
	for name, patch := range map[string]string{
		"fixture":    "--- a/fruit/helper_test.go\n+++ b/fruit/helper_test.go\n@@ -1 +1 @@\n-package fruit\n+package other\n",
		"data":       "--- a/fruit/testdata/input\n+++ b/fruit/testdata/input\n@@ -1 +1 @@\n-apple\n+pear\n",
		"module":     "--- a/go.mod\n+++ b/go.mod\n@@ -1,2 +1,2 @@\n-module example.test/demo\n+module example.test/other\n \n",
		"nested":     addFile("fruit/go.mod", "module other\n"),
		"checksum":   addFile("go.sum", "private\n"),
		"work sum":   addFile("go.work.sum", "private\n"),
		"submodules": addFile(".gitmodules", "[submodule]\n"),
		"attributes": addFile("fruit/.gitattributes", "* -text\n"),
		"workspace":  addFile("go.work", "use ./fruit\n"),
		"vendor":     addFile("vendor/other/file.go", "package other\n"),
		"escape":     strings.Replace(addFile("fruit/link", "/outside\n"), "100644", "120000", 1),
		"hidden":     addFile("fruit/hidden_test.go", "package fruit\n"),
		"malformed":  "private patch",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Check(t.Context(), c, repo, patch)
			reason := "test fixture or dependency changed"
			switch name {
			case "hidden":
				reason = "cannot apply hidden verifier"
			case "malformed":
				reason = "cannot apply candidate patch"
			case "escape":
				reason = "unsafe source link"
			}
			if err == nil || got != (Result{}) || !strings.Contains(err.Error(), reason) ||
				strings.Contains(err.Error(), "private") {
				t.Fatalf("expected %q, got %+v, %v", reason, got, err)
			}
		})
	}
}

func TestUnavailable(t *testing.T) {
	repo, c := repository(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Check(ctx, c, repo, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation: %v", err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := Check(t.Context(), c, repo, ""); err == nil || !strings.Contains(err.Error(), "bwrap") {
		t.Fatalf("expected missing bwrap, got %v", err)
	}
}

func TestRealSandbox(t *testing.T) {
	if os.Getenv("VADA_TEST_BWRAP") != "1" {
		t.Skip("set VADA_TEST_BWRAP=1 for four cold Go builds in Linux namespaces")
	}
	repo, c := repository(t)
	ns, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	c.Gold.Oracle.Patch = strings.Replace(c.Gold.Oracle.Patch, "host-network", ns, 1)
	t.Setenv("PRIVATE", "example")
	got, err := Check(t.Context(), c, repo, change("pear", 2))
	if err != nil || got != (Result{Behavior: true}) {
		t.Fatalf("Check = %+v, %v", got, err)
	}
}

func TestVerdict(t *testing.T) {
	const start = `{"Action":"run","Test":"TestVadaCheck"}` + "\n"
	const pass = `{"Action":"pass","Test":"TestVadaCheck"}` + "\n"
	const success = pass + `{"Action":"pass","Package":"fruit"}` + "\n"
	const failure = `{"Action":"fail","Test":"TestVadaCheck"}
{"Action":"fail","Package":"fruit"}
`
	const message = `{"Action":"output","Test":"TestVadaCheck","Output":"wrong fruit"}` + "\n"
	for name, events := range map[string]string{
		"absent":               "",
		"malformed":            start + "bad\n" + success,
		"missing":              start,
		"failed subtest":       start + `{"Action":"fail","Test":"TestVadaCheck/sub"}` + "\n" + success,
		"other test":           start + `{"Action":"pass","Test":"TestOther"}` + "\n" + success,
		"wrong package result": start + pass + `{"Action":"fail","Package":"fruit"}`,
		"exit status":          start + failure,
		"duplicate":            start + pass + success,
		"skip":                 start + `{"Action":"skip","Test":"TestVadaCheck/sub"}` + "\n" + success,
		"panic":                start + strings.Replace(message, "wrong fruit", "panic: private", 1) + success,
		"build":                `{"Action":"build-fail"}` + "\n" + start + success,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := verdict([]byte(events), 0, "TestVadaCheck", ""); err == nil {
				t.Fatal("accepted incomplete run")
			}
		})
	}
	if _, err := verdict([]byte(message+start+failure), 1, "TestVadaCheck", "wrong fruit"); err == nil {
		t.Fatal("accepted diagnostic from outside the running test")
	}
	if _, err := verdict([]byte(start+message+failure), 1, "TestVadaCheck", "wrong .*"); err == nil {
		t.Fatal("treated literal as a pattern")
	}
}

func TestExperiment(t *testing.T) {
	repo, c := repository(t)
	spec := c.Gold.Oracle
	spec.Check = append([]string{"env", "GOEXPERIMENT=jsonv2"}, spec.Check...)
	spec.Preserve = append([]string{"env", "GOEXPERIMENT=jsonv2"}, spec.Preserve...)
	fakeSandbox(t, `case "$*" in *"--setenv GOEXPERIMENT jsonv2"*) ;; *) exit 2;; esac
`+simulate)
	if _, err := Check(t.Context(), c, repo, ""); err != nil {
		t.Fatal(err)
	}
}

func TestHiddenPatchScope(t *testing.T) {
	repo, c := repository(t)
	fakeSandbox(t, simulate)
	for _, extra := range []string{addFile("fruit/source.go", "package fruit\n"), addFile("other/file_test.go", "package other\n")} {
		item := example(c.Input.Revision)
		item.Gold.Oracle.Patch += extra
		if _, err := Check(t.Context(), item, repo, ""); err == nil {
			t.Fatal("accepted oracle change outside the target tests")
		}
	}
}

func TestOutputLimit(t *testing.T) {
	var out output
	if _, err := out.Write(make([]byte, (8<<20)+1)); err == nil || !out.exceeded {
		t.Fatal("accepted excessive test output")
	}
}
