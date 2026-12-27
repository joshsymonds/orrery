package integration_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Script the judgement, use real role sessions, command workers and fleet
// supervisors. The simulated store has all three build inputs from the start.
func TestDeliveryMandateFleet(t *testing.T) {
	p := newDeliveryProject(t)
	site := newFleetSiteOf(t, fleetCanary, fleetController, "alternate")
	for _, v := range []string{"0", "2", "3"} {
		site.add(t, v)
	}
	site.install(t, "0")
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	const mandate = "Deliver accepted fleet releases. Preserve session data."
	for _, v := range []string{"2", "3"} {
		if v == "3" {
			site.write(t, "", "offline-"+fleetCanary)
		}
		id := "job" + v
		a := p.agreement()
		a["designId"], a["publication"] = id, "PUBLICATION_REQUIRED"
		a["constraints"] = "Keep existing users connected."
		a["intent"] = "Ship the repaired list to the online fleet"
		delete(a, "artifact")
		delete(a, "destinations")
		p.agreed(t, a)
		if v == "2" {
			if code, body := p.request(t, "Control", fields{
				"designId": id, "generation": "1", "operationId": "deliver",
				"shipping": fields{"repository": true, "mandate": true, "text": mandate},
			}); code != 200 {
				t.Fatalf("project mandate got %d %s", code, body)
			}
		}
		d := p.role(t, id, "Director", "agreement")
		d.act(
			t,
			"commission",
			"commission",
			fields{
				"id":         "render",
				"objective":  "Repair the list",
				"blueprints": []string{"empty", "populated"},
				"owned":      []string{"."},
			},
		)
		d.finish(t, "done", "Commissioned")
		rev := p.accepted(t, p.role(t, id, "Engineer", "commission"), repairList+"; echo "+v+" >version")
		ship := p.role(t, id, "Shipper", "discover")
		if !strings.Contains(ship.Prompt, "mandate") || !strings.Contains(ship.Prompt, "readback") {
			t.Fatal(ship.Prompt)
		}
		if !strings.Contains(ship.Prompt, "job2/deliver") || !strings.Contains(ship.Prompt, mandate) ||
			!strings.Contains(ship.Prompt, "Keep existing users connected.") {
			t.Fatal(ship.Prompt)
		}
		members := site.online(t, ship)
		ship.notice(t, "Release admitted")
		p.await(t, id, func(d *v1.Design) bool { return len(d.Releases) > 0 && d.Releases[0].Batch != "" })
		// The scripted build stamps the exact accepted checkout into the simulated package.
		ship.act(
			t,
			"build",
			"capture",
			fields{
				"argv": []string{
					"sh",
					"-ec",
					"git rev-parse HEAD > " + quoted(site.path("store", "orrery-"+v, "share/orrery/commit")),
				},
			},
		)
		pkg := site.viaShipper(t, ship, "package", members[0], fields{"configRef": fleetConfig(v), "revision": rev, "permit": fleetPermit(id)}, false, "package").
			want(t, "ready", 0)
		after := make([]fields, 0, len(members))
		for _, host := range members {
			prep := site.viaShipper(t, ship, "prepare-"+host, host, fields{"configRef": fleetConfig(v), "package": pkg.Package}, false, "prepare").
				want(t, "ready", 0)
			opID := id + "-" + host
			op := site.operation(host, opID, prep, fleetHealthy)
			op["rollout"], op["after"], op["incident"] = id, after, opID
			delete(op, "supervised")
			if host == fleetController {
				watch := fields{
					"id":        fleetWatch(op),
					"incident":  opID,
					"host":      host,
					"operation": opID,
					"deadline":  time.Now().Add(2 * fleetHealthy).UnixMilli(),
				}
				site.viaShipper(t, ship, "arm", members[0], watch, false, "watch-arm").want(t, "armed", 0)
				op["watch"] = fields{"host": members[0], "id": fleetWatch(op)}
			}
			site.viaShipper(t, ship, opID, host, op, false, "switch")
			if host == fleetController {
				killOrreryd(t, daemon)
				site.settled(t, host, opID).want(t, "healthy", 0)
				daemon = p.startOrreryd(t, true)
				site.viaShipper(t, ship, opID, host, op, false, "switch")
			} else {
				site.settled(t, host, opID).want(t, "healthy", 0)
			}
			got := site.viaShipper(t, ship, "seen-"+host, host, nil, true, "observe")
			if got.Now == nil || !got.Now.Healthy || got.Now.Package != pkg.Package["path"] {
				t.Fatalf("wrong running process on %s: %+v", host, got.Now)
			}
			ship.act(
				t,
				"proof-"+host,
				"confirm",
				fields{
					"destination": "service:" + host,
					"observation": "seen-" + host,
					"explanation": "Running process matches the package of " + rev,
					"health":      "healthy",
				},
			)
			after = append(after, fields{"host": host, "operation": opID})
		}
		r := p.surfaces(t, ship, "releases", "").Design.Releases[0]
		if !r.Released || len(r.Attempts) != len(members) {
			t.Fatal(r)
		}
		ship.finish(t, "released", "Every selected service runs the accepted revision")
		d = p.role(t, id, "Director", "released")
		d.act(
			t,
			"done",
			"fulfill",
			fields{
				"releases":    []string{id + "-candidate"},
				"explanation": "Independent process observations match the selected scope",
			},
		)
		d.finish(t, "done", "Delivered")
		p.await(t, id, func(d *v1.Design) bool { return d.Delivered != nil })
		if v == "2" {
			wantExit(t, daemon.stop(t), 0)
			daemon = p.startOrreryd(t, true)
		}
	}
	site.wantEffects(t, map[string]int{"switch canary": 1, "switch alternate": 2, "switch controller": 2})
}

func (s *fleetSite) online(t *testing.T, ship *deliveryPeer) []string {
	t.Helper()
	hosts := []string{fleetCanary, "alternate", fleetController}
	members := make([]fields, 0, len(hosts))
	var online []string
	for _, host := range hosts {
		got := ship.act(
			t,
			"online-"+host,
			"capture",
			fields{"argv": []string{"test", "!", "-e", s.path("offline-" + host)}, "readback": true},
		)
		m := fields{"target": "service:" + host, "state": "AUDIENCE_STATE_REQUIRED"}
		if got.Observation.GetExitCode() == 0 {
			online = append(online, host)
		} else {
			m["state"], m["reason"] = "AUDIENCE_STATE_EXCLUDED", "offline at selection"
		}
		members = append(members, m)
	}
	ship.act(t, "resolve", "audience", fields{"members": members, "source": "disposable fleet status probes"})
	return online
}

func (s *fleetSite) viaShipper(
	t *testing.T,
	ship *deliveryPeer,
	id, host string,
	input any,
	read bool,
	args ...string,
) fleetAnswer {
	t.Helper()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	cmd := s.command(t, host, s.tool, append([]string{"--config", s.config, "--host", host}, args...)...)
	script := fmt.Sprintf(
		"printf '%%s' %s | env -i %s %s",
		quoted(string(data)),
		shellWords(cmd.Env),
		shellWords(cmd.Args),
	)
	out := ship.act(t, id, "capture", fields{"argv": []string{"sh", "-c", script}, "readback": read})
	o := out.Observation
	var answer fleetAnswer
	if err = json.Unmarshal([]byte(o.Evidence.Text), &answer); err != nil {
		t.Fatalf("%s: %v %v", id, err, o)
	}
	answer.Code = int(o.GetExitCode())
	return answer
}
