package integration_test

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// These journeys use only what an owner or a role can use: the owner's CLI, the
// role's delivery tools and the effects of the commands themselves.
// grantHosts represents an existing legacy list.
func (p *deliveryProject) grantHosts(t *testing.T, names ...string) {
	t.Helper()
	hosts := make([]fields, 0, len(names))
	for _, name := range names {
		hosts = append(hosts, fields{"host": name})
	}
	p.control(t, "grant-hosts", "environment", fields{"activate": "host", "scheduling": fields{"hosts": hosts}})
}

// launches counts the physical starts a command recorded for itself.
func (p *deliveryProject) launchesOf(t *testing.T, name string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.root, "launch-"+name))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return len(strings.Fields(string(data)))
}

// launching returns a command that records its start and host, then runs script.
func (p *deliveryProject) launching(name, script string) []string {
	return []string{"sh", "-ec", p.recording(name) + "; " + script}
}

func (p *deliveryProject) recording(name string) string {
	return fmt.Sprintf("echo started >>%q", filepath.Join(p.root, "launch-"+name))
}

func (d *deliveryPeer) runMCPCommand(t *testing.T, input fields) *v1.RunCommandResponse {
	t.Helper()
	raw := d.run(t, fields{"mcp": "run_command", "input": input}, true)
	var result v1.RunCommandResponse
	if err := protojson.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatal(err)
	}
	return &result
}

// gateway holds every command that connects to it until the test releases it.
func (p *deliveryProject) gateway(t *testing.T) (string, <-chan net.Conn) {
	t.Helper()
	socket := filepath.Join(p.root, "gate")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	held := make(chan net.Conn, 8)
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			held <- conn
		}
	}()
	return fmt.Sprintf(
		`python3 -c 'import socket,sys; s=socket.socket(socket.AF_UNIX); s.connect(sys.argv[1]); s.recv(1)' %q`,
		socket,
	), held
}

func takeHeld(t *testing.T, held <-chan net.Conn) net.Conn {
	t.Helper()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case conn := <-held:
		t.Cleanup(func() { conn.Close() })
		return conn
	case <-guard:
		t.Fatal("command never started")
	}
	return nil
}

// Journey 1. A Director and an Engineer each schedule a process, disconnect
// and lose the controller. Each outcome is recovered by operation ID.
func TestSchedulingRecoversByOperation(t *testing.T) {
	p := newDeliveryProject(t)
	p.capacity(t, 0)
	hold, held := p.gateway(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.fleet(t, fields{"operationId": "local", "enroll": fields{"name": testHost, "cpus": 8, "memoryMib": 16384}})
	p.agree(t)
	need := fields{"cpus": 2, "memoryMib": 1024}

	d := p.next(t, "Director", "agreement")
	d.act(t, "commission", "commission", orderedChange("render", "list"))
	// A conversation Director has no workspace. Schedule the accepted revision
	// alongside a second Engineer's workspace and recover both after restart.
	// Only the accepted revision renders an empty list as [] instead of [null].
	probe := fields{"argv": p.launching("director", hold+"; ./list; ./list 3"), "async": true, "schedule": need}
	d.refused(t, "no-workspace", "capture", probe, "accepted Candidate")
	render := p.next(t, "Engineer", "commission")
	revision := render.commit(t, repairList)
	render.act(t, "submit", "submit", fields{"id": "fixed"})
	render.finish(t, "ready", "Fixed")
	p.accept(t)
	p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	probe["revision"] = "fixed"
	d.act(t, "by-director", "capture", probe)
	d.act(t, "examples", "commission", orderedChange("examples", "example"))
	e := p.next(t, "Engineer", "commission")
	d.send(t, fields{"prose": "Commissioned"})
	p.returned(t, d.Session)
	work := fields{"argv": p.launching("engineer", hold+"; ./list; ./list 4; exit 3"), "async": true, "schedule": need}
	submitted := e.runMCPCommand(t, fields{"operationId": "by-engineer", "argv": work["argv"], "schedule": need})
	if submitted.Execution == "" || submitted.Execution != e.act(t, "by-engineer", "capture", work).Attempt.Execution {
		t.Fatal("different replay")
	}
	e.run(t, e.action("by-engineer", "capture", fields{"argv": []string{"false"}, "schedule": need}), false)
	first, second := takeHeld(t, held), takeHeld(t, held)
	e.finish(t, "blocked", "Waiting for scheduled evidence")
	p.returned(t, e.Session)

	killOrreryd(t, daemon)
	first.Close()
	second.Close()
	daemon = p.startOrreryd(t, true)
	reader := p.next(t, "Director", "")
	if reader.Session != d.Session {
		t.Fatalf("Director changed from %s to %s after restart", d.Session, reader.Session)
	}
	for id, want := range map[string]struct {
		exit int32
		text string
	}{"by-director": {0, "[]\n[3]"}, "by-engineer": {3, "[null]\n[4]"}} {
		r := reader.scheduledRead(t, id, id == "by-director", true)
		if id == "by-director" && r.GetObservation().GetRevision() != revision {
			t.Fatal("lost accepted revision", r)
		}
		if r.Observation == nil || r.Observation.ExitCode == nil || r.Observation.GetExitCode() != want.exit ||
			strings.TrimSpace(r.Observation.Evidence.Text) != want.text {
			t.Errorf("%s recovered %v", id, r)
		}
	}
	if a, b := p.launchesOf(t, "director"), p.launchesOf(t, "engineer"); a != 1 || b != 1 {
		t.Errorf("physical launches: director %d, engineer %d, want one each", a, b)
	}
	reader.send(t, fields{"prose": "read"})
}

func (d *deliveryPeer) scheduledRead(t *testing.T, id string, mcp, await bool) *v1.InspectResponse {
	t.Helper()
	k := "tool"
	if mcp {
		k = "mcp"
	}
	raw := d.run(
		t,
		fields{k: d.inspectTool(), "input": fields{"designId": "list", "part": "attempt", "id": id, "await": await}},
		true,
	)
	r := new(v1.InspectResponse)
	if err := protojson.Unmarshal([]byte(raw), r); err != nil || r.Attempt == nil {
		t.Fatalf("attempt %s: %s %v", id, raw, err)
	}
	return r
}

// fleet runs one owner fleet operation through the CLI.
func (p *deliveryProject) fleet(t *testing.T, input fields) {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	got := runCommand(t, "orrery", string(raw), p.env, "delivery", "fleet")
	wantExit(t, got, 0)
}
func (p *deliveryProject) capacity(t *testing.T, busy int) {
	t.Helper()
	dir := filepath.Join(p.root, "proc")
	stepReadoptWrite(t, filepath.Join(dir, "meminfo"), "MemTotal: 33554432 kB\nMemAvailable: 33554432 kB\n")
	stepReadoptWrite(t, filepath.Join(dir, "stat"), fmt.Sprintf("cpu  %d 0 0 1000 0 0 0 0 0 0\n", 100*busy))
	p.env = append(p.env, "ORRERY_PROC="+p.root)
}
func (p *deliveryProject) readFleet(t *testing.T) *v1.FleetResponse {
	t.Helper()
	got := runCommand(t, "orrery", "{}", p.env, "delivery", "fleet")
	wantExit(t, got, 0)
	r := new(v1.FleetResponse)
	if err := protojson.Unmarshal([]byte(got.stdout), r); err != nil {
		t.Fatal(err, got.stdout)
	}
	return r
}

func (d *deliveryPeer) schedule(t *testing.T, id string, argv []string, need fields) {
	t.Helper()
	d.act(t, id, "capture", fields{"argv": argv, "async": true, "schedule": need})
}

// commitFlake adds the lock to the base before anything is agreed.
func (p *deliveryProject) commitFlake(t *testing.T) {
	t.Helper()
	for file, text := range map[string]string{"flake.nix": "{ outputs = _: { }; }\n", "flake.lock": "{}\n"} {
		if err := os.WriteFile(filepath.Join(p.repo, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p.git(t, "add", ".")
	p.git(t, "commit", "-qm", "Lock tools")
	p.base = p.git(t, "rev-parse", "HEAD")
}

func (p *deliveryProject) namedShell(t *testing.T) {
	t.Helper()
	p.commitFlake(t)
	for name, script := range map[string]string{
		"nix": `test "$1 $2 $4" = "develop --no-update-lock-file --command"
case "$3" in
 .#ci) export TOOL=ci;;
 .#other) export TOOL=other;;
 *) exit 64;;
esac
shift 4
export PATH=/nix/store/00000000000000000000000000000000-tools/bin:$PATH
exec "$@"`,
		"nix-store": `case "$*" in
 *--add-root*) ;;
 *--requisites*) echo /nix/store/00000000000000000000000000000000-tools;;
 *--hash*) echo synthetic;;
 *) exit 64;;
esac`,
	} {
		if err := os.WriteFile(
			filepath.Join(p.root, name),
			[]byte("#!"+p.shell+"\nset -e\n"+script+"\n"),
			0o700,
		); err != nil {
			t.Fatal(err)
		}
	}
	p.env = append(p.env, "PATH="+p.root+":"+os.Getenv("PATH"))
}

func TestSchedulingSharesOneLaunch(t *testing.T) {
	p := newDeliveryProject(t)
	p.capacity(t, 0)
	p.namedShell(t)
	hold, held := p.gateway(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.fleet(
		t,
		fields{
			"operationId": "priced",
			"enroll":      fields{"name": testHost, "cpus": 8, "memoryMib": 16384, "hourlyMicros": 3600000},
		},
	)
	e := p.direct(t, "")
	argv := p.launching("baseline", hold+`; echo "$TOOL" | tee report`)
	policy := fields{
		"budgetMicros": 1000000000,
		"outputs":      []fields{{"argv": argv, "paths": []string{"report"}}},
	}
	configure := func(id, shell string) {
		p.control(t, id, "environment", fields{"activate": "flake", "shell": shell, "scheduling": policy})
	}
	configure("reports", "ci")
	fresh, share := fields{"cpus": 1, "memoryMib": 512}, fields{"cpus": 1, "memoryMib": 512, "reuse": true}
	read := func(id, tool string, mcp bool) *v1.CommandAttempt {
		t.Helper()
		r := e.scheduledRead(t, id, mcp, true)
		a := r.Attempt
		if r.Observation == nil || r.Observation.GetExitCode() != 0 || r.Observation.ExitCode == nil ||
			strings.TrimSpace(r.Observation.Evidence.Text) != tool {
			t.Fatalf("%s: %v", id, r)
		}
		b, err := os.ReadFile(filepath.Join(a.Placement.Outputs, "report"))
		if err != nil || strings.TrimSpace(string(b)) != tool {
			t.Fatalf("%s report %q %v %v", id, b, err, a)
		}
		// Await returns the result. A reservation can settle its charge later.
		if a.Placement.Outcome == "ran" && !a.Placement.Cleaned {
			p.until(t, func(s *v1.Design) bool {
				for _, settled := range s.Attempts {
					if settled.Id == id && settled.Placement.GetCleaned() {
						a = settled
						return true
					}
				}
				return false
			})
		}
		return a
	}
	e.schedule(t, "warm", argv, fresh)
	takeHeld(t, held).Close()
	warm := read("warm", "ci", true)
	p.fleet(t, fields{"operationId": "share-on", "enable": fields{"reuse": true}})
	request := func(surface, id string, reuse bool) fields {
		input := fields{"operationId": id, "argv": argv, "schedule": fresh}
		if reuse {
			input["reuse"] = true
		}
		return fields{surface: "run_command", "input": input}
	}
	ids := []string{"one", "two", "three"}
	calls := []fields{request("tool", ids[0], true), request("mcp", ids[1], true), request("tool", ids[2], true)}
	// The MCP client can reject a call before either CLI gets a reply.
	input, ok := calls[1]["input"].(fields)
	if !ok {
		t.Fatal("missing MCP input")
	}
	input["unadvertised"] = true
	if got := e.run(t, fields{"parallel": calls, "sessions": p.sessions}, false); !strings.Contains(
		got, "run_command does not offer unadvertised=True",
	) {
		t.Fatalf("missing MCP rejection: %s", got)
	}
	delete(input, "unadvertised")
	e.run(t, fields{"parallel": calls, "sessions": p.sessions}, true)
	conn := takeHeld(t, held)
	joined := func(want int) {
		p.until(t, func(s *v1.Design) bool {
			count := 0
			for _, a := range s.Attempts {
				if a.Placement.GetOutcome() == "joined" && a.Ended == 0 {
					count++
				}
			}
			return count == want
		})
	}
	joined(2)
	e.schedule(t, "detached", argv, share)
	joined(3)
	if a := e.scheduledRead(t, "detached", false, false).Attempt; a.Placement.Outcome != "joined" || a.Ended != 0 {
		t.Fatal(a)
	}
	e.act(t, "detach", "stopAttempt", "detached")
	if a := e.scheduledRead(
		t,
		"detached",
		true,
		true,
	).Attempt; a.Status.Phase != "stopped" ||
		a.Placement.Launches != 0 || a.Placement.CostMicros != 0 {
		t.Fatal(a)
	}
	conn.Close()
	var paid, started int64
	for n, id := range ids {
		a := read(id, "ci", n != 1)
		if a.Manifest.Environment != warm.Manifest.Environment || a.Id != id {
			t.Error("identity", a, warm)
		}
		switch a.Placement.Outcome {
		case "ran":
			if a.Placement.Launches != 1 || a.Placement.CostMicros <= 0 {
				t.Error(a)
			}
		case "joined":
			if a.Placement.Launches != 0 || a.Placement.CostMicros != 0 {
				t.Error(a)
			}
		default:
			t.Error(a)
		}
		paid += a.Placement.CostMicros
		started += a.Placement.Launches
	}
	if paid <= 0 || started != 1 || p.launchesOf(t, "baseline") != 2 {
		t.Fatalf("cost %d, receipts %d, launches %d", paid, started, p.launchesOf(t, "baseline"))
	}
	e.run(t, request("mcp", "later", true), true)
	// A miss would wait at the gate forever if we immediately awaited its result.
	p.until(t, func(s *v1.Design) bool {
		for _, a := range s.Attempts {
			if a.Id == "later" {
				if a.Placement.GetLaunches() != 0 {
					t.Fatal("expected hit launched a command", a)
				}
				return a.Ended != 0
			}
		}
		return false
	})
	if a := read(
		"later",
		"ci",
		false,
	); a.Placement.Outcome != "hit" || a.Placement.Original == "" ||
		a.Placement.Launches != 0 || a.Placement.CostMicros != 0 {
		t.Error(a)
	}
	e.run(t, request("tool", "fresh", false), true)
	retry := e.act(t, "again", "retryAttempt", "later")
	if retry.Attempt == nil ||
		e.act(t, "again", "retryAttempt", "later").Attempt.GetExecution() != retry.Attempt.Execution {
		t.Fatal("retry lost identity", retry)
	}
	takeHeld(t, held).Close()
	takeHeld(t, held).Close()
	a, b := read("fresh", "ci", true), read("again", "ci", false)
	if a.Execution == b.Execution || b.Schedule.Reuse {
		t.Error(a, b)
	}
	configure("different", "other")
	e.schedule(t, "different-shell", argv, share)
	takeHeld(t, held).Close()
	different := read("different-shell", "other", true)
	if different.Placement.Outcome != "ran" {
		t.Error(different)
	}
	total := warm.Placement.CostMicros + paid + a.Placement.CostMicros + b.Placement.CostMicros + different.Placement.CostMicros
	got := p.readFleet(t)
	if got.Launches != 5 || got.CostMicros <= paid || got.CostMicros != total ||
		p.launchesOf(t, "baseline") != 5 {
		t.Errorf("want five launches costing %d, got %v", total, got)
	}
}

func (p *deliveryProject) placementReason(t *testing.T, id, why string) {
	t.Helper()
	p.until(t, func(s *v1.Design) bool {
		for _, a := range s.Attempts {
			if a.Id != id {
				continue
			}
			if a.Started != 0 || a.Ended != 0 {
				t.Fatalf("expected request waiting for %q, got %v", why, a)
			}
			reason := strings.ToLower(a.Placement.GetReason())
			if strings.Contains(reason, why) {
				return true
			}
		}
		return false
	})
}

// Enroll only once the request is durable. The host is an already running
// disposable node with synthetic prices. No provisioner participates.
func TestSchedulingUsesATransientWorker(t *testing.T) {
	p := newDeliveryProject(t)
	p.capacity(t, 0)
	hold, held := p.gateway(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	argv := p.launching("burst", hold+"; ./list 3")
	need := fields{"cpus": 2, "memoryMib": 1024, "seconds": 600, "repeatable": true}
	e.schedule(t, "burst", argv, need)
	p.placementReason(t, "burst", "enroll")
	p.fleet(
		t,
		fields{
			"operationId": "transient",
			"enroll": fields{
				"name":         testHost,
				"cpus":         4,
				"memoryMib":    8192,
				"transient":    true,
				"expires":      time.Now().Add(6 * time.Hour).UnixMilli(),
				"hourlyMicros": 1000000,
				"budgetMicros": 5000000,
			},
		},
	)
	policy := fields{}
	configure := func(id string) { p.control(t, id, "environment", fields{"activate": "host", "scheduling": policy}) }
	configure("unfunded")
	p.placementReason(t, "burst", "budget")
	e.schedule(t, "effect", argv, fields{"cpus": 2, "memoryMib": 512})
	p.placementReason(t, "effect", "interruptible")
	e.act(t, "withdraw", "stopAttempt", "effect")
	if a := e.scheduledRead(
		t,
		"effect",
		true,
		true,
	).Attempt; a.Status.Phase != "stopped" || a.Placement.Launches != 0 ||
		p.launchesOf(t, "burst") != 0 {
		t.Fatal(a)
	}
	policy["budgetMicros"] = 2000000
	configure("funded")
	first := takeHeld(t, held)
	p.until(t, func(s *v1.Design) bool {
		for _, a := range s.Attempts {
			if a.Id == "burst" && a.Placement.GetLaunches() == 1 {
				return true
			}
		}
		return false
	})
	p.fleet(t, fields{"operationId": "drain", "drain": testHost})
	p.fleet(t, fields{"operationId": "gone", "interrupt": testHost})
	first.Close()
	p.until(t, func(s *v1.Design) bool {
		for _, a := range s.Attempts {
			if a.Id == "burst" && a.Status.Generation > 1 && a.Started == 0 {
				return true
			}
		}
		return false
	})
	e.act(t, "cancel-replacement", "stopAttempt", "burst")
	if a := e.scheduledRead(
		t,
		"burst",
		false,
		true,
	).Attempt; a.Status.Phase != "stopped" || a.Placement.Launches != 1 ||
		p.launchesOf(t, "burst") != 1 {
		t.Fatal(a)
	}
}

// Take the baseline through the CLI and reuse the owner's session client
// for repeated reads while the worker is held.
func (p *deliveryProject) waitForFleetSample(t *testing.T, seen int64) {
	t.Helper()
	guard, stop := waittest.Guard(t)
	defer stop()
	// Quiet hosts report on a seconds-long cadence.
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-guard:
			t.Fatalf("no fleet sample more than one second after %d", seen)
		case <-ticker.C:
		}
		code, body := p.request(t, "Fleet", fields{})
		var fleet v1.FleetResponse
		err := protojson.Unmarshal([]byte(body), &fleet)
		if code != 200 || err != nil || len(fleet.Hosts) != 1 {
			t.Fatalf("fleet %d: %s (%v)", code, body, err)
		}
		if fleet.Hosts[0].Seen > seen+time.Second.Milliseconds() {
			return
		}
	}
}

func TestSchedulingReportsAContaminatedQuietRun(t *testing.T) {
	p := newDeliveryProject(t)
	p.capacity(t, 0)
	hold, held := p.gateway(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.fleet(t, fields{"operationId": "steady", "enroll": fields{"name": testHost, "cpus": 8, "memoryMib": 16384}})
	e := p.direct(t, "")
	p.grantHosts(t, testHost)
	need := fields{"cpus": 2, "memoryMib": 1024, "quiet": true}
	e.schedule(t, "clean", p.launching("clean", "./list 3"), need)
	if r := e.scheduledRead(
		t,
		"clean",
		false,
		true,
	); len(r.Attempt.Placement.Interference) != 0 || r.Observation == nil ||
		r.Observation.GetExitCode() != 0 || r.Observation.ExitCode == nil {
		t.Fatal(r)
	}
	for n, id := range []string{"short", "sampled"} {
		e.schedule(t, id, p.launching(id, hold), need)
		conn := takeHeld(t, held)
		if n == 1 {
			e.schedule(t, "beside", p.launching("beside", "./list 3"), fields{"cpus": 1, "memoryMib": 512})
			p.placementReason(t, "beside", "quiet")
			if p.launchesOf(t, "beside") != 0 {
				t.Fatal("overlap")
			}
		}
		var seen int64
		if n == 1 {
			seen = p.readFleet(t).Hosts[0].Seen
		}
		p.capacity(t, (n+1)*100000)
		if n == 1 {
			p.waitForFleetSample(t, seen)
		}
		conn.Close()
		r := e.scheduledRead(t, id, true, true)
		if len(r.Attempt.Placement.Interference) == 0 ||
			!strings.Contains(r.Observation.GetEvidence().GetLimitations(), "Other work used") ||
			r.Observation.GetExitCode() != 0 || r.Observation.ExitCode == nil {
			t.Fatal(r)
		}
	}
	r := e.scheduledRead(t, "beside", false, true)
	if r.Attempt.Placement.QueueMillis <= 0 || r.Attempt.Placement.RunMillis <= 0 || p.launchesOf(t, "beside") != 1 {
		t.Fatal(r)
	}
}

// The two processes share a filesystem. Keep the clone's Git directory
// outside its worktree and let only the destination's Git find it.
func (p *deliveryProject) destinationCheckout(t *testing.T) (string, string) {
	t.Helper()
	dir := filepath.Join(filepath.Dir(p.repo), "remote")
	p.git(t, "clone", "-q", "--no-local", p.repo, dir)
	writeFile(t, filepath.Join(dir, "origin"), "destination\n", 0o600)
	p.git(t, "-C", dir, "add", "origin")
	p.git(t, "-C", dir, "commit", "-qm", "Only on the destination")
	head := p.git(t, "-C", dir, "rev-parse", "HEAD")
	admin := filepath.Join(p.root, "remote.git")
	if err := os.Rename(filepath.Join(dir, ".git"), admin); err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	// portableNode puts this directory first on the node's PATH. Supply
	// discovery defaults without repairing a conflicting checkout binding.
	bin := filepath.Join(p.root, "destination", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(bin, "git"), fmt.Sprintf(`#!%s
dir=$PWD
prev=
for arg do
    [ "$arg" = -- ] && break
    [ "$prev" = -C ] && dir=$arg
    prev=$arg
done
if [ "$dir" = %s ]; then
    admin=%s
    : "${GIT_DIR=$admin}" "${GIT_WORK_TREE=$dir}"
    if [ "$GIT_DIR" != "$admin" ] || [ "$GIT_WORK_TREE" != "$dir" ]; then
        echo "unexpected destination checkout: GIT_DIR=$GIT_DIR GIT_WORK_TREE=$GIT_WORK_TREE" >&2
        exit 1
    fi
    export GIT_DIR GIT_WORK_TREE
fi
exec %s "$@"
`, p.shell, shellQuote(dir), shellQuote(admin), shellQuote(git)), 0o700)
	return dir, head
}

// A conversation on either node can schedule its first command without
// registering the project, creating a Design or mapping a controller path.
func TestSchedulingOrdinaryCheckouts(t *testing.T) {
	p := newDeliveryProject(t)
	p.git(t, "config", "--local", "--unset", "orrery.environment")
	remote, head := p.destinationCheckout(t)
	p.capacity(t, 0)
	secret := p.destination(t)
	start, addr := portableController(t, p, secret)
	daemon := start()
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	node := portableNode(t, p, addr, secret)
	defer func() { wantExit(t, node.stop(t), 0) }()
	waittest.Until(t, node.done, "destination heartbeat", func() bool {
		for _, r := range p.hostReports(t) {
			if r.Host == "destination" {
				return true
			}
		}
		return false
	})
	p.fleet(t, fields{"operationId": "enroll", "enroll": fields{"name": testHost, "cpus": 4, "memoryMib": 8192}})
	for _, source := range []struct{ host, dir, head string }{
		{testHost, p.repo, p.base},
		{"destination", remote, head},
	} {
		out := p.orrery(t, "session", "start", "--host", source.host, source.dir, "Check the workspace")
		wantExit(t, out, 0)
		peer := p.startedConversation(t, strings.TrimSpace(out.stdout))
		got := peer.runMCPCommand(
			t,
			fields{
				"operationId": "first",
				"argv":        []string{"git", "rev-parse", "HEAD"},
				"schedule":    fields{"cpus": 1, "memoryMib": 512},
				"await":       true,
			},
		)
		if got.ExitCode == nil || got.GetExitCode() != 0 || got.Output != source.head+"\n" || got.Host != testHost ||
			got.Placement.GetLaunches() != 1 {
			t.Fatalf("source %s, want HEAD %s: %v", source.host, source.head, got)
		}
		peer.send(t, fields{"prose": "Checked"})
	}
}
