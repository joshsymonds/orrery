package integration_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func (p *deliveryProject) direct(t *testing.T, revision string) *deliveryPeer {
	t.Helper()
	p.agree(t)
	director := p.next(t, "Director", "agreement")
	director.act(
		t,
		"commission",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Repair empty list",
			"blueprints": []string{"empty", "populated"},
			"owned":      []string{"list", "example"},
			"revision":   revision,
		},
	)
	director.finish(t, "done", "Commissioned render")
	return p.next(t, "Engineer", "commission")
}

func (d *deliveryPeer) commit(t *testing.T, script string) string {
	t.Helper()
	d.run(
		t,
		fields{
			"argv": []string{
				"sh",
				"-ec",
				script + "\ngit add -A\ngit -c user.name=Example -c user.email=writer@example.test commit -qm work",
			},
		},
		true,
	)
	return d.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true)
}

func (d *deliveryPeer) example(t *testing.T, id string, argv []string, exit int32, output string) string {
	t.Helper()
	obs := d.act(t, id, "capture", fields{"argv": argv, "blueprints": []string{"empty", "populated"}}).Observation
	if obs == nil || obs.ExitCode == nil || *obs.ExitCode != exit || strings.TrimSpace(obs.Evidence.Text) != output ||
		obs.Actor != d.Session ||
		obs.Revision == "" ||
		obs.Origin != "capture" {
		t.Fatalf("wrong execution observation for %s: %v", id, obs)
	}
	return obs.Id
}

func (p *deliveryProject) repair(t *testing.T) string {
	t.Helper()
	e := p.direct(t, "")
	e.example(t, "before", []string{"./list"}, 0, "[null]")
	e.example(t, "control", []string{"./list", "3"}, 0, "[3]")
	e.run(t, fields{"argv": []string{"sh", "-ec", `echo 'test "$(./list)" = "[]"' > example`}}, true)
	e.example(t, "red", []string{"sh", "example"}, 1, "")
	_, before := p.request(t, "Inspect", fields{"designId": "list", "part": "observations", "id": "red"})
	if !strings.Contains(before, "uncommitted") {
		t.Error("missing uncommitted input qualification")
	}
	commit := e.commit(t, `sed -i 's/:-null/-/' list`)
	e.example(t, "green", []string{"sh", "example"}, 0, "")
	e.example(t, "empty", []string{"./list"}, 0, "[]")
	e.example(t, "preserved", []string{"./list", "3"}, 0, "[3]")
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Both examples passed")
	return commit
}

func (p *deliveryProject) accept(t *testing.T) {
	t.Helper()
	reviewer := p.next(t, "Reviewer", "candidate")
	challenge := reviewer.act(
		t,
		"challenge",
		"observe",
		fields{"text": "Source interpolates argument one verbatim, preserving -7"},
	).Id
	reviewer.act(
		t,
		"conforms",
		"finding",
		fields{
			"text":         "Negative number preserved",
			"observations": []string{challenge},
			"blueprints":   []string{"populated"},
		},
	)
	if _, err := os.Stat(p.target); !os.IsNotExist(err) {
		t.Fatal("published before Review")
	}
	reviewer.finish(t, "accepted", "Conforms including negatives")
}

func (p *deliveryProject) ship(t *testing.T) *deliveryPeer {
	t.Helper()
	return p.publishAccepted(t, p.next(t, "Shipper", "accepted"))
}

func (p *deliveryProject) publishAccepted(t *testing.T, shipper *deliveryPeer) *deliveryPeer {
	t.Helper()
	if _, err := os.Stat(p.target); !os.IsNotExist(err) {
		t.Fatal("published without Shipper")
	}
	receipt := shipper.act(t, "install", "publish", p.target)
	if !receipt.GetEffect().GetConfirmed() {
		t.Fatalf("missing receipt %v", receipt)
	}
	shipper.finish(t, "released", "Installed CLI")
	director := p.next(t, "Director", "released")
	state := p.inspect(t, 0).Design
	if len(state.Releases) != 1 || !state.Releases[0].Released || state.Delivered != nil {
		t.Fatalf("Release must precede fulfillment %v", state)
	}
	return director
}

func (p *deliveryProject) fulfill(t *testing.T, d *deliveryPeer) *v1.Design {
	t.Helper()
	ids := make([]string, 0, 2)
	for _, x := range []struct {
		args     []string
		want, id string
	}{{nil, "[]", "empty"}, {[]string{"3"}, "[3]", "populated"}} {
		b, err := exec.CommandContext(t.Context(), p.target, x.args...).Output()
		if err != nil || strings.TrimSpace(string(b)) != x.want {
			t.Fatalf("installation %q: %v", b, err)
		}
		r := d.act(
			t,
			"installed-"+x.id,
			"capture",
			fields{
				"release":     "fixed",
				"destination": p.target,
				"argv":        append([]string{p.target}, x.args...),
				"blueprints":  []string{x.id},
			},
		)
		if strings.TrimSpace(r.GetObservation().GetEvidence().GetText()) != x.want {
			t.Fatalf("installed capture %v", r)
		}
		ids = append(ids, r.Observation.Id)
	}
	decision := fields{
		"releases":     []string{"fixed"},
		"observations": ids,
		"explanation":  "Installed CLI meets both examples",
	}
	result := d.act(t, "delivered", "fulfill", decision)
	if again := d.act(t, "delivered", "fulfill", decision); again.Version != result.Version {
		t.Fatal("replayed fulfillment changed version")
	}
	d.finish(t, "done", "Verified both outputs")
	return p.until(t, func(state *v1.Design) bool {
		return state.Delivered != nil && state.Invocations[len(state.Invocations)-1].Status == "done"
	})
}

func (p *deliveryProject) journey(t *testing.T) {
	t.Helper()
	commit := p.repair(t)
	p.accept(t)
	state := p.fulfill(t, p.ship(t))
	_, finding := p.request(t, "Inspect", fields{"designId": "list", "part": "findings", "id": "conforms"})
	if !strings.Contains(finding, commit) || !strings.Contains(finding, "unixMillis") {
		t.Error("Finding lacks its subject revision or time", finding)
	}
	if len(state.Invocations) != 5 || len(state.Changes) != 1 || len(state.Changes[0].Commission.Blueprints) != 2 ||
		len(state.Assignments) != 0 ||
		len(state.Candidates) != 1 ||
		state.Candidates[0].Revision != commit ||
		len(state.Candidates[0].Checks) != 0 ||
		len(state.Reviews) != 1 ||
		state.Reviews[0].Conclusion != v1.Conclusion_CONCLUSION_ACCEPTED ||
		len(state.Findings) != 1 ||
		len(state.Releases[0].Attempts) != 1 ||
		len(state.Delivered.Observations) != 2 {
		t.Fatalf("direct history %v", state)
	}
}
