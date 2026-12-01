package holder

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// fakeCostScope returns a memoryCap whose fake /proc/self/cgroup names the holder scope fakeScopeGroup, and the directory
// of that scope under a fake cgroup root. The test writes the scope's files into the directory it returns.
func fakeCostScope(t *testing.T) (memoryCap, string) {
	t.Helper()
	dir := t.TempDir()
	self := filepath.Join(dir, "cgroup")
	if err := os.WriteFile(self, []byte("0::"+fakeScopeGroup+"\n"), 0o600); err != nil {
		t.Fatalf("write fake cgroup file: %v", err)
	}
	root := filepath.Join(dir, "root")
	scope := filepath.Join(root, filepath.FromSlash(fakeScopeGroup))
	if err := os.MkdirAll(scope, 0o700); err != nil {
		t.Fatalf("make fake scope: %v", err)
	}
	return memoryCap{self: self, root: root}, scope
}

// writeScopeFile writes body to the file name in the scope directory dir.
func writeScopeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatalf("write fake %s: %v", name, err)
	}
}

// costHolderConfig returns the Config of a holder test whose child is sh run with args, under the memory cap mem. The
// holder's clock is a fake the test never advances, so no timer of the holder fires: the gate limit is never reached and
// the directory check never runs. A positive gateLimit makes the child a gate.
func costHolderConfig(t *testing.T, mem memoryCap, gateLimit time.Duration, args ...string) Config {
	t.Helper()
	cfg := newHolderConfig(t)
	cfg.Clock = newFakeClock()
	cfg.memory = mem
	cfg.Child = ChildConfig{Path: shPath(t), Args: args, Dir: t.TempDir(), GateLimit: gateLimit}
	return cfg
}

func TestGateCostKeptReadsBothFilesAsTheChildEnds(t *testing.T) {
	t.Parallel()
	mem, scope := fakeCostScope(t)
	cpuStat := filepath.Join(scope, "cpu.stat")
	peak := filepath.Join(scope, "memory.peak")
	writeScopeFile(t, scope, "cpu.stat", "usage_usec 1\n")
	writeScopeFile(t, scope, "memory.peak", "1\n")
	// The child stands in for the kernel: it raises the scope's cpu.stat and memory.peak before it ends, so the values
	// the holder reads are the ones the scope holds when the child ends, not when it started.
	script := "printf 'usage_usec 4200\\n' > \"$1\"; printf '8388608\\n' > \"$2\"; exit 0"
	cfg := costHolderConfig(t, mem, gateTestLimit, "-c", script, "sh", cpuStat, peak)
	run := startHolder(t.Context(), t, cfg)
	if err := run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	want := &GateCost{CPUUsec: 4200, PeakBytes: 8388608}
	if !reflect.DeepEqual(run.exit.Cost, want) || run.exit.CostUnread != "" {
		t.Errorf("Run's exit cost = %+v, unread %q; want %+v, unread none", run.exit.Cost, run.exit.CostUnread, want)
	}
	if got := readExitFile(t, cfg.Dir); !reflect.DeepEqual(got.Cost, want) || got.CostUnread != "" {
		t.Errorf("exit file cost = %+v, unread %q; want %+v, unread none", got.Cost, got.CostUnread, want)
	}
}

func TestGateCostKeptRecordsUnreadWhenPeakIsMissing(t *testing.T) {
	t.Parallel()
	mem, scope := fakeCostScope(t)
	writeScopeFile(t, scope, "cpu.stat", "usage_usec 4200\nuser_usec 3000\n")
	cfg := costHolderConfig(t, mem, gateTestLimit, "-c", "exit 0")
	run := startHolder(t.Context(), t, cfg)
	if err := run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if run.exit.Cost != nil || run.exit.CostUnread != "memory.peak missing or malformed" {
		t.Errorf("Run's exit cost = %+v, unread %q; want no cost, unread %q",
			run.exit.Cost, run.exit.CostUnread, "memory.peak missing or malformed")
	}
}

func TestGateCostKeptRecordsUnreadWhenAFileIsMissingOrMalformed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name:  "cpu.stat missing",
			files: map[string]string{"memory.peak": "8388608\n"},
			want:  "cpu.stat missing or malformed",
		},
		{
			name:  "cpu.stat without usage_usec",
			files: map[string]string{"cpu.stat": "user_usec 3000\n", "memory.peak": "8388608\n"},
			want:  "cpu.stat missing or malformed",
		},
		{
			name:  "memory.peak not a count",
			files: map[string]string{"cpu.stat": "usage_usec 4200\n", "memory.peak": "lots\n"},
			want:  "memory.peak missing or malformed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mem, scope := fakeCostScope(t)
			for name, body := range tc.files {
				writeScopeFile(t, scope, name, body)
			}
			cfg := costHolderConfig(t, mem, gateTestLimit, "-c", "exit 0")
			run := startHolder(t.Context(), t, cfg)
			if err := run.wait(t); err != nil {
				t.Fatalf("Run = %v, want nil", err)
			}
			if run.exit.Cost != nil || run.exit.CostUnread != tc.want {
				t.Errorf("Run's exit cost = %+v, unread %q; want no cost, unread %q",
					run.exit.Cost, run.exit.CostUnread, tc.want)
			}
		})
	}
}

func TestGateCostKeptRecordsUnreadWhenTheHolderHasNoScope(t *testing.T) {
	t.Parallel()
	noScope := memoryCap{self: filepath.Join(t.TempDir(), "no-cgroup"), root: t.TempDir()}
	cfg := costHolderConfig(t, noScope, gateTestLimit, "-c", "exit 0")
	run := startHolder(t.Context(), t, cfg)
	if err := run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if run.exit.Cost != nil || run.exit.CostUnread != "no holder scope" {
		t.Errorf("Run's exit cost = %+v, unread %q; want no cost, unread %q",
			run.exit.Cost, run.exit.CostUnread, "no holder scope")
	}
}

func TestGateCostKeptRecordsNoCostForAHolderWithNoGateLimit(t *testing.T) {
	t.Parallel()
	mem, scope := fakeCostScope(t)
	writeScopeFile(t, scope, "cpu.stat", "usage_usec 4200\n")
	writeScopeFile(t, scope, "memory.peak", "8388608\n")
	cfg := costHolderConfig(t, mem, 0, "-c", "exit 0")
	run := startHolder(t.Context(), t, cfg)
	if err := run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if run.exit.Cost != nil || run.exit.CostUnread != "" {
		t.Errorf("Run's exit cost = %+v, unread %q; want neither for a holder with no gate limit",
			run.exit.Cost, run.exit.CostUnread)
	}
}
