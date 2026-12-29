package holdertest

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
)

func TestReapKillsOnlyTheHoldersOfTestBinariesThatAreGone(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	// The live test binary 100 built into orrery-holder-bin-100-1; its holder stays.
	writeProc(t, root, 100, "/tmp/go-build/enginehost.test")
	writeProc(t, root, 201, "/tmp/orrery-holder-bin-100-1/orrery", "holder", "--session", "a")
	// The gone binary 300's holder is an orphan, and so is the gone binary 400's.
	writeProc(t, root, 202, "/tmp/orrery-holder-bin-300-22/orrery", "holder", "--session", "b")
	writeProc(t, root, 203, "/tmp/orrery-holder-bin-400-333/orrery", "holder")
	// Neither a hook run from a gone build, nor the owner's own Vada binary, nor a build outside the temporary directory,
	// nor one named without a pid, is a test's holder.
	writeProc(t, root, 204, "/tmp/orrery-holder-bin-300-22/orrery", "hook", "cron")
	writeProc(t, root, 205, "/nix/store/x-orrery/bin/orrery", "holder", "--session", "c")
	writeProc(t, root, 206, "/var/tmp/orrery-holder-bin-300-22/orrery", "holder")
	writeProc(t, root, 207, "/tmp/orrery-holder-bin-123456/orrery", "holder")
	// A gone binary's holder built under the second temporary directory is an orphan too.
	writeProc(t, root, 208, "/var/run/user-tmp/orrery-holder-bin-500-4/orrery", "holder")
	var killed []int
	var removed []string
	reaper := Reaper{
		ProcRoot: root, TempDirs: []string{"/tmp", "/var/run/user-tmp"},
		Kill: func(pid int, still func() bool) error {
			if !still() {
				t.Errorf("holder %d reads as another process when it is killed", pid)
			}
			killed = append(killed, pid)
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
		{PID: 208, Bin: "/var/run/user-tmp/orrery-holder-bin-500-4/orrery", Owner: 500},
	}
	if !reflect.DeepEqual(reaped, want) {
		t.Errorf("Reap = %+v, want %+v", reaped, want)
	}
	if want := []int{202, 203, 208}; !reflect.DeepEqual(killed, want) {
		t.Errorf("killed = %v, want %v: each orphan", killed, want)
	}
	if wantRemoved := []string{
		"/tmp/orrery-holder-bin-300-22", "/tmp/orrery-holder-bin-400-333", "/var/run/user-tmp/orrery-holder-bin-500-4",
	}; !reflect.DeepEqual(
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
	owner, ok := buildOwner([]string{temp}, bin)
	if !ok || owner != os.Getpid() {
		t.Errorf("buildOwner of Main's build %s = %d, %v; want this binary's pid %s", bin, owner, ok,
			strconv.Itoa(os.Getpid()))
	}
}

func TestDefaultReaperLooksInTmpWhateverItsOwnTMPDIR(t *testing.T) {
	t.Parallel()
	if dirs := DefaultReaper().TempDirs; len(dirs) == 0 || dirs[0] != "/tmp" {
		t.Errorf("DefaultReaper().TempDirs = %q, want /tmp first for older test runs", dirs)
	}
}

func TestDefaultReaperIncludesSharedAndStandaloneBuilds(t *testing.T) {
	standalone := t.TempDir()
	t.Setenv("TMPDIR", standalone)
	if dirs := DefaultReaper().TempDirs; !reflect.DeepEqual(dirs, []string{"/tmp", "/var/tmp", standalone}) {
		t.Errorf("unexpected holder build directories %q", dirs)
	}
	t.Setenv("TMPDIR", "/var/tmp")
	if dirs := DefaultReaper().TempDirs; !reflect.DeepEqual(dirs, []string{"/tmp", "/var/tmp"}) {
		t.Errorf("unexpected shared build directories %q", dirs)
	}
}

func TestReapSparesAPidReusedBeforeItsKill(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeProc(t, root, 202, "/tmp/orrery-holder-bin-300-22/orrery", "holder")
	reaper := Reaper{ProcRoot: root, TempDirs: []string{"/tmp"}, RemoveAll: func(string) error { return nil }}
	var stillAtKill bool
	reaper.Kill = func(_ int, still func() bool) error {
		// The orphan exits and its pid goes to another process between the read of /proc and the kill.
		writeProc(t, root, 202, "/usr/bin/vim", "notes.txt")
		stillAtKill = still()
		return nil
	}
	if _, err := reaper.Reap(); err != nil {
		t.Fatalf("Reap: %v", err)
	}
	if stillAtKill {
		t.Errorf("a pid reused by vim still reads as the orphan holder, so the kill would signal vim")
	}
}

func TestKillHolderSparesAProcessThatIsNoLongerTheHolder(t *testing.T) {
	t.Parallel()
	// The test binary's own pid stands in for a pid reused before the kill: still says it is not the holder, so
	// killHolder sends nothing, and this test lives on to pass.
	if err := killHolder(os.Getpid(), func() bool { return false }); err != nil {
		t.Errorf("killHolder of a process that is no longer the holder = %v, want nil", err)
	}
}
