package integration_test

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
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
	held := make(chan net.Conn, 1)
	accepted := make(chan struct{})
	t.Cleanup(func() {
		listener.Close()
		<-accepted
		select {
		case conn := <-held:
			conn.Close()
		default:
		}
	})
	go func() {
		defer close(accepted)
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

// The same physical check survives a controller restart.
func TestDeliveryNoCandidateCommands(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["checks"] = []string{"./check", "./check"}
	if code, _ := p.request(t, "Agree", a); code == 200 {
		t.Fatal("accepted a command policy")
	}
	p.repair(t)
	p.accept(t)
	for _, retry := range []fields{{"retryChecks": fields{}}, {"retry": "check/fixed/0"}} {
		retry["designId"] = "list"
		retry["generation"] = 1
		retry["operationId"] = "obsolete"
		if code, _ := p.request(t, "Control", retry); code == 200 {
			t.Fatal("accepted obsolete retry", retry)
		}
	}
	s := p.fulfill(t, p.ship(t))
	if checkStarts(s) != 0 || len(s.Candidates[0].Checks) != 0 {
		t.Fatal("automatic command", s.Attempts)
	}
	if _, err := os.Stat(filepath.Join(p.root, "checks")); !os.IsNotExist(err) {
		t.Fatal("check ran")
	}
}
