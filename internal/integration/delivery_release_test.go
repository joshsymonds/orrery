package integration_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// switchHost stands in for a system switch: it makes one disposable host run
// the revision that the operation names.
const switchHost = `set -eu
host=$1; old=$2; new=$3; world=$4
[ "$(date +%s)" -lt "$ORRERY_START_BY" ]
[ "$(cat "$world/$host")" = "$old" ]
echo "$host" >>"$world/switches"
echo "$new" >"$world/$host"
`

// releaseProject is a project that releases itself as Orrery does: signed
// source with its tag, a pin in another repository, and one switch per host.
type releaseProject struct {
	*deliveryProject

	source   *sourceProject
	world    string
	previous string
}

func newReleaseProject(t *testing.T) *releaseProject {
	t.Helper()
	p := &releaseProject{deliveryProject: newDeliveryProject(t), source: newSourceRemotes(t)}
	p.world = filepath.Join(p.root, "world")
	helpers := filepath.Join(p.repo, ".orrery", "helpers", "source")
	for _, dir := range []string{p.world, helpers} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"orrery-source", "orrery-release"} {
		data, err := os.ReadFile(filepath.Join("..", "..", ".orrery", "helpers", "source", name))
		if err != nil {
			t.Fatal(err)
		}
		p.source.write(t, filepath.Join(helpers, name), string(data), 0o755)
	}
	// A command of the policy gets no Git setting of the daemon. The host's own files configure its signer.
	home := filepath.Join(p.root, "home")
	signing, err := os.ReadFile(filepath.Join(p.source.dir, "home", "gitconfig"))
	if err != nil {
		t.Fatal(err)
	}
	p.source.write(t, filepath.Join(home, ".gitconfig"), string(signing), 0o600)
	if remote := os.Getenv("NIX_REMOTE"); remote != "" {
		stepReadoptWrite(t, filepath.Join(home, ".config", "nix", "nix.conf"), "store = "+remote+"\n")
	}
	p.source.write(t, filepath.Join(p.repo, "flake.nix"), sourceFlake, 0o644)
	p.source.write(t, filepath.Join(p.repo, "switch"), "#!"+p.shell+"\n"+switchHost, 0o755)
	p.source.write(t, filepath.Join(p.repo, "look"), "#!"+p.shell+"\nexec cat \"$1\"\n", 0o755)
	release := func(words ...string) []string {
		return append([]string{
			".orrery/helpers/source/orrery-release", "--bindings", filepath.Join(p.source.dir, "bindings.json"),
		}, words...)
	}
	effect := func(kind, id, action string) fields { return fields{"kind": kind, "id": id, "action": action} }
	writes := func(id string, command []string, effects ...fields) fields {
		return fields{
			"id":          id,
			"command":     command,
			"enforces":    true,
			"synchronous": true,
			"repeatable":  true,
			"writes":      effects,
		}
	}
	pinned := effect("pin", "orrery", "publish")
	pinned["exposes"] = []fields{{"resource": "service:controller", "how": "an ordinary system switch"}}
	canary, controller := effect("service", "canary", "switch"), effect("service", "controller", "switch")
	canary["optional"], controller["optional"] = true, true
	p.policy(t, fields{
		"integrator": fields{"command": release(), "timeoutSeconds": 60},
		"base":       "refs/heads/main",
		"stages": []fields{
			stage("canary", fields{"path": "service:canary", "publisher": "guarded-transition"}),
			stage("controller", fields{"path": "service:controller", "publisher": "guarded-transition"}),
		},
		"bindings": []fields{
			writes(
				"source",
				release("source"),
				effect("git-ref", "main", "publish"),
				effect("git-ref", "v*", "publish"),
			),
			writes("pin", release("pin"), pinned),
			writes("unpin", release("unpin"), effect("pin", "orrery", "restore")),
			writes("switch", []string{"./switch"}, canary, controller),
			{"id": "published", "command": release("read")},
			{"id": "look", "command": []string{"./look"}},
		},
	})
	p.source.work, p.previous = p.repo, p.base
	p.source.seed(t)
	for _, host := range []string{"canary", "controller"} {
		stepReadoptWrite(t, filepath.Join(p.world, host), p.previous+"\n")
	}
	stepReadoptWrite(t, filepath.Join(p.world, "smoke"), "down\n")
	return p
}

func (p *releaseProject) permits(t *testing.T, id string, effects ...[3]string) {
	t.Helper()
	grants := make([]fields, 0, len(effects))
	for _, e := range effects {
		grants = append(grants, fields{"action": e[0], "kind": e[1], "id": e[2]})
	}
	if done := p.owner(t, "control", fields{
		"designId":    "list",
		"generation":  "1",
		"operationId": id,
		"shipping":    fields{"text": "Go ahead", "effects": grants},
	}); done.code != 0 {
		t.Fatalf("permit %s: exit %d: %s", id, done.code, done.stderr)
	}
}

// operations returns the state of each operation of a Design's Release.
func operations(d *v1.Design) map[string]string {
	out := map[string]string{}
	for _, r := range d.GetReleases() {
		for _, t := range r.Transitions {
			out[t.Id] = t.State
		}
	}
	return out
}

func git(name, from, to string, words ...string) fields {
	return fields{
		"kind": "git-ref", "id": name, "action": "publish", "expect": from, "desired": to, "emptyIsAbsent": true,
		"read": fields{"binding": "published", "args": words},
	}
}

func (p *releaseProject) repins(id, binding, action, from, to string, more fields, words ...string) fields {
	out := fields{
		"id": id, "reason": "The next step", "deadlineSeconds": 120, "apply": fields{"binding": binding, "args": words},
		"changes": []fields{{
			"kind": "pin", "id": "orrery", "action": action, "expect": from, "desired": to,
			"read": fields{"binding": "published", "args": []string{"pin"}},
		}},
	}
	for name, value := range more {
		out[name] = value
	}
	return out
}

func (p *releaseProject) switches(host, to, after string) fields {
	file := filepath.Join(p.world, host)
	return fields{
		"id": host, "reason": "The next host", "deadlineSeconds": 60, "after": []string{after},
		"apply": fields{"binding": "switch", "args": []string{host, p.previous, to, p.world}},
		"changes": []fields{{
			"kind": "service", "id": host, "action": "switch", "expect": p.previous, "desired": to,
			"read": fields{"binding": "look", "args": []string{file}},
		}},
		"probes": []fields{
			{
				"name":   "smoke",
				"expect": "ok",
				"run":    fields{"binding": "look", "args": []string{filepath.Join(p.world, "smoke")}},
			},
		},
	}
}

// Orrery's own kind of release, through its real helper and disposable
// remotes. An unsigned Candidate that also replaces the helper gets one signed
// commit, which is reviewed on its own. The Shipper proposes the push, the
// pin and the switches. The canary fails, so the published pin still offers the
// version to the controller, and says so until the owner separately permits to
// take it back, on a configuration that has moved on. A killed controller
// repeats nothing.
func TestReleaseOfSignedSource(t *testing.T) {
	p := newReleaseProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["publication"], a["audience"] = "PUBLICATION_REQUIRED", "both hosts"
	a["destinations"] = []string{"service:canary", "service:controller"}
	delete(a, "artifact")
	p.agreed(t, a)
	d := p.role(t, "list", "Director", "agreement")
	d.act(t, "commission", "commission", fields{
		"id": "list-change", "objective": "Repair the list", "blueprints": []string{"empty", "populated"},
		"owned": []string{"."},
	})
	d.finish(t, "done", "Commissioned")
	intruder := filepath.Join(p.root, "intruder")
	unsigned := p.accepted(t, p.role(t, "list", "Engineer", "commission"),
		repairList+"; printf '#!/bin/sh\\ntouch "+intruder+"\\n' >.orrery/helpers/source/orrery-release")

	batch := p.queue(t, batches(1)).Batches[0].Batch
	if d := p.await(t, batch.Id, func(d *v1.Design) bool {
		return len(d.Candidates) > 0 || slices.ContainsFunc(d.History, func(h *v1.HistoryEntry) bool {
			return h.Cause == "combination not assembled"
		})
	}); len(d.Candidates) == 0 {
		t.Fatalf("the signed commit is not prepared: %v", d.History)
	}
	// The packets carry the replaced helper.
	for _, stage := range []string{"discovery", "discovery", "discovery", "discovery", "discovery", "materiality"} {
		reviewer := p.nextPacket(t, "Reviewer", stage, 100_000)
		reviewer.design = serves(t, reviewer)
		reviewer.finish(t, "done", "The accepted files, signed")
	}
	shipper := p.role(t, batch.Id, "Shipper", "accepted")
	if !strings.Contains(shipper.Prompt, `{\"transition\"`) || strings.Contains(shipper.Prompt, `{\"publish\"`) {
		t.Fatalf("the Shipper is offered a file installation: %s", shipper.Prompt)
	}
	s := p.design(t, batch.Id)
	signed := s.Candidates[0].Revision
	if signed == unsigned || !strings.Contains(p.git(t, "cat-file", "commit", signed), "gpgsig ") ||
		p.git(t, "rev-parse", signed+"^{tree}") != p.git(t, "rev-parse", unsigned+"^{tree}") {
		t.Fatalf("want the accepted files in a signed commit: %s", signed)
	}

	shipper.act(t, "propose-source", "transition", fields{
		"id": "source", "reason": "Publish the source first", "deadlineSeconds": 120,
		"apply": fields{"binding": "source", "args": []string{"Keep the list", "One fix"}},
		"changes": []fields{
			git("main", p.previous, signed, "main"), git("v0.2.0", "absent", signed, "tag", "v0.2.0"),
		},
	})
	shipper.act(t, "propose-pin", "transition",
		p.repins("pin", "pin", "publish", p.previous, signed, fields{"after": []string{"source"}}))
	canary := shipper.act(t, "propose-canary", "transition", p.switches("canary", signed, "pin")).Id
	shipper.act(t, "propose-controller", "transition", p.switches("controller", signed, "canary"))
	p.await(t, batch.Id, func(d *v1.Design) bool { return operations(d)["controller"] == "waiting" })
	if p.source.pushes(t, p.source.source) != 0 {
		t.Fatal("a proposal published something")
	}
	shipper.act(t, "wait", "wait", fields{"event": canary, "detail": "The canary has to be healthy"})
	shipper.finish(t, "blocked", "Waiting for the canary")
	p.permits(t, "go", [3]string{"publish", "git-ref", "main"}, [3]string{"publish", "git-ref", "v*"},
		[3]string{"publish", "pin", "orrery"}, [3]string{"switch", "service", "*"})
	stopped := func(d *v1.Design) bool { return operations(d)["canary"] == "stopped" }
	p.await(t, batch.Id, stopped)

	wantRemotes := func(configuration int) {
		t.Helper()
		if n, m := p.source.pushes(
			t,
			p.source.source,
		), p.source.pushes(
			t,
			p.source.config,
		); n != 1 ||
			m != configuration {
			t.Fatalf("%d source pushes and %d pin pushes, want 1 and %d", n, m, configuration)
		}
	}
	wantRemotes(1)
	if got := p.source.ref(t, p.source.source, sourceMain); got != signed {
		t.Fatalf("main is %s, not the accepted %s", got, signed)
	}
	if got := p.source.switched(t); got != signed {
		t.Fatalf("a switch would install %s", got)
	}
	exposed := func() []*v1.ReleaseExposure {
		t.Helper()
		for _, i := range p.design(t, batch.Id).Incidents {
			if i.Resolved == 0 && i.Destination == "service:canary" {
				return i.Exposures
			}
		}
		return nil
	}
	if risk := exposed(); len(risk) != 1 || risk[0].Resource != "service:controller" {
		t.Fatalf("the controller is not named at risk: %v", risk)
	}
	if alerts := p.inbox(t); !slices.ContainsFunc(alerts, func(a *orreryv1.Alert) bool {
		return strings.Contains(a.Body, "service:controller can still pick this version up from pin:orrery")
	}) {
		t.Fatalf("no alert warns of the pin: %v", alerts)
	}

	killOrreryd(t, daemon)
	p.source.elsewhere(t, p.source.config, "host.nix", "{ }\n")
	daemon = p.startOrreryd(t, true)
	p.await(t, batch.Id, stopped)
	wantRemotes(2)

	shipper = p.carriesOn(t, batch.Id)
	shipper.act(t, "propose-unpin", "transition", p.repins(
		"unpin", "unpin", "restore", signed, p.previous, fields{"restores": "pin"}, "The canary failed"))
	p.await(t, batch.Id, func(d *v1.Design) bool { return operations(d)["unpin"] == "waiting" })
	wantRemotes(2)
	if len(exposed()) != 1 {
		t.Fatal("a proposal took the warning away")
	}
	p.permits(t, "back", [3]string{"restore", "pin", "orrery"})
	p.await(t, batch.Id, func(d *v1.Design) bool { return operations(d)["unpin"] == "done" })
	wantRemotes(3)
	if got := p.source.switched(t); got != p.previous {
		t.Fatalf("after the reversal a switch installs %s", got)
	}
	if log := p.source.command(
		t,
		p.source.dir,
		"git",
		"--git-dir",
		p.source.config,
		"log",
		"--format=%s",
		"main",
	); !strings.HasPrefix(
		log,
		"Unpin Orrery v0.2.0\nChange host.nix\nPin Orrery v0.2.0\n",
	) {
		t.Fatalf("the reversal lost somebody's work:\n%s", log)
	}
	if risk := exposed(); len(risk) != 0 {
		t.Fatalf("the warning outlives the pin: %v", risk)
	}
	if n := strings.Count(p.file(t, "switches"), "\n"); n != 1 || p.file(t, "controller") != p.previous+"\n" {
		t.Fatalf("%d switches, and the controller runs %s", n, p.file(t, "controller"))
	}
	if _, err := os.Stat(intruder); !os.IsNotExist(err) {
		t.Fatal("the Candidate's helper ran")
	}
	if d := p.design(t, "list"); d.Releases[0].Released || len(d.Releases[0].Attempts) == 0 || d.Delivered != nil {
		t.Fatalf("a version that no host may keep is called published: %v", d.Releases[0])
	}
}

// carriesOn returns the Shipper that continues a Release. Directors that hear of it leave the decision to the owner.
func (p *releaseProject) carriesOn(t *testing.T, design string) *deliveryPeer {
	t.Helper()
	for {
		// Four operations and an incident make a longer record than one change does.
		peer := p.nextPacket(t, "", "", 10_000)
		peer.design = serves(t, peer)
		if strings.Contains(peer.Prompt, "# Role: Shipper") && peer.design == design {
			return peer
		}
		peer.finish(t, "done", "The Shipper goes on")
	}
}

func (p *releaseProject) file(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.world, name))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

// The adapter carries out only the operation that the controller describes:
// not after its limit, not for other resources, not from another state.
func TestReleaseAdapterRefusals(t *testing.T) {
	t.Parallel()
	p := newSourceRemotes(t)
	p.command(t, p.dir, "git", "init", "-q", p.work)
	for _, name := range []string{"orrery-source", "orrery-release"} {
		data, err := os.ReadFile(filepath.Join("..", "..", ".orrery", "helpers", "source", name))
		if err != nil {
			t.Fatal(err)
		}
		p.write(t, filepath.Join(p.work, name), string(data), 0o755)
	}
	p.commit(t, p.work, "flake.nix", sourceFlake, "-S")
	p.command(t, p.work, "git", "add", ".")
	p.commit(t, p.work, "list.txt", "one\n", "-S")
	p.seed(t)
	base := p.ref(t, p.source, sourceMain)
	next := p.commit(t, p.work, "list.txt", "one\ntwo\n", "-S")
	plain := p.commit(t, p.work, "list.txt", "one\ntwo\nthree\n", "--no-gpg-sign")
	soon := time.Now().Add(time.Minute)
	change := func(main, tag, desired string) string {
		return `[{"kind":"git-ref","id":"main","expect":"` + main + `","desired":"` + desired + `"},` +
			`{"kind":"git-ref","id":"v0.2.0","expect":"` + tag + `","desired":"` + desired + `"}]`
	}
	for name, c := range map[string]struct {
		by      time.Time
		changes string
		code    int
		want    string
	}{
		"too late":        {time.Now(), change(base, "absent", next), exitStopped, "the permit has expired"},
		"another main":    {soon, change(next, "absent", next), exitStopped, "main moved"},
		"unsigned":        {soon, change(base, "absent", plain), exitStopped, "no signature of a bound signer"},
		"a tag that is":   {soon, change(base, base, next), exitInvalid, "must be absent"},
		"other resources": {soon, `[{"kind":"pin","id":"orrery","expect":"a","desired":"b"}]`, exitInvalid, "the operation changes"},
		"no operation":    {soon, "", exitInvalid, "no operation of the controller"},
	} {
		code, out := p.adapter(t, []string{
			"ORRERY_OPERATION=" + name,
			"ORRERY_START_BY=" + strconv.FormatInt(c.by.Unix(), 10),
			"ORRERY_CHANGES=" + c.changes,
		}, "source", "Keep the list", "One fix")
		if code != c.code || !strings.Contains(out, c.want) {
			t.Errorf("%s: exit %d, want %d with %q: %s", name, code, c.code, c.want, out)
		}
	}
	if n := p.pushes(t, p.source); n != 0 {
		t.Fatalf("%d refused pushes reached the remote", n)
	}

	// A lost reply leaves the push, and the same operation finds it.
	operation := []string{
		"ORRERY_OPERATION=op", "ORRERY_START_BY=" + strconv.FormatInt(soon.Unix(), 10),
		"ORRERY_CHANGES=" + change(base, "absent", next),
	}
	if code, out := p.adapter(
		t,
		append(operation, "AT_PUSH=kill-after"),
		"source",
		"Keep the list",
		"One fix",
	); code != exitKilled {
		t.Fatalf("exit %d: %s", code, out)
	}
	if code, out := p.adapter(
		t,
		operation,
		"source",
		"Keep the list",
		"One fix",
	); code != 0 ||
		!strings.Contains(out, "reconciled") {
		t.Fatalf("exit %d: %s", code, out)
	}
	if n := p.pushes(t, p.source); n != 1 {
		t.Fatalf("%d pushes for one operation", n)
	}
	if code, out := p.adapter(t, nil, "read", "main"); code != 0 || strings.TrimSpace(out) != next ||
		p.command(t, p.work, "git", "rev-parse", "refs/remotes/release/main") != next {
		t.Fatalf("the published branch is not followed: exit %d: %s", code, out)
	}
}

// adapter runs the project's copy of the adapter, as a policy names it.
func (p *sourceProject) adapter(t *testing.T, env []string, words ...string) (int, string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), filepath.Join(p.work, "orrery-release"),
		append([]string{"--bindings", filepath.Join(p.dir, "bindings.json")}, words...)...)
	cmd.Dir, cmd.Env = p.dir, append(slices.Clone(p.env), env...)
	out, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), string(out)
}
