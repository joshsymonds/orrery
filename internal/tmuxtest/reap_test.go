package tmuxtest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// fakeProc is a synthetic process table: one directory per pid, holding comm, cmdline and status.
type fakeProc struct {
	t    *testing.T
	root string
}

func newFakeProc(t *testing.T) *fakeProc {
	t.Helper()
	p := &fakeProc{t: t, root: t.TempDir()}
	p.identity("self", os.Getuid(), strconv.Itoa(os.Getpid()))
	return p
}

func (p *fakeProc) identity(dir string, uid int, pids string) {
	p.t.Helper()
	base := filepath.Join(p.root, dir)
	if err := os.MkdirAll(base, 0o700); err != nil {
		p.t.Fatal(err)
	}
	status := fmt.Sprintf("Uid:\t%d\t%d\t%d\t%d\nNSpid:\t%s\n", uid, uid, uid, uid, pids)
	if err := os.WriteFile(filepath.Join(base, "status"), []byte(status), 0o600); err != nil {
		p.t.Fatal(err)
	}
}

// add puts a process with comm and argv at pid into the table.
func (p *fakeProc) add(pid int, comm string, argv ...string) {
	p.t.Helper()
	p.identity(strconv.Itoa(pid), os.Getuid(), strconv.Itoa(pid))
	dir := filepath.Join(p.root, strconv.Itoa(pid))
	if err := os.WriteFile(filepath.Join(dir, "comm"), []byte(comm+"\n"), 0o600); err != nil {
		p.t.Fatalf("write comm: %v", err)
	}
	cmdline := strings.Join(argv, "\x00") + "\x00"
	if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(cmdline), 0o600); err != nil {
		p.t.Fatalf("write cmdline: %v", err)
	}
}

// remove takes pid out of the table, as an exit does.
func (p *fakeProc) remove(pid int) {
	p.t.Helper()
	if err := os.RemoveAll(filepath.Join(p.root, strconv.Itoa(pid))); err != nil {
		p.t.Fatalf("remove pid %d: %v", pid, err)
	}
}

// signal records one signal sent to a pid.
type signal struct {
	pid int
	sig syscall.Signal
}

// reaper returns a Reaper over the table that records every signal. A pid in stubborn ignores SIGTERM; any other
// leaves the table on SIGTERM. SIGKILL always removes the pid.
func (p *fakeProc) reaper(sent *[]signal, stubborn ...int) Reaper {
	r := Reaper{ProcRoot: p.root}
	r.Signal = func(pid int, sig syscall.Signal) error {
		*sent = append(*sent, signal{pid: pid, sig: sig})
		if sig == syscall.SIGKILL || !contains(stubborn, pid) {
			p.remove(pid)
		}
		return nil
	}
	r.Exited = func(pid int) bool { return !r.present(pid) }
	return r
}

func contains(pids []int, pid int) bool {
	for _, p := range pids {
		if p == pid {
			return true
		}
	}
	return false
}

func TestReapStopsOnlyServersOfTestBinariesThatAreGone(t *testing.T) {
	t.Parallel()
	proc := newFakeProc(t)
	// The live test binary 100 owns one server, which stays.
	proc.add(100, "integration.test", "/tmp/go-build/integration.test")
	proc.add(201, serverComm, "tmux", "-L", "orrery-integration-100-0a1b", "-f", "/dev/null", "new-session", "-d")
	// The gone binaries 300 and 400 own servers, which are orphans.
	proc.add(202, serverComm, "tmux", "-L", "orrery-test-300-abc123", "new-session", "-d")
	proc.add(203, serverComm, "/nix/store/x-tmux/bin/tmux", "-Lorrery-integration-400-ff")
	// A client of a gone binary's server is no server.
	proc.add(204, "tmux: client", "tmux", "-L", "orrery-test-300-abc123", "attach")
	// The other names tests give their servers match too.
	proc.add(212, serverComm, "tmux", "-L", "orrery-test-send-300-abc")
	proc.add(213, serverComm, "tmux", "-L", "orrery-summary-test-500-0f")
	proc.add(214, serverComm, "tmux", "-L", "orrery-panes-600-1a2b")
	// A live owner's server under a longer name stays.
	proc.add(215, serverComm, "tmux", "-L", "orrery-test-picker-100-ab")
	// Servers the owner or other tools run, and near misses: no -L, another name, an uppercase hex, a word in place of
	// the pid, a pid of zero, no word before the pid, a word with a digit, an empty word, and the last two fields
	// swapped so they are not <pid>-<hex>.
	proc.add(205, serverComm, "tmux", "new-session")
	proc.add(206, serverComm, "tmux", "-L", "default")
	proc.add(208, serverComm, "tmux", "-L", "orrery-test-300-ABC")
	proc.add(209, serverComm, "tmux", "-L", "orrery-test-300-abc-def")
	proc.add(210, serverComm, "tmux", "-L", "orrery-test-0-abc")
	proc.add(216, serverComm, "tmux", "-L", "orrery-300-abc")
	proc.add(217, serverComm, "tmux", "-L", "orrery-test2-300-abc")
	proc.add(218, serverComm, "tmux", "-L", "orrery--test-300-abc")
	proc.add(219, serverComm, "tmux", "-L", "orrery-test-abc-300")
	// A non-tmux process whose arguments look like a test server's.
	proc.add(211, serverComm, "sh", "-L", "orrery-test-300-abc")

	var sent []signal
	reaped, err := proc.reaper(&sent).Reap()
	if err != nil {
		t.Fatalf("Reap: %v", err)
	}
	want := []Orphan{
		{PID: 202, Name: "orrery-test-300-abc123", Owner: 300},
		{PID: 203, Name: "orrery-integration-400-ff", Owner: 400},
		{PID: 212, Name: "orrery-test-send-300-abc", Owner: 300},
		{PID: 213, Name: "orrery-summary-test-500-0f", Owner: 500},
		{PID: 214, Name: "orrery-panes-600-1a2b", Owner: 600},
	}
	if !reflect.DeepEqual(reaped, want) {
		t.Fatalf("reaped %+v, want %+v", reaped, want)
	}
	wantSent := []signal{
		{202, syscall.SIGTERM}, {203, syscall.SIGTERM}, {212, syscall.SIGTERM}, {213, syscall.SIGTERM},
		{214, syscall.SIGTERM},
	}
	if !reflect.DeepEqual(sent, wantSent) {
		t.Fatalf("signals %+v, want SIGTERM to each orphan and nothing else", sent)
	}
}

func TestReapKillsAnOrphanThatOutlivesSIGTERM(t *testing.T) {
	t.Parallel()
	proc := newFakeProc(t)
	proc.add(202, serverComm, "tmux", "-L", "orrery-test-300-abc")
	var sent []signal
	if _, err := proc.reaper(&sent, 202).Reap(); err != nil {
		t.Fatalf("Reap: %v", err)
	}
	if want := []signal{{202, syscall.SIGTERM}, {202, syscall.SIGKILL}}; !reflect.DeepEqual(sent, want) {
		t.Fatalf("signals %+v, want SIGTERM then SIGKILL", sent)
	}
}

// TestReapLeavesAPidReusedAfterSIGTERM checks that a pid whose orphan exited, and which another process took before
// the SIGKILL, gets no SIGKILL.
func TestReapLeavesAPidReusedAfterSIGTERM(t *testing.T) {
	t.Parallel()
	proc := newFakeProc(t)
	proc.add(202, serverComm, "tmux", "-L", "orrery-test-300-abc")
	var sent []signal
	r := proc.reaper(&sent, 202)
	r.Exited = func(pid int) bool {
		proc.remove(pid)
		proc.add(pid, "bash", "bash")
		return false
	}
	if _, err := r.Reap(); err != nil {
		t.Fatalf("Reap: %v", err)
	}
	if want := []signal{{202, syscall.SIGTERM}}; !reflect.DeepEqual(sent, want) {
		t.Fatalf("signals %+v, want only the SIGTERM", sent)
	}
}

func TestReapSkipsAnOrphanGoneBeforeItsSignal(t *testing.T) {
	t.Parallel()
	proc := newFakeProc(t)
	proc.add(202, serverComm, "tmux", "-L", "orrery-test-300-abc")
	proc.add(203, serverComm, "tmux", "-L", "orrery-test-300-def")
	var sent []signal
	r := proc.reaper(&sent)
	inner := r.Signal
	r.Signal = func(pid int, sig syscall.Signal) error {
		if pid == 202 {
			return syscall.ESRCH
		}
		return inner(pid, sig)
	}
	reaped, err := r.Reap()
	if err != nil {
		t.Fatalf("Reap: %v", err)
	}
	if len(reaped) != 2 {
		t.Fatalf("reaped %+v, want both orphans", reaped)
	}
}

func TestReapReturnsASignalFailure(t *testing.T) {
	t.Parallel()
	proc := newFakeProc(t)
	proc.add(202, serverComm, "tmux", "-L", "orrery-test-300-abc")
	var sent []signal
	r := proc.reaper(&sent)
	r.Signal = func(int, syscall.Signal) error { return syscall.EPERM }
	if _, err := r.Reap(); !errors.Is(err, syscall.EPERM) {
		t.Fatalf("Reap = %v, want the EPERM", err)
	}
}

func TestReapOfAMissingProcessTableFails(t *testing.T) {
	t.Parallel()
	r := Reaper{ProcRoot: filepath.Join(t.TempDir(), "missing")}
	if _, err := r.Reap(); err == nil {
		t.Fatal("Reap of a missing process table = nil, want an error")
	}
}

func TestReapTestServerScope(t *testing.T) {
	t.Parallel()
	const name = "orrery-test-300-abc"
	term := signal{202, syscall.SIGTERM}
	first := signal{201, syscall.SIGTERM}
	for _, tc := range []struct {
		label   string
		want    []signal
		stopped int
		refused int
		failure error
	}{
		{"same-user", []signal{term}, 202, 0, nil},
		{"foreign-user", nil, 0, 1, nil},
		{"foreign-namespace", nil, 0, 1, nil},
		{"foreign-proc-mount", nil, 0, 1, nil},
		{"unknown-identity", nil, 0, 1, nil},
		{"changed-before-term", []signal{first}, 201, 1, nil},
		{"changed-before-kill", []signal{term}, 0, 1, nil},
		{"owned-permission-denied", []signal{term}, 0, 1, syscall.EPERM},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			proc := newFakeProc(t)
			proc.add(202, serverComm, "tmux", "-L", name)
			var sent []signal
			r := proc.reaper(&sent)
			switch tc.label {
			case "foreign-user":
				proc.identity("202", os.Getuid()+1, "202")
			case "foreign-namespace":
				proc.identity("202", os.Getuid(), "202\t2")
			case "foreign-proc-mount":
				proc.identity("self", os.Getuid(), fmt.Sprintf("9000\t%d", os.Getpid()))
			case "unknown-identity":
				if err := os.Remove(filepath.Join(proc.root, "202", "status")); err != nil {
					t.Fatal(err)
				}
			case "changed-before-term":
				proc.add(201, serverComm, "tmux", "-L", "orrery-test-300-def")
				send := r.Signal
				r.Signal = func(pid int, sig syscall.Signal) error {
					proc.identity("202", os.Getuid()+1, "202")
					return send(pid, sig)
				}
			case "changed-before-kill":
				r = proc.reaper(&sent, 202)
				r.Exited = func(int) bool {
					proc.identity("202", os.Getuid(), "202\t2")
					return false
				}
			case "owned-permission-denied":
				r.Signal = func(pid int, sig syscall.Signal) error {
					sent = append(sent, signal{pid, sig})
					return syscall.EPERM
				}
			}
			reaped, err := r.Reap()
			if !errors.Is(err, tc.failure) {
				t.Fatalf("Reap error %v, want %v", err, tc.failure)
			}
			if !reflect.DeepEqual(sent, tc.want) {
				t.Fatalf("signals %+v, want %+v", sent, tc.want)
			}
			var stopped int
			if len(reaped) > 1 {
				t.Fatalf("unexpected stops %+v", reaped)
			}
			if len(reaped) == 1 {
				stopped = reaped[0].PID
			}
			if stopped != tc.stopped {
				t.Fatalf("stopped %d, want %d", stopped, tc.stopped)
			}
			refused := 0
			if r.present(202) {
				refused++
			}
			if refused != tc.refused {
				t.Fatalf("refusals %d, want %d", refused, tc.refused)
			}
			t.Logf("checked signals=%d targets=%+v refusals=%d error=%v", len(sent), sent, refused, err)
		})
	}
}
