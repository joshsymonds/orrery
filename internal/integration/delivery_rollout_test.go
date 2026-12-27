package integration_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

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
				probeCanary: []string{
					"canary",
					"canary-restored",
				},
				testHost: []string{"controller", "controller-restored"},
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
		"id": host, "reason": "The next host", "deadlineSeconds": 200, "after": []string{after},
		"apply":   fields{"binding": "switch", "args": append([]string{rollout, fleetConfig("2")}, more...)},
		"changes": []fields{replaces(host, "switch", priorBuild, to)},
		"probes":  []fields{judged(host, "healthy")},
	}
}

func replaces(host, action, from, to string) fields {
	return fields{
		"kind": "service", "id": host, "action": action, "expect": from, "desired": to,
		"read": fields{"binding": "read", "args": []string{"host", host}},
	}
}

// judged asks for the evidence of this rollout's operation on a host.
func judged(host, verdict string) fields {
	return fields{
		"name": "continuity", "expect": verdict, "run": fields{"binding": "healthy", "args": []string{rollout, host}},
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

// shipping runs both hosts on the earlier build until a Shipper has the accepted Candidate, and fixes the plan for it.
func (r *rolloutSite) shipping(t *testing.T) (shipper *deliveryPeer, revision string) {
	t.Helper()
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
	revision = r.accepted(t, r.role(t, "list", "Engineer", "commission"), repairList)
	r.ships(t, revision)

	shipper = r.nextPacket(t, "Shipper", "accepted", 6_000)
	shipper.design = serves(t, shipper)
	return shipper, revision
}

// permits grants effects to the Design, as its owner does.
func (r *rolloutSite) permits(t *testing.T, id string, effects ...fields) {
	t.Helper()
	if done := r.owner(t, "control", fields{
		"designId":    "list",
		"generation":  "1",
		"operationId": id,
		"shipping":    fields{"text": "Go ahead", "effects": effects},
	}); done.code != 0 {
		t.Fatalf("permit: exit %d: %s", done.code, done.stderr)
	}
}

// goes permits the build and both switches.
func (r *rolloutSite) goes(t *testing.T) {
	t.Helper()
	r.permits(t, "go", fields{"action": "publish", "kind": "cache", "id": "orrery"},
		fields{"action": "switch", "kind": "service", "id": "*"})
}

// Orrery ships itself. The Shipper of the running controller proposes one build for both hosts, then a canary, then the
// controller's own replacement. A supervisor outside the controller carries each switch out and asks the real probe,
// and Shipping reads only the verdict on that very operation. Work that ran before the switch ends once. A session that
// is lost afterwards contradicts the health, although remote commands still work.
func TestRolloutReplacesItsController(t *testing.T) {
	r := newRolloutSite(t)
	shipper, revision := r.shipping(t)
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
	r.signalCanary(t, syscall.SIGSTOP)
	r.goes(t)
	r.site.until(t, probeCanary, func(a fleetAnswer) bool {
		if d := r.design(t, "list"); operations(d)[probeCanary] == "stopped" {
			t.Fatalf("the canary's switch never began: %v", d.Releases[0].Transitions)
		}
		return a.Outcome == "running"
	}, "status", canary)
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
	r.signalCanary(t, syscall.SIGCONT)
	r.replaced(t, probeCanary, revision, func() { r.replaceCanary(t, revision) })

	r.replaced(t, testHost, revision, func() {
		if got := operations(r.design(t, "list")); got[probeCanary] != "done" {
			t.Errorf("the controller is replaced while the canary is %s", got[probeCanary])
		}
		r.stopController(t)
		r.startController(t, revision)
	})
	d := r.await(t, "list", func(d *v1.Design) bool { return operations(d)[testHost] == "done" })
	if got := operations(d); !d.Releases[0].Released || got[probeCanary] != "done" || d.Delivered != nil ||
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

	// To look again is a decision on the host. Both decisions have the same end, which a slow machine has to reach too.
	// Until one is made a repeated question changes nothing.
	deadline := time.Now().Add(10 * time.Minute).UnixMilli()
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
	r.await(t, "list", func(d *v1.Design) bool {
		return operations(d)[testHost] == "stopped" &&
			slices.ContainsFunc(d.Incidents, func(i *v1.ReleaseIncident) bool {
				return i.Resolved == 0 && i.Destination == "service:"+testHost
			})
	})
	r.site.wantEffects(t, map[string]int{"push": 1, "switch " + probeCanary: 1, "switch " + testHost: 1})
	r.stopController(t)
}

// The canary's new version cannot do its work. Nothing goes on to the controller, and nothing goes back until the owner
// permits that separately. The restored canary then has to do what failed, and is judged afresh when somebody asks again.
func TestRolloutRestoresItsCanary(t *testing.T) {
	r := newRolloutSite(t)
	shipper, revision := r.shipping(t)
	shipper.act(t, "distribute", "transition", r.distributes(revision))
	canary := shipper.act(t, "canary", "transition", r.switches(probeCanary, revision, "distribute")).Id
	shipper.act(t, "controller", "transition",
		r.switches(testHost, revision, probeCanary, "--after", probeCanary, "--watch", probeCanary))
	r.goes(t)
	var mend func()
	r.replaced(t, probeCanary, revision, func() {
		r.replaceCanary(t, revision)
		mend = r.breakRemote(t)
	})
	stopped := func(d *v1.Design) bool { return operations(d)[probeCanary] == "stopped" }
	if d := r.await(t, "list", stopped); operations(d)[testHost] != "waiting" || d.Releases[0].Released {
		t.Fatalf("a failed canary was promoted: %v", d.Releases[0])
	}
	mend()

	back := fields{
		"id": "back", "reason": "The canary cannot work", "deadlineSeconds": 200, "restores": probeCanary,
		"apply":   fields{"binding": "restore", "args": []string{rollout, "schema-1"}},
		"changes": []fields{replaces(probeCanary, "restore", revision, priorBuild)},
		"probes":  []fields{judged(probeCanary, "restored")},
	}
	shipper.act(t, "back", "transition", back)
	r.await(t, "list", func(d *v1.Design) bool { return operations(d)["back"] == "waiting" })
	if n := r.site.effects(t, "switch"); n != 1 {
		t.Fatalf("%d switches without the permission to restore", n)
	}
	r.permits(t, "restore", fields{"action": "restore", "kind": "service", "id": probeCanary})
	r.replaced(t, probeCanary, priorBuild, func() { r.replaceCanary(t, priorBuild) })
	r.await(t, "list", func(d *v1.Design) bool { return operations(d)["back"] == "done" })
	restored := r.site.run(t, probeCanary, nil, "status", canary).want(t, "restored", fleetStops)
	if restored.Switch.Outcome != "failed" || restored.Restoration.Window != 1 {
		t.Fatalf("the failure is not kept beside the restoration: %+v", restored)
	}

	// The restored canary breaks later. The earlier verdict stays what it was and no longer counts.
	mend = r.breakRemote(t)
	r.site.run(t, probeCanary, fields{
		"id": "again", "action": "verify", "deadline": restored.Restoration.Deadline,
	}, "recover", canary)
	r.site.settled(t, probeCanary, canary).want(t, "restoration-failed", fleetStops)
	mend()
	r.control(t, "look", "rollout", fields{
		"candidate": "list-candidate", "transition": "back", "verify": true, "reason": "It broke again",
	})
	d := r.await(t, "list", func(d *v1.Design) bool { return operations(d)["back"] == "stopped" })
	if d.Releases[0].Released || operations(d)[testHost] != "waiting" {
		t.Fatalf("a Release that was taken back goes on: %v", d.Releases[0])
	}
	r.site.wantEffects(t, map[string]int{"push": 1, "switch " + probeCanary: 2, "switch " + testHost: 0})
	r.stopController(t)
}

// The adapter carries out only the operation that the controller describes, and gives only that operation's evidence.
func TestRolloutAdapterRefusals(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	s.add(t, "1")
	s.add(t, "2")
	s.install(t, "1")
	probe := s.path("verdict")
	writeFile(t, probe, "#!/bin/sh\necho \"$*\" >>"+quoted(s.path("asked"))+"\necho verdict pass\n", 0o700)
	bindings, err := json.Marshal(fields{
		"state": s.path("rollouts"), "seconds": 60,
		"fleet": []string{s.tool, "--config", s.config, "--host", fleetController},
		"probe": fields{
			"command": []string{probe}, "arguments": []string{"--plan", "p"},
			"phases": fields{fleetCanary: []string{"canary", "canary-restored"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.write(t, string(bindings), "bindings.json")
	adapter, err := filepath.Abs("../../.orrery/helpers/fleet/orrery-rollout")
	if err != nil {
		t.Fatal(err)
	}
	old, next, config := fleetRevision("1"), fleetRevision("2"), fleetConfig("2")
	soon := time.Now().Add(time.Minute)
	incident := "/stopped/0"
	run := func(operation, change string, by time.Time, words ...string) (int, string) {
		t.Helper()
		cmd := s.command(
			t,
			fleetController,
			adapter,
			append([]string{"--bindings", s.path("bindings.json")}, words...)...)
		if operation != "" {
			cmd.Env = append(
				cmd.Env,
				"ORRERY_OPERATION="+operation,
				"ORRERY_INCIDENT="+operation+incident,
				"ORRERY_CHANGES=["+change+"]",
				"ORRERY_START_BY="+strconv.FormatInt(by.Unix(), 10),
			)
		}
		out, runErr := cmd.CombinedOutput()
		if runErr != nil && cmd.ProcessState == nil {
			t.Fatal(runErr)
		}
		return cmd.ProcessState.ExitCode(), strings.TrimSpace(string(out))
	}
	change := func(kind, id, from, to string) string {
		return fmt.Sprintf(`{"kind":%q,"id":%q,"expect":%q,"desired":%q}`, kind, id, from, to)
	}
	refuses := func(want, operation, change string, by time.Time, words ...string) {
		t.Helper()
		if code, out := run(operation, change, by, words...); code != fleetStops || !strings.Contains(out, want) {
			t.Errorf("%v: exit %d, want a refusal with %q: %s", words, code, want, out)
		}
	}
	reads := func(want string, words ...string) {
		t.Helper()
		if code, out := run("", "", soon, words...); code != 0 || out != want {
			t.Errorf("%v: exit %d with %q, want %q", words, code, out, want)
		}
	}
	build, canary := change("cache", "orrery", "absent", next), change("service", fleetCanary, old, next)

	reads("absent", "read", "cache", config)
	// A proposal may not replace the approved bindings, in either spelling.
	refuses("given more than once", "", "", soon, "--bindings", s.path("other.json"), "read", "cache", config)
	refuses("given more than once", "", "", soon, "--bindings="+s.path("other.json"), "read", "cache", config)
	refuses("no operation of the controller", "", "", soon, "distribute", config)
	refuses("the permit has expired", "op-0", build, time.Now(), "distribute", config)
	refuses("not one cache", "op-0", canary, soon, "distribute", config)
	refuses("no package", "op-0", canary, soon, "switch", "r", config)
	s.wantEffects(t, map[string]int{"build": 0, "push": 0})
	if code, out := run("op-0", build, soon, "distribute", config); code != 0 {
		t.Fatalf("distribute: exit %d: %s", code, out)
	}
	reads(next, "read", "cache", config)
	reads(old, "read", "host", fleetCanary)
	reads("", "healthy", "r", fleetCanary)
	refuses(
		"not "+fleetRevision("9"),
		"op-1",
		change("service", fleetCanary, fleetRevision("9"), next),
		soon,
		"switch",
		"r",
		config,
	)
	refuses("has not switched canary", "op-2", change("service", fleetController, old, next), soon,
		"--after", fleetCanary, "switch", "r", config)
	// The owner's decision to attend a switch without its watch is in the approved bindings, never in the arguments.
	refuses("has not approved", "op-2", change("service", fleetController, old, next), soon,
		"--supervised", "owner", "switch", "unapproved", config)
	refuses(
		"needs an armed watch",
		"op-2",
		change("service", fleetController, old, next),
		soon,
		"switch",
		"alone",
		config,
	)
	refuses("the permit has expired", "op-1", canary, time.Now(), "switch", "r", config)
	// The host never heard of that operation, so a replacement can take the name of the rollout over, and it back.
	refuses("the permit has expired", "op-3", canary, time.Now(), "switch", "r", config)
	s.wantEffects(t, map[string]int{"switch": 0})

	// A permit that ended before the host took the operation over can be given again. After that the operation is only
	// found, however often it is asked for and whatever became of its permit. The answered stop has another incident.
	incident = "/stopped/1"
	for _, by := range []time.Time{soon, soon, time.Now()} {
		if code, out := run(
			"op-1",
			canary,
			by,
			"switch",
			"r",
			config,
		); code != 0 ||
			!strings.Contains(out, `"healthy"`) {
			t.Fatalf("switch: exit %d: %s", code, out)
		}
	}
	records, err := filepath.Glob(s.path("rollouts", "switches", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	named := slices.ContainsFunc(records, func(path string) bool {
		data, readErr := os.ReadFile(path)
		return readErr == nil && strings.Contains(string(data), `"op-1/stopped/1"`)
	})
	if !named {
		t.Fatalf("no switch of %v has the incident of its own attempt", records)
	}
	refuses("has switched canary as op-1", "op-3", canary, soon, "switch", "r", config)
	reads(next, "read", "host", fleetCanary)
	s.wantEffects(t, map[string]int{"build": 3, "push": 1, "switch canary": 1, "switch controller": 0})
	reads("healthy", "healthy", "r", fleetCanary)
	asked, err := os.ReadFile(s.path("asked"))
	if want := "canary --plan p --check --operation op-1 --rollout r --window 0\n"; err != nil ||
		string(asked) != want {
		t.Fatalf("the evidence asked for is %q, want %q", asked, want)
	}

	// Another rollout finds the package on the canary. Its supervisor examines what runs, writes nothing, and the
	// controller's switch can follow it. A package that the host does not run is not adopted.
	reads("", "healthy", "present", fleetCanary)
	refuses("has not switched canary", "op-4", change("service", fleetController, old, next), soon,
		"--after", fleetCanary, "switch", "present", config)
	reads("", "healthy", "present", fleetController, "--adopt", config)
	for range 2 {
		reads("healthy", "healthy", "present", fleetCanary, "--adopt", config)
	}
	reads("healthy", "healthy", "present", fleetCanary)
	refuses("needs an armed watch", "op-4", change("service", fleetController, old, next), soon,
		"--after", fleetCanary, "switch", "present", config)
	refuses("has not switched canary", "op-5", change("service", fleetCanary, next, old), soon,
		"restore", "present", "1")
	s.wantEffects(t, map[string]int{"build": 3, "push": 1, "switch canary": 1, "switch controller": 0})

	// A probe that exits 1 without its verdict crashed, which is missing evidence. Only a printed failure contradicts.
	writeFile(t, probe, "#!/bin/sh\necho lost; exit 1\n", 0o700)
	reads("", "healthy", "r", fleetCanary)
	writeFile(t, probe, "#!/bin/sh\necho 'verdict fail'; exit 1\n", 0o700)
	code, out := run("", "", soon, "healthy", "r", fleetCanary)
	if code != 1 || !strings.Contains(out, "verdict fail") {
		t.Fatalf("a contradiction ends with %d: %s", code, out)
	}
	writeFile(t, probe, "#!/bin/sh\n", 0o700)
	reads("", "healthy", "r", fleetCanary)
}

// TestRolloutHealthAndTold runs the adapter against a fake helper, which fixes each answer. Evidence that cannot be read
// is silent with exit 0, and only a contradiction that was reported exits 1. An activation that complained while the
// supervisor kept a healthy system is unknown, so nothing is restored. told reads the receipt of a watching host.
func TestRolloutHealthAndTold(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	adapter, err := filepath.Abs("../../.orrery/helpers/fleet/orrery-rollout")
	if err != nil {
		t.Fatal(err)
	}
	status, fleet, probe := filepath.Join(dir, "status.json"), filepath.Join(dir, "fleet"), filepath.Join(dir, "probe")
	writeFile(t, fleet, `#!/bin/sh
case "$*" in
"on watcher watch-status op-9-stopped-0") echo '{"request":{"incident":"op-9/stopped/0"},"notification":{"delivered":true,"receipt":"inbox-1"}}' ;;
"on watcher watch-status op-9-stopped-1") echo '{"request":{"incident":"op-9/stopped/1"},"notification":{"delivered":false}}' ;;
"on watcher watch-status op-1-stopped-0") cat `+quoted(filepath.Join(dir, "watch.json"))+` ;;
"on canary status op-1") cat `+quoted(status)+` ;;
"on canary recover op-1")
  decision=$(cat)
  if [ -n "$decision" ]; then echo "$decision" >>`+quoted(filepath.Join(dir, "decisions"))+`; cp `+
		quoted(
			filepath.Join(dir, "looked.json"),
		)+` `+quoted(status)+`; touch `+quoted(filepath.Join(dir, "fresh"))+`; fi
  cat `+quoted(status)+` ;;
*) echo '{"outcome":"error"}'; exit 1 ;;
esac
`, 0o700)
	writeFile(t, probe, "#!/bin/sh\n[ -e "+quoted(filepath.Join(dir, "stale"))+" ] && [ ! -e "+
		quoted(filepath.Join(dir, "fresh"))+" ] || echo 'verdict pass'\n", 0o700)
	// The record of the canary's switch, as the adapter keeps it for rollout r.
	sum := sha256.Sum256([]byte("r\x00canary"))
	record := filepath.Join(dir, "state", "switches", hex.EncodeToString(sum[:])+".json")
	if err := os.MkdirAll(filepath.Dir(record), 0o700); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour).UnixMilli()
	writeFile(t, record, fmt.Sprintf(`{"id":"op-1","incident":"op-1/stopped/0","deadline":%d}`, later), 0o600)
	bindings, err := json.Marshal(fields{
		"state": filepath.Join(dir, "state"), "seconds": 60,
		"fleet": []string{fleet},
		"probe": fields{
			"command": []string{probe}, "arguments": []string{"--plan", "p"},
			"phases": fields{"canary": []string{"canary", "canary-restored"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "bindings.json")
	writeFile(t, good, string(bindings), 0o600)
	run := func(bindingsPath, incident string, words ...string) (int, string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), adapter, append([]string{"--bindings", bindingsPath}, words...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		if incident != "" {
			cmd.Env = append(cmd.Env, "ORRERY_INCIDENT="+incident)
		}
		out, runErr := cmd.CombinedOutput()
		if runErr != nil && cmd.ProcessState == nil {
			t.Fatal(runErr)
		}
		return cmd.ProcessState.ExitCode(), strings.TrimSpace(string(out))
	}
	health := func(want int, wantOut string) {
		t.Helper()
		if code, out := run(good, "", "healthy", "r", "canary"); code != want || out != wantOut {
			t.Errorf("healthy: exit %d with %q, want %d with %q", code, out, want, wantOut)
		}
	}
	setStatus := func(text string) { writeFile(t, status, text, 0o600) }

	// An activation that complained while the supervisor kept a healthy system is unknown: nothing contradicts it.
	setStatus(`{"outcome":"failed","switch":{"health":"healthy","window":0}}`)
	health(0, "")
	setStatus(`{"outcome":"failed","switch":{"health":"failed","window":0}}`)
	health(1, "failed:")
	setStatus(`{"outcome":"running","switch":{"health":"unknown","window":0}}`)
	health(0, "")
	setStatus(`{"outcome":"healthy","switch":{"health":"healthy","window":0}}`)
	health(0, "healthy")
	// A helper that cannot be read, or bindings that cannot be read, is unknown too, and never a contradiction.
	if code, out := run(filepath.Join(dir, "missing.json"), "", "healthy", "r", "canary"); code != 0 || out != "" {
		t.Errorf("missing bindings: exit %d with %q, want 0 and nothing", code, out)
	}
	setStatus("not json")
	health(0, "")

	// The probe's pass counts until the window's deadline. After that the supervisor takes a new look, once. A window
	// that is still open, or an operation that has just ended without an answer, is left alone.
	decisions := filepath.Join(dir, "decisions")
	writeFile(t, filepath.Join(dir, "stale"), "", 0o600)
	writeFile(
		t,
		filepath.Join(dir, "looked.json"),
		fmt.Sprintf(
			`{"outcome":"healthy","operation":{"id":"op-1","incident":"op-1/stopped/0"},"switch":{"window":1,"deadline":%d},"decisions":[{"id":"op-1.look.1"}]}`,
			later,
		),
		0o600,
	)
	now := time.Now().UnixMilli()
	setStatus(fmt.Sprintf(`{"outcome":"healthy","switch":{"window":0,"deadline":%d}}`, later))
	health(0, "")
	setStatus(fmt.Sprintf(`{"outcome":"unknown","switch":{"window":0,"deadline":%d}}`, now-1000))
	health(0, "")
	if _, statErr := os.Stat(decisions); !os.IsNotExist(statErr) {
		t.Fatalf("a look was asked for too early: %v", statErr)
	}
	setStatus(fmt.Sprintf(`{"outcome":"healthy","switch":{"window":0,"deadline":%d}}`, now-1000))
	health(0, "healthy")
	health(0, "healthy")
	asked, err := os.ReadFile(decisions)
	if err != nil || strings.Count(string(asked), "\n") != 1 || !strings.Contains(string(asked), `"action": "verify"`) {
		t.Fatalf("the looks asked for are %q (%v), want one", asked, err)
	}

	// The host goes on with an operation after an answered stop, and keeps the watch it was accepted with. What that
	// watch reports from then on is the next incident. What it reported before is not.
	watch := func(at int64) {
		writeFile(t, filepath.Join(dir, "watch.json"), fmt.Sprintf(
			`{"request":{"incident":"op-1/stopped/0"},"notification":{"delivered":true,"receipt":"r","at":%d}}`,
			at,
		), 0o600)
	}
	tells := func(want string) {
		t.Helper()
		if code, out := run(good, "op-1/stopped/1", "told", "watcher"); code != 0 || out != want {
			t.Errorf("told: exit %d with %q, want 0 with %q", code, out, want)
		}
	}
	writeFile(t, filepath.Join(dir, "watch.json"),
		`{"request":{"incident":"op-1/stopped/0"},"outcome":"armed","running":true}`, 0o600)
	if code, out := run(good, "op-1/stopped/0", "told", "watcher"); code != 0 || out != "pending" {
		t.Errorf("during independent delivery: exit %d with %q", code, out)
	}
	watch(later)
	tells("")
	cmd := exec.CommandContext(t.Context(), adapter, "--bindings", good, "switch", "r", "config")
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "ORRERY_OPERATION=op-1", "ORRERY_INCIDENT=op-1/stopped/1", "ORRERY_START_BY=1",
		`ORRERY_CHANGES=[{"kind":"service","id":"canary","expect":"a","desired":"b"}]`,
	}
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		t.Fatalf("the operation was not found again: %v %s", runErr, out)
	}
	tells("told")
	watch(now - 1000)
	tells("")

	// told names the incident only when a watching host's receipt says that the watch reached the owner.
	if code, out := run(good, "op-9/stopped/0", "told", "unreachable", "watcher"); code != 0 || out != "told" {
		t.Errorf("told: exit %d with %q, want 0 and told", code, out)
	}
	for _, check := range []struct{ incident, hosts string }{
		{"op-9/stopped/1", "unreachable watcher"}, // Not delivered for this incident.
		{"op-9/stopped/0", "unreachable"},         // Reached by nobody.
		{"", "watcher"},                           // No incident is named.
	} {
		args := append([]string{"told"}, strings.Fields(check.hosts)...)
		code, out := run(good, check.incident, args...)
		if code != 0 || out != "" {
			t.Errorf("told %v for %q: exit %d with %q, want 0 and nothing", check.hosts, check.incident, code, out)
		}
	}
}

// A restoration that the supervisor refused before any write may be decided again under a new decision ID with a fresh
// permit. A restoration that was accepted, or is running, is only found again, and never decided twice.
func TestRolloutRetriesRefusedRestoration(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	adapter, err := filepath.Abs("../../.orrery/helpers/fleet/orrery-rollout")
	if err != nil {
		t.Fatal(err)
	}
	status, fleet, log := filepath.Join(dir, "status.json"), filepath.Join(dir, "fleet"), filepath.Join(dir, "log")
	writeFile(t, fleet, `#!/bin/sh
case "$*" in
"on canary status op-1") cat `+quoted(status)+`
  if [ -f next ]; then mv next `+quoted(status)+`; fi ;;
"on canary recover op-1") { echo "$*"; cat; echo; } >>`+quoted(log)+`
  echo '{"outcome":"restored","operation":{"id":"op-1"},"decisions":[{"id":"op-2"},{"id":"op-2.1"}]}' >next; exit 1 ;;
*) echo '{"outcome":"error"}'; exit 1 ;;
esac
`, 0o700)
	sum := sha256.Sum256([]byte("r\x00canary"))
	record := filepath.Join(dir, "state", "switches", hex.EncodeToString(sum[:])+".json")
	if err := os.MkdirAll(filepath.Dir(record), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, record, `{"id":"op-1","package":{"revision":"B"},"desired":"B","previous":"A"}`, 0o600)
	bindings, err := json.Marshal(fields{
		"state": filepath.Join(dir, "state"), "seconds": 60, "fleet": []string{fleet},
		"probe": fields{"command": []string{"/bin/true"}, "arguments": []string{}, "phases": fields{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "bindings.json")
	writeFile(t, good, string(bindings), 0o600)
	restore := func(operation string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), adapter, "--bindings", good, "restore", "r", "schema-1")
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"ORRERY_OPERATION=" + operation,
			"ORRERY_INCIDENT=" + operation + "/stopped/0",
			`ORRERY_CHANGES=[{"kind":"service","id":"canary","expect":"B","desired":"A"}]`,
			"ORRERY_START_BY=" + strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10),
		}
		if out, runErr := cmd.CombinedOutput(); runErr != nil || !strings.Contains(string(out), "restored") {
			t.Fatalf("restore: %v: %s", runErr, out)
		}
	}
	decided := func() string {
		data, err := os.ReadFile(log)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(data)
	}

	// The first restoration was refused before its write. The adapter decides again under a new ID.
	writeFile(
		t,
		status,
		`{"outcome":"failed","decisions":[{"id":"op-2"}],"restoration":{"outcome":"refused","activations":0,"exit":null}}`,
		0o600,
	)
	restore("op-2")
	if got := decided(); !strings.Contains(got, `"id": "op-2.1"`) || !strings.Contains(got, `"permit"`) {
		t.Fatalf("a refused restoration was not decided again with a fresh ID and permit: %q", got)
	}

	// The restoration of the new decision is running. It is only found again: no further decision is sent.
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	writeFile(
		t,
		status,
		`{"outcome":"running","decisions":[{"id":"op-2"},{"id":"op-2.1"}],"restoration":{"outcome":"running","activations":0,"exit":null}}`,
		0o600,
	)
	restore("op-2")
	if got := decided(); strings.Contains(got, `"id"`) || strings.TrimSpace(got) == "" {
		t.Fatalf("a running restoration was decided again or not found again: %q", got)
	}
}

// The host took the switch, and its answer was lost. The adapter then follows the operation instead of reporting a stop,
// and a repeated call finds it without another request.
func TestRolloutFindsASwitchWhoseReplyWasLost(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	adapter, err := filepath.Abs("../../.orrery/helpers/fleet/orrery-rollout")
	if err != nil {
		t.Fatal(err)
	}
	fleet, log := filepath.Join(dir, "fleet"), filepath.Join(dir, "log")
	writeFile(t, fleet, `#!/bin/sh
case "$*" in
"on canary prepare") echo '{"outcome":"ready","previous":"/old","desired":"/new","diff":{"digest":"d"}}' ;;
"on canary observe") echo '{"outcome":"observed","now":{"revision":"A","system":"/old"}}' ;;
"on canary switch") cat >/dev/null; echo switch >>`+quoted(log)+`; echo 'connection closed' >&2; exit 1 ;;
"on canary status op-1")
  if [ -e first ]; then echo '{"outcome":"healthy","operation":{"id":"op-1","incident":"op-1/stopped/0"}}'; else touch first; echo '{"outcome":"refused"}'; exit 3; fi ;;
"on canary recover op-1") echo '{"outcome":"healthy"}' ;;
*) echo '{"outcome":"error"}'; exit 1 ;;
esac
`, 0o700)
	sum := sha256.Sum256([]byte("config"))
	record := filepath.Join(dir, "state", "packages", hex.EncodeToString(sum[:])+".json")
	if err = os.MkdirAll(filepath.Dir(record), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, record, `{"revision":"B"}`, 0o600)
	bindings := filepath.Join(dir, "bindings.json")
	writeFile(t, bindings, fmt.Sprintf(`{"state":%q,"seconds":60,"fleet":[%q],"probe":{}}`,
		filepath.Join(dir, "state"), fleet), 0o600)
	for range 2 {
		cmd := exec.CommandContext(t.Context(), adapter, "--bindings", bindings, "switch", "r", "config")
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"), "ORRERY_OPERATION=op-1", "ORRERY_INCIDENT=op-1/stopped/0",
			`ORRERY_CHANGES=[{"kind":"service","id":"canary","expect":"A","desired":"B"}]`,
			"ORRERY_START_BY=" + strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10),
		}
		if out, runErr := cmd.CombinedOutput(); runErr != nil || !strings.Contains(string(out), "healthy") {
			t.Fatalf("want the healthy operation after a lost answer: %v %s", runErr, out)
		}
	}
	if data, readErr := os.ReadFile(log); readErr != nil || string(data) != "switch\n" {
		t.Fatalf("the host was asked %q (%v), want one switch", data, readErr)
	}
}

// Lose the reply to a fresh verification. Advance only the adapter's clock
// through its wait, leaving the caller enough time to read its actual exit.
func TestRolloutLostRefresh(t *testing.T) {
	t.Parallel()
	adapter, err := filepath.Abs("../../.orrery/helpers/fleet/orrery-rollout")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"offline", "missing decision", "stale pass", "fresh", "contradiction"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			put := func(name, data string) { writeFile(t, filepath.Join(dir, name), data, 0o700) }
			sum := sha256.Sum256([]byte("r\x00canary"))
			if err := os.MkdirAll(filepath.Join(dir, "state/switches"), 0o700); err != nil {
				t.Fatal(err)
			}
			const op = `{"id":"op","incident":"op/stopped/0"}`
			put("state/switches/"+hex.EncodeToString(sum[:])+".json", op)
			put("bindings", `{"state":"state","seconds":10,"fleet":["./fleet"],
				"probe":{"command":["./probe"],"phases":{"canary":["check"]},"arguments":[]}}`)
			put("fleet", `#!/bin/sh
case "$*" in
"on canary status op") cat status ;;
"on canary recover op") cat >> decisions; echo >> decisions; cp after status; exit 1 ;;
*) exit 1 ;;
esac
`)
			put("probe", `#!/bin/sh
[ ! -f expired ] || [ "$*" != "check --check --operation op --rollout r --window 0" ] || exit 0
echo "$*" >> probes
echo 'verdict pass'
`)
			old := `{"operation":` + op + `,"outcome":"healthy","switch":{"window":0,"deadline":99000}}`
			after := `{"operation":` + op + `,"decisions":[{"id":"op.look.1"}],`
			want, code := "", 0
			if mode != "stale pass" {
				put("expired", "")
			}
			switch mode {
			case "offline":
				after = `{"outcome":"offline"}`
			case "missing decision":
				after = old
			case "stale pass":
				after += `"outcome":"healthy","switch":{"window":0,"deadline":99000}}`
			case "fresh":
				after += `"outcome":"healthy","switch":{"window":1,"deadline":110000}}`
				want = "healthy"
			case "contradiction":
				after += `"outcome":"failed","reason":"wrong executable","switch":{"window":1,"health":"failed"}}`
				want, code = "failed: wrong executable", 1
			}
			put("after", after)
			for _, start := range []string{"100", "180"} {
				put("status", old)
				cmd := exec.CommandContext(t.Context(), "python3", "-IB", "-c", `
import runpy, sys, time
sys.argv = sys.argv[1:]
now = `+start+`
time.time = lambda: now
def elapse(seconds):
    global now
    now += max(120, seconds)
time.sleep = elapse
runpy.run_path(sys.argv[0], run_name="__main__")
`, adapter, "--bindings", "bindings", "healthy", "r", "canary")
				cmd.Dir = dir
				out, runErr := cmd.CombinedOutput()
				if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code ||
					strings.TrimSpace(string(out)) != want {
					t.Errorf("at %s: %q (%v), want %q and exit %d", start, out, runErr, want, code)
				}
				if mode != "offline" && mode != "missing decision" {
					break
				}
			}
			decisions, err := os.ReadFile(filepath.Join(dir, "decisions"))
			if err != nil || len(decisions) == 0 {
				t.Fatalf("no verification: %v", err)
			}
			for line := range strings.Lines(string(decisions)) {
				var d fields
				if json.Unmarshal([]byte(line), &d) != nil || d["action"] != "verify" || d["id"] != "op.look.1" ||
					d["deadline"] != float64(110000) {
					t.Errorf("unexpected decision or extended window: %s", line)
				}
			}
			looks, err := os.ReadFile(filepath.Join(dir, "probes"))
			if mode == "fresh" {
				if err != nil || string(looks) != "check --check --operation op --rollout r --window 1\n" {
					t.Errorf("fresh probe: %q %v", looks, err)
				}
			} else if !os.IsNotExist(err) {
				t.Errorf("asked for stale evidence: %q", looks)
			}
		})
	}
}
