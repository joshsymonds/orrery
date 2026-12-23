package integration_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryJ1MalformedAfterFulfillment(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	live := d.act(
		t,
		"installed",
		"capture",
		fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}},
	)
	d.act(
		t,
		"delivered",
		"fulfill",
		fields{"releases": []string{"fixed"}, "observations": []string{live.Id}, "explanation": "Verified"},
	)
	d.send(t, fields{"return": fields{"invalid": true}, "rejectFurther": true})
	s := p.until(t, func(s *v1.Design) bool { return s.Invocations[len(s.Invocations)-1].State == "ended" })
	turns, err := os.ReadFile(filepath.Join(p.root, "turns"))
	if err != nil || len(strings.Fields(string(turns))) != 5 || s.Delivered == nil {
		t.Fatalf("model activity after Delivered: %q %v", turns, err)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ11Replaced(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	if err := os.WriteFile(p.target, []byte("#!"+p.shell+"\necho replacement\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	d.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"generation":  1,
				"operationId": "replaced",
				"capture":     fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}},
			},
		},
		false,
	)
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ6AcceptanceOnly(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"commission",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Fix list",
			"blueprints": []string{"empty", "populated"},
			"target":     "Accepted",
			"owned":      []string{"list"},
		},
	)
	d.finish(t, "done", "Acceptance only")
	e := p.next(t, "Engineer", "commission")
	e.commit(t, `sed -i 's/:-null/-/' list`)
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "For acceptance")
	p.accept(t)
	s := p.until(t, func(s *v1.Design) bool {
		return len(s.Reviews) > 0 && s.Reviews[0].Conclusion != 0 && len(s.Candidates[0].Checks) > 0
	})
	if len(s.Releases) != 0 || len(s.Invocations) != 3 {
		t.Fatal("acceptance-only commission started publication")
	}
	wantExit(t, daemon.stop(t), 0)
}
