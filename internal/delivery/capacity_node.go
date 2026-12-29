package delivery

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

const (
	sampleCommand   = wire.CommandOperation_COMMAND_OPERATION_SAMPLE
	snapshotCommand = wire.CommandOperation_COMMAND_OPERATION_SNAPSHOT
)

func bootID() string {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// A SAMPLE with this selector checks only the connected node's identity.
// Older nodes ignore Directory and return their full sample.
const identityOnly = "identity"

func nodeSample(root string, out *wire.CommandAnswer, request *wire.CommandWork) error {
	if err := holder.PrepareDir(root); err != nil {
		return fmt.Errorf("prepare host: %w", err)
	}
	var s hostSample
	if request.GetDirectory() != identityOnly {
		proc := "/"
		if simulated := os.Getenv("ORRERY_PROC"); simulated != "" {
			proc = simulated
		}
		var err error
		s, err = measure(os.DirFS(proc), root)
		if err != nil {
			return err
		}
		if err = s.sampleStorage(root); err != nil {
			return fmt.Errorf("measure command storage: %w", err)
		}
	}
	s.Boot, s.Root, s.Platform = bootID(), sourceID(root), runtime.GOOS+"/"+runtime.GOARCH
	if s.Boot == "" || s.Root == "" {
		return errors.New("unknown host identity")
	}
	out.Sample = &wire.CommandSample{
		Platform:              s.Platform,
		Root:                  s.Root,
		Boot:                  s.Boot,
		BusyNanos:             int64(s.Busy),
		StorageCpuNanos:       int64(s.StorageCPU),
		AvailableStorageBytes: s.AvailableStorage,
		WorkStorageBytes:      s.WorkStorage,
		Memory:                s.Memory,
		Rate:                  s.Rate,
		Heaviest:              s.Heaviest,
		Placed:                make(map[int64]*wire.CommandUse),
	}
	for fence, use := range s.Placed {
		out.Sample.Placed[fence] = &wire.CommandUse{CpuNanos: int64(use.CPU), Memory: use.Memory}
	}
	return nil
}

func (c *Controller) sample(ctx context.Context, name, selector string) (hostSample, error) {
	var sample hostSample
	target, err := c.target(name)
	if err != nil {
		return sample, err
	}
	contact, cancel := context.WithTimeout(ctx, contactLimit)
	defer cancel()
	answer, err := target.send(
		contact,
		&wire.CommandWork{Operation: sampleCommand, Execution: rand.Text(), Directory: selector},
	)
	if err != nil {
		return sample, fmt.Errorf("read capacity: %w", err)
	}
	s := answer.Sample
	if s.GetBoot() == "" || s.Platform == "" || s.Root == "" {
		return sample, transport.ErrTarget
	}
	sample = hostSample{
		Platform:         s.Platform,
		Root:             s.Root,
		Boot:             s.Boot,
		Busy:             time.Duration(s.BusyNanos),
		StorageCPU:       time.Duration(s.StorageCpuNanos),
		AvailableStorage: s.AvailableStorageBytes,
		WorkStorage:      s.WorkStorageBytes,
		Memory:           s.Memory,
		Rate:             s.Rate,
		Heaviest:         s.Heaviest,
		Placed:           make(map[int64]placedUse),
	}
	for fence, use := range s.Placed {
		sample.Placed[fence] = placedUse{CPU: time.Duration(use.CpuNanos), Memory: use.Memory}
	}
	return sample, nil
}

func nodeSnapshot(ctx context.Context, dir string, q *wire.CommandWork, out *wire.CommandAnswer) (failure error) {
	// Preserve the reader's Root/commands/<execution> layout while keeping
	// expirable packs separate from command receipts.
	out.Root = filepath.Join(out.Root, "snapshots")
	parent := filepath.Join(out.Root, "commands")
	if err := holder.PrepareDir(parent); err != nil {
		return fmt.Errorf("snapshot directory: %w", err)
	}
	if err := sweepSnapshots(parent); err != nil {
		return err
	}
	dir = filepath.Join(parent, filepath.Base(dir))
	if err := os.Mkdir(dir, 0o700); err != nil {
		return fmt.Errorf("create snapshot: %w", err)
	}
	defer func() {
		if failure != nil {
			failure = errors.Join(failure, os.RemoveAll(dir))
		}
	}()
	lock, err := holder.Lock(filepath.Join(dir, "packing"))
	if err != nil {
		return fmt.Errorf("lock snapshot: %w", err)
	}
	defer lock.Close()
	src, checkout, err := captureCheckout(
		ctx,
		q.Directory,
		q.Snapshot,
		q.Comparison,
		filepath.Join(dir, packFile),
		true,
	)
	if err != nil {
		return err
	}
	if identityErr := verifyCheckout(ctx, q.Directory, q.CheckoutId); identityErr != nil {
		return identityErr
	}
	if leaseErr := leaseSnapshot(dir); leaseErr != nil {
		return leaseErr
	}
	out.Source = encodeSource(src)
	out.Source.Checkout = checkout
	return nil
}

// Bind the selected bytes to one checkout. A rename or replacement during
// capture must not substitute another project's policy after packing.
func captureCheckout(
	ctx context.Context,
	dir string,
	n *v1.Schedule,
	comparison, pack string,
	remote bool,
) (transport.Source, *wire.CheckoutIdentity, error) {
	var src transport.Source
	id, err := withCheckout(ctx, dir, func(checkout transport.Workspace) error {
		var failure error
		src, failure = localSnapshot(ctx, checkout, n, comparison, pack, remote)
		if failure != nil {
			return failure
		}
		if !remote && src.Pack == "" {
			return errors.Join(workspace.Pin(ctx, checkout.Root, src.Revision))
		}
		return nil
	})
	return src, id, err
}

func localSnapshot(
	ctx context.Context,
	checkout transport.Workspace,
	n *v1.Schedule,
	comparison, pack string,
	remote bool,
) (transport.Source, error) {
	head, err := checkout.Head(ctx)
	if err != nil {
		return transport.Source{}, invalid("schedule needs a committed workspace")
	}
	if !remote && len(n.Edits) == 0 {
		pack = ""
	}
	src, failure := checkout.Select(ctx, head, n.Edits, pack, n.Selected, comparison)
	return src, errors.Join(failure)
}

func (c *Controller) snapshotWorkspace(
	ctx context.Context,
	i *v1.Invocation,
	n *v1.Schedule,
	comparison, pack string,
) (transport.Source, error) {
	return c.snapshotCheckout(ctx, i, n, comparison, pack, nil)
}

func verifyCheckout(ctx context.Context, dir, key string) error {
	if key == "" {
		return nil
	}
	if ctx.Err() != nil || workspace.CheckoutID(dir) != key {
		return errors.New("source checkout changed during snapshot")
	}
	return nil
}

func (c *Controller) snapshotCheckout(
	ctx context.Context,
	i *v1.Invocation,
	n *v1.Schedule,
	comparison, pack string,
	checkout **wire.CheckoutIdentity,
) (transport.Source, error) {
	var (
		src transport.Source
		id  *wire.CheckoutIdentity
		err error
	)
	if i.Host == "" || i.Host == c.host {
		src, id, err = captureCheckout(ctx, i.Workspace, n, comparison, pack, false)
	} else {
		src, id, err = c.snapshotRemote(ctx, i, n, comparison, pack, nil)
	}
	if checkout != nil {
		*checkout = id
	}
	return src, errors.Join(err)
}

func (c *Controller) snapshotRemote(
	ctx context.Context,
	i *v1.Invocation,
	n *v1.Schedule,
	comparison, pack string,
	placed *copiedRole,
) (transport.Source, *wire.CheckoutIdentity, error) {
	var src transport.Source
	target, err := c.target(i.Host)
	if err != nil {
		return src, nil, err
	}
	q := &wire.CommandWork{
		Execution:  rand.Text(),
		Operation:  snapshotCommand,
		Snapshot:   n,
		Directory:  i.Workspace,
		Comparison: comparison,
	}
	// A node lease starts when it creates the pack. Wait for capacity
	// before requesting one so queued work cannot exhaust its lease.
	select {
	case packTransfer <- struct{}{}:
	case <-ctx.Done():
		return src, nil, errors.Join(ctx.Err())
	}
	answer, err := target.send(ctx, q)
	if err != nil {
		<-packTransfer
		return src, nil, errors.Join(fmt.Errorf("remote source: %w", err), removeSnapshot(ctx, target, q.Execution, ""))
	}
	dir := filepath.Join(answer.Root, "commands", q.Execution)
	snapshot := decodeSource(answer.Source)
	// Check the identity bound to these bytes before downloading the pack.
	// A separate lookup of the workspace path could see a different checkout.
	id := answer.Source.GetCheckout()
	if placed != nil && (id.GetCommonId() != placed.Common || id.GetAdminId() != placed.Admin) {
		err = stale("remote workspace identity changed or missing; place the role again")
	} else {
		err = receiveSnapshot(ctx, target, dir, pack, snapshot)
	}
	<-packTransfer
	if failure := removeSnapshot(ctx, target, q.Execution, answer.Root); failure != nil {
		if err == nil {
			return src, nil, errors.Join(failure, os.Remove(pack))
		}
		return src, nil, errors.Join(err, failure)
	}
	if err != nil {
		return src, nil, err
	}
	return *snapshot, id, nil
}

// Remote snapshots precede admission and can arrive from many Designs at
// once. Keep one whole reply live, releasing it before waiting for cleanup.
var packTransfer = make(chan struct{}, 1) //nolint:gochecknoglobals // process-wide inbound limit

func receiveSnapshot(ctx context.Context, target commandTarget, dir, pack string, src *transport.Source) error {
	reader, ok := target.Host.(interface {
		ReadRootedBounded(context.Context, string, string, uint32) ([]byte, error)
	})
	if !ok || src == nil || src.Size <= 0 || src.Size > math.MaxUint32 {
		return transport.ErrInvalid
	}
	data, err := reader.ReadRootedBounded(ctx, dir, packFile, uint32(src.Size))
	if err != nil || int64(len(data)) != src.Size || digestBytes(data) != src.Pack {
		return transport.ErrInvalid
	}
	return errors.Join(os.WriteFile(pack, data, privateMode))
}
