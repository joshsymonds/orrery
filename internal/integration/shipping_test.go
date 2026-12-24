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
