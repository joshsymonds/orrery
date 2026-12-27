package delivery

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// pins gives a site whose hosts switch by themselves to what the pin names.
// proven says whether the end of its command proves that nothing writes later.
func pins(t *testing.T, proven, exposes bool) (*site, *receiver) {
	t.Helper()
	w := newSite(t)
	inbox := w.alerted()
	bindings, _ := w.policy["bindings"].([]any)
	change, _ := bindings[0].(map[string]any)
	writes, _ := change["writes"].([]any)
	pin := map[string]any{"kind": "pin", "id": "fleet", "action": "publish", "optional": true}
	if exposes {
		pin["exposes"] = []any{map[string]any{"resource": "service:main", "how": "an ordinary switch"}}
	}
	change["writes"] = append(writes, pin)
	change["synchronous"] = proven
	w.set("fleet", "c1")
	w.set("canary", "v1")
	w.set("main", "v1")
	w.agree()
	return w, inbox
}

const pinWarning = "service:main can still pick this version up from pin:fleet by an ordinary switch"

// Nobody knows whether the pin moved, so the owner hears what may follow it.
func TestUnknownPinWarnsToo(t *testing.T) {
	w, inbox := pins(t, false, true)
	w.set("skip-fleet", "")
	w.owing("pin:fleet", "service:main")
	w.permit("list", "go", &v1.ShippingInstruction{}, "publish pin fleet")
	w.shipping("pin", w.proposal("pin", "pin", "fleet", "publish", "c1", "c2"))
	w.in("list", "pin", transitionStopped, "no proof")
	i := w.incident("list")
	if len(i.Published) != 0 || len(i.Exposures) != 1 || i.Exposures[0].Resource != "service:main" {
		t.Fatalf("want an unknown pin that exposes main: %v", i)
	}
	if body := inbox.one().Body; !strings.Contains(body, pinWarning) {
		t.Fatalf("the alert does not warn: %s", body)
	}
}

// The hosts of a published pin are at risk before anybody planned their own
// operations, and also after the Design that published it was withdrawn.
func TestPinWarnsBeforeItsHostsArePlanned(t *testing.T) {
	w, inbox := pins(t, true, true)
	w.owing("service:canary", "service:main")
	w.permit("list", "go", &v1.ShippingInstruction{}, "publish pin fleet")
	w.shipping("pin", w.proposal("pin", "pin", "fleet", "publish", "c1", "c2"))
	w.in("list", "pin", transitionDone, "")
	w.returns(blocked)
	i := w.incident("list")
	if !slices.Equal(i.Published, []string{"pin:fleet"}) || len(i.Exposures) != 1 {
		t.Fatalf("want the pin and who follows it: %v", i)
	}
	if body := inbox.one().Body; !strings.Contains(body, pinWarning) {
		t.Fatalf("the alert does not warn: %s", body)
	}
	w.edit("list", func(s *state) { s.Execution = withdrawn })
	w.settle()
	if i = w.incident("list"); i.Resolved != 0 || len(i.Exposures) != 1 {
		t.Fatalf("the withdrawal hides who still follows the pin: %v", i)
	}
}

// A command without a proof of its end can still write. Closing its Design does
// not end that, so the incident stays until somebody settles it.
func TestClosedDesignKeepsItsUnknownWrite(t *testing.T) {
	w, inbox := pins(t, false, false)
	w.set("skip-fleet", "")
	w.owing("pin:fleet")
	w.permit("list", "go", &v1.ShippingInstruction{}, "publish pin fleet")
	w.shipping("pin", w.proposal("pin", "pin", "fleet", "publish", "c1", "c2"))
	w.in("list", "pin", transitionStopped, "no proof")
	w.edit("list", func(s *state) {
		s.Execution = withdrawn
		for _, i := range s.Invocations {
			i.State = ended
		}
		s.Observations = append(s.Observations, &v1.Observation{Id: "ended", UnixMillis: time.Now().UnixMilli()})
	})
	w.settle()
	if i := w.incident("list"); i.Resolved != 0 || inbox.one().Id != i.Alert || w.finished(w.state("list")) {
		t.Fatalf("the unknown write is forgotten: %v", i)
	}
	if err := w.decide("settle", &v1.RolloutDecision{
		Candidate: "list-candidate", Transition: "pin", Reason: "The run has ended", Settled: "ended",
	}); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if i := w.incident("list"); i.Resolved == 0 || !w.finished(w.state("list")) {
		t.Fatalf("a settled write keeps its closed Design busy: %v", i)
	}
}

// The Release may be published while an operation of it is still paused. Only a
// Shipper can end the pause, so the owner can start one, however the last ended.
func TestPauseOutlivesThePublication(t *testing.T) {
	for name, fault := range map[string]string{"returned": "", "failed": "the provider failed"} {
		t.Run(name, func(t *testing.T) {
			w := newSite(t)
			w.set("api", "v1")
			w.set("web", "v1")
			w.agree()
			w.owing("service:api")
			w.shipping("api", w.proposal("api", "service", "api", "deploy", "v1", "v2"))
			w.shipping("web", w.proposal("web", "service", "web", "deploy", "v1", "v2"))
			w.refreshed("trigger", &v1.GuidanceRefresh{Reassess: []string{"service:web"}})
			w.permitAll()
			w.in("list", "api", transitionDone, "")
			if !w.released("list").Released {
				t.Fatal("the audience has everything, and the Release is not published")
			}
			last := w.shipper().Id
			w.edit("list", func(s *state) { s.invocation(last).Fault = fault })
			w.returns(blocked)
			w.directed()
			w.settle()
			all := w.state("list").Incidents
			i := all[len(all)-1]
			if i.Resolved != 0 || i.Condition != incidentUnresolved || i.Destination != "service:web" {
				t.Fatalf("want the paused operation: %v", i)
			}
			w.edit("list", func(s *state) {
				if err := s.retry(action(t, i, "retry").GetRetry()); err != nil {
					t.Error(err)
				}
			})
			w.settle()
			if next := w.shipper(); next.Id == last || next.State == ended {
				t.Fatalf("no other Shipper got the pause: %v", next)
			}
			w.refreshed("resume", &v1.GuidanceRefresh{Resume: []string{"service:web"}})
			w.in("list", "web", transitionDone, "")
		})
	}
}

// Two Designs ship one commit without a combination, and the one that carries
// the Release hears of the stop first. The other's Director is told as well.
func TestSharedCommitStopReachesEveryDirector(t *testing.T) {
	y := newYard(t)
	y.alerted()
	y.staged("app", "rest")
	y.fails()
	y.agree()
	shared := y.commit(y.base, map[string]string{"list": shippedList})
	for _, design := range []string{"list", "notes"} {
		y.design(design, shared, y.to("app", "rest"))
	}
	y.settle()
	host := y.lane().Batches[0].Host
	y.publish(host)
	y.settle()
	y.settle()
	for _, design := range []string{"list", "notes"} {
		if i := y.incident(design); i.Resolved != 0 || !i.Directed || y.directors(design) != 1 {
			t.Errorf("%s: %d Directors know of %v", design, y.directors(design), i)
		}
	}
}

// A Candidate whose first Release was taken back ships again with another
// Design. The stop belongs to the batch that it happened in.
func TestStopBelongsToTheCurrentRelease(t *testing.T) {
	y := newYard(t)
	y.alerted()
	y.staged("app", "rest")
	y.install("app", oldList)
	y.part("app", "rollback")["approvals"] = []string{"grant"}
	y.fails()
	y.agree()
	shared := y.commit(y.base, map[string]string{"list": shippedList})
	y.design("list", shared, y.to("app", "rest"))
	y.settle()
	y.publish("list")
	y.settle()
	if err := y.answers("back", action(t, y.incident("list"), "restore")); err != nil {
		t.Fatal(err)
	}
	y.settle()
	first := y.incident("list")
	if first.Resolved == 0 || len(first.Published) != 0 || !slices.Equal(first.Restored, y.paths("app")) {
		t.Fatalf("the incident does not say where the Release is: %v", first)
	}
	<-time.After(2 * time.Millisecond) // The grant is a later decision than the rollback.
	if err := y.grant("again", false, "app", "rest"); err != nil {
		t.Fatal(err)
	}
	y.design("notes", shared, y.to("app", "rest"))
	y.settle()
	y.publish(y.lane().Batches[len(y.lane().Batches)-1].Host)
	y.settle()
	y.settle()
	all := y.state("list").Incidents
	last := all[len(all)-1]
	batch := y.lane().Batches[len(y.lane().Batches)-1]
	if len(all) != 2 || last.Batch != batch.Id || len(last.Designs) != 2 {
		t.Fatalf("want the stop under %s: %v", batch.Id, all)
	}
	if i := y.incident("notes"); i.Id != last.Id {
		t.Fatalf("the other Design does not know the stop: %v", i)
	}
}

// A watch that needs no controller can tell the owner first. The controller asks for its receipt with the ID of the
// incident, and then records the stop without a second page. Without a receipt the owner is paged.
func TestOwnerHearsOfAStopOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		answer string
		pages  int
	}{
		"told":           {`echo told`, 0},
		"sending":        {"", 0},
		"not told":       {`true`, 1},
		"no answer":      {`echo told; exit 1`, 1},
		"another answer": {`echo "told by nobody"`, 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSite(t)
			inbox := w.alerted()
			if name == "sending" {
				tc.answer = "if test $(wc -l <" + w.world + "/asked) = 1; then echo pending; else echo told; fi"
			}
			w.write("tools/watch", "#!/bin/sh\necho \"$ORRERY_INCIDENT\" >>"+w.world+"/asked\n"+tc.answer+"\n")
			bindings, _ := w.policy["bindings"].([]any)
			w.policy["bindings"] = append(bindings, map[string]any{"id": "watch", "command": []string{"./tools/watch"}})
			w.set("api", "v1")
			w.set("smoke", "down")
			w.agree()
			w.owing("service:api")
			w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
			up := w.looks(w.proposal("up", "service", "api", "deploy", "v1", "v2"), "smoke")
			up.Told = &v1.CommandUse{Binding: "watch"}
			operation := w.shipping("up", up)
			w.in("list", "up", transitionStopped, "smoke")
			asked := operation + "/stopped/0"
			if name == "sending" {
				w.settle()
				asked += "\n" + asked
			}
			w.has("asked", asked)
			inbox.wantPages(tc.pages)
			if i := w.incident("list"); (i.Elsewhere != nil) != (tc.pages == 0) || i.Alerted == 0 {
				t.Fatalf("the incident is %v", i)
			}
		})
	}
}

// The supervisor can finish after the adapter lost its reply. Its stop must
// disappear together with the unknown result, even if the controller restarts.
func TestSettledWriterResolvesIncident(t *testing.T) {
	w := newSite(t)
	inbox := w.alerted()
	w.write("tools/change", changeTool+"exit 75\n")
	w.set("api", "v1")
	w.set("skip-api", "")
	w.agree()
	w.owing("service:api")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	op := w.shipping("up", w.proposal("up", "service", "api", "deploy", "v1", "v2"))
	w.in("list", "up", transitionStopped, "supervisor")
	first := w.incident("list")
	inbox.wantPages(1)
	w.set("api", "v2")
	w.yard.restart(inbox)
	w.settle()
	w.in("list", "up", transitionStopped, "supervisor")
	w.edit("list", func(s *state) {
		s.Observations = append(s.Observations, &v1.Observation{Id: "ended", UnixMillis: time.Now().UnixMilli()})
	})
	if err := w.decide("settle", &v1.RolloutDecision{
		Candidate: "list-candidate", Transition: "up", Reason: "The supervisor ended", Settled: "ended",
	}); err != nil {
		t.Fatal(err)
	}
	w.yard.restart(inbox)
	w.settle()
	if p := w.in("list", "up", transitionDone, ""); len(p.Next) != 0 {
		t.Errorf("offered %v after complete settlement", p.Next)
	}
	if i := w.incident("list"); i.Id != first.Id || i.Resolved == 0 || i.Settled == 0 || !i.Recovered {
		t.Errorf("stale incident after settlement: %v", i)
	}
	if err := w.claims(t.Context(), func(held map[string]*v1.ResourceClaim) error {
		if held["service:api"].GetOperation() == op {
			t.Error("finished writer still claims api")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	inbox.wantPages(1)
	w.writes(1)
}

// Run the project's told adapter against a live watch whose receiver accepted
// the test, then rejected the page. The inbox must not defer forever.
func TestWatchRejectionHandsBackThePage(t *testing.T) {
	w := newSite(t)
	inbox := w.alerted()
	adapter, err := os.ReadFile("../../.orrery/helpers/fleet/orrery-rollout")
	if err != nil {
		t.Fatal(err)
	}
	w.write("tools/adapter", string(adapter))
	w.write("tools/status", `#!/bin/sh
echo "$ORRERY_INCIDENT" >`+w.world+`/asked
printf '{"request":{"incident":"%s"},"outcome":"armed","running":true,"test":{"delivered":true},' "$ORRERY_INCIDENT"
cat `+w.world+`/notice
`)
	w.write("tools/config", `{"state":"`+w.world+`","seconds":60,"fleet":["./tools/status"],"probe":{}}`)
	bindings, _ := w.policy["bindings"].([]any)
	w.policy["bindings"] = append(bindings, map[string]any{
		"id": "watch", "command": []string{"./tools/adapter", "--bindings", "tools/config", "told", "watcher"},
	})
	w.set("api", "v1")
	w.set("smoke", "down")
	w.set("notice", `"notification":{"attempts":1,"delivered":false,"problem":"rejected"},"sending":true}`)
	w.agree()
	w.owing("service:api")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	up := w.looks(w.proposal("up", "service", "api", "deploy", "v1", "v2"), "smoke")
	up.Told = &v1.CommandUse{Binding: "watch"}
	op := w.shipping("up", up)
	w.in("list", "up", transitionStopped, "smoke")
	w.has("asked", op+"/stopped/0")
	inbox.wantPages(0)
	w.set("notice", `"notification":{"attempts":2,"delivered":false,"problem":"rejected"},"sending":false}`)
	for range 2 {
		w.yard.restart(inbox)
		w.settle()
	}
	inbox.wantPages(1)
	if i := w.incident(
		"list",
	); i.Id != op+"/stopped/0" || i.Alerted == 0 || i.Elsewhere != nil ||
		i.Alert != inbox.one().Id {
		t.Fatalf("wrong incident after handoff: %v", i)
	}
}
