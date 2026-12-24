package integration_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// shippingView is what an owner reads about one repository's releases. It is
// decoded from the wire, so these journeys depend on the public names only.
type shippingView struct {
	Shipping struct {
		Policy  string         `json:"policy"`
		Ready   []shippingItem `json:"ready"`
		Coming  []shippingItem `json:"coming"`
		Batches []struct {
			ID       string         `json:"id"`
			Members  []shippingItem `json:"members"`
			Reason   string         `json:"reason"`
			Deadline string         `json:"deadline"`
			Builds   int            `json:"builds"`
			Receipts []struct {
				ID          string `json:"id"`
				Destination string `json:"destination"`
				Digest      string `json:"digest"`
				Confirmed   bool   `json:"confirmed"`
				Health      string `json:"health"`
			} `json:"receipts"`
		} `json:"batches"`
	} `json:"shipping"`
}

type shippingItem struct {
	Design    string   `json:"design"`
	Candidate string   `json:"candidate"`
	Changes   []string `json:"changes"`
	Reason    string   `json:"reason"`
}

// shipping reads the release queue of the project's repository as the owner.
func (p *deliveryProject) shipping(t *testing.T) shippingView {
	t.Helper()
	code, body := p.request(t, "Inspect", fields{"designId": "list", "part": "shipping"})
	var view shippingView
	if err := json.Unmarshal([]byte(body), &view); err != nil || code != 200 {
		t.Fatalf("read the release queue: HTTP %d %s (%v)", code, body, err)
	}
	return view
}

// design reads any Design of the project, not only the one the helpers of the
// single-Design journeys name.
func (p *deliveryProject) design(t *testing.T, id string) *v1.Design {
	t.Helper()
	code, body := p.request(t, "Inspect", fields{"designId": id})
	out := new(v1.InspectResponse)
	if err := protojson.Unmarshal([]byte(body), out); err != nil || code != 200 || out.Design == nil {
		t.Fatalf("read Design %s: HTTP %d %s (%v)", id, code, body, err)
	}
	return out.Design
}

// installs counts how often the destination was replaced, from the record of
// the effects the controller kept.
func installs(designs ...*v1.Design) int {
	seen := map[string]bool{}
	for _, d := range designs {
		for _, r := range d.Releases {
			for _, e := range r.Attempts {
				if e.Changed {
					seen[e.Destination+" "+e.OperationId] = true
				}
			}
		}
	}
	return len(seen)
}

func (p *deliveryProject) lines(t *testing.T, name string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.root, name))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return len(strings.Fields(string(data)))
}

// Journey 1. A lone accepted Candidate, whose artifact Git already holds, has
// nothing to wait for. It ships at once, and nothing is built, reviewed or
// checked a second time.
func TestShippingSingleton(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	commit := p.repair(t)
	p.accept(t)
	shipper := p.next(t, "Shipper", "accepted")
	view := p.shipping(t)
	if len(view.Shipping.Batches) != 1 || len(view.Shipping.Coming) != 0 {
		t.Fatalf("a lone Candidate should be admitted alone and at once: %+v", view)
	}
	batch := view.Shipping.Batches[0]
	if len(batch.Members) != 1 || batch.Members[0].Design != "list" || batch.Members[0].Candidate != "fixed" ||
		fmt.Sprint(batch.Members[0].Changes) != "[render]" || batch.Reason == "" {
		t.Fatalf("the decision should name exactly what it covers and why: %+v", batch)
	}
	if !shipper.act(t, "install", "publish", p.target).GetEffect().GetConfirmed() {
		t.Fatal("unconfirmed installation")
	}
	shipper.finish(t, "released", "Installed CLI")
	p.next(t, "Director", "released")
	batch = p.shipping(t).Shipping.Batches[0]
	if batch.Builds != 0 || len(batch.Receipts) != 1 || !batch.Receipts[0].Confirmed ||
		batch.Receipts[0].Destination != p.target || batch.Receipts[0].Health != "healthy" {
		t.Fatalf("want one confirmed receipt with fresh health and no build: %+v", batch)
	}
	d := p.design(t, "list")
	if len(d.Reviews) != 1 || p.lines(t, "checks") != 1 || installs(d) != 1 || d.Candidates[0].Revision != commit {
		t.Fatalf("repeated work: %d Reviews, %d checks, %d installs", len(d.Reviews), p.lines(t, "checks"), installs(d))
	}
}

// policy commits the project's shipping policy, which the controller reads at
// the agreed base and never from a Candidate.
func (p *deliveryProject) policy(t *testing.T, policy fields) {
	t.Helper()
	data, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(p.repo, ".orrery"), 0o700); err != nil {
		t.Fatal(err)
	}
	stepReadoptWrite(t, filepath.Join(p.repo, ".orrery", "shipping.json"), string(data))
	p.git(t, "add", ".")
	p.git(t, "commit", "-qm", "Shipping policy")
	p.base = p.git(t, "rev-parse", "HEAD")
}

// The edits of the companions. Only repairList makes the mandatory check pass,
// so notes carries it too. The two changes merge without a conflict.
const (
	repairList = "sed -i 's/:-null/-/' list"
	writeNotes = repairList + "; echo notes >notes"
)

// role takes the next peer of a Design.
func (p *deliveryProject) role(t *testing.T, design, role, cause string) *deliveryPeer {
	t.Helper()
	peer := p.next(t, role, cause)
	if !strings.Contains(peer.Prompt, "Design: "+design+", generation") {
		t.Fatalf("want %s of Design %s, got %s", role, design, peer.Prompt)
	}
	peer.design = design
	return peer
}

// started agrees a Design and returns its working Engineer. From here on the
// Design is a named, plausible companion for others on the same target.
func (p *deliveryProject) started(t *testing.T, design, owned string) *deliveryPeer {
	t.Helper()
	a := p.agreement()
	a["designId"], a["operationId"] = design, "agree-"+design
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d := p.role(t, design, "Director", "agreement")
	d.act(t, "commission", "commission", fields{
		"id": design + "-change", "objective": "Deliver " + design,
		"blueprints": []string{"empty", "populated"}, "owned": []string{owned},
	})
	d.finish(t, "done", "Commissioned")
	return p.role(t, design, "Engineer", "commission")
}

// accepted carries an Engineer's Design to independent acceptance of its one
// Candidate, named after the Design, and returns the revision.
func (p *deliveryProject) accepted(t *testing.T, e *deliveryPeer, script string) string {
	t.Helper()
	revision := e.commit(t, script)
	e.act(t, "submit", "submit", fields{"id": e.design + "-candidate"})
	e.finish(t, "ready", "Both examples pass")
	p.role(t, e.design, "Reviewer", "candidate").finish(t, "accepted", "Conforms")
	return revision
}

// Journey 2. Two Designs finish inside one hold. They ship as one frozen
// combination that was accepted in its own right, and a third arrival waits.
func TestShippingPair(t *testing.T) {
	p := newDeliveryProject(t)
	p.policy(t, fields{"holdSeconds": 600, "batchLimit": 2})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	list, notes := p.started(t, "list", "list"), p.started(t, "notes", ".")
	first := p.accepted(t, list, repairList)
	if held := p.shipping(t).Shipping; len(held.Ready) != 1 || len(held.Coming) != 1 || len(held.Batches) != 0 {
		t.Fatalf("the first Candidate should wait for the named companion: %+v", held)
	}
	second := p.accepted(t, notes, writeNotes)

	view := p.shipping(t)
	if len(view.Shipping.Batches) != 1 || len(view.Shipping.Batches[0].Members) != 2 {
		t.Fatalf("both accepted Candidates belong in one batch: %+v", view)
	}
	frozen := fmt.Sprint(view.Shipping.Batches[0].Members)
	p.accepted(t, p.started(t, "late", "."), repairList+"; echo late >late")
	if after := p.shipping(t); fmt.Sprint(after.Shipping.Batches[0].Members) != frozen {
		t.Fatalf("a later arrival changed the frozen batch: %+v", after)
	}
	shipper := p.next(t, "Shipper", "accepted")
	for _, revision := range []string{first, second} {
		if !strings.Contains(shipper.Prompt, revision) {
			t.Fatalf("the combination does not name source %s: %s", revision, shipper.Prompt)
		}
	}
}

// Journey 10. The controller dies after the one external effect and before the
// second Director hears of it. Both Designs recover the same receipt, nothing
// is installed again, and each Director decides alone.
func TestShippingSharedReceipt(t *testing.T) {
	p := newDeliveryProject(t)
	p.policy(t, fields{"holdSeconds": 600, "batchLimit": 2})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	first, second := p.started(t, "list", "list"), p.started(t, "notes", ".")
	p.accepted(t, first, repairList)
	p.accepted(t, second, writeNotes)
	shipper := p.next(t, "Shipper", "accepted")
	shipper.act(t, "install", "publish", p.target)
	killOrreryd(t, daemon)
	daemon = p.startOrreryd(t, true)
	shipper.finish(t, "released", "Installed once")
	for range 2 {
		p.next(t, "Director", "released")
	}
	list, notes := p.design(t, "list"), p.design(t, "notes")
	if len(list.Releases) != 1 || len(notes.Releases) != 1 || installs(list, notes) != 1 ||
		list.Releases[0].Attempts[0].OperationId != notes.Releases[0].Attempts[0].OperationId {
		t.Fatalf("want one shared receipt and one write: %v %v", list.Releases, notes.Releases)
	}
	if list.Delivered != nil || notes.Delivered != nil {
		t.Fatal("a receipt decided fulfillment")
	}
}
