package enginehost

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// A queued merge gate receives a fresh checkout before its grant. Recheck
// that checkout and the owner's authorization immediately before execution.
func TestMergeGateResumesOnlyOnAuthorizedCheckout(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"success", "failed", "stale", "dirty", "ignored", "moved"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			f := nodeCheckSetup(t)
			script := "git rev-parse HEAD"
			if scenario == "failed" {
				script += "; exit 3"
			}
			c := nodeCheckOf(f.head, 60, "/bin/sh", "-c", script)
			c.Path = store.OrdinaryMergePath("integrator")
			c.Gate = "check"
			if err := f.st.AddNodeCheck(t.Context(), c, time.Now()); err != nil {
				t.Fatal(err)
			}
			f.checks.SetReleaseFence(func(_ context.Context, got store.NodeCheck) (string, error) {
				if !got.MatchesMergeGate(c) || scenario == "stale" {
					return "", errors.New("stale authority")
				}
				return "", nil
			})
			queue := make(chan struct{})
			f.pools.queue = queue
			f.pools.firstRequest = make(chan struct{})
			if err := f.checks.Resume(t.Context()); err != nil {
				t.Fatal(err)
			}
			<-f.pools.firstRequest
			wt := filepath.Join(f.checks.worktrees, c.ID)
			if scenario == "dirty" {
				if err := os.WriteFile(filepath.Join(wt, "unexpected"), []byte("other"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// The fixture repository ignores fakeclaude.*. A first launch still
			// refuses ignored output it did not produce.
			if scenario == "ignored" {
				if err := os.WriteFile(filepath.Join(wt, "fakeclaude.out"), []byte("other"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "moved" {
				stepGitTestRun(
					t,
					wt,
					"-c",
					"user.name=Test",
					"-c",
					"user.email=test@example.test",
					"commit",
					"--allow-empty",
					"-qm",
					"Other commit",
				)
			}
			close(queue)
			nodeCheckEnded(t, f.ended)
			got := nodeCheckStored(t, f.st)
			flow := store.EpicFlow{Checks: []store.NodeCheck{got}}
			_, err := flow.MergeReceipt(c)
			switch scenario {
			case "success", "failed":
				if (err == nil) != (scenario == "success") || strings.TrimSpace(got.Stdout) != f.head ||
					got.NotRun != "" ||
					scenario == "failed" && got.Exit != 3 {
					t.Fatalf("receipt %+v: %v", got, err)
				}
			default:
				if err == nil || got.NotRun == "" || got.Stdout != "" {
					t.Fatalf("executed despite %s: %+v", scenario, got)
				}
			}
			if _, err = f.checks.Run(t.Context(), c); err != nil || len(f.pools.requested()) != 1 {
				t.Fatalf("replayed check: %v", err)
			}
		})
	}
}

// A hold stops the first attempt after it wrote ignored output. Only after the
// fence authorizes the relaunch is that output removed, and the relaunch runs
// at the pinned revision. A refused fence or any other change still stops it.
func TestMergeGateRelaunchAfterStop(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"authorized", "revoked", "moved", "untracked", "tracked"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			marks := t.TempDir()
			first, ready := filepath.Join(marks, "first"), filepath.Join(marks, "ready")
			if err := syscall.Mkfifo(ready, 0o600); err != nil {
				t.Fatal(err)
			}
			f := nodeCheckSetupWith(t, func(cfg *NodeChecksConfig) {
				cfg.Environ = append(cfg.Environ, "FIRST="+first, "READY="+ready)
			})
			stepGitTestWrite(t, f.repo, ".gitignore", "test-artifacts/\n")
			stepGitTestRun(t, f.repo, "add", ".gitignore")
			stepGitTestRun(t, f.repo, "commit", "-qm", "Ignore test output")
			head := stepGitTestRun(t, f.repo, "rev-parse", "HEAD")
			c := nodeCheckOf(head, 60, "/bin/sh", "-c",
				`if [ -e "$FIRST" ]; then ls test-artifacts 2>/dev/null; git rev-parse HEAD; exit 0; fi; `+
					`: > "$FIRST"; mkdir test-artifacts; echo partial > test-artifacts/out; `+
					`echo ready > "$READY"; exec sleep 60`)
			c.Path, c.Gate = store.OrdinaryMergePath("integrator"), "check"
			wt := filepath.Join(f.checks.worktrees, c.ID)
			var fences atomic.Int32
			f.checks.SetReleaseFence(func(_ context.Context, got store.NodeCheck) (string, error) {
				if !got.MatchesMergeGate(c) {
					return "", errors.New("stale authority")
				}
				if fences.Add(1) == 1 {
					return "", nil
				}
				if _, err := os.Stat(filepath.Join(wt, "test-artifacts", "out")); err != nil {
					t.Errorf("checkout changed before the relaunch was authorized: %v", err)
				}
				var err error
				switch scenario {
				case "revoked":
					return "", errors.New("authority withdrawn")
				case "moved":
					cmd := exec.Command("git", "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
						"-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", "Other commit")
					cmd.Dir = wt
					_, err = cmd.CombinedOutput()
				case "untracked":
					err = os.WriteFile(filepath.Join(wt, "unexpected"), []byte("other"), 0o600)
				case "tracked":
					err = os.WriteFile(filepath.Join(wt, "README"), []byte("changed\n"), 0o600)
				}
				if err != nil {
					t.Errorf("change checkout for %s: %v", scenario, err)
				}
				return "", nil
			})
			f.pools.stop = make(chan struct{})
			if _, err := f.checks.Run(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			// The first attempt has written its ignored output and is still running.
			if _, err := os.ReadFile(ready); err != nil {
				t.Fatal(err)
			}
			f.pools.stopGrant()
			nodeCheckEnded(t, f.ended)
			got := nodeCheckStored(t, f.st)
			flow := store.EpicFlow{Checks: []store.NodeCheck{got}}
			_, err := flow.MergeReceipt(c)
			if n := fences.Load(); n != 2 || len(f.pools.requested()) != 2 {
				t.Fatalf("fence consulted %d times for %d grants, want one per launch", n, len(f.pools.requested()))
			}
			if scenario == "authorized" {
				if err != nil || got.Exit != 0 || got.NotRun != "" || strings.TrimSpace(got.Stdout) != head {
					t.Fatalf("authorized relaunch %+v: %v", got, err)
				}
				return
			}
			if err == nil || got.NotRun == "" || got.Stdout != "" {
				t.Fatalf("relaunched despite %s: %+v", scenario, got)
			}
		})
	}
}

// A grant with no surviving holder result is an uncertain launch. Recovering
// it must neither manufacture a pass nor ask for another grant.
func TestMergeGateLostHolderDoesNotRelaunch(t *testing.T) {
	t.Parallel()
	f := nodeCheckSetup(t)
	c := nodeCheckOf(f.head, 60, "/bin/sh", "-c", "exit 0")
	c.Path, c.Gate = store.OrdinaryMergePath("integrator"), "check"
	if err := f.st.AddNodeCheck(t.Context(), c, time.Now()); err != nil {
		t.Fatal(err)
	}
	holder := nodeCheckHolderDir(t, f.checks, c)
	if err := os.MkdirAll(holder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetNodeCheckGrant(t.Context(), c.ID, "grant-1", holder); err != nil {
		t.Fatal(err)
	}
	f.checks.SetReleaseFence(func(context.Context, store.NodeCheck) (string, error) {
		t.Error("attempted another launch")
		return "", errors.New("unexpected retry")
	})
	if err := f.checks.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	nodeCheckEnded(t, f.ended)
	got := nodeCheckStored(t, f.st)
	flow := store.EpicFlow{Checks: []store.NodeCheck{got}}
	if _, err := flow.MergeReceipt(
		c,
	); err == nil || errors.Is(err, store.ErrNoNodeCheck) || got.NotRun != store.LostAtRestart ||
		len(f.pools.requested()) != 0 {
		t.Fatalf("uncertain launch not held: %+v %v", got, err)
	}
}
