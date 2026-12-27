package delivery

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleet "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// A failed or unknown verdict is never stored as an established result with
// exit code zero. Unknown has no result at all, so it is NoExit.
func TestVerdictExitIsNeverZeroForFailedOrUnknown(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		outcome rollout.Outcome
		exit    int32
		want    int32
	}{
		{"failed without an unhealthy check", rollout.Failed, 0, 1},
		{"failed with an unobserved check", rollout.Failed, capture.NoExit, 1},
		{"failed keeps its check's code", rollout.Failed, 7, 7},
		{"unknown with no checks", rollout.Unknown, 0, capture.NoExit},
		{"unknown after a passing check", rollout.Unknown, 0, capture.NoExit},
		{"healthy stays zero", rollout.Healthy, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := verdictExit(tc.outcome, tc.exit); got != tc.want {
				t.Fatalf("verdictExit(%s, %d) = %d, want %d", tc.outcome, tc.exit, got, tc.want)
			}
		})
	}
}

// A command whose deadline passed before its host could launch it certainly
// did not start, so it is not started and not lost.
func TestDeadlineBeforeLaunchIsNotStarted(t *testing.T) {
	t.Parallel()
	j := &job{Attempt: &v1.CommandAttempt{Execution: "exec-1"}}
	r := j.failure(clock.System{}, expiredBeforeLaunch)
	out := outcomeOf(r)
	if !out.NotStarted || out.Lost {
		t.Fatalf("outcome = %+v, want NotStarted and not Lost", out)
	}
}

// A read has no guard, so its host keeps nothing once the controller has the
// receipt. A guarded command keeps its record for the host to judge.
func TestNodeCleanDropsReadSpool(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	root := filepath.Join(state, "delivery")
	ids := map[string]bool{"read-done": true, "run-guarded": false}
	for id, read := range ids {
		dir := filepath.Join(root, "commands", id)
		if err := os.MkdirAll(filepath.Join(dir, "work", "checkout"), 0o700); err != nil {
			t.Fatal(err)
		}
		j := &job{
			OnNode: true, Disposable: true, Root: root, Dir: filepath.Join(dir, "work", "checkout"),
			Attempt: &v1.CommandAttempt{Execution: id, Origin: operationOrigin},
		}
		if !read {
			j.Attempt.Guard = &v1.CommandGuard{StartBy: 1, Operation: "op"}
		}
		if err := persist(filepath.Join(dir, "request"), j); err != nil {
			t.Fatal(err)
		}
		q := &fleet.CommandWork{Operation: cleanCommand, Execution: id}
		if _, err := NodeCommand(context.Background(), state, "", q); err != nil {
			t.Fatalf("clean %s: %v", id, err)
		}
	}
	if exists(filepath.Join(root, "commands"), "read-done") {
		t.Fatal("the spool of a finished read is still on the host")
	}
	if !exists(filepath.Join(root, "commands"), "run-guarded") {
		t.Fatal("the record of a guarded command was removed before it was judged")
	}
}

// A recovery's checkout takes a name that no earlier process has left, so a
// dirty leftover cannot block the owner's retry.
func TestRecoveryCheckoutSkipsLeftovers(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	j := &job{Dir: filepath.Join(base, "attempt-x")}
	if err := os.Mkdir(j.Dir+"-recovery-1", 0o700); err != nil {
		t.Fatal(err)
	}
	if got, want := j.recoveryDir(), j.Dir+"-recovery-2"; got != want {
		t.Fatalf("recoveryDir() = %s, want %s", got, want)
	}
	if got, want := j.recoveryDir(), j.Dir+"-recovery-3"; got != want {
		t.Fatalf("second recoveryDir() = %s, want %s", got, want)
	}
}

// A restoring write may start within the plan's own start window, but never
// past the owner's permit to restore.
func TestRestoreWindowFollowsThePlan(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_800_000_000, 0)
	long := &rollout.Transition{StartSeconds: 600}
	cases := []struct {
		name  string
		t     *rollout.Transition
		until time.Time
		want  time.Time
	}{
		{"no plan window uses the minute", &rollout.Transition{}, time.Time{}, now.Add(time.Minute)},
		{"plan window is honored", long, time.Time{}, now.Add(600 * time.Second)},
		{"permit ends first", long, now.Add(30 * time.Second), now.Add(30 * time.Second)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := restoreBy(now, tc.t, tc.until); !got.Equal(tc.want) {
				t.Fatalf("restoreBy() = %v, want %v", got, tc.want)
			}
		})
	}
}

// The owner may not restore once the controller has judged the command, even
// when the host decided first and so holds the decision file as host.
func TestOwnerCannotRestoreAfterControllerJudgedOnHost(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "receipt"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if who, err := decided(dir, byHost); err != nil || who != byHost {
		t.Fatalf("host decision = %q, %v", who, err)
	}
	if err := judgeOnHost(dir); err != nil {
		t.Fatal(err)
	}
	plan := &rollout.Transition{Recovery: &rollout.Recovery{Restore: &rollout.Call{}}}
	var j job
	_, err := restorationLease(clock.System{}, dir, plan)
	if err == nil || err.Error() != "the controller has judged this command, decide there" {
		t.Fatalf("restorationLease() = %v, want refusal after the controller judged", err)
	}
	// The same marker may have appeared after the owner's initial check.
	if late := j.restoreUnderLease(clock.System{}, dir); late == nil || late.Error() != err.Error() {
		t.Fatalf("after acquiring the lease: %v", late)
	}
}

// Reads that a stopped controller left behind are collected once no worker
// holds them. One a worker still holds is kept.
func TestSweepCollectsAbandonedReadsOnly(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	c := &Controller{root: root, log: slog.New(slog.DiscardHandler)}
	for _, id := range []string{"read-free", "read-held", "integrate-free"} {
		dir := filepath.Join(root, "commands", id)
		if err := holder.PrepareDir(dir); err != nil {
			t.Fatal(err)
		}
		j := &job{Root: root, Dir: filepath.Join(t.TempDir(), "attempt-"+id),
			Attempt: &v1.CommandAttempt{Execution: id, Origin: operationOrigin}}
		if err := persist(filepath.Join(dir, "request"), j); err != nil {
			t.Fatal(err)
		}
	}
	held, err := holder.Lock(filepath.Join(root, "commands", "read-held", "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	c.sweepReads(context.Background())

	if exists(filepath.Join(root, "commands"), "read-free") ||
		exists(filepath.Join(root, "commands"), "integrate-free") {
		t.Fatal("an abandoned read was not swept")
	}
	if !exists(filepath.Join(root, "commands"), "read-held") {
		t.Fatal("a read that a worker still holds was swept")
	}
}

func TestWatchedDuringOwnerRestoration(t *testing.T) {
	dir := t.TempDir()
	if _, err := decided(dir, byHost); err != nil {
		t.Fatal(err)
	}
	if err := persist(filepath.Join(dir, "receipt"), &receipt{Execution: "switch"}); err != nil {
		t.Fatal(err)
	}
	if err := persist(
		filepath.Join(dir, recoveryFile),
		&v1.HostRecovery{Outcome: string(rollout.Unknown)},
	); err != nil {
		t.Fatal(err)
	}
	if err := judgeOnHost(dir); err != nil {
		t.Fatal(err)
	}
	if got, err := watched(dir, "switch", true); !errors.Is(err, errAwait) {
		t.Fatalf("returned prior recovery while lease held: %v %v", got, err)
	}
}

func TestRecoveryEffects(t *testing.T) {
	service := rollout.Resource{Kind: "service", ID: "api"}
	database := rollout.Resource{Kind: "database", ID: "main"}
	l := &rollout.Ledger{Transitions: []rollout.Progress{{
		Transition: rollout.Transition{
			Changes: []rollout.Change{{Resource: service}, {Resource: database}},
			Recovery: &rollout.Recovery{
				Restore: &rollout.Call{
					Binding: rollout.Binding{
						Writes: []rollout.Reach{{Kind: service.Kind, ID: service.ID, Action: rollout.RestoreAction}},
					},
				},
			},
		},
		Attempts: []rollout.Dispatch{{Recovered: &rollout.Recovered{Outcome: rollout.NotApplied}}},
		Receipts: []rollout.ChangeReceipt{{Resource: service}, {Resource: database}},
	}}}
	r := &v1.Release{Attempts: effects(l)}
	s := &state{Design: &v1.Design{}}
	i := &v1.ReleaseIncident{}
	s.surveyReach(i, r, l)
	if len(r.Attempts) != 3 || len(i.Published) != 1 || i.Published[0] != database.Key() || len(i.Restored) != 1 ||
		i.Restored[0] != service.Key() {
		t.Fatalf("wrong effects %v and incident %v", r.Attempts, i)
	}
}
