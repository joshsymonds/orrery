package fleethost_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/holdertest"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// TestMain points git at no global or system config for the whole package, so the owner's git config never applies to the
// repositories the tests make. It then runs the tests under holdertest.Main, which builds orrery for the holders they launch.
func TestMain(m *testing.M) {
	for _, kv := range [][2]string{{"GIT_CONFIG_GLOBAL", "/dev/null"}, {"GIT_CONFIG_NOSYSTEM", "1"}} {
		if err := os.Setenv(kv[0], kv[1]); err != nil {
			fmt.Fprintf(os.Stderr, "set %s: %v\n", kv[0], err)
			os.Exit(1)
		}
	}
	os.Exit(holdertest.Main(m))
}

// testClock is the clock of the Hosts in these tests. The only wait a Host makes on it is a host op's bound, which no call of these
// tests reaches, so After returns a channel that never fires and no call times out.
type testClock struct{}

// After returns a channel that never fires.
func (testClock) After(time.Duration) <-chan time.Time {
	return make(chan time.Time)
}

// localKeeper is the Keeper of a host whose work runs on this machine. It answers each Work from a hostexec.Local, as the
// host's agent answers the same op.
type localKeeper struct {
	local *hostexec.Local
}

// Compile-time check that *localKeeper is a fleethost.Keeper.
var _ fleethost.Keeper = (*localKeeper)(nil)

// CallHost answers work from the local machine, as the host's agent does.
func (k *localKeeper) CallHost(ctx context.Context, _ string, work *fleetv1.Work) (*fleetv1.Result, error) {
	switch kind := work.GetKind().(type) {
	case *fleetv1.Work_Git:
		return k.git(ctx, kind.Git.GetGit()), nil
	case *fleetv1.Work_File:
		return k.file(ctx, kind.File.GetFile()), nil
	}
	return &fleetv1.Result{Detail: "fake host: unknown work"}, nil
}

// Ready reports the host ready, with a channel that never closes.
func (*localKeeper) Ready(string) (bool, <-chan struct{}) {
	return true, make(chan struct{})
}

// Reach reports the host reachable, with a channel that never closes.
func (*localKeeper) Reach(string) (bool, <-chan struct{}) {
	return true, make(chan struct{})
}

// Heard returns the zero time, since the fake host is never heard from.
func (*localKeeper) Heard(string) time.Time {
	return time.Time{}
}

// Heartbeat has no heartbeat to return, since the fake host sends none.
func (*localKeeper) Heartbeat(context.Context, string) (*fleetv1.Heartbeat, time.Time, error) {
	return nil, time.Time{}, errors.New("fake host: no heartbeat")
}

// Health has no health message to return, since the fake host sends none.
func (*localKeeper) Health(context.Context, string) (*fleetv1.Health, time.Time, error) {
	return &fleetv1.Health{}, time.Time{}, nil
}

// Follow refuses the call, since the fake host runs no follow.
func (*localKeeper) Follow(context.Context, string, *fleetv1.Work) (string, error) {
	return "", errors.New("local keeper: no follow")
}

// Feed returns a FollowFeed with no pushes, since the fake host runs no follow.
func (*localKeeper) Feed(string, string, int64) fleethost.FollowFeed {
	return refusedFeed{}
}

// Cursor refuses the call, since the fake host runs no follow.
func (*localKeeper) Cursor(context.Context, string, *fleetv1.Cursor) error {
	return errors.New("local keeper: no follow")
}

// git answers a git Work with the run's result: a run that ended, with its exit code, is ok, and a run that could not start
// says so in the answer and names its error in the Detail.
func (k *localKeeper) git(ctx context.Context, spec *fleetv1.GitSpec) *fleetv1.Result {
	out, err := k.local.Git(ctx, hostexec.GitCall{
		Dir:       spec.GetDir(),
		Args:      spec.GetArgs(),
		Env:       spec.GetEnv(),
		Stdin:     spec.GetStdin(),
		Remote:    spec.GetRemote(),
		WaitDelay: time.Duration(spec.GetWaitDelay()),
	})
	var gitErr *hostexec.GitError
	switch {
	case err == nil:
		return runResult(
			&fleetv1.Result{Answer: &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{Started: true, Stdout: out}}},
		)
	case errors.As(err, &gitErr):
		return runResult(&fleetv1.Result{Answer: &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{
			Started: true, ExitCode: int64(gitErr.ExitCode), Stdout: gitErr.Stdout, Stderr: gitErr.Stderr,
		}}})
	}
	return runResult(&fleetv1.Result{Detail: err.Error(), Answer: &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{}}})
}

// runResult returns res as the answer of a run, which is ok: the run answered, whether or not the program ran.
func runResult(res *fleetv1.Result) *fleetv1.Result {
	res.Ok = true
	return res
}

// file answers a file Work with the method its operation names. An fs error of a kind a FileErrno names is answered in
// the Error, and any other error fails the Work.
func (k *localKeeper) file(ctx context.Context, spec *fleetv1.FileSpec) *fleetv1.Result {
	answer, err := k.fileAnswer(ctx, spec)
	if err != nil {
		errno := errnoOf(err)
		if errno == fleetv1.FileErrno_FILE_ERRNO_UNSPECIFIED {
			return &fleetv1.Result{Detail: err.Error()}
		}
		return &fleetv1.Result{Ok: true, Answer: &fleetv1.Result_File{File: &fleetv1.FileAnswer{Error: errno}}}
	}
	return &fleetv1.Result{Ok: true, Answer: &fleetv1.Result_File{File: answer}}
}

// fileAnswer calls the method of the Local that spec's op names, and returns what the method returned.
func (k *localKeeper) fileAnswer(ctx context.Context, spec *fleetv1.FileSpec) (*fleetv1.FileAnswer, error) {
	path := spec.GetPath()
	switch spec.GetOperation() {
	case fleetv1.FileOperation_FILE_OPERATION_READ:
		data, err := k.local.ReadFile(ctx, path)
		return &fleetv1.FileAnswer{Data: data}, err
	case fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED:
		data, err := k.local.ReadRooted(ctx, spec.GetRoot(), spec.GetName())
		return &fleetv1.FileAnswer{Data: data}, err
	case fleetv1.FileOperation_FILE_OPERATION_STAT:
		return describe(k.local.Stat(ctx, path))
	case fleetv1.FileOperation_FILE_OPERATION_LSTAT:
		return describe(k.local.Lstat(ctx, path))
	case fleetv1.FileOperation_FILE_OPERATION_READ_DIR:
		return listing(k.local.ReadDir(ctx, path))
	case fleetv1.FileOperation_FILE_OPERATION_WRITE:
		return &fleetv1.FileAnswer{}, k.local.WriteFile(ctx, path, spec.GetData(), fs.FileMode(spec.GetPerm()))
	case fleetv1.FileOperation_FILE_OPERATION_MKDIR_ALL:
		return &fleetv1.FileAnswer{}, k.local.MkdirAll(ctx, path, fs.FileMode(spec.GetPerm()))
	case fleetv1.FileOperation_FILE_OPERATION_REMOVE_ALL:
		return &fleetv1.FileAnswer{}, k.local.RemoveAll(ctx, path)
	case fleetv1.FileOperation_FILE_OPERATION_EVAL_SYMLINKS:
		resolved, err := k.local.EvalSymlinks(ctx, path)
		return &fleetv1.FileAnswer{Path: resolved}, err
	case fleetv1.FileOperation_FILE_OPERATION_UNSPECIFIED:
		// No method is named, so the error after the switch names the op.
	}
	return nil, fmt.Errorf("fake host: unknown file op %v", spec.GetOperation())
}

// describe returns the answer of a stat or lstat that returned info and err.
func describe(info fs.FileInfo, err error) (*fleetv1.FileAnswer, error) {
	if err != nil {
		return nil, err
	}
	return &fleetv1.FileAnswer{Info: infoOf(info)}, nil
}

// listing returns the answer of a read-dir that returned entries and err, with each entry's info.
func listing(entries []fs.DirEntry, err error) (*fleetv1.FileAnswer, error) {
	if err != nil {
		return nil, err
	}
	answer := &fleetv1.FileAnswer{}
	for _, entry := range entries {
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil, infoErr
		}
		answer.Entries = append(answer.Entries, infoOf(info))
	}
	return answer, nil
}

// infoOf returns the FileInfo that describes info on the wire.
func infoOf(info fs.FileInfo) *fleetv1.FileInfo {
	return &fleetv1.FileInfo{
		Name:    info.Name(),
		Size:    info.Size(),
		Mode:    uint32(info.Mode()),
		ModTime: timestamppb.New(info.ModTime()),
		IsDir:   info.IsDir(),
	}
}

// errnoOf returns the FileErrno that names the kind of fs error err is, or FILE_ERRNO_UNSPECIFIED when it is none of
// the kinds a FileErrno names.
func errnoOf(err error) fleetv1.FileErrno {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fleetv1.FileErrno_FILE_ERRNO_NOT_EXIST
	case errors.Is(err, fs.ErrExist):
		return fleetv1.FileErrno_FILE_ERRNO_EXIST
	case errors.Is(err, fs.ErrPermission):
		return fleetv1.FileErrno_FILE_ERRNO_PERMISSION
	case errors.Is(err, hostexec.ErrNotRegular):
		return fleetv1.FileErrno_FILE_ERRNO_NOT_REGULAR
	}
	return fleetv1.FileErrno_FILE_ERRNO_UNSPECIFIED
}

// downKeeper is the Keeper of a host that no Take reaches. As the fleetctl Keeper does, it holds each call until the call's ctx
// ends, and then answers the unavailable error that fleetctl gives. The first call cancels cancel, so that call ends with its ctx.
type downKeeper struct {
	cancel context.CancelFunc
	calls  int
}

// Compile-time check that *downKeeper is a fleethost.Keeper.
var _ fleethost.Keeper = (*downKeeper)(nil)

// CallHost holds the call until its ctx ends, and then answers that the host is unavailable.
func (k *downKeeper) CallHost(ctx context.Context, _ string, _ *fleetv1.Work) (*fleetv1.Result, error) {
	k.down(ctx)
	return nil, &fleetctl.UnavailableError{Host: "h1"}
}

// down counts the call, cancels the ctx of the first one, and holds the call until its ctx ends.
func (k *downKeeper) down(ctx context.Context) {
	k.calls++
	if k.calls == 1 {
		k.cancel()
	}
	<-ctx.Done()
}

// Ready reports the host not ready, with a channel that never closes.
func (*downKeeper) Ready(string) (bool, <-chan struct{}) {
	return false, make(chan struct{})
}

// Reach reports the host unreachable.
func (*downKeeper) Reach(string) (bool, <-chan struct{}) {
	return false, make(chan struct{})
}

// Heard returns the zero time, since the host is never heard from.
func (*downKeeper) Heard(string) time.Time {
	return time.Time{}
}

// Heartbeat has no heartbeat to return.
func (*downKeeper) Heartbeat(context.Context, string) (*fleetv1.Heartbeat, time.Time, error) {
	return nil, time.Time{}, errors.New("down host: no heartbeat")
}

// Health has no health message to return, since the down host sends none.
func (*downKeeper) Health(context.Context, string) (*fleetv1.Health, time.Time, error) {
	return &fleetv1.Health{}, time.Time{}, nil
}

// Follow answers that the host is unavailable, since the down host runs no follow.
func (*downKeeper) Follow(context.Context, string, *fleetv1.Work) (string, error) {
	return "", &fleetctl.UnavailableError{Host: "h1"}
}

// Feed returns a FollowFeed with no pushes, since the down host runs no follow.
func (*downKeeper) Feed(string, string, int64) fleethost.FollowFeed {
	return refusedFeed{}
}

// Cursor answers that the host is unavailable, since the down host runs no follow.
func (*downKeeper) Cursor(context.Context, string, *fleetv1.Cursor) error {
	return &fleetctl.UnavailableError{Host: "h1"}
}

// newHost returns the Host of a host named h1 that keeper answers, on the test clock.
func newHost(keeper fleethost.Keeper) *fleethost.Host {
	return fleethost.New(fleethost.Config{Name: "h1", Keeper: keeper, Clock: testClock{}})
}

// requireSame fails t unless got and gotErr match want and wantErr: both errors nil, or both non-nil, and the bytes equal.
func requireSame(t *testing.T, what string, got []byte, gotErr error, want []byte, wantErr error) {
	t.Helper()
	if (gotErr == nil) != (wantErr == nil) {
		t.Fatalf("%s: error = %v, want %v", what, gotErr, wantErr)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s = %q, want %q", what, got, want)
	}
}

// requireUnreachable fails t unless err matches holderhost.ErrUnreachable and names the host h1.
func requireUnreachable(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, holderhost.ErrUnreachable) {
		t.Fatalf("err = %v, want one matching holderhost.ErrUnreachable", err)
	}
	if !strings.Contains(err.Error(), "h1") {
		t.Fatalf("err = %v, want it to name host h1", err)
	}
}

// TestExecGit runs git on the host and checks that its stdout, stdin and environment match what Local gives for the same run.
func TestExecGit(t *testing.T) {
	t.Parallel()
	local := hostexec.NewLocal()
	exec := newHost(&localKeeper{local: local}).Exec()
	repo := t.TempDir()
	if _, err := exec.Git(t.Context(), hostexec.GitCall{Dir: repo, Args: []string{"init", "-q"}}); err != nil {
		t.Fatalf("Git init: %v", err)
	}
	cases := []struct {
		name string
		call hostexec.GitCall
	}{
		{"git dir", hostexec.GitCall{Dir: repo, Args: []string{"rev-parse", "--git-dir"}}},
		{"stdin", hostexec.GitCall{Dir: repo, Args: []string{"hash-object", "--stdin"}, Stdin: []byte("hello\n")}},
		{"env", hostexec.GitCall{Dir: repo, Args: []string{"config", "--get", "user.name"}, Env: []string{
			"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=user.name", "GIT_CONFIG_VALUE_0=orrery",
		}}},
	}
	for _, tc := range cases {
		got, gotErr := exec.Git(t.Context(), tc.call)
		want, wantErr := local.Git(t.Context(), tc.call)
		requireSame(t, tc.name, got, gotErr, want, wantErr)
	}
}

// TestExecGitError checks that a git which exits non-zero returns a *hostexec.GitError with the args, exit code, stdout and
// stderr that Local's run of the same git has.
func TestExecGitError(t *testing.T) {
	t.Parallel()
	local := hostexec.NewLocal()
	exec := newHost(&localKeeper{local: local}).Exec()
	call := hostexec.GitCall{Dir: t.TempDir(), Args: []string{"rev-parse", "--verify", "no-such-ref"}}
	_, gotErr := exec.Git(t.Context(), call)
	_, wantErr := local.Git(t.Context(), call)
	var got, want *hostexec.GitError
	if !errors.As(gotErr, &got) {
		t.Fatalf("Git error = %v, want a *hostexec.GitError", gotErr)
	}
	if !errors.As(wantErr, &want) {
		t.Fatalf("Local error = %v, want a *hostexec.GitError", wantErr)
	}
	if !reflect.DeepEqual(got.Args, want.Args) || got.ExitCode != want.ExitCode {
		t.Fatalf("GitError args %v exit %d, want %v exit %d", got.Args, got.ExitCode, want.Args, want.ExitCode)
	}
	if !bytes.Equal(got.Stdout, want.Stdout) || !bytes.Equal(got.Stderr, want.Stderr) {
		t.Fatalf("GitError stdout %q stderr %q, want %q %q", got.Stdout, got.Stderr, want.Stdout, want.Stderr)
	}
	if got.Err == nil || got.Unwrap() == nil {
		t.Fatalf("GitError cause = %v, want the cause the run reported", got.Err)
	}
}

// TestExecFilesKeepFsErrors checks that each file op on the host returns the fs error of its kind, so errors.Is matches
// fs.ErrNotExist, fs.ErrPermission and hostexec.ErrNotRegular as it does for Local, and that the ops that succeed
// answer as Local does.
func TestExecFilesKeepFsErrors(t *testing.T) {
	t.Parallel()
	exec := newHost(&localKeeper{local: hostexec.NewLocal()}).Exec()
	t.Run("missing paths are not-exist", func(t *testing.T) {
		t.Parallel()
		missing := filepath.Join(t.TempDir(), "missing")
		_, err := exec.ReadFile(t.Context(), missing)
		requireErrIs(t, err, fs.ErrNotExist)
		_, err = exec.Stat(t.Context(), missing)
		requireErrIs(t, err, fs.ErrNotExist)
		_, err = exec.Lstat(t.Context(), missing)
		requireErrIs(t, err, fs.ErrNotExist)
		_, err = exec.ReadDir(t.Context(), missing)
		requireErrIs(t, err, fs.ErrNotExist)
		_, err = exec.EvalSymlinks(t.Context(), missing)
		requireErrIs(t, err, fs.ErrNotExist)
	})
	t.Run("an unreadable file is permission", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "locked")
		if err := os.WriteFile(path, []byte("secret"), 0o000); err != nil {
			t.Fatalf("write: %v", err)
		}
		_, err := exec.ReadFile(t.Context(), path)
		requireErrIs(t, err, fs.ErrPermission)
	})
	t.Run("a rooted read of what is not a regular file is not-regular", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "dir"), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.Symlink("dir", filepath.Join(root, "link")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		_, err := exec.ReadRooted(t.Context(), root, "dir")
		requireErrIs(t, err, hostexec.ErrNotRegular)
		_, err = exec.ReadRooted(t.Context(), root, "link")
		requireErrIs(t, err, hostexec.ErrNotRegular)
	})
	t.Run("files and directories answer as Local does", func(t *testing.T) {
		t.Parallel()
		checkFilesAgainstLocal(t, exec)
	})
}

// requireErrIs fails t unless err matches want under errors.Is.
func requireErrIs(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want one matching %v", err, want)
	}
}

// checkFilesAgainstLocal runs the ops that succeed, on the host and on Local, and checks that each answers the same.
func checkFilesAgainstLocal(t *testing.T, exec *fleethost.Exec) {
	t.Helper()
	local := hostexec.NewLocal()
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	if err := exec.WriteFile(t.Context(), path, []byte("contents"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	data, err := exec.ReadFile(t.Context(), path)
	requireSame(t, "ReadFile", data, err, []byte("contents"), nil)
	want, wantErr := local.Stat(t.Context(), path)
	got, err := exec.Stat(t.Context(), path)
	if err != nil || wantErr != nil {
		t.Fatalf("Stat errors = %v, %v, want none", err, wantErr)
	}
	if got.Name() != want.Name() || got.Size() != want.Size() || got.Mode() != want.Mode() ||
		got.IsDir() != want.IsDir() {
		t.Fatalf(
			"Stat = %v %d %v, want %v %d %v",
			got.Name(),
			got.Size(),
			got.Mode(),
			want.Name(),
			want.Size(),
			want.Mode(),
		)
	}
	if !got.ModTime().Equal(want.ModTime()) {
		t.Fatalf("Stat mod time = %v, want %v", got.ModTime(), want.ModTime())
	}
	if err = os.Symlink(path, filepath.Join(dir, "link")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	lstat, err := exec.Lstat(t.Context(), filepath.Join(dir, "link"))
	if err != nil || lstat.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("Lstat of the link = %v, %v, want a symlink", lstat, err)
	}
	entries, err := exec.ReadDir(t.Context(), dir)
	if err != nil || len(entries) != 2 || entries[0].Name() != "file" || entries[1].Name() != "link" {
		t.Fatalf("ReadDir = %v, %v, want file and link", entries, err)
	}
	if err = exec.MkdirAll(t.Context(), filepath.Join(dir, "a", "b"), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err = exec.RemoveAll(t.Context(), filepath.Join(dir, "absent")); err != nil {
		t.Fatalf("RemoveAll of a missing path: %v", err)
	}
	if err = exec.RemoveAll(t.Context(), path); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if _, err = os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("RemoveAll left %s: %v", path, err)
	}
}

// TestExecUnreachable checks that a host op the Keeper ends unanswered, as it does when the op's ctx ends, fails with an error
// that matches holderhost.ErrUnreachable and names the host. Load asks no host, since it reads the host's health.
func TestExecUnreachable(t *testing.T) {
	t.Parallel()
	t.Run("a call ends with its ctx", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		keeper := &downKeeper{cancel: cancel}
		_, err := newHost(keeper).Exec().Git(ctx, hostexec.GitCall{Dir: t.TempDir(), Args: []string{"status"}})
		requireUnreachable(t, err)
	})
	t.Run("a load asks no host", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		keeper := &downKeeper{cancel: cancel}
		if _, err := newHost(keeper).Load(ctx); err == nil {
			t.Fatal("Load of a host that sent no health = nil error, want one")
		}
		if keeper.calls != 0 {
			t.Fatalf("Load asked the host %d times, want none: it reads the host's health", keeper.calls)
		}
	})
}

// offlineKeeper is the Keeper of a host that holds no open Take and reads offline. As the fleetctl Keeper does, it stores each
// call and holds it until the host answers: its CallHost answers a git run once answer is closed, and sends on parked each
// time a call is held, so the test knows the call is waiting before it moves on.
type offlineKeeper struct {
	calls  int
	answer chan struct{}
	parked chan struct{}
}

// Compile-time check that *offlineKeeper is a fleethost.Keeper.
var _ fleethost.Keeper = (*offlineKeeper)(nil)

// newOfflineKeeper returns an offlineKeeper whose host has not answered.
func newOfflineKeeper() *offlineKeeper {
	return &offlineKeeper{answer: make(chan struct{}), parked: make(chan struct{}, 1)}
}

// CallHost holds the call until the host answers, and then answers a git run with the host's stdout.
func (k *offlineKeeper) CallHost(context.Context, string, *fleetv1.Work) (*fleetv1.Result, error) {
	k.calls++
	k.parked <- struct{}{}
	<-k.answer
	return &fleetv1.Result{
		Ok:     true,
		Answer: &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{Started: true, Stdout: []byte("ok\n")}},
	}, nil
}

// Ready reports the host not ready, with a channel that never closes.
func (*offlineKeeper) Ready(string) (bool, <-chan struct{}) {
	return false, make(chan struct{})
}

// Reach reports the host offline, with a channel that never closes.
func (*offlineKeeper) Reach(string) (bool, <-chan struct{}) {
	return false, make(chan struct{})
}

// Heard returns the zero time.
func (*offlineKeeper) Heard(string) time.Time {
	return time.Time{}
}

// Heartbeat has no heartbeat to return.
func (*offlineKeeper) Heartbeat(context.Context, string) (*fleetv1.Heartbeat, time.Time, error) {
	return nil, time.Time{}, errors.New("offline host: no heartbeat")
}

// Health has no health message to return, since the offline host sends none.
func (*offlineKeeper) Health(context.Context, string) (*fleetv1.Health, time.Time, error) {
	return &fleetv1.Health{}, time.Time{}, nil
}

// Follow answers that the host is unavailable, since the offline host runs no follow.
func (*offlineKeeper) Follow(context.Context, string, *fleetv1.Work) (string, error) {
	return "", &fleetctl.UnavailableError{Host: "h1"}
}

// Feed returns a FollowFeed with no pushes, since the offline host runs no follow.
func (*offlineKeeper) Feed(string, string, int64) fleethost.FollowFeed {
	return refusedFeed{}
}

// Cursor answers that the host is unavailable, since the offline host runs no follow.
func (*offlineKeeper) Cursor(context.Context, string, *fleetv1.Cursor) error {
	return &fleetctl.UnavailableError{Host: "h1"}
}

// TestExecWaitsOnAnOfflineHost checks that a host op for a host that reads offline and holds no open Take is held by the Keeper
// until the host answers, and ends with the host's answer. The op asks the host once: it does not ask again on a host's
// readiness, so a caller that cannot end its ctx is not failed by a host that is offline for a while.
func TestExecWaitsOnAnOfflineHost(t *testing.T) {
	t.Parallel()
	keeper := newOfflineKeeper()
	answers := make(chan error, 1)
	go func() {
		stdout, err := newHost(keeper).Exec().Git(t.Context(), hostexec.GitCall{Dir: "/", Args: []string{"status"}})
		if err == nil && string(stdout) != "ok\n" {
			err = fmt.Errorf("git = %q, want the stdout the host answered", stdout)
		}
		answers <- err
	}()
	<-keeper.parked
	select {
	case err := <-answers:
		t.Fatalf("the op ended with %v while the host had not answered, want it to wait for the host", err)
	default:
	}
	close(keeper.answer)
	if err := <-answers; err != nil {
		t.Fatalf("the op ended with %v once the host answered, want the host's answer", err)
	}
	if keeper.calls != 1 {
		t.Fatalf("the op asked the host %d times, want 1: the Keeper holds the call until the host answers",
			keeper.calls)
	}
}
