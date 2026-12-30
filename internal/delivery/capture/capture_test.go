package capture

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/vada/internal/clock"
	"github.com/joshsymonds/vada/internal/exectest"
	"github.com/joshsymonds/vada/internal/waittest"
)

// settleClock runs armed when a run starts to wait for the output of processes its command left behind. The wait ends
// at once when expire is set and never otherwise, so no test waits on real time.
type settleClock struct {
	clock.System

	armed  func()
	expire bool
}

func (c settleClock) After(time.Duration) <-chan time.Time {
	if c.armed != nil {
		c.armed()
	}
	fired := make(chan time.Time, 1)
	if c.expire {
		fired <- time.Time{}
	}
	return fired
}

// project is a private worktree with the list command of the delivery journeys.
func project(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	exectest.WriteFile(t, filepath.Join(dir, "list"), []byte("#!/bin/sh\necho \"[${1:-null}]\"\n"), 0o700)
	return dir
}

func mustRun(t *testing.T, dir string, argv ...string) Result {
	t.Helper()
	got, err := Run(t.Context(), dir, argv)
	if err != nil {
		t.Fatalf("Run(%q): %v", argv, err)
	}
	return got
}

// fifo makes a named pipe in dir, the signal between a test and the processes it runs.
func fifo(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// receive returns the value a goroutine sends, or fails once the test binary is about to time out.
func receive[T any](t *testing.T, what string, from <-chan T) T {
	t.Helper()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case v := <-from:
		return v
	case <-guard:
		t.Fatalf("still waiting for %s", what)
	}
	var none T
	return none
}

// pidsIn parses the process ids in text and kills any that the run left alive when the test ends.
func pidsIn(t *testing.T, text string, want int) []int {
	t.Helper()
	fields := strings.Fields(text)
	if len(fields) != want {
		t.Fatalf("processes reported %q, want %d ids", text, want)
	}
	pids := make([]int, len(fields))
	for i, field := range fields {
		pid, err := strconv.Atoi(field)
		if err != nil {
			t.Fatal(err)
		}
		pids[i] = pid
		t.Cleanup(func() {
			if !exectest.KilledOrGone(t, pid) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		})
	}
	return pids
}

func wantGone(t *testing.T, pids []int) {
	t.Helper()
	for i, pid := range pids {
		if !exectest.KilledOrGone(t, pid) {
			t.Errorf("process %d of the command, pid %d, outlived the run", i, pid)
		}
	}
}

// TestRunRecordsWhatHappened: a nonzero exit is an observation, and a green exit with nothing selected keeps the
// account of what was selected.
func TestRunRecordsWhatHappened(t *testing.T) {
	t.Parallel()
	dir := project(t)
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		argv []string
		text string
		exit int32
	}{
		{"wrong output", []string{"./list"}, "[null]\n", 0},
		{"control", []string{"./list", "3"}, "[3]\n", 0},
		{"zero selection", []string{"echo", "0 cases selected"}, "0 cases selected\n", 0},
		{"silent success", []string{"true"}, "", 0},
		{"failing example", []string{"sh", "-c", `test "$(./list)" = "[]"`}, "", 1},
		{"distinct exit", []string{"sh", "-c", "exit 97"}, "", 97},
		{"killed by a signal", []string{"sh", "-c", "kill -KILL $$"}, "", 128 + int32(syscall.SIGKILL)},
		{"both streams in order", []string{"sh", "-c", "echo 1; echo 2 >&2; echo 3"}, "1\n2\n3\n", 0},
		{"arguments are not shell text", []string{"echo", "$HOME; exit 3"}, "$HOME; exit 3\n", 0},
		{"no input", []string{"cat"}, "", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want := Result{Text: tc.text, ExitCode: tc.exit, Host: host}
			if got := mustRun(t, dir, tc.argv...); got != want {
				t.Fatalf("Run(%q) = %+v, want %+v", tc.argv, got, want)
			}
		})
	}
}

// TestRunUsesTheSuppliedWorktree: the command sees the directory it was given, and its effects land there.
func TestRunUsesTheSuppliedWorktree(t *testing.T) {
	t.Parallel()
	dir := project(t)
	if got := mustRun(t, dir, "sh", "-c", `echo "$PWD"; pwd -P; echo made > effect`); got.Text != dir+"\n"+dir+"\n" {
		t.Fatalf("the command ran in %q, want %q", got.Text, dir)
	}
	if made, err := os.ReadFile(filepath.Join(dir, "effect")); err != nil || string(made) != "made\n" {
		t.Fatalf("effect in the worktree = %q, %v", made, err)
	}
}

// TestRunRefusesWithoutAnExit: a command that never ran has no exit code to mistake for success.
func TestRunRefusesWithoutAnExit(t *testing.T) {
	t.Parallel()
	dir := project(t)
	tests := []struct {
		name string
		dir  string
		argv []string
		is   error
	}{
		{"no worktree", "", []string{"touch", "effect"}, nil},
		{"relative worktree", ".", []string{"touch", "effect"}, nil},
		{"missing worktree", filepath.Join(dir, "gone"), []string{"true"}, fs.ErrNotExist},
		{"worktree is a file", filepath.Join(dir, "list"), []string{"true"}, nil},
		{"no command", dir, nil, nil},
		{"empty command", dir, []string{""}, nil},
		{"absent command", dir, []string{"./absent"}, fs.ErrNotExist},
		{"already canceled", dir, []string{"touch", "effect"}, context.Canceled},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if errors.Is(tc.is, context.Canceled) {
				cancel()
			}
			got, err := Run(ctx, tc.dir, tc.argv)
			if err == nil || (tc.is != nil && !errors.Is(err, tc.is)) {
				t.Errorf("error = %v, want one matching %v", err, tc.is)
			}
			if got.ExitCode != -1 || got.Text != "" {
				t.Errorf("result = %+v, want no output and exit code -1", got)
			}
			for _, root := range []string{dir, "."} {
				if _, statErr := os.Stat(filepath.Join(root, "effect")); !errors.Is(statErr, fs.ErrNotExist) {
					t.Errorf("the refused command ran in %s: %v", root, statErr)
				}
			}
		})
	}
}

// TestRunReducesTheEnvironment gives the controller invented credentials and ambient settings. The command must see
// none of them, and what it needs to find its tools must still be there.
func TestRunReducesTheEnvironment(t *testing.T) {
	dir := project(t)
	for _, name := range []string{
		"ANTHROPIC_API_KEY", "DATABASE_URL", "EXAMPLE_SETTING", "GIT_DIR", "GIT_WORK_TREE", "SSH_AUTH_SOCK",
		"DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR", "LD_PRELOAD_EXAMPLE", "BASH_ENV", "VADA_CLOCK",
	} {
		t.Setenv(name, "withheld-example")
	}
	t.Setenv("LC_MESSAGES", "C")
	got := mustRun(t, dir, "env")
	entries := strings.Split(strings.TrimSpace(got.Text), "\n")
	for _, entry := range entries {
		// A failure names the setting only, since the test's own environment may hold real values.
		if name, value, _ := strings.Cut(entry, "="); strings.Contains(value, "withheld-example") {
			t.Errorf("the command saw %s", name)
		}
	}
	for _, want := range []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_MESSAGES=C", "PWD=" + dir, "TERM=dumb",
		"GIT_TERMINAL_PROMPT=0",
	} {
		if !slices.Contains(entries, want) {
			name, _, _ := strings.Cut(want, "=")
			t.Errorf("the command's environment lacks %s, or holds another value", name)
		}
	}
}

// TestRunRedactsOutput: a credential the command prints never reaches the result.
func TestRunRedactsOutput(t *testing.T) {
	t.Parallel()
	got := mustRun(t, project(t), "sh", "-c", "echo DB_PASSWORD=hunter2; echo kept; exit 4")
	if got.Text != "DB_PASSWORD=[redacted]\nkept\n" || !got.Redacted || got.ExitCode != 4 {
		t.Fatalf("Run = %+v, want the password masked and the rest kept", got)
	}
}

// TestRunBoundsOutput runs a command that writes past the memory bound. Its start, its end and its exit remain.
func TestRunBoundsOutput(t *testing.T) {
	t.Parallel()
	const last = "400000"
	got := mustRun(t, project(t), "sh", "-c", "seq "+last+"; exit 5")
	if !got.Truncated || got.Redacted || got.ExitCode != 5 {
		t.Errorf("truncated %t, redacted %t, exit %d; want truncated output and exit 5",
			got.Truncated, got.Redacted, got.ExitCode)
	}
	if len(got.Text) > maxText || !strings.HasPrefix(got.Text, "1\n2\n") ||
		!strings.HasSuffix(got.Text, "\n"+last+"\n") {
		t.Errorf("retained %d bytes; want at most %d holding both ends", len(got.Text), maxText)
	}
}

// TestCollectorDropsLinesCutByTheMemoryBound puts a credential across both edges of the bytes the collector drops,
// split near its start, in its middle and near its end.
func TestCollectorDropsLinesCutByTheMemoryBound(t *testing.T) {
	t.Parallel()
	const secret = "ghp_EXAMPLE0123456789abcdefABCDEF0123"
	for _, shift := range []int{1, len(secret) / 2, len(secret) - 1} {
		// Only the line holding each edge is long, so the redacted ends are short and nothing hides the edge.
		mask := "password=" + strings.Repeat("x", maxRaw/2-len("first\npassword=\n")-shift) + "\n"
		out := "first\n" + mask + secret + strings.Repeat(".", 3*len(secret)) + secret + "\n" + mask + "last\n"
		var c collector
		for chunk := range slices.Chunk([]byte(out), 1000+shift) {
			if n, err := c.Write(chunk); n != len(chunk) || err != nil {
				t.Fatalf("Write = %d, %v", n, err)
			}
		}
		got := c.result()
		want := "first\npassword=[redacted]\n" + omitted + "password=[redacted]\nlast\n"
		if got.Text != want || !got.Truncated || !got.Redacted {
			t.Fatalf("shift %d: %+v, want %q", shift, got, want)
		}
	}
}

// TestOutputFinishTakesWhatWasWritten: a process still holding the pipe cannot hold back the end of the reading, and
// what was written before that end is kept, whether or not the reader had reached it.
func TestOutputFinishTakesWhatWasWritten(t *testing.T) {
	t.Parallel()
	for range 100 {
		file, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = writer.WriteString("written\n"); err != nil {
			t.Fatal(err)
		}
		written := follow(file)
		if err = written.finish(); err != nil {
			t.Fatal(err)
		}
		if got := written.text.result().Text; got != "written\n" {
			t.Fatalf("output = %q, want what was written before the end", got)
		}
		if err = errors.Join(file.Close(), writer.Close()); err != nil {
			t.Fatal(err)
		}
	}
}

// TestRunWaitsForTheLastOutput: a process the command leaves behind can still hold its output, as tee does in a
// process substitution. The run takes output that arrives while it waits.
func TestRunWaitsForTheLastOutput(t *testing.T) {
	t.Parallel()
	dir := project(t)
	gate := fifo(t, dir, "gate")
	c := settleClock{armed: func() {
		if err := os.WriteFile(gate, []byte("go\n"), 0o600); err != nil {
			t.Error(err)
		}
	}}
	got, err := run(t.Context(), c, dir, []string{"sh", "-c", "(read -r x < gate; echo late) & echo early"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "early\nlate\n" || got.Truncated {
		t.Fatalf("run = %+v, want both lines, complete", got)
	}
}

// TestRunStopsWhatTheCommandLeftBehind: once the command exits, nothing it started keeps the worktree busy, in its
// session or out of it. Each process reports its id and passes a gate before the command exits.
func TestRunStopsWhatTheCommandLeftBehind(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, script string
		truncated    bool
	}{
		{
			"job ignoring signals",
			`sh -c 'trap "" HUP TERM INT; echo $$; echo > gate; while :; do sleep 1000; done' &`,
			true,
		},
		{"daemon in its own session", `setsid sh -c 'echo $$; echo > gate; exec sleep 1000' &`, true},
		{
			"job without its environment",
			`env -i "$(command -v sh)" -c 'echo $$; echo > gate; read -r x < never' &`,
			true,
		},
		{
			"daemon with its output closed",
			`setsid sh -c 'echo $$ > pid; echo > gate; exec sleep 1000' > log 2>&1 &`,
			false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := project(t)
			fifo(t, dir, "gate")
			fifo(t, dir, "never")
			argv := []string{"sh", "-c", tc.script + "\nread -r x < gate; test ! -e pid || cat pid; exit 6"}
			got, err := run(t.Context(), settleClock{expire: tc.truncated}, dir, argv)
			if err != nil {
				t.Fatal(err)
			}
			if got.ExitCode != 6 || got.Truncated != tc.truncated {
				t.Errorf("exit %d, truncated %t; want 6 and %t", got.ExitCode, got.Truncated, tc.truncated)
			}
			wantGone(t, pidsIn(t, got.Text, 1))
		})
	}
}

// TestRunCanceled stops a tree that ignores polite signals. The run reports the cancellation, keeps what was printed,
// and leaves no process, even one that dropped both the command's session and its environment.
func TestRunCanceled(t *testing.T) {
	t.Parallel()
	dir := project(t)
	ready := fifo(t, dir, "ready")
	fifo(t, dir, "never")
	const script = `trap "" HUP TERM INT
echo password=hunter2
echo $$ > pids
sh -c 'echo $$ >> pids; echo > job; exec sleep 1000' &
read -r x < job
setsid sh -c 'echo $$ >> pids; echo > daemon; exec sleep 1000' &
read -r x < daemon
env -i "$(command -v setsid)" "$(command -v sh)" -c 'echo $$ >> pids; echo > bare; read -r x < never' &
read -r x < bare
echo > ready
wait`
	for _, name := range []string{"job", "daemon", "bare"} {
		fifo(t, dir, name)
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	type outcome struct {
		result Result
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := run(ctx, settleClock{}, dir, []string{"sh", "-c", script})
		done <- outcome{result, err}
	}()
	started := make(chan error, 1)
	go func() {
		_, err := os.ReadFile(ready)
		started <- err
	}()
	if err := receive(t, "the process tree", started); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join(dir, "pids"))
	if err != nil {
		t.Fatal(err)
	}
	pids := pidsIn(t, string(text), 4)
	withdrawn := errors.New("authorization withdrawn")
	cancel(withdrawn)
	got := receive(t, "the canceled run", done)
	if !errors.Is(got.err, withdrawn) {
		t.Errorf("error = %v, want the cause of the cancellation", got.err)
	}
	if got.result.Text != "password=[redacted]\n" || !got.result.Truncated || !got.result.Redacted {
		t.Errorf("result = %+v, want the output so far, redacted and marked incomplete", got.result)
	}
	if want := 128 + int32(syscall.SIGKILL); got.result.ExitCode != want {
		t.Errorf("exit = %d, want %d", got.result.ExitCode, want)
	}
	wantGone(t, pids)
}

// TestRunCanceledAfterTheCommandExited: the command's exit was observed, so the cancellation only ends the wait for
// what it left behind.
func TestRunCanceledAfterTheCommandExited(t *testing.T) {
	t.Parallel()
	dir := project(t)
	fifo(t, dir, "gate")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	got, err := run(ctx, settleClock{armed: cancel}, dir,
		[]string{"sh", "-c", `sh -c 'echo $$; echo > gate; exec sleep 1000' & read -r x < gate; exit 3`})
	if err != nil || got.ExitCode != 3 || !got.Truncated {
		t.Fatalf("run = %+v, %v; want exit 3 with its output marked incomplete", got, err)
	}
	wantGone(t, pidsIn(t, got.Text, 1))
}

func TestBindingRedaction(t *testing.T) {
	const line = "TestBuild1 passed: 1 failure in build/parser_test.go:11"
	var c collector
	c.Write([]byte("using tok-9f8e7d6c5b\n" + line))
	r := c.result("tok", "tok-9f8e7d6c5b", "1", "as", "ld", "ar")
	if strings.Contains(r.Text, "9f8e") || !strings.Contains(r.Text, "TestBuild1 passed") ||
		!strings.Contains(r.Text, "build/parser_test.go:11") {
		t.Fatal(r)
	}
}

// A progress callback can still be persisting the last line after the writer
// has exited. Expiring the grace period must not invalidate the observation.
func TestExitWhileReportingProgress(t *testing.T) {
	t.Parallel()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	started, resume := make(chan struct{}), make(chan struct{})
	written := followOutput(reader, Environment{Progress: func(Result) {
		close(started)
		<-resume
	}})
	if _, err = writer.WriteString("v2\n"); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	<-started
	waited := make(chan error, 1)
	waited <- nil
	tree := processTree{root: -1, mark: newMark()}
	seen, err := await(t.Context(), settleClock{expire: true}, waited, written, tree)
	close(resume)
	if err = errors.Join(err, written.finish()); err != nil {
		t.Fatal(err)
	}
	if !seen.exit || !seen.output || written.text.result().Text != "v2\n" {
		t.Fatalf("lost a complete observation while recording progress: %+v", seen)
	}
}
