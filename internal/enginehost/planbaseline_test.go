package enginehost

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

const baselineProject = "[gates.check]\nargv=['scripts/check']\nlimit=60\nplan_baseline=true\n"

// Seven real Changes, a disposable repository, the SQLite store and a counted gate.
func TestPlanBaseline(t *testing.T) {
	t.Parallel()
	runPlanBaseline(t, 1, false)
}

func TestPlanBaselineRestart(t *testing.T) {
	t.Parallel()
	runPlanBaseline(t, 0, true)
}

func TestPlanBaselineRetry(t *testing.T) {
	t.Parallel()
	runPlanBaseline(t, store.EnvironmentExit, false)
}

func runPlanBaseline(t *testing.T, exit int, restart bool) {
	t.Helper()
	f := newDeliveryFixture(t, false)
	ctx := t.Context()
	repo := f.proposal.Proposed.Changes[0].Repository
	count := filepath.Join(t.TempDir(), "count")
	stepGitTestCommit(t, repo, map[string]string{
		".orrery/project.toml": baselineProject,
		"scripts/check": "#!/bin/sh\necho run >> " + count + "\necho baseline; echo diagnostic >&2; exit " + fmt.Sprint(
			exit,
		) + "\n",
	})
	stepGitTestRun(t, repo, "update-index", "--chmod=+x", "scripts/check")
	stepGitTestRun(t, repo, "commit", "-qm", "gate")
	peers := baselinePeers(t, f, repo)
	home := t.TempDir()
	stepGateWriteFile(t, filepath.Join(home, "orrery", "pools.toml"), stepGatePoolsText("gate"))
	pools := &fakeGatePools{queue: make(chan struct{}), firstRequest: make(chan struct{})}
	cfg := NodeChecksConfig{
		Store:        f.store,
		Pools:        pools,
		Environ:      gateEnv("XDG_CONFIG_HOME=" + home),
		StateDir:     t.TempDir(),
		GateStateDir: gateShortStateDir(t),
	}
	n := NewNodeChecks(cfg)
	t.Cleanup(n.Close)
	for i, c := range peers {
		if i == 6 {
			n = releaseBaseline(t, f, n, cfg, pools, restart)
		}
		check := store.NodeCheck{
			MeasureBase: true,
			ID:          fmt.Sprintf("%032x", i+1),
			Epic:        c.Id,
			Path:        "cost",
			Revision:    c.Base,
			Gate:        "check",
			Argv:        []string{"scripts/check"},
			Limit:       60,
		}
		if exit == store.EnvironmentExit && i == 6 {
			break
		}
		got, err := n.Run(ctx, check)
		if err != nil || got.SampleKey == "" || got.SampleID() != fmt.Sprintf("%032x", 1) {
			t.Fatalf("attach %d: %+v %v", i, got, err)
		}
		if i == 6 && got.State != store.NodeEnded {
			t.Fatal("late reader did not settle")
		}
		if i > 0 && (got.Holder != "" || got.Grant != "" || got.Cost != nil) {
			t.Fatal("reader owns resources")
		}
		if _, err = n.Run(ctx, check); err != nil {
			t.Fatal(err)
		}
	}
	if exit == store.EnvironmentExit {
		n.Close()
		retryPools := &fakeGatePools{queue: make(chan struct{})}
		cfg.Pools = retryPools
		n = NewNodeChecks(cfg)
		t.Cleanup(n.Close)
		for i, c := range peers {
			check := store.NodeCheck{
				MeasureBase: true,
				ID:          fmt.Sprintf("%032x", i+11),
				Epic:        c.Id,
				Path:        "cost",
				Revision:    c.Base,
				Gate:        "check",
				Argv:        []string{"scripts/check"},
				Limit:       60,
			}
			if _, err := n.Run(ctx, check); err != nil {
				t.Fatal(err)
			}
		}
		close(retryPools.queue)
		if _, err := n.Await(ctx, fmt.Sprintf("%032x", 17)); err != nil {
			t.Fatal(err)
		}
		if len(retryPools.requested()) != 1 {
			t.Fatalf("retry admissions: %d", len(retryPools.requested()))
		}
	}
	var runID int64
	for i := range 7 {
		if exit == store.EnvironmentExit && i == 6 {
			break
		}
		got, err := n.Await(ctx, fmt.Sprintf("%032x", i+1))
		if err != nil || got.State != store.NodeEnded || got.Exit != exit || got.Stdout != "baseline\n" ||
			got.Stderr != "diagnostic\n" {
			t.Fatalf("receiver %d: %+v %v", i, got, err)
		}
		run, found, err := f.store.CheckRun(ctx, got.ID)
		if err != nil || !found || run.Run.ID == 0 || (runID != 0 && run.Run.ID != runID) {
			t.Fatalf("process %d: %+v %v", i, run, err)
		}
		runID = run.Run.ID
		if i > 0 && !strings.Contains(got.SampleLabel("check"), "shared plan baseline on controller") {
			t.Fatal(got.SampleLabel("check"))
		}
		if exit == 0 {
			q := store.GateHistoryQuery{
				Repository: repo,
				Machine:    run.Run.Host,
				CommandKey: run.Run.CommandKey,
				Epic:       got.Epic,
				Limit:      5,
			}
			hist, readErr := f.store.GateHistory(ctx, q)
			if readErr != nil || len(hist) != 0 {
				t.Fatalf("own sample in history: %v %v", hist, readErr)
			}
			q.Epic = "outside"
			hist, readErr = f.store.GateHistory(ctx, q)
			if readErr != nil || len(hist) != 1 {
				t.Fatalf("physical history: %v %v", hist, readErr)
			}
		}
	}
	ran, err := os.ReadFile(count)
	runs, readErr := f.store.ProcessRuns(ctx, repo)
	want := 1
	if exit == store.EnvironmentExit {
		want++
	}
	requests := 1
	if restart {
		requests++
	}
	if err != nil || readErr != nil || string(ran) != strings.Repeat("run\n", want) ||
		len(pools.requested()) != requests ||
		len(runs) != want {
		t.Fatalf("subprocesses %q, grants %d, history %d: %v %v", ran, len(pools.requested()), len(runs), err, readErr)
	}
}

func baselinePeers(t *testing.T, f deliveryFixture, repo string) []*v1.DeliveryChange {
	t.Helper()
	for i := range 7 {
		c := deliveryTestSpec(t, repo, fmt.Sprintf("peer%d", i), "R1", "R2")
		body, err := store.DeliverySpecification(c)
		if err != nil {
			t.Fatal(err)
		}
		body.Gates = nil
		spec, err := protojson.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		c.Specification = string(spec)
		if i == 1 {
			c.Owns, c.Contributes = c.Contributes, c.Owns
		}
		if i > 1 {
			c.Owns = nil
			c.Contributes = []string{"R1", "R2"}
		}
		if i < 2 {
			f.proposal.Proposed.Changes[i] = c
		} else {
			f.proposal.Proposed.Changes = append(f.proposal.Proposed.Changes, c)
		}
	}
	record := f.begin(t)
	if len(record.Plan.Changes) != 7 {
		t.Fatal("missing peers")
	}
	return record.Plan.Changes
}

// Different placement policies must lead to different Warden requests.
// Hold admission to inspect both groups without starting a remote command.
func TestPlanBaselineSplit(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t, false)
	repo := f.proposal.Proposed.Changes[0].Repository
	stepGitTestCommit(t, repo, map[string]string{
		".orrery/project.toml": baselineProject,
	})
	peers := baselinePeers(t, f, repo)
	ctx := t.Context()
	for _, c := range peers[4:] {
		if err := f.store.RecordDecision(
			ctx,
			c.Id,
			store.TaskDecision{ID: "placement-remote-only", Text: "Use a remote worker."},
			time.Now(),
		); err != nil {
			t.Fatal(err)
		}
	}
	n := NewNodeChecks(NodeChecksConfig{Store: f.store})
	t.Cleanup(n.Close)
	for i, c := range peers {
		check := store.NodeCheck{
			ID:       fmt.Sprintf("%032x", i+1),
			Epic:     c.Id,
			Path:     "cost",
			Revision: c.Base,
			Gate:     "check",
			Argv:     []string{"scripts/check"},
			Limit:    60,
		}
		if k, _ := n.baseline(ctx, check); k != "" {
			t.Fatal("command named cost shared")
		}
		check.MeasureBase = true
		check.SampleKey, check.SampleNote = n.baseline(ctx, check)
		if check.SampleKey == "" {
			t.Fatal(check.SampleNote)
		}
		mismatch := check
		mismatch.Limit++
		if k, _ := n.baseline(ctx, mismatch); k != "" {
			t.Fatal("mismatched gate limit shared")
		}
		mismatch = check
		mismatch.Needs = []store.EpicGateNeed{{Pool: "other", Count: 1}}
		if k, _ := n.baseline(ctx, mismatch); k != "" {
			t.Fatal("pool mismatch shared")
		}
		got, err := n.add(ctx, check)
		want := 1
		if i >= 4 {
			want = 5
		}
		if err != nil || got.SampleID() != fmt.Sprintf("%032x", want) {
			t.Fatalf("peer %d: %+v %v", i, got, err)
		}
	}
	open, err := f.store.OpenNodeChecks(ctx)
	if err != nil || len(open) != 2 {
		t.Fatalf("physical groups: %v %v", open, err)
	}
	const tightened = "00000000000000000000000000000002"
	if err = f.store.RecordDecision(
		ctx,
		peers[1].Id,
		store.TaskDecision{ID: "placement-remote-only", Text: "Use a remote worker."},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	if err = f.store.EndNodeCheck(
		ctx,
		fmt.Sprintf("%032x", 1),
		store.NodeCheckEnd{Exit: 1, Stdout: "private"},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	reader, err := f.store.NodeCheck(ctx, tightened)
	if err != nil || reader.Stdout != "" || reader.NotRun != store.BaselineScopeChanged || reader.Sample != "" {
		t.Fatalf("scope change leaked a result: %+v %v", reader, err)
	}
}

func releaseBaseline(
	t *testing.T,
	f deliveryFixture,
	n *NodeChecks,
	cfg NodeChecksConfig,
	pools *fakeGatePools,
	restart bool,
) *NodeChecks {
	t.Helper()
	ctx := t.Context()
	open, err := f.store.OpenNodeChecks(ctx)
	if err != nil || len(open) != 1 {
		t.Fatalf("physical drives %d: %v", len(open), err)
	}
	select {
	case <-pools.firstRequest:
	case <-time.After(15 * time.Second):
		t.Fatal("no producer admission")
	}
	if restart {
		n.Close()
		n = NewNodeChecks(cfg)
		t.Cleanup(n.Close)
		if err = n.Resume(ctx); err != nil {
			t.Fatal(err)
		}
	}
	close(pools.queue)
	if _, err := n.Await(ctx, fmt.Sprintf("%032x", 1)); err != nil {
		t.Fatal(err)
	}
	return n
}

// An interrupted producer must settle live readers, and a new wave must
// start from the new attempt even if the interrupted exit looked green.
func TestPlanBaselineInterrupted(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t, false)
	repo := f.proposal.Proposed.Changes[0].Repository
	stepGitTestCommit(t, repo, map[string]string{".orrery/project.toml": baselineProject})
	peers := baselinePeers(t, f, repo)
	n := NewNodeChecks(NodeChecksConfig{Store: f.store})
	t.Cleanup(n.Close)
	ctx := t.Context()
	wave := func(index int) store.NodeCheck {
		t.Helper()
		c := peers[index%2]
		check := store.NodeCheck{
			MeasureBase: true,
			ID:          fmt.Sprintf("%032x", index+100),
			Epic:        c.Id,
			Path:        "cost",
			Revision:    c.Base,
			Gate:        "check",
			Argv:        []string{"scripts/check"},
			Limit:       60,
		}
		check.SampleKey, check.SampleNote = n.baseline(ctx, check)
		stored, err := n.add(ctx, check)
		if err != nil || stored.SampleKey == "" {
			t.Fatalf("wave %d: %+v %v", index, stored, err)
		}
		return stored
	}
	for i, end := range []store.NodeCheckEnd{{NotRun: store.LostAtRestart}, {Stopped: "stop the run"}, {TimedOut: true}, {Exit: 0}} {
		src, reader := wave(i*2), wave(i*2+1)
		if src.Sample != "" || reader.Sample != src.ID {
			t.Fatalf("wrong owner after interruption: %+v %+v", src, reader)
		}
		if err := f.store.EndNodeCheck(ctx, reader.ID, store.NodeCheckEnd{Stdout: "forged"}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := f.store.EndNodeCheck(ctx, src.ID, end, time.Now()); err != nil {
			t.Fatal(err)
		}
		got, err := f.store.NodeCheck(ctx, reader.ID)
		if err != nil || got.State != store.NodeEnded || got.NotRun != end.NotRun || got.Stopped != end.Stopped ||
			got.TimedOut != end.TimedOut ||
			got.Stdout != "" {
			t.Fatalf("interrupted: %+v %v", got, err)
		}
	}
	if got := wave(8); got.Sample != "" {
		t.Fatal("shared a late sample missing its process record")
	}
}
