package delivery

import (
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// queued has a policy whose queue covers services, and checks that work together.
func (w *site) queued(services ...string) {
	w.t.Helper()
	w.together()
	w.counted("checks")
	all := make([]any, 0, len(services))
	for _, one := range services {
		w.set(one, "v1")
		all = append(all, map[string]any{"path": "service:" + one, "publisher": guardedPublisher})
	}
	w.policy["stages"] = []any{map[string]any{"name": "services", "destinations": all}}
	w.agree()
}

// serves agrees one Design whose accepted Candidate is owed to services.
func (w *site) serves(design string, files map[string]string, services ...string) {
	w.t.Helper()
	w.design(design, w.commit(w.base, files), func(d *v1.Design) {
		d.Agreements[0].Artifact, d.Agreements[0].Destinations = "", nil
		for _, one := range services {
			d.Agreements[0].Destinations = append(d.Agreements[0].Destinations, "service:"+one)
		}
	})
}

// Two Designs need the same services, which only the project's own commands
// can change. They are accepted together, deployed by one operation each, and
// both hold the same receipts. Work on a base that moved is accepted again.
func TestOperationsShipACombination(t *testing.T) {
	w := newSite(t)
	w.queued("canary", "api")
	w.serves("list", map[string]string{"list": shippedList}, "canary", "api")
	w.serves("notes", map[string]string{"notes": "two notes\n"}, "canary", "api")
	w.settle()
	if len(w.lane().Batches) == 0 {
		t.Fatalf("nothing is queued: %v\n%v", w.view("list"), w.state("list").Notices)
	}
	id := w.lane().Batches[0].Id
	if s := w.state(id); len(w.lane().Batches[0].Members) != 2 || len(s.Candidates) != 1 {
		t.Fatalf("want one combination of both: %v", w.lane().Batches)
	}
	w.placed = append(w.placed, id)

	w.settle()
	r := w.released(id)
	if r == nil || w.state(id).invocation(r.Execution).GetRole() != shipper || r.Digest != "" {
		t.Fatalf("no Shipper carries the combination: %v", r)
	}
	for _, design := range []string{"list", "notes"} {
		w.permit(design, "go-"+design, &v1.ShippingInstruction{}, "deploy service canary", "deploy service api")
	}
	w.propose(id, w.plan("canary", w.change("service", "canary", "deploy", "v1", "v2")))
	w.settle()
	w.writes(1)
	if a, b := w.released("list"), w.released(id); a.Released || b.Released || len(a.Attempts) != 1 {
		t.Fatalf("one of two services counts as everything: %v, %v", a, b)
	}
	// A correction supersedes forward work but leaves the first effect standing.
	corrected := w.state(id)
	corrected.Changes[0].Candidate = ""
	if corrected.publishable(corrected.Candidates[0]) || !corrected.undoable(r.Candidate) {
		t.Fatal("the original Shipper must retain rollback alone")
	}
	w.propose(id, w.plan("api", w.change("service", "api", "deploy", "v1", "v2")))
	w.settle()
	w.writes(2)
	k := w.state(id).Candidates[0]
	for _, design := range []string{"list", "notes"} {
		r := w.released(design)
		if !r.Released || r.Revision != k.Revision || r.Host != id || len(r.Attempts) != 2 {
			t.Fatalf("%s does not have the shared receipts: %v", design, r)
		}
	}
	if b := w.lane().Batches[0]; b.State != batchReleased || len(b.Holding) != 2 {
		t.Fatalf("the batch is not over: %v", b)
	}
	if got := w.ran("checks"); got != 3 {
		t.Fatalf("%d local checks, want one for each source and one for what ships", got)
	}
	w.restart()
	w.settle()
	w.writes(2)

	// The next work was built before that Release, so it is accepted on top of it.
	w.serves("later", map[string]string{"later": "later\n"}, "canary", "api")
	w.settle()
	next := w.lane().Batches[1]
	if next.Host != next.Id || next.Base != k.Revision || w.state(next.Id).release(next.Id+"-1") == nil {
		t.Fatalf("stale work was not combined with what the services run: %v", next)
	}
}

// The queue never asks for a file where the policy names an operation, and says so.
func TestOperationIsNoInstallation(t *testing.T) {
	w := newSite(t)
	w.queued("api")
	w.placed = append(w.placed, "list")
	w.serves("list", map[string]string{"list": shippedList}, "api")
	w.settle()
	r := w.released("list")
	if r == nil || r.Batch == "" || r.Blocked || !slices.Equal(r.Destinations, []string{"service:api"}) {
		t.Fatalf("the work is not in the queue: %v", r)
	}
	_, err := w.tool(shipper, "file", &v1.ActRequest{Action: &v1.ActRequest_Publish{Publish: "service:api"}})
	refusedWith(t, err, "propose it with transition")
	w.writes(0)
	for name, stages := range map[string]string{
		"a file as an operation": `{"path":"/srv/app","publisher":"guarded-transition"}`,
		"a service as a file":    `{"path":"service:api","publisher":"local-executable"}`,
		"both at once":           `{"path":"/srv/app","publisher":"local-executable"},{"path":"service:api","publisher":"guarded-transition"}`,
	} {
		if _, err = parsePolicy([]byte(`{"stages":[{"name":"all","destinations":[` + stages + `]}]}`)); err == nil ||
			!strings.Contains(err.Error(), "guarded") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPrivateOperationInCombination(t *testing.T) {
	w := newSite(t)
	w.queued("canary", "api")
	w.serves("list", map[string]string{"list": shippedList}, "canary")
	w.serves("notes", map[string]string{"notes": "two notes\n"}, "canary", "api")
	w.settle()
	w.wantStates("active list notes")
	id := w.lane().Batches[0].Id
	w.placed = append(w.placed, id)

	w.settle()
	w.permit("list", "wrong", &v1.ShippingInstruction{}, "deploy service api")
	w.propose(id, w.plan("api", w.change("service", "api", "deploy", "v1", "v2")))
	w.settle()
	w.writes(0)
	grant := func(op string, revoke bool, destinations ...string) {
		t.Helper()
		if err := w.control(&v1.ControlRequest{DesignId: "notes", OperationId: op, Action: &v1.ControlRequest_Grant{
			Grant: &v1.PublicationGrant{Candidate: "notes-candidate", Destinations: destinations, Revoke: revoke},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	grant("remove", true, "service:api")
	w.permit("notes", "right", &v1.ShippingInstruction{}, "deploy service api")
	w.settle()
	w.writes(0)
	grant("restore", false, "service:canary", "service:api")
	w.settle()
	w.writes(1)
	if got := w.transition(id, "api").Grants; !slices.Equal(got, []string{"notes/right"}) {
		t.Fatal(got)
	}
	if r := w.released("list"); r.Released || len(r.Attempts) != 0 || len(r.Transitions) != 0 {
		t.Fatal(r)
	}
	for _, design := range []string{"list", "notes"} {
		w.permit(design, "both", &v1.ShippingInstruction{}, "deploy service canary")
	}
	w.propose(id, w.plan("canary", w.change("service", "canary", "deploy", "v1", "v2")))
	w.settle()
	w.wantStates("released list notes")
	w.writes(2)
}
