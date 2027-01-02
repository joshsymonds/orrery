package native

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/joshsymonds/vada/internal/engine/codex"
	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/roles"
)

const (
	engineering   = "engineering"
	discovery     = "discovery"
	hexDigits     = "0123456789abcdef"
	sessionLength = 32
	sha1Length    = 40
	sha256Length  = 64
)

func ordinary(id string) bool {
	return len(id) == sessionLength && strings.Trim(id, hexDigits) == "" && !protocol.DeliverySession(id)
}

// Match the nonempty form of enginehost.checkModel used for inline step effort.
var inlineEffort = regexp.MustCompile(`^[a-zA-Z0-9._\[\]:][a-zA-Z0-9._\[\]:-]{0,63}$`)

// ValidateSelection checks the candidate at planning, policy and worker admission.
// Only the exact Codex selector can take the explicit (empty agent) path.
func ValidateSelection(agent, harness, model, effort string) error {
	if agent == "" || model == codex.SolDaybreak {
		if agent != "" || harness != roles.HarnessCodex || model != codex.SolDaybreak ||
			!inlineEffort.MatchString(effort) {
			return fmt.Errorf("explicit selection requires empty agent, codex, %s and valid effort", codex.SolDaybreak)
		}
		return nil
	}
	if !strings.HasPrefix(agent, "eval-") || strings.TrimSpace(strings.TrimPrefix(agent, "eval-")) == "" ||
		strings.TrimSpace(harness) == "" || strings.TrimSpace(model) == "" || strings.TrimSpace(effort) == "" {
		return errors.New("specify an eval- agent, harness, model and effort")
	}
	return nil
}

func validate(cfg Config, j Job) error {
	if !ordinary(cfg.Caller) || cfg.Generation < 0 || strings.TrimSpace(cfg.Host) == "" {
		return errors.New("explicit evaluation caller, generation and host required")
	}
	if err := ValidateSelection(j.Agent, j.Harness, j.Model, j.Effort); err != nil {
		return err
	}
	if !filepath.IsAbs(j.Workspace) || strings.TrimSpace(j.Prompt) == "" {
		return errors.New("absolute workspace and prompt required")
	}
	if (len(j.Revision) != sha1Length && len(j.Revision) != sha256Length) || strings.Trim(j.Revision, hexDigits) != "" {
		return errors.New("expected full synthetic snapshot commit ID")
	}
	return j.validateScope()
}

func (j Job) validateScope() error {
	switch j.Kind {
	case engineering:
		if len(j.OwnedPaths) == 0 || len(j.Axes) != 0 {
			return errors.New("engineering needs owned paths and no axes")
		}
		for _, path := range j.OwnedPaths {
			if !filepath.IsLocal(path) {
				return fmt.Errorf("owned path %q outside workspace", path)
			}
		}
	case discovery:
		if len(j.Axes) == len(bench.Axes) {
			return errors.New("assign a specialist scope to each Discovery worker")
		}
		if len(j.Axes) == 0 || len(j.OwnedPaths) != 0 {
			return errors.New("discovery needs axes and no owned paths")
		}
		for i, a := range j.Axes {
			if !slices.Contains(bench.Axes, a) || slices.Contains(j.Axes[:i], a) {
				return fmt.Errorf("unknown or duplicate axis %q", a)
			}
		}
	default:
		return fmt.Errorf("unknown job kind %q", j.Kind)
	}
	return nil
}

// Check each connection, including the second one needed while Watch is open.
// Never consult the ambient Vada socket, HTTP proxies or the supplied TCP address.
func (cfg Config) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	path := cfg.Socket
	dir := filepath.Dir(path)
	if !filepath.IsAbs(path) || filepath.Base(dir) != "vada-eval" || filepath.Base(path) != "sessions.sock" {
		return nil, errors.New("expected absolute path to vada-eval/sessions.sock")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path || !private(dir, os.ModeDir) || !private(path, os.ModeSocket) {
		return nil, errors.New("evaluation socket and directory must be private, owned and free of symlinks")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("dial evaluation socket: %w", err)
	}
	return conn, nil
}

func private(path string, kind os.FileMode) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Type() != kind || info.Mode().Perm()&0077 != 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int64(stat.Uid) == int64(os.Geteuid()) && (kind != os.ModeSocket || stat.Nlink == 1)
}
