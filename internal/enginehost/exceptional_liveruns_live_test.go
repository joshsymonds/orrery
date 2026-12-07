package enginehost

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// liveFakeHost is the Host a registered gate's holder directory is read on in these tests. It serves the files it holds
// and fails any other read as a missing file, as a holder with no live file reads.
type liveFakeHost struct {
	hostexec.Host
	files map[string][]byte
}

// ReadFile returns the file at path, or a not-exist error when the host holds no file there.
func (h liveFakeHost) ReadFile(_ context.Context, path string) ([]byte, error) {
	data, ok := h.files[path]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	}
	return data, nil
}

// liveRegister registers entry in live for the rest of the test and returns the func that unregisters it. The watch it
// starts never ticks, since these tests read Live and not the watch.
func liveRegister(t *testing.T, live *LiveRuns, entry liveRunEntry) func() {
	t.Helper()
	never := func(time.Duration) <-chan time.Time { return nil }
	unregister := live.register(t.Context(), entry, never, slog.New(slog.DiscardHandler))
	t.Cleanup(unregister)
	return unregister
}

// TestExceptionalRunWakesLiveOutputOfRunningGate registers a gate whose holder directory holds a live file. Live returns
// the registered run with its newest output, its stdout tail then its stderr tail under their headers, and its key lines,
// and with the machine and host and directory it was registered with.
func TestExceptionalRunWakesLiveOutputOfRunningGate(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("holders", "grant-1")
	data, err := json.Marshal(holder.LiveOutput{
		Stdout:   "building app\nrunning TestA",
		Stderr:   "warning: slow",
		KeyLines: []string{"=== RUN TestA", "--- FAIL: TestA"},
		At:       liveRunsNow(),
	})
	if err != nil {
		t.Fatalf("encode live output: %v", err)
	}
	host := liveFakeHost{files: map[string][]byte{filepath.Join(dir, holder.LiveFileName): data}}
	live := NewLiveRuns(func(string, string) {})
	liveRegister(t, live, liveRunEntry{
		LiveRun: LiveRun{Grant: "grant-1", Host: "host-1", Dir: dir, Machine: "box-1"},
		exec:    host,
	})

	got, ok := live.Live(t.Context(), "grant-1")
	if !ok {
		t.Fatal("Live(grant-1) = not live, want the registered gate live")
	}
	want := LiveRun{
		Grant:    "grant-1",
		Host:     "host-1",
		Dir:      dir,
		Machine:  "box-1",
		Newest:   "stdout:\nbuilding app\nrunning TestA\nstderr:\nwarning: slow",
		KeyLines: []string{"=== RUN TestA", "--- FAIL: TestA"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Live(grant-1) = %+v, want %+v", got, want)
	}
}

// TestExceptionalRunWakesLiveOutputMissingFileIsLiveWithoutOutput registers a gate whose holder directory holds no live
// file, as a gate before its first write or a holder from an older build has none. The gate is live with no newest
// output and no key lines, and its registration is still returned.
func TestExceptionalRunWakesLiveOutputMissingFileIsLiveWithoutOutput(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("holders", "grant-2")
	live := NewLiveRuns(func(string, string) {})
	liveRegister(t, live, liveRunEntry{
		LiveRun: LiveRun{Grant: "grant-2", Host: "host-2", Dir: dir},
		exec:    liveFakeHost{},
	})

	got, ok := live.Live(t.Context(), "grant-2")
	if !ok {
		t.Fatal("Live(grant-2) = not live, want a registered gate with no live file live")
	}
	want := LiveRun{Grant: "grant-2", Host: "host-2", Dir: dir}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Live(grant-2) = %+v, want %+v with no output", got, want)
	}
}

// TestExceptionalRunWakesLiveOutputUnparsedFileIsLiveWithoutOutput registers a gate whose live file does not parse. The
// read error is logged, and the gate is live with no output, as a missing file reads.
func TestExceptionalRunWakesLiveOutputUnparsedFileIsLiveWithoutOutput(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("holders", "grant-3")
	host := liveFakeHost{files: map[string][]byte{filepath.Join(dir, holder.LiveFileName): []byte("not json")}}
	live := NewLiveRuns(func(string, string) {})
	liveRegister(t, live, liveRunEntry{
		LiveRun: LiveRun{Grant: "grant-3", Host: "host-3", Dir: dir},
		exec:    host,
	})

	got, ok := live.Live(t.Context(), "grant-3")
	if !ok {
		t.Fatal("Live(grant-3) = not live, want a registered gate whose live file does not parse live")
	}
	want := LiveRun{Grant: "grant-3", Host: "host-3", Dir: dir}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Live(grant-3) = %+v, want %+v with no output", got, want)
	}
}

// TestExceptionalRunWakesLiveOutputUnknownGrantNotLive registers one gate and asks for another grant, which is not live,
// and for the registered grant, which is. Once the registered gate is unregistered it is not live either.
func TestExceptionalRunWakesLiveOutputUnknownGrantNotLive(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("holders", "grant-4")
	live := NewLiveRuns(func(string, string) {})
	unregister := liveRegister(t, live, liveRunEntry{
		LiveRun: LiveRun{Grant: "grant-4", Host: "host-4", Dir: dir},
		exec:    liveFakeHost{},
	})

	if got, ok := live.Live(t.Context(), "grant-unknown"); ok {
		t.Fatalf("Live(grant-unknown) = %+v, live, want not live for a grant no gate registered", got)
	}
	if _, ok := live.Live(t.Context(), "grant-4"); !ok {
		t.Fatal("Live(grant-4) = not live, want the registered gate live")
	}
	unregister()
	if got, ok := live.Live(t.Context(), "grant-4"); ok {
		t.Fatalf("Live(grant-4) after unregister = %+v, live, want not live", got)
	}
}
