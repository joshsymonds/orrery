package fleetinstall_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

func scopeFixture(t *testing.T) (fi.CommandProjection, ft.Grant) {
	t.Helper()
	policy := fi.PolicyDeployment{Projects: []fi.Project{
		{Repository: "/private/project", CommonDir: "/private/git", Rules: []fi.Rule{{Report: "private-report"}}},
		{Repository: "/private/unrelated"},
	}}
	work, caps, err := policy.Pins()
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 64)
	commit := hash[:40]
	machine := &fv.FleetMachine{MachineId: "worker", Incarnation: "one"}
	d := fi.DeploymentCommitment{
		Protocol:     fi.DeploymentProtocol,
		Destination:  machine,
		WorkPolicy:   work,
		Capabilities: caps,
		Deployment:   fi.DeploymentID{Commit: commit, DescriptorSHA256: hash, PolicySHA256: hash, Generation: "first"},
	}
	req := &fv.FleetRequest{RequestId: "request", Argv: []string{"check", "two words"},
		Origin:     &fv.FleetMachine{MachineId: "origin", Incarnation: "two"},
		Provenance: &fv.FleetProvenance{Session: "private-session"},
		Pins: &fv.FleetPins{Source: fv.FleetSource_FLEET_SOURCE_PROJECT,
			CodeRevision:       &fv.FleetRevision{Commit: commit, Tree: "tree"},
			Declaration:        &fv.FleetRevision{Commit: commit, Tree: "tree", Blob: "blob", Sha256: hash},
			DeclarationVersion: 1, Profile: "test", LockPath: "flake.lock", LockSha256: hash, ToolEntry: "check",
			Policy: work, Capabilities: caps}}
	digest, err := fi.RequestSHA256(req)
	if err != nil {
		t.Fatal(err)
	}
	f := &wire.Fence{
		RequestId:       req.RequestId,
		Machine:         machine,
		BoardId:         "board",
		BoardGeneration: proto.Uint64(1),
		RulingId:        "ruling",
		GrantId:         "grant",
		LeaseId:         "lease",
		HolderId:        "holder",
		AttemptId:       "attempt",
		ManifestSha256:  hash,
	}
	g := ft.Grant{Request: req, Board: &fv.FleetRecord{RecordId: f.BoardId,
		Body: &fv.FleetRecord_Board{Board: &fv.FleetBoard{Generation: 1}}},
		Ruling: &fv.FleetRecord{RecordId: f.RulingId}, Attempt: &fv.FleetRecord{RecordId: f.AttemptId},
		Lease: &fv.FleetRecord{RecordId: f.LeaseId, Body: &fv.FleetRecord_Lease{Lease: &fv.FleetLease{
			GrantId: f.GrantId, HolderId: f.HolderId, Machine: machine}}}}
	return fi.CommandProjection{
		Protocol:      fi.ScopeProtocol,
		Installation:  d,
		ProjectSHA256: hash,
		JobSHA256:     hash,
		RequestSHA256: digest,
		Origin:        req.Origin,
		Pins:          req.Pins,
		Comparison:    commit,
		Builder:       "builder",
		Argv:          req.Argv,
		Scope: fi.Scope{Objects: []fi.ObjectPin{{Use: ft.Code, Path: "source", SHA256: hash}},
			Outputs: fleet.Outputs{Paths: []string{"report"}}},
		Route: fleet.Route{Name: "worker"},
		Fence: f,
	}, g
}

func TestFleetR9_DeploymentScopePorts(t *testing.T) {
	p, g := scopeFixture(t)
	data, err := p.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	s := fi.ScopeVerifier{
		Installed: func(context.Context) (fi.DeploymentCommitment, error) { return p.Installation, nil },
		Journal:   func(context.Context, ft.Key) (ft.Grant, []byte, error) { return g, data, nil },
	}
	t.Run("canonical", func(t *testing.T) {
		if _, err := fi.DecodeProjection(append([]byte(" "), data...)); !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatal(err)
		}
		decoded, err := fi.DecodeProjection(data)
		if err != nil {
			t.Fatal(err)
		}
		verified, err := s.Verify(t.Context(), decoded)
		if err != nil {
			t.Fatal(err)
		}
		decoded.Argv[0] = "changed"
		copyValue, err := verified.Projection()
		if err != nil {
			t.Fatal(err)
		}
		again, err := copyValue.Canonical()
		if err != nil || !bytes.Equal(data, again) || copyValue.Argv[1] != "two words" {
			t.Fatalf("round trip %s %v", again, err)
		}
	})
	t.Run("private-fields", func(t *testing.T) {
		encoded := strings.ToLower(string(data))
		if strings.Contains(encoded, "private") {
			t.Fatal("private fixture value disclosed")
		}
		fields := []string{"repository", "commondir", "projects", "rules", "limits", "redactions", "credentials"}
		for _, field := range fields {
			if strings.Contains(encoded, `"`+field+`":`) {
				t.Fatalf("leaked %s", field)
			}
		}
		changed := p
		changed.Scope.Outputs.Paths = []string{"/private/output"}
		if _, err := changed.Canonical(); !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatal(err)
		}
	})
	t.Run("generation", func(t *testing.T) {
		changed := p
		changed.Installation.Deployment.Generation = "next"
		next, err := changed.Canonical()
		if err != nil || bytes.Equal(next, data) {
			t.Fatalf("generation collision %v", err)
		}
		other := s
		other.Journal = func(context.Context, ft.Key) (ft.Grant, []byte, error) { return g, next, nil }
		if _, err := other.Verify(t.Context(), changed); !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatal(err)
		}
	})
	t.Run("attempt", func(t *testing.T) {
		changed := p
		changed.Fence = proto.CloneOf(p.Fence)
		changed.Fence.ManifestSha256 = strings.Repeat("b", 64)
		next, err := changed.Canonical()
		if err != nil || bytes.Equal(next, data) {
			t.Fatalf("fence collision %v", err)
		}
		if _, err := s.Verify(t.Context(), changed); !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatal(err)
		}
		changed.Fence.AttemptId = "another"
		other := s
		current, err := changed.Canonical()
		if err != nil {
			t.Fatal(err)
		}
		other.Journal = func(context.Context, ft.Key) (ft.Grant, []byte, error) { return g, current, nil }
		if _, err := other.Verify(t.Context(), changed); !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatal(err)
		}
	})
	t.Run("digest-only", func(t *testing.T) {
		other := s
		other.Journal = func(context.Context, ft.Key) (ft.Grant, []byte, error) { return g, []byte(p.JobSHA256), nil }
		v, err := other.Verify(t.Context(), p)
		if !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatal(err)
		}
		if _, err := v.Projection(); !errors.Is(err, fi.ErrApprovalAbsent) {
			t.Fatal(err)
		}
	})
	t.Run("absent", func(t *testing.T) {
		if _, err := (fi.ScopeVerifier{}).Verify(t.Context(), p); !errors.Is(err, fi.ErrApprovalAbsent) {
			t.Fatal(err)
		}
		port := hostrelay.InstallPort{Protocol: hostrelay.InstallProtocol}
		if err := port.Check(); !errors.Is(err, fi.ErrApprovalAbsent) {
			t.Fatal(err)
		}
	})
	t.Run("incompatible", func(t *testing.T) {
		changed := p
		changed.Installation.Protocol = fi.ApprovalProtocol
		if _, err := s.Verify(t.Context(), changed); !errors.Is(err, fi.ErrApprovalPeer) {
			t.Fatal(err)
		}
		if err := (hostrelay.InstallPort{}).Check(); !errors.Is(err, fi.ErrApprovalPeer) {
			t.Fatal(err)
		}
	})
}
