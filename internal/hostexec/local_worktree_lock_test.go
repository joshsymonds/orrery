package hostexec

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

// worktreeRaceWorkers and worktreeRaceRounds size TestLocalGitWorktreeChangesDoNotRace: enough adds and removes at once
// on one repository that, without the worktree lock, one add meets .git/worktrees removed under it.
const (
	worktreeRaceWorkers = 16
	worktreeRaceRounds  = 10
)

// TestLocalGitWorktreeChangesDoNotRace checks that git worktree adds and removes that run at once on one repository all
// succeed. git removes .git/worktrees with the repository's last worktree, so an add running beside such a remove can
// find the directory gone and fail; Local.Git runs each such command under the repository's worktree lock. The workers
// are real goroutines and wait only on their own commands.
func TestLocalGitWorktreeChangesDoNotRace(t *testing.T) {
	t.Parallel()
	repo := gitInit(t)
	if out, err := exec.CommandContext(t.Context(), "git", "-C", repo, "-c", "user.name=t", "-c", "user.email=t@t",
		"commit", "-q", "--allow-empty", "-m", "base").CombinedOutput(); err != nil {
		t.Fatalf("commit the base: %v\n%s", err, out)
	}
	local := NewLocal()
	worktrees := t.TempDir()
	errs := make(chan error, worktreeRaceWorkers*worktreeRaceRounds)
	var wg sync.WaitGroup
	for worker := range worktreeRaceWorkers {
		wg.Go(func() {
			for round := range worktreeRaceRounds {
				path := filepath.Join(worktrees, fmt.Sprintf("w%d-%d", worker, round))
				if _, err := local.Git(t.Context(), GitCall{
					Dir: repo, Args: []string{"worktree", "add", "--detach", path, "HEAD"},
				}); err != nil {
					errs <- fmt.Errorf("add %s: %w", path, err)
					return
				}
				if _, err := local.Git(t.Context(), GitCall{
					Dir: repo, Args: []string{"worktree", "remove", "--force", path},
				}); err != nil {
					errs <- fmt.Errorf("remove %s: %w", path, err)
					return
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// TestChangesWorktreesNamesTheCommandsThatChangeWorktrees checks which git commands take the worktree lock: the worktree
// subcommands that add, remove, move or prune a worktree, and no other command.
func TestChangesWorktreesNamesTheCommandsThatChangeWorktrees(t *testing.T) {
	t.Parallel()
	for args, want := range map[string]bool{
		"worktree add": true, "worktree remove": true, "worktree move": true, "worktree prune": true,
		"worktree list": false, "worktree": false, "status": false, "rev-parse HEAD": false,
	} {
		if got := changesWorktrees(splitArgs(args)); got != want {
			t.Errorf("changesWorktrees(%q) = %v, want %v", args, got, want)
		}
	}
}

// splitArgs splits a space-separated argument list.
func splitArgs(s string) []string {
	var args []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ' ' {
			if i > start {
				args = append(args, s[start:i])
			}
			start = i + 1
		}
	}
	return args
}
