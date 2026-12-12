package holder

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fakeScopeGroup is the cgroup a fake memory cap names for the holder: a holder scope, as Launch names one.
const fakeScopeGroup = "/user.slice/app.slice/orrery-hold-" + testSession + "-0123456789abcdef.scope"

// fakeMemoryCap returns a memoryCap over a fake /proc/self/cgroup that names group, and a fake cgroup root that holds
// group's directory with memory.events giving oomKills and memory.max giving limit. It returns the memory.events path
// so a test can raise the count.
func fakeMemoryCap(t *testing.T, group, oomKills, limit string) (memoryCap, string) {
	t.Helper()
	dir := t.TempDir()
	self := filepath.Join(dir, "cgroup")
	if err := os.WriteFile(self, []byte("0::"+group+"\n"), 0o600); err != nil {
		t.Fatalf("write fake cgroup file: %v", err)
	}
	root := filepath.Join(dir, "root")
	groupDir := filepath.Join(root, filepath.FromSlash(group))
	if err := os.MkdirAll(groupDir, 0o700); err != nil {
		t.Fatalf("make fake cgroup: %v", err)
	}
	events := filepath.Join(groupDir, "memory.events")
	writeMemoryEvents(t, events, oomKills)
	if err := os.WriteFile(filepath.Join(groupDir, "memory.max"), []byte(limit+"\n"), 0o600); err != nil {
		t.Fatalf("write fake memory.max: %v", err)
	}
	return memoryCap{self: self, root: root}, events
}

// writeMemoryEvents writes a memory.events file at path whose oom_kill count is oomKills, as cgroup v2 lays it out.
func writeMemoryEvents(t *testing.T, path, oomKills string) {
	t.Helper()
	body := "low 0\nhigh 0\nmax 4\noom 1\noom_kill " + oomKills + "\noom_group_kill 0\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write fake memory.events: %v", err)
	}
}

// TestHolderCommandLeavesTheScopesMemoryToTheHost checks that a scoped holder's systemd-run argv sets no memory
// property, so the host's drop-in for orrery-hold-*.scope units caps the scope, and that a plain holder's argv carries
// none either.
func TestHolderCommandLeavesTheScopesMemoryToTheHost(t *testing.T) {
	t.Parallel()
	for _, cfg := range []LaunchConfig{
		{Scope: "/run/systemd-run", Session: testSession},
		{Session: testSession},
	} {
		_, argv := holderCommand(cfg, "/bin/orrery", "/state", "orrery-hold-unit")
		for _, arg := range argv {
			if strings.HasPrefix(arg, "Memory") {
				t.Fatalf("holder argv %q (scope %q) carries a memory property", argv, cfg.Scope)
			}
		}
	}
}

func TestMemoryCapReadsTheScopesKillsAndLimit(t *testing.T) {
	t.Parallel()
	mem, _ := fakeMemoryCap(t, fakeScopeGroup, "2", "8589934592")
	kills, ok := mem.kills()
	if !ok || kills != 2 {
		t.Fatalf("kills = %d, %v; want 2, true", kills, ok)
	}
	if got := mem.limit(); got != "8589934592" {
		t.Fatalf("limit = %q, want 8589934592", got)
	}
}

func TestMemoryCapReadsNothingOutsideAHolderScope(t *testing.T) {
	t.Parallel()
	mem, _ := fakeMemoryCap(t, "/user.slice/app.slice/orreryd.service", "2", "max")
	if kills, ok := mem.kills(); ok {
		t.Fatalf("kills = %d, true; want none read outside a holder scope", kills)
	}
	if got := mem.limit(); got != "unknown" {
		t.Fatalf("limit = %q, want unknown", got)
	}
}

// writeParentCgroup writes a fake /proc/<ppid>/cgroup that names group, and returns its path.
func writeParentCgroup(t *testing.T, group string) string {
	t.Helper()
	parent := filepath.Join(t.TempDir(), "parent-cgroup")
	if err := os.WriteFile(parent, []byte("0::"+group+"\n"), 0o600); err != nil {
		t.Fatalf("write fake parent cgroup: %v", err)
	}
	return parent
}

// TestMemoryCapReadsNothingInAScopeItsParentRunsIn proves that a holder inside a scope its parent process runs in reads
// that scope's counts for none of its own: a holder a fake scope launched inherits its caller's scope, and the counts
// of that scope are the caller's.
func TestMemoryCapReadsNothingInAScopeItsParentRunsIn(t *testing.T) {
	t.Parallel()
	mem, _ := fakeMemoryCap(t, fakeScopeGroup, "2", "8589934592")
	mem.parent = writeParentCgroup(t, fakeScopeGroup)
	if kills, ok := mem.kills(); ok {
		t.Fatalf("kills = %d, true; want none read in the scope its parent runs in", kills)
	}
	if got := mem.limit(); got != "unknown" {
		t.Fatalf("limit = %q, want unknown in the scope its parent runs in", got)
	}
}

// TestMemoryCapReadsTheScopeItsParentRunsOutside proves that a holder whose parent runs outside its scope reads the
// scope's counts, as a holder in a scope of its own does.
func TestMemoryCapReadsTheScopeItsParentRunsOutside(t *testing.T) {
	t.Parallel()
	mem, _ := fakeMemoryCap(t, fakeScopeGroup, "2", "8589934592")
	mem.parent = writeParentCgroup(t, "/user.slice/app.slice/orreryd.service")
	kills, ok := mem.kills()
	if !ok || kills != 2 {
		t.Fatalf("kills = %d, %v; want 2, true", kills, ok)
	}
}

func TestMemoryCapReadsNothingWithoutItsFiles(t *testing.T) {
	t.Parallel()
	missing := memoryCap{self: filepath.Join(t.TempDir(), "cgroup"), root: t.TempDir()}
	if _, ok := missing.kills(); ok {
		t.Fatal("kills read with no cgroup file")
	}
	mem, events := fakeMemoryCap(t, fakeScopeGroup, "x", "max")
	if _, ok := mem.kills(); ok {
		t.Fatal("kills read from an oom_kill that is no number")
	}
	if err := os.Remove(events); err != nil {
		t.Fatalf("remove memory.events: %v", err)
	}
	if _, ok := mem.kills(); ok {
		t.Fatal("kills read with no memory.events")
	}
}

func TestHolderRecordsTheKillsOfTheScopesMemoryCap(t *testing.T) {
	t.Parallel()
	cfg := newHolderConfig(t)
	mem, events := fakeMemoryCap(t, fakeScopeGroup, "1", "8589934592")
	cfg.memory = mem
	// The child stands in for the kernel: it raises the scope's count by two, as two kills at the cap would, then ends
	// as a shell whose test process was killed does.
	script := "printf 'oom_kill 3\\n' > \"$1\"; echo partial >&2; exit 137"
	cfg.Child = ChildConfig{Path: shPath(t), Args: []string{"-c", script, "sh", events}, Dir: t.TempDir()}
	run := startHolder(t.Context(), t, cfg)
	if err := run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	want := Exit{
		Reason:      ReasonExited,
		Code:        137,
		Stderr:      "partial\norrery holder: the scope's memory cap (memory.max 8589934592) killed 2 processes",
		StderrBytes: int64(len("partial\n")),
		MemoryKills: 2,
	}
	if got := readExitFile(t, cfg.Dir); !reflect.DeepEqual(got, want) {
		t.Errorf("exit file = %+v, want %+v", got, want)
	}
	if !reflect.DeepEqual(run.exit, want) {
		t.Errorf("Run's exit = %+v, want %+v", run.exit, want)
	}
}

func TestHolderRecordsNoKillsWhenTheCountHolds(t *testing.T) {
	t.Parallel()
	cfg := newHolderConfig(t)
	cfg.memory, _ = fakeMemoryCap(t, fakeScopeGroup, "1", "8589934592")
	cfg.Child = ChildConfig{Path: shPath(t), Args: []string{"-c", "echo err >&2; exit 3"}, Dir: t.TempDir()}
	run := startHolder(t.Context(), t, cfg)
	if err := run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	want := Exit{Reason: ReasonExited, Code: 3, Stderr: "err\n", StderrBytes: int64(len("err\n"))}
	if !reflect.DeepEqual(run.exit, want) {
		t.Errorf("Run's exit = %+v, want %+v", run.exit, want)
	}
}

func TestMemoryCapLineNamesOneProcess(t *testing.T) {
	t.Parallel()
	want := "orrery holder: the scope's memory cap (memory.max max) killed 1 process"
	if got := memoryCapLine(1, "max"); got != want {
		t.Fatalf("line = %q, want %q", got, want)
	}
}
