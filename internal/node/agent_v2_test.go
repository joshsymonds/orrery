package node

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/exectest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// v2GateLimit is the limit of each gate the v2 tests launch. A gate with a limit keeps its session directory once its
// child ends, so the tests need one. The limit is the holder's own timer, which no test waits on. It is far longer than any
// test runs, so the timer never ends a child early.
const v2GateLimit = 24 * time.Hour

// v2HelloBlob is the object name git gives the blob of "hello\n".
const v2HelloBlob = "ce013625030ba8dba906f756967f9e9ca394464a\n"

// v2HeldScript is the child of the gate tests that must keep running: it writes ready to $STARTED once it runs, blocks
// until a line arrives on $RELEASE, prints done and exits 0.
const v2HeldScript = `trap "exit 0" QUIT; echo ready > "$STARTED"; read -r _ < "$RELEASE"; echo done; exit 0`

// v2LeftoverScript is the child of the leftovers test: it leaves a sleep running in its process group, records the
// sleep's pid in $MEMBER, and then waits as v2HeldScript does.
const v2LeftoverScript = `sleep 600 >/dev/null 2>&1 & echo "$!" > "$MEMBER"; ` +
	`echo ready > "$STARTED"; read -r _ < "$RELEASE"; exit 0`

// v2CarryScript is the child of the launch test: it records its argv, its $MARK and its directory in $RECORD, writes a
// 37-byte line to stdout, and then waits as v2HeldScript does before it prints done.
const v2CarryScript = `printf '%s\n' "$0" "$@" > "$RECORD"; printf '%s\n' "$MARK" "$(pwd -P)" >> "$RECORD"; ` +
	`printf '0123456789abcdefghijklmnopqrstuvwxyz\n'; echo ready > "$STARTED"; ` +
	`read -r _ < "$RELEASE"; echo done; exit 0`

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

// v2GateSpec returns the GateSpec that runs script under session in stateDir, in dir, with the FIFOs of g in its
// environment.
func v2GateSpec(dir, stateDir string, g v2Gate, session, script string) *fleetv1.GateSpec {
	return &fleetv1.GateSpec{
		StateDir: stateDir,
		Session:  session,
		Path:     "/bin/sh",
		Args:     []string{"-c", script},
		Dir:      dir,
		Env: []string{
			"PATH=" + os.Getenv("PATH"),
			"STARTED=" + g.started,
			"RELEASE=" + g.release,
			"MEMBER=" + g.member,
		},
		Limit: int64(v2GateLimit),
	}
}

// v2Launch launches the gate that spec describes on the agent, and fails the test when the launch is refused.
func v2Launch(t *testing.T, agent *Agent, spec *fleetv1.GateSpec) {
	t.Helper()
	if res := call(t, agent, v2GateLaunchWork(spec)); !res.GetOk() {
		t.Fatalf("gate launch %s: %v", spec.GetSession(), res)
	}
}

// v2GateLaunchWork returns the gate-launch Work of answerID that starts the gate spec describes.
func v2GateLaunchWork(spec *fleetv1.GateSpec) *fleetv1.Work {
	return &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_GateLaunch{GateLaunch: &fleetv1.GateLaunch{Gate: spec}}}
}

// v2Gate is a gate child that a test follows through FIFOs, so that the test waits on the child's steps and never on a
// clock. The child writes ready to started once it runs, and it reads a line from release before it goes on. It writes
// its pid to member, when its script does.
type v2Gate struct {
	started string
	release string
	member  string
}

// newV2Gate returns a v2Gate whose FIFOs and member file lie in a new directory of the test's.
func newV2Gate(t *testing.T) v2Gate {
	t.Helper()
	dir := t.TempDir()
	g := v2Gate{
		started: filepath.Join(dir, "started"),
		release: filepath.Join(dir, "release"),
		member:  filepath.Join(dir, "member"),
	}
	for _, fifo := range []string{g.started, g.release} {
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatalf("mkfifo %s: %v", fifo, err)
		}
	}
	return g
}

// awaitStarted blocks until the child writes ready to its started FIFO. The open waits for the child's writer.
func (g v2Gate) awaitStarted(t *testing.T) {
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
func (g v2Gate) releaseChild(t *testing.T) {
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

// v2FakeScope returns a systemd-run that records its argv in a file and then runs the program that follows its --unit
// argument, and a systemctl beside it that stops nothing. It returns the systemd-run's path and the record's path.
func v2FakeScope(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	record := filepath.Join(dir, "argv")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > '" + record + "'\n" +
		"while [ $# -gt 0 ] && [ \"$1\" != \"--unit\" ]; do shift; done\n" +
		"shift 2\n" +
		"exec \"$@\"\n"
	run := filepath.Join(dir, "systemd-run")
	exectest.WriteFile(t, run, []byte(script), 0o700)
	exectest.WriteFile(t, filepath.Join(dir, "systemctl"), []byte("#!/bin/sh\nexit 0\n"), 0o700)
	return run, record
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

// v2ReadPID returns the pid that the child wrote to the member file at path.
func v2ReadPID(t *testing.T, path string) int {
	t.Helper()
	lines := v2ReadLines(t, path)
	var pid int
	if _, err := fmt.Sscan(lines[0], &pid); err != nil {
		t.Fatalf("pid in %s: %v", path, err)
	}
	return pid
}

// v2Argv returns the argv of the process with pid, as /proc reports it.
func v2Argv(t *testing.T, pid int) []string {
	t.Helper()
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		t.Fatalf("read the argv of %d: %v", pid, err)
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
}

// v2FlagValue returns the argument that follows flag in argv, and whether argv holds flag with one.
func v2FlagValue(argv []string, flag string) (string, bool) {
	i := slices.Index(argv, flag)
	if i < 0 || i+1 >= len(argv) {
		return "", false
	}
	return argv[i+1], true
}

// v2WaitExit blocks until process pid has exited, or has been reaped. The kernel reports an exit through the process's
// pidfd, so the wait does not poll.
func v2WaitExit(t *testing.T, pid int) {
	t.Helper()
	fd, err := unix.PidfdOpen(pid, 0)
	if errors.Is(err, unix.ESRCH) {
		return
	}
	if err != nil {
		t.Fatalf("pidfd_open %d: %v", pid, err)
	}
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		_, err = unix.Poll(fds, -1)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err = errors.Join(err, unix.Close(fd)); err != nil {
		t.Fatalf("wait for process %d to exit: %v", pid, err)
	}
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
// disk. A write into a missing directory answers ERRNO NOT_EXIST, and a symlink over an existing path answers EXIST.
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
	made := v2File(
		t,
		agent,
		&fleetv1.FileSpec{Operation: fileOpSymlink, Target: "w", Path: filepath.Join(dirs.root, "made")},
	)
	if !made.GetOk() || made.GetFile() == nil {
		t.Fatalf("symlink: %v", made)
	}
	if target, err := os.Readlink(filepath.Join(dirs.root, "made")); err != nil || target != "w" {
		t.Fatalf("link points to %q, %v; want w", target, err)
	}
	again := v2File(
		t,
		agent,
		&fleetv1.FileSpec{Operation: fileOpSymlink, Target: "w", Path: filepath.Join(dirs.root, "made")},
	)
	if !again.GetOk() || again.GetFile().GetError() != fleetv1.FileErrno_FILE_ERRNO_EXIST {
		t.Fatalf("symlink over an existing link answered %v, want errno EXIST", again)
	}
	v2FileMakesAndRemoves(t, agent, dirs, w)
}

// v2FileMakesAndRemoves runs the mkdir-temp, mkdir-all, remove and remove-all ops under dirs.root, and checks each. w is
// a file that the test made, and that remove takes.
func v2FileMakesAndRemoves(t *testing.T, agent *Agent, dirs v2Dirs, w string) {
	t.Helper()
	temp := v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpMkdirTemp, Path: dirs.root, Pattern: "t-*"})
	if !temp.GetOk() || temp.GetFile() == nil || filepath.Dir(temp.GetFile().GetPath()) != dirs.root {
		t.Fatalf("mkdir-temp answered %v, want a directory in %s", temp, dirs.root)
	}
	if info, err := os.Stat(temp.GetFile().GetPath()); err != nil || !info.IsDir() {
		t.Fatalf("mkdir-temp made no directory at %s: %v", temp.GetFile().GetPath(), err)
	}
	nested := filepath.Join(dirs.root, "a", "b")
	if res := v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpMkdirAll, Path: nested, Perm: 0o700}); !res.GetOk() {
		t.Fatalf("mkdir-all: %v", res)
	}
	if info, err := os.Stat(nested); err != nil || !info.IsDir() {
		t.Fatalf("mkdir-all made no directory at %s: %v", nested, err)
	}
	if res := v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpRemove, Path: w}); !res.GetOk() {
		t.Fatalf("remove: %v", res)
	}
	v2Absent(t, w)
	again := v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpRemove, Path: w})
	if !again.GetOk() || again.GetFile().GetError() != fleetv1.FileErrno_FILE_ERRNO_NOT_EXIST {
		t.Fatalf("remove of a missing file answered %v, want errno NOT_EXIST", again)
	}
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

// TestNodeV2OpsRefusesPathsOutsideEachAllowedDir names a path beside each directory the agent allows, with a file op, a
// git op and a gate launch. Each is refused with REFUSED, and nothing it names is made.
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
			t.Run("gate launch", func(t *testing.T) {
				spec := v2GateSpec(outside, dirs.state, newV2Gate(t), "refused", "exit 0")
				v2Refused(t, call(t, agent, v2GateLaunchWork(spec)))
				v2Absent(t, v2HolderDir(dirs.state, "refused"))
			})
		})
	}
}

// TestNodeV2OpsRefusesSymlinksOutOfRoots shows that a symlink which leads out of the agent's root is refused, as is a new
// symlink whose target lies outside, whether the target is absolute or climbs out with "..". A symlink that stays inside
// the root is allowed.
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
	t.Run("absolute target out", func(t *testing.T) {
		link := filepath.Join(dirs.root, "abs")
		v2Refused(t, v2File(t, agent, &fleetv1.FileSpec{
			Operation: fileOpSymlink, Target: filepath.Join(outside, "secret"), Path: link,
		}))
		v2Absent(t, link)
	})
	t.Run("relative target climbing out", func(t *testing.T) {
		link := filepath.Join(dirs.root, "climb")
		target := "../" + filepath.Base(outside) + "/secret"
		v2Refused(t, v2File(t, agent, &fleetv1.FileSpec{Operation: fileOpSymlink, Target: target, Path: link}))
		v2Absent(t, link)
	})
	t.Run("target inside the root", func(t *testing.T) {
		res := v2File(t, agent, &fleetv1.FileSpec{
			Operation: fileOpSymlink, Target: "x", Path: filepath.Join(dirs.root, "inner"),
		})
		if !res.GetOk() {
			t.Fatalf("symlink inside the root answered %v, want ok", res)
		}
	})
}

// TestNodeV2OpsRefusesGateStateDirOutside launches a gate whose state directory lies outside the agent's allowed
// directories, and it is refused, so the holder directory the launch would have made does not exist.
func TestNodeV2OpsRefusesGateStateDirOutside(t *testing.T) {
	agent, dirs := startV2Agent(t)
	outside := v2Sibling(t, dirs.state)
	spec := v2GateSpec(dirs.root, outside, newV2Gate(t), "lost", "exit 0")
	v2Refused(t, call(t, agent, v2GateLaunchWork(spec)))
	v2Absent(t, v2HolderDir(outside, "lost"))
}

// TestNodeV2OpsGateLaunchCarriesLaunchAndAnswersExitRecord launches a gate with argv, env, a directory, a tail and a scope.
// It checks each in what the child and the holder show, refuses a second launch of the live session, and then reads the
// exit record that the child's end left.
func TestNodeV2OpsGateLaunchCarriesLaunchAndAnswersExitRecord(t *testing.T) {
	agent, dirs := startV2Agent(t)
	g := newV2Gate(t)
	scope, scopeRecord := v2FakeScope(t)
	work := filepath.Join(dirs.root, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dirs.root, "record")
	const session = "carried"
	spec := v2GateSpec(work, dirs.state, g, session, v2CarryScript)
	spec.Args = []string{"-c", v2CarryScript, "argv0", "one two", "three"}
	spec.Env = append(spec.Env, "RECORD="+record, "MARK=carried")
	spec.Tail = 8
	spec.Scope = scope
	v2Launch(t, agent, spec)
	dir := v2HolderDir(dirs.state, session)
	g.awaitStarted(t)
	v2CheckCarried(t, record, work, session, scopeRecord, dir)
	v2RefuseLiveLaunch(t, agent, spec, dir)
	g.releaseChild(t)
	v2WaitExit(t, v2HolderPID(t, dir))
	v2CheckExited(t, agent, dir)
}

// v2Pids returns the pids record of the holder directory dir.
func v2Pids(t *testing.T, dir string) holder.Pids {
	t.Helper()
	pids, err := holder.ReadPids(dir)
	if err != nil {
		t.Fatalf("pids record of %s: %v", dir, err)
	}
	return pids
}

// v2HolderPID returns the pid of the holder of the directory dir.
func v2HolderPID(t *testing.T, dir string) int {
	t.Helper()
	return v2Pids(t, dir).Holder
}

// v2CheckCarried checks what a gate launch carried, as the child and the holder show it: the child's argv, its env and its
// directory, the holder's gate limit and tail, and the unit of the scope the holder ran in.
func v2CheckCarried(t *testing.T, record, work, session, scopeRecord, dir string) {
	t.Helper()
	workDir, err := filepath.EvalSymlinks(work)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"argv0", "one two", "three", "carried", workDir}
	if got := v2ReadLines(t, record); !slices.Equal(got, want) {
		t.Fatalf("child recorded %q, want its argv, env and directory %q", got, want)
	}
	argv := v2Argv(t, v2HolderPID(t, dir))
	if limit, ok := v2FlagValue(argv, "--gate-limit"); !ok || limit != "86400" {
		t.Fatalf("holder argv %q has gate limit %q, want 86400", argv, limit)
	}
	if tail, ok := v2FlagValue(argv, "--gate-tail"); !ok || tail != "8" {
		t.Fatalf("holder argv %q has gate tail %q, want 8", argv, tail)
	}
	unit, ok := v2FlagValue(v2ReadLines(t, scopeRecord), "--unit")
	if !ok || !strings.HasPrefix(unit, "orrery-hold-"+session+"-") {
		t.Fatalf("scope was given unit %q, want a unit of session %s", unit, session)
	}
}

// v2RefuseLiveLaunch launches spec again while the holder of its session lives, and checks that the launch answers
// HOLDER_LIVE and that the live holder keeps running.
func v2RefuseLiveLaunch(t *testing.T, agent *Agent, spec *fleetv1.GateSpec, dir string) {
	t.Helper()
	res := call(t, agent, v2GateLaunchWork(spec))
	wantCode(t, res, fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE)
	if live, err := holder.Live(dir); err != nil || !live {
		t.Fatalf("holder live = %v, %v after the HOLDER_LIVE answer; want the holder still live", live, err)
	}
}

// v2CheckExited checks the exit record that the child's end left in dir: the child exited by itself with status 0, and the
// record keeps the last 8 bytes of its stdout, as its gate tail asks.
func v2CheckExited(t *testing.T, agent *Agent, dir string) {
	t.Helper()
	res := call(t, agent, &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_ExitRecord{
		ExitRecord: &fleetv1.ExitRecord{HolderDir: dir},
	}})
	exit := res.GetExitRecord()
	if !res.GetOk() || !exit.GetWritten() {
		t.Fatalf("exit-record answered %v, want the record", res)
	}
	if exit.GetExit().GetExitReason() != fleetv1.ExitReason_EXIT_REASON_EXITED || exit.GetExit().GetCode() != 0 ||
		exit.GetExit().GetStdout() != "yz\ndone\n" {
		t.Fatalf("exit record = %v, want exited with status 0 and the 8-byte stdout tail", exit.GetExit())
	}
}

// TestNodeV2OpsKillsLeftoversOfGateChild leaves a process running in a gate child's process group. It kills the gate's
// holder first, so the holder does not kill the group when its child ends. The kill-leftovers op then kills the process.
func TestNodeV2OpsKillsLeftoversOfGateChild(t *testing.T) {
	agent, dirs := startV2Agent(t)
	g := newV2Gate(t)
	const session = "leftovers"
	v2Launch(t, agent, v2GateSpec(dirs.root, dirs.state, g, session, v2LeftoverScript))
	dir := v2HolderDir(dirs.state, session)
	g.awaitStarted(t)
	member := v2ReadPID(t, g.member)
	t.Cleanup(func() {
		if err := syscall.Kill(member, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Errorf("kill member %d at cleanup: %v", member, err)
		}
	})
	pids := v2Pids(t, dir)
	if err := syscall.Kill(pids.Holder, syscall.SIGKILL); err != nil {
		t.Fatalf("kill holder %d: %v", pids.Holder, err)
	}
	v2WaitExit(t, pids.Holder)
	g.releaseChild(t)
	v2WaitExit(t, pids.Child)
	if exectest.KilledOrGone(t, member) {
		t.Fatalf("member %d is gone though its holder died without signaling the group", member)
	}
	killWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_KillLeftovers{
		KillLeftovers: &fleetv1.KillLeftovers{HolderDir: dir},
	}}
	if res := call(t, agent, killWork); !res.GetOk() {
		t.Fatalf("kill-leftovers: %v", res)
	}
	// The kill is queued once kill-leftovers answers, so the member reads as killed at once, without a wait that a missing
	// kill would never end.
	if !exectest.KilledOrGone(t, member) {
		t.Fatalf("kill-leftovers left member %d running", member)
	}
}

// TestNodeV2OpsGateStopLeavesDirAndClearRemovesIt stops a running gate, which leaves its directory with the exit record of
// the stop. Clear then removes the directory, and the record with it.
func TestNodeV2OpsGateStopLeavesDirAndClearRemovesIt(t *testing.T) {
	agent, dirs := startV2Agent(t)
	g := newV2Gate(t)
	const session = "stopped"
	v2Launch(t, agent, v2GateSpec(dirs.root, dirs.state, g, session, v2HeldScript))
	dir := v2HolderDir(dirs.state, session)
	g.awaitStarted(t)
	stopWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_GateStop{GateStop: &fleetv1.GateStop{HolderDir: dir}}}
	if res := call(t, agent, stopWork); !res.GetOk() {
		t.Fatalf("gate-stop: %v", res)
	}
	if _, err := os.Lstat(dir); err != nil {
		t.Fatalf("gate-stop removed %s: %v", dir, err)
	}
	exitWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_ExitRecord{
		ExitRecord: &fleetv1.ExitRecord{HolderDir: dir},
	}}
	stopped := call(t, agent, exitWork).GetExitRecord()
	if !stopped.GetWritten() || stopped.GetExit().GetExitReason() != fleetv1.ExitReason_EXIT_REASON_STOPPED {
		t.Fatalf("exit record after gate-stop = %v, want a stopped record", stopped)
	}
	clearWork := &fleetv1.Work{
		Id:   answerID,
		Kind: &fleetv1.Work_GateClear{GateClear: &fleetv1.GateClear{HolderDir: dir}},
	}
	if res := call(t, agent, clearWork); !res.GetOk() {
		t.Fatalf("gate-clear: %v", res)
	}
	v2Absent(t, dir)
	if res := call(t, agent, exitWork); res.GetExitRecord().GetWritten() {
		t.Fatalf("exit record of a cleared directory = %v, want none", res.GetExitRecord())
	}
}

// TestNodeV2OpsHolderAliveFollowsHolder answers whether the holder of a gate lives. It does while the gate runs, and does
// not once the gate is stopped.
func TestNodeV2OpsHolderAliveFollowsHolder(t *testing.T) {
	agent, dirs := startV2Agent(t)
	g := newV2Gate(t)
	const session = "alive"
	v2Launch(t, agent, v2GateSpec(dirs.root, dirs.state, g, session, v2HeldScript))
	dir := v2HolderDir(dirs.state, session)
	g.awaitStarted(t)
	aliveWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_HolderAlive{
		HolderAlive: &fleetv1.HolderAlive{HolderDir: dir},
	}}
	if res := call(t, agent, aliveWork); !res.GetOk() || !res.GetHolderAlive().GetAlive() {
		t.Fatalf("holder-alive of a running gate = %v, want alive", res)
	}
	stopWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_GateStop{GateStop: &fleetv1.GateStop{HolderDir: dir}}}
	if res := call(t, agent, stopWork); !res.GetOk() {
		t.Fatalf("gate-stop: %v", res)
	}
	if res := call(t, agent, aliveWork); !res.GetOk() || res.GetHolderAlive().GetAlive() {
		t.Fatalf("holder-alive after gate-stop = %v, want not alive", res)
	}
}

// TestNodeV2OpsProcessAliveMatchesPidAndStart checks processes against their pid and start time on this machine. The test's
// own process is alive under its own start time and not under another, and a process that has exited is not alive.
func TestNodeV2OpsProcessAliveMatchesPidAndStart(t *testing.T) {
	agent, _ := startV2Agent(t)
	alive := func(p int, s int64) bool {
		work := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_ProcessAlive{
			ProcessAlive: &fleetv1.ProcessAlive{Pid: int64(p), Start: s},
		}}
		return call(t, agent, work).GetProcessAlive().GetAlive()
	}
	self := os.Getpid()
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", self))
	if err != nil {
		t.Fatal(err)
	}
	start, err := procStart(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if !alive(self, start) {
		t.Fatalf("process %d is not alive under its own start time %d", self, start)
	}
	if alive(self, start+1) {
		t.Fatalf("process %d is alive under start time %d, which is not its own", self, start+1)
	}
	done := exec.CommandContext(t.Context(), "true")
	if err = done.Run(); err != nil {
		t.Fatal(err)
	}
	if alive(done.Process.Pid, 1) {
		t.Fatalf("exited process %d is alive", done.Process.Pid)
	}
}
