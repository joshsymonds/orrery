package delivery

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

type schedulerSend func(token, words, answer string, want ...string) string

func projectThread(t *testing.T, y *yard) schedulerSend {
	t.Helper()
	ctx := t.Context()

	answers := make(chan string, 1)
	y.Scheduler = schedulerScript(func(_ context.Context, schema, input string) (json.RawMessage, error) {
		if !strings.Contains(schema, `"prefer"`) || !strings.Contains(input, "common-frame") ||
			strings.Contains(input, y.dir) {
			t.Error("want project actions and known names without local paths")
		}
		select {
		case answer := <-answers:
			return json.RawMessage(answer), nil
		default:
			t.Error("unexpected Scheduler call")
			return nil, context.Canceled
		}
	})
	web, android, _ := threadClients(t, y, true)
	id := schedulerID()
	stream := android.open(t, id)
	nextThread(t, stream)
	if err := y.ledger.SetHost(ctx, schedulerBuilder()); err != nil {
		t.Fatal(err)
	}
	var seq int64
	return func(token, words, answer string, want ...string) string {
		t.Helper()
		seq++
		answers <- answer
		if err := web.say(ctx, id, token, words, seq); err != nil {
			t.Fatal(err)
		}
		for {
			for _, item := range nextThread(t, stream).Items {
				if item.Kind != "reply" {
					continue
				}
				if len(answers) != 0 {
					t.Fatalf("%s replied without consuming the scripted Scheduler answer", token)
				}
				for _, part := range want {
					if !strings.Contains(item.Text, part) {
						t.Errorf("%s wanted %q in %s", token, part, item.Text)
					}
				}
				return item.Text
			}
		}
	}
}

func projectAnswer(action, project, intent string) string {
	data, _ := json.Marshal(schedulerIntent{Action: action, Project: project, Host: "builder", Intent: intent})
	return string(data)
}

func TestSchedulerProjectLiterals(t *testing.T) {
	projects := projectNames(map[string]string{"one": "/Example", "two": "/_", "three": "/Said", "four": "/They Wrote"})
	snap := fleet.Snapshot{Hosts: []fleet.HostStatus{{Host: schedulerBuilder()}}}
	for _, tc := range []struct{ words, name, want string }{
		{"Prefer “Example” on builder", "Example", "one"},
		{"They said prefer “Example” on builder", "Example", ""},
		{"Prefer “Said” on builder", "Said", "three"},
		{"They said prefer “Said” on builder", "Said", ""},
		{"They wrote: prefer “Example” on builder", "Example", ""},
		{"Prefer “They Wrote” on builder", "They Wrote", "four"},
		{"Prefer “They Wrote” on builder?", "They Wrote", ""},
		{"Prefer “_” on builder", "_", "two"},
		{"Prefer “-” on builder", "-", ""},
	} {
		c := Controller{Scheduler: scriptedScheduling(projectAnswer("prefer", tc.name, tc.words))}
		d, err := c.decideScheduling(t.Context(), "turn", tc.words, "", snap, projects)
		if err != nil {
			t.Fatal(err)
		}
		if tc.want == "" && d.Change != nil || tc.want != "" && (d.Change == nil || d.Change.Project != tc.want) {
			t.Errorf("%s got %+v, %q, want project %q", tc.words, d.Change, d.Reply, tc.want)
		}
	}
}

func TestThreadSchedulerProjects(t *testing.T) {
	y := newYard(t)
	y.agree()
	ctx := t.Context()
	common := y.target("common-frame")
	y.git("clone", "-q", y.repo, common)
	if err := y.db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: "project", Dir: y.repo, Host: "local"},
		store.EngineAdd{ID: "common", Dir: common, Host: "local"},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	send := projectThread(t, y)
	const prefer = `{"action":"prefer","project":"Common Frame","host":"builder","seconds":0,"question":"","intent":"Prefer “Common Frame” on builder"}`
	const words = "Prefer “Common Frame” on builder"
	version := schedulerSnapshot(t, y.Controller).Version
	send("report", "They said: "+words, prefer, "No change")
	if schedulerSnapshot(t, y.Controller).Version != version {
		t.Fatal("applied report")
	}
	send("prefer", words, prefer, "common-frame", "idle")
	if schedulerSnapshot(t, y.Controller).Version == version {
		t.Fatal("no preference saved")
	}

	const status = `{"action":"status","project":"","host":"","seconds":0,"question":"","intent":""}`
	send(
		"unknown",
		"Exclude spare from builder",
		projectAnswer("exclude", "spare", "Exclude spare from builder"),
		"Which known project",
	)
	send(
		"mismatch",
		"Prefer repo on builder",
		projectAnswer("prefer", "Common Frame", "Prefer repo on builder"),
		"No change",
	)
	send("quoted", "`"+words+"`", projectAnswer("prefer", "Common Frame", "`"+words+"`"), "No change")
	submitCompetingSessions(t, y, common)
	send("pending", "What is queued?", status, "test-repo", "placement decision pending")
	plan := func() fleet.Snapshot {
		t.Helper()
		round, err := y.ledger.Schedule(ctx)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := y.ledger.Active(ctx)
		if err != nil {
			t.Fatal(err)
		}
		y.publishRound(round, snap)
		return snap
	}
	snap := plan()
	if len(snap.Live) != 1 || snap.Live[0].Request.Title != "test-common-frame" || len(snap.Queue) != 1 {
		t.Fatal("preference did not break tie", snap)
	}
	const reason = "preference for project common-frame"
	send("why", "Why that command?", status, "test-common-frame", reason, "scheduled commands only")
	edit := func(action, project, clause string, want ...string) {
		t.Helper()
		send(action, clause, projectAnswer(action, project, clause), want...)
	}
	edit("only", "Common Frame", "Make builder Common Frame only", "only for common-frame")
	version = schedulerSnapshot(t, y.Controller).Version
	const conflict = "Exclude Common Frame from builder"
	send("conflict", conflict, projectAnswer("exclude", "Common Frame", conflict), "No change", "exclusive rule")
	if schedulerSnapshot(t, y.Controller).Version != version {
		t.Fatal("excluded the exclusive project")
	}
	snap = plan()
	send("denied", "Why is repo waiting?", status, "test-repo", "only project common-frame")
	edit("unprefer", "Common Frame", "Stop preferring Common Frame on builder", "Removed", "Only common-frame", reason)
	// A new request has no decision. Its older neighbor must retain the actual denial.
	fresh := snap.Queue[0].Request
	fresh.ID, fresh.Title = "unplanned", "test-new"
	if err := y.ledger.Enqueue(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	// Replaying the original turn after a restart must not reinstate its preference.
	restarted := y.restarted()
	reply, err := restarted.schedulerTurn(ctx, digestID(schedulerID(), "web", "prefer"), words, "")
	if err != nil || !strings.Contains(reply, "policy changed") || !strings.Contains(reply, reason) ||
		!strings.Contains(reply, "Only common-frame") ||
		!strings.Contains(reply, "test-new (repo) — placement decision pending") ||
		!strings.Contains(reply, "test-repo (repo) — last placement decision was") ||
		!strings.Contains(reply, "only project common-frame") ||
		strings.Contains(reply, "Prefer common-frame") {
		t.Fatal("lost placement reason or replayed preference", reply, err)
	}
	const replace = "Replace builder’s exclusive project with repo"
	send("replace", replace, projectAnswer("only", "repo", replace), "only for repo")
	repoID := gitProject(y.host, sourceID(filepath.Join(y.repo, ".git")))
	if got := schedulerSnapshot(t, y.Controller).Hosts[0].Owner.Only; got != repoID {
		t.Errorf("exclusive project after replacement = %q", got)
	}
	edit("unonly", "repo", "End exclusivity for repo on builder", "no longer exclusive")
	restarted = y.restarted()
	facts := restarted.projectFacts(schedulerSnapshot(t, restarted), restarted.schedulerProjects(ctx))
	if !strings.Contains(facts, "only project common-frame") || strings.Contains(facts, "Only common-frame") {
		t.Fatal("changing the policy rewrote the last decision", facts)
	}
	view, err := restarted.fleetView(ctx)
	if err != nil || !slices.Contains(view.Waiting, "test-new: queued") ||
		!slices.ContainsFunc(view.Waiting, func(line string) bool {
			return strings.HasPrefix(line, "test-repo: ") && strings.Contains(line, "only project ")
		}) {
		t.Fatal("roster lost the distinction between denied and unplanned work", view, err)
	}
	edit("light", "", "Keep builder lightly loaded", "Prefer light work")
	send("reserve", "Give me builder for three hours", bookBuilder, "Reserved until")
	edit("exclude", "repo", "Exclude repo from builder", "Exclude repo", "Prefer light work", "Reserved until")
	edit(
		"unexclude",
		"repo",
		"Remove the exclusion of repo on builder",
		"Removed the exclusion",
		"Prefer light work",
		"Reserved until",
	)
	owner := schedulerSnapshot(t, y.Controller).Hosts[0].Owner
	if len(owner.Preferred)+len(owner.Excluded) != 0 || owner.Only != "" || !owner.Light ||
		owner.ReservedUntil.IsZero() {
		t.Fatal(owner)
	}
	other := filepath.Join(t.TempDir(), "common_frame")
	y.git("clone", "-q", y.repo, other)
	if err := y.db.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineAdd{ID: "other", Dir: other, Host: "local"}},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	reply = send("ambiguous", words, prefer, "Which project", "common-frame@", "common_frame@")
	if len(schedulerSnapshot(t, y.Controller).Hosts[0].Owner.Preferred) != 0 {
		t.Fatal("guessed which checkout")
	}
	choice := regexp.MustCompile(`(?:^|[^\pL\pN_@-])(common_frame@[\pL\pN_@-]+)`).FindStringSubmatch(reply)
	if choice == nil {
		t.Fatal("missing common_frame choice", reply)
	}
	qualified := choice[1]
	clause := "Prefer " + qualified + " on builder"
	send("qualified", clause, projectAnswer("prefer", qualified, clause), "Prefer "+qualified)
	want := gitProject(y.host, sourceID(filepath.Join(other, ".git")))
	if got := schedulerSnapshot(t, y.Controller).Hosts[0].Owner.Preferred; !slices.Equal(got, []string{want}) {
		t.Fatalf("choice %q saved %v, want %s", qualified, got, want)
	}
}

func TestSchedulerMissingProject(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	if err := y.ledger.SetHost(ctx, schedulerBuilder()); err != nil {
		t.Fatal(err)
	}
	id := gitProject(y.host, "retired")
	h := schedulerSnapshot(t, y.Controller).Hosts[0]
	change := fleet.PolicyChange{
		Action:   "only",
		Host:     h.Host.ID,
		Project:  id,
		Message:  "prior",
		Revision: h.Owner.Revision,
	}
	if err := y.ledger.ApplyPolicy(ctx, change); err != nil {
		t.Fatal(err)
	}
	_, labels, err := y.schedulerStatus(ctx)
	if err != nil || len(labels) != 1 || !strings.Contains(labels[0].Status, id) {
		t.Fatal(labels, err)
	}
	words := "End exclusivity for " + id + " on builder"
	y.Scheduler = scriptedScheduling(projectAnswer("unonly", id, words))
	if reply, err := y.schedulerTurn(
		ctx,
		"remove",
		words,
		"",
	); err != nil ||
		schedulerSnapshot(t, y.Controller).Hosts[0].Owner.Only != "" {
		t.Fatal("lost the ability to lift a restriction after the checkout disappeared", reply, err)
	}
}

func submitCompetingSessions(t *testing.T, y *yard, common string) {
	t.Helper()
	ctx := t.Context()
	h := schedulerBuilder()
	h.Capacity.Storage = 1 << 30
	if err := y.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	if err := y.changeRoster(ctx, func(r *roster) error {
		r.Hosts[h.ID] = enrolled{Host: json.RawMessage(`{"name":"builder"}`)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := y.ledger.Observe(ctx, fleet.Observation{Host: h.ID, Boot: "boot", At: y.now()}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{y.repo, common} {
		title := "test-" + filepath.Base(dir)
		got, err := y.runCommand(ctx, title, y.host, dir, &v1.RunCommandRequest{
			OperationId: title,
			Argv:        []string{"true"},
			Host:        h.ID,
			Schedule:    &v1.Schedule{Cpus: 4, MemoryMib: 1024, Seconds: 60, Platform: h.Platform},
		})
		if err != nil || got.Placement.GetOutcome() != ranHere {
			t.Fatal(got, err)
		}
	}
}

func TestSchedulerProjectStatus(t *testing.T) {
	y := newSerialYard(t)
	ctx := t.Context()
	if err := y.db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: "local", Dir: y.repo, Host: y.host},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := y.ledger.SetHost(ctx, schedulerBuilder()); err != nil {
		t.Fatal(err)
	}
	h := schedulerSnapshot(t, y.Controller).Hosts[0]
	local := gitProject(y.host, sourceID(filepath.Join(y.repo, ".git")))
	if err := y.ledger.ApplyPolicy(ctx, fleet.PolicyChange{
		Action: "only", Host: h.Host.ID, Project: local, Message: "local", Revision: h.Owner.Revision,
	}); err != nil {
		t.Fatal(err)
	}
	// The node's Git directory has a different parent from its workspace.
	id := &wire.CheckoutIdentity{
		Common:   "/state/metadata",
		Admin:    "/state/metadata",
		CommonId: "remote",
		AdminId:  "remote",
	}
	remote, err := y.sessionEnvironment(ctx, "source", "/work/repo", id)
	if err != nil {
		t.Fatal(err)
	}
	c := y.restarted()
	names := c.schedulerProjects(ctx)
	if got, _ := names.resolve("repo"); got != "" {
		t.Errorf("resolved ambiguous checkout as %q in %v", got, names)
	}
	if got, _ := names.resolve(names.label(projectOf(remote))); got != projectOf(remote) {
		t.Errorf("qualified remote checkout resolved to %q", got)
	}
	trace := y.target("status-git")
	t.Setenv("GIT_TRACE", trace)
	_, labels, err := c.schedulerStatus(ctx)
	if err != nil || len(labels) != 1 || !strings.Contains(labels[0].Status, "Only "+names.label(local)) {
		t.Fatal(labels, err)
	}
	if data, _ := os.ReadFile(trace); len(data) != 0 {
		t.Errorf("status ran Git: %s", data)
	}
}
