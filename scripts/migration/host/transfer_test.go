//go:build linux

package handoff_test

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/vada/internal/holder"
)

const session = "b352d4ea5bff4b5484729bfc458eb63a"

// A tick from the parent triggers the production watchDir check. Each
// rearm confirms that the holder still recognizes its own lock.
type watchClock struct {
	ticks chan time.Time
}

func (c watchClock) After(time.Duration) <-chan time.Time {
	_, _ = os.Stdout.Write([]byte{'!'})
	return c.ticks
}

// TestFixtureHolder runs in its own process so PID, child lineage, socket
// credentials, lock lifetime and eventual process exit are all real.
func TestFixtureHolder(t *testing.T) {
	if os.Getenv("FIXTURE_HOLDER") != session {
		t.Skip("subprocess")
	}
	dir, err := os.Getwd()
	check(t, err)
	shell, err := exec.LookPath("sh")
	check(t, err)
	clock := watchClock{ticks: make(chan time.Time)}
	go func() {
		var tick [1]byte
		for {
			if _, readErr := io.ReadFull(os.Stdin, tick[:]); readErr != nil {
				return
			}
			clock.ticks <- time.Time{}
		}
	}()
	_, err = holder.Run(t.Context(), holder.Config{
		Dir: dir, Session: session, Clock: clock, Spool: holder.SpoolConfig{SegmentBytes: 4},
		Child: holder.ChildConfig{
			Path: shell, Clock: holder.SystemClock{},
			Args: []string{"-c", `while read -r line; do
				echo "$line" >> "$CODEX_HOME/$ORRERY_SESSION" || exit 1
				echo "$line"
				[ "$line" != end ] || exit 0
			done`},
		},
	})
	check(t, err)
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T, dir string) (*exec.Cmd, func()) {
	t.Helper()
	binary := os.Getenv("VADA_HANDOFF_FIXTURE_BINARY")
	if binary == "" {
		var err error
		binary, err = os.Executable()
		check(t, err)
	}
	cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestFixtureHolder$")
	cmd.Dir, cmd.Stderr = dir, os.Stderr
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "FIXTURE_HOLDER=" + session,
		"ORRERY_SESSION=" + session, "CODEX_HOME=" + filepath.Join(dir, "../..", "codex-home"),
	}
	in, err := cmd.StdinPipe()
	check(t, err)
	out, err := cmd.StdoutPipe()
	check(t, err)
	check(t, cmd.Start())
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	armed := func() {
		t.Helper()
		var b [1]byte
		_, readErr := io.ReadFull(out, b[:])
		check(t, readErr)
		if b[0] != '!' {
			t.Fatal("holder did not arm watch")
		}
	}
	armed()
	return cmd, func() {
		t.Helper()
		_, writeErr := in.Write([]byte{1})
		check(t, writeErr)
		armed()
	}
}

func TestHandoff(t *testing.T) {
	for _, action := range []string{"seal", "rollback", "offline-exit"} {
		t.Run(action, func(t *testing.T) {
			runHandoff(t, action)
		})
	}
}

// Keep the Unix socket below sun_path even under a long test runner TMPDIR.
func shortRoot() (string, error) {
	dir, err := os.MkdirTemp("/dev/shm", "transfer-")
	if err != nil {
		dir, err = os.MkdirTemp("/tmp", "transfer-")
	}
	if err != nil {
		return "", fmt.Errorf("create short root: %w", err)
	}
	return dir, nil
}

func runHandoff(t *testing.T, action string) {
	t.Helper()
	root, err := shortRoot()
	check(t, err)
	t.Cleanup(func() { os.RemoveAll(root) })
	old := filepath.Join(root, "s", "orrery", "holders", session)
	next := filepath.Join(root, "s", "vada", "holders", session)
	for _, dir := range []string{old, root + "/c", root + "/r", root + "/s/orrery/codex-home"} {
		check(t, os.MkdirAll(dir, 0o700))
	}
	check(t, os.WriteFile(filepath.Join(old, "scope.nonce"), []byte("1234567890abcdef"), 0o600))
	transfer := func(op, refusal string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "python3", "-B", "transfer.py", op,
			"--state-home", root+"/s", "--config-home", root+"/c", "--runtime-dir", root+"/r", "--fenced", "--drained")
		if op == "apply" && refusal == "" {
			cmd.Args = append(cmd.Args, "--preserve-live")
		}
		output, failure := cmd.CombinedOutput()
		if (failure != nil) != (refusal != "") || !strings.Contains(string(output), refusal) {
			t.Fatalf("%s: %v\n%s", op, failure, output)
		}
	}
	server, tick := fixture(t, old)
	original, err := holder.ReadPids(old)
	check(t, err)
	sock := filepath.Join(old, holder.SocketName)
	info, err := os.Stat(sock)
	check(t, err)
	conn, err := holder.Dial(t.Context(), sock)
	check(t, err)
	_, err = conn.Attach(0)
	check(t, err)
	check(t, conn.Write("prompt-1", []byte("one\ntwo\n")))
	var output string
	var written bool
	for !written || len(output) < 8 {
		frame, readErr := conn.Read()
		check(t, readErr)
		written = written || (frame.Type == holder.TypeWritten && frame.ID == "prompt-1")
		output += string(frame.Data)
	}
	check(t, conn.Ack(4, 4, nil))
	check(t, conn.Close())
	transfer("plan", "")
	transfer("apply", "live holders require temporary paths")
	tick()
	transfer("apply", "")
	tick()
	transfer("verify", "")
	now, err := os.Stat(filepath.Join(next, holder.SocketName))
	check(t, err)
	if !os.SameFile(now, info) {
		t.Fatal("socket replaced")
	}
	if action == "offline-exit" {
		// The old holder still writes the exit record through its original
		// path while no node is present to receive it.
		peer, dialErr := holder.Dial(t.Context(), sock)
		check(t, dialErr)
		_, attachErr := peer.Attach(4)
		check(t, attachErr)
		check(t, peer.Write("prompt-2", []byte("end\n")))
		check(t, server.Wait())
		check(t, peer.Close())
		transfer("verify", "")
		gone, openErr := holder.OpenGone(next, 4)
		check(t, openErr)
		tail, readErr := io.ReadAll(gone.Stdout())
		check(t, readErr)
		check(t, gone.Wait())
		if string(tail) != "two\nend\n" {
			t.Fatalf("lost detached tail %q", tail)
		}
		transfer("seal", "")
		transfer("finish", "")
		return
	}
	transfer(action, "")
	if action == "rollback" {
		next = old
		tick()
	} else {
		transfer("rollback", "rollback unavailable")
		transfer("finish", "still live")
	}
	pids, err := holder.ReadPids(next)
	check(t, err)
	if original != pids || pids.Holder != server.Process.Pid {
		t.Fatalf("processes changed from %+v to %+v", original, pids)
	}
	process, ids, err := holder.Reattach(t.Context(), next, 4, holder.WireVersion)
	check(t, err)
	if !slices.Equal(ids, []string{"prompt-1"}) {
		t.Fatalf("lost unsettled write: %v", ids)
	}
	stdin, ok := process.Stdin().(interface {
		WriteWithID(string, []byte) (int, error)
	})
	if !ok {
		t.Fatal("no idempotent stdin")
	}
	_, err = stdin.WriteWithID("prompt-1", []byte("duplicate\n"))
	check(t, err)
	_, err = stdin.WriteWithID("prompt-2", []byte("end\n"))
	check(t, err)
	reply, err := io.ReadAll(process.Stdout())
	check(t, err)
	check(t, process.Wait())
	check(t, server.Wait())
	if output != "one\ntwo\n" || string(reply) != "two\nend\n" {
		t.Fatalf("before %q, replay and continuation %q", output, reply)
	}
	thread, err := os.ReadFile(filepath.Join(next, "../..", "codex-home", session))
	check(t, err)
	if string(thread) != "one\ntwo\nend\n" {
		t.Fatalf("split provider history: %q", thread)
	}
	if action == "seal" {
		transfer("finish", "")
		for _, path := range []string{old, root + "/s/orrery/codex-home"} {
			if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("temporary path retained at %s: %v", path, err)
			}
		}
	}
}
