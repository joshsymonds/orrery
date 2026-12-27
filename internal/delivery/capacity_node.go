package delivery

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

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
	s.Boot, s.Root, s.Platform = bootID(), sourceID(root), runtime.GOOS+"/"+runtime.GOARCH
	if s.Boot == "" || s.Root == "" {
		return errors.New("unknown host identity")
	}
	out.Sample, err = json.Marshal(s)
	return errors.Join(err)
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
	if json.Unmarshal(answer.Sample, &sample) != nil || sample.Boot == "" || sample.Platform == "" {
		return sample, transport.ErrTarget
	}
	return sample, nil
}

func nodeSnapshot(ctx context.Context, dir string, q *wire.CommandWork, out *wire.CommandAnswer) error {
	if err := holder.PrepareDir(dir); err != nil {
		return fmt.Errorf("snapshot directory: %w", err)
	}
	src, err := localSnapshot(ctx, q.Directory, q.Snapshot, q.Comparison, filepath.Join(dir, packFile), true)
	if err != nil {
		return err
	}
	out.Source, err = json.Marshal(src)
	return errors.Join(err)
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
		return src, fmt.Errorf("remote source: %w", err)
	}
	dir := filepath.Join(answer.Root, "commands", q.Execution)
	data, err := target.ReadRooted(ctx, dir, packFile)
	if failure := target.RemoveAll(ctx, dir); failure != nil {
		return src, fmt.Errorf("remove remote snapshot: %w", failure)
	}
	if err != nil || json.Unmarshal(answer.Source, &src) != nil || digestBytes(data) != src.Pack {
		return src, transport.ErrInvalid
	}
	return src, errors.Join(os.WriteFile(pack, data, 0o600))
}
