package enginehost

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFleetR2_ManagedRetries(t *testing.T) {
	t.Run("readoption associated capture", managedCaptureRetry)
	t.Run("step triage rerun", managedTriage)
	for _, cause := range []string{"rerun", "move", "operator requeue", "machine loss", "failed start", "stale use", "ambiguous effect", "completion beats stop"} {
		t.Run(cause, func(t *testing.T) { managedRetry(t, cause) })
	}
	for _, state := range []string{"live", "completed", "stopped", "unknown", "wrong holder", "queued"} {
		t.Run("readoption "+state, func(t *testing.T) { managedReadopt(t, state) })
	}
}

func managedRun(t *testing.T, p *managedPort) (*commandFixture, store.CommandRun) {
	t.Helper()
	repo, rev := managedPortableRepo(t)
	p.revision = rev
	f := newCommandFixture(t, p.ingress, "")
	f.runs.cfg.Hosts = hostexec.Map{commandHostName: p.host}
	argv := []string{"/bin/sh", "check.sh"}
	row := f.add(append([]string{"/env/wrapper"}, argv...), argv, repo, repo)
	return f, row
}

func managedRetry(t *testing.T, cause string) {
	t.Helper()
	p := newManagedPort()
	f, row := managedRun(t, p)
	want := []int{0, 1}
	switch cause {
	case "failed start":
		p.host.failed = true
	case "ambiguous effect":
		p.host.failed = true
		p.unsafe = true
		want = []int{0}
	case "stale use":
		p.stale = true
		p.unsafe = true
		want = []int{0}
	case "machine loss":
		p.remote = true
		p.host.loss = true
		broker := newLostFleet([]hosts.Class{{Name: lostFixedClass, Hosts: []string{commandFixedHost}}})
		f.runs.cfg.Lost = &MachineLoss{Store: f.st, Broker: broker, Heard: func(string) bool { return false }}
	default:
		p.host.stop = make(chan struct{})
		p.host.running = make(chan struct{})
		stopped := hostexec.Exit{Reason: hostexec.ReasonStopped}
		p.host.record = &stopped
		if cause != "operator requeue" {
			p.stop = &grants.RunStop{Grant: "grant-1", Reason: "model ruling"}
		}
		if cause == "move" {
			p.stop.Host = "requested"
		}
		if cause == "completion beats stop" {
			exit := managedExit()
			p.host.record = &exit
			want = []int{0}
		}
	}
	offers := p.judge(t, func() error { return f.runs.launch(t.Context(), row) }, want...)
	got := f.stored(row)
	if p.unsafe {
		calls := 1
		if cause == "stale use" {
			calls = 0
		}
		p.counts(t, 1, calls)
		if got.End.State != commandLost || len(p.retries) != 1 {
			t.Fatalf("retry=%v end=%+v", p.retries, got.End)
		}
		t.Logf("%s: denied by shared authority; replays=0", cause)
		return
	}
	p.counts(t, len(want), len(want))
	if got.End.State != commandExited || string(got.End.Stdout) != managedReport {
		t.Fatalf("end=%+v", got.End)
	}
	if len(want) == 1 {
		if len(p.retries) != 0 {
			t.Fatal("completed work reoffered")
		}
		t.Log("confirmed completion replays=0")
		return
	}
	if len(p.retries) != 1 || p.retries[0].Cause != cause || (cause == "move" && p.retries[0].Move != "requested") {
		t.Fatalf("retries=%+v", p.retries)
	}
	old, next := offers[0].Fleet, offers[1].Fleet
	if old.Previous != nil || next.Previous == nil || !sameFence(*next.Previous, p.retries[0].Attempt) ||
		next.Previous.AttemptID != "attempt-1" ||
		offers[1].GrantID != "" ||
		old.Binding.RequestID != next.Binding.RequestID ||
		!next.Binding.Arrived.Equal(row.Created) ||
		got.Grant != "grant-2" ||
		p.host.launches[1].Path != "/env/wrapper" {
		t.Fatalf("retry lost age, linkage, grant or envelope: %+v %+v", next, got)
	}
	t.Logf("%s age preserved; attempt-1 -> attempt-2, stored grant=%s report=%q", cause, got.Grant, got.End.Stdout)
}

func managedReadopt(t *testing.T, state string) {
	t.Helper()
	p := newManagedPort()
	f, row := managedRun(t, p)
	want := []int{0}
	launches := 0
	switch state {
	case "live":
		p.host.live = true
	case "completed":
		exit := managedExit()
		p.host.record = &exit
	case "stopped":
		p.host.record = &hostexec.Exit{Reason: hostexec.ReasonStopped}
		launches = 1
	case "unknown", "wrong holder":
		want = nil
	case "queued":
		launches = 1
	}
	if state != "queued" {
		plan, err := planGate(f.runs.gateOf(row, p.host, nil))
		if err != nil {
			t.Fatal(err)
		}
		if err = f.st.RecordCommandLaunch(
			t.Context(),
			row.ID,
			"origin",
			"grant-0",
			plan.dir,
			commandTestTime(),
		); err != nil {
			t.Fatal(err)
		}
		row = f.stored(row)
		if state == "wrong holder" {
			row.Holder += ".other"
			p.host.live = true
		}
	}
	offers := p.judge(t, func() error { return f.runs.resumeRun(t.Context(), row) }, want...)
	p.counts(t, launches, launches)
	got := f.stored(row)
	if state == "unknown" || state == "wrong holder" {
		if got.End.State != commandLost || len(p.retries) != 0 {
			t.Fatal(got.End)
		}
		t.Log("ambiguous missing record: replays=0")
		return
	}
	if got.End.State != commandExited || string(got.End.Stdout) != managedReport {
		t.Fatalf("end=%+v", got.End)
	}
	req := offers[0]
	if launches == 0 && (req.GrantID != "grant-0" || req.Fleet.Previous != nil || len(p.retries) != 0) {
		t.Fatal("not a same-grant reclaim")
	}
	if launches == 1 && (req.GrantID != "" || got.Grant != "grant-1" || !req.Fleet.Binding.Arrived.Equal(row.Created)) {
		t.Fatal("not a fresh decision")
	}
	if state == "stopped" && (previousAttempt(req) != "attempt-0" || len(p.retries) != 1) {
		t.Fatal("unlinked readoption retry")
	}
	t.Logf("%s grant=%s launches=%d report=%q", state, got.Grant, launches, got.End.Stdout)
}

func managedCaptureRetry(t *testing.T) {
	p := newManagedPort()
	p.host.record = &hostexec.Exit{Reason: hostexec.ReasonStopped}
	repo, rev := captureTestRepo(t)
	st := captureTestStore{Store: epicTestStore(t)}
	briefs := captureTestSeed(t, st, repo, rev, 40, 10)
	rig := captureTestNewRig(t, st, "")
	c := rig.captures(t)
	c.captures.pools = p.ingress
	c.captures.now, c.now = commandTestTime, commandTestTime
	c.hosts = hostexec.Map{"": p.host}
	row := store.Capture{
		ID:         "capture-restart",
		Epic:       captureTestEpic,
		Repository: repo,
		Step:       captureTestStep,
		Role:       captureRoleStep,
		Runner:     localRunnerName,
		Commit:     rev,
		Argv:       []string{"/bin/true"},
		Briefs:     briefs,
		Limit:      40,
		Created:    commandTestTime(),
	}
	if err := st.AddCapture(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	worktree := captureWorktreePath(c.captures.worktrees, repo, rev)
	plan, err := planGate(c.captures.on(p.host).captureGate(worktree, row.ID, captureItem(row, nil), nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetCaptureGrant(t.Context(), row.ID, "grant-0", plan.dir, commandTestTime()); err != nil {
		t.Fatal(err)
	}
	offers := p.judge(t, func() error {
		err := c.Resume(t.Context())
		c.drives.Wait()
		return err
	}, 0)
	p.counts(t, 1, 1)
	got := captureTestStored(t, st, row.ID)
	b := offers[0].Fleet.Binding
	if b == nil || len(b.Keys) != 3 || b.Keys[0].WorkId != row.ID ||
		b.Keys[1].WorkId != briefs[0] || b.Keys[2].WorkId != briefs[1] ||
		!b.Arrived.Equal(row.Created) || previousAttempt(offers[0]) != "attempt-0" ||
		got.Grant != "grant-1" ||
		got.Holder != plan.dir ||
		got.LogHash != evidenceCaptureHash(managedReport) {
		t.Fatalf("resumed capture binding=%+v row=%+v", b, got)
	}
	t.Logf("resumed capture=%s briefs=%v stored grant-0 -> %s log=%s", row.ID, briefs, got.Grant, got.LogHash)
}

func managedTriage(t *testing.T) {
	p := newManagedPort()
	p.host.failCheck = true
	r := managedStepRun(t, p)
	r.writing, r.triageFlag = true, true
	r.triage = &stepGateTriageFake{verdicts: []StepGateVerdict{{Verdict: kinds.TriageFlake}}}
	var check store.StepCheck
	offers := p.judge(t, func() error {
		var err error
		check, _, _, err = r.runGateRound(t.Context(), 1, r.roundCommit)
		return err
	}, 0, 1)
	p.counts(t, 2, 2)
	if !check.OK || check.Stdout != managedReport || len(p.retries) != 1 || p.retries[0].Cause != "triage rerun" ||
		previousAttempt(offers[1]) != "attempt-1" || offers[0].Fleet.Binding != offers[1].Fleet.Binding {
		t.Fatalf("triage lost original occurrence: check=%+v retries=%+v", check, p.retries)
	}
	t.Logf("same round and arrival, new attempt after triage; report=%q", check.Stdout)
}
