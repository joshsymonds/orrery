package fleettransport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// gateBusy uses the gate box's existing bash $0 convention. The marker owns
// both ends of a private FIFO and inherits its exclusive flock. Neither EOF on
// stdio nor the death of the supervisor drops it. A successor uses the same
// fenced FIFO to verify or retire it, without ever signaling a recorded PID.
type gateBusy struct {
	root     string
	mu       sync.Mutex
	children map[string]<-chan error
}

func (b *gateBusy) path(fence *wire.Fence, id string) (string, error) {
	digest, err := messageDigest(fence)
	if err != nil || !validSHA256(id) {
		return "", ErrFrame
	}
	return filepath.Join(b.root, "busy-"+digest+"-"+id), nil
}

const markerMode = 0o600

func openMarker(path string) (*os.File, error) {
	file, err := os.OpenFile(filepath.Clean(path), os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open marker: %w", err)
	}
	info, err := file.Stat()
	if err != nil || info.Mode() != os.ModeNamedPipe|markerMode {
		return nil, errors.Join(ErrFrame, err, file.Close())
	}
	return file, nil
}

func (b *gateBusy) Acquire(ctx context.Context, fence *wire.Fence, id string) (err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	path, err := b.path(fence, id)
	if err != nil {
		return err
	}
	if opErr := unix.Mkfifo(path, markerMode); opErr != nil && !errors.Is(opErr, os.ErrExist) {
		return fmt.Errorf("create marker: %w", opErr)
	}
	file, err := openMarker(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	err = unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("protect marker: %w", err)
	}
	if opErr := unix.SetNonblock(int(file.Fd()), false); opErr != nil {
		return fmt.Errorf("marker input: %w", opErr)
	}
	return b.start(ctx, file, path)
}

func (b *gateBusy) start(ctx context.Context, file *os.File, path string) (err error) {
	// No shell source, startup files, environment or descriptors from the job.
	cmd := exec.CommandContext(
		context.WithoutCancel(ctx),
		"bash",
		"--noprofile",
		"--norc",
		"-c",
		`printf 'ready\n'; IFS= read -r stop`,
		"orrery-gate-run",
	)
	cmd.Env = []string{}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdin = file
	out, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("marker handshake: %w", err)
	}
	if opErr := cmd.Start(); opErr != nil {
		return errors.Join(opErr, out.Close())
	}
	var buf [6]byte
	_, err = io.ReadFull(out, buf[:])
	if err != nil || string(buf[:]) != "ready\n" {
		return errors.Join(ErrFrame, err, cmd.Process.Kill(), cmd.Wait())
	}
	if b.children == nil {
		b.children = make(map[string]<-chan error)
	}
	done := make(chan error, 1)
	b.children[path] = done
	go func() { done <- cmd.Wait() }()
	return nil
}

func (b *gateBusy) Release(_ context.Context, fence *wire.Fence, id string) (err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	path, err := b.path(fence, id)
	if err != nil {
		return err
	}
	file, err := openMarker(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if _, err = file.WriteString("stop\n"); err != nil {
		return fmt.Errorf("retire marker: %w", err)
	}
	if opErr := unix.Flock(int(file.Fd()), unix.LOCK_EX); opErr != nil {
		return fmt.Errorf("await marker: %w", opErr)
	}
	if done := b.children[path]; done != nil {
		delete(b.children, path)
		if opErr := <-done; opErr != nil {
			return fmt.Errorf("marker exit: %w", opErr)
		}
	}
	if opErr := os.Remove(path); opErr != nil {
		return fmt.Errorf("remove marker: %w", opErr)
	}
	return nil
}

// A controller-local marker cannot satisfy the destination handshake.
func (b *gateBusy) bootstrapHeld(fence *wire.Fence) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	digest, err := messageDigest(fence)
	if err != nil {
		return false
	}
	path, err := b.path(fence, bootstrapID(digest))
	if err != nil {
		return false
	}
	file, err := openMarker(path)
	if err != nil {
		return false
	}
	locked := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	return file.Close() == nil && errors.Is(locked, unix.EWOULDBLOCK)
}
