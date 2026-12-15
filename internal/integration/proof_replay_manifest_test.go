//go:build proofreplay

package integration_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
)

const replayData = "testdata/proof-cutover/"

func replayManifest(t *testing.T) []CutoverCase {
	var inputs []ReplayInput
	var expected map[string][]string
	traceCheck(t, json.Unmarshal(traceFile(t, replayData+"manifest.json"), &inputs))
	traceCheck(t, json.Unmarshal(traceFile(t, replayData+"oracle.json"), &expected))
	var cases []CutoverCase
	for _, in := range inputs {
		c := CutoverCase{ID: in.ID, Input: in, ExpectedWitnesses: expected[in.ID]}
		if len(c.ExpectedWitnesses) == 0 || in.Source == "" {
			t.Fatalf("unknown or repeated case %s", in.ID)
		}
		delete(expected, in.ID)
		for _, want := range c.ExpectedWitnesses {
			c.Obligations = append(c.Obligations, strings.TrimLeft(want, "!?"))
		}
		cases = append(cases, c)
	}
	if len(expected) != 0 {
		t.Fatalf("missing cases %v", expected)
	}
	return cases
}

func replayWrite(t *testing.T, root, path, data string) {
	name := filepath.Join(root, path)
	traceCheck(t, os.MkdirAll(filepath.Dir(name), 0700))
	traceCheck(t, os.WriteFile(name, []byte(data), 0600))
}

func replayGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Replay",
		"GIT_AUTHOR_EMAIL=replay@example.invalid",
		"GIT_COMMITTER_NAME=Replay",
		"GIT_COMMITTER_EMAIL=replay@example.invalid",
		"GIT_AUTHOR_DATE=2000-01-01T00:00:00Z",
		"GIT_COMMITTER_DATE=2000-01-01T00:00:00Z",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func prepareReplay(t *testing.T, c CutoverCase) CutoverCase {
	root := t.TempDir()
	dir := filepath.Join(root, "repo")
	replayGit(t, root, "init", "-q", "--bare", "origin.git")
	replayGit(t, root, "init", "-q", "-b", "main", "repo")
	replayGit(t, dir, "remote", "add", "origin", filepath.Join(root, "origin.git"))
	replayWrite(t, dir, "go.mod", "module example.invalid/replay\n\ngo 1.23\n")
	replayWrite(
		t,
		dir,
		".golangci.yml",
		"version: \"2\"\nlinters:\n  default: none\n  enable: [gocyclo]\n  settings:\n    gocyclo:\n      min-complexity: 15\n",
	)
	replayWrite(t, dir, "internal/hostexec/seam_test.go", `package hostexec
import ("os";"bytes";"testing")
func TestHostSeam(t *testing.T) {
 b,err:=os.ReadFile("../../core/value.go")
 if err!=nil {t.Fatal(err)}
 if bytes.Contains(b,[]byte("direct-host")) {t.Fatal("host seam bypassed")}
}
`)
	replayWrite(t, dir, "core/value.go", "package core\nconst Value = 0\n")
	replayGit(t, dir, "add", ".")
	replayGit(t, dir, "commit", "-qm", "base")
	replayGit(t, dir, "push", "-q", "origin", "main")
	c.Repository = dir
	c.Base = replayGit(t, dir, "rev-parse", "HEAD")
	mutateReplay(t, dir, c.Input)
	replayGit(t, dir, "add", ".")
	replayGit(t, dir, "commit", "-qm", "candidate "+c.ID)
	c.Candidate = replayGit(t, dir, "rev-parse", "HEAD")
	changes := c.Input.Changes
	if len(changes) == 0 {
		changes = []string{c.ID}
	}
	for _, change := range changes {
		c.Delivery = append(
			c.Delivery,
			proof.DeliveryMember{
				Change:     change,
				Repository: "example.invalid/replay",
				TargetRef:  "refs/heads/main",
				Base:       c.Base,
				Candidate:  c.Candidate,
			},
		)
	}
	return c
}

func mutateReplay(t *testing.T, dir string, in ReplayInput) {
	for _, pkg := range in.Scope {
		value := "1"
		if in.Variant == "broken-"+pkg {
			value = "0"
		}
		src := "package " + pkg + "\nconst Value = " + value + "\n"
		if in.Variant == "seam" {
			src += "// direct-host\n"
		}
		replayWrite(t, dir, pkg+"/value.go", src)
		replayWrite(t, dir, pkg+"/value_test.go", fmt.Sprintf(`package %s
import "testing"
func Test%s(t *testing.T) { if Value != 1 {t.Fatal("wrong value")} }
`, pkg, strings.ToUpper(pkg[:1])+pkg[1:]))
	}
	switch in.Variant {
	case "merge-compile", "merge-lint":
		src := string(traceFile(t, replayData+in.Variant+".go.txt"))
		if in.Repair {
			src = strings.Replace(src, "place.host, ado.id)", "place.host, ado.id, clearTimeout)", 1)
			src = strings.Replace(
				src,
				"in, err := fleetInspection(args[1:])",
				"return validateFleet(args[1:])\n}\n\nfunc validateFleet(args []string) error {\n\tin, err := fleetInspection(args)",
				1,
			)
		}
		replayWrite(t, dir, "subject/merge.go", src)
	case "fleet":
		replayWrite(t, dir, "cmd/orreryd/main.go", "package main\nfunc main() {}\n")
		if in.Repair {
			replayWrite(t, dir, "internal/enginehost/fleet_combination_test.go", `package enginehost
import "testing"
func TestFleetR6_ControllerRecovery(t *testing.T) { t.Log("synthetic recovery witness") }
`)
		}
	case "android":
		var h androidHistory
		traceCheck(t, json.Unmarshal(traceFile(t, "testdata/proof-reuse/android.json"), &h))
		if in.Repair {
			if !strings.HasPrefix(h.Later, in.Source) || len(h.Tests) != 6 {
				t.Fatal("wrong later provenance")
			}
			replayWrite(
				t,
				dir,
				h.Path,
				"class UsageAccountsTest {\n fun "+strings.Join(h.Tests, "() {}\n fun ")+"() {}\n}\n",
			)
		} else {
			absent := false
			for _, s := range h.Snapshots {
				if strings.HasPrefix(s.Commit, in.Source) && s.Present != nil && !*s.Present {
					absent = true
				}
			}
			if !absent {
				t.Fatal("missing absent snapshot")
			}
		}
		replayWrite(t, dir, "quota/source_test.go", fmt.Sprintf(`package quota
import ("os";"strings";"testing")
func TestQuotaSource(t *testing.T) {
 b,err:=os.ReadFile(%q)
 if err!=nil {t.Fatal(err)}
 for _,name:=range %#v {if !strings.Contains(string(b),"fun "+name+"()") {t.Fatal(name)}}
}
`, "../"+h.Path, h.Tests))
	}
}
