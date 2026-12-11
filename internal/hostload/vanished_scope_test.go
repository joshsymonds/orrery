package hostload

import (
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

// scopeFailingFS is a host filesystem whose open of the file failing fails with err, as a scope that ends between the
// listing of its slice and the read of its memory.current does. Every other file reads from files.
type scopeFailingFS struct {
	files   fstest.MapFS
	failing string
	err     error
}

func (f scopeFailingFS) Open(name string) (fs.File, error) {
	if name == f.failing {
		return nil, &fs.PathError{Op: "open", Path: name, Err: f.err}
	}
	return f.files.Open(name)
}

// vanishedScopeFiles returns the files of a host whose gate slice lists two scopes, run-u11.scope and run-u12.scope,
// with memory.current of 402653184 and 100663296 bytes.
func vanishedScopeFiles() fstest.MapFS {
	return fstest.MapFS{
		"proc/meminfo":                              {Data: []byte(meminfo(1000, 250))},
		testSlice + "/cpu.stat":                     {Data: []byte("usage_usec 987654\n")},
		testSlice + "/memory.current":               {Data: []byte("502706176\n")},
		testSlice + "/run-u11.scope/memory.current": {Data: []byte("402653184\n")},
		testSlice + "/run-u11.scope/cgroup.procs":   {Data: []byte("")},
		testSlice + "/run-u12.scope/memory.current": {Data: []byte("100663296\n")},
		testSlice + "/run-u12.scope/cgroup.procs":   {Data: []byte("")},
	}
}

func TestReadStateSkipsVanishedScope(t *testing.T) {
	t.Parallel()
	fsys := scopeFailingFS{
		files:   vanishedScopeFiles(),
		failing: testSlice + "/run-u11.scope/memory.current",
		err:     fs.ErrNotExist,
	}
	got, err := ReadState(fsys, testSlice, 4)
	if err != nil {
		t.Fatalf("ReadState with a scope that vanished: %v", err)
	}
	want := map[string]uint64{"run-u12.scope": 100663296}
	if !reflect.DeepEqual(got.Scopes, want) {
		t.Fatalf("ReadState Scopes = %v, want %v", got.Scopes, want)
	}
}

func TestReadStateVanishedScopeOtherErrorFails(t *testing.T) {
	t.Parallel()
	fsys := scopeFailingFS{
		files:   vanishedScopeFiles(),
		failing: testSlice + "/run-u11.scope/memory.current",
		err:     fs.ErrPermission,
	}
	_, err := ReadState(fsys, testSlice, 4)
	if err == nil {
		t.Fatal("ReadState succeeded with a scope whose memory.current is unreadable, want an error")
	}
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("ReadState error = %v, want it to wrap %v", err, fs.ErrPermission)
	}
	if !strings.Contains(err.Error(), "run-u11.scope/memory.current") {
		t.Fatalf("ReadState error = %q, want it to name the scope's memory.current", err)
	}
}
