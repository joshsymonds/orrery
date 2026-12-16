//go:build proofreplay

package integration_test

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

const (
	releasedWitness = "f1bd88f48863218543bf0b92bc3880edb88207ef"
	witnessHost     = "./internal/hostexec"
	witnessScan     = "scan-TestHostSeam"
	witnessPattern  = "^TestHostSeam$"
	witnessOK       = v1.ProofRecord_OUTCOME_SUCCEEDED
	witnessMissing  = v1.ProofRecord_OUTCOME_MISSING
	witnessMixed    = v1.ProofRecord_OUTCOME_MIXED
)

type witnessCase struct {
	name, body, action string
	names              []string
	state              v1.ProofRecord_Outcome
}

func TestProofRequiredGoWitness(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "released.tar")
	stepReadoptGit(
		t,
		"../..",
		"archive",
		"-o",
		archive,
		releasedWitness,
		"go.mod",
		"go.sum",
		"internal",
		"scripts/proofproject",
	)
	released := t.TempDir()
	if out, err := exec.CommandContext(t.Context(), "tar", "-xf", archive, "-C", released).
		CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	buf, err := exec.LookPath("buf")
	if err != nil {
		t.Fatal(err)
	}
	required := []string{"TestRequired"}
	cases := []witnessCase{
		{"missing", "", "", required, witnessMissing},
		{"mixed", "", "", []string{"TestHostSeam", "TestRequired"}, witnessMissing},
		{"passing", "t.Log(\"required\")", "pass", required, witnessOK},
		{"skipped", "t.Skip(\"negative control\")", "skip", required, v1.ProofRecord_OUTCOME_SKIPPED},
		{"zero-test", "", "", required, witnessMissing},
		{"failing", "t.Fatal(\"negative control\")", "fail", required, v1.ProofRecord_OUTCOME_FAILED},
	}
	for _, src := range []struct{ revision, dir string }{{releasedWitness, released}, {"HEAD", "../.."}} {
		pin, _ := reviewedReplayPin(t, src.revision)
		for _, target := range []struct{ recipe, member string }{
			{"go-selected", "selected-race"}, {"go-whole", "whole-race"}, {"go-scans", witnessScan},
		} {
			recipeID, member := target.recipe, target.member
			index := slices.IndexFunc(pin.Effective.Recipes, func(r proof.Recipe) bool { return r.ID == recipeID })
			if index < 0 {
				t.Fatal(recipeID)
			}
			recipe := pin.Effective.Recipes[index]
			runs := cases

			if recipeID == "go-scans" {
				runs = []witnessCase{
					{"missing", "", "", []string{witnessPattern, "TestRequired"}, witnessMissing},
					{"passing", "", "", []string{"TestHostSeam"}, witnessOK},
				}
			}
			for _, tc := range runs {
				if src.revision == releasedWitness && tc.name != "missing" && tc.name != "mixed" {
					continue
				}
				attempt := src.revision + "/" + recipeID + "/" + tc.name
				t.Run(attempt, func(t *testing.T) {
					replayWitness(t, src.dir, buf, pin, recipe, member, attempt, tc)
				})
			}
		}
	}
}

func replayWitness(
	t *testing.T,
	source, buf string,
	pin *proof.Pin,
	recipe proof.Recipe,
	member, attempt string,
	tc witnessCase,
) {
	t.Helper()
	r := replayCheckoutWithDeclaration(t, coverageEdit{
		name: "host", path: "internal/hostexec/TestHostSeam_test.go",
	}, "", string(pin.Original))
	pkg := witnessHost
	if tc.name == "zero-test" {
		r.base = stepReadoptGit(t, r.dir, "rev-parse", "HEAD")
		pkg = "./internal/empty"
		stepReadoptWrite(t, r.dir+"/internal/empty/empty_test.go", "package empty\n")
	} else if tc.body != "" {
		stepReadoptWrite(
			t,
			r.dir+"/internal/hostexec/required_test.go",
			"package hostexec\nimport \"testing\"\nfunc TestRequired(t *testing.T){"+tc.body+"}\n",
		)
	}
	if tc.name == "zero-test" || tc.body != "" {
		stepReadoptGit(t, r.dir, "add", "internal")
		stepReadoptGit(t, r.dir, "commit", "-m", tc.name)
	}
	phase := "check-changed"
	operand := pkg
	if recipe.ID == "go-whole" {
		phase = "check"
		operand = "./..."
	}
	dir := t.TempDir()
	req := map[string]any{
		"version": 1, "pin": pin, "declarationSha256": pin.SHA256, "root": r.dir, "artifacts": dir,
		"base": r.base, "candidate": stepReadoptGit(t, r.dir, "rev-parse", "HEAD"), "phase": phase,
		"expected": []replayItem{{Obligation: member, Member: member, Witness: member, Tests: tc.names}},
	}
	d := replayExchange(t, source, r.dir, buf, recipe.Discovery[0].Argv, req)
	if len(d.Expected) != 1 || d.Expected[0].Member != member ||
		!slices.Equal(d.Expected[0].Packages, []string{operand}) ||
		d.Manifest.GetDigest() == "" ||
		!slices.Equal(d.Manifest.Coverage.Members, []string{member}) ||
		len(d.Manifest.Coverage.Gaps) != 0 {
		t.Fatal(d)
	}
	names := tc.names
	released := strings.HasPrefix(attempt, releasedWitness)
	if released {
		names = nil
		tc.state = witnessOK
	}
	if member == witnessScan && !slices.Contains(names, witnessPattern) {
		names = append([]string{witnessPattern}, names...)
	}
	if !slices.Equal(d.Expected[0].Tests, names) {
		t.Fatal(d.Expected, names)
	}
	req["expected"], req["manifest"], req["attemptId"] = d.Expected, d.Manifest, attempt
	o := replayExchange(t, source, r.dir, buf, recipe.Argv, req).Observation
	if o.GetAttemptId() != attempt || o.ManifestId != d.Manifest.Digest || o.Truncated || o.ExitCode == nil {
		t.Fatal(o)
	}
	t.Logf(
		"reviewed_revision=%s attempt=%s manifest=%s requested=%v resolved=%v packages=%v integrity=%s exit=%d gaps=%v",
		pin.Base,
		attempt,
		o.ManifestId,
		tc.names,
		d.Expected[0].Tests,
		d.Expected[0].Packages,
		o.Integrity,
		*o.ExitCode,
		o.Coverage.Gaps,
	)
	inspectWitness(t, o, dir, member, pkg, tc, !released)
	if released {
		t.Log("released f1bd88f48 false success: TestRequired lost, successful Go command and batch")
	}
}

// reviewed is false for the historic released reporter, whose coverage
// expectations are kept as they were. The reviewed reporter covers only the
// requested member, and only that member carries its authorized witness.
func inspectWitness(
	t *testing.T,
	o *v1.ProofRecord_Observation,
	dir, member, pkg string,
	tc witnessCase,
	reviewed bool,
) {
	t.Helper()
	members := map[string]*v1.ProofRecord_Member{}
	for _, m := range o.Members {
		if members[m.Name] != nil {
			t.Fatal("duplicate", m.Name)
		}
		members[m.Name] = m
	}
	checkWitnessEvents(t, o, dir, member, pkg, tc, members)
	var covered, gaps []string
	for _, m := range o.Members {
		if strings.HasPrefix(m.Name, "test:") || strings.HasPrefix(m.Name, "package:") {
			continue
		}
		want := witnessOK
		switch m.Name {
		case member:
			want = tc.state
		case witnessScan:
			if tc.action == "fail" {
				want = witnessMixed
			}
		case "coverage-profile":
			if tc.state != witnessOK {
				want = witnessMixed
			}
		case "coverage-floor":
			if tc.state != witnessOK {
				want = witnessMissing
			}
		}
		if m.Name == member || m.Name == witnessScan || m.Name == "reap-test-tmux" {
			t.Logf("%s %s reason=%q", m.Name, m.State, m.Reason)
		}
		if want != witnessOK {
			gaps = append(gaps, m.Name+": "+m.Reason)
		} else if !reviewed || m.Name == member {
			covered = append(covered, m.Name)
		}
		if m.State != want || (want != witnessOK && m.Reason == "") {
			t.Fatal(m, o.Coverage)
		}
		if reviewed {
			if m.Name != member && m.Witness != "" {
				t.Fatal("unauthorized diagnostic witness", m)
			}
			if m.Name == member && m.State == witnessOK && m.Witness != member {
				t.Fatal("missing requested witness", m)
			}
		}
	}
	m := members[member]
	if members["reap-test-tmux"] == nil || !slices.Equal(o.Coverage.Members, covered) ||
		!slices.Equal(o.Coverage.Gaps, gaps) {
		t.Fatal(o.Coverage)
	}
	if member == "whole-race" && (members["coverage-profile"] == nil || members["coverage-floor"] == nil) {
		t.Fatal("missing whole coverage")
	}
	if tc.state == witnessOK {
		if *o.ExitCode != 0 || o.Integrity != witnessOK || len(o.Coverage.Gaps) != 0 || m.Reason != "" {
			t.Fatal(o.Coverage)
		}
	} else if *o.ExitCode != 1 || o.Integrity != witnessMixed || !strings.Contains(m.Reason, "TestRequired") ||
		(tc.state == witnessMissing && m.Reason != "missing test ^TestRequired$") {
		t.Fatal(m, o.Coverage)
	}
}

func checkWitnessEvents(
	t *testing.T,
	o *v1.ProofRecord_Observation,
	dir, member, pkg string,
	tc witnessCase,
	members map[string]*v1.ProofRecord_Member,
) {
	t.Helper()
	var raw string
	var report *v1.ProofRecord_Output
	for _, out := range o.Outputs {
		data := replayOutput(t, out, o.AttemptId, dir)
		if filepath.Base(out.Name) == member+".jsonl" {
			if report != nil || out.Kind != "stdout" || out.MediaType != "application/x-ndjson" {
				t.Fatal(out)
			}
			raw = data
			report = out
		}
	}
	if raw == "" {
		t.Fatal("missing raw events")
	}
	linked := func(m *v1.ProofRecord_Member) bool {
		return slices.ContainsFunc(
			m.GetOutputs(),
			func(out *v1.ProofRecord_Output) bool { return proto.Equal(out, report) },
		)
	}
	states := map[string]v1.ProofRecord_Outcome{
		"pass": witnessOK,
		"skip": v1.ProofRecord_OUTCOME_SKIPPED,
		"fail": v1.ProofRecord_OUTCOME_FAILED,
	}
	path := replayModule + strings.TrimPrefix(pkg, ".")
	events := map[string]string{}
	for line := range strings.Lines(raw) {
		var e struct{ Action, Test, Package string }
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		if e.Action != "pass" && e.Action != "fail" && e.Action != "skip" {
			continue
		}
		id := "package:" + e.Package
		if e.Test != "" {
			id = "test:" + e.Package + "/" + e.Test
		}
		m := members[id]
		if e.Action != "pass" &&
			(e.Package != path || (e.Test != "TestRequired" && e.Test != "") || e.Action != tc.action) {
			t.Fatal("unrelated event", line)
		}
		if !linked(m) || m.State != states[e.Action] || m.Reason != e.Action || events[id] != "" {
			t.Fatal(line, m)
		}
		events[id] = e.Action
	}
	t.Logf(
		"raw=%s sha256=%s Go events %s package=%s TestHostSeam=%q TestRequired=%q",
		report.Name,
		report.Sha256,
		pkg,
		events["package:"+path],
		events["test:"+path+"/TestHostSeam"],
		events["test:"+path+"/TestRequired"],
	)
	action := "pass"
	if tc.action == "fail" {
		action = "fail"
	}
	if events["package:"+path] != action || events["test:"+path+"/TestRequired"] != tc.action {
		t.Fatal(events)
	}
	if tc.name == "zero-test" {
		for id := range events {
			if strings.HasPrefix(id, "test:"+path+"/") {
				t.Fatal(id)
			}
		}
	} else if events["test:"+path+"/TestHostSeam"] != "pass" {
		t.Fatal(events)
	}

	if !linked(members[member]) || (tc.name != "zero-test" && !linked(members[witnessScan])) {
		t.Fatal("missing raw report link")
	}
}
