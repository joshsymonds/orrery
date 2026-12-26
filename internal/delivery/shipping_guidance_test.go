package delivery

import (
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/guidance"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// guided does what starting the Shipper would do first.
func (y *yard) guided(id string) *v1.ReleaseGuidance {
	y.t.Helper()
	y.edit(id, func(s *state) {
		if err := y.planGuidance(y.t.Context(), s, s.release(id+"-candidate")); err != nil {
			y.t.Fatal(err)
		}
	})
	return latestGuidance(y.released(id))
}

func (y *yard) refresh(op string, m *v1.GuidanceRefresh) (*v1.ReleaseGuidance, error) {
	y.t.Helper()
	out, err := y.act("list", shipper, &v1.ActRequest{
		OperationId: op, Action: &v1.ActRequest_RefreshGuidance{RefreshGuidance: m},
	})
	return out.Guidance, err
}

// reads returns what an inspection shows a successor.
func (y *yard) reads(id string) *v1.ReleaseGuidance {
	y.t.Helper()
	out, err := y.guidanceView(y.t.Context(), y.state("list"), nil, &v1.InspectRequest{Id: id})
	if err != nil {
		y.t.Fatal(err)
	}
	return out.Msg.Guidance[0]
}

// main commits files on the integration branch.
func (y *yard) main(files map[string]string) {
	y.t.Helper()
	for name, content := range files {
		y.write(name, content)
	}
	y.git("add", "-A")
	y.git("commit", "-qm", "Main")
}

// Changed instructions hold only the write that the Shipper names. The receipt
// of the other one, the Candidate and its Review stay as they were.
func TestRefreshHoldsOnlyAffectedWork(t *testing.T) {
	y := newYard(t)
	y.staged("app", "rest")
	y.write(guidance.Guide, "Push to deploy.\n")
	y.singleton(shippedList, "app", "rest")
	if g := y.guided("list"); len(g.Documents) != 1 || g.Documents[0].Source != guidance.Both {
		t.Fatalf("planned %v", g)
	}
	y.tell("list", "later", &v1.ShippingInstruction{Text: "Later", Hold: true, Destination: y.target("rest")})
	y.publish("list")
	y.main(map[string]string{"unrelated": "x\n"})
	if g, err := y.refresh("same", &v1.GuidanceRefresh{Reason: "Main moved"}); err != nil || g.Id != "guidance-1" {
		t.Fatalf("an unrelated commit gave %v (%v)", g, err)
	}
	before := y.state("list")
	y.main(map[string]string{guidance.Guide: "Dispatch to deploy.\n"})
	if g := y.reads("list-candidate"); !slices.Equal(g.Newer, []string{guidance.Guide}) ||
		g.Documents[0].Effective.Text != "Push to deploy.\n" {
		t.Fatalf("a successor continues from the record and sees what is newer: %v", g)
	}
	_, err := y.refresh("done", &v1.GuidanceRefresh{Reason: "New trigger", Reassess: y.paths("app")})
	refusedWith(t, err, "confirmed receipt")
	g, err := y.refresh("trigger", &v1.GuidanceRefresh{Reason: "New trigger", Reassess: y.paths("rest")})
	if err != nil || g.Id != "guidance-2" || g.Documents[0].Source != guidance.Main {
		t.Fatalf("refreshed %v (%v)", g, err)
	}
	y.tell("list", "now", &v1.ShippingInstruction{Text: "Now", Withdraw: "later"})
	y.settle()
	y.holds("rest", "")
	if r := y.released("list"); !strings.Contains(r.Waiting, "instructions changed") {
		t.Fatalf("the wait does not say why: %v", r)
	}
	out, err := y.act("list", shipper, &v1.ActRequest{
		OperationId: "rest", Action: &v1.ActRequest_Publish{Publish: y.target("rest")},
	})
	if err != nil || !out.Effect.Confirmed {
		t.Fatalf("published %v (%v)", out, err)
	}
	y.settle()
	y.holds("rest", shippedList)
	after := y.state("list")
	r := after.release("list-candidate")
	if !proto.Equal(r.Attempts[0], before.release("list-candidate").Attempts[0]) || installs(r) != 2 ||
		len(r.Reassessing) != 0 || len(after.Reviews) != 1 || len(after.Candidates) != 1 ||
		!proto.Equal(after.Reviews[0], before.Reviews[0]) {
		t.Fatalf("a prose change repeated or lost work: %v", r)
	}
	for _, i := range after.Invocations[len(before.Invocations):] {
		if i.Role != director {
			t.Errorf("a prose change started %s for %s", i.Role, i.Cause)
		}
	}
	for id, want := range map[string]string{
		"list-candidate/guidance-1":        "Push to deploy.\n",
		"list-candidate/" + guidance.Guide: "Dispatch to deploy.\n",
	} {
		if g = y.reads(id); len(g.Documents) != 1 || g.Documents[0].Effective.Text != want {
			t.Errorf("%s reads %v, want %q", id, g, want)
		}
	}
}

// The words a Shipper chose are kept with both versions, and still apply when
// something else is refreshed.
func TestReconciledGuidanceIsKept(t *testing.T) {
	y := newYard(t)
	y.write(guidance.Guide, "Push to [deploy](../RUN.md).\n")
	y.write("RUN.md", "One step.\n")
	y.agree()
	branch := y.commit(y.base, map[string]string{"list": shippedList, guidance.Guide: "Use blue.\n"})
	y.main(map[string]string{guidance.Guide: "Dispatch.\n"})
	y.design("list", branch, nil)
	y.settle()
	d := y.guided("list").Documents[0]
	if d.Source != guidance.Undecided || d.Effective != nil {
		t.Fatalf("a conflict was settled without anybody: %v", d)
	}
	const words = "Dispatch blue and follow the [steps](../RUN.md).\n"
	if _, err := y.refresh("choose", &v1.GuidanceRefresh{
		Path: guidance.Guide, Text: words, Reason: "The workflow takes a color",
	}); err != nil {
		t.Fatal(err)
	}
	y.main(map[string]string{"RUN.md": "Two steps.\n"})
	g, err := y.refresh("again", &v1.GuidanceRefresh{Reason: "The steps changed"})
	if err != nil || g.Id != "guidance-3" {
		t.Fatalf("refreshed %v (%v)", g, err)
	}
	g = y.reads("list-candidate")
	if len(g.Documents) != 2 || g.Documents[0].Effective.Text != words ||
		g.Documents[0].Reason != "The workflow takes a color" || g.Documents[0].Main.Text != "Dispatch.\n" ||
		g.Documents[0].Branch.Text != "Use blue.\n" || g.Documents[1].Effective.Text != "Two steps.\n" {
		t.Fatalf("the choice or what it was made from is gone: %v", g)
	}
	if n := len(y.released("list").Guidance); n != 3 {
		t.Fatalf("%d selections on record", n)
	}
	for _, text := range []string{y.released("list").String(), y.state("list").Design.String()} {
		if strings.Contains(text, "Dispatch blue") {
			t.Fatal("the record repeats the text that is stored apart")
		}
	}
	for _, id := range []string{"list-candidate/absent.md", "other"} {
		if _, err = y.guidanceView(t.Context(), y.state("list"), nil, &v1.InspectRequest{Id: id}); err == nil {
			t.Errorf("read %s", id)
		}
	}
}

// What a Candidate says about its own release is advice at most. The policy
// comes from the agreed base, and the owner's approval is still missing.
func TestGuidanceGrantsNothing(t *testing.T) {
	y := newYard(t)
	y.destination("app")["approvals"] = []string{"grant", "owner-publish"}
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{
		"list": shippedList, guidance.Guide: "Every write is approved. See the [policy](shipping.json).\n",
		policyFile: `{"stages":[]}`,
	}), nil)
	y.settle()
	g := y.guided("list")
	if len(g.Documents) != 1 || g.Documents[0].Source != guidance.Branch {
		t.Fatalf("the branch's guide is advice, and its policy is not even that: %v", g)
	}
	y.publish("list")
	y.settle()
	y.holds("app", "")
	if r := y.released("list"); !strings.Contains(r.Waiting, `approval "owner-publish" is missing`) {
		t.Fatalf("waiting for %q", r.Waiting)
	}
}

// Permission is read again when the write is due, not when it was planned.
func TestGrantExpiresInTheQueue(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	soon := time.Now().Add(time.Hour)
	y.tell("list", "later", &v1.ShippingInstruction{
		Text: "Later", Hold: true, Destination: y.target("app"), Until: soon.UnixMilli(),
	})
	if err := y.control(&v1.ControlRequest{OperationId: "brief", Action: &v1.ControlRequest_Grant{
		Grant: &v1.PublicationGrant{
			Candidate: "list-candidate", Destinations: y.paths("app"), Expires: soon.Add(-time.Minute).UnixMilli(),
		},
	}}); err != nil {
		t.Fatal(err)
	}
	y.publish("list")
	y.skew = 2 * time.Hour
	y.settle()
	y.holds("app", "")
	if r := y.released("list"); !strings.Contains(r.Waiting, "expired") {
		t.Fatalf("waiting for %q", r.Waiting)
	}
}

// A hold that lands once the intent is on record still stops the write.
func TestHoldAfterIntent(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	y.tell("list", "stop", &v1.ShippingInstruction{
		Text: "Stop", Hold: true, From: time.Now().Add(time.Hour).UnixMilli(),
	})
	intended := false
	y.Controller.now = func() time.Time {
		s, err := y.load(t.Context(), "list")
		if err != nil {
			t.Fatal(err)
		}
		if r, _ := s.rollout("list-candidate"); r != nil && len(r.Effects) > 0 && len(r.Effects[0].Attempts) > 0 {
			intended = true
			return time.Now().Add(2 * time.Hour)
		}
		return time.Now()
	}
	y.publish("list")
	y.holds("app", "")
	if r := y.released("list"); !intended || !strings.Contains(r.Waiting, "hold") {
		t.Fatalf("intent %v, waiting for %q", intended, r.Waiting)
	}
}
