package enginehost

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type diagnosticProbe struct {
	*stageProbe
	data  string
	reads []string
	deny  bool
}

func (p *diagnosticProbe) ReadProofs(
	ctx context.Context,
	access proof.Access,
	q *v1.ProofsGetRequest,
) (*v1.ProofsGetResponse, error) {
	sel := q.GetArtifact()
	if sel == nil {
		return p.stageProbe.ReadProofs(ctx, access, q)
	}
	p.reads = append(p.reads, sel.ObservationId+"/"+sel.Output.Name)
	if p.deny || access.Principal.ID != "session" || q.GetChange() != "yes" || sel.Output.Run != "run" {
		return nil, fmt.Errorf("protected reason: %w", proof.ErrForbidden)
	}
	return &v1.ProofsGetResponse{Artifact: []byte(p.data)}, nil
}

func TestRecoverySeesOnlyCurrentFailedMemberOutput(t *testing.T) {
	p := newProofReplay()
	data := strings.Repeat(
		"old line\n",
		stepGateCheckTail,
	) + "Authorization: Bearer EXAMPLEBEARERTOKEN\nfile.go:3: unused name\n"
	probe := &diagnosticProbe{stageProbe: new(stageProbe), data: data}
	p.host.Services.Model = ProofModel{
		Steps:  probe,
		Reader: probe,
		Access: p.auth.Access,
		Start:  StepStart{Epic: "yes", Caller: store.EpicCaller{Session: "session"}},
	}
	rec := p.work.Observations[0]
	rec.Scope = p.work.Source.Inputs.Receiver.Scope
	obs := rec.GetObservation()
	obs.Integrity = proofMixed
	stream := func(name string) *v1.ProofRecord_Output {
		return &v1.ProofRecord_Output{
			Kind:      "artifact",
			Run:       "run",
			Name:      name,
			Integrity: proofIntact,
			Size:      proto.Int64(int64(len(data))),
			Sha256:    fmt.Sprintf("%x", sha256.Sum256([]byte(data))),
		}
	}
	obs.Members[0].Outputs = []*v1.ProofRecord_Output{stream("000001-stdout")}
	obs.Members = append(
		obs.Members,
		&v1.ProofRecord_Member{
			Name:    "lint",
			State:   v1.ProofRecord_OUTCOME_FAILED,
			Reason:  "exit status 1",
			Outputs: []*v1.ProofRecord_Output{stream("000002-command"), stream("000003-stdout")},
		},
	)
	obs.Outputs = []*v1.ProofRecord_Output{stream("000004-stderr")}
	old := proto.CloneOf(rec)
	old.Id, old.GetObservation().AttemptId = "old", "previous"
	other := proto.CloneOf(rec)
	other.Id, other.Scope.Candidate = "other", "another"
	p.work.Observations = []*proof.Record{old, other, rec}
	p.work.Remaining = []string{"missing"}
	driver := runDriver{host: p.host, auth: p.auth, work: p.work}
	for _, deny := range []bool{false, true} {
		probe.deny, probe.reads = deny, nil
		err := driver.recover(t.Context(), "interruption")
		if !errors.Is(err, proof.ErrUnavailable) || len(probe.prompts) == 0 {
			t.Fatal(err)
		}
		prompt := probe.prompts[len(probe.prompts)-1]
		if len(probe.reads) != 1 || probe.reads[0] != "obs/000003-stdout" ||
			strings.Contains(prompt, "EXAMPLEBEARERTOKEN") || strings.Contains(prompt, "protected reason") ||
			strings.Contains(prompt, "file.go:3: unused name") == deny || !strings.Contains(prompt, "000003-stdout") ||
			strings.Count(prompt, "old line") > stepGateCheckTail/len("old line\n") {
			t.Fatalf("deny=%t reads=%v prompt %.800s", deny, probe.reads, prompt)
		}
	}
}

func TestTaskGateReportsAllMissingProgress(t *testing.T) {
	driver := new(returnedProof)
	driver.missing = true
	s := NewProofStages(driver)
	req := TaskProofRequest{
		Change:     "change",
		Task:       "T2",
		Step:       "step",
		Gate:       "check",
		GateDigest: "reviewed",
		Stage:      TaskGate,
		Base:       "base",
		Candidate:  "tip",
		Slot:       new(uint32),
	}
	plan, err := s.TaskPlan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	plan.Obligations = append(plan.Obligations, "lint")
	_, err = s.RequireTaskProof(t.Context(), req, plan)
	if !errors.Is(err, proof.ErrMissingProgress) || !strings.Contains(err.Error(), "regression") ||
		!strings.Contains(err.Error(), "lint") {
		t.Fatalf("missing obligations: %v", err)
	}
	if !strings.Contains(err.Error(), "diagnosis could not be read") {
		t.Fatalf("silent diagnostic failure: %v", err)
	}
}

func TestGateDiagnosticScopeAndLimits(t *testing.T) {
	p := newProofReplay()
	c := p.work.Owners[0].Receiver
	c.Task, c.Obligation, c.Scope.Candidate = "T1", "lint", "head"
	req := TaskProofRequest{Change: c.Scope.Change, Candidate: "head", Task: c.Task, Stage: TaskGate, Slot: c.Slot}
	rec := p.work.Observations[0]
	rec.Scope = c.Scope
	obs := rec.GetObservation()
	obs.Integrity = proofMixed
	m := obs.Members[0]
	m.State, m.Reason = proofMissing, "no terminal report entry"
	probe := &diagnosticProbe{data: "reporter: missing input"}
	log := &v1.ProofRecord_Output{
		Run:       "run",
		Kind:      "stderr",
		Size:      proto.Int64(int64(len(probe.data))),
		Sha256:    "retained",
		Integrity: proofIntact,
	}
	obs.Outputs = []*v1.ProofRecord_Output{log}
	check := func(want bool) string {
		t.Helper()
		probe.reads = nil
		d := proofDiagnostics{reader: probe, access: p.auth.Access}
		req.gateReport(&d, p.work, map[string][]string{"lint": nil})
		detail := d.finish(t.Context())
		if len(detail) > stepGateCheckTail || strings.Contains(detail, probe.data) != want ||
			(len(probe.reads) > 0) != want {
			t.Fatalf("want preview=%t, reads %q, detail %q", want, probe.reads, detail)
		}
		return detail
	}
	if detail := check(true); !strings.Contains(detail, "exit=unreported timeout=unreported") {
		t.Fatal("inferred attempt outcome", detail)
	}
	obs.Members = append(obs.Members, &v1.ProofRecord_Member{Name: "other", State: proofIntact})
	check(false)
	obs.Members = obs.Members[:1]
	req.Try++
	check(false)
	req.Try--
	obs.AttemptId = "prior"
	p.work.PriorAttemptID = obs.AttemptId
	if detail := check(false); !strings.Contains(detail, "replaced attempt") {
		t.Error("missing note about previous generation", detail)
	}
	p.work.PriorAttemptID = ""
	obs.AttemptId = p.work.Attempt.AttemptId
	log.Size = proto.Int64(stepGateLogTail + 1)
	if detail := check(false); !strings.Contains(detail, "stderr") || !strings.Contains(detail, "read budget") {
		t.Fatal("missing oversized stream reference", detail)
	}
	log.Size = proto.Int64(int64(len(probe.data)))
	log.Integrity = proofMixed
	check(false)
}

func TestWriterGateSharesDiagnostics(t *testing.T) {
	p := newProofReplay()
	c := p.work.Owners[0].Receiver
	c.Task, c.Obligation, c.Scope.Candidate = "T1", "lint", "head"
	req := TaskProofRequest{Change: c.Scope.Change, Candidate: "head", Task: c.Task, Stage: TaskGate, Slot: c.Slot}
	rec := p.work.Observations[0]
	rec.Scope = c.Scope
	obs := rec.GetObservation()
	obs.Integrity, obs.ExitCode, obs.TimedOut, obs.Truncated = proofMixed, proto.Int32(75), proto.Bool(true), true
	obs.Coverage = &v1.ProofRecord_Coverage{Gaps: []string{"report incomplete", "Authorization: Bearer EXAMPLEGAP"}}
	probe := &diagnosticProbe{data: strings.Repeat("old line\n", stepGateCheckTail) + "newest line"}
	obs.Members = nil
	for i, name := range []string{"lint", "unit"} {
		owner := &p.work.Owners[i]
		owner.Receiver = proto.CloneOf(c)
		owner.Receiver.Obligation = name
		owner.Expectation.GetExpectation().Member = name
		owner.Members = []string{name}
		obs.Members = append(obs.Members, &v1.ProofRecord_Member{
			Name: name, State: proofMissing, Reason: "no terminal report entry",
			Outputs: []*v1.ProofRecord_Output{{
				Run: "run", Kind: proofArtifactKind, Name: name + "-stderr",
				Size: proto.Int64(int64(len(probe.data))), Integrity: proofIntact, Sha256: "retained",
			}},
		})
	}
	d := proofDiagnostics{reader: probe, access: p.auth.Access}
	req.gateReport(&d, p.work, map[string][]string{"lint": nil, "unit": nil})
	detail := d.finish(t.Context())
	second := strings.Index(detail, "\nunit ")
	if len(detail) > stepGateCheckTail || strings.Count(detail, "newest line") != 2 ||
		!strings.Contains(detail, "unit-stderr") || second < 0 || second > strings.Index(detail, "lint-stderr") {
		t.Errorf("truncated sibling diagnosis, reads=%v, detail %.300q", probe.reads, detail)
	}
	if strings.Count(detail, "exit=75 timeout=true truncated=true") != 1 ||
		!strings.Contains(detail, "report incomplete") || strings.Contains(detail, "EXAMPLEGAP") {
		t.Errorf("lost or unsafe attempt facts %.300q", detail)
	}
	d = proofDiagnostics{reader: probe, access: p.auth.Access}
	req.gateReport(&d, p.work, map[string][]string{"lint": {"other"}})
	if d.text.Len() != 0 {
		t.Errorf("uncited facts %q", d.text.String())
	}
}

func TestTaskGateBlocksUncertainSuccess(t *testing.T) {
	t.Parallel()
	a, err := proof.FreezeActivation(proof.ActivationSpec{Actor: "driver", Authority: "pin",
		Change: "change", Candidate: "head", Task: "T1", Slot: new(uint32)})
	if err != nil {
		t.Fatal(err)
	}
	key := proof.StageKey{Activation: a, Stage: TaskGate}
	req := TaskProofRequest{Change: "change", Task: "T1", Stage: TaskGate, Candidate: "head"}
	ok := &v1.ProofRecord_Verdict{
		Outcome: proofIntact, ObservationIds: []string{"obs"}, ExpectationIds: []string{"exp"},
	}
	for _, execution := range []bool{true, false} {
		pair := &v1.ProofRecord_Verdicts{
			Receiver: &v1.ProofRecord_Consumer{Scope: &v1.ProofRecord_Scope{Change: "change", Candidate: "head"},
				Task: "T1", Obligation: "lint"},
			Execution: proto.CloneOf(ok), Assertion: proto.CloneOf(ok),
		}
		rows := []proof.StageProgress{{Key: key, Disposition: proof.Settled, Obligation: "lint",
			Revision: 1, RequestID: "request", VerdictID: "verdict", ApplicationID: "applied", Verdicts: pair}}
		due := []string{"lint"}
		if err := req.check(key, due, rows); err != nil {
			t.Fatal(err)
		}
		verdict := pair.Assertion
		if execution {
			verdict = pair.Execution
		}
		verdict.Uncertainties = []string{"coverage uncertain"}
		if err := req.check(key, due, rows); err == nil || !strings.Contains(err.Error(), "coverage uncertain") {
			t.Errorf("execution=%t: missing doubt: %v", execution, err)
		}
		verdict.Outcome, verdict.Reason = v1.ProofRecord_OUTCOME_FAILED, "unexpected exit"
		if err := req.check(key, due, rows); err == nil || !strings.Contains(err.Error(), "unexpected exit") ||
			!strings.Contains(err.Error(), "coverage uncertain") {
			t.Errorf("lost a failed outcome or its doubt: %v", err)
		}
		if len(gateFailures(key, due, rows)["lint"]) == 0 {
			t.Error("missing diagnostic evidence")
		}
	}
}

func TestTaskVerdictMissingCitations(t *testing.T) {
	t.Parallel()
	req := TaskProofRequest{Change: "change", Candidate: "head", Task: "T1", Stage: TaskCandidate}
	p := proof.StageProgress{Obligation: "test", Verdicts: &v1.ProofRecord_Verdicts{
		Receiver: &v1.ProofRecord_Consumer{Scope: &v1.ProofRecord_Scope{Change: req.Change, Candidate: req.Candidate},
			Task: req.Task, Obligation: "test", Phase: "green"},
		Execution: &v1.ProofRecord_Verdict{Outcome: v1.ProofRecord_OUTCOME_FAILED, Reason: "command failed"},
		Assertion: &v1.ProofRecord_Verdict{Outcome: v1.ProofRecord_OUTCOME_MISSING},
	}}
	if err := req.verdict(p); !errors.Is(err, ErrTaskEvidenceGap) || !strings.Contains(err.Error(), "command failed") {
		t.Fatalf("expected actionable evidence gap, got %v", err)
	}
}
