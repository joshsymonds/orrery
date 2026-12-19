package project_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/delivery/ledger"
	"github.com/joshsymonds/orrery/internal/delivery/ledger/ledgertest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

// Use the exact discovery and retained stdout of the proof recipe test.
// This exercises the ledger independently of the live daemon's stage tables.
type greetingEvidence struct {
	*ledger.Ledger
	stdout string
}

func (e *greetingEvidence) ReadCapture(_ context.Context, _ delivery.Observation) (string, error) {
	b, err := os.ReadFile(e.stdout)
	if err != nil {
		return "", fmt.Errorf("read greeting output: %w", err)
	}
	return string(b), nil
}

func (p proofWorld) handoff(
	t *testing.T,
	run proof.RecipeRequest,
	execute func() (*v1.ProofRecord_Observation, string),
) *v1.ProofRecord_Observation {
	t.Helper()
	ctx := t.Context()
	auth := proof.RunAuthority{Isolation: p.repo}
	git:=delivery.Candidate{Commit:run.Candidate,Tree:p.trees[run.Candidate]}
	key, err := delivery.CheckMeasurement("delivery", auth, run,git)
	if err != nil {
		t.Fatal(err)
	}
	challengeMeasurement(t, auth, run, key,git)
	dbpath, db := ledgertest.New(t)
	e := &greetingEvidence{Ledger: ledger.New(db)}
	_, _, witness := p.c.named(t)
	source := delivery.Claim{
		Measurement: key,
		ID:          "integration",
		Agreement:   run.Pin.SHA256,
		Assertion:   witness.Assertion,
		Authors:     []string{"writer", "integrator"},
		Reviewers:   []string{"integration-reviewer"},
		Target:      run.Base,
	}
	edit := delivery.Edit{Actor: "controller", Reason: "bind integration check"}
	if err = e.Bind(ctx, source, edit); err != nil {
		t.Fatal(err)
	}
	var obs *v1.ProofRecord_Observation
	launches := 0
	retain := func(_ context.Context, m delivery.Measurement) (delivery.Observation, error) {
		launches++
		observed, dir := execute()
		obs = observed
		for _, out := range member(obs, witness.Member).GetOutputs() {
			if out.Kind == "stdout" {
				e.stdout = filepath.Join(dir, "outputs", out.Name)
				return delivery.Observation{
					Measurement: m,
					Attempt:     obs.AttemptId,
					Producer:    "integration-runner",
					Artifact:    out.Sha256,
				}, nil
			}
		}
		return delivery.Observation{}, delivery.ErrMissing
	}
	if err = delivery.Collect(ctx, e, source, delivery.Attempt{ID:run.AttemptID, Producer:"integration-runner"}, retain); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db = pgtest.Admin(t, dbpath)
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	e.Ledger = ledger.New(db)
	calls := 0
	review := func(c delivery.Claim) {
		t.Helper()
		reviewer := c.Reviewers[0]
		err := delivery.Review(
			ctx,
			e,
			reviewer,
			[]delivery.Claim{c},
			func(_ context.Context, capture delivery.Capture, claims []delivery.Claim) (map[string]delivery.Decision, error) {
				calls++
				if len(claims) != 1 || !claims[0].Equal(c) || capture.Attempt != run.AttemptID ||
					!namedPass(capture.Content) {
					return nil, delivery.ErrInvalid
				}
				return map[string]delivery.Decision{c.ID: {Attempt: capture.Attempt, Reviewer: reviewer,
					Verdict: delivery.Supported, Reason: namedTest + " passed in retained output"}}, nil
			},
		)
		if err != nil {
			t.Fatal(err)
		}
	}
	review(source)
	dest := source.Clone()
	receiver:=run
	receiver.AttemptID="second"
	dest.Measurement,err=delivery.CheckMeasurement(key.Delivery,auth,receiver,git)
	if err!=nil { t.Fatal(err) }
	dest.ID = "publication"
	dest.Reviewers = []string{"release-reviewer"}
	edit.Reason = "require a separate release judgment"
	if err = e.Bind(ctx, dest, edit); err != nil {
		t.Fatal(err)
	}
	if err = delivery.Collect(ctx, e, dest, delivery.Attempt{ID:"second", Producer:"publication-runner"}, retain); err != nil {
		t.Fatal(err)
	}
	a, _, err := delivery.Current(ctx, e, dest)
	if err != nil || len(a.Decisions) != 0 {
		t.Fatalf("inherited a judgment: %+v %v", a, err)
	}
	review(dest)
	next := dest.Clone()
	// The destination changes to a different Git ref at the same commit.
	// Resolve it and discover again before carrying even a negative finding.
	next.Target="refs/heads/release"
	p.must(t,p.repo,"git","update-ref",next.Target,run.Base)
	var resolved delivery.Measurement
	discover:=func(_ context.Context,target string)(delivery.Measurement,error){
		moved:=p
		moved.base=p.must(t,p.repo,"git","rev-parse","--verify",target+"^{commit}")
		_,shifted:=moved.discover(t,moved.request(t,run.Candidate),p.c.env)
		m,resolveErr:=delivery.CheckMeasurement(key.Delivery,auth,shifted,git)
		resolved=m
		return m,resolveErr
	}
	if err = e.Carry(
		ctx,
		next,
		delivery.Edit{Actor: "planner", Previous: 1, Reason: "destination moved, measured inputs unchanged"},discover,
	); err != nil {
		t.Fatal(err)
	}
	review(next)
	a, _, err = delivery.Current(ctx, e, next)
	if err != nil || launches != 1 || calls != 2 || a.DecisionRevision != 1 || a.Revision != 2 ||
		a.Decisions[next.Reviewers[0]].Attempt != run.AttemptID {
		t.Fatalf("handoff: %v with %d launches, %d judgments, %+v", err, launches, calls, a)
	}
	// Reproduce the real release comparison base change. An unchanged
	// candidate alone cannot establish that selection is still identical.
	next.Target=p.fixed
	edit = delivery.Edit{Actor: "planner", Previous: 2, Reason: "comparison base changed"}
	if err = e.Carry(ctx, next, edit,discover); !errors.Is(err,delivery.ErrStale) || resolved.Inputs==key.Inputs || resolved.Inputs=="" {
		t.Fatalf("rediscovered comparison base: %v, got %+v",err,resolved)
	}
	next.Measurement=resolved
	if err = e.Bind(ctx, next, edit); err != nil {
		t.Fatal(err)
	}
	if _, _, err = delivery.Current(ctx, e, next); !errors.Is(err, delivery.ErrMissing) {
		t.Fatalf("reused after input change: %v", err)
	}
	return obs
}

func namedPass(content string) bool {
	passed := false
	for line := range strings.Lines(content) {
		var event struct{ Action, Test string }
		if json.Unmarshal([]byte(line), &event) != nil {
			return false
		}
		if event.Test == namedTest && event.Action == "pass" {
			passed = true
		}
		if event.Action == "fail" || event.Test == namedTest && event.Action == "skip" {
			return false
		}
	}
	return passed
}

func challengeMeasurement(t *testing.T, auth proof.RunAuthority, run proof.RecipeRequest, key delivery.Measurement, git delivery.Candidate) {
	t.Helper()
	next := run
	next.Candidate = "another"
	if _, err := delivery.CheckMeasurement(key.Delivery, auth, next,git); err == nil {
		t.Error("accepted candidate other than the discovered commit")
	}
	next = run
	next.Manifest = proto.CloneOf(run.Manifest)
	next.Manifest.Toolchain = next.Manifest.Toolchain[1:]
	var err error
	next.Manifest.Digest,err=proof.ManifestDigest(next.Manifest)
	if err != nil { t.Fatal(err) }
	if _,err=delivery.CheckMeasurement(key.Delivery,auth,next,git);err==nil{
		t.Error("accepted missing declared toolchain")
	}
	next = run
	next.AttemptID = "another-stage"
	if got, err := delivery.CheckMeasurement(key.Delivery, auth, next,git); err != nil || got != key {
		t.Fatalf("attempt changed the measurement: %v", err)
	}
	next.Manifest = proto.CloneOf(run.Manifest)
	next.Manifest.Tree = "other"
	if _, err := delivery.CheckMeasurement(key.Delivery, auth, next,git); !errors.Is(err, delivery.ErrInvalid) {
		t.Errorf("accepted forged digest: %v", err)
	}
	next = run
	next.Expected = []proof.RecipeExpected{run.Expected[0]}
	next.Expected[0].Tests = []string{"TestDifferent"}
	if got, err := delivery.CheckMeasurement(key.Delivery, auth, next,git); err == nil && got == key {
		t.Error("changed test selection shared")
	}
	for _, bad := range []proof.RunAuthority{{Isolation: auth.Isolation, Fresh: true}, {Isolation: auth.Isolation, Independent: true}, {}} {
		if _, err := delivery.CheckMeasurement(key.Delivery, bad, run,git); err == nil {
			t.Errorf("shared under %+v", bad)
		}
	}
}
