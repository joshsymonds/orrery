package integration_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/vada/internal/inotify"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/waittest"
)

func TestDeliveryMissingEnvironment(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	env := p.inspect(t, 0).Design.Environment
	if env.GetRecipe().GetActivate() != "host" || env.GetStatus().GetPhase() != "ready" {
		t.Fatalf("expected reduced host tools without owner intervention: %v", env)
	}
	d := p.next(t, "Director", "agreement")
	if !strings.Contains(d.Prompt, "test setup") || !strings.Contains(d.Prompt, "Engineer starts") {
		t.Fatalf("Director missed setup and launch responsibility: %s", d.Prompt)
	}
	d.act(t, "commission", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Commissioned"})
	p.next(t, "Engineer", "commission")
	if got := p.inspect(t, 0).Design; len(got.Attempts) != 0 || len(got.Observations) != 0 {
		t.Fatal("a plain host launch ran preparation and recorded unrelated evidence")
	}
}

func TestDeliveryPrivateProfile(t *testing.T) {
	p := newDeliveryProject(t)
	p.capacity(t, 0)
	const (
		named     = "fixture-value"
		selected  = "example-secret-value"
		localFile = "KEY=example-private-file\n"
	)
	stepReadoptWrite(t, filepath.Join(p.repo, ".gitignore"), ".env.local\n.env.data\ndeps/\n")
	stepReadoptWrite(t, filepath.Join(p.repo, ".env.data"), "NAMED="+named+"\nUNUSED=other\n")
	p.git(t, "add", ".gitignore")
	p.git(t, "commit", "-qm", "Ignore private inputs")
	p.base = p.git(t, "rev-parse", "HEAD")
	secret := p.destination(t)
	start, addr := portableController(t, p, secret)
	daemon := start()
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	node := portableNode(t, p, addr, secret)
	defer func() { wantExit(t, node.stop(t), 0) }()
	p.agree(t)
	approve := func(id, host string, project, grant bool) {
		t.Helper()
		recipe := fields{
			"activate":   "host",
			"scheduling": fields{"hosts": []fields{{"host": host, "bindings": grant}}},
			"export":     []string{"SELECTED"},
			"files":      []fields{{"source": ".env.local"}, {"source": ".env.data", "names": []string{"NAMED"}}},
			"dependencies": []fields{
				{
					"prepare": []string{"sh", "-ec", "mkdir deps && git rev-parse HEAD > deps/head"},
					"outputs": []string{"deps/head"},
				},
			},
		}
		if project {
			recipe["bindingHosts"] = []string{"destination"}
		}
		raw, err := json.Marshal(fields{"designId": "list", "operationId": id, "generation": 1, "environment": recipe})
		if err != nil {
			t.Fatal(err)
		}
		stepReadoptWrite(t, filepath.Join(p.repo, ".env.local"), localFile)
		got := runCommand(
			t,
			vadaExe,
			string(raw),
			append(p.env, "SELECTED="+selected, "EXTRA=unrelated"),
			"delivery",
			"control",
		)
		wantExit(t, got, 0)
		if err := os.Remove(filepath.Join(p.repo, ".env.local")); err != nil {
			t.Fatal(err)
		}
	}
	approve("profile", testHost, false, true)
	d := p.next(t, "Director", "agreement")
	change := orderedChange("render", "list")
	change["owned"] = []string{"list", "example"}
	d.act(t, "commission", "commission", change)
	d.send(t, fields{"prose": "Commissioned"})
	p.returned(t, d.Session)
	// Only digests belong in recorded argv. Still exercise output redaction after checking the bindings.
	cmd := fmt.Sprintf(`
test -z "$EXTRA$UNUSED"
test "$(printf '%%s' "$NAMED" | sha256sum)" = "%x  -"
test "$(printf '%%s' "$SELECTED" | sha256sum)" = "%x  -"
test "$(stat -c %%a .env.local)" = 600
test "$(sha256sum < .env.local)" = "%x  -"
test "$(cat deps/head)" = "$(git rev-parse HEAD)"
cat .env.local
echo "$SELECTED $NAMED"`,
		sha256.Sum256([]byte(named)),
		sha256.Sum256([]byte(selected)),
		sha256.Sum256([]byte(localFile)),
	)
	check := func(peer *deliveryPeer, id, rev string) {
		t.Helper()
		if x := peer.run(t, fields{"argv": []string{"sh", "-c", "echo ${SELECTED-unset}"}}, true); x != "unset" {
			t.Fatal("provider inherited export")
		}
		o := peer.act(t, id, "capture", fields{"argv": []string{"sh", "-ec", cmd}, "revision": rev}).Observation
		if o == nil || o.GetExitCode() != 0 || !o.Redacted {
			t.Fatal(o)
		}
	}
	e := p.next(t, "Engineer", "commission")
	check(e, "workspace", "")
	check(e, "comparison", p.base)
	p.fleet(
		t,
		fields{"operationId": "private-worker", "enroll": fields{"name": testHost, "cpus": 4, "memoryMib": 8192}},
	)
	need := fields{"cpus": 1, "memoryMib": 1024}
	verify := func(id, host, script string) {
		t.Helper()
		e.schedule(t, id, p.launching(id, script), need)
		read := e.scheduledRead(t, id, true, true)
		a := read.Attempt
		if a.Schedule == nil || a.Placement.GetHost() != host || a.Placement.Launches != 1 ||
			a.Placement.Outcome != "ran" ||
			read.Observation == nil ||
			!read.Observation.Redacted ||
			read.Observation.GetExitCode() != 0 ||
			p.launchesOf(t, id) != 1 {
			t.Fatal(read)
		}
	}
	verify("private", testHost, cmd)
	p.fleet(
		t,
		fields{"operationId": "remote-worker", "enroll": fields{"name": "destination", "cpus": 4, "memoryMib": 8192}},
	)
	// Reuse the Engineer's open MCP connection for both denials.
	// The destination creates its command spool before any binding transfer.
	spool := filepath.Join(p.root, "destination", "vada", "delivery", "commands")
	for _, id := range []string{"without-project", "without-grant"} {
		approve("profile-"+id, "destination", id != "without-project", id != "without-grant")
		e.runMCPCommand(t, fields{"operationId": id, "argv": p.launching(id, cmd), "schedule": need})
		p.placementReason(t, id, "not trusted")
		e.runMCPCommand(t, fields{"operationId": id, "cancel": true})
		a := e.runMCPCommand(t, fields{"operationId": id, "await": true}).Attempt
		if a == nil || a.Status.Phase != "stopped" || a.Placement.Launches != 0 ||
			p.launchesOf(t, id) != 0 {
			t.Fatal(a)
		}
		if entries, err := os.ReadDir(spool); (err != nil && !os.IsNotExist(err)) || len(entries) != 0 {
			t.Fatalf("%s: unexpected remote staging %v (%v)", id, entries, err)
		}
	}
	approve("both", "destination", true, true)
	verify(
		"remote-private",
		"destination",
		fmt.Sprintf(`case "$PWD" in %q/*) ;; *) exit 77;; esac; `, spool)+cmd,
	)
	e.act(
		t,
		"task",
		"delegate",
		fields{"id": "patch", "title": "Example", "brief": "Try", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	check(i, "example", "")
	i.finish(t, "done", "Checked")
	e.notice(t, "patch")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Fixed")
	r := p.next(t, "Reviewer", "candidate")
	r.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"generation":  1,
				"operationId": "challenge",
				"capture":     fields{"argv": []string{"./list"}},
			},
		},
		false,
	)
	r.finish(t, "accepted", "Verified")
	s := p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	for _, val := range []string{selected, "example-private-file", named} {
		if strings.Contains(s.String(), val) {
			t.Fatal("binding in durable history")
		}
	}
}

func TestDeliveryUnsafeInput(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	if err := os.Symlink("list", filepath.Join(p.repo, "link")); err != nil {
		t.Fatal(err)
	}
	for n, path := range []string{"link", "../outside", "list"} {
		code, body := p.request(
			t,
			"Control",
			fields{
				"designId":    "list",
				"generation":  1,
				"operationId": fmt.Sprintf("unsafe%d", n),
				"environment": fields{"activate": "host", "files": []fields{{"source": path}}},
			},
		)
		if code == 200 || !strings.Contains(body, "private file") {
			t.Errorf("unsafe path %s: %s", path, body)
		}
	}
}

func TestDeliveryCaptureReceipt(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	a := fields{"argv": []string{"sh", "-c", "echo once >>" + p.root + "/effects; echo failure; exit 1"}, "async": true}
	e.act(t, "probe", "capture", a)
	e.act(t, "probe", "capture", a)
	p.until(t, func(s *v1.Design) bool { return len(s.Observations) > 0 })
	raw := e.run(
		t,
		fields{
			"tool":  "delivery_inspect",
			"input": fields{"part": "attempt", "designId": "list", "id": "probe", "await": true},
		},
		true,
	)
	if !strings.Contains(raw, "failure") || !strings.Contains(raw, "observedGeneration") {
		t.Fatal(raw)
	}
	if data, err := os.ReadFile(filepath.Join(p.root, "effects")); err != nil || string(data) != "once\n" {
		t.Fatal(string(data), err)
	}
}

func TestDeliverySampleIdentity(t *testing.T) {
	p := newDeliveryProject(t)
	held := p.holdFirstCheck(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	p.control(t, "enable", "environment", fields{"activate": "host", "share": true})
	request := fields{"argv": []string{"./check"}, "revision": p.base, "async": true, "share": true}
	first := e.act(t, "first", "capture", request)
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case conn := <-held:
		defer conn.Close()
		second := e.act(t, "second", "capture", request)
		request["share"] = false
		third := e.act(t, "third", "capture", request)
		if first.Attempt.Id != second.Attempt.Id || first.Attempt.Id == third.Attempt.Id {
			t.Fatal(first, second, third)
		}
		killVadad(t, daemon)
		conn.Close()
		daemon = p.startVadad(t, true)
		s := p.until(t, func(s *v1.Design) bool {
			return endedCapture(s, first.Attempt.Id) != nil && endedCapture(s, third.Attempt.Id) != nil
		})
		a, b := endedCapture(s, first.Attempt.Id), endedCapture(s, third.Attempt.Id)
		if len(s.Attempts) != 2 || a.Manifest.Identity == "" ||
			a.Manifest.Identity != b.Manifest.Identity || a.Execution == b.Execution {
			t.Fatal(s.Attempts)
		}
		if data, err := os.ReadFile(filepath.Join(p.root, "checks")); err != nil || string(data) != "run\nrun\n" {
			t.Fatal(string(data), err)
		}
	case <-guard:
		t.Fatal("no first sample")
	}
}

func TestDeliveryPreparationResume(t *testing.T) {
	p := newDeliveryProject(t)
	stepReadoptWrite(t, filepath.Join(p.repo, ".gitignore"), "deps/\n")
	p.git(t, "add", ".gitignore")
	p.git(t, "commit", "-qm", "Ignore private installation")
	p.base = p.git(t, "rev-parse", "HEAD")
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	path := p.root + "/preparations"
	recipe := fields{
		"activate": "host",
		"dependencies": []fields{
			{
				"prepare": []string{
					"sh",
					"-ec",
					"echo prepare >>" + path + "; test -f " + p.root + "/fixed || echo edited >> list; mkdir deps",
				},
				"outputs": []string{"deps"},
			},
		},
	}
	p.control(t, "require", "environment", recipe)
	d := p.next(t, "Director", "agreement")
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Commissioned"})
	p.returned(t, d.Session)
	s := p.until(t, func(s *v1.Design) bool { return s.Environment.Status.Phase == "waiting" })
	if len(s.Notices) != 2 || len(p.requests) != 0 {
		t.Fatal("unnecessary work", s.Notices)
	}
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startVadad(t, true)
	stepReadoptWrite(t, p.root+"/fixed", "ready")
	p.control(t, "resume", "environment", recipe)
	recovered := p.until(t, func(s *v1.Design) bool {
		return s.Environment.Status.Phase == "waiting" || s.Invocations[0].State == "running"
	})
	if recovered.Environment.Status.Phase == "waiting" {
		t.Fatal(recovered.Environment)
	}
	e := p.next(t, "Engineer", "commission")
	e.example(t, "checkdeps", []string{"test", "-d", "deps"}, 0, "")
	if data, err := os.ReadFile(path); err != nil || string(data) != "prepare\nprepare\n" {
		t.Fatal(string(data), err)
	}
}

func TestDeliveryTrustChange(t *testing.T) {
	p := newDeliveryProject(t)
	stepReadoptWrite(t, filepath.Join(p.repo, ".envrc"), "export TEST=previous\n")
	p.git(t, "add", ".envrc")
	p.git(t, "commit", "-qm", "Approve recipe input")
	p.base = p.git(t, "rev-parse", "HEAD")
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	agreement := p.agreement()

	if code, body := p.request(t, "Agree", agreement); code != 200 {
		t.Fatal(body)
	}
	p.control(t, "profile", "environment", fields{"activate": "host", "inputs": []string{".envrc"}})
	d := p.next(t, "Director", "agreement")
	d.act(t, "work", "commission", orderedChange("render", ".envrc"))
	d.send(t, fields{"prose": "Commissioned"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	rev := e.commit(t, "echo 'export TEST=changed' > .envrc")
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Changed recipe")
	// Static Review may inspect changed activation files without executing them.
	r := p.next(t, "Reviewer", "candidate")
	r.finish(t, "inconclusive", "Inspect changed environment")
	p.returned(t, r.Session)
	s := p.until(t, func(s *v1.Design) bool { return s.Environment.Status.Phase == "waiting" })
	if !strings.Contains(s.Environment.Status.Condition.Reason, ".envrc") || len(p.requests) != 0 {
		t.Fatal(s.Environment)
	}
	p.control(
		t,
		"approve",
		"environment",
		fields{"activate": "host", "inputs": []string{".envrc"}, "approvedRevision": rev},
	)

	restored := p.until(t, func(s *v1.Design) bool {
		return s.Environment.Status.Phase == "waiting" || len(s.Invocations) > 2 && s.Invocations[2].State == "running"
	})
	if restored.Environment.Status.Phase == "waiting" {
		t.Fatal(restored.Environment)
	}
	next := p.next(t, "Engineer", "inconclusive")
	o := next.act(
		t,
		"base-check",
		"capture",
		fields{"revision": p.base, "argv": []string{"grep", "previous", ".envrc"}},
	).Observation
	if o == nil || o.GetExitCode() != 0 {
		t.Fatal(o)
	}
}

func TestDeliveryHostLoss(t *testing.T) {
	t.Parallel()
	for _, variant := range []string{"stop", "uncertain", "withdraw"} {
		t.Run(variant, func(t *testing.T) {
			p := newDeliveryProject(t)
			held := p.holdFirstCheck(t)
			daemon := p.startVadad(t, true)
			defer func() { wantExit(t, daemon.stop(t), 0) }()
			e := p.direct(t, "")
			request := fields{"async": true, "argv": []string{"sh", "-ec", "echo partial; ./check"}}
			a := e.act(t, "sample", "capture", request).Attempt
			guard, stop := waittest.Guard(t)
			defer stop()
			select {
			case conn := <-held:
				defer conn.Close()
				dir := filepath.Join(filepath.Dir(p.dbPath), "delivery", "commands", a.Execution)
				waitForSpool(t, dir, "progress")
				code, b := p.request(t, "Inspect", fields{"designId": "list", "part": "attempt", "id": "sample"})
				if code != 200 || !strings.Contains(b, "In progress") || !strings.Contains(b, "cursor") {
					t.Error(b)
				}
				want := "stopped"
				switch variant {
				case "uncertain":
					killVadad(t, daemon)
					dir := filepath.Join(filepath.Dir(p.dbPath), "delivery", "commands", a.Execution)
					if err := os.Rename(dir, dir+"-unavailable"); err != nil {
						t.Fatal(err)
					}
					conn.Close()
					daemon = p.startVadad(t, true)
					want = "uncertain"
				case "withdraw":
					p.control(t, "revoke", "execution", "EXECUTION_INTENT_WITHDRAWN")
					want = "superseded"
				default:
					p.control(t, "stop", "stop", "sample")
				}
				s := p.until(t, func(s *v1.Design) bool { return s.Attempts[0].Ended != 0 })
				o := observed(t, s, "sample")
				if s.Attempts[0].Status.Phase != want || o.GetExitCode() == 0 ||
					variant == "stop" && !strings.Contains(o.Evidence.Text, "partial") {
					t.Fatal(s.Attempts, o)
				}
				if data, err := os.ReadFile(p.root + "/checks"); err != nil || string(data) != "run\n" {
					t.Fatal(string(data), err)
				}
			case <-guard:
				t.Fatal("capture missing")
			}
		})
	}
}

func TestDeliveryActivation(t *testing.T) {
	t.Parallel()
	for _, runtime := range []string{"flake", "devenv", "direnv", "denied"} {
		t.Run(runtime, func(t *testing.T) {
			p := newDeliveryProject(t)
			for _, name := range []string{".envrc", "flake.nix", "flake.lock", "devenv.nix", "devenv.yaml", "devenv.lock"} {
				stepReadoptWrite(t, filepath.Join(p.repo, name), "fixture")
			}
			p.git(t, "add", ".")
			p.git(t, "commit", "-qm", "Activation inputs")
			p.base = p.git(t, "rev-parse", "HEAD")
			for tool, script := range map[string]string{
				"nix":       `test "$*" != "" && test "$1 $2 $3 $4" = "develop --no-update-lock-file .#tests --command"; shift 4; export WORKSPACE="$PWD"; exec "$@"`,
				"devenv":    `test "$1 $2" = "shell --"; shift 2; export WORKSPACE="$PWD"; exec "$@"`,
				"direnv":    `test "$*" = "export json"; echo "$*" >> "` + p.root + `/activation"; test -f "` + p.root + `/allowed"; printf '{"WORKSPACE":"%s"}' "$PWD"`,
				"nix-store": `test "$1" = "-r"; test "$3" = "--add-root"; ln -s "$2" "$4"`,
			} {
				if err := os.WriteFile(
					filepath.Join(p.root, tool),
					[]byte("#!"+p.shell+"\nset -e\n"+script+"\n"),
					0o700,
				); err != nil {
					t.Fatal(err)
				}
			}
			p.env = append(p.env, "PATH="+p.root+":"+os.Getenv("PATH"))
			mode := runtime
			if mode == "denied" {
				mode = "direnv"
			} else {
				stepReadoptWrite(t, p.root+"/allowed", "yes")
			}
			daemon := p.startVadad(t, true)
			defer func() { wantExit(t, daemon.stop(t), 0) }()
			p.agree(t)
			p.control(t, "activate", "environment", fields{"activate": mode, "shell": "tests"})
			d := p.next(t, "Director", "agreement")
			d.act(t, "work", "commission", orderedChange("render", "list"))
			d.send(t, fields{"prose": "Commissioned"})
			p.returned(t, d.Session)
			if runtime == "denied" {
				s := p.until(t, func(s *v1.Design) bool { return s.Environment.Status.Phase == "waiting" })
				if !strings.Contains(s.Environment.Status.Condition.Reason, "direnv") || len(p.requests) != 0 {
					t.Fatal(s.Environment)
				}
				if data, err := os.ReadFile(p.root + "/activation"); err != nil || string(data) != "export json\n" {
					t.Fatal(string(data), err)
				}
				return
			}
			s := p.until(t, func(s *v1.Design) bool {
				return s.Environment.Status.Phase == "waiting" ||
					len(s.Invocations) > 0 && s.Invocations[0].State != "queued"
			})
			if s.Environment.Status.Phase == "waiting" {
				t.Fatal(s.Environment)
			}
			e := p.next(t, "Engineer", "commission")
			e.example(t, "environment", []string{"sh", "-c", `test "$PWD" = "$WORKSPACE"`}, 0, "")
		})
	}
}

func TestDeliveryInputCollision(t *testing.T) {
	p := newDeliveryProject(t)
	stepReadoptWrite(t, filepath.Join(p.repo, ".gitignore"), ".env\n")
	p.git(t, "add", ".gitignore")
	p.git(t, "commit", "-qm", "Ignore private input")
	p.base = p.git(t, "rev-parse", "HEAD")
	stepReadoptWrite(t, filepath.Join(p.repo, ".env"), "example-private")
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	p.control(t, "activate", "environment", fields{"activate": "host", "files": []fields{{"source": ".env"}}})
	d := p.next(t, "Director", "agreement")
	d.act(t, "work", "commission", orderedChange("render", "."))
	d.send(t, fields{"prose": "Commissioned"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "echo public > .env; git add -f .env")
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Public sample")
	r := p.next(t, "Reviewer", "candidate")
	r.finish(t, "inconclusive", "Public file conflicts with private binding")
	p.returned(t, r.Session)
	s := p.until(t, func(s *v1.Design) bool { return s.Environment.Status.Phase == "waiting" })
	if !strings.Contains(s.Environment.Status.Condition.Reason, "collision") || len(p.requests) != 0 ||
		checkStarts(s) != 0 ||
		strings.Contains(s.String(), "example-private") {
		t.Fatal("unsafe checkout")
	}
}

// The rename is the fault boundary. Assert content independently through Inspect.
func waitForSpool(t *testing.T, dir, name string) {
	t.Helper()
	watch, err := inotify.New()
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	if _, err = watch.Add(dir, unix.IN_MOVED_TO); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dir, name)); err == nil {
		return
	}
	events := make(chan error, 1)
	go func() {
		for {
			changes, e := watch.Read()
			if e != nil {
				events <- e
				return
			}
			for _, change := range changes {
				if change.Name == name {
					events <- nil
					return
				}
			}
		}
	}()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case err = <-events:
		if err != nil {
			t.Fatal(err)
		}
	case <-guard:
		t.Fatal("missing spool", name)
	}
}

func TestDeliveryAsyncExit(t *testing.T) {
	p := newDeliveryProject(t)
	held := p.holdFirstCheck(t)
	stepReadoptWrite(t, filepath.Join(p.repo, ".gitignore"), ".env\n")
	p.git(t, "add", ".gitignore")
	p.git(t, "commit", "-qm", "Ignore fixture input")
	p.base = p.git(t, "rev-parse", "HEAD")
	stepReadoptWrite(t, filepath.Join(p.repo, ".env"), "private-example")
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	p.control(t, "approve", "environment", fields{"activate": "host", "files": []fields{{"source": ".env"}}})
	d := p.next(t, "Director", "agreement")
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Commissioned"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(
		t,
		"proof",
		"capture",
		fields{"async": true, "argv": []string{"sh", "-ec", "./check; test -s .env; cat .env"}},
	)
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case conn := <-held:
		defer conn.Close()
		e.finish(t, "ready", "Independent evidence pending")
		p.returned(t, e.Session)
		wantExit(t, daemon.stop(t), 0)
		conn.Close()
		daemon = p.startVadad(t, true)
		code, b := p.request(t, "Inspect", fields{"designId": "list", "part": "attempt", "id": "proof", "await": true})
		if code != 200 || !strings.Contains(b, "passed") || !strings.Contains(b, "redacted") ||
			strings.Contains(b, "private-example") {
			t.Fatal(b)
		}
	case <-guard:
		t.Fatal("capture not started")
	}
}

func TestDeliveryRecipe(t *testing.T) {
	p := newDeliveryProject(t)
	file := filepath.Join(p.repo, ".vada.json")
	recipe := `{"activate":"host","export":["PROJECT_REGION"],"files":[{"source":".env.test","optional":true}]}`
	stepReadoptWrite(t, file, recipe)
	p.git(t, "add", ".")
	p.git(t, "commit", "-qm", "Declare a recipe")
	p.base = p.git(t, "rev-parse", "HEAD")
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	_, body := p.request(t, "Inspect", fields{"designId": "list", "part": "environment"})
	if !strings.Contains(body, "PROJECT_REGION") || !strings.Contains(body, ".env.test") {
		t.Error(body)
	}
	r := p.inspect(t, 0).Design.Environment.GetRecipe()
	if r.GetActivate() != "host" || len(r.Export)+len(r.Files) != 0 {
		t.Fatalf("unapproved proposal became active or blocked launch: %v", r)
	}
	p.next(t, "Director", "agreement")
	raw := `{"designId":"list","generation":1,"operationId":"approve","environment":{"recipe":".vada.json","export":["PROJECT_REGION"]}}`
	got := runCommand(t, vadaExe, raw, append(p.env, "PROJECT_REGION=example-binding"), "delivery", "control")
	wantExit(t, got, 0)
	stepReadoptWrite(t, file, `{"activate":"host","share":true}`)
	code, b := p.request(
		t,
		"Control",
		fields{
			"designId":    "list",
			"generation":  1,
			"operationId": "dirty",
			"environment": fields{"recipe": ".vada.json"},
		},
	)
	if code == 200 || !strings.Contains(b, "recipe") {
		t.Fatal("uncommitted recipe", b)
	}
	stepReadoptWrite(t, file, recipe)
	a := p.agreement()
	a["designId"] = "other"
	if code, b = p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	_, other := p.request(t, "Inspect", fields{"designId": "other", "part": "environment"})
	s := p.inspect(t, 0).Design
	if !strings.Contains(other, s.Environment.Version) || !strings.Contains(other, "absent") ||
		strings.Contains(other, "example-binding") {
		t.Fatal(other)
	}
}

func TestDeliveryLostBinding(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	raw := `{"designId":"list","generation":1,"operationId":"profile","environment":{"activate":"host","export":["SELECTED"]}}`
	got := runCommand(t, vadaExe, raw, append(p.env, "SELECTED=example"), "delivery", "control")
	wantExit(t, got, 0)
	d := p.next(t, "Director", "agreement")
	version := p.inspect(t, 0).Design.Environment.Version
	path := filepath.Join(filepath.Dir(p.dbPath), "delivery", "profiles", version)
	if err := os.Rename(path, path+".away"); err != nil {
		t.Fatal(err)
	}
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Commissioned"})
	p.returned(t, d.Session)
	s := p.until(t, func(s *v1.Design) bool {
		return s.Environment.Status.Phase == "waiting" || s.Invocations[0].State == "running"
	})
	if s.Environment.Status.Phase != "waiting" || !strings.Contains(s.Environment.Status.Condition.Reason, version) ||
		len(p.requests) > 0 {
		t.Fatal("launched without binding", s.Environment)
	}
	wantExit(t, daemon.stop(t), 0)
	if err := os.Rename(path+".away", path); err != nil {
		t.Fatal(err)
	}
	daemon = p.startVadad(t, true)
	e := p.next(t, "Engineer", "commission")
	e.example(t, "restore", []string{"sh", "-c", `test -n "$SELECTED"`}, 0, "")
	if p.inspect(t, 0).Design.Environment.Version != version {
		t.Fatal("silently rebound")
	}
}

func TestDeliveryReleaseInputs(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	p.control(t, "profile", "environment", fields{"activate": "host", "inputs": []string{"list"}})
	e := p.direct(t, "")
	revision := e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Repaired empty list")
	p.accept(t)
	p.fulfill(t, p.ship(t))

	trust := fields{"activate": "reuse-release", "approvedRevision": revision}
	p.control(t, "trust-release", "environment", trust)
	before := p.inspect(t, 0)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startVadad(t, true)
	p.control(t, "trust-release", "environment", trust)
	if after := p.inspect(t, 0); after.Version != before.Version || after.Design.Delivered == nil {
		t.Fatal("grant replay changed the closed Design")
	}

	p.git(t, "checkout", "--detach", revision)
	stepReadoptWrite(t, filepath.Join(p.repo, "README"), "Updated usage")
	p.git(t, "add", "README")
	p.git(t, "commit", "-qm", "Documentation only")
	a := p.agreement()
	a["designId"], a["operationId"], a["base"] = "second", "agree-second", p.git(t, "rev-parse", "HEAD")
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "agreement")
	d.design = "second"
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.finish(t, "done", "Commissioned")
	next := p.next(t, "Engineer", "commission")
	next.design = "second"
	next.example(t, "check", []string{"./list"}, 0, "[]")
}

func TestDeliveryReviewDuringVerification(t *testing.T) {
	p := boundedProject(t)
	p.capacity(t, 0)
	held := p.holdFirstCheck(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	revision := e.commit(t, "sed -i 's/:-null/-/' list")
	e.example(t, "empty", []string{"./list"}, 0, "[]")
	const uncertainty = "Cannot finish the load check here. Cause unknown. Need a quiet host."
	e.finish(t, "blocked", uncertainty)
	d := p.next(t, "Director", "Engineer blocked")
	if strings.Count(d.Prompt, uncertainty) != 1 || !strings.Contains(d.Prompt, revision) {
		t.Fatal("lost the handoff", d.Prompt)
	}
	d.finish(t, "done", "Wait for the owner to restore capacity")
	p.returned(t, d.Session)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startVadad(t, true)
	afterRestart := p.inspect(t, 0).Design
	if len(afterRestart.Invocations) != 1 || !directorNotified(afterRestart) ||
		observed(t, afterRestart, "empty").Revision != revision ||
		afterRestart.Changes[0].Revision != revision ||
		len(afterRestart.Reviews) != 0 {
		t.Fatal("lost progress, retried or certified blocked work")
	}
	p.control(t, "capacity-restored", "retry", e.Session)
	e = p.next(t, "Engineer", "retry")
	if got := e.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true); got != revision {
		t.Fatalf("retry on %q, want %q", got, revision)
	}
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.act(t, "timeout", "capture", fields{"revision": "fixed", "argv": []string{"sh", "-c", "exit 124"}})
	p.fleet(t, fields{"operationId": "local", "enroll": fields{"name": testHost, "cpus": 4, "memoryMib": 8192}})
	p.grantHosts(t, testHost)
	need := fields{"cpus": 1, "memoryMib": 512, "reuse": true}
	check := fields{"revision": "fixed", "argv": []string{"./list"}, "schedule": need}
	e.run(t, e.action("cached", "capture", check), false)
	delete(need, "reuse")
	e.act(t, "frozen", "capture", check)
	if got := e.scheduledRead(
		t,
		"frozen",
		true,
		true,
	); got.Attempt.Manifest.Revision != revision || got.Attempt.Placement.GetLaunches() != 1 || got.Observation == nil ||
		got.Observation.GetExitCode() != 0 || strings.TrimSpace(got.Observation.GetEvidence().GetText()) != "[]" {
		t.Fatal(got)
	}
	e.act(t, "slow", "capture", fields{"revision": "fixed", "async": true, "argv": []string{"./check"}})
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case conn := <-held:
		defer conn.Close()
		e.finish(t, "ready", "Empty output passed. Full check still running.")
		for _, peer := range wave(t, p, revision) {
			peer.finish(t, "done", "Examples hold")
		}
		judge := p.next(t, "Reviewer", "materiality")
		judge.finish(t, "done", "Covered")
		state := p.until(t, func(s *v1.Design) bool {
			r := s.Reviews[0]
			return r.Stage == "awaiting_verification" || r.Sealed != 0
		})
		if r := state.Reviews[0]; r.Conclusion != v1.Conclusion_CONCLUSION_ACCEPTED || r.Gap != "" {
			t.Fatal("captures overruled independent Review", r)
		}
		shipper := p.next(t, "Shipper", "accepted")
		for _, evidence := range []string{"timeout; ", "slow; "} {
			if !strings.Contains(shipper.Prompt, evidence) {
				t.Fatalf("missing Candidate evidence %q in Shipper brief", evidence)
			}
		}
		read := func(part, id string, await bool) string {
			return shipper.run(t, fields{
				"tool":  "delivery_inspect",
				"input": fields{"designId": "list", "part": part, "id": id, "await": await},
			}, true)
		}
		shipper.run(t, fields{"tool": "delivery_inspect", "input": fields{
			"designId": "list", "part": "verification", "id": "another-candidate",
		}}, false)
		report := read("verification", "fixed", false)
		for _, fact := range []string{"exit=124", "slow", "no receipt", revision} {
			if !strings.Contains(report, fact) {
				t.Fatalf("Shipper lost %q in %s", fact, report)
			}
		}
		conn.Close()
		read("attempt", "slow", true)
		after := p.fulfill(t, p.publishAccepted(t, shipper))
		if len(after.Reviews) != 1 || after.Reviews[0].Execution != judge.Session ||
			observed(t, after, "slow").Revision != revision || observed(t, after, "timeout").GetExitCode() != 124 {
			t.Fatal("verification lost the independent Review or revision")
		}
	case <-guard:
		t.Fatal("verification did not start")
	}
}
