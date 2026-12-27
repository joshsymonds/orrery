package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/guidance"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// guided does what starting the Shipper would do first.
func (y *yard) guided() *v1.ReleaseGuidance {
	y.t.Helper()
	y.edit("list", func(s *state) {
		if err := y.planGuidance(y.t.Context(), s, s.release("list-candidate")); err != nil {
			y.t.Fatal(err)
		}
	})
	return latestGuidance(y.released("list"))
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
	if g := y.guided(); len(g.Documents) != 1 || g.Documents[0].Source != guidance.Both {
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

// refreshes has the Shipper of guarded operations read the instructions again.
func (w *site) refreshes(op string, m *v1.GuidanceRefresh) error {
	w.t.Helper()
	m.Reason = "Main replaced the trigger"
	_, err := w.tool(shipper, op, &v1.ActRequest{Action: &v1.ActRequest_RefreshGuidance{RefreshGuidance: m}})
	if err == nil {
		w.settle()
	}
	return err
}

func (w *site) refreshed(op string, m *v1.GuidanceRefresh) {
	w.t.Helper()
	if err := w.refreshes(op, m); err != nil {
		w.t.Fatal(err)
	}
}

// triggered has a route found by an investigation: one trigger that deploys the
// API and migrates the database, and an unrelated service. Nobody permitted
// either, and then main replaced the trigger.
func triggered(t *testing.T) (*site, *v1.TransitionProposal) {
	t.Helper()
	w := newSite(t)
	w.set("api", "v1")
	w.set("main", "7")
	w.set("web", "v1")
	w.agree()
	w.owing("service:api", "database:main", "service:web")
	trigger := w.proposal("deploy", "service", "api", "deploy", "v1", "v2")
	migration := w.proposal("", "database", "main", "migrate", "7", "8")
	trigger.Apply.Args = append(trigger.Apply.Args, migration.Apply.Args...)
	trigger.Changes = append(trigger.Changes, migration.Changes...)
	w.shipping("propose", trigger)
	w.shipping("propose-web", w.proposal("web", "service", "web", "deploy", "v1", "v2"))
	if r := w.released("list"); len(r.Destinations) != 0 || !r.Discovery {
		t.Fatalf("the route is not one that was only discovered: %v", r)
	}
	w.main(map[string]string{guidance.Guide: "Dispatch to deploy.\n"})
	return w, trigger
}

func (w *site) permitAll() {
	w.t.Helper()
	w.permit("list", "all", &v1.ShippingInstruction{}, "deploy service *", "migrate database main")
	w.settle()
}

// Changed instructions that affect one resource hold the whole trigger, through
// the permission that it waited for, a restart and a repeated proposal. Other
// work goes on. Only the Shipper's decision ends the pause.
func TestReassessmentHoldsAGuardedTrigger(t *testing.T) {
	w, trigger := triggered(t)
	w.refreshed("pause", &v1.GuidanceRefresh{Reassess: []string{"database:main"}})
	w.permitAll()
	w.writes(1)
	w.has("web", "v2")
	w.in("list", "deploy", transitionWaiting, "instructions changed")
	receipt := proto.CloneOf(w.released("list").Attempts[0])

	// Whether a repeat is refused or harmless, it decides nothing.
	if _, err := w.ships("stale", trigger); err != nil && !strings.Contains(err.Error(), "frozen") {
		t.Fatal(err)
	}
	w.restart()
	w.settle()
	w.writes(1)
	w.has("api", "v1")
	if r := w.released("list"); !slices.Equal(r.Reassessing, []string{"database:main"}) {
		t.Fatalf("something but a decision ended the pause: %v", r.Reassessing)
	}
	refusedWith(t, w.refreshes("done", &v1.GuidanceRefresh{Reassess: []string{"service:web"}}), "confirmed receipt")
	refusedWith(t, w.refreshes("typo", &v1.GuidanceRefresh{Reassess: []string{"service:apy"}}), "nothing pending")
	refusedWith(t, w.refreshes("other", &v1.GuidanceRefresh{Resume: []string{"service:api"}}), "database:main")

	w.main(map[string]string{guidance.Guide: "Dispatch twice.\n"})
	refusedWith(t, w.refreshes("unread", &v1.GuidanceRefresh{Resume: []string{"database:main"}}), "changed again")
	w.refreshed("read", &v1.GuidanceRefresh{})
	w.writes(1)
	w.refreshed("resume", &v1.GuidanceRefresh{Resume: []string{"database:main"}})
	w.writes(2)
	w.has("api", "v2")
	w.has("main", "8")
	r := w.released("list")
	if last := latestGuidance(r); len(r.Reassessing) != 0 || !slices.Equal(last.Resume, []string{"database:main"}) ||
		last.Reason != "Main replaced the trigger" {
		t.Fatalf("the decision is not on record: %v", last)
	}
	if !proto.Equal(r.Attempts[0], receipt) && !proto.Equal(r.Attempts[len(r.Attempts)-1], receipt) {
		t.Fatalf("a completed effect changed: %v", r.Attempts)
	}
	if s := w.state("list"); len(s.Reviews) != 1 || len(s.Candidates) != 1 {
		t.Fatal("a prose change asked for another Review")
	}
}

// A replacement that the Shipper plans under the new instructions goes ahead,
// with its own permissions. The operation it replaces never runs.
func TestReassessmentReplacesAGuardedTrigger(t *testing.T) {
	w, _ := triggered(t)
	w.refreshed("pause", &v1.GuidanceRefresh{Reassess: []string{"service:api", "database:main"}})
	next := w.proposal("dispatch", "service", "api", "deploy", "v1", "v3")
	next.Replaces = []string{"deploy"}
	w.shipping("replace", next)
	w.in("list", "dispatch", transitionWaiting, "nobody has permitted to deploy service:api")
	w.permitAll()
	w.writes(2)
	w.has("api", "v3")
	w.has("main", "7")
	w.in("list", "deploy", transitionReplaced, "")
	if r := w.released("list"); !slices.Equal(r.Reassessing, []string{"database:main"}) {
		t.Fatalf("the replacement decided about more than it changes: %v", r.Reassessing)
	}
}

// The same holds for a resource that the release queue covers.
func TestReassessmentHoldsAQueuedResource(t *testing.T) {
	w := newSite(t)
	w.queued("api")
	w.placed = append(w.placed, "list")
	w.serves("list", map[string]string{"list": shippedList}, "api")
	w.settle()
	w.shipping("propose", w.proposal("deploy", "service", "api", "deploy", "v1", "v2"))
	w.refreshed("pause", &v1.GuidanceRefresh{Reassess: []string{"service:api"}})
	w.permitAll()
	w.writes(0)
	w.in("list", "deploy", transitionWaiting, "instructions changed")
	w.refreshed("resume", &v1.GuidanceRefresh{Resume: []string{"service:api"}})
	w.writes(1)
}

// A pause ends nothing else that holds an operation.
func TestResumeKeepsTheOtherChecks(t *testing.T) {
	w, _ := triggered(t)
	w.refreshed("pause", &v1.GuidanceRefresh{Reassess: []string{"service:api"}})
	w.permit("list", "stop", &v1.ShippingInstruction{Hold: true}, "deploy service api")
	w.refreshed("resume", &v1.GuidanceRefresh{Resume: []string{"service:api"}})
	w.in("list", "deploy", transitionWaiting, "nobody has permitted")
	w.permitAll()
	w.in("list", "deploy", transitionWaiting, "is held")
	w.has("api", "v1")
}

// A pause that lands after the operation was permitted, while its resources are
// read for the last time, still stops the command.
func TestReassessmentAfterThePermit(t *testing.T) {
	w, _ := triggered(t)
	w.permit("list", "all", &v1.ShippingInstruction{}, "deploy service *", "migrate database main")
	slow := filepath.Join(w.world, "api")
	if err := errors.Join(os.Remove(slow), syscall.Mkfifo(slow, 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := w.operate(t.Context(), w.state("list"), "list-candidate"); err != nil {
		t.Fatal(err)
	}
	// This returns when the command that reads the resource has opened it.
	reply, err := os.OpenFile(slow, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.tool(shipper, "pause", &v1.ActRequest{Action: &v1.ActRequest_RefreshGuidance{
		RefreshGuidance: &v1.GuidanceRefresh{Reason: "New trigger", Reassess: []string{"service:api"}},
	}}); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(slow); err != nil {
		t.Fatal(err)
	}
	w.set("api", "v1")
	if _, err = reply.WriteString("v1\n"); err != nil {
		t.Fatal(err)
	}
	if err = reply.Close(); err != nil {
		t.Fatal(err)
	}
	w.Wait()
	w.settle()
	w.in("list", "deploy", transitionWaiting, "instructions changed")
	w.has("api", "v1")
	w.has("web", "v2")
	if l := w.ledgerOf("list"); len(l.Find("deploy").Attempts) != 1 {
		t.Fatalf("the pause did not land between the permit and the dispatch: %+v", l.Find("deploy").Attempts)
	}
}

// Nobody but a Shipper ends a pause, so the owner hears of one that its Shipper
// left behind, even when that Shipper waits for the operation it paused.
func TestAbandonedReassessmentIsReported(t *testing.T) {
	w, _ := triggered(t)
	event := w.transition("list", "deploy").OperationId
	w.refreshed("pause", &v1.GuidanceRefresh{Reassess: []string{"service:api"}})
	w.awaits("wait", event)
	var open []*v1.ReleaseIncident
	for _, i := range w.state("list").Incidents {
		if i.Resolved == 0 && i.Destination == "service:api" {
			open = append(open, i)
		}
	}
	if len(open) != 1 || open[0].Condition != incidentUnresolved || action(t, open[0], "retry").GetRetry() == "" {
		t.Fatalf("nobody is told of the pause: %v", open)
	}
}

// A Release that is planned again keeps the pause, and its Shipper starts,
// because nobody else can end it.
func TestPausedReleaseGetsItsShipper(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	if _, err := y.refresh("pause", &v1.GuidanceRefresh{Reason: "New trigger", Reassess: y.paths("app")}); err != nil {
		t.Fatal(err)
	}
	y.edit("list", func(s *state) { s.withdraw(s.release("list-candidate")) })
	y.settle()
	r := y.released("list")
	if r == nil || r.Execution == "" || len(r.Reassessing) != 1 {
		t.Fatalf("the pause keeps away who could end it: %v", r)
	}
	y.publish("list")
	y.settle()
	y.holds("app", shippedList)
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
	d := y.guided().Documents[0]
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
	g := y.guided()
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

// A project that names no branch gets the current one at every refresh. The
// published branch moves while the local one stays where it was.
func TestRefreshFollowsThePublishedBranch(t *testing.T) {
	y := newYard(t)
	y.write(guidance.Guide, "Push to deploy.\n")
	y.agree()
	y.git("update-ref", "refs/remotes/origin/main", y.base)
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	y.settle()
	first := y.guided()
	y.git("update-ref", "refs/remotes/origin/main",
		y.commit(y.base, map[string]string{guidance.Guide: "Dispatch to deploy.\n"}))
	got, err := y.refresh("again", &v1.GuidanceRefresh{Reason: "Main moved"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Main == first.Main || len(got.Documents) != 1 ||
		got.Documents[0].Effective.Digest == first.Documents[0].Effective.Digest {
		t.Fatalf("the refresh read the old branch again: %v, after %v", got, first)
	}
}

func TestGuidanceReadsLinkedTextsOnDemand(t *testing.T) {
	y := newYard(t)
	y.write(guidance.Guide, "[one](../one.md) [two](../two.md)")
	y.write("one.md", strings.Repeat("a", 40<<10))
	y.write("two.md", strings.Repeat("b", 40<<10))
	y.singleton(shippedList, "app")
	y.guided()
	index := y.reads("list-candidate")
	guide, err := readGuide(
		t.Context(),
		&v1.GuideRequest{Repository: y.state("list").agreement().Repository, Revision: index.Shipped},
	)
	if err != nil {
		t.Fatal(err)
	}
	if d := guide.Guidance.Documents[2]; d.Effective.GetBlob() == "" || d.Effective.GetText() != "" {
		t.Fatal("the guide preview must keep the linked source without opening all the texts")
	}
	bytes := 0
	for _, d := range index.Documents {
		bytes += len(d.Effective.GetText())
	}
	if len(index.Documents) != 3 || bytes > 64<<10 {
		t.Fatalf("default selection returned %d documents with %d text bytes", len(index.Documents), bytes)
	}
	if got := y.reads(
		"list-candidate/two.md",
	); len(got.Documents) != 1 ||
		got.Documents[0].Effective.GetText() != strings.Repeat("b", 40<<10) {
		t.Fatal("the linked document was not retrievable")
	}
	if got := y.reads("list-candidate/" + index.Id + "/two.md"); len(got.Documents) != 1 ||
		got.Documents[0].Effective.GetText() != strings.Repeat("b", 40<<10) {
		t.Fatal("the selection lost its linked document")
	}
}
