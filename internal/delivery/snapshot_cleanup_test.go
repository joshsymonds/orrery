package delivery

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

func snapshotPacks(t *testing.T, root string) []string {
	t.Helper()
	var packs []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && entry.Name() == packFile {
			packs = append(packs, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return packs
}

func TestRemoteSnapshotLostReply(t *testing.T) {
	f := newCaptureFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var short atomic.Bool
	written := make(chan string, 1)
	run := func(nodeCtx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		answer, err := idleNode(nodeCtx, root, scope, q)
		if q.Operation == snapshotCommand && err == nil && ctx.Err() == nil {
			written <- answer.Root
			cancel()
			return nil, errors.New("lost snapshot reply")
		}
		if q.Operation == snapshotCommand && err == nil && short.Swap(false) {
			answer.Source.Size--
		}
		return answer, err
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run}, &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192})
	i := &v1.Invocation{Host: "builder", Workspace: f.repo}
	pack := filepath.Join(t.TempDir(), packFile)
	if _, err := f.snapshotWorkspace(ctx, i, &v1.Schedule{}, "", pack); err == nil {
		t.Fatal("accepted lost reply")
	}
	var root string
	select {
	case root = <-written:
	default:
		t.Fatal("node never packed source")
	}
	if packs := snapshotPacks(t, root); len(packs) != 0 {
		t.Errorf("lost reply stranded %v", packs)
	}
	t.Run("TestScheduledRemotePackSize", func(t *testing.T) {
		short.Store(true)
		if _, err := f.snapshotWorkspace(
			t.Context(),
			i,
			&v1.Schedule{},
			"",
			pack,
		); !errors.Is(err, transport.ErrInvalid) || exists(filepath.Dir(pack), packFile) ||
			len(snapshotPacks(t, root)) != 0 {
			t.Fatal("accepted or retained oversized remote pack", err)
		}
	})
	src, err := f.snapshotWorkspace(t.Context(), i, &v1.Schedule{}, "", pack)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(pack)
	if err != nil || digestBytes(data) != src.Pack || len(snapshotPacks(t, root)) != 0 {
		t.Fatalf("retry failed: %v", err)
	}
}

func TestRemoteSnapshotControllerLoss(t *testing.T) {
	repo := t.TempDir()
	roleGit(t, repo, "init", "-q", "-b", "main")
	roleGit(t, repo, "-c", "user.name=Test", "-c", "user.email=a@b.test", "commit", "--allow-empty", "-m", "base")
	stateDir := t.TempDir()
	snapshot := func(id string) string {
		t.Helper()
		answer, err := NodeCommand(t.Context(), stateDir, "", &wire.CommandWork{
			Execution: id, Operation: snapshotCommand, Directory: repo, Snapshot: &v1.Schedule{},
		})
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(answer.Root, "commands", id)
	}
	lost := snapshot("lost")
	if packs := snapshotPacks(t, stateDir); !slices.Equal(packs, []string{filepath.Join(lost, packFile)}) {
		t.Fatalf("lost snapshot packs %v", packs)
	}
	old := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(lost, old, old); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(filepath.Dir(lost), "live")
	if err := os.Mkdir(live, 0o700); err != nil {
		t.Fatal(err)
	}
	livePack := filepath.Join(live, packFile)
	if err := os.WriteFile(livePack, []byte("live"), 0o600); err != nil {
		t.Fatal(err)
	}
	retry := snapshot("retry")
	if _, err := os.Stat(lost); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected lost directory to expire, got %v", err)
	}
	want := []string{livePack, filepath.Join(retry, packFile)}
	if packs := snapshotPacks(t, stateDir); !slices.Equal(packs, want) {
		t.Fatalf("packs %v, want %v", packs, want)
	}
}

func TestRemoteSnapshotLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		lock, err := holder.Lock(filepath.Join(dir, "packing"))
		if err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-2 * snapshotLease)
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
		if err := expireSnapshot(dir); err != nil {
			t.Fatal(err)
		}
		if err := leaseSnapshot(dir); err != nil {
			t.Fatal(err)
		}
		if err := lock.Close(); err != nil {
			t.Fatal(err)
		}
		<-time.After(snapshotLease - time.Second)
		if _, err := os.Stat(dir); err != nil {
			t.Fatal(err)
		}
		<-time.After(time.Second)
		synctest.Wait()
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("abandoned snapshot survived expiry: %v", err)
		}
	})
}

// Redirect the gitfile or commondir through an external symlink without
// touching either checkout. Both identity reads see the original clone.
func TestSnapshotGitRedirect(t *testing.T) {
	for _, marker := range []string{".git", "parent", "commondir"} {
		t.Run(marker, func(t *testing.T) {
			root := t.TempDir()
			repo := replacementRepos(t, root, true)
			want := strings.TrimSpace(roleGit(t, repo, "rev-parse", "HEAD"))
			dir := filepath.Join(root, "work")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(root, "target")
			if err := os.Symlink("target", filepath.Join(root, "current")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(repo, link); err != nil {
				t.Fatal(err)
			}
			admin := filepath.Join(dir, ".git")
			write := func(name, data string) {
				t.Helper()
				if err := os.WriteFile(name, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch marker {
			case ".git":
				write(admin, "gitdir: ../current/.git\n")
			case "parent":
				// Git discovers the marker above its configured worktree.
				for _, clone := range []string{repo, repo + "-new"} {
					roleGit(t, clone, "config", "core.worktree", dir)
				}
				write(filepath.Join(root, ".git"), "gitdir: "+root+"/current/.git\n")
			case "commondir":
				if err := os.Mkdir(admin, 0700); err != nil {
					t.Fatal(err)
				}
				write(filepath.Join(admin, "HEAD"), "ref: "+roleGit(t, repo, "symbolic-ref", "HEAD"))
				write(filepath.Join(admin, marker), root+"/current/.git\n")
			}
			q := &wire.CommandWork{
				Operation: snapshotCommand, Execution: "redirect", Directory: dir, Snapshot: &v1.Schedule{},
			}
			path := os.Getenv("PATH")
			installGitRedirect(t, root, repo, link)
			answer, err := NodeCommand(t.Context(), root, "", q)
			if err == nil || !exists(root, "restored") || len(snapshotPacks(t, root)) != 0 {
				t.Fatalf("accepted redirected snapshot or retained pack: %v, %v", answer.GetSource(), err)
			}

			// The same layout must work when the external link stays put.
			t.Setenv("PATH", path)
			answer, err = NodeCommand(t.Context(), root, "", q)
			src := answer.GetSource()
			if err != nil || src.GetRevision() != want ||
				src.GetCheckout().GetCommonId() != sourceID(filepath.Join(repo, ".git")) {
				t.Fatalf("stable snapshot: want %s from original clone, got %v, %v", want, src, err)
			}
		})
	}
}

func installGitRedirect(t *testing.T, root, repo, link string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("REAL_GIT", git)
	t.Setenv("REPO", repo)
	t.Setenv("LINK", link)
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(root, "git"), []byte(`#!/bin/sh
set -e
case " $* " in
  *" --is-inside-work-tree "*) ln -sfn "$REPO-new" "$LINK";;
esac
"$REAL_GIT" "$@"
case " $* " in
  *" pack-objects "*)
    test "$(readlink "$LINK")" = "$REPO-new"
    ln -sfn "$REPO" "$LINK"
    touch "$REPO/../restored";;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
}

// If HEAD disappears, Git discovery can fall through a .git directory
// to another repository configured for the very same worktree.
func TestSnapshotGitFallback(t *testing.T) {
	root := t.TempDir()
	repo := replacementRepos(t, root, true)
	roleGit(t, repo+"-new", "config", "core.worktree", repo)
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: repo-new/.git\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("REAL_GIT", git)
	t.Setenv("REPO", repo)
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	if err = os.WriteFile(filepath.Join(root, "git"), []byte(`#!/bin/sh
set -e
case " $* " in
  *" --is-inside-work-tree "*) mv "$REPO/.git/HEAD" "$REPO/.git/hidden";;
esac
"$REAL_GIT" "$@"
case " $* " in
  *" pack-objects "*) mv "$REPO/.git/hidden" "$REPO/.git/HEAD";;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	answer, err := NodeCommand(t.Context(), root, "", &wire.CommandWork{
		Operation: snapshotCommand, Execution: "fallback", Directory: repo, Snapshot: &v1.Schedule{},
	})
	if err == nil || !exists(repo, ".git/hidden") || len(snapshotPacks(t, root)) != 0 {
		t.Fatalf("snapshot fell through to another repository: %v, %v", answer.GetSource(), err)
	}
}

// Replace the checkout after Git writes the last bytes of the pack.
func TestSnapshotCheckoutReplacement(t *testing.T) {
	t.Run("one way", func(t *testing.T) { checkCheckoutReplacement(t, false, false) })
	t.Run("restored", func(t *testing.T) { checkCheckoutReplacement(t, true, false) })
	t.Run("nested", func(t *testing.T) { checkCheckoutReplacement(t, true, true) })
}

func replacementRepos(t *testing.T, root string, distinct bool) string {
	t.Helper()
	repo := filepath.Join(root, "repo")
	roleGit(t, root, "init", "-q", repo)
	roleGit(
		t,
		repo,
		"-c",
		"user.name=Test",
		"-c",
		"user.email=test@example.test",
		"commit",
		"--allow-empty",
		"-qm",
		"base",
	)
	roleGit(t, root, "clone", "-q", repo, repo+"-new")
	if distinct {
		roleGit(
			t,
			repo+"-new",
			"-c",
			"user.name=Test",
			"-c",
			"user.email=test@example.test",
			"commit",
			"--allow-empty",
			"-qm",
			"other",
		)
	}
	return repo
}

func checkCheckoutReplacement(t *testing.T, restore, nested bool) {
	t.Helper()
	root := t.TempDir()
	repo := replacementRepos(t, root, restore)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if restore {
		t.Setenv("SWAP_BACK", "yes")
	}
	dir := repo
	if nested {
		dir = filepath.Join(repo, "sub")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NESTED", "yes")
	}
	t.Setenv("REAL_GIT", git)
	t.Setenv("REPO", repo)
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	if err = os.WriteFile(filepath.Join(root, "git"), []byte(`#!/bin/sh
set -e
if [ "$NESTED" = yes ]; then
  case " $* " in
    *" --is-inside-work-tree "*) mv "$REPO-new/.git" "$REPO/sub/.git";;
  esac
  "$REAL_GIT" "$@"
  case " $* " in
    *" pack-objects "*) mv "$REPO/sub/.git" "$REPO-new/.git"; touch "$REPO-old";;
  esac
  exit 0
fi
"$REAL_GIT" "$@"
case " $* " in
  *" --is-inside-work-tree "*)
    if [ "$SWAP_BACK" = yes ] && [ -d "$REPO-new" ]; then
      mv "$REPO" "$REPO-away"; mv "$REPO-new" "$REPO"
    fi;;
  *" pack-objects "*)
    mv "$REPO" "$REPO-old"
    if [ "$SWAP_BACK" = yes ]; then mv "$REPO-away" "$REPO"; else mv "$REPO-new" "$REPO"; fi;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	_, err = NodeCommand(
		t.Context(),
		root,
		"",
		&wire.CommandWork{
			Operation: snapshotCommand,
			Execution: "replacement",
			Directory: dir,
			Snapshot:  &v1.Schedule{},
		},
	)
	if err == nil || !exists(root, "repo-old") || len(snapshotPacks(t, root)) != 0 {
		t.Fatalf("snapshot crossed checkouts or retained pack: %v", err)
	}
}
