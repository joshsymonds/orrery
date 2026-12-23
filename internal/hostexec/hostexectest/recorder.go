// Package hostexectest provides test doubles for hostexec.Host.
package hostexectest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"sync"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// Call is one call a Recorder received.
type Call struct {
	// Op is the name of the method the call was made to.
	Op string
	// Path is the git Dir of a Git call, or the file path of a file call. ReadRooted's is root joined with name,
	// Symlink's is the link it creates, and Rename's is the path renamed to.
	Path string
	// Args are the git arguments of a Git call. They are nil for every other call.
	Args []string
}

// Recorder is a hostexec.Host that records each call before it delegates the call to its base Host. An error the base
// Host returns is wrapped with the name of the method it came from, and still matches under errors.Is and errors.As.
type Recorder struct {
	base hostexec.Host

	// mu guards calls.
	mu    sync.Mutex
	calls []Call
}

// linker is what hostexec.Local has beside a Host: the symbolic link and the rename a session's setup makes.
type linker interface {
	Symlink(ctx context.Context, target, link string) error
	Rename(ctx context.Context, from, to string) error
}

// Compile-time check that *Recorder is a Host.
var _ hostexec.Host = (*Recorder)(nil)

// NewRecorder returns a Recorder that records the calls made to it and delegates them to base.
func NewRecorder(base hostexec.Host) *Recorder {
	return &Recorder{base: base}
}

// Calls returns a copy of the calls recorded so far, in the order they were made.
func (r *Recorder) Calls() []Call {
	r.mu.Lock()
	defer r.mu.Unlock()
	calls := make([]Call, len(r.calls))
	for i, call := range r.calls {
		call.Args = slices.Clone(call.Args)
		calls[i] = call
	}
	return calls
}

// record appends call to the calls recorded so far. It keeps its own copy of call's arguments.
func (r *Recorder) record(call Call) {
	r.mu.Lock()
	defer r.mu.Unlock()
	call.Args = slices.Clone(call.Args)
	r.calls = append(r.calls, call)
}

// failure names err, which the base Host returned from the method op, with that method. It returns nil when err is nil.
func failure(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("hostexectest: %s: %w", op, err)
}

// Git records the call and delegates it to the base Host.
func (r *Recorder) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	r.record(Call{Op: "Git", Path: call.Dir, Args: call.Args})
	out, err := r.base.Git(ctx, call)
	return out, failure("Git", err)
}

// ReadFile records the call and delegates it to the base Host.
func (r *Recorder) ReadFile(ctx context.Context, path string) ([]byte, error) {
	r.record(Call{Op: "ReadFile", Path: path})
	data, err := r.base.ReadFile(ctx, path)
	return data, failure("ReadFile", err)
}

// ReadRooted records the call and delegates it to the base Host.
func (r *Recorder) ReadRooted(ctx context.Context, root, name string) ([]byte, error) {
	r.record(Call{Op: "ReadRooted", Path: filepath.Join(root, name)})
	data, err := r.base.ReadRooted(ctx, root, name)
	return data, failure("ReadRooted", err)
}

// Stat records the call and delegates it to the base Host.
func (r *Recorder) Stat(ctx context.Context, path string) (fs.FileInfo, error) {
	r.record(Call{Op: "Stat", Path: path})
	info, err := r.base.Stat(ctx, path)
	return info, failure("Stat", err)
}

// Lstat records the call and delegates it to the base Host.
func (r *Recorder) Lstat(ctx context.Context, path string) (fs.FileInfo, error) {
	r.record(Call{Op: "Lstat", Path: path})
	info, err := r.base.Lstat(ctx, path)
	return info, failure("Lstat", err)
}

// ReadDir records the call and delegates it to the base Host.
func (r *Recorder) ReadDir(ctx context.Context, path string) ([]fs.DirEntry, error) {
	r.record(Call{Op: "ReadDir", Path: path})
	entries, err := r.base.ReadDir(ctx, path)
	return entries, failure("ReadDir", err)
}

// WriteFile records the call and delegates it to the base Host.
func (r *Recorder) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	r.record(Call{Op: "WriteFile", Path: path})
	return failure("WriteFile", r.base.WriteFile(ctx, path, data, perm))
}

// MkdirAll records the call and delegates it to the base Host.
func (r *Recorder) MkdirAll(ctx context.Context, path string, perm fs.FileMode) error {
	r.record(Call{Op: "MkdirAll", Path: path})
	return failure("MkdirAll", r.base.MkdirAll(ctx, path, perm))
}

// Symlink records the call and delegates it to the base Host, which must have a Symlink, as hostexec.Local does.
func (r *Recorder) Symlink(ctx context.Context, target, link string) error {
	r.record(Call{Op: "Symlink", Path: link})
	base, ok := r.base.(linker)
	if !ok {
		return failure("Symlink", errors.New("the base Host has no Symlink"))
	}
	return failure("Symlink", base.Symlink(ctx, target, link))
}

// Rename records the call and delegates it to the base Host, which must have a Rename, as hostexec.Local does.
func (r *Recorder) Rename(ctx context.Context, from, to string) error {
	r.record(Call{Op: "Rename", Path: to})
	base, ok := r.base.(linker)
	if !ok {
		return failure("Rename", errors.New("the base Host has no Rename"))
	}
	return failure("Rename", base.Rename(ctx, from, to))
}

// RemoveAll records the call and delegates it to the base Host.
func (r *Recorder) RemoveAll(ctx context.Context, path string) error {
	r.record(Call{Op: "RemoveAll", Path: path})
	return failure("RemoveAll", r.base.RemoveAll(ctx, path))
}

// EvalSymlinks records the call and delegates it to the base Host.
func (r *Recorder) EvalSymlinks(ctx context.Context, path string) (string, error) {
	r.record(Call{Op: "EvalSymlinks", Path: path})
	resolved, err := r.base.EvalSymlinks(ctx, path)
	return resolved, failure("EvalSymlinks", err)
}
