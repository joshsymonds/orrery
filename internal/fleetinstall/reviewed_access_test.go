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

// fixedReviewedSite stands in for the production destination Site. It answers
// one fixed Access and counts calls, so a test can prove the wrapper consulted it.
type fixedReviewedSite struct {
	access ft.Access
	calls  int
}

func (s *fixedReviewedSite) Current(context.Context, ft.Grant, fleet.Route) (ft.Access, error) {
	s.calls++
	return s.access, nil
}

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
	authority := func(site *fixedReviewedSite, approved *fi.ReviewedApproval, v fi.ReviewedScopeVerifier) fi.ReviewedAuthority {
		return fi.ReviewedAuthority{
			Site: site,
			Approvals: func(context.Context, ft.Grant, fleet.Route) (*fi.ReviewedApproval, error) {
				return approved, nil
			},
			Scope:     v,
			Transfers: tv,
		}
	}
	matching := &fi.ReviewedApproval{Projection: data, Transfer: transferData}

	t.Run("matching-proof", func(t *testing.T) {
		site := &fixedReviewedSite{access: base}
		access, err := authority(site, matching, verifier).Current(t.Context(), grant, route)
		if err != nil {
			t.Fatalf("matching approval refused: %v", err)
		}
		if access.Reviewed == nil || *access.Reviewed != want {
			t.Fatalf("permission %+v, want %+v", access.Reviewed, want)
		}
		if access.ReleaseCommit != base.ReleaseCommit || site.calls != 1 {
			t.Fatalf("site access not preserved (calls %d): %+v", site.calls, access)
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
			site := &fixedReviewedSite{access: c.access}
			access, err := authority(site, matching, verifier).Current(t.Context(), c.grant, c.route)
			if !errors.Is(err, fi.ErrApprovalStale) || access.Reviewed != nil {
				t.Fatalf("%s accepted: %v (%+v)", c.name, err, access.Reviewed)
			}
		}
	})

	t.Run("ordinary-unchanged", func(t *testing.T) {
		site := &fixedReviewedSite{access: base}
		access, err := authority(site, nil, verifier).Current(t.Context(), grant, route)
		if err != nil {
			t.Fatalf("ordinary work refused: %v", err)
		}
		if access.Reviewed != nil || access.ReleaseCommit != base.ReleaseCommit {
			t.Fatalf("ordinary access changed: %+v", access)
		}
	})

	t.Run("site-cannot-supply-permission", func(t *testing.T) {
		preset := base
		preset.Reviewed = &want
		if _, err := authority(&fixedReviewedSite{access: preset}, nil, verifier).
			Current(t.Context(), grant, route); !errors.Is(err, ft.ErrReviewedPermission) {
			t.Fatalf("ordinary approval accepted a site permission: %v", err)
		}
		if _, err := authority(&fixedReviewedSite{access: preset}, matching, verifier).
			Current(t.Context(), grant, route); !errors.Is(err, ft.ErrReviewedPermission) {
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
		_, err = authority(&fixedReviewedSite{access: base},
			&fi.ReviewedApproval{Projection: projection, Transfer: transferData}, verifier).
			Current(t.Context(), grant, route)
		if !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatalf("substituted projection accepted: %v", err)
		}
	})

	t.Run("substituted-transfer-refused", func(t *testing.T) {
		mutated := bytes.Replace(transferData, []byte("report"), []byte("rep0rt"), 1)
		if bytes.Equal(mutated, transferData) {
			t.Fatal("fixture transfer has no report to substitute")
		}
		access, err := authority(&fixedReviewedSite{access: base},
			&fi.ReviewedApproval{Projection: data, Transfer: mutated}, verifier).
			Current(t.Context(), grant, route)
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
		if _, err := authority(&fixedReviewedSite{access: base},
			&fi.ReviewedApproval{Projection: otherData, Transfer: transferData}, v).
			Current(t.Context(), grant, route); !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatalf("transfer of another occurrence accepted: %v", err)
		}
	})

	t.Run("absent-verifier-refused", func(t *testing.T) {
		if _, err := authority(&fixedReviewedSite{access: base}, matching, fi.ReviewedScopeVerifier{}).
			Current(t.Context(), grant, route); !errors.Is(err, fi.ErrApprovalAbsent) {
			t.Fatalf("approval verified without sources: %v", err)
		}
	})

	t.Run("approval-error-propagated", func(t *testing.T) {
		refused := errors.New("approval source refused")
		auth := fi.ReviewedAuthority{
			Site: &fixedReviewedSite{access: base},
			Approvals: func(context.Context, ft.Grant, fleet.Route) (*fi.ReviewedApproval, error) {
				return nil, refused
			},
			Scope: verifier, Transfers: tv,
		}
		if _, err := auth.Current(t.Context(), grant, route); !errors.Is(err, refused) {
			t.Fatalf("approval error lost: %v", err)
		}
	})
}
