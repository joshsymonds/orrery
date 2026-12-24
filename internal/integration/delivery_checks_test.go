package integration_test

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// holdFirstCheck commits a mandatory check that builds in its checkout and
// refuses one that was already built in. The first run connects to the returned
// channel's socket after writing its output, then waits there. Later runs finish.
func (p *deliveryProject) holdFirstCheck(t *testing.T) <-chan net.Conn {
	t.Helper()
	socket := filepath.Join(p.root, "check-held")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	held := make(chan net.Conn, 1)
	go func() {
		if conn, acceptErr := listener.Accept(); acceptErr == nil {
			held <- conn
		}
	}()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`#!%s
echo run >>%q
test ! -e build-output || { echo "stale build output"; exit 7; }
echo partial >build-output
if mkdir %q 2>/dev/null; then
  %q -c 'import socket,sys; s=socket.socket(socket.AF_UNIX); s.connect(sys.argv[1]); s.recv(1)' %q
fi
test "$(./list)" = '[]' && test "$(./list 3)" = '[3]'
`, p.shell, filepath.Join(p.root, "checks"), filepath.Join(p.root, "first-check"), python, socket)
	stepReadoptWrite(t, filepath.Join(p.repo, "check"), script)
	p.git(t, "commit", "-qam", "Check that builds in its tree")
	p.base = p.git(t, "rev-parse", "HEAD")
	return held
}

// checkStarts counts the recorded starts of the Candidate's mandatory checks.
func checkStarts(s *v1.Design) int {
	count := 0
	for _, h := range s.History {
		if h.Cause == "mandatory check started" && h.Actor == "controller" && h.Subject.GetId() == "fixed" {
			count++
		}
	}
	return count
}

// A mandatory check that the controller's end interrupts has no outcome. The
// next controller runs it again in a checkout the interrupted run never touched,
// and what follows from the check happens once.
func TestDeliveryJ6InterruptedCheck(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"stopped", "killed"} {
		t.Run(end, func(t *testing.T) {
			p := newDeliveryProject(t)
			held := p.holdFirstCheck(t)
			daemon := p.startOrreryd(t, true)
			p.repair(t)
			p.accept(t)
			guard, stopGuard := waittest.Guard(t)
			defer stopGuard()
			var conn net.Conn
			select {
			case conn = <-held:
			case <-guard:
				t.Fatal("mandatory check never started")
			}
			defer conn.Close()
			during := p.until(t, func(s *v1.Design) bool { return s.Reviews[0].Conclusion != 0 })
			if end == "killed" {
				killOrreryd(t, daemon)
			} else {
				wantExit(t, daemon.stop(t), 0)
				if n, err := conn.Read(make([]byte, 1)); n != 0 || err == nil {
					t.Fatal("check outlived a graceful stop")
				}
			}

			daemon = p.startOrreryd(t, true)
			s := p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) > 0 })
			for _, o := range s.Observations {
				if o.Id == s.Candidates[0].Checks[0] && (o.ExitCode == nil || *o.ExitCode != 0) {
					t.Fatalf("interruption recorded as a check failure: exit %d %q", o.GetExitCode(), o.Evidence.Text)
				}
			}
			s = p.fulfill(t, p.ship(t))
			// The helpers that start a process give up on a test that has already
			// failed, so what the record held during the run is judged here.
			if starts := checkStarts(during); starts != 1 || len(during.Candidates[0].Checks) != 0 {
				t.Errorf("running check shows %d starts and outcomes %v", starts, during.Candidates[0].Checks)
			}
			if starts := checkStarts(s); starts != 2 {
				t.Errorf("history shows %d starts, want the interrupted run and its successor", starts)
			}
			if len(s.Notices) != 0 || len(s.Candidates[0].Checks) != 1 || len(s.Invocations) != 5 {
				t.Errorf("interruption caused other work: %v", s)
			}
			if len(s.Releases) != 1 || len(s.Releases[0].Attempts) != 1 {
				t.Errorf("publication repeated: %v", s.Releases)
			}
			runs, err := os.ReadFile(filepath.Join(p.root, "checks"))
			if err != nil || len(strings.Fields(string(runs))) != 2 {
				t.Errorf("check runs %q: %v", runs, err)
			}
			wantExit(t, daemon.stop(t), 0)
		})
	}
}

func TestDeliveryRemovedInFlight(t *testing.T)       { removedInFlight(t, false) }
func TestDeliveryDeviceBeforeRetention(t *testing.T) { removedInFlight(t, true) }

func removedInFlight(t *testing.T, early bool) {
	t.Helper()
	p := newDeliveryProject(t)
	held := p.holdFirstCheck(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["checks"] = []string{"test -x ./list", "./check && exit 9"}
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Commissioned"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "sub", "submit", fields{"id": "fixed"})
	e.act(t, "exercise", "wait", fields{"event": "device", "detail": "Check on device when online"})
	e.finish(t, "ready", "Ready")
	p.accept(t)
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case conn := <-held:
		defer conn.Close()
		p.until(t, func(s *v1.Design) bool { return s.Reviews[0].Conclusion != 0 })
		a["operationId"], a["expectedGeneration"] = "drop", 1
		a["checks"] = []string{"test -x ./list"}
		if c, b := p.request(t, "Agree", a); c != 200 {
			t.Fatal(b)
		}
		d = p.next(t, "Director", "amendment")
		d.generation = 2
		signal := func() {
			t.Helper()
			if code, b := p.request(
				t,
				"Control",
				fields{
					"designId":    "list",
					"generation":  2,
					"operationId": "available",
					"signal":      fields{"event": "device", "detail": "Available"},
				},
			); code != 200 {
				t.Fatal(b)
			}
		}
		if early {
			signal()
		}
		d.act(
			t,
			"keep",
			"retain",
			fields{
				"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
				"explanation": "Check obsolete, no software change",
			},
		)
		before := p.inspect(t, 0).Design

		conn.Close()
		s := p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) == 2 })
		if len(s.Invocations) != len(before.Invocations) || observed(t, s, "check/fixed/1").GetExitCode() != 9 {
			t.Fatal("obsolete check triggered work", s.Invocations)
		}
		d.send(t, fields{"prose": "Pending device exercise"})
		p.returned(t, d.Session)
		if !early {
			signal()
		}
		if len(p.inspect(t, 0).Design.Invocations) != 5 {
			t.Fatal("lost device wake across retention")
		}
		follow := p.next(t, "Engineer", "device")
		follow.generation = 2
		follow.act(t, "deviceok", "observe", fields{"text": "Device verified"})
		follow.finish(t, "ready", "Verified")
		after := p.returned(t, follow.Session)
		if after.Changes[0].Phase != "accepted" {
			t.Fatal("obsolete check blocked resumed work", after.Changes[0])
		}
		d = p.next(t, "Director", "accepted")
		d.generation = 2
		d.act(
			t,
			"finish",
			"fulfill",
			fields{"explanation": "The remaining check passed and the Candidate was accepted"},
		)
	case <-guard:
		t.Fatal("missing check")
	}
}

func TestDeliveryAddedCheckAfterRelease(t *testing.T) {
	p := newDeliveryProject(t)
	held := p.holdFirstCheck(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["checks"] = []string{"test -x ./list"}
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	change := orderedChange("render", "list")
	delete(change, "target")
	d.act(t, "work", "commission", change)
	d.finish(t, "done", "Commissioned")
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "sub", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Fixed")
	p.accept(t)
	d = p.ship(t)
	d.finish(t, "done", "Owner requested additional testing")
	p.returned(t, d.Session)
	a["operationId"], a["expectedGeneration"] = "more", 1
	a["checks"] = []string{"./check", "test -x ./list"}
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d = p.next(t, "Director", "amendment")
	d.generation = 2
	accounted := func(id string) {
		t.Helper()
		decision := fields{
			"releases":    []string{"fixed"},
			"explanation": "Already installed",
			"accounted": []fields{
				{
					"subject":     fields{"kind": "SUBJECT_KIND_CHANGE", "id": "render"},
					"explanation": "No further engineering needed",
				},
			},
		}
		d.run(
			t,
			fields{
				"tool":  "delivery_act",
				"input": fields{"generation": 2, "designId": "list", "operationId": id, "fulfill": decision},
			},
			false,
		)
	}
	accounted("before-retention")
	d.act(
		t,
		"keep",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
			"explanation": "Same release, additional command",
		},
	)
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case conn := <-held:
		defer conn.Close()
		decision := fields{"releases": []string{"fixed"}, "explanation": "Accepted installation"}
		d.run(
			t,
			fields{
				"tool":  "delivery_act",
				"input": fields{"generation": 2, "designId": "list", "operationId": "early", "fulfill": decision},
			},
			false,
		)
		accounted("during-check")
		d.finish(t, "done", "Pending new check")
		p.returned(t, d.Session)
		conn.Close()
		s := p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) == 2 })
		if len(s.Invocations) != 7 || len(s.Releases[0].Attempts) != 1 || checkStarts(s) != 2 {
			t.Fatal(s.Invocations)
		}
		d = p.next(t, "Director", "released")
		d.generation = 2
		d.act(t, "finish", "fulfill", decision)
	case <-guard:
		t.Fatal("new check never started")
	}
}
