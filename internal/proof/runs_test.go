package proof

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestProofRunInterfaces(t *testing.T) {
	ctx := t.Context()
	receiver := func() *v1.ProofRecord_Consumer {
		return &v1.ProofRecord_Consumer{
			Scope: &v1.ProofRecord_Scope{Repository: "repo", Change: "one", Candidate: "tip"},
			Slot:  proto.Uint32(0),
		}
	}
	t.Run("scoped_identity", func(t *testing.T) {
		primary, err := RunConsumerKey(receiver())
		if err != nil || primary == "" {
			t.Fatalf("primary: %q %v", primary, err)
		}
		for _, edit := range []func(*v1.ProofRecord_Consumer){
			func(c *v1.ProofRecord_Consumer) { c.Slot = nil },
			func(c *v1.ProofRecord_Consumer) { c.Scope.Change = "" },
			func(c *v1.ProofRecord_Consumer) { c.Scope.Repository = "" },
			func(c *v1.ProofRecord_Consumer) { c.Scope = nil },
		} {
			c := receiver()
			edit(c)
			if _, err := RunConsumerKey(c); !errors.Is(err, ErrInvalid) {
				t.Fatalf("accepted incomplete consumer %v", c)
			}
		}
		extra, other := receiver(), receiver()
		extra.Slot = proto.Uint32(1)
		other.Scope.Candidate = "different"
		for _, c := range []*v1.ProofRecord_Consumer{extra, other} {
			if key, err := RunConsumerKey(c); err != nil || key == primary {
				t.Fatalf("lost identity %v: %v", c, err)
			}
		}
	})
	t.Run("unresolved_inputs", func(t *testing.T) {
		auth := RunAuthority{Isolation: "project"}
		r := ResolvedInputs{
			InputRequest: InputRequest{Receiver: receiver(), Requested: &v1.ProofRecord_Manifest{Digest: "wanted"}},
		}
		if _, err := r.Key(auth); !errors.Is(err, ErrUnavailable) {
			t.Fatal("requested digest substituted for actual")
		}
		r.Actual = &v1.ProofRecord_Manifest{Digest: "verified"}
		r.Unknowns = []string{"external service"}
		if _, err := r.Key(auth); !errors.Is(err, ErrUnavailable) {
			t.Fatal("unknown input treated as equivalent")
		}
		r.Unknowns = nil
		if key, err := r.Key(auth); err != nil || key != (EquivalenceKey{Isolation: "project", Digest: "verified"}) {
			t.Fatalf("key %v %v", key, err)
		}
		auth.Fresh = true
		if _, err := r.Key(auth); !errors.Is(err, ErrInvalid) {
			t.Fatal("missing freshness fence")
		}
		auth.FreshnessID = "invocation"
		if key, err := r.Key(auth); err != nil || key.FreshnessID != auth.FreshnessID {
			t.Fatalf("fresh key %v %v", key, err)
		}
	})
	t.Run("controlled_response", func(t *testing.T) {
		request := &Record{
			Id:      "request",
			Version: Version,
			Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
				Receiver:  receiver(),
				Operation: &v1.ProofRecord_Request_Recovery{Recovery: &v1.ProofRecord_Recovery{AttemptId: "source"}},
			}},
		}
		var model Responder = RespondFunc(func(_ context.Context, j Judgment) (*Record, error) {
			if j.Request.GetRequest().GetRecovery().GetAttemptId() != j.Citations[0].Id {
				return nil, ErrInvalid
			}
			return &Record{
				Version:       Version,
				Reason:        "interrupted",
				Uncertainties: []string{"coverage"},
				Payload: &v1.ProofRecord_Decision_{Decision: &v1.ProofRecord_Decision{
					RequestRecordId: j.Request.Id,
					Operation: &v1.ProofRecord_Decision_Recovery{
						Recovery: &v1.ProofRecord_RecoveryDecision{PriorAttemptId: j.Citations[0].Id},
					},
				}},
			}, nil
		})
		d, err := model.Decide(ctx, Judgment{Request: request, Citations: []*Record{{Id: "source"}}})
		if err != nil || d.GetDecision().GetRequestRecordId() != request.Id ||
			d.GetDecision().GetRecovery().GetPriorAttemptId() != "source" ||
			d.Reason == "" ||
			len(d.Uncertainties) != 1 {
			t.Fatalf("decision %v %v", d, err)
		}
	})
	t.Run("application_check_unavailable", func(t *testing.T) {
		var service ApplicationService = UnavailableRuns{}
		auth := RunAuthority{Isolation: "project"}
		auth.Access.Principal.ID = "session"
		if err := service.Check(ctx, auth, "session", "applied", receiver()); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected unavailable without credit, got %v", err)
		}
	})
	t.Run("unavailable", func(t *testing.T) {
		off := UnavailableRuns{}
		auth, event, work := RunAuthority{}, RunEvent{}, RunWork{}
		check := func(err error) {
			t.Helper()
			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("unexpected %v", err)
			}
		}
		_, err := off.Resolve(ctx, auth, InputRequest{})
		check(err)
		_, err = off.Offer(ctx, auth, nil)
		check(err)
		check(off.Detach(ctx, auth, Fence{}, nil))
		check(off.Resume(ctx, auth))
		_, err = off.ReserveOrJoin(ctx, event, MemberSet{})
		check(err)
		check(off.Start(ctx, event, nil))
		check(off.Retain(ctx, event, "", nil))
		check(off.Complete(ctx, event, nil))
		check(off.DetachConsumer(ctx, event, nil))
		_, err = off.Recoverable(ctx, auth)
		check(err)
		_, err = off.Recover(ctx, event, nil)
		check(err)
		_, err = off.Launch(ctx, auth, work)
		check(err)
		_, err = off.Observe(ctx, auth, work, func(*Record) error { t.Fatal("unexpected output"); return nil })
		check(err)
		_, err = off.Decide(ctx, Judgment{})
		check(err)
		_, err = RespondFunc(nil).Decide(ctx, Judgment{})
		check(err)
		result, receipt, err := off.Apply(ctx, auth, Application{})
		check(err)
		if result != nil || receipt != (Receipt{}) {
			t.Fatal("unexpected credit")
		}
	})
}
