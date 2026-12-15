package fleetinstall_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

type approvalFixture struct {
	d        fi.DeploymentID
	req      *fv.FleetRequest
	job      fi.ApprovedOccurrence
	peer     fi.FixedBinding
	protocol string
	received fi.OccurrenceEvidence
	fence    *wire.Fence
}

func (a *approvalFixture) Publish(
	_ context.Context,
	d fi.DeploymentID,
	r *fv.FleetRequest,
	j fi.ApprovedOccurrence,
) error {
	a.d, a.req, a.job = d, r, j
	return nil
}

func (a *approvalFixture) Read(
	_ context.Context,
	d fi.DeploymentID,
	id string,
) (*fv.FleetRequest, fi.ApprovedOccurrence, error) {
	if d != a.d || id != a.req.GetRequestId() {
		return nil, fi.ApprovedOccurrence{}, fi.ErrApprovalStale
	}
	return a.req, a.job, nil
}
func (a *approvalFixture) Current(context.Context) (fi.FixedBinding, string, error) {
	return a.peer, a.protocol, nil
}
func (a *approvalFixture) Deliver(_ context.Context, e fi.OccurrenceEvidence, f *wire.Fence) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if strings.Contains(string(b), "private-checkout") {
		return errors.New("disclosed private checkout")
	}
	a.fence = proto.CloneOf(f)
	return json.Unmarshal(b, &a.received)
}

func TestFleetR9_ApprovalPorts(t *testing.T) {
	ctx := t.Context()
	site, _ := fixedJournal(t)
	intent := site.intent
	req, fence := intent.Grant.Request, intent.Plan.Fence
	controller := site.Origin.Binding.Snapshot()
	controller.Controller = true
	peer := fi.FixedBinding{Worker: site.Worker.Binding, Controller: controller,
		Owner:   fi.ServiceIdentity{Principal: "worker", Revision: "r1", Protocol: fi.FixedOwner},
		Journal: fi.ServiceIdentity{Principal: "controller", Revision: "r2", Protocol: fi.FixedJournal}}
	d := fi.DeploymentID{
		Commit:           strings.Repeat("a", 40),
		DescriptorSHA256: strings.Repeat("b", 64),
		PolicySHA256:     strings.Repeat("c", 64),
		Generation:       "first",
	}
	startup := fi.StartupSources{
		Release: func(context.Context) (fi.RuntimeRelease, error) {
			return fi.RuntimeRelease{
				Output:           "/private-output",
				Commit:           d.Commit,
				DescriptorSHA256: d.DescriptorSHA256,
			}, nil
		},
		Deployment: func(context.Context) (fi.DeploymentID, error) { return d, nil },
	}
	digest, err := fi.RequestSHA256(req)
	if err != nil {
		t.Fatal(err)
	}
	limits := fi.Limits{Code: []string{"src/main"}, Devices: []string{"gpu"}, Outputs: fleet.Outputs{
		Paths: []string{"report"}, MaxBytes: 100, Return: fleet.DeliveryReturn, Dump: fleet.DeliveryDeny}}
	scope := fi.Scope{Objects: []fi.ObjectPin{{Path: "src/main", Kind: "blob", Use: ft.Code, SHA256: d.PolicySHA256}},
		Outputs: limits.Outputs, Devices: limits.Devices}
	a := &approvalFixture{peer: peer, protocol: fi.ApprovalProtocol}
	job := fi.ApprovedOccurrence{RequestSHA256: digest, PolicySHA256: d.PolicySHA256, Builder: "builder",
		Occurrence: fi.Occurrence{Checkout: fleet.Checkout{Directory: "/private-checkout", Comparison: d.Commit},
			Source: ft.SourceInputs{BaseCommit: d.Commit}, Limits: limits}}
	p := fi.ApprovalPorts{Startup: startup, Jobs: a, Binding: peer, Connection: a,
		Scope: func(context.Context, *fv.FleetRequest, fi.Occurrence) (fi.Scope, error) { return scope, nil }}
	if err := p.Jobs.Publish(ctx, d, req, job); err != nil {
		t.Fatal(err)
	}
	t.Run("absent-authority", func(t *testing.T) {
		for _, remove := range []func(*fi.ApprovalPorts){
			func(p *fi.ApprovalPorts) { p.Startup.Release = nil },
			func(p *fi.ApprovalPorts) { p.Startup.Deployment = nil },
			func(p *fi.ApprovalPorts) { p.Jobs = nil },
			func(p *fi.ApprovalPorts) { p.Scope = nil },
		} {
			q := p
			remove(&q)
			if _, err := q.Observe(ctx, req.RequestId); !errors.Is(err, fi.ErrApprovalAbsent) {
				t.Fatalf("absent source: %v", err)
			}
		}
	})
	ready, err := p.Observe(ctx, req.RequestId)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("readiness-without-grant", func(t *testing.T) {
		if ready.RequestSHA256 != digest || ready.Deployment != d || !reflect.DeepEqual(ready.Scope, scope) {
			t.Fatal("lost readiness")
		}
		if err := p.Send(ctx, d, fence); !errors.Is(err, fi.ErrApprovalAbsent) || a.fence != nil {
			t.Fatalf("sent without grant: %v", err)
		}
	})
	p.Intent = func(_ context.Context, key ft.Key) (ft.Intent, error) {
		if key.RequestID != req.RequestId || key.AttemptID != fence.AttemptId {
			return ft.Intent{}, fi.ErrApprovalAbsent
		}
		return intent, nil
	}
	t.Run("incompatible-peer", func(t *testing.T) {
		old := &approvalFixture{peer: peer}
		q := p
		q.Connection = old
		if err := q.Send(ctx, d, fence); !errors.Is(err, fi.ErrApprovalPeer) || old.fence != nil {
			t.Fatalf("legacy peer: %v", err)
		}
	})
	t.Run("changed-release", func(t *testing.T) {
		sources := startup
		sources.Deployment = func(context.Context) (fi.DeploymentID, error) {
			changed := d
			changed.DescriptorSHA256 = strings.Repeat("e", 64)
			return changed, nil
		}
		if _, err := sources.Current(ctx); !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatalf("mixed release: %v", err)
		}
	})
	t.Run("changed-attempt-fence", func(t *testing.T) {
		changed := proto.CloneOf(fence)
		changed.ManifestSha256 = strings.Repeat("d", 64)
		if err := p.Send(ctx, d, changed); !errors.Is(err, fi.ErrApprovalStale) || a.fence != nil {
			t.Fatalf("changed fence: %v", err)
		}
	})
	t.Run("changed-generation", func(t *testing.T) {
		stale := d
		stale.Generation = "previous"
		if err := p.Send(ctx, stale, fence); !errors.Is(err, fi.ErrApprovalStale) || a.fence != nil {
			t.Fatalf("stale deployment: %v", err)
		}
	})
	ready.Route = intent.Route
	expected, err := ready.Digest(fence)
	if err != nil {
		t.Fatal(err)
	}
	local := fi.SiteApprovals{Startup: startup, Binding: peer,
		Current: func(context.Context, *wire.Fence) (ft.Grant, string, error) {
			return intent.Grant, expected, nil
		},
		Local: func(context.Context, fi.OccurrenceEvidence) (fi.SiteWork, error) {
			candidate := site.access.Candidate
			candidate.RequestID = req.RequestId
			return fi.SiteWork{
				Local:     fi.LocalPolicy{Limits: limits},
				Candidate: candidate,
				Endpoint:  site.access.Endpoint,
				Job:       fi.Job{Binding: fleet.Binding{RequestID: req.RequestId}},
			}, nil
		}}
	if err := p.Send(ctx, d, fence); err != nil {
		t.Fatal(err)
	}
	t.Run("exact-scope-and-identity-round-trip", func(t *testing.T) {
		if !reflect.DeepEqual(a.received, ready) || !proto.Equal(a.fence, fence) || ready.Owner != peer.Owner ||
			ready.Journal != peer.Journal ||
			ready.Builder != job.Builder ||
			ready.RequestID != req.RequestId {
			t.Fatal("changed approval identity")
		}
		work, err := local.Reconstruct(ctx, peer, a.received, a.fence)
		if err != nil || !reflect.DeepEqual(work.Job.Scope, scope) {
			t.Fatalf("scope mismatch: %v", err)
		}
	})
	t.Run("changed-scope", func(t *testing.T) {
		changed := a.received
		changed.Scope.Outputs.MaxBytes--
		if _, err := local.Reconstruct(ctx, peer, changed, a.fence); !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatalf("changed evidence accepted: %v", err)
		}
	})
	t.Run("independent-site-restrictions", func(t *testing.T) {
		limits.Outputs.MaxBytes--
		if _, err := local.Reconstruct(ctx, peer, a.received, a.fence); !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatalf("site limit bypassed: %v", err)
		}
	})
}
