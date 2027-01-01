package history

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

// Patch returns the committed diff from the invocation base to the retained
// result, even for a blocked attempt. An unchanged result is an empty patch.
// Only the caller supplies the trusted local repository.
func Patch(ctx context.Context, item bench.Case, repo string) (string, error) {
	if item.Input.Kind != engineering || len(item.Gold.Runs) != 1 {
		return "", errors.New("expected one recorded engineering attempt")
	}
	base, result := item.Input.Revision, item.Gold.Runs[0].Revision
	if !revision(base) || !revision(result) {
		return "", errors.New("invalid historical commit ID")
	}
	dir, err := filepath.Abs(repo)
	if err != nil || repo == "" {
		return "", errors.New("invalid historical repository")
	}
	// #nosec G204 -- Only two validated full hexadecimal IDs vary, both after --end-of-options.
	cmd := exec.CommandContext(ctx, "git", "--no-lazy-fetch", "--no-replace-objects",
		"-c", "core.fsmonitor=false", "-c", "core.hooksPath="+os.DevNull,
		"diff", "--binary", "--no-ext-diff", "--no-textconv", "--no-color",
		"--default-prefix", "--no-renames", "--ignore-submodules=none",
		"--end-of-options", base+"^{commit}", result+"^{commit}", "--")
	cmd.Dir = dir
	cmd.Env = []string{
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ALLOW_PROTOCOL=",
		"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir),
	}
	out, err := cmd.Output()
	if err != nil {
		return "", errors.Join(ctx.Err(), errors.New("cannot diff historical commits locally"))
	}
	return string(out), nil
}

func revision(s string) bool {
	const length = 40
	return len(s) == length && strings.Trim(s, "0123456789abcdef") == ""
}
