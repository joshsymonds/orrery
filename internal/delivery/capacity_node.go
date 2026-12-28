package delivery

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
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
func nodeSample(root string, out *wire.CommandAnswer) error {
	if err := holder.PrepareDir(root); err != nil {
		return fmt.Errorf("prepare host: %w", err)
	}
	proc := "/"
	if simulated := os.Getenv("ORRERY_PROC"); simulated != "" {
		proc = simulated
	}
	s, err := measure(os.DirFS(proc), root)
	if err != nil {
		return err
	}
	if err = s.measureStorage(root); err != nil {
		return fmt.Errorf("measure command storage: %w", err)
	}
	s.Boot, s.Root, s.Platform = bootID(), sourceID(root), runtime.GOOS+"/"+runtime.GOARCH
	if s.Boot == "" || s.Root == "" {
		return errors.New("unknown host identity")
	}
	out.Sample = &wire.CommandSample{
		Platform: s.Platform, Root: s.Root, Boot: s.Boot, BusyNanos: int64(s.Busy),
		AvailableStorageBytes: s.AvailableStorage, WorkStorageBytes: s.WorkStorage,
		Memory: s.Memory, Rate: s.Rate, Heaviest: s.Heaviest, Placed: make(map[int64]*wire.CommandUse),
	}
	for fence, use := range s.Placed {
		out.Sample.Placed[fence] = &wire.CommandUse{CpuNanos: int64(use.CPU), Memory: use.Memory}
	}
	return nil
}

func (c *Controller) sample(ctx context.Context, name string) (hostSample, error) {
	var sample hostSample
	target, err := c.target(name)
	if err != nil {
		return sample, err
	}
	contact, cancel := context.WithTimeout(ctx, contactLimit)
	defer cancel()
	answer, err := target.send(contact, &wire.CommandWork{Operation: sampleCommand, Execution: rand.Text()})
	if err != nil {
		return sample, fmt.Errorf("read capacity: %w", err)
	}
	s := answer.Sample
	if s.GetBoot() == "" || s.Platform == "" || s.Root == "" {
		return sample, transport.ErrTarget
	}
	sample = hostSample{
		Platform: s.Platform, Root: s.Root, Boot: s.Boot, Busy: time.Duration(s.BusyNanos),
		AvailableStorage: s.AvailableStorageBytes, WorkStorage: s.WorkStorageBytes,
		Memory: s.Memory, Rate: s.Rate, Heaviest: s.Heaviest, Placed: make(map[int64]placedUse),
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
	src, err := localSnapshot(ctx, q.Directory, q.Snapshot, q.Comparison, filepath.Join(dir, packFile), true)
	if err != nil {
		return err
	}
	if leaseErr := leaseSnapshot(dir); leaseErr != nil {
		return leaseErr
	}
	out.Source = encodeSource(src)
	return nil
}

func localSnapshot(
	ctx context.Context,
	dir string,
	n *v1.Schedule,
	comparison, pack string,
	remote bool,
) (transport.Source, error) {
	head, _, err := workspace.Head(ctx, dir)
	if err != nil {
		return transport.Source{}, invalid("schedule needs a committed workspace")
	}
	if !remote && len(n.Edits) == 0 {
		pack = ""
	}
	src, failure := transport.Select(ctx, dir, head, n.Edits, pack, n.Selected, comparison)
	return src, errors.Join(failure)
}

func (c *Controller) snapshotWorkspace(
	ctx context.Context,
	i *v1.Invocation,
	n *v1.Schedule,
	comparison, pack string,
) (transport.Source, error) {
	if i.Host == "" || i.Host == c.host {
		src, err := localSnapshot(ctx, i.Workspace, n, comparison, pack, false)
		if err == nil && src.Pack == "" {
			err = workspace.Pin(ctx, i.Workspace, src.Revision)
		}
		return src, errors.Join(err)
	}
	var src transport.Source
	target, err := c.target(i.Host)
	if err != nil {
		return src, err
	}
	q := &wire.CommandWork{
		Execution:  rand.Text(),
		Operation:  snapshotCommand,
		Snapshot:   n,
		Directory:  i.Workspace,
		Comparison: comparison,
	}
	answer, err := target.send(ctx, q)
	if err != nil {
		return src, errors.Join(fmt.Errorf("remote source: %w", err), removeSnapshot(ctx, target, q.Execution, ""))
	}
	dir := filepath.Join(answer.Root, "commands", q.Execution)
	data, err := target.ReadRooted(ctx, dir, packFile)
	if failure := removeSnapshot(ctx, target, q.Execution, answer.Root); failure != nil {
		return src, failure
	}
	snapshot := decodeSource(answer.Source)
	if err != nil || snapshot == nil || digestBytes(data) != snapshot.Pack {
		return src, transport.ErrInvalid
	}
	return *snapshot, errors.Join(os.WriteFile(pack, data, 0o600))
}
