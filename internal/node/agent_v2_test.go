package node

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// v2HelloBlob is the object name git gives the blob of "hello\n".
const v2HelloBlob = "ce013625030ba8dba906f756967f9e9ca394464a\n"

// v2Dirs are the directories of a v2 test agent: its roots, its state directory, and its config and Claude directories.
type v2Dirs struct {
	root   string
	state  string
	config string
	claude string
}

// v2Named is one of the directories an agent allows, with the name that a subtest gives it.
type v2Named struct {
	name string
	dir  string
}

// named returns each directory an agent allows, with its name.
func (d v2Dirs) named() []v2Named {
	return []v2Named{{"roots", d.root}, {"state dir", d.state}, {"config dir", d.config}, {"claude dir", d.claude}}
}

// startV2Agent returns an Agent whose roots, state directory, config directory and Claude directory are the directories it
// returns, and whose holders are nodeLocal's, which run the fake claude.
func startV2Agent(t *testing.T) (*Agent, v2Dirs) {
	t.Helper()
	local, stateDir := nodeLocal(t)
	dirs := v2Dirs{root: t.TempDir(), state: stateDir, config: t.TempDir(), claude: t.TempDir()}
	agent, err := NewAgent(AgentConfig{
		Holders:   local,
		StateDir:  stateDir,
		Roots:     []string{dirs.root},
		ConfigDir: dirs.config,
		ClaudeDir: dirs.claude,
	})
	if err != nil {
		t.Fatal(err)
	}
	return agent, dirs
}

// v2Sibling makes the directory beside dir, which lies outside dir though it shares dir's name, so that a check on name
// prefixes alone would admit it. The directory is removed when the test ends.
func v2Sibling(t *testing.T, dir string) string {
	t.Helper()
	sibling := dir + "-outside"
	if err := os.Mkdir(sibling, 0o700); err != nil {
		t.Fatalf("make %s: %v", sibling, err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(sibling); err != nil {
			t.Errorf("remove %s: %v", sibling, err)
		}
	})
	return sibling
}

// v2File calls the file op spec on the agent, and returns the Result that answers it.
func v2File(t *testing.T, agent *Agent, spec *fleetv1.FileSpec) *fleetv1.Result {
	t.Helper()
	return call(t, agent, &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_File{File: &fleetv1.File{File: spec}}})
}

// v2GitEnv is the environment of each git run the v2 tests make, with the global and system config of git left out, so
// that the output the tests compare does not depend on the owner's config. The extra entries follow.
func v2GitEnv(extra ...string) []string {
	return append([]string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}, extra...)
}

// v2Git calls the git op spec on the agent, in the environment that v2GitEnv gives with spec's own Env after it, and
// returns the Result that answers it.
func v2Git(t *testing.T, agent *Agent, spec *fleetv1.GitSpec) *fleetv1.Result {
	t.Helper()
	spec.Env = v2GitEnv(spec.GetEnv()...)
	return call(t, agent, &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Git{Git: &fleetv1.Git{Git: spec}}})
}

// v2InitRepo makes an empty git repository in dir, which must exist.
func v2InitRepo(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "init", "-q", dir)
	cmd.Env = v2GitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init %s: %v\n%s", dir, err, out)
	}
}

// v2Refused fails the test unless res refuses its op with result_code REFUSED.
func v2Refused(t *testing.T, res *fleetv1.Result) {
	t.Helper()
	if res.GetOk() || res.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_REFUSED {
		t.Fatalf("op answered %v, want a failed Result with result_code REFUSED", res)
	}
}

// v2Absent fails the test unless nothing lies at path, so that a refused op left no file or directory behind.
func v2Absent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s exists or cannot be inspected (%v), though the op naming it was refused", path, err)
	}
}

// v2HolderDir returns the holder directory of session under stateDir.
func v2HolderDir(stateDir, session string) string {
	return filepath.Join(stateDir, holdersName, session)
}

// v2FIFOs are the FIFOs that a test follows a child through, so that the test waits on the child's steps and never on a
// clock. The child writes ready to started once it runs, and it reads a line from release before it goes on.
type v2FIFOs struct {
	started string
	release string
}

// newV2FIFOs returns v2FIFOs that lie in a new directory of the test's.
func newV2FIFOs(t *testing.T) v2FIFOs {
	t.Helper()
	dir := t.TempDir()
	g := v2FIFOs{started: filepath.Join(dir, "started"), release: filepath.Join(dir, "release")}
	for _, fifo := range []string{g.started, g.release} {
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatalf("mkfifo %s: %v", fifo, err)
		}
	}
	return g
}

// awaitStarted blocks until the child writes ready to its started FIFO. The open waits for the child's writer.
func (g v2FIFOs) awaitStarted(t *testing.T) {
	t.Helper()
	fifo, err := os.Open(g.started)
	if err != nil {
		t.Fatalf("open %s: %v", g.started, err)
	}
	data, readErr := io.ReadAll(fifo)
	if err = errors.Join(readErr, fifo.Close()); err != nil {
		t.Fatalf("read %s: %v", g.started, err)
	}
	if string(data) != "ready\n" {
		t.Fatalf("child wrote %q to its started FIFO, want ready", data)
	}
}

// releaseChild lets the child go on. It writes a line to the release FIFO, which the child reads once it blocks on it.
func (g v2FIFOs) releaseChild(t *testing.T) {
	t.Helper()
	fifo, err := os.OpenFile(g.release, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open %s: %v", g.release, err)
	}
	_, writeErr := fifo.WriteString("go\n")
	if err = errors.Join(writeErr, fifo.Close()); err != nil {
		t.Fatalf("release the child through %s: %v", g.release, err)
	}
}

// v2ReadLines returns the lines of the file at path.
func v2ReadLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// TestNodeV2OpsGitAnswersExitCodeStdoutAndStderr runs git through the agent. A run that succeeds answers with its stdout
// untrimmed and exit code 0. A run that fails answers with its exit code, stdout and stderr, as git wrote them.
func TestNodeV2OpsGitAnswersExitCodeStdoutAndStderr(t *testing.T) {
	agent, dirs := startV2Agent(t)
	repo := filepath.Join(dirs.root, "repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	v2InitRepo(t, repo)
	t.Run("success", func(t *testing.T) {
		res := v2Git(
			t,
			agent,
			&fleetv1.GitSpec{Dir: repo, Args: []string{"hash-object", "--stdin"}, Stdin: []byte("hello\n")},
		)
		got := res.GetGit()
		if !res.GetOk() || !got.GetStarted() {
			t.Fatalf("git answered %v, want a started run", res)
		}
		if got.GetExitCode() != 0 || string(got.GetStdout()) != v2HelloBlob {
			t.Fatalf(
				"git exit %d stdout %q, want exit 0 and stdout %q",
				got.GetExitCode(),
				got.GetStdout(),
				v2HelloBlob,
			)
		}
	})
	t.Run("failure with stdout and stderr", func(t *testing.T) {
		before := filepath.Join(dirs.root, "before")
		after := filepath.Join(dirs.root, "after")
		for path, text := range map[string]string{before: "a\n", after: "b\n"} {
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		// GIT_TRACE makes git write its trace to stderr, so this failure has stderr as well as stdout.
		res := v2Git(t, agent, &fleetv1.GitSpec{
			Dir:  repo,
			Args: []string{"diff", "--no-index", "--exit-code", before, after},
			Env:  []string{"GIT_TRACE=1"},
		})
		got := res.GetGit()
		if !res.GetOk() || !got.GetStarted() || got.GetExitCode() != 1 {
			t.Fatalf("git answered %v, want a started run that exited 1", res)
		}
		if !strings.Contains(string(got.GetStdout()), "\n-a\n+b\n") {
			t.Fatalf("git stdout %q, want the diff of the two files", got.GetStdout())
		}
		if !strings.Contains(string(got.GetStderr()), "trace:") {
			t.Fatalf("git stderr %q, want git's trace", got.GetStderr())
		}
	})
	t.Run("exit code 128", func(t *testing.T) {
		res := v2Git(t, agent, &fleetv1.GitSpec{Dir: repo, Args: []string{"rev-parse", "--verify", "no-such-ref"}})
		got := res.GetGit()
		if got.GetExitCode() != 128 || len(got.GetStdout()) != 0 {
			t.Fatalf("git answered %v, want exit 128 and no stdout", res)
		}
		if !strings.Contains(string(got.GetStderr()), "fatal:") {
			t.Fatalf("git stderr %q, want git's fatal message", got.GetStderr())
		}
	})
}

// TestNodeV2OpsFileReadsAnswerEachMethod runs the file ops that read a file or describe it, and checks what each answers.
// A missing path answers its fs error as an errno, and so does a rooted read of a symlink, which is not regular.
func TestNodeV2OpsFileReadsAnswerEachMethod(t *testing.T) {
	agent, dirs := startV2Agent(t)
	file := filepath.Join(dirs.root, "f")
	link := filepath.Join(dirs.root, "link")
	if err := os.WriteFile(file, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("f", link); err != nil {
		t.Fatal(err)
	}
	t.Run("read", func(t *testing.T) {
		res := v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpRead, Path: file})
		if !res.GetOk() || string(res.GetFile().GetData()) != "hello" {
			t.Fatalf("read answered %v, want the file's data", res)
		}
	})
	t.Run("read rooted", func(t *testing.T) {
		res := v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpReadRooted, Root: dirs.root, Name: "f"})
		if string(res.GetFile().GetData()) != "hello" {
			t.Fatalf("read rooted answered %v, want the file's data", res)
		}
		res = v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpReadRooted, Root: dirs.root, Name: "link"})
		if !res.GetOk() || res.GetFile().GetError() != fleetv1.FileErrno_FILE_ERRNO_NOT_REGULAR {
			t.Fatalf("read rooted of a symlink answered %v, want errno NOT_REGULAR", res)
		}
	})
	t.Run("stat", func(t *testing.T) {
		res := v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpStat, Path: file})
		info := res.GetFile().GetInfo()
		if info.GetName() != "f" || info.GetSize() != 5 {
			t.Fatalf("stat answered %v, want the file's info", res)
		}
		res = v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpStat, Path: filepath.Join(dirs.root, "missing")})
		if !res.GetOk() || res.GetFile().GetError() != fleetv1.FileErrno_FILE_ERRNO_NOT_EXIST {
			t.Fatalf("stat of a missing path answered %v, want errno NOT_EXIST", res)
		}
	})
	t.Run("lstat", func(t *testing.T) {
		res := v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpLstat, Path: link})
		mode := fs.FileMode(res.GetFile().GetInfo().GetMode())
		if mode&fs.ModeSymlink == 0 {
			t.Fatalf("lstat answered %v, want the link itself", res)
		}
	})
	t.Run("read dir and eval symlinks", func(t *testing.T) {
		res := v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpReadDir, Path: dirs.root})
		entries := res.GetFile().GetEntries()
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.GetName())
		}
		if !slices.Equal(names, []string{"f", "link"}) {
			t.Fatalf("read dir listed %v, want [f link]", names)
		}
		resolved := v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpEvalSymlinks, Path: link})
		want, err := filepath.EvalSymlinks(file)
		if err != nil {
			t.Fatal(err)
		}
		if resolved.GetFile().GetPath() != want {
			t.Fatalf("eval symlinks answered %v, want %s", resolved, want)
		}
	})
}

// TestNodeV2OpsFileWritesApplyEachMethod runs the file ops that write or remove a path, and checks what each leaves on
// disk. A write into a missing directory answers errno NOT_EXIST.
func TestNodeV2OpsFileWritesApplyEachMethod(t *testing.T) {
	agent, dirs := startV2Agent(t)
	w := filepath.Join(dirs.root, "w")
	if res := v2File(
		t,
		agent,
		&fleetv1.FileSpec{Operation: fileOpWrite, Path: w, Data: []byte("data"), Perm: 0o600},
	); !res.GetOk() {
		t.Fatalf("write: %v", res)
	}
	if got, err := os.ReadFile(w); err != nil || string(got) != "data" {
		t.Fatalf("written file = %q, %v; want data", got, err)
	}
	res := v2File(t, agent, &fleetv1.FileSpec{
		Operation: fileOpWrite, Path: filepath.Join(dirs.root, "gone", "x"), Data: []byte("x"),
	})
	if !res.GetOk() || res.GetFile().GetError() != fleetv1.FileErrno_FILE_ERRNO_NOT_EXIST {
		t.Fatalf("write into a missing directory answered %v, want errno NOT_EXIST", res)
	}
	v2FileMakesAndRemoves(t, agent, dirs, w)
}

// v2FileMakesAndRemoves runs the mkdir-all and remove-all ops under dirs.root, and checks each. w is a file that the
// test made, and that remove-all takes.
func v2FileMakesAndRemoves(t *testing.T, agent *Agent, dirs v2Dirs, w string) {
	t.Helper()
	nested := filepath.Join(dirs.root, "a", "b")
	if res := v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpMkdirAll, Path: nested, Perm: 0o700}); !res.GetOk() {
		t.Fatalf("mkdir-all: %v", res)
	}
	if info, err := os.Stat(nested); err != nil || !info.IsDir() {
		t.Fatalf("mkdir-all made no directory at %s: %v", nested, err)
	}
	if res := v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpRemoveAll, Path: w}); !res.GetOk() {
		t.Fatalf("remove-all of a file: %v", res)
	}
	v2Absent(t, w)
	if res := v2File(
		t,
		agent,
		&fleetv1.FileSpec{Operation: fileOpRemoveAll, Path: filepath.Join(dirs.root, "a")},
	); !res.GetOk() {
		t.Fatalf("remove-all: %v", res)
	}
	v2Absent(t, filepath.Join(dirs.root, "a"))
	if res := v2File(
		t,
		agent,
		&fleetv1.FileSpec{Operation: fileOpRemoveAll, Path: filepath.Join(dirs.root, "a")},
	); !res.GetOk() {
		t.Fatalf("remove-all of a missing path answered %v, want ok", res)
	}
}

// TestNodeV2OpsFileOpsAllowedInEachDir writes a file with the file op into each directory the agent allows, which shows
// that none of them is refused.
func TestNodeV2OpsFileOpsAllowedInEachDir(t *testing.T) {
	agent, dirs := startV2Agent(t)
	for _, named := range dirs.named() {
		t.Run(named.name, func(t *testing.T) {
			path := filepath.Join(named.dir, "allowed")
			spec := &fleetv1.FileSpec{Operation: fileOpWrite, Path: path, Data: []byte("ok"), Perm: 0o600}
			if res := v2File(t, agent, spec); !res.GetOk() {
				t.Fatalf("write in %s answered %v, want ok", named.dir, res)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "ok" {
				t.Fatalf("file in %s = %q, %v; want ok", named.dir, got, err)
			}
		})
	}
}

// TestNodeV2OpsRefusesPathsOutsideEachAllowedDir names a path beside each directory the agent allows, with a file op and
// a git op. Each is refused with REFUSED, and nothing it names is made.
func TestNodeV2OpsRefusesPathsOutsideEachAllowedDir(t *testing.T) {
	agent, dirs := startV2Agent(t)
	for _, named := range dirs.named() {
		t.Run(named.name, func(t *testing.T) {
			outside := v2Sibling(t, named.dir)
			t.Run("file op", func(t *testing.T) {
				res := v2File(t, agent, &fleetv1.FileSpec{
					Operation: fileOpWrite, Path: filepath.Join(outside, "f"), Data: []byte("x"),
				})
				v2Refused(t, res)
				v2Absent(t, filepath.Join(outside, "f"))
			})
			t.Run("git op", func(t *testing.T) {
				v2Refused(t, v2Git(t, agent, &fleetv1.GitSpec{Dir: outside, Args: []string{"init", "-q"}}))
				v2Absent(t, filepath.Join(outside, ".git"))
			})
		})
	}
}

// TestNodeV2OpsRefusesSymlinksOutOfRoots shows that a symlink which leads out of the agent's root is refused to a read
// and to a write.
func TestNodeV2OpsRefusesSymlinksOutOfRoots(t *testing.T) {
	agent, dirs := startV2Agent(t)
	outside := v2Sibling(t, dirs.root)
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	escape := filepath.Join(dirs.root, "escape")
	if err := os.Symlink(outside, escape); err != nil {
		t.Fatal(err)
	}
	t.Run("read through a link out", func(t *testing.T) {
		v2Refused(t, v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpRead, Path: filepath.Join(escape, "secret")}))
	})
	t.Run("write through a link out", func(t *testing.T) {
		v2Refused(t, v2File(t, agent, &fleetv1.FileSpec{
			Operation: fileOpWrite, Path: filepath.Join(escape, "made"), Data: []byte("x"), Perm: 0o600,
		}))
		v2Absent(t, filepath.Join(outside, "made"))
	})
}
