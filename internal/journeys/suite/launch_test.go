package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/childproc"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/sandbox"
)

// A pidfd for the PID namespace's init identifies the whole lifetime of
// this world, even if a PID is reused. Linux kills and reaps every member
// before that init exits. All writable mounts belong to that namespace.
func namespaceInit(pid int) (int, error) {
	initPID, err := onlyChild(pid)
	if err != nil {
		return -1, err
	}
	ns, err := os.Readlink(fmt.Sprintf("/proc/%d/ns/pid", initPID))
	if err != nil {
		return -1, err
	}
	self, err := os.Readlink("/proc/self/ns/pid")
	if err != nil || ns == self {
		return -1, errors.New("missing PID namespace")
	}
	return unix.PidfdOpen(initPID, 0)
}

// onlyChild is a launcher's one child, the init of the world's namespaces.
func onlyChild(pid int) (int, error) {
	children, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/children", pid, pid))
	if err != nil {
		return -1, err
	}
	fields := strings.Fields(string(children))
	if len(fields) != 1 {
		return -1, errors.New("expected one namespace init")
	}
	return strconv.Atoi(fields[0])
}

// worldNetwork names the network namespace of a live world's launcher.
func worldNetwork(root int) (string, error) {
	initPID, err := onlyChild(root)
	if err != nil {
		return "", err
	}
	return os.Readlink(fmt.Sprintf("/proc/%d/ns/net", initPID))
}

func reaped(fd int) error {
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		_, err := unix.Poll(fds, int(time.Until(deadline).Milliseconds())+1)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		if fds[0].Revents&(unix.POLLIN|unix.POLLHUP) != 0 {
			return nil
		}
		break
	}
	return errors.New("private PID namespace survived its runner")
}

var errKilled = errors.New("interrupted at live session barrier")

type frame struct {
	Live   bool
	Event  *journeys.Event
	Result *journeys.Result
}

// control is what the controls attach to one world. A case under test passes none.
type control struct {
	// plant adds decoys to the unstarted launcher. It may be nil.
	plant func(*exec.Cmd) error
	// live is required. It runs with the launcher's PID while the world waits at
	// its live barrier, after its real edit and before shutdown.
	live func(root int)
}

func (r runner) launch(parent context.Context, name, mode string, c *control) (journeys.Result, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var res journeys.Result
	cfg := r.cfg
	cfg.Args = []string{"world", name, r.revision, mode}
	cmd, err := sandbox.Command(ctx, cfg)
	if err != nil {
		return res, err
	}
	if c != nil && c.plant != nil {
		if plantErr := c.plant(cmd); plantErr != nil {
			return res, plantErr
		}
	}
	held := c != nil
	input, err := cmd.StdinPipe()
	if err != nil {
		return res, err
	}
	defer input.Close()
	read, write, err := os.Pipe()
	if err != nil {
		return res, err
	}
	defer read.Close()
	cmd.Stdout = write
	// bubblewrap announces its child here once it holds the world's namespaces,
	// so a world that never starts can say which stage refused it.
	status, statusWrite, err := os.Pipe()
	if err != nil {
		write.Close()
		return res, err
	}
	defer status.Close()
	cmd.Args = slices.Insert(cmd.Args, 1, "--json-status-fd", strconv.Itoa(firstExtraFD+len(cmd.ExtraFiles)))
	cmd.ExtraFiles = append(cmd.ExtraFiles, statusWrite)
	done, err := childproc.Start(cmd)
	write.Close()
	statusWrite.Close()
	if err != nil {
		return res, err
	}
	initFD, err := namespaceInitAfterStart(cmd.Process.Pid, read, input)
	if err != nil {
		live := parent.Err() == nil
		cancel()
		bwrapErr := <-done
		if !live || !errors.Is(err, errNoHandshake) {
			return res, errors.Join(err, bwrapErr)
		}
		cloned, statusErr := worldCloned(status)
		if statusErr == nil {
			label := "start-failed"
			if !cloned {
				label = "no-child"
			}
			res.Events = append(res.Events, startupFailure("sandbox", label, bwrapErr))
		}
		return res, errors.Join(err, bwrapErr, statusErr)
	}
	defer unix.Close(initFD)
	commissions := name == commissionCLI || name == publishCutCase || name == publishLostCase ||
		name == destinationName || name == queuedName
	if name == parsimonyCase || commissions {
		var stages []byte
		if commissions {
			stages, err = os.ReadFile("../../../.orrery/proof-stages.toml")
		}
		if err == nil {
			err = sendPolicy(input, string(stages))
		}
		if err != nil {
			cancel()
			return res, errors.Join(err, <-done)
		}
	}
	var interrupted, framed bool
	var result *journeys.Result
	dec := json.NewDecoder(read)
	for {
		var f frame
		err = dec.Decode(&f)
		if err != nil {
			break
		}
		framed = true
		switch {
		case f.Live && held:
			c.live(cmd.Process.Pid)
			if mode == "kill" {
				interrupted = cmd.Process.Kill() == nil
			} else if _, err = input.Write([]byte{1}); err != nil {
				cancel()
			}
			held = false
		case f.Event != nil:
			res.Events = append(res.Events, *f.Event)
		case f.Result != nil && result == nil:
			result = f.Result
		default:
			cancel()
			err = errors.New("unexpected supervisor frame")
		}
		if err != nil {
			break
		}
	}
	if !errors.Is(err, io.EOF) {
		cancel()
	}
	runErr := <-done
	if cleanupErr := reaped(initFD); cleanupErr != nil {
		return res, cleanupErr
	}
	if interrupted && runErr != nil && result == nil {
		return res, errKilled
	}
	if runErr != nil {
		// The world closed its stream before its recorder sent anything.
		if !framed && errors.Is(err, io.EOF) && parent.Err() == nil {
			res.Events = append(res.Events, startupFailure("world", "setup-failed", runErr))
		}
		return res, fmt.Errorf("world failed: %w", runErr)
	}
	if result == nil || !errors.Is(err, io.EOF) || held {
		return res, errors.New("incomplete journey report")
	}
	return *result, nil
}

var errNoHandshake = errors.New("sandbox did not start")

const (
	// statusBytes bounds the read of bubblewrap's status: its child
	// announcement and exit code are a few hundred bytes.
	statusBytes = 4096
	// firstExtraFD is the child's descriptor for cmd.ExtraFiles[0].
	firstExtraFD = 3
)

// startupFailure is the launcher's one observation of a world that died before
// its recorder: the stage that failed, a fixed label for how and the exit
// classification. It carries no child output, error text, path or case name.
func startupFailure(stage, label string, runErr error) journeys.Event {
	return journeys.Event{
		Source: "launcher", Kind: journeys.Process, Name: stage, Phase: label, Outcome: exitClass(runErr),
	}
}

// exitClass names how bubblewrap ended as a label: exit-N or signal-N.
func exitClass(err error) string {
	if err == nil {
		return "exit-0"
	}
	exit, ok := errors.AsType[*exec.ExitError](err)
	if !ok {
		return "unknown"
	}
	if ws, isWait := exit.Sys().(syscall.WaitStatus); isWait && ws.Signaled() {
		return "signal-" + strconv.Itoa(int(ws.Signal()))
	}
	return "exit-" + strconv.Itoa(exit.ExitCode())
}

// worldCloned reports whether bubblewrap announced its child on the status
// descriptor, which it does only after creating the world's namespaces. Call it
// once bubblewrap has exited: everything it wrote is then in the pipe, so one
// non-blocking read returns it and nothing waits.
func worldCloned(status *os.File) (bool, error) {
	conn, err := status.SyscallConn()
	if err != nil {
		return false, err
	}
	var buf [statusBytes]byte
	var n int
	var readErr error
	if err := conn.Read(func(fd uintptr) bool {
		n, readErr = unix.Read(int(fd), buf[:])
		return true
	}); err != nil {
		return false, err
	}
	switch {
	case errors.Is(readErr, unix.EAGAIN):
		return false, nil
	case readErr != nil:
		return false, readErr
	case n == 0:
		return false, nil
	}
	var announced struct {
		ChildPID *int `json:"child-pid"`
	}
	if err := json.NewDecoder(bytes.NewReader(buf[:n])).Decode(&announced); err != nil {
		return false, err
	}
	return announced.ChildPID != nil, nil
}

// Use a one-byte handshake so the namespace is live when we take its pidfd.
func namespaceInitAfterStart(pid int, r io.Reader, w io.Writer) (int, error) {
	var b [1]byte
	if _, err := io.ReadFull(r, b[:]); err != nil || b[0] != 1 {
		return -1, errNoHandshake
	}
	fd, err := namespaceInit(pid)
	if err != nil {
		return -1, err
	}
	if _, err := w.Write(b[:]); err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}
