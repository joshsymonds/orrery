package verify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const coreutils = "coreutils"

type runtimeProfile struct {
	path string
	args []string
}

// Only the verifier operator can select a runtime. Neither patch nor oracle
// supplies commands, paths or environment variables.
func runtimeFor(ctx context.Context, tmp string) (runtimeProfile, error) {
	switch profile := os.Getenv("VADA_EVAL_RUNTIME"); profile {
	case "":
		return runtimeProfile{path: "/go/bin"}, nil
	case "postgres", "postgres-git":
		return postgresRuntime(ctx, tmp, profile == "postgres-git")
	default:
		return runtimeProfile{}, errors.New("unknown verifier runtime")
	}
}

func storeOutput(path string) bool {
	return regexp.MustCompile(`^/nix/store/[a-z0-9]{32}-[A-Za-z0-9+._?=-]+$`).MatchString(path)
}

// Reject aggregate profiles even if they contain a binary of the right name.
func validTool(path, name, pkg string) bool {
	dir, bin := filepath.Dir(path), filepath.Base(path)
	root := filepath.Dir(dir)
	_, output, _ := strings.Cut(filepath.Base(root), "-")
	return storeOutput(root) && strings.HasPrefix(output, pkg+"-") && filepath.Base(dir) == "bin" &&
		(bin == name || pkg == coreutils && bin == coreutils)
}

func postgresRuntime(ctx context.Context, tmp string, withGit bool) (runtimeProfile, error) {
	unavailable := errors.New("postgres verifier runtime unavailable")
	var profile runtimeProfile
	var roots []string
	type executable struct{ name, pkg string }
	tools := []executable{
		{"bash", "bash"}, {"cmp", "diffutils"}, {"flock", "util-linux"}, {"initdb", "postgresql"},
		{"mktemp", coreutils}, {"cat", coreutils}, {"stat", coreutils}, {"rm", coreutils},
	}
	if withGit {
		tools = append(tools, executable{"git", "git"})
	}
	for _, tool := range tools {
		bin, err := exec.LookPath(tool.name)
		if err != nil {
			return runtimeProfile{}, unavailable
		}
		path, err := filepath.EvalSymlinks(bin)
		if err != nil || !validTool(path, tool.name, tool.pkg) {
			return runtimeProfile{}, unavailable
		}
		dir := filepath.Dir(path)
		root := filepath.Dir(dir)
		if !slices.Contains(roots, root) {
			roots = append(roots, root)
		}
		if tool.name == "initdb" {
			// PostgreSQL locates postgres and its shared data relative to argv[0].
			profile.path = "/go/bin:/bin:" + dir
		} else {
			profile.args = append(profile.args, "--symlink", path, "/bin/"+tool.name)
		}
	}

	// Query installed outputs only. Never bind a profile or the store itself.
	args := append([]string{"--option", "substitute", "false", "--query", "--requisites"}, roots...)
	// #nosec G204 -- fixed query and canonical store outputs for the tools above.
	cmd := exec.CommandContext(ctx, "nix-store", args...)
	cmd.Dir, cmd.Env = tmp, []string{}
	out, err := cmd.Output()
	if err != nil {
		return runtimeProfile{}, unavailable
	}
	for root := range strings.SplitSeq(strings.TrimSuffix(string(out), "\n"), "\n") {
		if !storeOutput(root) {
			return runtimeProfile{}, unavailable
		}
		info, statErr := os.Lstat(root)
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 {
			return runtimeProfile{}, unavailable
		}
		profile.args = append(profile.args, "--ro-bind", root, root)
	}

	// initdb looks up the effective uid. Never expose the host account database.
	passwd := filepath.Join(tmp, "passwd")
	entry := fmt.Sprintf("fixture:x:%d:%d::/tmp:/bin/sh\n", os.Geteuid(), os.Getegid())
	if os.WriteFile(passwd, []byte(entry), 0o600) != nil {
		return runtimeProfile{}, unavailable
	}
	profile.args = append(profile.args, "--symlink", "bash", "/bin/sh", "--ro-bind", passwd, "/etc/passwd")
	return profile, nil
}
