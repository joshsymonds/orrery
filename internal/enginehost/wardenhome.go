package enginehost

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// wardenHomeMessage is the message of the one commit of the warden's home, and wardenHomePerm the mode its directory and
// any missing parent are made with.
const (
	wardenHomeMessage = "the warden's home: read-only warden steps run at this commit"
	wardenHomePerm    = 0o700
)

// WardenHome makes dir on host the repository the warden's steps run in, unless it is one already: a git repository
// whose HEAD names a commit, which a read-only step needs to check out. It makes dir and its parents, inits a repository
// there and commits one empty commit, with no hook run and no signing, and returns dir. It holds nothing of any
// project: a warden step judges from its prompt alone. A caller that may call it from two goroutines at once holds
// its own lock around it.
func WardenHome(ctx context.Context, host hostexec.Host, dir string) (string, error) {
	if _, err := stepGitResolve(ctx, host, dir, "HEAD"); err == nil {
		return dir, nil
	}
	if err := host.MkdirAll(ctx, dir, wardenHomePerm); err != nil {
		return "", fmt.Errorf("make the warden's home %s: %w", dir, err)
	}
	if _, err := stepGit(ctx, host, dir, "init", "-q"); err != nil {
		return "", fmt.Errorf("init the warden's home: %w", err)
	}
	if _, err := stepGit(ctx, host, dir,
		"-c", "user.name=orrery", "-c", "user.email=orrery@localhost", "-c", "commit.gpgsign=false",
		"commit", "-q", "--no-verify", "--allow-empty", "-m", wardenHomeMessage,
	); err != nil {
		return "", fmt.Errorf("commit the warden's home: %w", err)
	}
	return dir, nil
}
