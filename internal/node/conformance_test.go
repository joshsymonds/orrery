package node

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// conformanceEnv is the host that a case runs against. root is a directory that the host may read and write.
type conformanceEnv struct {
	host hostexec.Host
	root string
}

// conformanceCase is one case of the table. Each case runs once against hostexec.NewLocal and once against an agentHost,
// on a fresh env of its own, and must pass under both.
type conformanceCase struct {
	name string
	run  func(t *testing.T, env conformanceEnv)
}

// conformanceCaseTable returns the table that TestRemoteHostConformance runs.
func conformanceCaseTable() []conformanceCase {
	return []conformanceCase{
		{"git success", caseGitSuccess},
		{"git failure", caseGitFailure},
		{"git that cannot start", caseGitCannotStart},
		{"git with a wait delay", caseGitWaitDelay},
		{"git held past its wait", caseGitHeldPastWait},
		{"read file", caseReadFile},
		{"read rooted", caseReadRooted},
		{"stat and lstat", caseStatAndLstat},
		{"read dir", caseReadDir},
		{"write file", caseWriteFile},
		{"mkdir all", caseMkdirAll},
		{"remove all", caseRemoveAll},
		{"eval symlinks", caseEvalSymlinks},
		{"file errors match fs kinds", caseFileErrors},
	}
}

// localEnv returns the env of a hostexec.Local, with a root of its own.
func localEnv(t *testing.T) conformanceEnv {
	t.Helper()
	return conformanceEnv{host: hostexec.NewLocal(), root: t.TempDir()}
}

// remoteEnv returns the env of an agentHost: an Agent whose Answer serves the case's calls, with the env's root as its root.
// No listener serves the agent, since a case calls Answer directly.
func remoteEnv(t *testing.T) conformanceEnv {
	t.Helper()
	local, stateDir := nodeLocal(t)
	root := t.TempDir()
	agent, err := NewAgent(AgentConfig{
		Holders:   local,
		StateDir:  stateDir,
		Roots:     []string{root},
		ConfigDir: t.TempDir(),
		ClaudeDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return conformanceEnv{host: agentHost{agent: agent}, root: root}
}

// agentHost is the hostexec.Host of an Agent. Each call is a Work that Agent.Answer runs, and each Result is turned into
// the value or the error that hostexec.Local returns for the same call.
type agentHost struct {
	agent *Agent
}

// Compile-time check that agentHost is a hostexec.Host.
var _ hostexec.Host = agentHost{}

// TestRemoteHostConformance runs each case of the table against hostexec.NewLocal and against an agentHost, and each case
// must pass under both. A case that holds its git waits only on that git's own steps, through FIFOs, and never on a real clock.
func TestRemoteHostConformance(t *testing.T) {
	for _, c := range conformanceCaseTable() {
		t.Run(c.name, func(t *testing.T) {
			t.Run("Local", func(t *testing.T) { c.run(t, localEnv(t)) })
			t.Run("Agent", func(t *testing.T) { c.run(t, remoteEnv(t)) })
		})
	}
}

// answer runs work on the agent through Answer, and returns its Result and the error of a failed Result.
func (h agentHost) answer(ctx context.Context, work *fleetv1.Work) (*fleetv1.Result, error) {
	res := h.agent.Answer(ctx, work)
	return res, resultErr(res)
}

// resultErr returns the error of a failed Result, and nil for an ok Result.
func resultErr(res *fleetv1.Result) error {
	if res.GetOk() {
		return nil
	}
	return fmt.Errorf("agent refused the work with result_code %s: %s", res.GetResultCode(), res.GetDetail())
}

// exitCause returns the cause of a run that ended with code: the exit status, or a kill when a signal ended it, which is
// the code -1.
func exitCause(code int64) error {
	if code < 0 {
		return errors.New("killed by a signal")
	}
	return fmt.Errorf("exit status %d", code)
}

// Git runs the git call on the agent, and returns git's stdout untrimmed, as Local does. A run that git ended with a
// non-zero exit or a kill returns a *hostexec.GitError with the stdout and stderr git wrote. A git that could not start
// returns an error that is not one.
func (h agentHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	spec := &fleetv1.GitSpec{
		Dir:       call.Dir,
		Args:      call.Args,
		Env:       call.Env,
		Stdin:     call.Stdin,
		Remote:    call.Remote,
		WaitDelay: int64(call.WaitDelay),
	}
	res, err := h.answer(ctx, &fleetv1.Work{Kind: &fleetv1.Work_Git{Git: &fleetv1.Git{Git: spec}}})
	if err != nil {
		return nil, err
	}
	git := res.GetGit()
	switch {
	case !git.GetStarted():
		return nil, fmt.Errorf("git could not start: %s", res.GetDetail())
	case git.GetExitCode() != 0:
		return git.GetStdout(), &hostexec.GitError{
			Args:     call.Args,
			ExitCode: int(git.GetExitCode()),
			Stdout:   git.GetStdout(),
			Stderr:   git.GetStderr(),
			Err:      exitCause(git.GetExitCode()),
		}
	}
	return git.GetStdout(), nil
}

// errnoErr returns the error that errno names for op on where: the fs error of its kind, as os returns it, or
// hostexec.ErrNotRegular.
func errnoErr(errno fleetv1.FileErrno, op, where string) error {
	var kind error
	switch errno {
	case fleetv1.FileErrno_FILE_ERRNO_NOT_EXIST:
		kind = fs.ErrNotExist
	case fleetv1.FileErrno_FILE_ERRNO_EXIST:
		kind = fs.ErrExist
	case fleetv1.FileErrno_FILE_ERRNO_PERMISSION:
		kind = fs.ErrPermission
	case fleetv1.FileErrno_FILE_ERRNO_NOT_REGULAR:
		return fmt.Errorf("%w: %s", hostexec.ErrNotRegular, where)
	default:
		return fmt.Errorf("%s %s: the agent names an unknown errno %v", op, where, errno)
	}
	return &fs.PathError{Op: op, Path: where, Err: kind}
}

// file runs the file op spec on the agent, and returns its answer. An op that the agent answers with an errno fails with
// the fs error of that kind, so errors.Is holds as it does for Local.
func (h agentHost) file(
	ctx context.Context, op string, spec *fleetv1.FileSpec, where string,
) (*fleetv1.FileAnswer, error) {
	res, err := h.answer(ctx, &fleetv1.Work{Kind: &fleetv1.Work_File{File: &fleetv1.File{File: spec}}})
	if err != nil {
		return nil, err
	}
	if errno := res.GetFile().GetError(); errno != fleetv1.FileErrno_FILE_ERRNO_UNSPECIFIED {
		return nil, errnoErr(errno, op, where)
	}
	return res.GetFile(), nil
}

// answerInfo is the fs.FileInfo and fs.DirEntry of a file that the agent described, as its FileInfo proto carries it.
type answerInfo struct {
	info *fleetv1.FileInfo
}

// Name returns the base name of the file.
func (i answerInfo) Name() string { return i.info.GetName() }

// Size returns the length of the file in bytes.
func (i answerInfo) Size() int64 { return i.info.GetSize() }

// Mode returns the file mode bits of the file.
func (i answerInfo) Mode() fs.FileMode { return fs.FileMode(i.info.GetMode()) }

// ModTime returns the modification time of the file.
func (i answerInfo) ModTime() time.Time { return i.info.GetModTime().AsTime() }

// IsDir reports whether the file is a directory.
func (i answerInfo) IsDir() bool { return i.info.GetIsDir() }

// Sys returns nil, since the agent sends no underlying system data.
func (i answerInfo) Sys() any { return nil }

// Type returns the type bits of the entry's mode.
func (i answerInfo) Type() fs.FileMode { return i.Mode().Type() }

// Info returns the file info that the agent described for the entry.
func (i answerInfo) Info() (fs.FileInfo, error) { return i, nil }

// info returns the fs.FileInfo that a stat or lstat op answers with.
func (h agentHost) info(ctx context.Context, op string, spec *fleetv1.FileSpec, where string) (fs.FileInfo, error) {
	res, err := h.file(ctx, op, spec, where)
	if err != nil {
		return nil, err
	}
	if res.GetInfo() == nil {
		return nil, fmt.Errorf("%s %s: the answer names no file info", op, where)
	}
	return answerInfo{info: res.GetInfo()}, nil
}

// ReadFile reads the file at path on the agent.
func (h agentHost) ReadFile(ctx context.Context, path string) ([]byte, error) {
	res, err := h.file(
		ctx,
		"read",
		&fleetv1.FileSpec{Operation: fleetv1.FileOperation_FILE_OPERATION_READ, Path: path},
		path,
	)
	if err != nil {
		return nil, err
	}
	return res.GetData(), nil
}

// ReadRooted reads the regular file name inside root on the agent.
func (h agentHost) ReadRooted(ctx context.Context, root, name string) ([]byte, error) {
	where := filepath.Join(root, name)
	res, err := h.file(
		ctx,
		"read",
		&fleetv1.FileSpec{
			Operation: fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED,
			Root:      root,
			Name:      name,
		},
		where,
	)
	if err != nil {
		return nil, err
	}
	return res.GetData(), nil
}

// Stat describes the file at path on the agent, following symlinks.
func (h agentHost) Stat(ctx context.Context, path string) (fs.FileInfo, error) {
	return h.info(
		ctx,
		"stat",
		&fleetv1.FileSpec{Operation: fleetv1.FileOperation_FILE_OPERATION_STAT, Path: path},
		path,
	)
}

// Lstat describes the file at path on the agent without following a final symlink.
func (h agentHost) Lstat(ctx context.Context, path string) (fs.FileInfo, error) {
	return h.info(
		ctx,
		"lstat",
		&fleetv1.FileSpec{Operation: fleetv1.FileOperation_FILE_OPERATION_LSTAT, Path: path},
		path,
	)
}

// ReadDir lists the directory at path on the agent.
func (h agentHost) ReadDir(ctx context.Context, path string) ([]fs.DirEntry, error) {
	res, err := h.file(
		ctx,
		"readdir",
		&fleetv1.FileSpec{Operation: fleetv1.FileOperation_FILE_OPERATION_READ_DIR, Path: path},
		path,
	)
	if err != nil {
		return nil, err
	}
	entries := make([]fs.DirEntry, 0, len(res.GetEntries()))
	for _, entry := range res.GetEntries() {
		entries = append(entries, answerInfo{info: entry})
	}
	return entries, nil
}

// WriteFile writes data to the file at path on the agent, creating it with perm when it is missing.
func (h agentHost) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	spec := &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_WRITE,
		Path:      path,
		Data:      data,
		Perm:      uint32(perm),
	}
	_, err := h.file(ctx, "write", spec, path)
	return err
}

// MkdirAll makes path and any missing parents of it on the agent.
func (h agentHost) MkdirAll(ctx context.Context, path string, perm fs.FileMode) error {
	spec := &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_MKDIR_ALL,
		Path:      path,
		Perm:      uint32(perm),
	}
	_, err := h.file(ctx, "mkdir", spec, path)
	return err
}

// RemoveAll removes path and everything under it on the agent. A path that does not exist is not an error.
func (h agentHost) RemoveAll(ctx context.Context, path string) error {
	_, err := h.file(
		ctx,
		"removeall",
		&fleetv1.FileSpec{Operation: fleetv1.FileOperation_FILE_OPERATION_REMOVE_ALL, Path: path},
		path,
	)
	return err
}

// EvalSymlinks returns path on the agent with every symlink in it resolved.
func (h agentHost) EvalSymlinks(ctx context.Context, path string) (string, error) {
	res, err := h.file(
		ctx,
		"evalsymlinks",
		&fleetv1.FileSpec{
			Operation: fleetv1.FileOperation_FILE_OPERATION_EVAL_SYMLINKS,
			Path:      path,
		},
		path,
	)
	if err != nil {
		return "", err
	}
	return res.GetPath(), nil
}

// writeConformanceFile writes contents to path with mode 0600, as a case's fixture.
func writeConformanceFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// conformanceRepo makes an empty git repository named repo under env's root, and returns its path.
func conformanceRepo(t *testing.T, env conformanceEnv) string {
	t.Helper()
	dir := filepath.Join(env.root, "repo")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	v2InitRepo(t, dir)
	return dir
}

// caseGitSuccess runs git through the host. The stdout of a run is untrimmed, and the env and the stdin of a run reach git.
func caseGitSuccess(t *testing.T, env conformanceEnv) {
	t.Helper()
	repo := conformanceRepo(t, env)
	ctx := t.Context()
	top, err := env.host.Git(ctx, hostexec.GitCall{Dir: repo, Args: []string{"rev-parse", "--show-toplevel"}})
	if err != nil {
		t.Fatalf("rev-parse in dir: %v", err)
	}
	want, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatalf("resolve %s: %v", repo, err)
	}
	if string(top) != want+"\n" {
		t.Fatalf("rev-parse --show-toplevel = %q, want %q", top, want+"\n")
	}
	ident, err := env.host.Git(ctx, hostexec.GitCall{
		Dir:  repo,
		Args: []string{"var", "GIT_AUTHOR_IDENT"},
		Env:  []string{"GIT_AUTHOR_NAME=orrery-test", "GIT_AUTHOR_EMAIL=orrery-test@example.invalid"},
	})
	if err != nil {
		t.Fatalf("git var with env: %v", err)
	}
	if !strings.HasPrefix(string(ident), "orrery-test <orrery-test@example.invalid> ") {
		t.Fatalf("git var GIT_AUTHOR_IDENT = %q, want the identity the env names", ident)
	}
	sum, err := env.host.Git(ctx, hostexec.GitCall{
		Dir:   repo,
		Args:  []string{"hash-object", "--stdin"},
		Stdin: []byte("hello\n"),
	})
	if err != nil {
		t.Fatalf("git hash-object with stdin: %v", err)
	}
	if string(sum) != v2HelloBlob {
		t.Fatalf("hash-object --stdin = %q, want %q", sum, v2HelloBlob)
	}
}

// caseGitFailure runs a git that exits 1. Its error is a *GitError that carries the exit code, the stdout and stderr git
// wrote, and the arguments it ran with, and the stdout that Git returns is the GitError's.
func caseGitFailure(t *testing.T, env conformanceEnv) {
	t.Helper()
	repo := conformanceRepo(t, env)
	before := filepath.Join(env.root, "before")
	after := filepath.Join(env.root, "after")
	writeConformanceFile(t, before, "a\n")
	writeConformanceFile(t, after, "b\n")
	call := hostexec.GitCall{
		Dir:  repo,
		Args: []string{"diff", "--no-index", "--exit-code", before, after},
		// GIT_TRACE makes git write its trace to stderr, so this failure has stderr as well as stdout.
		Env: v2GitEnv("GIT_TRACE=1"),
	}
	out, err := env.host.Git(t.Context(), call)
	var gitErr *hostexec.GitError
	if !errors.As(err, &gitErr) {
		t.Fatalf("Git error = %v, want a *GitError", err)
	}
	if gitErr.ExitCode != 1 {
		t.Fatalf("ExitCode = %d, want 1 for a differing diff", gitErr.ExitCode)
	}
	if !bytes.Contains(gitErr.Stdout, []byte("+b\n")) || !bytes.Equal(out, gitErr.Stdout) {
		t.Fatalf("Stdout = %q, returned %q: want git's diff on both", gitErr.Stdout, out)
	}
	if !bytes.Contains(gitErr.Stderr, []byte("trace:")) {
		t.Fatalf("Stderr = %q, want git's trace", gitErr.Stderr)
	}
	if !slices.Equal(gitErr.Args, call.Args) {
		t.Fatalf("Args = %q, want %q", gitErr.Args, call.Args)
	}
}

// caseGitCannotStart runs git with a ctx that has already ended, so git never starts. The error is not a *GitError, as
// Local's is not.
func caseGitCannotStart(t *testing.T, env conformanceEnv) {
	t.Helper()
	repo := conformanceRepo(t, env)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := env.host.Git(ctx, hostexec.GitCall{Dir: repo, Args: []string{"status"}})
	if err == nil {
		t.Fatal("Git with an ended ctx succeeded")
	}
	var gitErr *hostexec.GitError
	if errors.As(err, &gitErr) {
		t.Fatalf("Git error = %v, want an error that is not a *GitError", err)
	}
}

// caseGitWaitDelay runs git with a WaitDelay, and the run returns git's stdout, as Local's does.
func caseGitWaitDelay(t *testing.T, env conformanceEnv) {
	t.Helper()
	repo := conformanceRepo(t, env)
	out, err := env.host.Git(t.Context(), hostexec.GitCall{
		Dir:       repo,
		Args:      []string{"hash-object", "--stdin"},
		Stdin:     []byte("hello\n"),
		WaitDelay: time.Second,
	})
	if err != nil {
		t.Fatalf("git with a WaitDelay: %v", err)
	}
	if string(out) != v2HelloBlob {
		t.Fatalf("git with a WaitDelay = %q, want %q", out, v2HelloBlob)
	}
}

// caseGitHeldPastWait holds a git run until the case releases it, after the caller has waited for the run to start. The
// run answers with git's stdout, and git ran once: the answer arrives once git ends, with no second run. Local runs the
// same case.
func caseGitHeldPastWait(t *testing.T, env conformanceEnv) {
	t.Helper()
	repo := conformanceRepo(t, env)
	g := newV2FIFOs(t)
	runs := filepath.Join(env.root, "runs")
	// The alias appends a line to runs at each run of git. The first run holds git until the release FIFO is written, then
	// prints out. A run after the first prints again and ends at once, so a second run fails the case rather than holding it.
	hold := `!echo run >> "$RUNS"; [ "$(wc -l < "$RUNS")" -eq 1 ] || { echo again; exit 0; }; ` +
		`echo ready > "$STARTED"; read -r _ < "$RELEASE"; echo out`
	type answer struct {
		out []byte
		err error
	}
	answered := make(chan answer, 1)
	go func() {
		out, err := env.host.Git(t.Context(), hostexec.GitCall{
			Dir:  repo,
			Args: []string{"-c", "alias.hold=" + hold, "hold"},
			Env:  v2GitEnv("RUNS="+runs, "STARTED="+g.started, "RELEASE="+g.release),
		})
		answered <- answer{out: out, err: err}
	}()
	g.awaitStarted(t)
	g.releaseChild(t)
	got := <-answered
	if got.err != nil {
		t.Fatalf("git held past its wait: %v", got.err)
	}
	if string(got.out) != "out\n" {
		t.Fatalf("git held past its wait = %q, want %q", got.out, "out\n")
	}
	if lines := v2ReadLines(t, runs); len(lines) != 1 {
		t.Fatalf("git ran %d times, want once", len(lines))
	}
}

// caseReadFile reads a file, and reads a missing one, which fails matching fs.ErrNotExist.
func caseReadFile(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(env.root, "file")
	writeConformanceFile(t, path, "contents")
	got, err := env.host.ReadFile(ctx, path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "contents" {
		t.Fatalf("ReadFile = %q, want %q", got, "contents")
	}
	_, err = env.host.ReadFile(ctx, path+".missing")
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadFile of a missing file = %v, want ErrNotExist", err)
	}
}

// caseReadRooted reads a regular file inside a root, and refuses a symlink and a directory with ErrNotRegular.
func caseReadRooted(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	root := filepath.Join(env.root, "rooted")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeConformanceFile(t, filepath.Join(root, "file"), "contents")
	if err := os.Symlink("file", filepath.Join(root, "link")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	got, err := env.host.ReadRooted(ctx, root, "file")
	if err != nil {
		t.Fatalf("ReadRooted of a regular file: %v", err)
	}
	if string(got) != "contents" {
		t.Fatalf("ReadRooted = %q, want %q", got, "contents")
	}
	for _, name := range []string{"link", "dir"} {
		_, err = env.host.ReadRooted(ctx, root, name)
		if !errors.Is(err, hostexec.ErrNotRegular) {
			t.Fatalf("ReadRooted(%q) = %v, want ErrNotRegular", name, err)
		}
	}
}

// caseStatAndLstat describes a symlink through Stat, which follows it, and Lstat, which does not, and a missing path
// through Stat, which fails matching fs.ErrNotExist.
func caseStatAndLstat(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	dir := filepath.Join(env.root, "stat")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeConformanceFile(t, filepath.Join(dir, "file"), "contents")
	if err := os.Symlink("file", filepath.Join(dir, "link")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	info, err := env.host.Stat(ctx, filepath.Join(dir, "link"))
	if err != nil {
		t.Fatalf("Stat of a link: %v", err)
	}
	if !info.Mode().IsRegular() || info.Size() != int64(len("contents")) {
		t.Fatalf("Stat of a link = mode %v size %d, want the regular target", info.Mode(), info.Size())
	}
	info, err = env.host.Lstat(ctx, filepath.Join(dir, "link"))
	if err != nil {
		t.Fatalf("Lstat of a link: %v", err)
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("Lstat of a link = mode %v, want a symlink", info.Mode())
	}
	_, err = env.host.Stat(ctx, filepath.Join(dir, "missing"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Stat of a missing path = %v, want ErrNotExist", err)
	}
}

// caseReadDir lists a directory in name order, and reports the directory among the entries as one.
func caseReadDir(t *testing.T, env conformanceEnv) {
	t.Helper()
	dir := filepath.Join(env.root, "list")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeConformanceFile(t, filepath.Join(dir, "b"), "")
	writeConformanceFile(t, filepath.Join(dir, "a"), "")
	if err := os.Mkdir(filepath.Join(dir, "c"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	entries, err := env.host.ReadDir(t.Context(), dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !slices.Equal(names, []string{"a", "b", "c"}) {
		t.Fatalf("ReadDir names = %q, want [a b c]", names)
	}
	if !entries[2].IsDir() {
		t.Fatalf("entry c is not a directory")
	}
}

// caseWriteFile writes a file, then overwrites it with a shorter write, and the file keeps the second write alone with its
// mode.
func caseWriteFile(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(env.root, "file")
	if err := env.host.WriteFile(ctx, path, []byte("a longer first write"), 0o600); err != nil {
		t.Fatalf("WriteFile to a missing file: %v", err)
	}
	if err := env.host.WriteFile(ctx, path, []byte("short"), 0o600); err != nil {
		t.Fatalf("WriteFile over a file: %v", err)
	}
	got, err := env.host.ReadFile(ctx, path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != "short" {
		t.Fatalf("file = %q, want the second write alone", got)
	}
	info, err := env.host.Stat(ctx, path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
}

// caseMkdirAll makes a path with missing parents, and makes the path again.
func caseMkdirAll(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(env.root, "a", "b", "c")
	if err := env.host.MkdirAll(ctx, path, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := env.host.MkdirAll(ctx, path, 0o700); err != nil {
		t.Fatalf("MkdirAll of an existing directory: %v", err)
	}
	info, err := env.host.Stat(ctx, path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("MkdirAll made %s, which is not a directory", path)
	}
}

// caseRemoveAll removes a file and a tree, and a missing path is not an error.
func caseRemoveAll(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	file := filepath.Join(env.root, "file")
	writeConformanceFile(t, file, "")
	tree := filepath.Join(env.root, "tree")
	if err := os.MkdirAll(filepath.Join(tree, "sub"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeConformanceFile(t, filepath.Join(tree, "sub", "file"), "")
	for _, path := range []string{file, tree} {
		if err := env.host.RemoveAll(ctx, path); err != nil {
			t.Fatalf("RemoveAll of %s: %v", path, err)
		}
		if _, err := env.host.Lstat(ctx, path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Lstat of %s after RemoveAll = %v, want ErrNotExist", path, err)
		}
		if err := env.host.RemoveAll(ctx, path); err != nil {
			t.Fatalf("RemoveAll of the missing %s: %v", path, err)
		}
	}
}

// caseEvalSymlinks resolves a symlink to the path its target has.
func caseEvalSymlinks(t *testing.T, env conformanceEnv) {
	t.Helper()
	target := filepath.Join(env.root, "target")
	writeConformanceFile(t, target, "")
	link := filepath.Join(env.root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	want, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatalf("EvalSymlinks of the target: %v", err)
	}
	got, err := env.host.EvalSymlinks(t.Context(), link)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if got != want {
		t.Fatalf("EvalSymlinks = %q, want %q", got, want)
	}
}

// caseFileErrors checks the fs kind of the error that a write into a missing directory returns: it matches fs.ErrNotExist.
func caseFileErrors(t *testing.T, env conformanceEnv) {
	t.Helper()
	missing := filepath.Join(env.root, "missing", "file")
	if err := env.host.WriteFile(t.Context(), missing, []byte("x"), 0o600); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("WriteFile into a missing directory = %v, want ErrNotExist", err)
	}
}
