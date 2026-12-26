package delivery

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/assurance"
	"github.com/joshsymonds/orrery/internal/delivery/brief"
	"github.com/joshsymonds/orrery/internal/delivery/capture"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// These journeys use disposable files as a production environment. A script
// plays the Shipper: it reads real command results and records what they show.
// They establish what the records allow and keep, not how well a model judges.

const (
	releaseID = "list-candidate"
	shortSpan = 10 * time.Minute
)

func (y *yard) shipper() *v1.Invocation {
	y.t.Helper()
	for _, i := range slices.Backward(y.state("list").Invocations) {
		if i.Role == shipper {
			return i
		}
	}
	y.t.Fatal("no Shipper was started")
	return nil
}

// probe runs a command and records its result as a Shipper's capture does.
func (y *yard) probe(id string, argv ...string) int32 {
	y.t.Helper()
	result, err := capture.Run(y.t.Context(), y.dir, argv)
	if err != nil {
		y.t.Fatal(err)
	}
	actor := y.shipper().Id
	y.edit("list", func(s *state) {
		y.observation(s, actor, id, s.candidate(releaseID).Revision, subject(releaseKind, releaseID), argv, result)
	})
	return result.ExitCode
}

func (y *yard) plan(op string, plan *v1.ReleasePlan) error {
	y.t.Helper()
	_, err := y.act("list", shipper, &v1.ActRequest{OperationId: op, Action: &v1.ActRequest_Plan{Plan: plan}})
	return err
}

func (y *yard) planned(op string, plan *v1.ReleasePlan) {
	y.t.Helper()
	if err := y.plan(op, plan); err != nil {
		y.t.Fatal(err)
	}
}

func (y *yard) judge(claim, standing string, observations ...string) error {
	y.t.Helper()
	_, err := y.act("list", shipper, &v1.ActRequest{
		OperationId: claim + "-" + standing + "-" + strings.Join(observations, "-"),
		Action: &v1.ActRequest_Assure{Assure: &v1.ReleaseAssessment{
			Claim: claim, Standing: standing, Explanation: "The probe says " + standing, Observations: observations,
		}},
	})
	return err
}

// examine probes one claim and records what the exit status shows. Status 75
// means that the probe had no reading.
func (y *yard) examine(claim, id string, argv ...string) string {
	y.t.Helper()
	standing := assurance.Failed
	switch y.probe(id, argv...) {
	case 0:
		standing = assurance.Met
	case noResult:
		standing = assurance.Unknown
	}
	if err := y.judge(claim, standing, id); err != nil {
		y.t.Fatal(err)
	}
	return standing
}

func (y *yard) assured() *v1.AssuranceView {
	y.t.Helper()
	view, err := y.assuranceView(y.t.Context(), y.state("list"), nil, releaseID)
	if err != nil {
		y.t.Fatal(err)
	}
	return view
}

// returns ends the Shipper as the controller does when its step returns.
func (y *yard) returns(status string) {
	y.t.Helper()
	id := y.shipper().Id
	y.edit("list", func(s *state) {
		i := s.invocation(id)
		i.State, i.Status = ended, status
		s.shipped(y.t.Context(), i)
	})
	y.settle()
}

func (y *yard) fulfilled(accounted ...*v1.Accounting) error {
	y.t.Helper()
	s := y.state("list")
	return s.accountedFor(&v1.Fulfillment{Releases: []string{releaseID}, Accounted: accounted})
}

// heldBy says what holds a step of the plan in force, as the gates that would
// write its resources decide now. It is empty when every resource is authorized.
func (y *yard) heldBy(s *state, r *v1.Release, k *v1.Candidate, step string) (string, error) {
	y.t.Helper()
	planned := assurance.Step(r, step)
	if planned == nil {
		return "", fmt.Errorf("the plan in force has no step %s", step)
	}
	var held []string
	for _, resource := range planned.Resources {
		state, detail, err := y.resourceState(y.t.Context(), s, r, k, resource, step)
		if err != nil {
			return "", err
		}
		if state != resourceAuthorized {
			held = append(held, strings.TrimSpace(resource+" is "+state+" "+detail))
		}
	}
	return strings.Join(held, "; "), nil
}

// dispatch runs a workflow that changes several files at once, which no file
// publisher does. It asks the controller's own gates before the trigger, runs it
// to its end, and reads each resource back. One that a finished workflow left as it was has no effect to record.
func (y *yard) dispatch(step string, argv ...string) string {
	y.t.Helper()
	s := y.state("list")
	r, k := s.release(releaseID), s.candidate(releaseID)
	held, err := y.heldBy(s, r, k, step)
	if err != nil {
		y.t.Fatal(err)
	}
	if held != "" {
		return held
	}
	if result, runErr := capture.Run(y.t.Context(), y.dir, argv); runErr != nil || result.ExitCode != 0 {
		y.t.Fatalf("the workflow did not report success: %v %v", result, runErr)
	}
	actor := y.shipper().Id
	y.edit("list", func(s *state) {
		for _, resource := range assurance.Step(s.release(releaseID), step).Resources {
			data, _ := os.ReadFile(resource)
			if !strings.Contains(string(data), "v2") {
				continue
			}
			op := step + "-" + identity(resource)
			s.release(releaseID).Attempts = append(s.release(releaseID).Attempts, &v1.Effect{
				Destination: resource, OperationId: op, UnixMillis: y.Controller.now().UnixMilli(), Changed: true,
				Confirmed: true,
			})
			y.Controller.history(s, actor, op, publicationRequested, resource, subject(releaseKind, releaseID))
		}
	})
	return ""
}

// production is a workflow whose single trigger also migrates the data and
// announces the release. With a file named cdn-stale it reports success and
// leaves the old frontend.
func (y *yard) production() (deploy, save string) {
	y.t.Helper()
	deploy, save = y.target("deploy"), y.target("open-save")
	y.install("deploy", `#!/bin/sh
cd "$(dirname "$0")"
for part in ${*:-db service frontend outbox}; do
  if [ "$part" = frontend ] && [ -e cdn-stale ]; then rm cdn-stale; continue; fi
  echo v2 >>"$part"
done
`)
	y.install("open-save", `#!/bin/sh
cd "$(dirname "$0")"
test "$(tail -n1 db)" = "$(tail -n1 frontend)"
`)
	for _, part := range []string{"db", "service", "frontend", "outbox"} {
		y.install(part, "v1\n")
	}
	y.policy = nil
	y.singleton(shippedList, "service")
	return deploy, save
}

func (y *yard) workflow() *v1.ReleasePlan {
	return &v1.ReleasePlan{
		Outcome: "Version 2 serves production and existing saves open",
		Reason:  "The project's workflow does all of it with one trigger",
		Claims: []*v1.ReleaseClaim{
			{Id: "frontend", Expected: "The frontend serves version 2"},
			{Id: "save", Expected: "A save from before the release opens"},
		},
		Steps: []*v1.PlanStep{{
			Id: "deploy", Action: "Run the deploy workflow", Resources: y.paths("db", "service", "frontend", "outbox"),
		}},
	}
}

func (y *yard) untouched() {
	y.t.Helper()
	for _, part := range []string{"db", "service", "frontend", "outbox"} {
		y.holds(part, "v1\n")
	}
}

// One trigger would also migrate and announce. The Shipper can investigate and
// plan with authority for the service alone, and nothing is written until the
// owner has granted every effect. A replacement continues from the record.
func TestShipperDiscoversEveryEffect(t *testing.T) {
	y := newYard(t)
	deploy, _ := y.production()
	if y.probe("workflow", "grep", "-n", "outbox", deploy) != 0 {
		t.Fatal("the investigation cannot read the workflow")
	}
	first := y.shipper().Id
	y.planned("plan", y.workflow())
	held := y.dispatch("deploy", deploy)
	for _, part := range []string{"db", "frontend", "outbox"} {
		if !strings.Contains(held, y.target(part)+" is withheld") {
			t.Fatalf("the hidden effect on %s was not held: %s", part, held)
		}
	}
	y.untouched()
	if err := y.grant("most", false, "db", "service", "frontend"); err != nil {
		t.Fatal(err)
	}
	held = y.dispatch("deploy", deploy)
	if !strings.Contains(held, y.target("outbox")+" is withheld") || strings.Contains(held, y.target("db")) {
		t.Fatalf("want only the announcement held: %s", held)
	}
	y.untouched()

	next := y.shipper()
	text := brief.Prompt(y.state("list").Design, next)
	for _, want := range []string{"existing saves open", "Step: deploy", y.target("outbox"), "Claim: save", "unknown"} {
		if next.Id == first || !strings.Contains(text, want) {
			t.Fatalf("a replacement does not read %q:\n%s", want, text)
		}
	}

	if err := y.judge("save", assurance.Unknown); err != nil {
		t.Fatal(err)
	}

	// A grant that ended stops the step again.
	soon := y.Controller.now().Add(shortSpan)
	if err := y.control(&v1.ControlRequest{OperationId: "all", Action: &v1.ControlRequest_Grant{
		Grant: &v1.PublicationGrant{
			Candidate:    releaseID,
			Destinations: y.paths("db", "service", "frontend", "outbox"),
			Expires:      soon.UnixMilli(),
		},
	}}); err != nil {
		t.Fatal(err)
	}
	y.skew = 2 * shortSpan
	if held = y.dispatch("deploy", deploy); !strings.Contains(held, "authority") {
		t.Fatalf("an expired grant let the step through: %s", held)
	}
	y.skew = 0
	y.untouched()
	if held = y.dispatch("deploy", deploy); held != "" {
		t.Fatalf("a fully granted step is held: %s", held)
	}
	for _, part := range []string{"db", "service", "frontend", "outbox"} {
		y.holds(part, "v1\nv2\n")
	}
	for _, one := range y.assured().Resources {
		if one.State != resourceConfirmed {
			t.Fatalf("a component has no receipt: %v", one)
		}
	}
}

// The workflow succeeds, one component stays stale and an existing save does
// not open. The correction reaches that component alone, and the failure
// counts until new evidence answers it.
func TestShipperCorrectsWithoutReplay(t *testing.T) {
	y := newYard(t)
	deploy, save := y.production()
	y.install("cdn-stale", "")
	y.planned("plan", y.workflow())
	if err := y.grant("all", false, "db", "service", "frontend", "outbox"); err != nil {
		t.Fatal(err)
	}
	if held := y.dispatch("deploy", deploy); held != "" {
		t.Fatal(held)
	}
	version := []string{"grep", "-q", "v2", y.target("frontend")}
	if y.examine("frontend", "stale", version...) != assurance.Failed ||
		y.examine("save", "broken", save) != assurance.Failed {
		t.Fatal("the simulated gaps were not found")
	}
	if held := y.dispatch("deploy", deploy); !strings.Contains(held, y.target("db")+" is confirmed") {
		t.Fatalf("the whole workflow could run again: %s", held)
	}
	before := y.assured()

	fix := &v1.ReleasePlan{
		Outcome: "Version 2 serves production and existing saves open", Reason: "The frontend stayed on version 1",
		Steps: []*v1.PlanStep{{
			Id: "frontend", Action: "Run the workflow for the frontend", Resources: y.paths("frontend"),
		}},
	}
	y.planned("fix", fix)
	after := y.assured()
	if len(after.Claims) != 2 || !after.Claims[0].Carried || !after.Claims[1].Carried ||
		after.Assurance != assurance.Failed || len(after.Observations) != len(before.Observations) {
		t.Fatalf("a shorter plan lost a failure: %v", after)
	}
	// While the result of a write is unknown, nothing repeats it.
	unsettled := y.state("list")
	r := unsettled.release(releaseID)
	r.Attempts = append(r.Attempts, &v1.Effect{Destination: y.target("frontend"), Uncertainty: "reply lost"})
	held, err := y.heldBy(unsettled, r, unsettled.candidate(releaseID), "frontend")
	if err != nil || !strings.Contains(held, "is uncertain reply lost") {
		t.Fatalf("an unsettled write could be repeated: %q %v", held, err)
	}
	if held := y.dispatch("frontend", deploy, "frontend"); held != "" {
		t.Fatal(held)
	}
	y.holds("db", "v1\nv2\n")
	y.holds("outbox", "v1\nv2\n")
	y.holds("frontend", "v1\nv2\n")

	y.returns(released)
	view := y.assured()
	if !view.Released || view.Assurance != assurance.Failed || view.Delivered {
		t.Fatalf("want Released with failed evidence and an open Design: %v", view)
	}
	refusedWith(t, y.fulfilled(), "account for SUBJECT_KIND_RELEASE "+releaseID)
	refusedWith(t, y.judge("save", assurance.Met, "broken"), "since then")
	if y.examine("frontend", "current", version...) != assurance.Met ||
		y.examine("save", "opens", save) != assurance.Met {
		t.Fatal("the correction did not work")
	}
	view = y.assured()
	if view.Assurance != assurance.Met || len(view.Claims[0].Contrary) != 1 || len(y.state("list").Reviews) != 1 {
		t.Fatalf("want met claims that still show the failure, without another Review: %v", view)
	}
	if err := y.fulfilled(); err != nil {
		t.Fatal(err)
	}
}

// The same write answers two requests differently. A third edit needs one
// look at the text and no more.
func TestShipperAnswersTheRequest(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		claim *v1.ReleaseClaim
		probe []string
		open  bool
	}{
		"install": {},
		"serve":   {&v1.ReleaseClaim{Id: "serving", Expected: "The service runs the new version"}, []string{"grep", "-q", `\[\]`, "running"}, true},
		"copy":    {&v1.ReleaseClaim{Id: "text", Expected: "The installed text is the new one"}, []string{"grep", "-q", `\[\]`, "app"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			// A service that read the earlier program when it started.
			y.install("app", oldList)
			y.install("running", oldList)
			y.policy = nil
			y.singleton(shippedList, "app")
			if c.claim != nil {
				y.planned(
					"plan",
					&v1.ReleasePlan{Outcome: name, Claims: []*v1.ReleaseClaim{c.claim}, Steps: []*v1.PlanStep{
						{Id: "install", Action: "Install the program", Resources: y.paths("app")},
					}},
				)
			}
			if e := y.publish("list"); !e.Confirmed {
				t.Fatalf("not installed: %v", e)
			}
			y.holds("app", shippedList)
			if c.claim != nil {
				y.examine(c.claim.Id, "look", c.probe...)
			}
			y.returns(released)
			if !y.released("list").Released {
				t.Fatal("the confirmed write was not published")
			}
			err := y.fulfilled()
			if !c.open {
				if err != nil {
					t.Fatalf("the request is satisfied: %v", err)
				}
				return
			}
			refusedWith(t, err, "account for")
			// The Director can still accept a known gap, and says why.
			if err = y.fulfilled(&v1.Accounting{
				Subject: subject(releaseKind, releaseID), Explanation: "The owner restarts it tonight",
			}); err != nil {
				t.Fatal(err)
			}
			y.install("running", shippedList)
			y.examine(c.claim.Id, "again", c.probe...)
			if err = y.fulfilled(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// waits has the Shipper wait for an event until a time, and end its step.
func (y *yard) waits(event string, until time.Time) {
	y.t.Helper()
	id := y.shipper().Id
	y.edit("list", func(s *state) {
		i := s.invocation(id)
		i.State = running
		out := &v1.ActResponse{Id: "wait-" + event}
		if err := y.Controller.act(
			y.t.Context(),
			s,
			i,
			&v1.ActRequest{Action: &v1.ActRequest_Wait{Wait: &v1.WaitRequest{
				Event: event, Detail: "Look again", Until: until.UnixMilli(),
			}}},
			out,
		); err != nil {
			y.t.Fatal(err)
		}
	})
	y.returns(blocked)
}

// One brief meets different conditions on the canary. Each probe reads a file
// that the condition wrote, and only the healthy rollout reaches the rest.
func TestShipperPromotesOnlyHealthy(t *testing.T) {
	t.Parallel()
	const reads = `test -e "$0" || exit 75; grep -q ok "$0"`
	for name, c := range map[string]struct {
		baseline, registered, remote string
		late                         string
		canary, promoted             bool
		want                         string
	}{
		"healthy":                 {"ok", "ok", "ok", "", true, true, assurance.Met},
		"broken baseline":         {"no receipt", "ok", "ok", "", false, false, assurance.Failed},
		"delayed registration":    {"ok", "", "ok", "ok", true, true, assurance.Met},
		"incompatible controller": {"ok", "protocol refused", "ok", "", true, false, assurance.Failed},
		"failed remote operation": {"ok", "ok", "receipt lost", "", true, false, assurance.Failed},
		"nothing at the deadline": {"ok", "", "ok", "", true, false, assurance.Unknown},
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			for file, content := range map[string]string{
				"baseline": c.baseline, "registered": c.registered, "remote": c.remote,
			} {
				if content != "" {
					y.install(file, content)
				}
			}
			y.staged("canary", "rest")
			y.singleton(shippedList, "canary", "rest")
			y.planned("plan", &v1.ReleasePlan{
				Outcome: "Both hosts run it and remote work continues",
				Reason:  "One host shows whether the pairing works",
				Claims: []*v1.ReleaseClaim{
					{Id: "baseline", Expected: "Remote work succeeds before the release"},
					{Id: "registered", Expected: "The new node registers with the old controller"},
					{Id: "remote", Expected: "A fresh remote command returns its receipt"},
				},
				Steps: []*v1.PlanStep{
					{
						Id:        "canary",
						Action:    "Switch one host",
						Resources: y.paths("canary"),
						Requires:  []string{"baseline"},
					},
					{
						Id:        "rest",
						Action:    "Switch the other",
						Resources: y.paths("rest"),
						Requires:  []string{"registered", "remote"},
					},
				},
			})
			examine := func(claim, id string) string {
				return y.examine(claim, id, "/bin/sh", "-c", reads, y.target(claim))
			}
			examine("baseline", "baseline")
			if _, err := y.act("list", shipper, &v1.ActRequest{
				OperationId: "canary", Action: &v1.ActRequest_Publish{Publish: y.target("canary")},
			}); err != nil {
				t.Fatal(err)
			}
			y.settle()
			installed := func(target string) bool {
				_, err := os.Stat(y.target(target))
				return err == nil
			}
			if installed("canary") != c.canary || installed("rest") {
				t.Fatalf("canary written %t, rest written %t", installed("canary"), installed("rest"))
			}
			if c.canary {
				examine("remote", "remote")
				if examine("registered", "registered") == assurance.Unknown {
					y.deadline(c.late, func() string { return examine("registered", "later") })
				}
			}
			y.settle()
			view := y.assured()
			if installed("rest") != c.promoted || view.Assurance != c.want || view.Released != c.promoted {
				t.Fatalf("promoted %t, want %t: %v", installed("rest"), c.promoted, view)
			}
			if !c.promoted && !strings.Contains(y.released("list").Waiting, "the plan holds this write") {
				t.Fatalf("the Release does not say what it waits for: %v", y.released("list"))
			}
		})
	}
}

// deadline waits for a late fact across a restart. The wait ends at the time
// it was given, once, and a replacement Shipper then looks again.
func (y *yard) deadline(late string, look func() string) {
	y.t.Helper()
	first, at := y.shipper().Id, y.Controller.now().Add(shortSpan)
	y.waits("registration", at)
	y.skew = shortSpan / 2
	y.restart(nil)
	y.settle()
	y.settle()
	if w := y.state("list").Waits[0]; w.Until != at.UnixMilli() || w.Satisfied || y.shipper().Id != first {
		y.t.Fatalf("a restart moved or ended the wait: %v", w)
	}
	if late != "" {
		y.install("registered", late)
	}
	y.skew = shortSpan + time.Second
	y.settle()
	next := y.shipper()
	if next.Id == first || next.Cause != "registration" {
		y.t.Fatalf("nobody looked again at the deadline: %v", next)
	}
	y.settle()
	if n := y.count(shipper); n != 2 {
		y.t.Fatalf("one deadline started %d Shippers", n)
	}
	look()
}

func (y *yard) count(role string) int {
	n := 0
	for _, i := range y.state("list").Invocations {
		if i.Role == role {
			n++
		}
	}
	return n
}

// A published Release whose Shipper waits for more evidence tells its Director
// once. When the Design is Delivered, the wait wakes nobody.
func TestDeliveredDesignEndsTheWatch(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	y.planned("plan", &v1.ReleasePlan{
		Outcome: "It works tomorrow too", Claims: []*v1.ReleaseClaim{{Id: "later", Expected: "It still runs"}},
	})
	y.publish("list")
	y.waits("tomorrow", y.Controller.now().Add(shortSpan))
	if r := y.released("list"); !r.Released || r.Health != healthy || y.count(director) != 1 {
		t.Fatalf("the wait hid a confirmed publication: %v", r)
	}
	for _, n := range y.state("list").Notices {
		if n.Cause == "publication unresolved" {
			t.Fatal("the owner was asked about a publication that is settled")
		}
	}
	y.edit("list", func(s *state) { s.Delivered = &v1.Fulfillment{Explanation: "Good enough"} })
	shippers := y.count(shipper)
	y.skew = 2 * shortSpan
	y.edit("list", func(s *state) {
		if err := y.awaken(t.Context(), s); err != nil {
			t.Fatal(err)
		}
		if s.nextWait() != 0 {
			t.Fatal("a closed Design still has a wake")
		}
	})
	if y.count(shipper) != shippers {
		t.Fatal("a Delivered Design woke its Shipper")
	}
}

// A Release that is withdrawn before it wrote leaves its plan to the next one
// of the same Candidate.
func TestPlanOutlivesWithdrawnRelease(t *testing.T) {
	y := newYard(t)
	y.staged("app", "rest")
	y.singleton(shippedList, "app")
	y.planned("plan", &v1.ReleasePlan{
		Outcome: "Both have it",
		Claims:  []*v1.ReleaseClaim{{Id: "room", Expected: "There is room for it"}},
		Steps: []*v1.PlanStep{
			{Id: "all", Action: "Install", Resources: y.paths("app", "rest"), Requires: []string{"room"}},
		},
	})
	y.examine("room", "full", "false")
	old := y.released("list").Batch
	if err := y.grant("both", false, "app", "rest"); err != nil {
		t.Fatal(err)
	}
	y.settle()
	r := y.released("list")
	if r.GetBatch() == old || len(r.Destinations) != 2 || len(r.Plans) != 1 ||
		assurance.Standing(r) != assurance.Failed {
		t.Fatalf("the new Release starts from nothing: %v", r)
	}
	// A new Shipper starts, because only it can answer the failure.
	if y.publish("list"); r.Execution == "" {
		t.Fatal("nobody can supply the missing evidence")
	}
	y.holds("app", "")
}

func TestShipperRecordsRefused(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	y.planned(
		"plan",
		&v1.ReleasePlan{Outcome: "It runs", Claims: []*v1.ReleaseClaim{{Id: "runs", Expected: "It runs"}}},
	)
	refusedWith(t, y.judge("runs", assurance.Met, "nowhere"), "there is no nowhere")
	_, err := y.act("list", engineer, &v1.ActRequest{Action: &v1.ActRequest_Plan{Plan: &v1.ReleasePlan{}}})
	refusedWith(t, err, "outside this role")
	s := y.state("list")
	i := y.shipper()
	s.Waits = []*v1.Dependency{{Reason: &v1.Signal{Event: "e"}}}
	refusedWith(t, s.until(i, 1, y.Controller.now()), "still ahead")
	refusedWith(t, s.until(&v1.Invocation{Role: engineer}, 1, y.Controller.now()), "only a Shipper")
	_, err = y.assuranceView(t.Context(), s, nil, "other")
	refusedWith(t, err, "select a Release")
}

// One Shipper judges a shared Release once. Every member Design reads the same
// claims, its Director hears when they change, and another Release of the
// repository can read what went wrong and which records show it.
func TestSharedReleaseSharesItsEvidence(t *testing.T) {
	y := newYard(t)
	id := y.pair()
	y.accept(id)
	y.settle()
	do := func(op string, m *v1.ActRequest) {
		t.Helper()
		m.OperationId = op
		if _, err := y.act(id, shipper, m); err != nil {
			t.Fatal(err)
		}
	}
	do("plan", &v1.ActRequest{Action: &v1.ActRequest_Plan{Plan: &v1.ReleasePlan{
		Outcome: "Both work", Claims: []*v1.ReleaseClaim{{Id: "both", Expected: "Readers see both"}},
	}}})
	y.publish(id)
	y.settle()
	combined := id + "-1"
	y.edit(id, func(s *state) {
		r, argv := s.release(combined), []string{"false"}
		result, err := capture.Run(t.Context(), y.dir, argv)
		if err != nil {
			t.Fatal(err)
		}
		y.observation(
			s,
			r.Execution,
			"gone",
			s.candidate(combined).Revision,
			subject(releaseKind, combined),
			argv,
			result,
		)
	})
	do("failed", &v1.ActRequest{Action: &v1.ActRequest_Assure{Assure: &v1.ReleaseAssessment{
		Claim: "both", Standing: assurance.Failed, Explanation: "The notes are missing", Observations: []string{"gone"},
	}}})
	y.settle()
	receipt := y.state(id).release(combined).Attempts[0].OperationId
	for _, design := range []string{"list", "notes"} {
		s := y.state(design)
		told := slices.ContainsFunc(s.Notices, func(n *v1.Notice) bool { return n.Cause == "release evidence failed" })
		view, err := y.assuranceView(t.Context(), s, nil, design+"-candidate")
		if err != nil || !told || !view.Released || view.Assurance != assurance.Failed || len(view.Observations) != 1 {
			t.Fatalf("%s does not share the evidence (told %t, %v): %v", design, told, err, view)
		}
	}

	y.design("later", y.commit(y.base, map[string]string{"later": "later\n"}), y.to("elsewhere"))
	s := y.state("later")
	s.Releases = []*v1.Release{{Candidate: "later-candidate", Destinations: y.paths("elsewhere")}}
	view, err := y.assuranceView(t.Context(), s, nil, "later-candidate")
	if err != nil || len(view.Prior) != 1 {
		t.Fatalf("want the one failure of the shared Release: %v %v", view, err)
	}
	if one := view.Prior[0]; one.Design != id || one.Candidate != combined || one.OperationId != receipt ||
		!slices.Equal(one.Observations, []string{"gone"}) || !strings.Contains(one.Detail, "The notes are missing") {
		t.Fatalf("the summary does not lead to its records: %v", one)
	}
}
