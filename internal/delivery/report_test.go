package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/proof"
)

const (
	reportDelivery = "delivery"
	reportProducer = "integration-runner"
	reportAttempt  = "attempt-1"
	greetingMember = "greeting-test"
	greetingStdout = "000001-stdout"
)

// greetingDeclaration serves the greeting project's reviewed proof declaration.
type greetingDeclaration []byte

func (d greetingDeclaration) ReadProofBlob(_ context.Context, _, _, _, path string) (string, []byte, bool, error) {
	if path != proof.DeclarationPath {
		return "", nil, false, nil
	}
	return "reviewed-object", d, true, nil
}

// greetingRequest is the execution request orreryd builds after discovering the greeting candidate, as
// internal/journeys/project's proofWorld.discover returns it, with a complete measured inventory.
func greetingRequest(t *testing.T) proof.RecipeRequest {
	t.Helper()
	pin, err := proof.Resolve(
		t.Context(),
		greetingDeclaration(project.Files()[proof.DeclarationPath]),
		proof.ResolveRequest{Repository: "/greeting", Host: "vermissian", Base: "base", Authority: "owner"},
	)
	if err != nil || pin == nil {
		t.Fatalf("resolve the greeting declaration: %v", err)
	}
	i := slices.IndexFunc(pin.Effective.Recipes, func(r proof.Recipe) bool { return r.ID == "greeting" })
	if i < 0 {
		t.Fatal("the greeting declaration has no greeting recipe")
	}
	recipe := pin.Effective.Recipes[i]
	measured := func(name string) []*v1.ProofRecord_Input {
		return []*v1.ProofRecord_Input{{
			Name:       name,
			Identity:   name,
			Sha256:     Digest(name),
			State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
			Provenance: "fixture",
		}}
	}
	m := &v1.ProofRecord_Manifest{
		Recipe:            recipe.ID,
		Argv:              recipe.Argv,
		Directory:         recipe.Directory,
		Tree:              "tree",
		SelectionBases:    append(measured("base"), measured("candidate")...),
		Dependencies:      measured("go.mod"),
		Toolchain:         measured("go"),
		Config:            measured(proof.DeclarationPath),
		External:          measured("external inventory"),
		Environment:       measured("GREETING_COMMAND_ENV"),
		Sources:           measured("greeting.go"),
		Coverage:          &v1.ProofRecord_Coverage{Kind: "check", Basis: "base", Members: []string{greetingMember}},
		DeclarationSha256: pin.SHA256,
	}
	if m.Digest, err = proof.ManifestDigest(m); err != nil {
		t.Fatal(err)
	}
	expected := []proof.RecipeExpected{{
		Obligation: greetingMember,
		Member:     greetingMember,
		Witness:    greetingMember,
		Tests:      []string{"TestGreeting"},
	}}
	return proof.RecipeRequest{
		Version:           proof.Version,
		Pin:               *pin,
		DeclarationSHA256: pin.SHA256,
		Base:              "base",
		Candidate:         "candidate",
		Phase:             "check",
		Expected:          expected,
		Recheck:           slices.Clone(expected),
		Manifest:          m,
		AttemptID:         reportAttempt,
	}
}

// greetingRun is one outcome of the greeting reporter's go recipe.
type greetingRun struct {
	state  v1.ProofRecord_Outcome
	exit   *int32
	stdout string
	reason string
}

func greetingRuns() map[string]greetingRun {
	pkg := `"Package":"journey.local/greeting"`
	events := func(lines ...string) string { return strings.Join(lines, "\n") + "\n" }
	defect := `"Output":"greeting() = \"before\", want \"hello\"\n"`
	return map[string]greetingRun{
		"fixed": {
			v1.ProofRecord_OUTCOME_SUCCEEDED, proto.Int32(0), events(
				`{"Action":"run",`+pkg+`,"Test":"TestGreeting"}`,
				`{"Action":"pass",`+pkg+`,"Test":"TestGreeting","Elapsed":0}`,
				`{"Action":"pass",`+pkg+`,"Elapsed":0.01}`,
			), "TestGreeting passed",
		},
		"before the fix": {
			v1.ProofRecord_OUTCOME_FAILED, proto.Int32(1), events(
				`{"Action":"run",`+pkg+`,"Test":"TestGreeting"}`,
				`{"Action":"output",`+pkg+`,"Test":"TestGreeting",`+defect+`}`,
				`{"Action":"fail",`+pkg+`,"Test":"TestGreeting","Elapsed":0}`,
				`{"Action":"fail",`+pkg+`,"Elapsed":0.01}`,
			), "TestGreeting ended fail; go test exited 1",
		},
		"named witness absent": {
			v1.ProofRecord_OUTCOME_FAILED, proto.Int32(0), events(
				`{"Action":"output",`+pkg+`,"Output":"testing: warning: no tests to run\n"}`,
				`{"Action":"pass",`+pkg+`,"Elapsed":0.01}`,
			), "TestGreeting did not run",
		},
		"did not exit": {v1.ProofRecord_OUTCOME_UNAVAILABLE, nil, "", "go test did not exit"},
	}
}

// observeGreeting returns what testdata/proofreport/main.go reports for run: batch.command saves stdout, stderr and
// the command record, batch.save cites each from the member and the observation, and batch.add folds the member's
// state, exit and gap into the observation. The exchange decodes each citation separately.
func observeGreeting(
	t *testing.T,
	run proof.RecipeRequest,
	g greetingRun,
) (*v1.ProofRecord_Observation, map[string][]byte) {
	t.Helper()
	item := run.Expected[0]
	call := struct {
		Argv     []string `json:"argv"`
		ExitCode *int32   `json:"exitCode"`
		Error    string   `json:"error,omitempty"`
	}{Argv: []string{"go", "test", "-count=1", "-json", "-run", "^(TestGreeting)$", "."}, ExitCode: g.exit}
	if g.exit == nil {
		call.Error = `exec: "go": executable file not found in $PATH`
	}
	command, err := json.Marshal(call)
	if err != nil {
		t.Fatal(err)
	}
	obs := &v1.ProofRecord_Observation{
		AttemptId:  run.AttemptID,
		ManifestId: run.Manifest.Digest,
		ExitCode:   g.exit,
		Integrity:  g.state,
		Coverage:   &v1.ProofRecord_Coverage{Kind: run.Phase, Basis: run.Base, Members: []string{item.Member}},
	}
	m := &v1.ProofRecord_Member{Name: item.Member, State: g.state, Witness: item.Witness, Reason: g.reason}
	outputs := map[string][]byte{}
	for i, saved := range []struct {
		kind, media string
		data        []byte
	}{
		{"stdout", "application/x-ndjson", []byte(g.stdout)},
		{"stderr", "text/plain", nil},
		{"command", "application/json", command},
	} {
		name := fmt.Sprintf("%06d-%s", i+1, saved.kind)
		outputs[name] = saved.data
		out := &v1.ProofRecord_Output{
			Run:       run.AttemptID,
			Kind:      saved.kind,
			Name:      name,
			Sha256:    Digest(string(saved.data)),
			Size:      proto.Int64(int64(len(saved.data))),
			MediaType: saved.media,
			Integrity: v1.ProofRecord_OUTCOME_SUCCEEDED,
		}
		obs.Outputs = append(obs.Outputs, out)
		m.Outputs = append(m.Outputs, proto.CloneOf(out))
	}
	obs.Members = []*v1.ProofRecord_Member{m}
	if g.state != v1.ProofRecord_OUTCOME_SUCCEEDED {
		obs.Coverage.Gaps = []string{m.Name + ": " + g.reason}
	}
	return obs, outputs
}

// A failure, an absent witness and a command that never exited are evidence for a judge, never a reason to refuse
// or to upgrade the report.
func TestReportRetainsTheMeasuredOutcome(t *testing.T) {
	t.Parallel()
	run := greetingRequest(t)
	auth := proof.RunAuthority{Isolation: "/greeting"}
	want, err := CheckMeasurement(reportDelivery, auth, run, Candidate{Commit: "candidate", Tree: "tree"})
	if err != nil {
		t.Fatal(err)
	}
	for name, g := range greetingRuns() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			obs, outputs := observeGreeting(t, run, g)
			c, reportErr := Report(
				reportDelivery,
				reportProducer,
				auth,
				run,
				Candidate{Commit: "candidate", Tree: "tree"},
				obs,
				outputs,
			)
			if reportErr != nil {
				t.Fatal(reportErr)
			}
			if c.Measurement != want || c.Attempt != reportAttempt || c.Producer != reportProducer ||
				c.Artifact != Digest(c.Content) {
				t.Fatalf("receipt %+v, want %+v of attempt %s by %s naming its content", c.Observation, want,
					reportAttempt, reportProducer)
			}
			again, reportErr := Report(
				reportDelivery,
				reportProducer,
				auth,
				run,
				Candidate{Commit: "candidate", Tree: "tree"},
				proto.CloneOf(obs),
				maps.Clone(outputs),
			)
			if reportErr != nil || again != c {
				t.Fatalf("the same report retained differently: %v", reportErr)
			}
			kept, retained, readErr := ReadReport(c)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if kept == obs || !proto.Equal(kept, obs) || !maps.EqualFunc(retained, outputs, bytes.Equal) {
				t.Errorf("read back %v with %d outputs, want a private copy of %v with %d", kept, len(retained), obs,
					len(outputs))
			}
			m := kept.Members[0]
			if m.State != g.state || kept.Integrity != g.state || (kept.ExitCode == nil) != (g.exit == nil) {
				t.Errorf("member %v integrity %v exit %v, reported %v exit %v", m.State, kept.Integrity,
					kept.ExitCode, g.state, g.exit)
			}
		})
	}
}

type reportCall struct {
	producer string
	auth     proof.RunAuthority
	run      proof.RecipeRequest
	obs      *v1.ProofRecord_Observation
	outputs  map[string][]byte
}

// greetingCall reports the failure before the fix, so no refusal can depend on a passing test.
func greetingCall(t *testing.T) reportCall {
	t.Helper()
	run := greetingRequest(t)
	obs, outputs := observeGreeting(t, run, greetingRuns()["before the fix"])
	return reportCall{reportProducer, proof.RunAuthority{Isolation: "/greeting"}, run, obs, outputs}
}

func (c reportCall) report() (Capture, error) {
	return Report(
		reportDelivery,
		c.producer,
		c.auth,
		c.run,
		Candidate{Commit: "candidate", Tree: "tree"},
		c.obs,
		c.outputs,
	)
}

// cited changes output name as both the observation and its member cite it.
func (c reportCall) cited(change func(*v1.ProofRecord_Output)) {
	for _, out := range slices.Concat(c.obs.Outputs, c.obs.Members[0].Outputs) {
		if out.Name == greetingStdout {
			change(out)
		}
	}
}

func TestReportRefusesAnUnboundObservation(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*reportCall){
		"independent sample":      func(c *reportCall) { c.auth.Independent = true },
		"no producer":             func(c *reportCall) { c.producer = " " },
		"no observation":          func(c *reportCall) { c.obs = nil },
		"another attempt":         func(c *reportCall) { c.obs.AttemptId = "attempt-2" },
		"no attempt":              func(c *reportCall) { c.run.AttemptID, c.obs.AttemptId = "", "" },
		"another manifest":        func(c *reportCall) { c.obs.ManifestId = Digest("another manifest") },
		"another phase":           func(c *reportCall) { c.obs.Coverage.Kind = "red" },
		"another basis":           func(c *reportCall) { c.obs.Coverage.Basis = "candidate" },
		"no coverage":             func(c *reportCall) { c.obs.Coverage = nil },
		"member uncovered":        func(c *reportCall) { c.obs.Coverage.Members = nil },
		"truncated":               func(c *reportCall) { c.obs.Truncated = true },
		"integrity unreported":    func(c *reportCall) { c.obs.Integrity = v1.ProofRecord_OUTCOME_UNSPECIFIED },
		"member state unknown":    func(c *reportCall) { c.obs.Members[0].State = 99 },
		"member absent":           func(c *reportCall) { c.obs.Members = nil },
		"another witness":         func(c *reportCall) { c.obs.Members[0].Witness = "another" },
		"member without evidence": func(c *reportCall) { c.obs.Members[0].Outputs = nil },
		"member repeated": func(c *reportCall) {
			c.obs.Members = append(c.obs.Members, proto.CloneOf(c.obs.Members[0]))
		},
		"reason not retainable": func(c *reportCall) { c.obs.Members[0].Reason = "TestGreeting \xff" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			call := greetingCall(t)
			change(&call)
			if c, err := call.report(); !errors.Is(err, ErrInvalid) || c != (Capture{}) {
				t.Fatalf("retained %+v: %v", c.Observation, err)
			}
		})
	}
}

func TestReportVerifiesEveryCitedOutput(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*reportCall)
		want   error
	}{
		"bytes absent": {func(c *reportCall) { delete(c.outputs, greetingStdout) }, ErrMissing},
		"bytes changed": {func(c *reportCall) {
			forged := bytes.Clone(c.outputs[greetingStdout])
			forged[0] ^= 1
			c.outputs[greetingStdout] = forged
		}, ErrInvalid},
		"length differs": {func(c *reportCall) {
			c.cited(func(out *v1.ProofRecord_Output) { *out.Size++ })
		}, ErrInvalid},
		"length unknown": {func(c *reportCall) {
			c.cited(func(out *v1.ProofRecord_Output) { out.Size = nil })
		}, ErrInvalid},
		"uncited bytes": {func(c *reportCall) { c.outputs["000004-stdout"] = []byte("more") }, ErrInvalid},
		"output of another attempt": {func(c *reportCall) {
			c.cited(func(out *v1.ProofRecord_Output) { out.Run = "attempt-0" })
		}, ErrInvalid},
		"output outside its directory": {func(c *reportCall) {
			c.cited(func(out *v1.ProofRecord_Output) { out.Name = "../stdout" })
			c.outputs["../stdout"] = c.outputs[greetingStdout]
			delete(c.outputs, greetingStdout)
		}, ErrInvalid},
		"output repeated": {func(c *reportCall) {
			c.obs.Outputs = append(c.obs.Outputs, proto.CloneOf(c.obs.Outputs[0]))
		}, ErrInvalid},
		"artifact not intact": {func(c *reportCall) {
			c.cited(func(out *v1.ProofRecord_Output) {
				out.Integrity = v1.ProofRecord_OUTCOME_MISSING
			})
		}, ErrInvalid},
		"member cites another artifact": {func(c *reportCall) {
			c.obs.Members[0].Outputs[0].Sha256 = Digest("another artifact")
		}, ErrInvalid},
		"member cites nothing": {func(c *reportCall) {
			c.obs.Members[0].Outputs = append(c.obs.Members[0].Outputs, nil)
		}, ErrInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			call := greetingCall(t)
			tc.change(&call)
			if c, err := call.report(); !errors.Is(err, tc.want) || c != (Capture{}) {
				t.Fatalf("retained %+v: %v, want %v", c.Observation, err, tc.want)
			}
		})
	}
}

// A judge receives exactly the report the receipt names, with every byte its observation cites.
func TestReadReportReturnsOnlyTheRetainedReport(t *testing.T) {
	t.Parallel()
	call := greetingCall(t)
	retained, err := call.report()
	if err != nil {
		t.Fatal(err)
	}
	encoded := func(t *testing.T, obs *v1.ProofRecord_Observation, outputs map[string][]byte) string {
		t.Helper()
		content, encodeErr := encodeReport(reportBody{Observation: obs, Outputs: outputs})
		if encodeErr != nil {
			t.Fatal(encodeErr)
		}
		return content
	}
	for name, tc := range map[string]struct {
		change func(*testing.T, *Capture)
		want   error
	}{
		"content changed after receipt": {func(_ *testing.T, c *Capture) {
			c.Content = strings.Replace(c.Content, reportAttempt, "attempt-2", 1)
		}, ErrCorrupt},
		"receipt of another attempt": {func(_ *testing.T, c *Capture) { c.Attempt = "attempt-2" }, ErrInvalid},
		"not the canonical encoding": {func(_ *testing.T, c *Capture) {
			c.Content += "\n"
			c.Artifact = Digest(c.Content)
		}, ErrInvalid},
		"field outside the report": {func(_ *testing.T, c *Capture) {
			c.Content = strings.Replace(c.Content, `{"observation":`, `{"extra":1,"observation":`, 1)
			c.Artifact = Digest(c.Content)
		}, ErrInvalid},
		"bytes the observation does not cite": {func(t *testing.T, c *Capture) {
			t.Helper()
			forged := maps.Clone(call.outputs)
			forged[greetingStdout] = []byte("forged")
			c.Content = encoded(t, call.obs, forged)
			c.Artifact = Digest(c.Content)
		}, ErrInvalid},
		"no observation": {func(t *testing.T, c *Capture) {
			t.Helper()
			c.Content = encoded(t, nil, call.outputs)
			c.Artifact = Digest(c.Content)
		}, ErrInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := retained
			tc.change(t, &c)
			if obs, outputs, err := ReadReport(c); !errors.Is(err, tc.want) || obs != nil || outputs != nil {
				t.Fatalf("read %v with %d outputs: %v, want %v", obs, len(outputs), err, tc.want)
			}
		})
	}
}
