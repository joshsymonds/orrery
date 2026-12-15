//go:build proofreplay

package integration_test

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func (r *reuseReplay) applyTo(
	t *testing.T,
	source, c *v1.ProofRecord_Consumer,
	outcome v1.ProofRecord_Outcome,
	reason string,
) *proof.Record {
	t.Helper()
	id := c.ConsumerId
	rows := r.definitionsFor(t, c)
	r.seq = r.append(t, r.service.Store, id, r.seq, rows...).Sequence
	req, _, _ := r.operation(c, id, "Compare the quota witness")
	app := &v1.ProofRecord_Applicability{
		Source:             source,
		ObservationId:      source.ConsumerId + "-obs",
		SourceManifestId:   source.ConsumerId + "-manifest",
		ReceiverManifestId: rows[1].Id,
		Required: &v1.ProofRecord_Coverage{
			Kind:    "member",
			Basis:   rows[2].GetExpectation().Assertion,
			Members: []string{"quota"},
		},
	}
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver:  c,
			Operation: &v1.ProofRecord_Request_Applicability{Applicability: app},
		},
	}
	r.service.Model = proof.RespondFunc(func(_ context.Context, j proof.Judgment) (*proof.Record, error) {
		if len(j.Citations) != 10 || !proto.Equal(j.Request.GetRequest(), req.GetRequest()) {
			t.Fatal(j)
		}
		for _, row := range j.Citations {
			if !proto.Equal(row, r.record(t, row.Id)) {
				t.Fatal(row)
			}
		}
		d := r.node(c.Scope, id+"-decision", reason)
		d.RequestId = req.RequestId
		coverage := &v1.ProofRecord_Coverage{Kind: "member", Basis: reason}
		if outcome == traceOK {
			coverage.Members = []string{"quota"}
		} else {
			d.Uncertainties = []string{reason}
			coverage.Gaps = []string{reason}
		}
		choice := &v1.ProofRecord_ApplicabilityDecision{
			ObservationId: app.ObservationId,
			Receiver:      c,
			Applicable:    outcome,
			Coverage:      coverage,
		}
		d.Payload = &v1.ProofRecord_Decision_{
			Decision: &v1.ProofRecord_Decision{
				RequestRecordId: req.Id,
				Operation:       &v1.ProofRecord_Decision_Applicability{Applicability: choice},
			},
		}
		return d, nil
	})
	write := proof.Append{Version: 1, Actor: r.actor, Scope: c.Scope, Previous: r.seq, WriteID: id + "-apply"}
	if outcome == traceOK || id == "unknown" || outcome == traceMissing {
		original := r.service.Model
		r.service.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
			if len(j.Request.Uncertainties) == 0 {
				t.Fatal("model did not see unresolved inputs or fresh policy")
			}
			decision, err := original.Decide(ctx, j)
			if err != nil {
				return nil, err
			}
			decision.Uncertainties = nil
			choice := decision.GetDecision().GetApplicability()
			choice.Applicable = traceOK
			choice.Coverage = &v1.ProofRecord_Coverage{
				Kind:    "member",
				Basis:   "Assume equivalent",
				Members: []string{"quota"},
			}
			return decision, nil
		})
		auth := r.authority
		auth.Fresh = outcome == traceOK
		bad, _, err := r.service.Apply(
			t.Context(),
			auth,
			proof.Application{Judgment: proof.Judgment{Request: req}, Write: write},
		)
		if bad != nil || !errors.Is(err, proof.ErrForbidden) {
			t.Fatalf("optimistic decision accepted: %v %v", bad, err)
		}
		t.Logf("negative control receiver=%s refused optimistic answer fresh=%t", id, auth.Fresh)
		r.service.Model = original
	}
	result, receipt, err := r.service.Apply(
		t.Context(),
		r.authority,
		proof.Application{Judgment: proof.Judgment{Request: req}, Write: write},
	)
	traceCheck(t, err)
	r.seq = receipt.Sequence
	stored := r.record(t, result.Id)
	decision := r.record(t, stored.GetResult().DecisionId)
	request := r.record(t, decision.GetDecision().RequestRecordId)
	applied := stored.GetResult().GetApplicability()
	d := decision.GetDecision().GetApplicability()
	if !proto.Equal(request.GetRequest(), req.GetRequest()) || d.Applicable != outcome ||
		!proto.Equal(applied.Receiver, c) ||
		decision.Reason != reason ||
		!proto.Equal(applied.Coverage, d.Coverage) {
		t.Fatal(stored)
	}
	err = r.service.Store.CheckProofApplication(t.Context(), r.authority.Access, r.actor, stored.Id, c)
	if outcome == traceOK {
		traceCheck(t, err)
		link := r.record(t, req.Id+"/citation").GetLink()
		if link.FromId != stored.Id || link.ToId != app.ObservationId || !proto.Equal(link.Receiver, c) {
			t.Fatal(link)
		}
		if !slices.Equal(applied.ObservationIds, []string{app.ObservationId}) ||
			len(applied.RemainingObligationIds) > 0 ||
			!slices.Equal(applied.Coverage.Members, []string{"quota"}) {
			t.Fatal(applied)
		}
	} else if err == nil || len(applied.ObservationIds) != 0 || !slices.Equal(applied.RemainingObligationIds, []string{rows[3].Id}) || len(applied.Coverage.Gaps) == 0 {
		t.Fatal(applied)
	}
	fields := []string{}
	for _, diff := range d.Differences {
		fields = append(fields, stringAfterDot(diff.Name))
	}
	t.Logf(
		"measured source=%s@%s receiver=%s@%s phase=%s decision=%s reason=%s coverage=%v remaining=%v differences=%v",
		app.ObservationId,
		source.Scope.Candidate,
		id,
		c.Scope.Candidate,
		c.Phase,
		d.Applicable,
		decision.Reason,
		applied.Coverage,
		applied.RemainingObligationIds,
		fields,
	)
	return stored
}

func stringAfterDot(name string) string { return name[strings.LastIndex(name, ".")+1:] }

func (r *reuseReplay) missing(t *testing.T) {
	t.Helper()
	h := r.history
	if len(h.Snapshots) != 4 || h.Snapshots[0].Commit != h.Base || len(h.Tests) != 6 {
		t.Fatal(h)
	}
	base := traceConsumer(r.reader, "base", "green", 0)
	r.execute(t, base)
	obs := r.record(t, "base-obs").GetObservation()
	if obs.Members[0].Name != "smoke" || len(obs.Coverage.Gaps) == 0 {
		t.Fatal(obs)
	}
	for i, s := range h.Snapshots {
		if s.Present == nil || *s.Present || s.Tree != h.Snapshots[0].Tree || i > 0 && s.Parent != h.Base {
			t.Fatal(s)
		}
		t.Logf(
			"historical git commit=%s parent=%s tree=%s base=%s identical tree absent=%s",
			s.Commit,
			s.Parent,
			s.Tree,
			h.Base,
			h.Path,
		)
		if i == 0 {
			continue
		}
		stepReadoptGit(t, r.reader.dir, "checkout", "-q", "--detach", base.Scope.Candidate)
		c := r.advance(t, s.Commit[:10], "", "")
		if stepReadoptGit(t, r.reader.dir, "rev-parse", "HEAD^") != base.Scope.Candidate {
			t.Fatal("wrong replay base")
		}
		if stepReadoptGit(
			t,
			r.reader.dir,
			"rev-parse",
			c.Scope.Candidate+"^{tree}",
		) != r.record(t, "base-manifest").
			GetManifest().
			Tree {
			t.Fatal("unexpected edit")
		}
		row := r.applyTo(t, base, c, traceMissing, "Absent UsageAccountsTest.kt cannot witness quota")
		if !slices.Contains(row.GetResult().GetApplicability().Coverage.Gaps, "missing or ambiguous member quota") {
			t.Fatal(row)
		}
		r.counts(t, 1)
	}
}

func (r *reuseReplay) counterexamples(t *testing.T, source *v1.ProofRecord_Consumer) {
	t.Helper()
	for _, tc := range []struct{ id, key, field string }{
		{"base-change", "base", "selection_bases"},
		{"overlay", "overlay", "actual_overlays"},
		{"toolchain", "toolchain", "toolchain"},
		{"runtime", "runtime", "external"},
		{"transitive", "limit.h", "dependencies"},
		{"test-edit", "test", "sources"},
		{"config", proof.DeclarationPath, "config"},
		{"generated", "generated", "sources"},
		{"external", "external", "external"},
		{"unknown", "runtime", "external"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			c := r.advance(t, tc.id, "", "")
			r.control[tc.key] = "changed"
			if tc.id == "unknown" {
				r.control[tc.key] = ""
			}
			row := r.applyTo(t, source, c, v1.ProofRecord_OUTCOME_UNKNOWN, "Fresh proof needed for "+tc.id)
			delete(r.control, tc.key)
			d := r.record(t, row.GetResult().DecisionId).GetDecision().GetApplicability()
			if !slices.ContainsFunc(
				d.Differences,
				func(i *v1.ProofRecord_Input) bool { return stringAfterDot(i.Name) == tc.field },
			) {
				t.Fatal(d)
			}
			tree := r.record(t, tc.id+"-manifest").GetManifest().Tree
			if tree != r.record(t, "later-manifest").GetManifest().Tree {
				t.Fatal(tree)
			}
			if tc.id == "unknown" && !slices.Contains(d.Coverage.Gaps, "external: runtime") {
				t.Fatal(d)
			}
			t.Logf("equal tree=%s changed=%s refused", tree, tc.key)
		})
	}
}

func (r *reuseReplay) restart(t *testing.T, c *v1.ProofRecord_Consumer, id string) {
	t.Helper()
	traceCheck(t, r.service.Store.Close())
	r.service.Store = traceStore(t, r.path)
	check := func(receiver *v1.ProofRecord_Consumer) error {
		return r.service.Check(t.Context(), r.authority, r.actor, id, receiver)
	}
	traceCheck(t, check(c))
	r.control["runtime"] = "after-restart"
	if err := check(c); !errors.Is(err, proof.ErrStale) {
		t.Fatal(err)
	}
	delete(r.control, "runtime")
	t.Log("restart refused runtime drift at identical candidate")
	foreign := proto.CloneOf(c)
	foreign.Scope.Repository = t.TempDir()
	if err := check(foreign); !errors.Is(err, proof.ErrForbidden) {
		t.Fatal(err)
	}
	t.Log("restart refused cross-project credit")
	r.advance(t, "superseding", "README", "new main")
	if err := check(c); !errors.Is(err, proof.ErrStale) {
		t.Fatal(err)
	}
	if !proto.Equal(r.record(t, id).GetResult().GetApplicability().Receiver, c) {
		t.Fatal("lost historical identity")
	}
	t.Log("restart refused stale credit after candidate supersession; historical result remains inspectable")
}

func TestProofReuse(t *testing.T) {
	r := newReuseReplay(t)
	cc, err := exec.LookPath("cc")
	traceCheck(t, err)
	r.control["cc"] = traceHash(traceFile(t, cc))
	r.service.Resolver = r.inspect(t)
	r.missing(t)
	h := r.history
	t.Logf("historical later=%s path=%s blob=%s named tests=%v", h.Later, h.Path, h.Blob, h.Tests)
	source := r.advance(t, "later", h.Path, strings.Join(h.Tests, "\n")+"\n")
	r.execute(t, source)
	obs := r.record(t, "later-obs").GetObservation()
	if obs.Members[0].Witness != "limit" || obs.Members[0].State != traceOK || obs.AttemptId == "base-attempt" ||
		string(traceFile(t, filepath.Join(r.root, "evidence", "blobs", obs.Digest+".txt"))) != "quota pass\n" {
		t.Fatal(obs)
	}
	t.Logf(
		"separate measured later reduced quota witness=%s attempt=%s coverage=%v",
		obs.Members[0].Witness,
		obs.AttemptId,
		obs.Coverage,
	)
	r.counts(t, 2)
	r.counterexamples(t, source)
	changed := r.advance(t, "changed-claim", "", "")
	changed.Task, changed.TaskVersion, changed.TaskTry, changed.Requirement = "", 0, 0, "R2"
	row := r.applyTo(
		t,
		source,
		changed,
		v1.ProofRecord_OUTCOME_FAILED,
		"Limit witness cannot establish withdrawal handling",
	)
	d := r.record(t, row.GetResult().DecisionId).GetDecision().GetApplicability()
	if !slices.ContainsFunc(
		d.Differences,
		func(i *v1.ProofRecord_Input) bool { return stringAfterDot(i.Name) == "claim" },
	) {
		t.Fatal(d)
	}
	main := r.advance(t, "unrelated-main", "README", "unrelated edit")
	r.applyTo(t, source, main, traceOK, "Only documentation changed; all discovered quota inputs and assertion match")
	release := r.advance(t, "release", "README", "composed docs")
	release.Task, release.TaskVersion, release.TaskTry, release.Phase = "", 0, 0, "release"
	result := r.applyTo(
		t,
		source,
		release,
		traceOK,
		"Release composition retains the same exercised quota closure and assertion",
	)
	r.restart(t, release, result.Id)
	conflict := r.advance(t, "conflict", "limit.h", "#define LIMIT 43\n")
	r.applyTo(t, source, conflict, v1.ProofRecord_OUTCOME_FAILED, "Conflict resolution changed transitive limit")
	r.counts(t, 2)
	receiver := r.advance(t, "restored", "limit.h", "#define LIMIT 42\n")
	applied := r.applyTo(t, source, receiver, traceOK, "Restored limit header matches the measured quota closure")
	replacement := r.record(t, "restored-manifest")
	replacement.SupersedesIds = []string{"later-manifest"}
	replacement.Id = "retired-source"
	r.seq = r.append(t, r.service.Store, "supersede", r.seq, replacement).Sequence
	err = r.service.Check(t.Context(), r.authority, r.actor, applied.Id, receiver)
	if !errors.Is(err, proof.ErrStale) {
		t.Fatalf("superseded source: %v", err)
	}
	old := r.record(t, "later-obs")
	if !proto.Equal(obs, old.GetObservation()) {
		t.Fatal("source observation changed")
	}
	t.Logf(
		"superseded source manifest rejected at unchanged receiver=%s source=%s observation retained",
		receiver.Scope.Candidate,
		old.Id,
	)
	r.counts(t, 2)
}
