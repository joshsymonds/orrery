package delivery

import (
	"os"
	"os/exec"
	"path/filepath"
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

func watchedStop(t *testing.T, status, notice string) (*site, *receiver, string) {
	t.Helper()
	w := newSite(t)
	inbox := w.alerted()
	adapter, err := os.ReadFile("../../.orrery/helpers/fleet/orrery-rollout")
	if err != nil {
		t.Fatal(err)
	}
	w.write("tools/adapter", string(adapter))
	w.write("tools/status", "#!/bin/sh\nworld="+w.world+"\n"+status)
	w.write("tools/config", `{"state":"`+w.world+`","seconds":60,"fleet":["./tools/status"],"probe":{}}`)
	bindings, _ := w.policy["bindings"].([]any)
	w.policy["bindings"] = append(bindings, map[string]any{
		"id": "watch", "command": []string{"./tools/adapter", "--bindings", "tools/config", "told", "watcher"},
	})
	w.set("api", "v1")
	w.set("smoke", "down")
	w.set("notice", notice)
	w.agree()
	w.owing("service:api")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	up := w.looks(w.proposal("up", "service", "api", "deploy", "v1", "v2"), "smoke")
	up.Told = &v1.CommandUse{Binding: "watch"}
	op := w.shipping("up", up)
	w.in("list", "up", transitionStopped, "smoke")
	return w, inbox, op + "/stopped/0"
}

// Run the project's told adapter against a live watch whose receiver accepted
// the test, then rejected the page. The inbox must not defer forever.
func TestWatchRejectionHandsBackThePage(t *testing.T) {
	w, inbox, id := watchedStop(t, `
if [ "$3" = watch-inbox ]; then
	echo "$ORRERY_INCIDENT" >"$world/taken"
	echo '{"outcome":"transferred"}'
	exit
fi
echo "$ORRERY_INCIDENT" >"$world/asked"
printf '{"request":{"incident":"%s"},"outcome":"armed","running":true,"test":{"delivered":true},' "$ORRERY_INCIDENT"
cat "$world/notice"
`, `"notification":{"attempts":1,"delivered":false,"problem":"rejected"},"sending":true}`)
	w.has("asked", id)
	inbox.wantPages(0)
	w.set("notice", `"notification":{"attempts":2,"delivered":false,"problem":"rejected"},"sending":false}`)
	for range 2 {
		w.yard.restart(inbox)
		w.settle()
	}
	inbox.wantPages(1)
	w.has("taken", id)
	if i := w.incident(
		"list",
	); i.Id != id || i.Alerted == 0 || i.Elsewhere != nil ||
		i.Alert != inbox.one().Id {
		t.Fatalf("wrong incident after handoff: %v", i)
	}
}

// Hold the idle status response until the actual watch has checked the empty
// inbox and received its delivery receipt. No sleeps or shared receiver.
func TestWatchIdleReply(t *testing.T) {
	fleet := filepath.Join(t.TempDir(), "fleet")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", fleet, "../../scripts/delivery/fleet").
		CombinedOutput(); err != nil {
		t.Fatalf("build watch: %v %s", err, out)
	}
	for name, notice := range map[string]string{
		"grace": `"read":1`,
		"retry": `"read":1,"notification":{"attempts":1,"problem":"rejected"},"retryAt":1`,
	} {
		t.Run(name, func(t *testing.T) {
			w, inbox, id := watchedStop(t, `
set -eu
cd "$world"
id=$4
watch() { `+fleet+` --config fleet.json --host watcher "$1" "$id"; }
if [ ! -f fleet.json ]; then
	mkdir watches
	cat >fleet.json <<JSON
{"defaults":{"state":"$world","current":"unused","profile":"unused","services":[{}]},
 "hosts":{"watcher":{"inbox":["sh","inbox"],"receiver":["sh","receiver"]},"controller":{"reach":["sh","status"]}}}
JSON
	echo 'echo checked >>checks; exit 1' >inbox
	cat >receiver <<SH
cat >/dev/null
echo "$ORRERY_INCIDENT" >>phone-log
echo '{"id":"$ORRERY_INCIDENT","receipt":"accepted"}'
SH
	echo "echo '{\"outcome\":\"failed\",\"operation\":{\"id\":\"op\",\"incident\":\"$ORRERY_INCIDENT\"}}'" >status
	echo "{\"request\":{\"id\":\"$4\",\"incident\":\"$ORRERY_INCIDENT\",\"operation\":\"op\",\"host\":\"controller\"},\"outcome\":\"armed\",\"running\":true,\"sending\":false,$(cat notice)}" >idle
	cp idle "watches/$4.json"
	watch watch-run >/dev/null
	cat idle
else
	watch "$3"
fi
`, notice)
			w.has("checks", "checked")
			w.has("phone-log", id)
			w.yard.restart(inbox)
			w.settle()
			inbox.wantPages(0)
			i, open := w.incident("list"), inbox.open()
			if i.Id != id || i.Elsewhere == nil || i.Alerted == 0 || len(open) != 1 || !open[0].Quiet ||
				open[0].Id != i.Alert {
				t.Fatalf("watch delivery did not reconcile: %v, alerts %v", i, open)
			}
		})
	}
}

// The controller must reject late evidence even without an incident ID.
// Both Releases have the same target. B's supervisor may still restore v1.
func TestLateSettlementAtController(t *testing.T) {
	w := newSite(t)
	inbox := w.alerted()
	w.write("tools/change", changeTool+`
if [ -e "$world/skip-api" ]; then exit 3; fi
exit 75
`)
	w.set("api", "v1")
	w.set("skip-api", "")
	w.agree()
	for _, design := range []string{"list", "notes"} {
		w.start(design)
		w.permit(design, "go", &v1.ShippingInstruction{}, "deploy service api")
	}
	w.propose("list", w.plan("first", w.change("service", "api", "deploy", "v1", "v2")))
	w.settle()
	w.in("list", "first", transitionStopped, "exited with 3")
	stop := w.incident("list").Id
	if err := os.Remove(filepath.Join(w.world, "skip-api")); err != nil {
		t.Fatal(err)
	}
	w.propose("notes", w.plan("other", w.change("service", "api", "deploy", "v1", "v2")))
	w.settle()
	w.in("notes", "other", transitionStopped, "supervisor")
	w.has("api", "v2")
	w.yard.restart(inbox)
	w.edit("list", func(s *state) {
		s.Observations = append(s.Observations, &v1.Observation{Id: "ended", UnixMillis: time.Now().UnixMilli()})
	})
	refusedWith(
		t,
		w.decide(
			"late",
			&v1.RolloutDecision{Candidate: "list-candidate", Transition: "first", Reason: "A ended", Settled: "ended"},
		),
		"already settled",
	)
	w.set("api", "v1")
	w.settle()
	w.in("list", "first", transitionStopped, "exited with 3")
	if i := w.incident(
		"list",
	); i.Id != stop || i.Resolved != 0 ||
		len(w.ledgerOf("list").Transitions[0].Receipts) != 0 {
		t.Fatalf("lost stop or credited B: %v", i)
	}
	w.writes(2)
	inbox.wantPages(2)
}
