package project_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/delivery/ledger"
	"github.com/joshsymonds/orrery/internal/delivery/ledger/ledgertest"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

// Use the exact discovery and retained report of the proof recipe test.
// This exercises the ledger independently of the live daemon's stage tables.
type greetingEvidence struct {
	*ledger.Ledger
	dir string
}

func (e *greetingEvidence) path(obs delivery.Observation) string {
	return filepath.Join(e.dir, delivery.Digest(obs.Delivery+"\x00"+obs.Attempt))
}

func (e *greetingEvidence) ReadCapture(_ context.Context, obs delivery.Observation) (string, error) {
	b, err := os.ReadFile(e.path(obs))
	if err != nil {
		return "", fmt.Errorf("read greeting output: %w", err)
	}
	return string(b), nil
}

func (p proofWorld) handoff(
	t *testing.T,
	run proof.RecipeRequest,
	want delivery.Verdict,
) *v1.ProofRecord_Observation {
	t.Helper()
	ctx := t.Context()
	auth := proof.RunAuthority{Isolation: p.repo}
	git := delivery.Candidate{Commit: run.Candidate, Tree: p.trees[run.Candidate]}
	key, err := delivery.CheckMeasurement("delivery", auth, run, git)
	if err != nil {
		t.Fatal(err)
	}
	if run.Candidate == p.fixed {
		challengeMeasurement(t, auth, run, key, git)
	}
	dbpath, db := ledgertest.New(t)
	e := &greetingEvidence{Ledger: ledger.New(db), dir: t.TempDir()}
	recipe, _, witness := p.c.named(t)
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
	start := delivery.Attempt{ID: run.AttemptID, Producer: "integration-runner"}
	execute := func() (*v1.ProofRecord_Observation, map[string][]byte) {
		prior := p.effects(t)
		record, dir, data := p.executeOutputs(t, run, p.c.env)
		p.launched(t, prior, recipe.Argv, dir)
		return record, data
	}
	retain := func(ctx context.Context, _ delivery.Measurement) (delivery.Observation, error) {
		if err := ctx.Err(); err != nil {
			return delivery.Observation{}, fmt.Errorf("run recipe: %w", err)
		}
		launches++
		observed, data := execute()
		obs = observed
		capture, reportErr := delivery.Report(key.Delivery, start.Producer, auth, run, git, obs, data)
		if reportErr != nil {
			return delivery.Observation{}, reportErr
		}
		if writeErr := os.WriteFile(e.path(capture.Observation), []byte(capture.Content), 0600); writeErr != nil {
			return delivery.Observation{}, fmt.Errorf("save proof report: %w", writeErr)
		}
		return capture.Observation, nil
	}
	if err = delivery.Collect(ctx, e, source, start, retain); err != nil {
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
				if len(claims) != 1 || !claims[0].Equal(c) || capture.Attempt != run.AttemptID {
					return nil, delivery.ErrInvalid
				}
				v, reason := greetingVerdict(t, capture, witness.Member)
				if v != want {
					t.Fatalf("retained %s: %s, want %s", reason, v, want)
				}
				return map[string]delivery.Decision{
					c.ID: {Attempt: capture.Attempt, Reviewer: reviewer, Verdict: v, Reason: reason},
				}, nil
			},
		)
		if err != nil {
			t.Fatal(err)
		}
	}
	review(source)
	dest := source.Clone()
	receiver := run
	receiver.AttemptID = "second"
	dest.Measurement, err = delivery.CheckMeasurement(key.Delivery, auth, receiver, git)
	if err != nil {
		t.Fatal(err)
	}
	dest.ID = "publication"
	dest.Reviewers = []string{"release-reviewer"}
	edit.Reason = "require a separate release judgment"
	if err = e.Bind(ctx, dest, edit); err != nil {
		t.Fatal(err)
	}
	if err = delivery.Collect(
		ctx,
		e,
		dest,
		delivery.Attempt{ID: "second", Producer: "publication-runner"},
		retain,
	); err != nil {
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
	next.Target = "refs/heads/release"
	p.must(t, p.repo, "git", "update-ref", next.Target, run.Base)
	var resolved delivery.Measurement
	resolve := func(target string) proof.RecipeRequest {
		moved := p
		moved.base = p.must(t, p.repo, "git", "rev-parse", "--verify", target+"^{commit}")
		_, shifted := moved.discover(t, moved.request(t, run.Candidate), p.c.env)
		return shifted
	}
	discover := func(ctx context.Context, target string) (delivery.Measurement, error) {
		if err := ctx.Err(); err != nil {
			return delivery.Measurement{}, fmt.Errorf("resolve target: %w", err)
		}
		m, resolveErr := delivery.CheckMeasurement(key.Delivery, auth, resolve(target), git)
		resolved = m
		return m, resolveErr
	}
	if err = e.Carry(
		ctx,
		next,
		delivery.Edit{Actor: "planner", Previous: 1, Reason: "destination moved, measured inputs unchanged"}, discover,
	); err != nil {
		t.Fatal(err)
	}
	review(next)
	a, _, err = delivery.Current(ctx, e, next)
	if err != nil || launches != 1 || calls != 2 || a.DecisionRevision != 1 || a.Revision != 2 ||
		a.Decisions[next.Reviewers[0]].Attempt != run.AttemptID || a.Decisions[next.Reviewers[0]].Verdict != want {
		t.Fatalf("handoff: %v with %d launches, %d judgments, %+v", err, launches, calls, a)
	}
	if run.Candidate != p.fixed {
		return obs
	}
	// Reproduce the real release comparison base change. An unchanged
	// candidate alone cannot establish that selection is still identical.
	next.Target = p.fixed
	edit = delivery.Edit{Actor: "planner", Previous: 2, Reason: "comparison base changed"}
	if err = e.Carry(
		ctx,
		next,
		edit,
		discover,
	); !errors.Is(err, delivery.ErrStale) || resolved.Inputs == key.Inputs ||
		resolved.Inputs == "" {
		t.Fatalf("rediscovered comparison base: %v, got %+v", err, resolved)
	}
	next.Measurement = resolved
	if err = e.Bind(ctx, next, edit); err != nil {
		t.Fatal(err)
	}
	if _, _, err = delivery.Current(ctx, e, next); !errors.Is(err, delivery.ErrMissing) {
		t.Fatalf("reused after input change: %v", err)
	}
	return obs
}

// The scripted judge sees the retained report and the member's own stdout.
// A successful package without its named witness cannot support the claim.
func greetingVerdict(t *testing.T, capture delivery.Capture, name string) (delivery.Verdict, string) {
	t.Helper()
	report, outputs, err := delivery.ReadReport(capture)
	if err != nil {
		t.Fatal(err)
	}
	m := member(report, name)
	for _, out := range m.GetOutputs() {
		if out.Kind != "stdout" {
			continue
		}
		for line := range strings.Lines(string(outputs[out.Name])) {
			var event struct{ Action, Test string }
			if json.Unmarshal([]byte(line), &event) != nil {
				t.Fatal("invalid retained Go test event")
			}
			if event.Test != namedTest {
				continue
			}
			switch event.Action {
			case "fail":
				return delivery.Refuted, namedTest + " failed"
			case "pass":
				if m.State == v1.ProofRecord_OUTCOME_SUCCEEDED && report.Integrity == m.State &&
					report.ExitCode != nil &&
					report.GetExitCode() == 0 &&
					len(report.Coverage.Gaps) == 0 {
					return delivery.Supported, namedTest + " passed"
				}
				return delivery.Contradictory, "test passed but report disagrees"
			}
		}
	}
	return delivery.Missing, namedTest + " did not run"
}

func challengeMeasurement(
	t *testing.T,
	auth proof.RunAuthority,
	run proof.RecipeRequest,
	key delivery.Measurement,
	git delivery.Candidate,
) {
	t.Helper()
	other := run
	other.AttemptID = "another-stage"
	if got, err := delivery.CheckMeasurement(key.Delivery, auth, other, git); err != nil || got != key {
		t.Fatalf("attempt changed the measurement: %v", err)
	}
	isolated := auth
	isolated.Isolation = "other"
	if got, err := delivery.CheckMeasurement(key.Delivery, isolated, run, git); err != nil || got == key {
		t.Fatalf("isolation: %v, got %+v", err, got)
	}
	for _, bad := range []proof.RunAuthority{
		{Isolation: auth.Isolation, Fresh: true}, {Isolation: auth.Isolation, Independent: true},
		{Isolation: auth.Isolation, FreshnessID: "fresh"}, {},
	} {
		if _, err := delivery.CheckMeasurement(key.Delivery, bad, run, git); err == nil {
			t.Errorf("shared under %+v", bad)
		}
	}
	type request = proof.RecipeRequest
	for name, change := range map[string]func(*request){
		"candidate":         func(r *request) { r.Candidate = "another" },
		"tree":              func(r *request) { r.Manifest.Tree = "other" },
		"missing toolchain": func(r *request) { r.Manifest.Toolchain = r.Manifest.Toolchain[1:] },
		"phase":             func(r *request) { r.Phase = "claim"; r.Manifest.Coverage.Kind = r.Phase },
		"delivery":          func(r *request) { r.Delivery = []proof.DeliveryMember{{}} },
		"local change":      func(r *request) { r.LocalChange = "abc" },
		"claims":            func(r *request) { r.Claims = []proof.RecipeClaim{{}} },
		"fresh override":    func(r *request) { overrideFresh(t, r, true) },
	} {
		next := run
		next.Manifest = proto.CloneOf(run.Manifest)
		change(&next)
		sealManifest(t, next.Manifest)
		if _, err := delivery.CheckMeasurement(key.Delivery, auth, next, git); !errors.Is(err, delivery.ErrInvalid) {
			t.Errorf("accepted %s: %v", name, err)
		}
	}
	other.Manifest = proto.CloneOf(run.Manifest)
	other.Manifest.Environment[0].Identity = "changed"
	if _, err := delivery.CheckMeasurement(key.Delivery, auth, other, git); err == nil {
		t.Error("accepted changed manifest under old digest")
	}
	for name, change := range map[string]func(*request){
		"environment":       func(r *request) { r.Manifest.Environment[0].Identity = "other" },
		"toolchain":         func(r *request) { r.Manifest.Toolchain[0].Identity = "other" },
		"selection":         func(r *request) { r.Expected[0].Tests = []string{"TestDifferent"} },
		"recheck":           func(r *request) { r.Recheck[0].Tests = []string{"TestDifferent"} },
		"explicit override": func(r *request) { overrideFresh(t, r, false) },
	} {
		next := run
		next.Manifest = proto.CloneOf(run.Manifest)
		next.Expected = slices.Clone(run.Expected)
		next.Recheck = slices.Clone(run.Recheck)
		change(&next)
		sealManifest(t, next.Manifest)
		if got, err := delivery.CheckMeasurement(key.Delivery, auth, next, git); err != nil || got == key {
			t.Errorf("changed %s: %v, got %+v", name, err, got)
		}
	}
}

func sealManifest(t *testing.T, m *v1.ProofRecord_Manifest) {
	t.Helper()
	digest, err := proof.ManifestDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	m.Digest = digest
}

func overrideFresh(t *testing.T, run *proof.RecipeRequest, fresh bool) {
	t.Helper()
	id := run.Expected[0].Obligation
	run.Pin.Overrides = &proof.Overrides{
		Version:           proof.Version,
		DeclarationSha256: run.Pin.SHA256,
		Entries: []*enginev1.EpicContract_ProofOverrides_Override{
			{Obligation: id, Reason: "sampling requested", Fresh: proto.Bool(fresh)},
		},
	}
	obs := slices.Clone(run.Pin.Effective.Obligations)
	for i := range obs {
		if obs[i].ID == id {
			obs[i].Scope.Fresh = fresh
		}
	}
	run.Pin.Effective.Obligations = obs
	if err := run.Pin.Validate(); err != nil {
		t.Fatal(err)
	}
}
