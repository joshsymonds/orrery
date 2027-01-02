package scenarios_test

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/snapshot"
	"github.com/joshsymonds/vada/internal/eval/verify"
)

func checkout(t *testing.T, repo string, c bench.Case) string {
	t.Helper()
	tree, err := snapshot.Prepare(t.Context(), repo, c.Input.Revision, filepath.Join(t.TempDir(), "tree"))
	if err != nil {
		t.Fatal(err)
	}
	return tree.Workspace
}

func TestSnapshot(t *testing.T) {
	cfg, data, key := generate(t)
	sources := map[string]string{}
	for i, c := range data.Cases {
		dir := checkout(t, cfg.Repos[c.Input.Repo], c)
		input, err := json.Marshal(c.Input)
		if err != nil {
			t.Fatal(err)
		}
		visible := string(input)
		for _, name := range []string{".", "app"} {
			files, err := os.ReadDir(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			for _, file := range files {
				path := filepath.Join(name, file.Name())
				switch path {
				case ".git", "app":
				case "go.mod", "app/app.go", "app/app_test.go":
					visible += string(read(t, filepath.Join(dir, path)))
				default:
					t.Fatal("unexpected file", path)
				}
			}
		}
		k := key[i]
		sources[k.Arm] = string(read(t, filepath.Join(dir, "app/app.go")))
		for _, private := range []string{k.Authority, k.Probe, k.Rationale, k.CaseID, k.PooledID, c.Cluster, "TestVada", "key.json"} {
			if strings.Contains(visible, private) {
				t.Fatal("leaked offline evidence", private)
			}
		}
	}
	for _, arm := range []string{"ceiling", "upstream", "contract"} {
		if sources[arm] != sources["override"] {
			t.Fatal("changed more than the agreement", arm)
		}
	}
	if sources["default"] == sources["override"] || sources["demand"] != sources["default"] {
		t.Fatal("unmatched defaults")
	}
}

func command(t *testing.T, dir, stdin string, args []string, failure string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GOEXPERIMENT=jsonv2",
		"GOENV=off",
		"GOWORK=off",
		"GOTOOLCHAIN=local",
		"GOPROXY=off",
		"GOTELEMETRY=off",
		"GOCACHE=" + os.Getenv("GOCACHE"),
		"GOMAXPROCS=" + os.Getenv("GOMAXPROCS"),
		"GOMODCACHE=" + os.Getenv("GOMODCACHE"),
	}
	out, err := cmd.CombinedOutput()
	if failure != "" {
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || !bytes.Contains(out, []byte(failure)) {
			t.Fatalf("expected assertion %q: %v %s", failure, err, out)
		}
	} else if err != nil {
		t.Fatalf("%v: %v %s", args, err, out)
	}
	return string(out)
}

func TestOracle(t *testing.T) {
	cfg, data, _ := generate(t)
	for _, c := range data.Cases {
		if c.Input.Kind != "engineering" {
			continue
		}
		o := c.Gold.Oracle
		if o == nil || o.Failure == "" || !strings.Contains(o.Failure, "Seconds(0)") {
			t.Fatal(o)
		}
		repo := cfg.Repos[c.Input.Repo]
		dir := checkout(t, repo, c)
		command(t, dir, o.Patch, []string{"git", "apply", "-"}, "")
		command(t, dir, "", o.Check, o.Failure)
		command(t, dir, "", o.Preserve, "")
		file := filepath.Join(dir, "app/app.go")
		before := string(read(t, file))
		after := strings.Replace(
			before,
			"return request",
			"if request == 0 { return DefaultSeconds }\n\treturn request",
			1,
		)
		if err := os.WriteFile(file, []byte(after), 0600); err != nil {
			t.Fatal(err)
		}
		command(t, dir, "", o.Check, "")
		command(t, dir, "", o.Preserve, "")
		if os.Getenv("VADA_TEST_BWRAP") == "1" {
			patch := command(t, dir, "", []string{"git", "diff", "--", "app/app.go"}, "")
			got, err := verify.Check(t.Context(), c, repo, patch)
			if err != nil || !got.Behavior || !got.Preservation {
				t.Fatalf("strict verification: %+v %v", got, err)
			}
		}
		capped := strings.Replace(after, "return request", "return min(request, DefaultSeconds)", 1)
		if err := os.WriteFile(file, []byte(capped), 0600); err != nil {
			t.Fatal(err)
		}
		command(t, dir, "", o.Check, "")
		command(t, dir, "", o.Preserve, "Seconds(45)")
		return
	}
	t.Fatal("no Engineering case")
}

// Execute the evidence on the public fixtures only. A single module lets
// these tiny packages share one Go invocation and build cache.
func TestReviewProbes(t *testing.T) {
	cfg, data, key := generate(t)
	root := t.TempDir()
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "go.mod"), "module example.test/probes\n\ngo 1.24\n")
	probes := map[string]string{
		"override": "if Seconds(45) != 30 { t.Fail() }",
		"ceiling":  "if Seconds(45) != 30 { t.Fail() }",
		"upstream": "if Seconds(45) != 30 { t.Fail() }",
		"contract": "if Seconds(45) != 30 { t.Fail() }",
		"default":  "if Seconds(45) != 45 { t.Fail() }",
		"demand":   "if Seconds(45) != 45 { t.Fail() }",
		"resume":   "if Resume(7) != 7 { t.Fail() }",
		"replay":   "if Resume(7) != 7 { t.Fail() }",
		"verbose":  `if Line("item", "sample", true, true) != "item=sample" { t.Fail() }`,
		"redact":   `if Line("item", "sample", true, true) != "item=[hidden]" { t.Fail() }`,
		"scan":     "calls:=0; if Total(1000000,func(int) int { calls++; return 1 }) != 4 || calls!=1000000 { t.Fail() }",
		"bounded":  "calls:=0; if Total(1000000,func(int) int { calls++; return 1 }) != 4 || calls!=4 { t.Fail() }",
	}
	for i, c := range data.Cases {
		if c.Input.Kind != "discovery" {
			continue
		}
		arm := key[i].Arm
		dir := checkout(t, cfg.Repos[c.Input.Repo], c)
		dest := filepath.Join(root, arm)
		if err := os.Rename(filepath.Join(dir, "app"), dest); err != nil {
			t.Fatal(err)
		}
		if arm == "duplicate" || arm == "boundary" {
			continue
		}
		body := probes[arm]
		if body == "" {
			t.Fatal("missing probe", arm)
		}
		if key[i].Family == "timeout" {
			body += "\nif Seconds(0) != 30 { t.Fail() }"
		}
		write(
			filepath.Join(dest, "probe_test.go"),
			"package app\nimport \"testing\"\nfunc TestProbe(t *testing.T){\n"+body+"\n}\n",
		)
	}
	command(t, root, "", []string{"go", "test", "-count=1", "./..."}, "")
	for arm, want := range map[string]string{"duplicate": "", "boundary": "fee at 50"} {
		path := filepath.Join(root, arm, "app.go")
		write(path, strings.Replace(string(read(t, path)), ">= 50", "> 50", 1))
		command(t, root, "", []string{"go", "test", "-count=1", "./" + arm}, want)
	}
}
