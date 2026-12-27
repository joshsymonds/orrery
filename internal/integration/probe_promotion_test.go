package integration_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const nextBuild = "3333333333333333333333333333333333333333"

// refused checks that a phase does not start from a phase that did not pass.
func (f *probeFleet) refused(t *testing.T, phase string) {
	t.Helper()
	cmd := f.command(t, phase)
	out, _ := cmd.CombinedOutput()
	if code := cmd.ProcessState.ExitCode(); code != 2 || !strings.Contains(string(out), "that passed") {
		t.Fatalf("%s should be refused, exited %d: %s", phase, code, out)
	}
}

// canaryAttempts reads the durable record of the canary phase.
func (f *probeFleet) canaryAttempts(t *testing.T) (attempts []probeReport) {
	t.Helper()
	data, err := os.ReadFile(f.record)
	if os.IsNotExist(err) {
		return nil
	}
	var record struct {
		Phases map[string][]probeReport `json:"phases"`
	}
	if err != nil || json.Unmarshal(data, &record) != nil {
		t.Fatalf("read %s: %v", f.record, err)
	}
	return record.Phases["canary"]
}

// withPlan runs a case under a plan and a record of its own.
func (f *probeFleet) withPlan(t *testing.T, name string, change fields, run func()) {
	t.Helper()
	record := f.record
	hosts, _ := f.plan["hosts"].(fields)
	host, ok := hosts[probeCanary].(fields)
	if !ok {
		t.Fatal("no canary in the plan")
	}
	kept := fields{}
	for key, value := range change {
		kept[key] = host[key]
		host[key] = value
	}
	f.record = filepath.Join(f.root, name+".json")
	defer func() {
		f.record = record
		for key, value := range kept {
			if host[key] = value; value == nil {
				delete(host, key)
			}
		}
	}()
	run()
}

// A real Shipping stage reads the probe's verdict before it writes the next stage. Each unsound pairing stops it, and only
// the healthy one promotes. The controller is the old one throughout.
func TestProbePromotion(t *testing.T) {
	f := newProbeFleet(t)
	f.extra = f.target + "-everyone"
	probe, err := filepath.Abs(probePath)
	if err != nil {
		t.Fatal(err)
	}
	first := local(f.target)
	first["verify"] = fields{
		"running": fields{"command": []string{f.target}}, "deadlineSeconds": 120,
		"checks": []fields{{"name": "canary", "expect": "verdict pass", "argv": []string{
			probe, "canary", "--plan", filepath.Join(f.root, "plan.json"), "--record", f.record, "--check",
		}}},
	}
	f.policy(t, fields{"stages": []fields{stage("canary", first), stage("everyone", local(f.extra))}})
	f.startController(t, priorBuild)
	f.startCanary(t, priorBuild)

	// A session is not the owner, whatever it runs. Asking again would not change that, so the probe does not wait.
	inside := f.command(t, "baseline")
	inside.Env = append(inside.Env, "ORRERY_SESSION=example")
	f.withPlan(t, "session", nil, func() { inside.Args[len(inside.Args)-1] = f.record })
	if out, _ := inside.CombinedOutput(); inside.ProcessState.ExitCode() != 2 ||
		!strings.Contains(string(out), "as the owner") {
		t.Fatalf("a session ran the probe, exit %d: %s", inside.ProcessState.ExitCode(), out)
	}

	// What was distributed must be what the plan names, and a host that cannot be read is not ready.
	shims := filepath.Join(f.root, "shims")
	stepReadoptWrite(t, filepath.Join(shims, "nix-store"), "#!"+f.shell+"\necho sha256:other\n")
	if err = os.Chmod(filepath.Join(shims, "nix-store"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, one := range map[string]struct {
		change        fields
		verdict, want string
	}{
		"hash": {
			fields{"hash": "sha256:intended", "shell": []string{"env", "PATH=" + shims + ":" + envLookup(f.env)("PATH"), "sh", "-c"}},
			"fail", "has hash sha256:other",
		},
		"revision": {fields{"revision": nextBuild}, "fail", "records revision " + shippedBuild},
		"absent":   {fields{"package": filepath.Join(f.root, "absent")}, "unknown", "is not on the host"},
		"offline":  {fields{"shell": []string{"false"}}, "unknown", "false exited with 1"},
	} {
		f.withPlan(t, name, one.change, func() {
			r := f.probe(t, "baseline", soon())
			c := r.claim(t, "package "+probeCanary)
			if r.Verdict != one.verdict || !strings.Contains(c.Detail, one.want) {
				t.Errorf("%s: want %s with %q: %+v", name, one.verdict, one.want, r)
			}
			f.refused(t, "canary")
		})
	}

	// The remote operation is broken before anything is replaced, which says nothing about the new release.
	broken := filepath.Join(f.root, "destination", "bin", "sha256sum")
	breakRemote := func() { writeFile(t, broken, "#!"+f.shell+"\nexit 9\n", 0o700) }
	breakRemote()
	f.withPlan(t, "broken", nil, func() {
		r := f.probe(t, "baseline")
		if c := r.claim(t, "remote command "+probeCanary); r.Verdict != "fail" || c.Outcome != "fail" {
			t.Fatalf("a broken baseline passed: %+v", r)
		}
		f.refused(t, "canary")
	})
	if err = os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	f.passes(t, "baseline")

	// The switch left the earlier node running. It answers remote commands, and it is still the wrong software.
	if stale := f.probe(t, "canary"); stale.Verdict != "fail" {
		t.Fatalf("a stale process passed: %+v", stale)
	}
	f.accepted(t, f.started(t, "list", "list"), repairList)
	shipper := f.role(t, "list", "Shipper", "accepted")
	effect := shipper.act(t, "install", "publish", f.target).GetEffect()
	if !effect.GetConfirmed() || !strings.Contains(effect.GetUncertainty(), "canary exited with 1") {
		t.Fatalf("want a confirmed write and an unhealthy canary: %v", effect)
	}
	if got := f.remoteCommand(t, "stale", "--host", probeCanary, "--await", "--", "true"); got.Phase != "passed" {
		t.Fatalf("the control needs a stale node that answers: %+v", got)
	}
	f.unpromoted(t, "process "+probeCanary+"/node", "still runs")

	// Registration takes the new node some seconds. A probe killed meanwhile goes on under the same deadline.
	f.replaceCanary(t, shippedBuild)
	waiting := f.command(t, "canary", "--attempt", "delayed")
	if err = waiting.Start(); err != nil {
		t.Fatal(err)
	}
	looked := func() bool {
		attempts := f.canaryAttempts(t)
		return len(attempts) == 2 && attempts[1].Looks > 0
	}
	waitUntil(t, looked)
	if err = waiting.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if waiting.Wait() == nil {
		t.Fatal("the probe decided before it was interrupted")
	}
	before := f.canaryAttempts(t)[1]
	after := f.passes(t, "canary", "--attempt", "delayed")
	if before.Verdict != "unknown" || after.Deadline != before.Deadline || after.Looks <= before.Looks ||
		len(f.canaryAttempts(t)) != 2 {
		t.Fatalf("a restart must keep the attempt and its deadline: %+v, then %+v", before, after)
	}

	// The right process is registered and cannot do the work.
	breakRemote()
	unusable := f.probe(t, "canary", "--attempt", "unusable")
	if unusable.Verdict != "fail" || unusable.claim(t, "process "+probeCanary+"/node").Outcome != "pass" ||
		unusable.claim(t, "registration "+probeCanary).Outcome != "pass" {
		t.Fatalf("a failed remote command passed: %+v", unusable)
	}
	f.unpromoted(t, "remote command "+probeCanary, "failed")
	if err = os.Remove(broken); err != nil {
		t.Fatal(err)
	}

	// The right process is registered and does not answer. No restart gives it more time.
	if err = f.remote.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	silent := f.probe(t, "canary", "--attempt", "silent", soon())
	again := f.probe(t, "canary", "--attempt", "silent", "--deadline=9999999999")
	if silent.Verdict != "unknown" || again.Verdict != "unknown" || again.Deadline != silent.Deadline ||
		again.Looks != silent.Looks {
		t.Fatalf("missing evidence at the deadline is unknown for good: %+v, then %+v", silent, again)
	}
	// The deadline can interrupt the last look anywhere, even before it asked the node. It never reports that this worked.
	for _, c := range silent.Claims {
		if c.Name == "remote command "+probeCanary && c.Outcome == "pass" {
			t.Fatalf("a node that does not answer passed: %+v", silent)
		}
	}
	f.stays(t, "a silent node")
	if err = f.remote.cmd.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}

	// The owner verifies the healthy canary and retries the stage. It writes nothing there again and goes on.
	f.passes(t, "canary", "--attempt", "healthy")
	f.control(t, "again", "rollout", fields{"candidate": "list-candidate", "reason": "The canary was replaced"})
	d := f.await(t, "list", func(d *v1.Design) bool { return d.Releases[0].Released })
	if installs(d) != 2 || d.Releases[0].Health != "healthy" {
		t.Fatalf("want one write for each destination: %v", d.Releases[0])
	}
	runs(t, f.extra, "[]")
	f.passes(t, "snapshot")

	// Evidence belongs to the process that gave it.
	f.replaceCanary(t, shippedBuild)
	if r := f.probe(t, "snapshot", "--attempt", "restarted"); r.Verdict != "fail" ||
		!strings.Contains(r.claim(t, "process "+probeCanary+"/node").Detail, "since it was exercised") {
		t.Fatalf("a canary that nobody exercised passed: %+v", r)
	}
	f.incompatible(t)
	f.stopController(t)
}

// unpromoted checks that the latest canary attempt failed for this reason, and that neither the next stage nor the next
// phase went ahead.
func (f *probeFleet) unpromoted(t *testing.T, name, why string) {
	t.Helper()
	attempts := f.canaryAttempts(t)
	last := attempts[len(attempts)-1]
	if c := last.claim(t, name); c.Outcome == "pass" || !strings.Contains(c.Detail, why) {
		t.Fatalf("want %s to say %q: %+v", name, why, last)
	}
	f.stays(t, name)
}

// stays checks that nothing went past the canary.
func (f *probeFleet) stays(t *testing.T, past string) {
	t.Helper()
	if _, err := os.Stat(f.extra); !os.IsNotExist(err) {
		t.Fatalf("promoted past %s", past)
	}
	f.refused(t, "snapshot")
}

// incompatible replaces the canary with a node of the next fleet protocol, built from this tree. The controller hears
// from it and gives it no work.
func (f *probeFleet) incompatible(t *testing.T) {
	t.Helper()
	source, err := filepath.Abs("../protocol/protocol.go")
	if err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	const declared = "const FleetProtocolVersion uint32 = "
	next := strings.Replace(string(text), declared, declared+"1000 + ", 1)
	if next == string(text) {
		t.Fatal("the fleet protocol version is declared in another way")
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "protocol.go"), next, 0o600)
	overlay, err := json.Marshal(fields{"Replace": fields{source: filepath.Join(dir, "protocol.go")}})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "overlay.json"), string(overlay), 0o600)
	f.packages[nextBuild] = f.install(t, nextBuild)
	program := filepath.Join(f.packages[nextBuild], "bin", "orrery")
	if err = os.Remove(program); err != nil {
		t.Fatal(err)
	}
	build := exec.CommandContext(t.Context(), "go", "build", "-overlay", filepath.Join(dir, "overlay.json"),
		"-o", program, "../../cmd/orrery")
	if out, buildErr := build.CombinedOutput(); buildErr != nil {
		t.Fatalf("build the next node: %v: %s", buildErr, out)
	}
	f.withPlan(t, "incompatible", fields{"package": f.packages[nextBuild], "revision": nextBuild}, func() {
		f.passes(t, "baseline")
		f.replaceCanary(t, nextBuild)
		r := f.probe(t, "canary")
		if r.Verdict != "fail" || r.claim(t, "process "+probeCanary+"/node").Outcome != "pass" ||
			!strings.Contains(r.claim(t, "registration "+probeCanary).Detail, "coordinated upgrade") {
			t.Fatalf("an incompatible pair passed: %+v", r)
		}
		f.refused(t, "snapshot")
	})
}
