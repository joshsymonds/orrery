package holdertest

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"syscall"
	"testing"
)

// sentSignal is a signal a test reaper sent: its target, a negative one naming a process group, and the signal.
type sentSignal struct {
	target int
	sig    syscall.Signal
}

func TestReapKillsOnlyTheHoldersOfTestBinariesThatAreGone(t *testing.T) {
	t.Parallel()
	root, temp := t.TempDir(), "/tmp"
	// The live test binary 100 built into orrery-holder-bin-100-1; its holder stays.
	writeProc(t, root, 100, "/tmp/go-build/enginehost.test")
	writeProc(t, root, 201, "/tmp/orrery-holder-bin-100-1/orrery", "holder", "--session", "a")
	// The gone binary 300's holder is an orphan, and so is the gone binary 400's.
	writeProc(t, root, 202, "/tmp/orrery-holder-bin-300-22/orrery", "holder", "--session", "b")
	writeProc(t, root, 203, "/tmp/orrery-holder-bin-400-333/orrery", "holder")
	// Neither a hook run from a gone build, nor the owner's own orrery, nor a build outside the temporary directory,
	// nor one named without a pid, is a test's holder.
	writeProc(t, root, 204, "/tmp/orrery-holder-bin-300-22/orrery", "hook", "cron")
	writeProc(t, root, 205, "/nix/store/x-orrery/bin/orrery", "holder", "--session", "c")
	writeProc(t, root, 206, "/var/tmp/orrery-holder-bin-300-22/orrery", "holder")
	writeProc(t, root, 207, "/tmp/orrery-holder-bin-123456/orrery", "holder")
	var sent []sentSignal
	var removed []string
	reaper := Reaper{
		ProcRoot: root, TempDir: temp,
		Signal: func(pid int, sig syscall.Signal) error {
			sent = append(sent, sentSignal{pid, sig})
			return nil
		},
		RemoveAll: func(path string) error {
			removed = append(removed, path)
			return nil
		},
	}

	reaped, err := reaper.Reap()
	if err != nil {
		t.Fatalf("Reap: %v", err)
	}
	want := []Orphan{
		{PID: 202, Bin: "/tmp/orrery-holder-bin-300-22/orrery", Owner: 300},
		{PID: 203, Bin: "/tmp/orrery-holder-bin-400-333/orrery", Owner: 400},
	}
	if !reflect.DeepEqual(reaped, want) {
		t.Errorf("Reap = %+v, want %+v", reaped, want)
	}
	wantSent := []sentSignal{
		{-202, syscall.SIGKILL}, {202, syscall.SIGKILL}, {-203, syscall.SIGKILL}, {203, syscall.SIGKILL},
	}
	if !reflect.DeepEqual(sent, wantSent) {
		t.Errorf("signals = %+v, want %+v: each orphan and its group killed", sent, wantSent)
	}
	if wantRemoved := []string{"/tmp/orrery-holder-bin-300-22", "/tmp/orrery-holder-bin-400-333"}; !reflect.DeepEqual(
		removed, wantRemoved,
	) {
		t.Errorf("removed = %q, want %q: each orphan's build directory", removed, wantRemoved)
	}
}

func TestMainBuildsIntoADirectoryThatNamesItsTestBinary(t *testing.T) {
	t.Parallel()
	bin := filepath.Join(filepath.SplitList(os.Getenv("PATH"))[0], "orrery")
	// Main made its build directory in the temporary directory os.TempDir names, TMPDIR or else /tmp.
	temp := os.Getenv("TMPDIR")
	if temp == "" {
		temp = "/tmp"
	}
	owner, ok := buildOwner(temp, bin)
	if !ok || owner != os.Getpid() {
		t.Errorf("buildOwner of Main's build %s = %d, %v; want this binary's pid %s", bin, owner, ok,
			strconv.Itoa(os.Getpid()))
	}
}
