package integration_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const privateNotes = "artifact:notes"

// Two independent approvals, a private output listed first, and no interface
// command. Only the accepted assembly can satisfy both requires relations.
func TestShippingJointDelivery(t *testing.T) {
	p := newDeliveryProject(t)
	p.policy(t, fields{})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	first := p.jointSource(t, "list", "notes", repairList, "service:east", "service:west")
	second := p.jointSource(t, "notes", "list", writeNotes, privateNotes, "service:west", "service:east")
	view := p.queue(t, func(v *v1.ShippingView) bool {
		ready := 0
		for _, target := range v.Targets {
			ready += len(target.Ready)
		}
		return ready >= 2 || len(v.Batches) > 0
	})
	if len(view.Batches) == 0 &&
		!slices.ContainsFunc(view.Targets, func(target *v1.ShippingTarget) bool { return target.Action == "proceed" }) {
		t.Fatalf("joint work blocked: %v", view.Targets)
	}
	view = p.queue(t, batches(1))
	b := view.Batches[0].Batch
	if !slices.ContainsFunc(view.Targets, func(target *v1.ShippingTarget) bool {
		return target.Destination == b.Destination &&
			slices.ContainsFunc(target.Rules, func(rule *v1.ShippingRule) bool {
				return rule.Name == "limit" && rule.Value == "2"
			})
	}) {
		t.Fatal(view.Targets)
	}
	if first == second || len(b.Members) != 2 || b.Host != b.Id || len(b.Destinations) != 3 {
		t.Fatal(b)
	}
	for _, m := range b.Members {
		if slices.Contains(m.Destinations, privateNotes) != (m.Design == "notes") {
			t.Fatal(m)
		}
	}
	p.verdict(t, b.Id)
	ship := p.role(t, b.Id, "Shipper", "accepted")
	host := p.design(t, b.Id)
	k := host.Candidates[0]
	for _, rev := range []string{first, second} {
		p.git(t, "merge-base", "--is-ancestor", rev, k.Revision)
	}
	report := p.surfaces(t, ship, "acceptance", k.Submission.Id).Acceptance
	if !report.Accepted || report.Revision != k.Revision || len(report.Sources) != 2 || len(k.Checks) != 1 ||
		p.lines(t, "checks") != 3 {
		t.Fatal(report, k.Checks)
	}
	east, west := filepath.Join(p.root, "east"), filepath.Join(p.root, "west")
	write := fields{"argv": []string{"sh", "-ec", "git rev-parse HEAD | tee -a " + quoted(p.target) +
		" " + quoted(east) + " > " + quoted(west)}}
	p.jointControl(t, "notes", "pause", "shipping", fields{"hold": true, "text": "Wait for the notes owner"})
	if out := ship.run(t, ship.action("held", "capture", write), false); !strings.Contains(out, "pause") {
		t.Fatal(out)
	}
	p.jointControl(t, "notes", "resume", "shipping", fields{"withdraw": "pause", "text": "Go ahead"})
	ship.act(t, "fleet", "capture", write)
	killOrreryd(t, daemon)
	daemon = p.startOrreryd(t, true)
	ship.act(t, "fleet", "capture", write)
	if p.lines(t, "home/installed") != 1 {
		t.Fatal("fleet effect repeated")
	}
	jointProof(t, ship, "service:east", east, k.Revision)
	jointProof(t, ship, "service:west", west, k.Revision)
	list := p.role(t, "list", "Director", "released")
	notes := p.await(
		t,
		"notes",
		func(d *v1.Design) bool { return len(d.Releases) == 1 && len(d.Releases[0].Attempts) == 2 },
	)
	if notes.Releases[0].Released || notes.Delivered != nil || p.design(t, b.Id).Releases[0].Released {
		t.Fatal("private output still owed")
	}
	if !slices.ContainsFunc(
		p.shipping(t).Obligations,
		func(o *v1.ShippingObligation) bool { return o.Design == "notes" && o.Destination == privateNotes },
	) {
		t.Fatal("lost private obligation")
	}
	finish := func(d *deliveryPeer) {
		d.act(
			t,
			"delivered",
			"fulfill",
			fields{
				"releases":    []string{d.design + "-candidate"},
				"explanation": "Readbacks establish the requested delivery",
			},
		)
		d.finish(t, "done", "Delivered")
		p.await(t, d.design, func(d *v1.Design) bool { return d.Delivered != nil })
	}
	finish(list)
	path := filepath.Join(p.root, "private")
	ship.act(t, "notes", "capture", fields{"argv": []string{"cp", "notes", path}})
	jointProof(t, ship, privateNotes, path, "notes")
	ship.finish(t, "released", "Both services and the private copy verified")
	finish(p.role(t, "notes", "Director", "released"))
	p.queue(t, func(v *v1.ShippingView) bool { return len(v.Batches) == 1 && v.Batches[0].Batch.State == "released" })
	killOrreryd(t, daemon)
	daemon = p.startOrreryd(t, true)
	one, two := p.design(t, "list").Releases, p.design(t, "notes").Releases
	view = p.shipping(t)
	if len(view.Batches) != 1 || view.Batches[0].Batch.State != "released" || len(view.Batches[0].Receipts) != 3 ||
		!view.Batches[0].Released {
		t.Fatal(view.Batches)
	}
	if len(one) != 1 || len(two) != 1 || one[0].Batch != b.Id || two[0].Batch != b.Id || len(one[0].Attempts) != 2 ||
		len(two[0].Attempts) != 3 ||
		slices.Contains(one[0].Destinations, privateNotes) ||
		p.lines(t, "home/installed") != 1 {
		t.Fatal(one, two)
	}
	for n, e := range one[0].Attempts {
		if e.Destination == privateNotes || e.OperationId != two[0].Attempts[n].OperationId || e.Confirmation == nil ||
			e.Digest != k.Revision {
			t.Fatal(e)
		}
	}
}

func jointProof(t *testing.T, ship *deliveryPeer, dest, path, want string) {
	t.Helper()
	id := strings.Split(dest, ":")[1]
	read := ship.act(t, "read-"+id, "capture", fields{"argv": []string{"cat", path}, "readback": true})
	if strings.TrimSpace(read.Observation.Evidence.Text) != want {
		t.Fatal(read)
	}
	ship.act(
		t,
		"proof-"+id,
		"confirm",
		fields{
			"destination": dest,
			"observation": "read-" + id,
			"explanation": "Observed expected contents",
			"health":      "healthy",
		},
	)
}

func (p *deliveryProject) jointSource(t *testing.T, id, other, script string, targets ...string) string {
	t.Helper()
	a := p.agreement()
	a["designId"], a["publication"] = id, "PUBLICATION_REQUIRED"
	delete(a, "destinations")
	delete(a, "artifact")
	if id == "notes" {
		a["artifact"] = "notes"
	}
	p.agreed(t, a)
	p.jointControl(t, id, "environment", "environment", fields{"activate": "host", "inputs": []string{"check"}})
	p.jointControl(
		t,
		id,
		"shipping",
		"shipping",
		fields{"mandate": true, "limit": 2, "text": "Deliver together within each audience."},
	)
	d := p.role(t, id, "Director", "agreement")
	audience := make([]fields, 0, len(targets))
	for _, dest := range targets {
		audience = append(audience, fields{"target": dest, "state": "AUDIENCE_STATE_REQUIRED"})
	}
	d.act(t, "members", "audience", fields{"source": "fleet and artifact requests", "members": audience})
	d.act(
		t,
		"commission",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Deliver " + id,
			"blueprints": []string{"empty", "populated"},
			"owned":      []string{"."},
		},
	)
	d.finish(t, "done", "Commissioned")
	e := p.role(t, id, "Engineer", "commission")
	e.act(
		t,
		"joint",
		"relate",
		fields{"kind": "requires", "withDesign": other, "withChange": "render", "reason": "Joint delivery required"},
	)
	return p.accepted(t, e, script)
}

func (p *deliveryProject) jointControl(t *testing.T, id, op, action string, value fields) {
	t.Helper()
	code, body := p.request(t, "Control", fields{"designId": id, "operationId": op, "generation": 1, action: value})
	if code != 200 {
		t.Fatal(body)
	}
}
