//go:build linux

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
)

func TestFleetR9_ReviewedFixed(t *testing.T) {
	scope, verifier, tv, data, transferData := reviewedScopeFixture(t)
	want := ft.ReviewedPermission{
		Transfer:   scope.Transfer,
		Proof:      scope.Proof,
		Deployment: scope.Deployment,
		Tool: ft.ReviewedTool{
			Entry:         scope.Command.Pins.ToolEntry,
			LockSHA256:    scope.Command.Pins.LockSha256,
			ClosureSHA256: scope.Closure,
		},
		Candidate: scope.Candidate,
		Request:   scope.Command.Fence.GetRequestId(),
		Attempt:   scope.Command.Fence.GetAttemptId(),
		Reporter:  scope.Reporter,
		Selection: scope.Selection,
		Outputs:   scope.Mapping,
	}
	// The journal grant and the command's route and destination are the live
	// facts this approval must name. An empty grant or route names nothing.
	grant, _, err := verifier.Scope.Journal(t.Context(), ft.Key{})
	if err != nil {
		t.Fatal(err)
	}
	route := scope.Command.Route
	destination := scope.Command.Installation.Destination
	base := ft.Access{
		ReleaseCommit: strings.Repeat("9", 40),
		Candidate:     fleet.Candidate{Destination: destination},
	}
	sources := func(approved *fi.ReviewedApproval, v fi.ReviewedScopeVerifier) fi.ReviewedSources {
		return fi.ReviewedSources{
			Approvals: func(context.Context, ft.Grant, fleet.Route) (*fi.ReviewedApproval, error) {
				return approved, nil
			},
			Scope:     v,
			Transfers: tv,
		}
	}
	apply := func(s fi.ReviewedSources, g ft.Grant, r fleet.Route, a ft.Access) (ft.Access, error) {
		return s.Apply(t.Context(), g, r, a)
	}
	matching := &fi.ReviewedApproval{Projection: data, Transfer: transferData}

	t.Run("matching-proof", func(t *testing.T) {
		access, err := apply(sources(matching, verifier), grant, route, base)
		if err != nil {
			t.Fatalf("matching approval refused: %v", err)
		}
		if access.Reviewed == nil || *access.Reviewed != want {
			t.Fatalf("permission %+v, want %+v", access.Reviewed, want)
		}
		if access.ReleaseCommit != base.ReleaseCommit {
			t.Fatalf("site access not preserved: %+v", access)
		}
	})

	t.Run("unbound-approval-refused", func(t *testing.T) {
		// Each case is a valid approval for the journal grant presented with
		// a live grant, route or destination that it does not name.
		separate := grant
		separate.Attempt = proto.CloneOf(grant.Attempt)
		separate.Attempt.RecordId = "other-attempt"
		elsewhere := proto.CloneOf(destination)
		elsewhere.MachineId = "elsewhere"
		cases := []struct {
			name   string
			grant  ft.Grant
			route  fleet.Route
			access ft.Access
		}{
			{"empty-grant", ft.Grant{}, route, base},
			{"separately-valid-attempt", separate, route, base},
			{"other-route", grant, fleet.Route{Name: "elsewhere"}, base},
			{"other-destination", grant, route, ft.Access{Candidate: fleet.Candidate{Destination: elsewhere}}},
		}
		for _, c := range cases {
			access, err := apply(sources(matching, verifier), c.grant, c.route, c.access)
			if !errors.Is(err, fi.ErrApprovalStale) || access.Reviewed != nil {
				t.Fatalf("%s accepted: %v (%+v)", c.name, err, access.Reviewed)
			}
		}
	})

	t.Run("ordinary-unchanged", func(t *testing.T) {
		access, err := apply(sources(nil, verifier), grant, route, base)
		if err != nil {
			t.Fatalf("ordinary work refused: %v", err)
		}
		if access.Reviewed != nil || access.ReleaseCommit != base.ReleaseCommit {
			t.Fatalf("ordinary access changed: %+v", access)
		}
	})

	t.Run("absent-approval-source-refused", func(t *testing.T) {
		_, err := apply(fi.ReviewedSources{Scope: verifier, Transfers: tv}, grant, route, base)
		if !errors.Is(err, fi.ErrApprovalAbsent) {
			t.Fatalf("approval verified without a source: %v", err)
		}
	})

	t.Run("site-cannot-supply-permission", func(t *testing.T) {
		preset := base
		preset.Reviewed = &want
		if _, err := apply(sources(nil, verifier), grant, route, preset); !errors.Is(err, ft.ErrReviewedPermission) {
			t.Fatalf("ordinary approval accepted a site permission: %v", err)
		}
		_, err := apply(sources(matching, verifier), grant, route, preset)
		if !errors.Is(err, ft.ErrReviewedPermission) {
			t.Fatalf("site permission replaced the verified one: %v", err)
		}
	})

	t.Run("substituted-projection-refused", func(t *testing.T) {
		changed := scope
		changed.Deployment = "deploy-8"
		projection, err := changed.Canonical()
		if err != nil {
			t.Fatalf("substitute is structurally invalid: %v", err)
		}
		_, err = apply(sources(&fi.ReviewedApproval{Projection: projection, Transfer: transferData}, verifier),
			grant, route, base)
		if !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatalf("substituted projection accepted: %v", err)
		}
	})

	t.Run("substituted-transfer-refused", func(t *testing.T) {
		mutated := bytes.Replace(transferData, []byte("report"), []byte("rep0rt"), 1)
		if bytes.Equal(mutated, transferData) {
			t.Fatal("fixture transfer has no report to substitute")
		}
		access, err := apply(sources(&fi.ReviewedApproval{Projection: data, Transfer: mutated}, verifier),
			grant, route, base)
		if err == nil || access.Reviewed != nil {
			t.Fatalf("substituted transfer accepted: %v (%+v)", err, access.Reviewed)
		}
	})

	t.Run("other-occurrence-refused", func(t *testing.T) {
		// Both projection and derivation name a different occurrence, so only
		// the transfer's own transcript can refuse it.
		other := scope
		other.Occurrence = strings.Repeat("d", 64)
		otherData, err := other.Canonical()
		if err != nil {
			t.Fatal(err)
		}
		v := verifier
		v.Derived = func(context.Context, ft.Key) ([]byte, error) { return otherData, nil }
		if _, err := apply(sources(&fi.ReviewedApproval{Projection: otherData, Transfer: transferData}, v),
			grant, route, base); !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatalf("transfer of another occurrence accepted: %v", err)
		}
	})

	t.Run("absent-verifier-refused", func(t *testing.T) {
		_, err := apply(sources(matching, fi.ReviewedScopeVerifier{}), grant, route, base)
		if !errors.Is(err, fi.ErrApprovalAbsent) {
			t.Fatalf("approval verified without sources: %v", err)
		}
	})

	t.Run("approval-error-propagated", func(t *testing.T) {
		refused := errors.New("approval source refused")
		s := fi.ReviewedSources{
			Approvals: func(context.Context, ft.Grant, fleet.Route) (*fi.ReviewedApproval, error) {
				return nil, refused
			},
			Scope: verifier, Transfers: tv,
		}
		if _, err := apply(s, grant, route, base); !errors.Is(err, refused) {
			t.Fatalf("approval error lost: %v", err)
		}
	})

	t.Run("site-checks-before-approval", func(t *testing.T) {
		// An empty local read fails the destination checks, so the approval
		// source is never consulted for this Site.
		asked := 0
		s := fi.ReviewedSources{
			Approvals: func(context.Context, ft.Grant, fleet.Route) (*fi.ReviewedApproval, error) {
				asked++
				return matching, nil
			},
			Scope: verifier, Transfers: tv,
		}
		site := fi.Site{
			Read: func(context.Context, string, fleet.Route) (fi.SiteWork, error) {
				return fi.SiteWork{}, nil
			},
			Reviewed: &s,
		}
		if _, err := site.Current(t.Context(), grant, route); err == nil || asked != 0 {
			t.Fatalf("approval consulted before destination checks (asked %d): %v", asked, err)
		}
	})
}
