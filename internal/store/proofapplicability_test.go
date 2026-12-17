package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func resolvedDefinitions(t *testing.T, f traceFixture, unknown bool) []*proof.Record {
	t.Helper()
	rows := f.definitions(t)[:4]
	m := rows[1].GetManifest()
	m.Coverage = &v1.ProofRecord_Coverage{Kind: "member", Basis: "suite selection", Members: []string{"open"}}
	input := []*v1.ProofRecord_Input{
		{
			Name:       "inventory",
			Identity:   "v1",
			Provenance: "fixture",
			State:      traceOK,
			Sha256:     proofHash([]byte("inventory")),
		},
	}
	m.Dependencies, m.SelectionBases, m.Sources, m.Config, m.Toolchain, m.Environment, m.External = input, input, input, input, input, input, input
	if unknown {
		m.External = nil
	}
	digest, err := proof.ManifestDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	m.Digest = digest
	return rows
}

func applicationFixture(t *testing.T, unknown bool) (traceFixture, proof.Append) {
	t.Helper()
	f, _ := traceStore(t)
	rows := resolvedDefinitions(t, f, false)
	physical := f.physical(t, "historical", f.primary)
	obs := physical[1].GetObservation()
	obs.Members[0].Witness = "opens"
	obs.Coverage = rows[1].GetManifest().Coverage
	previous := f.append(t, f.submission("source", 0, append(rows, physical...)...))
	r := f
	r.scope = proto.CloneOf(f.scope)
	r.scope.Candidate = strings.Repeat("e", 40)
	r.prefix = "next"
	r.primary = proto.CloneOf(f.primary)
	r.primary.Scope = r.scope
	r.primary.TaskTry++
	r.extra = r.primary
	proofExec(
		t,
		f.store,
		"UPDATE epic_tasks SET attempt=2,revision=$1,green_run='' WHERE epic=$2",
		r.scope.Candidate,
		f.scope.Change,
	)
	previous = r.append(t, r.submission("receiver", previous.Sequence, resolvedDefinitions(t, r, unknown)...))
	chain := r.apply(f, physical[1].Id)
	required := &v1.ProofRecord_Coverage{Kind: "member", Basis: "Can read", Members: []string{"open"}}
	chain[0].GetRequest().GetApplicability().Required = required
	return r, r.submission("reuse", previous.Sequence, chain...)
}

func prepareApplication(t *testing.T, f traceFixture, in proof.Append) proof.ApplicationEvidence {
	t.Helper()
	e, err := f.store.ApplicationEvidence(t.Context(), new(traceAccess).access(), in, in.Records[0])
	if err != nil {
		t.Fatal(err)
	}
	d := in.Records[1].GetDecision().GetApplicability()
	d.Differences = e.Differences()
	d.Coverage = &v1.ProofRecord_Coverage{
		Kind:    "member",
		Basis:   "Identical discovered inputs and read assertion on retry",
		Members: []string{"open"},
	}
	in.Records[2].GetResult().GetApplicability().Coverage = d.Coverage
	return e
}

func TestProofApplicability(t *testing.T) {
	t.Run("historical_source", func(t *testing.T) {
		f, in := applicationFixture(t, false)
		e := prepareApplication(t, f, in)
		if len(e.Gaps()) != 0 || e.Observation.GetObservation().Cost.UsdMicros == nil {
			t.Fatal(e.Gaps())
		}
		review := f.review(f.primary, e.Observation.Id, traceOK)
		f.refuse(t, f.submission("direct", in.Previous, review...))
		review[0].GetRequest().GetReview().ApplicabilityId = in.Records[2].Id
		in.Records = append(in.Records, review...)
		access := new(traceAccess).access()
		if _, err := f.store.AppendAuthorizedProofs(t.Context(), access, in); err != nil {
			t.Fatal(err)
		}
		if err := f.store.CheckProofApplication(t.Context(), access, "writer", "nextapplied", f.primary); err != nil {
			t.Fatal(err)
		}
		if err := f.store.CheckProofApplication(
			t.Context(),
			(&traceAccess{denyBytes: true}).access(),
			"writer",
			"nextapplied",
			f.primary,
		); !errors.Is(
			err,
			proof.ErrForbidden,
		) {
			t.Fatal(err)
		}
	})
	t.Run("stale_transaction", func(t *testing.T) {
		f, in := applicationFixture(t, false)
		prepareApplication(t, f, in)
		manifest := resolvedDefinitions(t, f, false)[1]
		manifest.Id = "concurrent"
		f.append(t, f.submission("move", in.Previous, manifest))
		if _, err := f.store.AppendAuthorizedProofs(
			t.Context(),
			new(traceAccess).access(),
			in,
		); !errors.Is(
			err,
			proof.ErrStale,
		) {
			t.Fatal(err)
		}
		var count int
		if err := f.store.db.QueryRowContext(t.Context(), "SELECT count(*) FROM proof_records WHERE request_id=$1", in.Records[0].RequestId).
			Scan(&count); err != nil ||
			count != 0 {
			t.Fatal(count, err)
		}
	})
	t.Run("unexplained_or_uncertain", func(t *testing.T) {
		f, in := applicationFixture(t, false)
		prepareApplication(t, f, in)
		decision := in.Records[1]
		coverage := decision.GetDecision().GetApplicability().Coverage
		coverage.Basis = ""
		access := new(traceAccess).access()
		if _, err := f.store.AppendAuthorizedProofs(t.Context(), access, in); !errors.Is(err, proof.ErrForbidden) {
			t.Fatal(err)
		}
		coverage.Basis = "Same read closure"
		decision.Uncertainties = []string{"unknown runtime"}
		if _, err := f.store.AppendAuthorizedProofs(t.Context(), access, in); !errors.Is(err, proof.ErrForbidden) {
			t.Fatal(err)
		}
	})
	t.Run("receiver_fence", func(t *testing.T) {
		f, in := applicationFixture(t, false)
		prepareApplication(t, f, in)
		proofExec(t, f.store, "UPDATE epic_tasks SET attempt=3 WHERE epic=$1", f.scope.Change)
		if _, err := f.store.AppendAuthorizedProofs(
			t.Context(),
			new(traceAccess).access(),
			in,
		); !errors.Is(
			err,
			proof.ErrStale,
		) {
			t.Fatal(err)
		}
	})
	t.Run("tampered_provenance", func(t *testing.T) {
		f, in := applicationFixture(t, false)
		e := prepareApplication(t, f, in)
		hash := e.Observation.GetObservation().Members[0].Outputs[0].Sha256
		if err := os.WriteFile(
			filepath.Join(f.store.proofReads.blobs, hash+".json"),
			[]byte("bad report!"),
			0600,
		); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.AppendAuthorizedProofs(
			t.Context(),
			new(traceAccess).access(),
			in,
		); !errors.Is(
			err,
			proof.ErrIntegrity,
		) {
			t.Fatal(err)
		}
	})
	t.Run("unknown_inputs", func(t *testing.T) {
		f, in := applicationFixture(t, true)
		e := prepareApplication(t, f, in)
		if len(e.Gaps()) == 0 {
			t.Fatal("missing external input accepted")
		}
		if _, err := f.store.AppendAuthorizedProofs(
			t.Context(),
			new(traceAccess).access(),
			in,
		); !errors.Is(
			err,
			proof.ErrForbidden,
		) {
			t.Fatal(err)
		}
	})
	t.Run("superseded", func(t *testing.T) {
		f, in := applicationFixture(t, false)
		prepareApplication(t, f, in)
		access := new(traceAccess).access()
		receipt, err := f.store.AppendAuthorizedProofs(t.Context(), access, in)
		if err != nil {
			t.Fatal(err)
		}
		replacement := resolvedDefinitions(t, f, false)[1]
		replacement.Id = "replacement"
		replacement.SupersedesIds = []string{"amanifest"}
		f.append(t, f.submission("retire", receipt.Sequence, replacement))
		if err = f.store.CheckProofApplication(
			t.Context(),
			access,
			"writer",
			"nextapplied",
			f.primary,
		); !errors.Is(
			err,
			proof.ErrStale,
		) {
			t.Fatal(err)
		}
	})
	t.Run("wrong_project", func(t *testing.T) {
		f, in := applicationFixture(t, false)
		in.Records[0].GetRequest().GetApplicability().Source.Scope.Repository = "/other"
		if _, err := f.store.ApplicationEvidence(
			t.Context(),
			new(traceAccess).access(),
			in,
			in.Records[0],
		); !errors.Is(
			err,
			proof.ErrForbidden,
		) {
			t.Fatal(err)
		}
	})
}
