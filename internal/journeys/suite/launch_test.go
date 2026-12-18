package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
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
	children, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/children", pid, pid))
	if err != nil {
		return -1, err
	}
	fields := strings.Fields(string(children))
	if len(fields) != 1 {
		return -1, errors.New("expected one namespace init")
	}
	initPID, err := strconv.Atoi(fields[0])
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

func (r runner) launch(parent context.Context, name, mode string, barrier func()) (journeys.Result, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var res journeys.Result
	cfg := r.cfg
	cfg.Args = []string{"world", name, r.revision, mode}
	cmd, err := sandbox.Command(ctx, cfg)
	if err != nil {
		return res, err
	}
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
	done, err := childproc.Start(cmd)
	write.Close()
	if err != nil {
		return res, err
	}
	initFD, err := namespaceInitAfterStart(cmd.Process.Pid, read, input)
	if err != nil {
		cancel()
		return res, errors.Join(err, <-done)
	}
	defer unix.Close(initFD)
	var interrupted bool
	var result *journeys.Result
	dec := json.NewDecoder(read)
	for {
		var f frame
		err = dec.Decode(&f)
		if err != nil {
			break
		}
		switch {
		case f.Live && barrier != nil:
			barrier()
			if mode == "kill" {
				interrupted = cmd.Process.Kill() == nil
			} else if _, err = input.Write([]byte{1}); err != nil {
				cancel()
			}
			barrier = nil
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
		return res, fmt.Errorf("world failed: %w", runErr)
	}
	if result == nil || !errors.Is(err, io.EOF) || barrier != nil {
		return res, errors.New("incomplete journey report")
	}
	return *result, nil
}

// Use a one-byte handshake so the namespace is live when we take its pidfd.
func namespaceInitAfterStart(pid int, r io.Reader, w io.Writer) (int, error) {
	var b [1]byte
	if _, err := io.ReadFull(r, b[:]); err != nil || b[0] != 1 {
		return -1, errors.New("sandbox did not start")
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
