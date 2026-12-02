package interpret

import (
	"context"
	"errors"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// errHostDrive is what the drive methods return until the drive is built: nothing is started and nothing is read.
var errHostDrive = errors.New("host drive: not built yet")

// hostDriver is the drive API of a Runner: the methods that start an epic's host work as its one background drive, read
// the result a drive stored, and report whether a drive is under way.
type hostDriver interface {
	driveHost(
		ctx context.Context, epic store.EpicRow, call string, work func(ctx context.Context) error,
	) (started bool, err error)
	hostRead(
		ctx context.Context, epic store.EpicRow, call, key string,
		read func(ctx context.Context, host hostexec.Host) ([]byte, error),
	) (result []byte, ready bool, err error)
	driving(epic string) bool
}

// Compile-time check that a Runner has the drive API.
var _ hostDriver = (*Runner)(nil)

// driveHost starts work as the epic's one background drive, which runs under call, and reports started. It starts
// nothing and reports false while the epic already has a drive under way (see driving), so an epic has one host call at
// a time.
// A started drive runs work with a context from hostexec.OffPass, so it outlives the pass that started it. Its call is
// stored under way (store.StartHostCall) and ended when work returns: done when work returns nil, failed with its error
// otherwise. A drive has no timeout. An epic waits on its drive until work returns or the epic is stopped.
func (r *Runner) driveHost(
	_ context.Context, _ store.EpicRow, _ string, _ func(ctx context.Context) error,
) (started bool, err error) {
	return false, errHostDrive
}

// hostRead returns the result a read under key stored for epic, with ready true, when the epic has one. Otherwise it
// starts a drive (driveHost) under call that runs read on the epic's host and stores its result under key
// (store.HostCallResult returns it on a later call). It returns result nil and ready false while the drive runs or when
// it starts. A read that failed stores nothing, so the next call starts it again. key must not be "", which is work's
// key.
func (r *Runner) hostRead(
	_ context.Context, _ store.EpicRow, _, _ string, _ func(ctx context.Context, host hostexec.Host) ([]byte, error),
) (result []byte, ready bool, err error) {
	return nil, false, errHostDrive
}

// driving reports whether epic has a drive under way: one that driveHost started and that has not ended.
func (r *Runner) driving(_ string) bool {
	return false
}
