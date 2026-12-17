package hostexec

import (
	"context"
	"fmt"
	"io/fs"

	"github.com/joshsymonds/orrery/internal/startctx"
)

// passKey is the context key WithPass marks a context with, and OffPass and LeavePass unmark it with.
type passKey struct{}

// WithPass returns ctx marked as the interpreter pass's. GuardPass reports a Host call whose ctx is marked this way.
func WithPass(ctx context.Context) context.Context {
	return context.WithValue(ctx, passKey{}, true)
}

// InPass reports whether ctx is marked as the pass's: WithPass marked it, and neither OffPass nor LeavePass unmarks it.
func InPass(ctx context.Context) bool {
	in, ok := ctx.Value(passKey{}).(bool)
	return ok && in
}

// OffPass returns a context that is not marked as the pass's, is not marked as orreryd's start (startctx.Leave), and is
// not canceled when ctx is. It keeps ctx's values, so a drive that outlives the pass keeps what it was started with,
// but ends on its own and not when the pass ends. A drive a start's pass starts waits for its host as it does outside
// the start, so it is not Starting.
func OffPass(ctx context.Context) context.Context {
	return startctx.Leave(context.WithValue(context.WithoutCancel(ctx), passKey{}, false))
}

// LeavePass returns a context that is not marked as the pass's, keeps ctx's values, and is canceled when ctx is. A turn
// the pass starts runs on it: its work is not the pass's, and it ends when the pass's context does, so a turn whose
// context ends is left running for the next start.
func LeavePass(ctx context.Context) context.Context {
	return context.WithValue(ctx, passKey{}, false)
}

// GuardPass returns a Hosts that resolves each name as hosts does, and returns each Host wrapped. Every method of a
// wrapped Host calls report with the host's name and the method's name when its ctx is InPass, and then delegates. A
// method that takes no ctx delegates without reporting. report must not be nil. An error a delegated method returns is
// wrapped with the host's name and the method's name, and errors.Is and errors.As still reach its cause.
func GuardPass(hosts Hosts, report func(host, op string)) Hosts {
	return guardedHosts{hosts: hosts, report: report}
}

// guardedHosts is the Hosts GuardPass returns.
type guardedHosts struct {
	hosts  Hosts
	report func(host, op string)
}

// Compile-time check that guardedHosts is a Hosts.
var _ Hosts = guardedHosts{}

// Host returns the wrapped Host that hosts resolves name to. A name hosts cannot resolve fails with hosts's error,
// wrapped. The wrapped Host is a Killer if the host is.
func (g guardedHosts) Host(name string) (Host, error) {
	host, err := g.hosts.Host(name)
	if err != nil {
		return nil, fmt.Errorf("resolve host %s: %w", name, err)
	}
	guarded := guardedHost{name: name, host: host, report: g.report}
	if killer, ok := host.(Killer); ok {
		return guardedKiller{guardedHost: guarded, killer: killer}, nil
	}
	return guarded, nil
}

// guardedHost is a Host whose methods report a call made in the pass before they delegate to host.
type guardedHost struct {
	name   string
	host   Host
	report func(host, op string)
}

// Compile-time check that guardedHost is a Host.
var _ Host = guardedHost{}

// guardedKiller is the guardedHost of a host that is a Killer. It is a Killer too: its Kill reports the call and then
// delegates it, as each of the Host's methods does. guardedHosts.Host wraps a host in it only when the host is a Killer.
type guardedKiller struct {
	guardedHost
	killer Killer
}

// Compile-time check that guardedKiller is a Killer, and a Host.
var (
	_ Killer = guardedKiller{}
	_ Host   = guardedKiller{}
)

// Kill reports Kill when ctx is the pass's, then ends the holder on the host.
func (g guardedKiller) Kill(ctx context.Context, dir string) error {
	g.note(ctx, "Kill")
	return g.wrap("Kill", g.killer.Kill(ctx, dir))
}

// note reports op for this host when ctx is the pass's.
func (g guardedHost) note(ctx context.Context, op string) {
	if InPass(ctx) {
		g.report(g.name, op)
	}
}

// wrap annotates err, which the host's method op returned, with the host's name and op. A nil err stays nil.
func (g guardedHost) wrap(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("host %s: %s: %w", g.name, op, err)
}

// Git reports Git when ctx is the pass's, then runs it on the host.
func (g guardedHost) Git(ctx context.Context, call GitCall) ([]byte, error) {
	g.note(ctx, "Git")
	out, err := g.host.Git(ctx, call)
	return out, g.wrap("Git", err)
}

// Command reports Command when ctx is the pass's, then runs it on the host.
func (g guardedHost) Command(ctx context.Context, call CommandCall) ([]byte, error) {
	g.note(ctx, "Command")
	out, err := g.host.Command(ctx, call)
	return out, g.wrap("Command", err)
}

// ReadFile reports ReadFile when ctx is the pass's, then delegates to the host.
func (g guardedHost) ReadFile(ctx context.Context, path string) ([]byte, error) {
	g.note(ctx, "ReadFile")
	data, err := g.host.ReadFile(ctx, path)
	return data, g.wrap("ReadFile", err)
}

// ReadRooted reports ReadRooted when ctx is the pass's, then delegates to the host.
func (g guardedHost) ReadRooted(ctx context.Context, root, name string) ([]byte, error) {
	g.note(ctx, "ReadRooted")
	data, err := g.host.ReadRooted(ctx, root, name)
	return data, g.wrap("ReadRooted", err)
}

// ReadRootedChunk reports ReadRootedChunk when ctx is the pass's, then delegates to the host.
func (g guardedHost) ReadRootedChunk(ctx context.Context, root, name string, offset, size int64) ([]byte, error) {
	g.note(ctx, "ReadRootedChunk")
	data, err := g.host.ReadRootedChunk(ctx, root, name, offset, size)
	return data, g.wrap("ReadRootedChunk", err)
}

// Stat reports Stat when ctx is the pass's, then delegates to the host.
func (g guardedHost) Stat(ctx context.Context, path string) (fs.FileInfo, error) {
	g.note(ctx, "Stat")
	info, err := g.host.Stat(ctx, path)
	return info, g.wrap("Stat", err)
}

// Lstat reports Lstat when ctx is the pass's, then delegates to the host.
func (g guardedHost) Lstat(ctx context.Context, path string) (fs.FileInfo, error) {
	g.note(ctx, "Lstat")
	info, err := g.host.Lstat(ctx, path)
	return info, g.wrap("Lstat", err)
}

// ReadDir reports ReadDir when ctx is the pass's, then delegates to the host.
func (g guardedHost) ReadDir(ctx context.Context, path string) ([]fs.DirEntry, error) {
	g.note(ctx, "ReadDir")
	entries, err := g.host.ReadDir(ctx, path)
	return entries, g.wrap("ReadDir", err)
}

// WriteFile reports WriteFile when ctx is the pass's, then delegates to the host.
func (g guardedHost) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	g.note(ctx, "WriteFile")
	return g.wrap("WriteFile", g.host.WriteFile(ctx, path, data, perm))
}

// Symlink reports Symlink when ctx is the pass's, then delegates to the host.
func (g guardedHost) Symlink(ctx context.Context, target, link string) error {
	g.note(ctx, "Symlink")
	return g.wrap("Symlink", g.host.Symlink(ctx, target, link))
}

// MkdirTemp reports MkdirTemp when ctx is the pass's, then delegates to the host.
func (g guardedHost) MkdirTemp(ctx context.Context, dir, pattern string) (string, error) {
	g.note(ctx, "MkdirTemp")
	made, err := g.host.MkdirTemp(ctx, dir, pattern)
	return made, g.wrap("MkdirTemp", err)
}

// MkdirAll reports MkdirAll when ctx is the pass's, then delegates to the host.
func (g guardedHost) MkdirAll(ctx context.Context, path string, perm fs.FileMode) error {
	g.note(ctx, "MkdirAll")
	return g.wrap("MkdirAll", g.host.MkdirAll(ctx, path, perm))
}

// Remove reports Remove when ctx is the pass's, then delegates to the host.
func (g guardedHost) Remove(ctx context.Context, path string) error {
	g.note(ctx, "Remove")
	return g.wrap("Remove", g.host.Remove(ctx, path))
}

// RemoveAll reports RemoveAll when ctx is the pass's, then delegates to the host.
func (g guardedHost) RemoveAll(ctx context.Context, path string) error {
	g.note(ctx, "RemoveAll")
	return g.wrap("RemoveAll", g.host.RemoveAll(ctx, path))
}

// EvalSymlinks reports EvalSymlinks when ctx is the pass's, then delegates to the host.
func (g guardedHost) EvalSymlinks(ctx context.Context, path string) (string, error) {
	g.note(ctx, "EvalSymlinks")
	resolved, err := g.host.EvalSymlinks(ctx, path)
	return resolved, g.wrap("EvalSymlinks", err)
}

// SessionDir delegates to the host. It takes no ctx, so it reports nothing.
func (g guardedHost) SessionDir(holders, session string) (string, error) {
	dir, err := g.host.SessionDir(holders, session)
	return dir, g.wrap("SessionDir", err)
}

// Launch reports Launch when ctx is the pass's, then delegates to the host.
func (g guardedHost) Launch(ctx context.Context, cfg Launch) (Held, error) {
	g.note(ctx, "Launch")
	held, err := g.host.Launch(ctx, cfg)
	return held, g.wrap("Launch", err)
}

// Reattach reports Reattach when ctx is the pass's, then delegates to the host.
func (g guardedHost) Reattach(ctx context.Context, dir, scope string) (Held, error) {
	g.note(ctx, "Reattach")
	held, err := g.host.Reattach(ctx, dir, scope)
	return held, g.wrap("Reattach", err)
}

// Stop reports Stop when ctx is the pass's, then delegates to the host.
func (g guardedHost) Stop(ctx context.Context, dir string) error {
	g.note(ctx, "Stop")
	return g.wrap("Stop", g.host.Stop(ctx, dir))
}

// Clear reports Clear when ctx is the pass's, then delegates to the host.
func (g guardedHost) Clear(ctx context.Context, dir string) error {
	g.note(ctx, "Clear")
	return g.wrap("Clear", g.host.Clear(ctx, dir))
}

// ExitRecord delegates to the host. It takes no ctx, so it reports nothing.
func (g guardedHost) ExitRecord(dir string) (Exit, bool) {
	return g.host.ExitRecord(dir)
}

// KillLeftovers delegates to the host. It takes no ctx, so it reports nothing.
func (g guardedHost) KillLeftovers(dir string) error {
	return g.wrap("KillLeftovers", g.host.KillLeftovers(dir))
}

// KillLeftoversContext preserves the grant owner's cleanup lifetime.
func (g guardedHost) KillLeftoversContext(ctx context.Context, dir string) error {
	g.note(ctx, "KillLeftovers")
	return g.wrap("KillLeftovers", FinishGroup(ctx, g.host, dir))
}

// ReadRootedBatch preserves the optional transfer capability across the pass guard.
func (g guardedHost) ReadRootedBatch(ctx context.Context, root string, files []RootedFile) ([][]byte, error) {
	reader, ok := g.host.(RootedBatchReader)
	if !ok {
		return nil, nil
	}
	g.note(ctx, "ReadRootedBatch")
	data, err := reader.ReadRootedBatch(ctx, root, files)
	return data, g.wrap("ReadRootedBatch", err)
}
