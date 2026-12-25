package integration_test

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/inotify"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

func TestDeliveryDurableRetry(t *testing.T) {
	t.Parallel()
	for _, variant := range []string{"restart", "running", "passed", "failure", "singles", "offline"} {
		t.Run(variant, func(t *testing.T) {
			p := newDeliveryProject(t)
			held := p.holdFirstCheck(t)
			daemon := p.startOrreryd(t, true)
			defer func() { wantExit(t, daemon.stop(t), 0) }()
			ready := filepath.Join(p.root, "installed-deps")
			cmd := fmt.Sprintf("test -f %q && ./check", ready)
			second := cmd
			if variant == "failure" {
				second += " && exit 1"
			}
			a := p.agreement()
			a["checks"] = []string{cmd, second, cmd}
			if code, b := p.request(t, "Agree", a); code != 200 {
				t.Fatal(b)
			}
			d := p.next(t, "Director", "agreement")
			d.act(t, "commission", "commission", orderedChange("render", "list"))
			d.send(t, fields{"prose": "Commissioned"})
			p.returned(t, d.Session)
			e := p.next(t, "Engineer", "commission")
			e.commit(t, "sed -i 's/:-null/-/' list")
			e.act(t, "submit", "submit", fields{"id": "fixed"})
			e.finish(t, "ready", "Fixed")
			p.accept(t)
			f := p.next(t, "Engineer", "mandatory check failed")
			s := p.until(
				t,
				func(s *v1.Design) bool { return len(s.Candidates[0].Checks) == 3 && s.Reviews[0].Conclusion != 0 },
			)
			ids := s.Candidates[0].Checks
			for _, id := range ids {
				if observed(t, s, id).GetExitCode() != 1 {
					t.Fatal(id)
				}
			}
			stepReadoptWrite(t, ready, "ready")
			var conn net.Conn
			take := func() {
				t.Helper()
				guard, stop := waittest.Guard(t)
				defer stop()
				select {
				case conn = <-held:
					t.Cleanup(func() { conn.Close() })
				case <-guard:
					t.Fatal("missing first retry")
				}
			}
			if variant == "running" || variant == "passed" || variant == "singles" {
				f.act(t, "first", "retryCheck", ids[0])
				take()
				if variant == "passed" {
					conn.Close()
					first := p.until(t, func(s *v1.Design) bool { return s.Candidates[0].Checks[0] != ids[0] })
					p.preservePass(t, first.Environment.Version)
				}
			}
			if variant == "singles" {
				f.act(t, "second", "retryCheck", ids[1])
				f.act(t, "third", "retryCheck", ids[2])
			} else {
				batch := fields{"candidates": []string{"fixed"}}
				original := f.act(t, "restore", "retryChecks", batch).Batch
				replay := f.act(t, "restore", "retryChecks", batch).Batch
				if original == nil || original.String() != replay.String() ||
					len(original.Attempts)+len(original.Preserved) != 3 ||
					(len(original.Joined) == 1) != (variant == "running") {
					t.Fatal(original, replay)
				}
				if variant == "running" {
					p.control(t, "other", "retryChecks", batch)
					p.control(t, "leave", "stopBatch", "other")
				}
				if conn == nil {
					take()
				}
			}
			f.finish(t, "ready", "Dependencies restored")
			p.returned(t, f.Session)
			if variant != "passed" {
				if got := checkStarts(p.inspect(t, 0).Design); got != 4 {
					t.Fatal("concurrent retries", got)
				}
				wantExit(t, daemon.stop(t), 0)
				if variant == "offline" {
					if err := os.Rename(p.repo, p.repo+".away"); err != nil {
						t.Fatal(err)
					}
				}
				conn.Close()
				daemon = p.startOrreryd(t, true)
			}
			if variant == "offline" {
				blocked := p.until(t, func(s *v1.Design) bool {
					return s.Batches[0].Status.Phase == "waiting" || s.Batches[0].Status.Phase == "finished"
				})
				b := blocked.Batches[0]
				if b.Counts["passed"] != 1 || len(b.Outstanding) != 2 ||
					!strings.Contains(b.Status.Condition.Reason, blocked.Environment.Version) ||
					len(blocked.Invocations) != 4 {
					t.Fatal(b, blocked.Invocations)
				}
				if err := os.Rename(p.repo+".away", p.repo); err != nil {
					t.Fatal(err)
				}
				p.control(t, "source-restored", "environment", fields{"activate": "host"})
			}
			s = p.until(t, func(s *v1.Design) bool {
				for j, id := range s.Candidates[0].Checks {
					if ids[j] == id {
						return false
					}
				}
				return true
			})
			for j, id := range s.Candidates[0].Checks {
				var want int32
				if variant == "failure" && j == 1 {
					want = 1
				}
				if o := observed(t, s, id); o.ExitCode == nil || *o.ExitCode != want {
					t.Fatal(o)
				}
			}
			if variant != "singles" {
				code, b := p.request(
					t,
					"Inspect",
					fields{"designId": "list", "part": "batch", "id": "restore", "await": true},
				)
				if code != 200 || !strings.Contains(b, "finished") || !strings.Contains(b, "observedGeneration") {
					t.Fatal(b)
				}
			}
			starts := 6
			if variant == "offline" {
				starts++
			}
			if len(s.Reviews) != 1 || len(s.Invocations) != 5 || checkStarts(s) != starts ||
				(s.Changes[0].Phase == "accepted") != (variant != "failure") {
				t.Fatal(s.Changes, s.Invocations, checkStarts(s))
			}
			if data, err := os.ReadFile(
				filepath.Join(p.root, "checks"),
			); err != nil ||
				len(strings.Fields(string(data))) != 3 {
				t.Fatal("retry effects", string(data), err)
			}
		})
	}
}

func TestDeliveryMissingEnvironment(t *testing.T) {
	p := newDeliveryProject(t)
	p.git(t, "config", "--local", "--unset", "orrery.environment")
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	_, body := p.request(t, "Inspect", fields{"designId": "list"})
	if !strings.Contains(body, "configure environment") || len(p.requests) != 0 {
		t.Fatalf("expected durable prerequisite before launch: %.480s", body)
	}
	p.control(t, "configure", "environment", fields{"activate": "host"})
	p.next(t, "Director", "agreement")
}

func TestDeliveryPrivateProfile(t *testing.T) {
	p := newDeliveryProject(t)
	stepReadoptWrite(t, filepath.Join(p.repo, ".gitignore"), ".env.local\n.env.data\ndeps/\n")
	stepReadoptWrite(t, filepath.Join(p.repo, ".env.local"), "KEY=example-private-file\n")
	stepReadoptWrite(t, filepath.Join(p.repo, ".env.data"), "NAMED=fixture-value\nUNUSED=other\n")
	p.git(t, "add", ".gitignore")
	p.git(t, "commit", "-qm", "Ignore private inputs")
	p.base = p.git(t, "rev-parse", "HEAD")
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	raw := `{"designId":"list","operationId":"profile","generation":1,"environment":{"activate":"host","export":["SELECTED"],"files":[{"source":".env.local"},{"source":".env.data","names":["NAMED"]}],"dependencies":[{"prepare":["sh","-ec","mkdir deps && git rev-parse HEAD > deps/head"],"outputs":["deps/head"]}]}}`
	got := runCommand(
		t,
		"orrery",
		raw,
		append(p.env, "SELECTED=example-secret-value", "EXTRA=unrelated"),
		"delivery",
		"control",
	)
	wantExit(t, got, 0)
	if err := os.Remove(filepath.Join(p.repo, ".env.local")); err != nil {
		t.Fatal(err)
	}
	d := p.next(t, "Director", "agreement")
	change := orderedChange("render", "list")
	change["owned"] = []string{"list", "example"}
	d.act(t, "commission", "commission", change)
	d.send(t, fields{"prose": "Commissioned"})
	p.returned(t, d.Session)
	check := func(peer *deliveryPeer, id, rev string) {
		t.Helper()
		if x := peer.run(t, fields{"argv": []string{"sh", "-c", "echo ${SELECTED-unset}"}}, true); x != "unset" {
			t.Fatal("provider inherited export")
		}
		cmd := `test -z "$EXTRA$UNUSED"; test -n "$NAMED"; test -n "$SELECTED"; test "$(stat -c %a .env.local)" = 600; test "$(cat deps/head)" = "$(git rev-parse HEAD)"; cat .env.local; echo "$SELECTED $NAMED"`
		o := peer.act(t, id, "capture", fields{"argv": []string{"sh", "-ec", cmd}, "revision": rev}).Observation
		if o == nil || o.GetExitCode() != 0 || !o.Redacted {
			t.Fatal(o)
		}
	}
	e := p.next(t, "Engineer", "commission")
	check(e, "workspace", "")
	check(e, "comparison", p.base)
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
	check(r, "challenge", "")
	r.finish(t, "accepted", "Verified")
	s := p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	for _, val := range []string{"example-secret-value", "example-private-file", "fixture-value"} {
		if strings.Contains(s.String(), val) {
			t.Fatal("binding in durable history")
		}
	}
}

func TestDeliveryUnsafeInput(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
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
	daemon := p.startOrreryd(t, true)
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
	daemon := p.startOrreryd(t, true)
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
		killOrreryd(t, daemon)
		conn.Close()
		daemon = p.startOrreryd(t, true)
		s := p.until(t, func(s *v1.Design) bool { return len(s.Observations) >= 2 })
		if len(s.Attempts) != 2 || s.Attempts[0].Manifest.Identity == "" ||
			s.Attempts[0].Manifest.Identity != s.Attempts[1].Manifest.Identity ||
			s.Attempts[0].Execution == s.Attempts[1].Execution {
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
	daemon := p.startOrreryd(t, true)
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
	if len(s.Notices) != 1 || len(p.requests) != 0 {
		t.Fatal("unnecessary work", s.Notices)
	}
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	stepReadoptWrite(t, p.root+"/fixed", "ready")
	p.control(t, "resume", "environment", recipe)
	recovered := p.until(t, func(s *v1.Design) bool {
		return s.Environment.Status.Phase == "waiting" || s.Invocations[1].State == "running"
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
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	agreement := p.agreement()
	agreement["checks"] = []string{"test -x ./list"}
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
	s := p.until(t, func(s *v1.Design) bool { return s.Environment.Status.Phase == "waiting" })
	if !strings.Contains(s.Environment.Status.Condition.Reason, ".envrc") || len(p.requests) != 0 {
		t.Fatal(s.Environment)
	}
	if _, err := os.Stat(p.root + "/checks"); !os.IsNotExist(err) {
		t.Fatal("untrusted check ran")
	}
	p.control(
		t,
		"approve",
		"environment",
		fields{"activate": "host", "inputs": []string{".envrc"}, "approvedRevision": rev},
	)
	r := p.next(t, "Reviewer", "candidate")
	r.finish(t, "inconclusive", "Inspected")
	p.returned(t, r.Session)
	restored := p.until(t, func(s *v1.Design) bool {
		return s.Environment.Status.Phase == "waiting" || len(s.Invocations) > 3 && s.Invocations[3].State == "running"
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

func TestDeliveryTwoCandidateBatch(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	ready := filepath.Join(p.root, "ready")
	a := p.agreement()
	cmd := "test -f " + ready + " && ./check"
	a["checks"] = []string{cmd, cmd, cmd}
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	for _, id := range []string{"first", "second"} {
		d.act(t, "start-"+id, "commission", orderedChange(id, "list"))
	}
	d.send(t, fields{"prose": "Two independent Changes"})
	p.returned(t, d.Session)
	one, two := p.pair(t, "Engineer", "commission", "first")
	for n, e := range []*deliveryPeer{one, two} {
		id := fmt.Sprintf("candidate-%d", n)
		e.commit(t, "sed -i 's/:-null/-/' list; echo '# "+id+"' >> list")
		e.act(t, "submit-"+id, "submit", fields{"id": id})
		e.finish(t, "ready", "Submitted")
	}
	reviewers := 0
	for range 4 {
		peer := p.next(t, "", "Role:")
		if strings.Contains(peer.Prompt, "Role: Reviewer") {
			reviewers++
			peer.finish(t, "accepted", "Conforms")
		} else if !strings.Contains(peer.Prompt, "mandatory check failed") {
			t.Fatal(peer.Prompt)
		}
	}
	if reviewers != 2 {
		t.Fatal(reviewers)
	}
	p.until(t, func(s *v1.Design) bool {
		return len(s.Reviews) == 2 && s.Reviews[0].Conclusion != 0 && s.Reviews[1].Conclusion != 0
	})
	stepReadoptWrite(t, ready, "yes")
	bad, why := p.request(
		t,
		"Control",
		fields{
			"operationId": "stale",
			"generation":  1,
			"designId":    "list",
			"retryChecks": fields{"candidates": []string{"candidate-0", "obsolete"}},
		},
	)
	if bad == 200 || !strings.Contains(why, "current") {
		t.Fatal(why)
	}
	raw := `{"designId":"list","generation":1,"operationId":"retry","retryChecks":{}}`
	for range 2 {
		got := runCommand(t, "orrery", raw, p.env, "delivery", "control")
		wantExit(t, got, 0)
		if !strings.Contains(got.stdout, "candidate-1") {
			t.Fatal(got.stdout)
		}
	}
	s := p.until(t, func(s *v1.Design) bool {
		if len(s.Batches) != 1 {
			t.Fatal(s.Batches)
		}
		active := map[string]bool{}
		for _, attempt := range s.Attempts {
			if attempt.Ended != 0 || attempt.Started == 0 {
				continue
			}
			if active[attempt.Candidate] {
				t.Fatal("concurrent check", attempt)
			}
			active[attempt.Candidate] = true
		}
		return s.Batches[0].Status.Phase == "finished"
	})
	if len(s.Attempts) != 12 || s.Batches[0].Counts["passed"] != 6 || len(s.Reviews) != 2 || len(s.Invocations) != 7 {
		t.Fatal(s.Batches, s.Invocations)
	}
	for _, ch := range s.Changes {
		if ch.Phase != "accepted" {
			t.Fatal(ch)
		}
	}
	if data, err := os.ReadFile(filepath.Join(p.root, "checks")); err != nil || len(strings.Fields(string(data))) != 6 {
		t.Fatal(string(data), err)
	}
}

func TestDeliveryHostLoss(t *testing.T) {
	t.Parallel()
	for _, variant := range []string{"stop", "uncertain", "withdraw"} {
		t.Run(variant, func(t *testing.T) {
			p := newDeliveryProject(t)
			held := p.holdFirstCheck(t)
			daemon := p.startOrreryd(t, true)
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
					killOrreryd(t, daemon)
					dir := filepath.Join(filepath.Dir(p.dbPath), "delivery", "commands", a.Execution)
					if err := os.Rename(dir, dir+"-unavailable"); err != nil {
						t.Fatal(err)
					}
					conn.Close()
					daemon = p.startOrreryd(t, true)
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
			daemon := p.startOrreryd(t, true)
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
					len(s.Invocations) > 1 && s.Invocations[1].State != "queued"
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
	daemon := p.startOrreryd(t, true)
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
	daemon := p.startOrreryd(t, true)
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
		daemon = p.startOrreryd(t, true)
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
	p.git(t, "config", "--local", "--unset", "orrery.environment")
	file := filepath.Join(p.repo, ".orrery.json")
	recipe := `{"activate":"host","export":["PROJECT_REGION"],"files":[{"source":".env.test","optional":true}]}`
	stepReadoptWrite(t, file, recipe)
	p.git(t, "add", ".")
	p.git(t, "commit", "-qm", "Declare a recipe")
	p.base = p.git(t, "rev-parse", "HEAD")
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	_, body := p.request(t, "Inspect", fields{"designId": "list", "part": "environment"})
	if !strings.Contains(body, "PROJECT_REGION") || !strings.Contains(body, ".env.test") || len(p.requests) != 0 {
		t.Error(body)
	}
	raw := `{"designId":"list","generation":1,"operationId":"approve","environment":{"recipe":".orrery.json","export":["PROJECT_REGION"]}}`
	got := runCommand(t, "orrery", raw, append(p.env, "PROJECT_REGION=example-binding"), "delivery", "control")
	wantExit(t, got, 0)
	p.next(t, "Director", "agreement")
	stepReadoptWrite(t, file, `{"activate":"host","share":true}`)
	code, b := p.request(
		t,
		"Control",
		fields{
			"designId":    "list",
			"generation":  1,
			"operationId": "dirty",
			"environment": fields{"recipe": ".orrery.json"},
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

func (p *deliveryProject) preservePass(t *testing.T, version string) {
	t.Helper()
	change := fields{
		"designId":    "list",
		"generation":  1,
		"operationId": "rebind",
		"environment": fields{"activate": "host", "inputs": []string{"check"}},
	}
	if code, body := p.request(
		t,
		"Control",
		change,
	); code == 200 ||
		!strings.Contains(body, version) {
		t.Fatal("changed inputs silently carried prior pass", body)
	}
	change["preserveChecksFrom"] = version
	if code, body := p.request(t, "Control", change); code != 200 {
		t.Fatal(body)
	}
}

func TestDeliveryLostBinding(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	raw := `{"designId":"list","generation":1,"operationId":"profile","environment":{"activate":"host","export":["SELECTED"]}}`
	got := runCommand(t, "orrery", raw, append(p.env, "SELECTED=example"), "delivery", "control")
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
		return s.Environment.Status.Phase == "waiting" || s.Invocations[1].State == "running"
	})
	if s.Environment.Status.Phase != "waiting" || !strings.Contains(s.Environment.Status.Condition.Reason, version) ||
		len(p.requests) > 0 {
		t.Fatal("launched without binding", s.Environment)
	}
	wantExit(t, daemon.stop(t), 0)
	if err := os.Rename(path+".away", path); err != nil {
		t.Fatal(err)
	}
	daemon = p.startOrreryd(t, true)
	e := p.next(t, "Engineer", "commission")
	e.example(t, "restore", []string{"sh", "-c", `test -n "$SELECTED"`}, 0, "")
	if p.inspect(t, 0).Design.Environment.Version != version {
		t.Fatal("silently rebound")
	}
}

func TestDeliverySupersededCheck(t *testing.T) {
	p := newDeliveryProject(t)
	held := p.holdFirstCheck(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case conn := <-held:
		defer conn.Close()
		r.act(t, "gap", "finding", fields{"text": "Unexpected result with multiple inputs"})
		r.act(t, "route", "correct", fields{"change": "render", "finding": "gap"})
		r.finish(t, "changes_requested", "Correct the gap")
		s := p.until(t, func(s *v1.Design) bool { return s.Attempts[len(s.Attempts)-1].Ended != 0 })
		a := s.Attempts[len(s.Attempts)-1]
		if a.Status.Phase != "superseded" || len(s.Candidates[0].Checks) != 1 ||
			s.Candidates[0].Checks[0] != a.Observation ||
			observed(t, s, a.Observation).GetExitCode() == 0 ||
			len(s.Releases) > 0 ||
			checkStarts(s) != 1 {
			t.Fatal("retain only the historical stopped result", s.Candidates, a)
		}
	case <-guard:
		t.Fatal("check did not start")
	}
}

func TestDeliveryIndependentPreparation(t *testing.T) {
	p := newDeliveryProject(t)
	p.git(t, "config", "--local", "orrery.checkSetup", "! grep -q broken list")
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	for _, id := range []string{"broken-subject", "other-subject"} {
		d.act(t, "start-"+id, "commission", orderedChange(id, "list"))
	}
	d.send(t, fields{"prose": "Two independent Changes"})
	p.returned(t, d.Session)
	one, two := p.pair(t, "Engineer", "commission", "broken-subject")
	one.commit(t, "echo '# broken' >> list")
	one.act(t, "submit-broken", "submit", fields{"id": "broken"})
	one.finish(t, "ready", "Submitted")
	s := p.until(t, func(s *v1.Design) bool { return s.Environment.Status.Phase == "waiting" })
	if len(s.Notices) < 2 {
		t.Fatal("missing responsible Engineer notice", s.Notices)
	}
	two.commit(t, "sed -i 's/:-null/-/' list")
	two.act(t, "submit-fixed", "submit", fields{"id": "fixed"})
	two.finish(t, "ready", "Submitted")
	r := p.next(t, "Reviewer", "candidate")
	r.finish(t, "accepted", "Good")
	s = p.until(t, func(s *v1.Design) bool { return s.Changes[1].Phase == "accepted" })
	if checkStarts(s) != 1 || len(s.Candidates[0].Checks) != 0 || len(s.Candidates[1].Checks) != 1 ||
		len(s.Releases) != 0 {
		t.Fatal(s.Candidates, s.Releases)
	}
}

func TestDeliveryStopPreparation(t *testing.T) {
	p := newDeliveryProject(t)
	p.git(t, "config", "--local", "orrery.checkSetup", "case $PWD in */attempt-*) exit 7;; esac")
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	p.until(t, func(s *v1.Design) bool {
		return s.Environment.Status.Phase == "waiting" && s.Reviews[0].Conclusion != 0
	})
	p.control(t, "withdraw-check", "stop", "check/fixed/0")
	s := p.until(t, func(s *v1.Design) bool {
		for _, a := range s.Attempts {
			if a.Id == "check/fixed/0" && a.Ended != 0 {
				return true
			}
		}
		return false
	})
	if len(s.Candidates[0].Checks) != 1 {
		t.Fatal("missing stopped outcome")
	}
	p.git(t, "config", "--local", "--unset", "orrery.checkSetup")
	p.control(t, "repair", "environment", fields{"activate": "host"})
	p.control(t, "recheck", "retryChecks", fields{})
	s = p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	if len(s.Reviews) != 1 || s.Candidates[0].Checks[0] == "check/fixed/0" || checkStarts(s) != 2 {
		t.Fatal(s.Candidates, s.Reviews)
	}
}

func TestDeliveryBoundedBatch(t *testing.T) {
	p := boundedProject(t)
	p.git(t, "config", "--local", "orrery.checkSetup", "mkdir deps; echo prepared >deps/ready")
	stepReadoptWrite(t, filepath.Join(p.repo, ".gitignore"), "deps/\n")
	p.git(t, "add", ".gitignore")
	p.git(t, "commit", "-qm", "Ignore dependency")
	p.base = p.git(t, "rev-parse", "HEAD")
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	check := "./check && test -e " + p.root + "/ready"
	a["checks"] = []string{check, check, check}
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "agreement")
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Commissioned"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	rev := e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Candidate")
	peers := wave(t, p, rev)
	peers[0].example(t, "private-probe", []string{"cat", "deps/ready"}, 0, "prepared")
	read := fields{
		"tool":  "delivery_inspect",
		"input": fields{"designId": "list", "part": "attempt", "id": "private-probe"},
	}
	peers[1].run(t, read, false)
	peers[0].run(t, read, true)
	s := p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) == 3 })
	for _, a := range s.Attempts {
		if a.Id == "private-probe" && a.Deadline != 0 {
			t.Fatal("unexpected Review deadline")
		}
	}
	if len(p.requests) != 0 {
		t.Fatal("competing work")
	}
	for _, r := range peers {
		r.finish(t, "done", "Exercised CLI")
	}
	p.next(t, "Reviewer", "decision").finish(t, "accepted", "Examples passed")
	repair := p.next(t, "Engineer", "mandatory check failed")
	stepReadoptWrite(t, filepath.Join(p.root, "ready"), "ready")
	repair.act(t, "restore", "retryChecks", fields{"candidates": []string{"fixed"}})
	repair.finish(t, "ready", "Provisioned")
	p.returned(t, repair.Session)
	s = p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	if len(s.Reviews) != 1 || checkStarts(s) != 6 || len(s.Releases) != 0 {
		t.Fatal(s.Reviews, s.Releases)
	}
	p.next(t, "Director", "accepted")
	reviewWork(t, p, s, map[string]int{"discovery": 4, "decision": 1})
}
