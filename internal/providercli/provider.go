// Package providercli manages node-local Antigravity and Muse Code subscriptions.
package providercli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/joshsymonds/vada/internal/roles"
)

// Provider identifies the executable and dedicated subscription home on this node.
type Provider struct {
	Harness string `json:"harness"`
	Home    string `json:"home"`
	Binary  string `json:"binary"`
}

// Resolve locates an installed CLI with a private Vada home.
func Resolve(state, h string) (Provider, error) {
	name := "agy"
	if h == roles.HarnessMuse {
		name = "muse"
	} else if h != roles.HarnessAntigravity {
		return Provider{}, roles.ErrBadHarness
	}
	home := filepath.Join(state, name+"-home")
	if !filepath.IsAbs(state) {
		return Provider{}, errors.New("missing absolute Vada state directory")
	}
	info, err := os.Lstat(home)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return Provider{}, fmt.Errorf("sign in to %s in the private home %s (mode 0700)", name, home)
	}
	exe, err := exec.LookPath(name)
	if err != nil {
		return Provider{}, fmt.Errorf("install %s on this node: %w", name, err)
	}
	return Provider{h, home, exe}, nil
}

// Env keeps credentials and configuration from the parent out of the child.
func (p Provider) Env() []string {
	return []string{"HOME=" + p.Home, "PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8", "TERM=dumb"}
}

// Inspect outside any project so model and quota queries cannot start project hooks.
func (p Provider) inspect(ctx context.Context, args ...string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "vada-provider-*")
	if err != nil {
		return nil, fmt.Errorf("create query directory: %w", err)
	}
	defer cleanTemp(dir)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// #nosec G204 -- Resolve chooses the installed provider, inspect uses only fixed query arguments.
	cmd := exec.CommandContext(ctx, p.Binary, args...)
	cmd.Env = p.Env()
	cmd.Dir = dir
	out, err := queryOutput(cmd, cancel)
	if err != nil {
		return nil, fmt.Errorf("%s query failed, check the node's sign-in in %s: %w", p.Harness, p.Home, err)
	}
	return out, nil
}

// Match the gateway's model response ceiling. Allow the same budget for
// entry metadata: reserve 256 bytes per selector for the parsed Model,
// protobuf entry, cloned reply and their slices. Short lines otherwise
// expand into millions of entries even within the stdout budget.
const (
	maxQueryBytes  = 4 << 20
	maxQueryModels = maxQueryBytes / 256
)

// Read stdout through EOF under the query deadline, even if the CLI exits
// before a helper finishes writing. Leave unused stderr on the null device.
func queryOutput(cmd *exec.Cmd, cancel context.CancelFunc) ([]byte, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("open provider stdout: %w", err)
	}
	cmd.Cancel = func() error {
		// Closing the reader also unblocks a drain if a writer left the group.
		return errors.Join(syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL), stdout.Close())
	}
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("start provider query: %w", err)
	}
	out, readErr := io.ReadAll(io.LimitReader(stdout, maxQueryBytes+1))
	if len(out) > maxQueryBytes {
		readErr = fmt.Errorf("provider output exceeds %d bytes", maxQueryBytes)
	}
	if readErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	// Helpers that closed stdout may still be running after a successful exit.
	killErr := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if errors.Is(killErr, syscall.ESRCH) {
		killErr = nil
	}
	return out, errors.Join(readErr, waitErr, killErr)
}

// Model is an exact CLI model selector and its optional display name.
type Model struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// Models lists the current subscription catalog without a model turn.
func (p Provider) Models(ctx context.Context) ([]Model, error) {
	args := []string{"models"}
	if p.Harness == roles.HarnessMuse {
		args = []string{"exec", "--provider", metaProvider, "--contributor-mode", "off", "--list-models"}
	}
	out, err := p.inspect(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	var models []Model
	for line := range strings.Lines(string(out)) {
		id, name, _ := strings.Cut(strings.TrimSpace(line), "\t")
		if id != "" && !strings.ContainsAny(id, " \t") {
			if len(models) == maxQueryModels {
				return nil, fmt.Errorf("provider listing exceeds %d models", maxQueryModels)
			}
			models = append(models, Model{id, name})
		}
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("no %s models found, check sign-in in %s", p.Harness, p.Home)
	}
	return models, nil
}

// Catalog queries each installed CLI in its own home. A missing login on one
// must not hide usable models from another.
func Catalog(ctx context.Context, state string) map[string]any {
	result := map[string]any{}
	for _, h := range []string{roles.HarnessAntigravity, roles.HarnessMuse} {
		p, err := Resolve(state, h)
		if err == nil {
			result[h], err = p.Models(ctx)
		}
		if err != nil {
			result[h] = map[string]string{"unavailable": err.Error()}
		}
	}
	return result
}

func cleanTemp(dir string) {
	if err := os.RemoveAll(dir); err != nil {
		slog.New(slog.NewTextHandler(os.Stderr, nil)).Warn("remove provider temporary directory", "error", err)
	}
}
