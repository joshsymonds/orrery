package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

func cpuUsed() int64 {
	var total int64
	for _, who := range []int{syscall.RUSAGE_SELF, syscall.RUSAGE_CHILDREN} {
		var r syscall.Rusage
		if syscall.Getrusage(who, &r) == nil {
			total += r.Utime.Nano() + r.Stime.Nano()
		}
	}
	return total
}

func digestBytes(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func (j *job) collectOutputs(ctx context.Context, r *receipt, secrets []string) error {
	if len(j.Outputs) == 0 {
		return nil
	}
	dir := filepath.Join(filepath.Dir(j.Dir), outputsDir)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	left := int64(outputLimit)
	for _, name := range j.Outputs {
		info, err := os.Lstat(filepath.Join(j.Dir, name))
		if err != nil || !info.Mode().IsRegular() || info.Size() > left {
			return errors.New("missing, excessive or unsafe declared output")
		}
		data, err := hostexec.NewLocal().ReadRooted(ctx, j.Dir, name)
		if err != nil || int64(len(data)) != info.Size() {
			return errors.New("unable to collect declared output")
		}
		for _, secret := range secrets {
			if secret != "" && bytes.Contains(data, []byte(secret)) {
				return errors.New("private value in declared output")
			}
		}
		digest := digestBytes(data)
		if err = os.WriteFile(filepath.Join(dir, digest), data, 0o600); err != nil {
			return fmt.Errorf("store declared output: %w", err)
		}
		left -= info.Size()
		r.Artifacts = append(
			r.Artifacts,
			&wire.CommandArtifact{Path: name, Digest: digest, Size: info.Size(), Executable: info.Mode()&0o111 != 0},
		)
	}
	return syncDirectory(dir)
}

func (c *Controller) receiveOutputs(ctx context.Context, dir string, o *order, f *flight, r *receipt) error {
	if r.Result.ExitCode != 0 || len(o.Outputs) == 0 {
		return nil
	}
	policy, err := c.policyOf(o.Request.Project)
	if err != nil {
		return err
	}
	if !sameOutputs(o.Outputs, outputsOf(policy, o.Argv)) || len(r.Artifacts) != len(o.Outputs) {
		r.Limit = "Declared outputs incomplete or no longer approved."
		r.Result.ExitCode = capture.NoExit
		return discardOutputs(dir)
	}
	target, err := c.target(f.Target.Host)
	if err != nil {
		return err
	}
	ctx, cancel, err := c.pinTarget(ctx, f.Target.Host, target)
	if err != nil {
		return err
	}
	defer cancel()
	answer, err := c.scheduledSpool(ctx, target, f)
	if err != nil {
		return fmt.Errorf("locate outputs: %w", err)
	}
	tmp, err := os.MkdirTemp(dir, outputsPrefix)
	if err != nil {
		return fmt.Errorf("output scratch: %w", err)
	}
	defer func() {
		if failure := os.RemoveAll(tmp); failure != nil {
			c.log.WarnContext(ctx, "output scratch remains", "error", failure)
		}
	}()
	root := filepath.Join(answer.Root, "commands", o.Request.ID, "work", outputsDir)
	return copyArtifacts(ctx, tmp, dir, root, o, target, r)
}

func copyArtifacts(ctx context.Context, tmp, dir, root string, o *order, target commandTarget, r *receipt) error {
	// Before the physical receipt, a previous copy is provisional. Retrying
	// must fit in the same space, even after a failed shared upload.
	if exists(dir, outputsDir) {
		if err := discardOutputs(dir); err != nil {
			return err
		}
	}
	var err error
	for i, a := range r.Artifacts {
		if o.Outputs[i] != a.Path || !localPath(a.Digest) {
			return errors.New("unexpected artifact")
		}
		data, readErr := target.ReadRooted(ctx, root, a.Digest)
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) && !errors.Is(readErr, hostexec.ErrNotRegular) {
			return fmt.Errorf("retrieve declared output: %w", readErr)
		}
		if readErr != nil || int64(len(data)) != a.Size || digestBytes(data) != a.Digest {
			r.Result.ExitCode = capture.NoExit
			r.Limit = "Declared output missing or corrupt."
			return discardOutputs(dir)
		}
		path := filepath.Join(tmp, a.Path)
		mode := os.FileMode(privateMode)
		if a.Executable {
			mode = 0o700
		}
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
			err = os.WriteFile(path, data, mode)
		}
		if err != nil {
			return fmt.Errorf("save artifact: %w", err)
		}
	}
	if err = os.Rename(tmp, filepath.Join(dir, outputsDir)); err != nil {
		return fmt.Errorf("publish outputs: %w", err)
	}
	return nil
}

// Activation has already realized and rooted each path for the lifetime of
// the scratch directory. Hash their combined closure once.
func (j *job) verifyClosure(ctx context.Context, r *receipt) error {
	m := r.Manifest
	if len(m.StorePaths) == 0 {
		if j.Closure != "" {
			return errors.New("expected closure missing")
		}
		return nil
	}
	base := filepath.Join(j.spool(), "tmp", "closure")
	const script = `base=$1; shift
nix-store --query --requisites "$@" >"$base-all"
LC_ALL=C sort -u "$base-all" >"$base-paths"
xargs nix-store --query --hash <"$base-paths" >"$base-hashes"`
	got, err := j.hostEnvironment().Run(ctx, j.Dir,
		append([]string{"sh", shellFlags, script, "closure", base}, m.StorePaths...))
	if err != nil {
		return fmt.Errorf("verify the closure: %w", err)
	}
	if got.ExitCode != 0 {
		return fmt.Errorf("verify the closure: exit %d: %s", got.ExitCode, got.Text)
	}
	paths, err := os.ReadFile(base + "-paths")       //nolint:gosec // the script's own output in the scratch directory
	hashes, hashErr := os.ReadFile(base + "-hashes") //nolint:gosec // as above
	if err = errors.Join(err, hashErr); err != nil {
		return fmt.Errorf("verify the closure: %w", err)
	}
	if n := strings.Count(string(paths), "\n"); n == 0 || n != strings.Count(string(hashes), "\n") {
		return errors.New("verify the closure: the store did not identify every path")
	}
	r.Closure = digestOf([]string{string(paths), string(hashes)})
	m.Inputs["closure"] = r.Closure
	m.Limitation = "Closure verified. Determinism requires project approval."
	if j.Closure != "" && j.Closure != r.Closure {
		return errors.New("different realized closure")
	}
	return nil
}
