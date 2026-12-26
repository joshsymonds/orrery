package integration_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// rolloutSite is a project that replaces its own two hosts. The hosts run real processes of the probe's fleet, and the
// fleet's helper and its supervisors decide when. Nix, the cache, systemd and ssh are simulated.
type rolloutSite struct {
	*probeFleet

	site *fleetSite
}

// quoted is one word of a shell command.
func quoted(word string) string { return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'" }

func shellWords(words []string) string {
	out := make([]string, 0, len(words))
	for _, word := range words {
		out = append(out, quoted(word))
	}
	return strings.Join(out, " ")
}

// wrapper is a program with an environment and a beginning of its own, whoever calls it.
func (r *rolloutSite) wrapper(t *testing.T, name string, env []string, command string) string {
	t.Helper()
	path := r.site.path(name)
	writeFile(t, path, "#!"+r.shell+"\nexec env -i "+shellWords(env)+" "+command+"\n", 0o700)
	return path
}

func newRolloutSite(t *testing.T) *rolloutSite {
	t.Helper()
	// The site ends every process of its hosts last, so it comes first.
	site := newFleetSiteOf(t, probeCanary, testHost)
	r := &rolloutSite{newProbeFleet(t), site}
	r.record = filepath.Join(r.root, "records")
	for _, dir := range []string{r.record, filepath.Join(r.repo, ".orrery", "helpers", "fleet")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r.packs(t, "1", priorBuild)
	site.place(t, "1")

	supervise := r.command(t, "supervise")
	service := func(name, pid, exe string) fields {
		return fields{"name": name, "pid": []string{"cat", filepath.Join(r.root, pid+".pid")}, "exe": "bin/" + exe}
	}
	for host, services := range map[string][]fields{
		probeCanary: {service("node", "canary", "orrery")},
		testHost:    {service("orreryd", "orreryd", "orreryd"), service("node", "node", "orrery")},
	} {
		command := shellWords(supervise.Args) + ` "$@"`
		if host == probeCanary {
			// The canary reaches the controller's host over a stand-in for ssh, which passes one command string.
			command = quoted(r.shell) + " -c " + quoted("cd / && exec "+shellWords(supervise.Args))
		}
		site.write(t, "", host, "real")
		site.settings[host]["services"] = services
		site.settings[host]["probes"] = []fields{{
			"name": "continuity", "baseline": true, "seconds": 60,
			"argv": []string{r.wrapper(t, "probe-"+host, supervise.Env, command)},
		}}
	}
	site.configure(t)

	helper, err := os.ReadFile(filepath.Join("..", "..", ".orrery", "helpers", "fleet", "orrery-rollout"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(r.repo, ".orrery", "helpers", "fleet", "orrery-rollout"), string(helper), 0o700)
	fleet := site.command(t, testHost, site.tool, "--config", site.config, "--host", testHost)
	plan := filepath.Join(r.root, "plan.json")
	bindings, err := json.Marshal(fields{
		"state": site.path("rollouts"), "seconds": 120,
		"fleet": []string{r.wrapper(t, "fleet", fleet.Env, shellWords(fleet.Args)+` "$@"`)},
		"probe": fields{
			"command": supervise.Args[:1], "arguments": []string{"--plan", plan, "--record", r.record},
			"phases": fields{
				probeCanary: []string{"canary", "canary-restored"}, testHost: []string{"controller", "controller-restored"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, site.path("bindings.json"), string(bindings), 0o600)
	return r
}

// packs puts a version of the software into the simulated store, with real programs and the commit it was built from.
func (r *rolloutSite) packs(t *testing.T, version, revision string) {
	t.Helper()
	r.site.add(t, version)
	name := "orrery-" + version
	dir := r.site.path("store", name)
	r.site.write(t, revision, "store", name, "share/orrery/commit")
	r.site.remove(t, "store", name, "bin/orreryd")
	for program, source := range map[string]string{"orrery": "orrery", "orreryd": r.relay} {
		if err := os.Link(filepath.Join(os.Getenv(binDirEnv), source), filepath.Join(dir, "bin", program)); err != nil {
			t.Fatal(err)
		}
	}
	r.packages[revision] = dir
}

// ships fixes the plan that the owner's side writes before the canary's baseline.
func (r *rolloutSite) ships(t *testing.T, revision string) {
	t.Helper()
	r.packs(t, "2", revision)
	hosts, ok := r.plan["hosts"].(fields)
	if !ok {
		t.Fatal("the plan has no hosts")
	}
	for _, host := range []string{probeCanary, testHost} {
		one, known := hosts[host].(fields)
		if !known {
			t.Fatalf("the plan has no %s", host)
		}
		one["package"], one["revision"] = r.packages[revision], revision
	}
	r.command(t, "baseline")
}

func (r *rolloutSite) adapter(words ...string) []string {
	return append([]string{
		".orrery/helpers/fleet/orrery-rollout", "--bindings", r.site.path("bindings.json"),
	}, words...)
}

// governs has a policy that offers the adapter's operations, and asks for a queue of both hosts.
func (r *rolloutSite) governs(t *testing.T) {
	t.Helper()
	writes := func(id string, effect fields) fields {
		return fields{
			"id": id, "command": r.adapter(id), "enforces": true, "synchronous": true, "repeatable": true,
			"writes": []fields{effect},
		}
	}
	host := func(name string) fields { return fields{"path": "service:" + name, "publisher": "guarded-transition"} }
	r.policy(t, fields{
		"base":   "refs/heads/main",
		"stages": []fields{stage("canary", host(probeCanary)), stage("controller", host(testHost))},
		"bindings": []fields{
			writes("distribute", fields{"kind": "cache", "id": "orrery", "action": "publish"}),
			writes("switch", fields{"kind": "service", "id": "*", "action": "switch"}),
			writes("restore", fields{"kind": "service", "id": "*", "action": "restore"}),
			{"id": "read", "command": r.adapter("read")},
			{"id": "healthy", "command": r.adapter("healthy")},
		},
	})
}

const rollout = "rollout-1"

func (r *rolloutSite) distributes(to string) fields {
	return fields{
		"id": "distribute", "reason": "Both hosts take one build", "deadlineSeconds": 60,
		"apply": fields{"binding": "distribute", "args": []string{fleetConfig("2")}},
		"changes": []fields{{
			"kind": "cache", "id": "orrery", "action": "publish", "expect": "absent", "desired": to,
			"read": fields{"binding": "read", "args": []string{"cache", fleetConfig("2")}},
		}},
	}
}

func (r *rolloutSite) switches(host, to, after string, more ...string) fields {
	return fields{
		"id": host, "reason": "The next host", "deadlineSeconds": 200, "retrySeconds": 1, "after": []string{after},
		"apply": fields{"binding": "switch", "args": append([]string{rollout, fleetConfig("2")}, more...)},
		"changes": []fields{{
			"kind": "service", "id": host, "action": "switch", "expect": priorBuild, "desired": to,
			"read": fields{"binding": "read", "args": []string{"host", host}},
		}},
		"probes": []fields{{
			"name": "continuity", "expect": "healthy",
			"run": fields{"binding": "healthy", "args": []string{rollout, host}},
		}},
	}
}

// replaced waits until a host activates a build, and replaces its processes meanwhile, as the service manager would.
func (r *rolloutSite) replaced(t *testing.T, host, build string, replace func()) {
	t.Helper()
	r.site.appears(t, host, "replace")
	data, err := os.ReadFile(r.site.path(host, "replace"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(data)); got != r.packages[build] {
		t.Fatalf("%s activates %s, not %s", host, got, r.packages[build])
	}
	replace()
	r.site.write(t, "", host, "replaced")
}

// asked reads what the probe was asked and sent for one phase of a host operation.
func (r *rolloutSite) asked(t *testing.T, phase, operation string) (requests []supervisorRequest, commands int) {
	t.Helper()
	var record struct {
		Phases map[string][]struct {
			Request  *supervisorRequest `json:"request"`
			Commands []any              `json:"commands"`
		} `json:"phases"`
	}
	if err := json.Unmarshal(r.recorded(t), &record); err != nil {
		t.Fatal(err)
	}
	for _, attempt := range record.Phases[phase] {
		if attempt.Request != nil && attempt.Request.Operation == operation {
			requests, commands = append(requests, *attempt.Request), commands+len(attempt.Commands)
		}
	}
	return requests, commands
}

// Orrery ships itself. The Shipper of the running controller proposes one build for both hosts, then a canary, then the
// controller's own replacement. A supervisor outside the controller carries each switch out and asks the real probe,
// and Shipping reads only the verdict on that very operation. Work that ran before the switch ends once. A session that
// is lost afterwards contradicts the health, although remote commands still work.
func TestRolloutReplacesItsController(t *testing.T) {
	r := newRolloutSite(t)
	r.governs(t)
	r.startController(t, priorBuild)
	r.startCanary(t, priorBuild)

	a := r.agreement()
	a["publication"], a["audience"] = "PUBLICATION_REQUIRED", "both hosts"
	a["destinations"] = []string{"service:" + probeCanary, "service:" + testHost}
	delete(a, "artifact")
	r.agreed(t, a)
	director := r.role(t, "list", "Director", "agreement")
	director.act(t, "commission", "commission", fields{
		"id": "list-change", "objective": "Repair the list", "blueprints": []string{"empty", "populated"},
		"owned": []string{"."},
	})
	director.finish(t, "done", "Commissioned")
	revision := r.accepted(t, r.role(t, "list", "Engineer", "commission"), repairList)
	r.ships(t, revision)

	shipper := r.nextPacket(t, "Shipper", "accepted", 6_000)
	shipper.design = serves(t, shipper)
	shipper.act(t, "distribute", "transition", r.distributes(revision))
	canary := shipper.act(t, "canary", "transition", r.switches(probeCanary, revision, "distribute")).Id
	own := shipper.act(t, "controller", "transition",
		r.switches(testHost, revision, probeCanary, "--after", probeCanary, "--watch", probeCanary)).Id
	shipper.act(t, "wait", "wait", fields{"event": own, "detail": "The controller has to be replaced"})
	shipper.finish(t, "blocked", "Waiting for the switches")
	if n := r.site.effects(t, ""); n > 1 {
		t.Fatalf("a proposal had %d effects", n)
	}

	id, dir := r.working(t, "local", "")
	placed, placedDir := r.working(t, "placed", probeCanary)
	doomed, _ := r.working(t, "doomed", "")

	// The canary's baseline cannot be established yet. Its supervisor is lost meanwhile, and another one continues.
	show := r.hideCanary(t)
	if done := r.owner(t, "control", fields{
		"designId": "list", "generation": "1", "operationId": "go", "shipping": fields{
			"text": "Ship it to both hosts", "effects": []fields{
				{"action": "publish", "kind": "cache", "id": "orrery"}, {"action": "switch", "kind": "service", "id": "*"},
			},
		},
	}); done.code != 0 {
		t.Fatalf("permit: exit %d: %s", done.code, done.stderr)
	}
	r.site.until(t, probeCanary, func(a fleetAnswer) bool { return a.Outcome == "running" }, "status", canary)
	waitUntil(t, func() bool {
		paths, err := filepath.Glob(filepath.Join(r.record, "*.json"))
		if err != nil {
			t.Fatal(err)
		}
		if len(paths) == 0 {
			return false
		}
		asked, _ := r.asked(t, "baseline", canary)
		return len(asked) == 1
	})
	r.site.kill(t, probeCanary, "supervise", canary)
	r.site.until(t, probeCanary, func(a fleetAnswer) bool { return !a.Supervised }, "status", canary)
	if n := r.site.effects(t, "switch"); n != 0 {
		t.Fatalf("%d switches before the baseline passed", n)
	}
	r.site.run(t, probeCanary, nil, "recover", canary)
	show()
	r.replaced(t, probeCanary, revision, func() { r.replaceCanary(t, revision) })

	r.replaced(t, testHost, revision, func() {
		if got := operations(r.design(t, "list")); got[probeCanary] != "done" {
			t.Errorf("the controller is replaced while the canary is %s", got[probeCanary])
		}
		r.stopController(t)
		r.startController(t, revision)
	})
	d := r.await(t, "list", func(d *v1.Design) bool { return d.Releases[0].Released })
	if got := operations(d); got[testHost] != "done" || got[probeCanary] != "done" || d.Delivered != nil ||
		d.Releases[0].Revision != revision {
		t.Fatalf("both hosts are replaced, but the Release says %v", d.Releases[0])
	}
	r.site.wantEffects(t, map[string]int{
		"push": 1, "switch " + probeCanary: 1, "switch " + testHost: 1,
	})
	for _, one := range []struct{ phase, operation string }{
		{"baseline", canary}, {"canary", canary}, {"snapshot", own}, {"controller", own},
	} {
		if asked, _ := r.asked(t, one.phase, one.operation); len(asked) != 1 || asked[0].Rollout != rollout ||
			asked[0].Package != r.packages[revision] || asked[0].Window != 0 {
			t.Errorf("%s of %s was asked %+v", one.phase, one.operation, asked)
		}
	}
	if asked, sent := r.asked(t, "baseline", canary); len(asked) != 1 || sent != 1 {
		t.Errorf("the canary's baseline sent %d commands", sent)
	}
	before, _ := r.asked(t, "snapshot", own)
	if len(before[0].After) != 1 || before[0].After[0].Operation != canary || before[0].After[0].Outcome != "healthy" {
		t.Errorf("the controller's baseline knows %+v", before[0].After)
	}
	if n := len(r.site.received(t, "alert")); n != 0 || len(r.site.received(t, "test")) != 1 {
		t.Errorf("a healthy switch raised %d alerts, or its route was not tested once", n)
	}

	// The original work ends, once.
	stepReadoptTouch(t, filepath.Join(dir, "fakeclaude.release"))
	stepReadoptTouch(t, filepath.Join(placedDir, "fakeclaude.release"))
	r.finishedOnce(t, id, dir)
	r.finishedOnce(t, placed, placedDir)

	// To look again is a decision on the host, with the same end. Until then a repeated question changes nothing.
	deadline := r.site.run(t, testHost, nil, "status", own).Switch.Deadline
	verify := func(name string) fleetAnswer {
		r.site.run(t, testHost, fields{"id": name, "action": "verify", "deadline": deadline}, "recover", own)
		return r.site.settled(t, testHost, own)
	}
	first := verify("again").want(t, "healthy", 0)
	if first.Switch.Window != 1 {
		t.Fatalf("the look has the window %d", first.Switch.Window)
	}
	kept := string(r.recorded(t))
	if again := verify("again"); again.Switch.Settled != first.Switch.Settled || string(r.recorded(t)) != kept {
		t.Fatal("a repeated decision looked again")
	}

	r.killHolder(t, doomed)
	fresh := r.remoteCommand(t, "fresh", "--host", probeCanary, "--await", "--", "echo", "fresh")
	if fresh.Phase != "passed" {
		t.Fatalf("the control needs a working remote command: %+v", fresh)
	}
	failed := verify("lost").want(t, "failed", fleetStops)
	if len(failed.Earlier) != 2 || !strings.Contains(fmt.Sprint(failed.Switch.Checks), doomed) {
		t.Fatalf("the lost session %s is not the reason: %+v", doomed, failed)
	}
	r.control(t, "look", "rollout", fields{
		"candidate": "list-candidate", "transition": testHost, "verify": true, "reason": "A session is gone",
	})
	d = r.await(t, "list", func(d *v1.Design) bool { return operations(d)[testHost] == "stopped" })
	if i := slices.IndexFunc(d.Incidents, func(i *v1.ReleaseIncident) bool {
		return i.Resolved == 0 && i.Destination == "service:"+testHost
	}); i < 0 {
		t.Fatalf("the lost session is no incident: %v", d.Incidents)
	}
	r.site.wantEffects(t, map[string]int{"push": 1, "switch " + probeCanary: 1, "switch " + testHost: 1})
	r.stopController(t)
}
