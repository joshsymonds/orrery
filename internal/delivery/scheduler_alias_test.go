package delivery

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/workspace"
	"github.com/joshsymonds/vada/internal/enginehost"
	"github.com/joshsymonds/vada/internal/fleettest"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	wire "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	"github.com/joshsymonds/vada/internal/store"
)

// Start from the remote conversation alone. A prior scheduled command would
// leave another pointer to the original name and mask its loss on closure.
func retainSchedulerCheckout(t *testing.T, y *yard, id, dir string) string {
	t.Helper()
	ctx := t.Context()
	const words = "Start the change for this project."
	if err := y.db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: id, Kind: store.KindEngine, Host: "desk", Dir: dir},
		store.EnginePrompt{
			ID: id, PromptID: "ask", Text: words, OwnerVerified: true, Sender: store.PromptSenderOwner,
		},
	}, y.now()); err != nil {
		t.Fatal(err)
	}
	m := &v1.DesignSubmission{
		DesignId: id, OperationId: "start", Repository: ".", Base: y.base,
		OwnerInstruction: words, Decision: startDecision, Publication: acceptanceOnly,
		Intent: "Make the change", Blueprints: []*v1.Blueprint{{Id: "list", Expected: "show the list"}},
	}
	out := new(v1.DesignReceipt)
	if err := y.Controller.write(ctx, id, m, out, func(s *state) error {
		return y.submit(ctx, s, id, m, out)
	}); err != nil {
		t.Fatal(err)
	}
	s := y.state(id)
	project := projectOf(s.Environment)
	if project == "" || s.Environment.GetVersion() == "" ||
		project != gitProject("desk", sourceID(filepath.Join(y.repo, ".git"))) {
		t.Fatalf("missing remote project identity: %v", s.Environment)
	}
	return project
}

func TestSchedulerRetainedAliases(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ scenario, name, literal string }{
		{"closed", "repo", "repo"},
		{"linked", "common-frame", "Common Frame"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			y := newStoreYard(t)
			nodes := fleettest.StartHosts(t, fleettest.Options{RunCommand: idleNode}, "desk")
			y.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: y.host, Hosts: nodes.Hosts})
			y.repo = filepath.Join(nodes.Roots["desk"], tc.name)
			y.write(projectFile, projectTOML)
			y.git("init", "-q", "-b", "main")
			y.git("add", ".")
			y.git("-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qm", "project")
			y.base = y.git("rev-parse", "HEAD")
			remote := retainSchedulerCheckout(t, y, "first", y.repo)
			roots := map[string]string{y.repo: y.repo}
			ids := map[string]string{y.repo: workspace.CheckoutID(y.repo)}
			aliases := []string{tc.name}
			if tc.scenario == "linked" {
				topic := filepath.Join(nodes.Roots["desk"], "topic")
				y.git("worktree", "add", "--detach", topic, "HEAD")
				if retainSchedulerCheckout(t, y, "second", topic) != remote {
					t.Fatal("linked checkout did not share the project")
				}
				roots[topic], ids[topic] = y.repo, workspace.CheckoutID(topic)
				aliases = append(aliases, "topic")
			}
			data, err := proto.Marshal(&wire.Heartbeat{Checkouts: roots, CheckoutIds: ids})
			if err != nil {
				t.Fatal(err)
			}
			if err = y.db.SaveHostReport(ctx, "desk", y.now(), data); err != nil {
				t.Fatal(err)
			}
			if tc.scenario == "closed" {
				y.edit("first", func(s *state) { s.Delivered = &v1.Fulfillment{Explanation: "done"} })
				if !y.state("first").rowClosed {
					t.Fatal("Design still open")
				}
			}
			y.Controller = y.restarted()
			for checkout, root := range roots {
				design := "first"
				if checkout != y.repo {
					design = "second"
				}
				replacement := projectLocation{"desk", "/work/replacement"}
				keys, failure := y.directoryKeys(ctx, []*v1.ProjectDirectory{
					{Host: "desk", Dir: checkout, Checkout: checkout, Root: root},
					{Host: "desk", Dir: checkout, Checkout: checkout, Root: replacement.dir},
					{Host: "desk", Dir: checkout},
				})
				want := localProject(y.state(design).agreement().Repository).key()
				if failure != nil || !slices.Equal(keys.Msg.DirectoryKeys, []string{want, replacement.key(), want}) {
					t.Fatalf("retained checkout %s, want %s: %v, %v", checkout, want, keys, failure)
				}
			}
			names := y.schedulerProjects(ctx)
			if len(names) != 1 || !slices.Equal(names.choices(), aliases) {
				t.Errorf("want only the original aliases %v for one project, got %v", aliases, names)
			}
			if status := y.projectLabels(ctx, false); !slices.Equal(status.choices(), aliases) {
				t.Errorf("status lost original names: %v", status)
			}
			for _, alias := range aliases {
				if got, reply := names.resolve(alias); got != remote || reply != "" {
					t.Errorf("%q resolved to %q, want %q: %s", alias, got, remote, reply)
				}
			}
			checkSchedulerClone(t, y, tc.name, tc.literal, remote)
		})
	}
}

func TestSchedulerAliasChoices(t *testing.T) {
	t.Parallel()
	// A second spelling of a linked checkout is still one project. When
	// another project matches, qualify the alias used in the question.
	paths := map[string]string{"linked": "/a/main", "clone": "/b/topic"}
	aliases := []projectAlias{{"linked", "/a/to-pic"}, {"linked", "/a/to_pic"}, {"linked", "/a/main"}}
	linked := "to-pic@" + digestID("linked")[:8]
	clone := "topic@" + digestID("clone")[:8]
	for range 2 {
		names := projectNames(paths, aliases...)
		if names.label("linked") != "main" || !slices.Equal(names.choices(), []string{"main", linked, clone}) {
			t.Fatalf("unstable or duplicate choices: %v", names)
		}
		if got, reply := names.resolve("Topic"); got != "" || !strings.Contains(reply, linked+" or "+clone) {
			t.Fatalf("ambiguous alias resolved to %q: %s", got, reply)
		}
		for literal, want := range map[string]string{"main": "linked", linked: "linked", clone: "clone"} {
			if got, reply := names.resolve(literal); got != want || reply != "" {
				t.Fatalf("%q resolved to %q, want %q: %s", literal, got, want, reply)
			}
		}
		slices.Reverse(aliases)
	}
}

func checkSchedulerClone(t *testing.T, y *yard, name, literal, remote string) {
	t.Helper()
	ctx := t.Context()
	clone := filepath.Join(t.TempDir(), name)
	y.git("clone", "-q", y.repo, clone)
	if err := y.db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: "clone", Kind: store.KindEngine, Host: y.host, Dir: clone},
	}, y.now()); err != nil {
		t.Fatal(err)
	}
	if err := y.ledger.SetHost(ctx, schedulerBuilder()); err != nil {
		t.Fatal(err)
	}
	exclude := func(token, project string) string {
		t.Helper()
		words := "Exclude " + project + " from builder"
		y.Scheduler = scriptedScheduling(projectAnswer("exclude", project, words))
		reply, err := y.schedulerTurn(ctx, token, words, "")
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	local := gitProject(y.host, sourceID(filepath.Join(clone, ".git")))
	choice := name + "@" + digestID(remote)[:8]
	reply := exclude("ambiguous", literal)
	if !strings.Contains(reply, "Which project") || !strings.Contains(reply, choice) ||
		!strings.Contains(reply, name+"@"+digestID(local)[:8]) ||
		len(schedulerSnapshot(t, y.Controller).Hosts[0].Owner.Excluded) != 0 {
		t.Fatalf("expected both qualified choices and no exclusion: %s", reply)
	}
	reply = exclude("qualified", choice)
	if got := schedulerSnapshot(t, y.Controller).Hosts[0].Owner.Excluded; !slices.Equal(got, []string{remote}) {
		t.Fatalf("qualified choice excluded %v, want %s: %s", got, remote, reply)
	}
}
