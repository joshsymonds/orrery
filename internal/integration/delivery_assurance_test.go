package integration_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// owner runs one operation of the owner's CLI against the running daemon.
func (p *deliveryProject) owner(t *testing.T, verb string, input fields) string {
	t.Helper()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), filepath.Join(os.Getenv(binDirEnv), "orrery"), "delivery", verb)
	cmd.Env, cmd.Stdin = p.env, bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("orrery delivery %s: %v: %s", verb, err, out)
	}
	return string(out)
}

// surfaces reads one part through the daemon and the CLI as the owner, and
// through the CLI and MCP as the peer. It returns the record when they agree.
// A field that one surface loses fails here, whichever Change added it.
func (p *deliveryProject) surfaces(t *testing.T, peer *deliveryPeer, part, id string) *v1.InspectResponse {
	t.Helper()
	input := fields{"designId": peer.design, "part": part}
	if id != "" {
		input["id"] = id
	}
	decode := func(surface, body string) *v1.InspectResponse {
		out := new(v1.InspectResponse)
		if err := protojson.Unmarshal([]byte(body), out); err != nil {
			t.Fatalf("%s through %s: %v: %s", part, surface, err, body)
		}
		// Another record of the queue can advance its version between two reads.
		out.Version = 0
		return out
	}
	code, body := p.request(t, "Inspect", input)
	if code != 200 {
		t.Fatalf("%s through the daemon: HTTP %d %s", part, code, body)
	}
	want := decode("the daemon", body)
	for surface, text := range map[string]string{
		"the owner's CLI": p.owner(t, "inspect", input),
		"the role's CLI":  peer.run(t, fields{"tool": "delivery_inspect", "input": input}, true),
		"MCP":             peer.run(t, fields{"mcp": "delivery_inspect", "input": input}, true),
	} {
		if got := decode(surface, text); !proto.Equal(want, got) {
			t.Fatalf("%s differs through %s:\nwant %v\ngot  %v", part, surface, want, got)
		}
	}
	return want
}

// The owner and the Shipper read one stopped Release. The daemon, the CLI and
// MCP show the same receipts, health and reason, and still do after the
// controller is killed and started again.
func TestAssuranceSurfacesAgree(t *testing.T) {
	p := newDeliveryProject(t)
	p.extra = p.target + "-everyone"
	p.policy(t, p.canary(
		fields{"command": []string{p.target}},
		fields{"name": "smoke", "argv": []string{p.shell, "-c", "echo broken"}, "expect": "ready"},
	))
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.accepted(t, p.started(t, "list", "list"), repairList)
	shipper := p.role(t, "list", "Shipper", "accepted")
	shipper.act(t, "install", "publish", p.target)

	check := func() []*v1.Effect {
		t.Helper()
		batch := p.surfaces(t, shipper, "shipping", "").Shipping.Batches[0]
		if batch.Released || batch.Health != "failed" || !strings.Contains(batch.Waiting, "stopped") {
			t.Fatalf("want a stopped and unhealthy canary: %v", batch)
		}
		if a := p.surfaces(t, shipper, "acceptance", "list-candidate").Acceptance; !a.Accepted {
			t.Fatalf("a failed probe changed acceptance: %v", a)
		}
		r := p.surfaces(t, shipper, "releases", "").Design.Releases[0]
		if len(r.Attempts) != 1 || !r.Attempts[0].Confirmed || r.Attempts[0].Destination != p.target {
			t.Fatalf("want the one confirmed canary: %v", r)
		}
		return r.Attempts
	}
	before := check()
	killOrreryd(t, daemon)
	daemon = p.startOrreryd(t, true)
	if after := check(); !proto.Equal(before[0], after[0]) {
		t.Fatalf("the restart changed the receipt:\n%v\n%v", before[0], after[0])
	}
	if _, err := os.Stat(p.extra); !os.IsNotExist(err) {
		t.Fatal("published past the failed canary")
	}
}
