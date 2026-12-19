package enginehost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// A queued merge gate receives a fresh checkout before its grant. Recheck
// that checkout and the owner's authorization immediately before execution.
func TestMergeGateResumesOnlyOnAuthorizedCheckout(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"success", "failed", "stale", "dirty", "moved"} {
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
