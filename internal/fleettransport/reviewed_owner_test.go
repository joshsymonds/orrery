package fleettransport

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// reviewedOwnerCase is one reviewed attempt as the destination owner sees it:
// the Site's current access and the journal-backed intent, both mutable so a
// substitution can be presented to the real DestinationAuthority.
type reviewedOwnerCase struct {
	p        *paperRun
	auth     *DestinationAuthority
	binding  *ReviewedBinding
	perm     ReviewedPermission
	access   Access
	intent   Intent
	ordinary Intent
	fence    *wire.Fence
}

// Current is the Site answer. The test owns it; the authority only reads it.
func (c *reviewedOwnerCase) Current(context.Context, Grant, fleet.Route) (Access, error) {
	return c.access, nil
}

// admit presents one frame carrying the fence to the actual owner authority.
func (c *reviewedOwnerCase) admit() error {
	_, err := c.auth.Authorize(c.p.t.Context(), ownerInspect(c.fence))
	return err
}

// newReviewedOwnerCase builds an ordinary plan and then the reviewed plan that
// its own code tree and grant approve, with the approved binding and permission
// derived from the build rather than from the owner under test.
func newReviewedOwnerCase(t *testing.T, kit paperKit) *reviewedOwnerCase {
	t.Helper()
	ctx := t.Context()
	p := kit.start(t)
	ordinary, blobs, err := p.controller.cfg.Builder.Build(ctx, p.exec, p.access)
	p.check(err)
	p.check(blobs.Close())
	grant := p.exec.Grant
	source, err := reviewedSourceOf(ordinary.Manifest)
	p.check(err)
	var outputs []ReviewedOutput
	for i, out := range ordinary.Manifest.GetOutputs().GetOutputs() {
		outputs = append(outputs, ReviewedOutput{
			Path:     out.GetPath(),
			Required: out.GetRequired(),
			Delivery: out.GetDelivery(),
			Private:  fmt.Sprintf("members/out-%d", i),
			MaxBytes: 4096,
		})
	}
	tool := p.access.Policy.Tool
	binding := &ReviewedBinding{
		Version:    ReviewedVersion,
		Source:     source,
		Candidate:  strings.Repeat("4", 40),
		Proof:      3,
		Deployment: "deploy-7",
		Reporter:   strings.Repeat("c", 64),
		Selection:  strings.Repeat("e", 64),
		Request: ReviewedRequest{
			RequestID: grant.Request.GetRequestId(),
			AttemptID: grant.Attempt.GetRecordId(),
			Message:   proto.Clone(grant.Request).(*fleetv1.FleetRequest),
			Recipe:    reviewedRecipe(),
		},
		Tool:    ReviewedTool{Entry: tool.Entry, LockSHA256: tool.LockSHA256, ClosureSHA256: tool.ClosureSHA256},
		Outputs: outputs,
	}
	perm := reviewedPermissionOf(t, binding)
	exec := p.exec
	exec.Reviewed = binding
	access := p.access
	access.Reviewed = &perm
	access.Policy.Reviewed = binding
	access.Policy.ReviewedPermission = &perm
	plan, blobs, err := p.controller.cfg.Builder.Build(ctx, exec, access)
	p.check(err)
	p.check(blobs.Close())
	c := &reviewedOwnerCase{
		p:        p,
		binding:  binding,
		perm:     perm,
		access:   access,
		intent:   Intent{Plan: plan, Binding: exec.Binding, Route: exec.Route, Grant: exec.Grant},
		ordinary: Intent{Plan: ordinary, Binding: exec.Binding, Route: exec.Route, Grant: exec.Grant},
		fence:    plan.Fence,
	}
	c.auth = &DestinationAuthority{
		Clock:   p.destination.Clock,
		Site:    c,
		Journal: p.Store,
		Sample:  p.Identify,
		Lookup:  func(context.Context, Key) (Intent, error) { return c.intent, nil },
	}
	return c
}

// substituted returns a copy of the approved binding with one fact replaced.
func substituted(b *ReviewedBinding, change func(*ReviewedBinding)) *ReviewedBinding {
	next := *b
	next.Source.Files = slices.Clone(b.Source.Files)
	next.Outputs = slices.Clone(b.Outputs)
	change(&next)
	return &next
}

func TestFleetR9_ReviewedOwnerAdmission(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)

	t.Run("approved-admitted-on-every-frame", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		if err := c.admit(); err != nil {
			t.Fatalf("approved reviewed attempt refused by owner: %v", err)
		}
		if err := c.admit(); err != nil {
			t.Fatalf("approved reviewed attempt refused on reconnect: %v", err)
		}
	})

	t.Run("ordinary-still-admitted", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		c.intent, c.fence = c.ordinary, c.ordinary.Plan.Fence
		c.access.Reviewed, c.access.Policy.Reviewed, c.access.Policy.ReviewedPermission = nil, nil, nil
		if err := c.admit(); err != nil {
			t.Fatalf("ordinary attempt refused by owner: %v", err)
		}
	})

	t.Run("descriptor-with-permission-alone-refused", func(t *testing.T) {
		// The descriptor and the Site's permission both match, but no approved
		// binding reaches the owner: that is never reviewed execution.
		c := newReviewedOwnerCase(t, kit)
		c.access.Policy.Reviewed, c.access.Policy.ReviewedPermission = nil, nil
		if err := c.admit(); err == nil {
			t.Fatal("descriptor with only a permission was admitted")
		}
	})

	t.Run("policy-permission-alone-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		c.access.Reviewed, c.access.Policy.Reviewed = nil, nil
		if err := c.admit(); err == nil {
			t.Fatal("policy permission without the approved binding was admitted")
		}
	})

	t.Run("binding-without-current-permission-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		c.access.Reviewed = nil
		if err := c.admit(); err == nil {
			t.Fatal("binding without the Site's current permission was admitted")
		}
	})

	t.Run("permission-for-other-attempt-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		other := c.perm
		other.Attempt = "other-attempt"
		c.access.Reviewed, c.access.Policy.ReviewedPermission = &other, &other
		if err := c.admit(); err == nil {
			t.Fatal("permission for another attempt was admitted")
		}
	})

	t.Run("fence-attempt-substituted-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		fence := proto.CloneOf(c.intent.Plan.Fence)
		fence.AttemptId = "other-attempt"
		c.intent.Plan.Fence, c.fence = fence, fence
		if err := c.admit(); err == nil {
			t.Fatal("fence naming another attempt was admitted")
		}
	})

	t.Run("grant-request-substituted-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		request := proto.CloneOf(c.intent.Grant.Request)
		request.Argv = append(slices.Clone(request.Argv), "substituted")
		c.intent.Grant.Request = request
		if err := c.admit(); err == nil {
			t.Fatal("grant with a different request was admitted")
		}
	})

	t.Run("source-substituted-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		c.access.Policy.Reviewed = substituted(c.binding, func(b *ReviewedBinding) {
			b.Source.Files[0].SHA256 = strings.Repeat("9", 64)
		})
		if err := c.admit(); err == nil {
			t.Fatal("source other than the transferred tree was admitted")
		}
	})

	t.Run("tool-substituted-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		c.access.Policy.Reviewed = substituted(c.binding, func(b *ReviewedBinding) {
			b.Tool.ClosureSHA256 = strings.Repeat("8", 64)
		})
		if err := c.admit(); err == nil {
			t.Fatal("tool other than the approved closure was admitted")
		}
	})

	t.Run("output-substituted-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		c.access.Policy.Reviewed = substituted(c.binding, func(b *ReviewedBinding) {
			b.Outputs[0].MaxBytes++
		})
		if err := c.admit(); err == nil {
			t.Fatal("output bound other than the approved bound was admitted")
		}
	})

	t.Run("route-substituted-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		c.intent.Route.Name = "substituted-route"
		if err := c.admit(); err == nil {
			t.Fatal("route other than the grant's route was admitted")
		}
	})

	t.Run("revoked-on-reconnect-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		if err := c.admit(); err != nil {
			t.Fatalf("approved reviewed attempt refused by owner: %v", err)
		}
		c.access.Reviewed, c.access.Policy.ReviewedPermission = nil, nil
		if err := c.admit(); err == nil {
			t.Fatal("reconnect after the permission was withdrawn was admitted")
		}
	})
}
