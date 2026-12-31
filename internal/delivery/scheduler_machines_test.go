package delivery

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/vada/internal/enginehost"
	"github.com/joshsymonds/vada/internal/fleettest"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	wire "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	"github.com/joshsymonds/vada/internal/store"
	"github.com/joshsymonds/vada/internal/waittest"
)

func machineTurn(t *testing.T, c *Controller, id, words, action, host string) string {
	t.Helper()
	data, err := json.Marshal(map[string]string{"action": action, "intent": words, "host": host})
	if err != nil {
		t.Fatal(err)
	}
	c.Scheduler = scriptedScheduling(string(data))
	reply, err := c.schedulerTurn(t.Context(), id, words, "")
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestSchedulerFleetEdits(t *testing.T) {
	f := newPolicyFixture(t)
	ctx := t.Context()
	nodes := fleettest.StartHosts(t, fleettest.Options{RunCommand: idleNode}, "builder")
	f.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: f.host, Hosts: nodes.Hosts})
	h := &v1.FleetHost{Name: "builder", Cpus: 2, MemoryMib: 1024}
	if err := f.changeFleet(
		ctx,
		&v1.FleetRequest{OperationId: "join", Action: &v1.FleetRequest_Enroll{Enroll: h}},
	); err != nil {
		t.Fatal(err)
	}
	const words = "Drain builder"
	for i, wrong := range []string{"They said drain builder", "Drain builder?", "Drain elsewhere", "“Drain builder”"} {
		reply := machineTurn(t, f.Controller, wrong, wrong, "drain", "builder")
		if schedulerSnapshot(t, f.Controller).Hosts[0].Draining {
			t.Fatalf("applied %d: %s", i, reply)
		}
	}
	reply := machineTurn(t, f.Controller, "hold", words, "drain", "builder")
	if !schedulerSnapshot(t, f.Controller).Hosts[0].Draining {
		t.Fatalf("host still accepts work: %s", reply)
	}
	c := f.restarted()
	c.steps = f.steps
	machineTurn(t, c, "resume", "Resume builder", "resume", "builder")
	if _, err := c.schedulerTurn(ctx, "hold", words, ""); err != nil || schedulerSnapshot(t, c).Hosts[0].Draining {
		t.Fatal("stale drain", err)
	}
	machineTurn(t, c, "private", "Do not share results across the fleet.", "disableReuse", "")
	r, _, err := c.roster(ctx)
	if err != nil || r.Reuse {
		t.Fatal("sharing still on", err)
	}
	machineTurn(t, c, "reuse", "Enable fleet reuse", "enableReuse", "")
	machineTurn(t, c, "forget", "Remove builder", "remove", "builder")
	r, _, err = c.roster(ctx)
	if err != nil || !r.Reuse || len(r.Hosts) != 0 || len(schedulerSnapshot(t, c).Hosts) != 0 {
		t.Fatal("unexpected membership or reuse", err)
	}
}

func TestProjectSchedulingMixed(t *testing.T) {
	f := newPolicyFixture(t)
	ctx := t.Context()
	if err := f.ledger.SetHost(ctx, schedulerBuilder()); err != nil {
		t.Fatal(err)
	}
	project := gitProject("local", "one")
	words := "Ship to staging and prefer builder for this project with a $2 scheduling cap."
	raw, err := json.Marshal(schedulerIntent{Action: preferProject, Host: "builder", Intent: words, Total: "$2"})
	if err != nil {
		t.Fatal(err)
	}
	f.Scheduler = scriptedScheduling(string(raw))
	reply, err := f.projectSchedulingTurn(ctx, "mixed", words, "", project)
	if err != nil || !slices.Equal(schedulerSnapshot(t, f.Controller).Hosts[0].Owner.Preferred, []string{project}) {
		t.Fatal(reply, err)
	}
	c := f.restarted()
	facts, err := c.projectSchedulingFacts(ctx, project)
	if err != nil || !strings.Contains(facts, "Prefer") || !strings.Contains(facts, "2000000") {
		t.Fatal(facts, err)
	}
	if _, err = c.projectSchedulingTurn(ctx, "mixed", words, "", gitProject("local", "two")); err == nil {
		t.Fatal("reply redirected to clone")
	}
	c.Scheduler = scriptedScheduling(projectAnswer("only", "", words))
	if _, err = c.projectSchedulingTurn(
		ctx,
		"broader",
		words,
		"",
		project,
	); err != nil ||
		schedulerSnapshot(t, c).Hosts[0].Owner.Only != "" {
		t.Fatal("project conversation changed other projects", err)
	}
}

func TestSchedulerEC2(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	// Renew after dispatch while the quiet reservation still holds the
	// machine. The final sample and cost receipt must survive the renewal.
	nodes := fleettest.StartHosts(t, fleettest.Options{
		RunCommand: func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
			answer, err := idleNode(ctx, root, scope, q)
			if err == nil && q.Operation == probeCommand {
				file := filepath.Join(f.root, machineInventory)
				var offers []machineOffer
				if err = readPrivate(file, &offers); err == nil {
					offers[0].Expires += time.Hour.Milliseconds()
					err = persist(file, offers)
				}
			}
			return answer, err
		},
	}, "spot-a", "spot-b")
	f.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: f.host, Hosts: nodes.Hosts})
	s := f.state(t)
	s.Reviews = nil
	if err := f.configure(
		ctx,
		s,
		&v1.ProjectRecipe{Activate: hostTools, Scheduling: &v1.SchedulingPolicy{BudgetMicros: new(int64(1000000))}},
		"",
	); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	project := f.placementProject(s.Environment)
	name := f.schedulerProjects(ctx).label(project)
	item := func(host string) machineOffer {
		id, err := f.sample(ctx, host, identityOnly)
		if err != nil {
			t.Fatal(err)
		}
		return machineOffer{
			Name:         host,
			Provider:     "ec2-test",
			Instance:     "i-" + host,
			Type:         "spot-small",
			Root:         id.Root,
			Boot:         id.Boot,
			Platform:     id.Platform,
			CPUs:         2,
			MemoryMiB:    4096,
			Capabilities: []string{"build"},
			HourlyMicros: 200000,
			Expires:      f.now().Add(3 * time.Hour).UnixMilli(),
		}
	}
	a, b := item("spot-a"), item("spot-b")
	save := func(list ...machineOffer) {
		t.Helper()
		if err := persist(filepath.Join(f.root, machineInventory), list); err != nil {
			t.Fatal(err)
		}
	}
	save(a)
	words := "Enroll type spot-small for " + name + " source only, $0.20 per hour and $1 total"
	answer := schedulerIntent{
		Action:  "enrollType",
		Host:    a.Type,
		Project: name,
		Intent:  words,
		Hourly:  "$0.20",
		Total:   "$1",
	}
	send := func(token string) string {
		data, err := json.Marshal(answer)
		if err != nil {
			t.Fatal(err)
		}
		f.Scheduler = scriptedScheduling(string(data))
		reply, err := f.schedulerTurn(ctx, token, words, "")
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	answer.Total = "$10"
	if reply := send("inflated"); len(schedulerSnapshot(t, f.Controller).Hosts) != 0 {
		t.Fatal("model widened spend", reply)
	}
	answer.Total = "$1"
	reply := send("type")
	hosts := schedulerSnapshot(t, f.Controller).Hosts
	if len(hosts) != 1 || hosts[0].Host.ForProject != project || hosts[0].Host.BudgetMicros != 1000000 ||
		!hosts[0].Host.SourceOnly {
		t.Fatal(reply, hosts)
	}
	if strings.Contains(reply, a.Root) || strings.Contains(reply, a.Boot) || !strings.Contains(reply, "build") {
		t.Fatal(reply)
	}
	end := f.planning(t)
	if _, err := f.capture(ctx, f.Controller, engineer, "synthetic", &v1.Capture{
		Argv: []string{
			"echo",
			"synthetic",
		},
		Schedule: &v1.Schedule{
			Cpus:         1,
			MemoryMib:    512,
			Repeatable:   true,
			Quiet:        true,
			Seconds:      60,
			Capabilities: []string{"build"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	done := f.advanceUntil(t, nil, allCleaned).attempt("synthetic")
	end()
	if done.Status.Phase != passed || done.Host != a.Name || done.Placement.Launches != 1 ||
		done.Placement.CostMicros <= 0 {
		t.Fatal(done)
	}
	if err := f.reconcileMachines(ctx); err != nil {
		t.Fatal(err)
	}
	snap := schedulerSnapshot(t, f.Controller)
	if len(snap.Live) != 0 || snap.Hosts[0].Host.ExpiresAt.UnixMilli() <= a.Expires || snap.Hosts[0].Host.Unavailable {
		t.Fatal("quiet receipt or lease not recovered", snap)
	}
	if err := f.observeHost(ctx, a.Name); err != nil {
		t.Fatal(err)
	}
	machineTurn(t, f.Controller, "lost", "Interrupt spot-a, its boot is lost", "interrupt", a.Name)
	if schedulerSnapshot(t, f.Controller).Hosts[0].Boot != "" {
		t.Fatal("boot not retired")
	}
	c := f.restarted()
	c.steps = f.steps
	bad := b
	bad.Root = a.Root
	save(bad)
	if _, err := c.placeRound(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.observeHost(ctx, b.Name); err == nil {
		t.Fatal("trusted an impostor")
	}
	if !schedulerSnapshot(t, c).Hosts[0].Host.Unavailable {
		t.Fatal("disappeared member still eligible")
	}
	save(a, b)
	if _, err := c.placeRound(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.observeHost(ctx, b.Name); err != nil {
		t.Fatal(err)
	}
	if hs := schedulerSnapshot(t, c).Hosts; len(hs) != 2 || hs[0].Host.Unavailable || hs[1].Host.Unavailable {
		t.Fatal(hs)
	}
	if got := schedulerSnapshot(t, c).Hosts[1].SpentMicros; got != done.Placement.CostMicros {
		t.Fatalf("new instance forgot type charge %d: %d", done.Placement.CostMicros, got)
	}
	target, err := c.target(b.Name)
	if err != nil {
		t.Fatal(err)
	}
	member, err := c.member(ctx, b.Name)
	if err != nil {
		t.Fatal(err)
	}
	b.HourlyMicros++
	save(b)
	if err = c.verifyTarget(ctx, target, member.Target, "", true); err == nil {
		t.Fatal("price increase after reservation bypassed authorization")
	}
	machineTurn(t, c, "drop", "Remove type spot-small", "removeType", "spot-small")
	save(a)
	if _, err = c.placeRound(ctx); err != nil || len(schedulerSnapshot(t, c).Hosts) != 0 {
		t.Fatal("type returned after removal", err)
	}
}

func TestSchedulerSingleMachine(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	nodes := fleettest.StartHosts(t, fleettest.Options{RunCommand: idleNode}, "builder")
	f.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: f.host, Hosts: nodes.Hosts})
	s := f.state(t)
	if err := f.configure(ctx, s, &v1.ProjectRecipe{Activate: hostTools}, ""); err != nil {
		t.Fatal(err)
	}
	s.Reviews = nil
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	project := f.placementProject(s.Environment)
	name := f.schedulerProjects(ctx).label(project)
	words := "Enroll builder for " + name + " with 2 CPUs and 4096 MiB"
	enroll := func(id string, cpus, memory int64) string {
		t.Helper()
		data, err := json.Marshal(
			schedulerIntent{
				Action:    enrollMachine,
				Intent:    words,
				Host:      "builder",
				Project:   name,
				CPUs:      cpus,
				MemoryMiB: memory,
			},
		)
		if err != nil {
			t.Fatal(err)
		}
		f.Scheduler = scriptedScheduling(string(data))
		reply, err := f.schedulerTurn(ctx, id, words, "")
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	if reply := enroll("inflated", 4096, 4096); len(schedulerSnapshot(t, f.Controller).Hosts) != 0 {
		t.Fatal("accepted memory as the CPU limit", reply)
	}
	if reply := enroll("swapped", 4096, 2); len(schedulerSnapshot(t, f.Controller).Hosts) != 0 {
		t.Fatal("accepted swapped capacity", reply)
	}
	if reply := enroll("builder", 2, 4096); len(schedulerSnapshot(t, f.Controller).Hosts) != 1 {
		t.Fatal(reply)
	}
	f.planning(t)
	if _, err := f.capture(
		ctx,
		f.Controller,
		engineer,
		"work",
		&v1.Capture{Argv: []string{"echo", "ok"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512}},
	); err != nil {
		t.Fatal(err)
	}
	a := f.advanceUntil(t, nil, allCleaned).attempt("work")
	if a.Host != "builder" || a.Status.Phase != passed || a.Placement.Launches != 1 {
		t.Fatal(a)
	}
}

func TestSchedulerConcurrentSharing(t *testing.T) {
	c := newPolicyFixture(t).Controller
	ctx := t.Context()
	guard, stop := waittest.Guard(t)
	defer stop()
	ready := make(chan struct{}, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	c.Scheduler = schedulerScript(func(ctx context.Context, _, input string) (json.RawMessage, error) {
		if !strings.Contains(input, "Enable fleet sharing") {
			return json.RawMessage(`{"action":"disableReuse","intent":"Disable fleet sharing"}`), nil
		}
		ready <- struct{}{}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return json.RawMessage(`{"action":"enableReuse","intent":"Enable fleet sharing"}`), nil
		}
	})
	start := func(id, words string) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := c.schedulerTurn(ctx, id, words, "")
			done <- err
		}()
		return done
	}
	await := func(id string, done <-chan error) {
		t.Helper()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(id, err)
			}
		case <-guard:
			t.Fatal("waiting for", id)
		}
	}
	stale := start("stale", "Enable fleet sharing")
	select {
	case <-ready:
	case err := <-stale:
		t.Fatal("stale turn returned before enable callback", err)
	case <-guard:
		t.Fatal("waiting for enable callback")
	}
	await("disable", start("disable", "Disable fleet sharing"))
	unblock()
	await("stale", stale)
	r, _, err := c.roster(ctx)
	if err != nil || r.Reuse {
		t.Fatal("late model reply widened sharing", err)
	}
}

func TestThreadSchedulerEnrollment(t *testing.T) {
	y := newYard(t)
	y.git("add", ".")
	y.git("commit", "-qm", "fixture")
	common := y.target("common-frame")
	y.git("clone", "-q", y.repo, common)
	if err := y.db.ApplyEngine(
		t.Context(),
		[]store.EngineOp{store.EngineAdd{ID: "common", Dir: common, Host: "local"}},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	send := projectThread(t, y)
	const words = "Enroll local for Common Frame"
	const answer = `{"action":"enroll","host":"local","project":"Common Frame","intent":"Enroll local for Common Frame"}`
	send("quote", "> "+words, answer, "No change")
	if len(schedulerSnapshot(t, y.Controller).Hosts) != 1 {
		t.Fatal("quoted enrollment")
	}
	send("enroll", words, answer, "Owner enrolled machine local", "source only", "common-frame")
	hs := schedulerSnapshot(t, y.restarted()).Hosts
	if len(hs) != 2 || hs[1].Host.ID != "local" ||
		hs[1].Host.ForProject != gitProject(y.host, sourceID(filepath.Join(common, ".git"))) {
		t.Fatal(hs)
	}
}
