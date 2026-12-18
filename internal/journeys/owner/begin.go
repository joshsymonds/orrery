// Package owner drives the registered synthetic owner's side of a private delivery.
package owner

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/device"
)

// The scripted owner agrees to omit discovery for the tiny demonstration
// project. This decision cannot silently accept additional open questions.
func decision(r *v1.DeliveryRecord) (*v1.DeliveryDecideRequest, error) {
	if r.GetContract() == "" || r.GetVersion() == 0 || r.GetAcceptedPlan() != 0 || r.GetPendingSeq() != 0 ||
		r.GetPlan().GetRevision() == 0 || len(r.GetPlan().GetChanges()) == 0 {
		return nil, errors.New("no fresh agreement and plan")
	}
	if err := unstarted(r); err != nil {
		return nil, err
	}
	req := &v1.DeliveryDecideRequest{
		Contract: r.GetContract(),
		Version:  r.GetVersion(),
		Plan:     r.GetPlan().GetRevision(),
		Action:   "begin",
		Quote:    "Build the private greeting as proposed.",
		Reason:   "The greeting has one executable acceptance test.",
	}
	for _, item := range r.GetOpenItems() {
		if item.GetKind() != "discovery" || item.GetRef() != "discovery" || len(req.Accepting) != 0 {
			return nil, errors.New("unexpected open item")
		}
		req.Accepting = []string{item.GetRef()}
	}
	return req, nil
}

// Read fetches current authority over the same public API as the owner.
func Read(ctx context.Context, client *device.Client, design string) (*v1.DeliveryRecord, error) {
	res, err := client.Delivery.Get(ctx, connect.NewRequest(&v1.DeliveryGetRequest{Design: design}))
	if err != nil {
		return nil, fmt.Errorf("read owner proposal: %w", err)
	}
	if res.Msg.GetRecord().GetDesign() != design {
		return nil, errors.New("misdirected delivery record")
	}
	return res.Msg.GetRecord(), nil
}

func unchanged(before, after *v1.DeliveryRecord) bool {
	return before.GetAcceptedPlan() == 0 && proto.Equal(before, after)
}

// Begin demonstrates refusal and absence of partial work before the one
// authorized request. The unregistered device uses the same login and body.
func Begin(ctx context.Context, client *device.Client, url string, r *v1.DeliveryRecord, rec journeys.Recorder) error {
	req, err := decision(r)
	if err != nil {
		return err
	}
	stranger, err := device.New(url, "unregistered-device")
	if err != nil {
		return fmt.Errorf("create unregistered control: %w", err)
	}
	defer stranger.Close()
	stale := proto.CloneOf(req)
	stale.Plan--
	for _, tc := range []struct {
		name   string
		device *device.Client
		body   *v1.DeliveryDecideRequest
		code   connect.Code
	}{
		{"unregistered", stranger, proto.CloneOf(req), connect.CodeUnauthenticated},
		{"stale", client, stale, connect.CodeAborted},
	} {
		_, refusal := tc.device.Delivery.Decide(ctx, connect.NewRequest(tc.body))
		if connect.CodeOf(refusal) != tc.code {
			return fmt.Errorf("missing expected owner refusal %s %s", tc.name, connect.CodeOf(refusal))
		}
		after, readErr := Read(ctx, client, r.GetDesign())
		if readErr != nil || !unchanged(r, after) {
			return errors.New("cannot confirm unchanged proposal after refusal")
		}
		rec.Emit(journeys.Event{Kind: journeys.Protocol, Source: "owner", Name: tc.name, Outcome: tc.code.String()})
	}
	answer, err := client.Delivery.Decide(ctx, connect.NewRequest(req))
	if err != nil {
		return fmt.Errorf("begin exact pair: %w", err)
	}
	accepted := answer.Msg.GetRecord()
	if accepted.GetContract() != req.GetContract() || accepted.GetOwnerVersion() != req.GetVersion() ||
		accepted.GetAcceptedPlan() != req.GetPlan() {
		return errors.New("wrong accepted pair")
	}
	rec.Emit(journeys.Event{Kind: journeys.Protocol, Source: "owner", Name: "begin", Outcome: "accepted"})
	return nil
}

// The Plan assigns future authority before Begin. Execution is separate.
func unstarted(r *v1.DeliveryRecord) error {
	for _, c := range r.GetPlan().GetChanges() {
		if c.GetAuthorizedPlan() != r.GetPlan().GetRevision() || c.GetAuthorizedVersion() != r.GetVersion() ||
			c.GetPhase() != "" ||
			c.GetReleasedRevision() != "" {
			return errors.New("change is mismatched or already started")
		}
	}
	return nil
}
