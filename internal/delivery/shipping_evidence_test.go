package delivery

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/acceptance"
	"github.com/joshsymonds/orrery/internal/delivery/guidance"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ran counts how often commands appended a line to a file.
func (y *yard) ran(name string) int {
	y.t.Helper()
	data, err := os.ReadFile(y.target(name))
	if err != nil && !os.IsNotExist(err) {
		y.t.Fatal(err)
	}
	return strings.Count(string(data), "\n")
}

// waking counts the executions that a record has started or queued for a cause.
func (y *yard) waking(id, cause string) int {
	y.t.Helper()
	n := 0
	s := y.state(id)
	for _, notice := range s.Notices {
		if notice.Recipient == s.DirectorSession && strings.HasPrefix(notice.Cause, cause) {
			n++
		}
	}
	for _, i := range s.Invocations {
		if strings.HasPrefix(i.Cause, cause) {
			n++
		}
	}
	return n
}

// Hosted CI can test only what was published. It starts once, when the first
// write is confirmed, however long the Release waited for its Shipper before
// and whichever controller continues it.
func TestHostedChecksFollowPublication(t *testing.T) {
	y := newYard(t)
	y.policy["hosted"] = []any{map[string]string{"id": "ci", "command": "echo ran >> " + y.target("hosted")}}
	y.singleton(shippedList, "app")
	if y.state("list").release("list-candidate").GetExecution() == "" {
		t.Fatal("the Release has no Shipper to wait for")
	}
	if view := y.view("list"); y.ran("hosted") != 0 || len(view.Hosted) != 1 || view.Hosted[0].State != pending {
		t.Fatalf("hosted CI ran %d times before anything was published: %v", y.ran("hosted"), view.Hosted)
	}
	y.Controller = y.restarted()
	y.publish("list")
	y.settle()
	y.Controller = y.restarted()
	y.settle()
	if view := y.view("list"); y.ran("hosted") != 1 || view.Hosted[0].State != passed {
		t.Fatalf("hosted CI ran %d times after publication: %v", y.ran("hosted"), view.Hosted)
	}
}

// restarted is a new controller over the same records.
func (y *yard) restarted() *Controller {
	next := New(y.db, nil, y.dir, "local", y.log, nil)
	next.now = y.Controller.now
	return next
}

// turns repeats passes while a command runs beside them, for a minute at most.
func (y *yard) turns(what string, turn func(), done func() bool) {
	y.t.Helper()
	deadline := time.Now().Add(time.Minute)
	for !done() {
		if time.Now().After(deadline) {
			y.t.Fatalf("still waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond) //nolint:forbidigo // A real command of another process is awaited.
		turn()
	}
}

// A combination's late hosted failure goes to one Engineer whose Design is
// still open. Once every Design is Delivered it is history and wakes nobody.
func TestLateHostedFailureFindsAnOpenDesign(t *testing.T) {
	y := newYard(t)
	first, second := y.target("first"), y.target("second")
	wait := func(gate string) string { return "until test -e " + gate + "; do sleep 0.01; done; exit 1" }
	release := func(gate string) {
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { release(first); release(second); y.Wait() })
	y.policy["hosted"] = []any{
		map[string]string{"id": "first", "command": wait(first)},
		map[string]string{"id": "second", "command": wait(second)},
	}
	id := y.pair()

	// The hosted commands run on, so nothing here can wait for quiet.
	turn := func() {
		for range 6 {
			for _, record := range []string{id, "list", "notes", laneID(y.repo)} {
				y.pass(record)
			}
		}
	}
	y.settle()
	if y.state(id).release(id+"-1").GetExecution() == "" {
		t.Fatal("no Shipper carries the combination")
	}
	y.publish(id)
	turn()
	members := y.lane().Batches[0].Members
	open, last := members[0].Design, members[1].Design
	deliver := func(design string) {
		y.edit(design, func(s *state) { s.Delivered = &v1.Fulfillment{Explanation: "It works"} })
	}
	ended := func(name string) bool {
		return y.state(id).attempt(hostedOrigin+"/"+id+"-1/"+name).GetEnded() != 0
	}
	const cause = "hosted check failed"
	deliver(last)
	release(first)
	y.turns("the first hosted check", turn, func() bool { return ended("first") })
	turn()
	if y.waking(open, cause) != 1 || y.waking(last, cause) != 0 {
		t.Fatalf("want the open Design's Engineer: %d there, %d at the Delivered one",
			y.waking(open, cause), y.waking(last, cause))
	}
	deliver(open)
	release(second)
	y.turns("the second hosted check", turn, func() bool { return ended("second") })
	turn()
	if y.waking(open, cause) != 1 || y.waking(last, cause) != 0 {
		t.Fatal("a failure after closure woke a Delivered Design")
	}
	kept := 0
	for _, design := range []string{open, last} {
		for _, o := range y.state(design).Observations {
			if o.Origin == hostedOrigin && o.GetExitCode() == 1 {
				kept++
			}
		}
	}
	if kept != 2 {
		t.Fatalf("want each late result kept once, got %d", kept)
	}
}

// A Release that began as an investigation publishes its source by a guarded
// operation. Its hosted check waits for that receipt, whatever else is written
// first, and runs once on the published revision.
func TestHostedChecksFollowAGuardedSource(t *testing.T) {
	w := newSite(t)
	bindings, ok := w.policy["bindings"].([]any)
	if !ok {
		t.Fatal("no bindings")
	}
	w.policy["bindings"] = append(bindings, map[string]any{
		"id": "source", "command": []string{"./tools/change", w.world}, "enforces": true, "synchronous": true,
		"writes": []any{map[string]any{"kind": "git-ref", "id": "*", "action": "publish"}},
	})
	w.policy["hosted"] = []any{map[string]string{
		"id": "ci", "command": "git rev-parse HEAD >> " + w.target("hosted") + "; exit 1",
	}}
	w.set("notice", "none")
	w.set("main", "old")
	w.agree()
	w.owing("git-ref:main")
	revision := w.state("list").Candidates[0].Revision
	w.permit("list", "notice", &v1.ShippingInstruction{}, "announce announcement notice")
	push := w.proposal("source", "git-ref", "main", "publish", "old", revision)
	push.Apply.Binding = "source"
	w.shipping("source", push)
	w.shipping("notice", w.proposal("notice", "announcement", "notice", "announce", "none", "soon"))
	w.in("list", "notice", transitionDone, "")
	w.in("list", "source", transitionWaiting, "publish git-ref:main")
	if view := w.view("list"); w.ran("hosted") != 0 || len(view.Hosted) != 1 || view.Hosted[0].State != pending {
		t.Fatalf("the check ran %d times before the source was published: %v", w.ran("hosted"), view.Hosted)
	}
	// The agreement can be amended while the publication waits for its permission.
	w.edit("list", func(s *state) {
		s.Agreements = append(s.Agreements, proto.CloneOf(s.agreement()))
		s.Generation++
		s.Candidates[0].RetainedGeneration = s.Generation
		s.Changes[0].Generation = s.Generation
	})
	w.settle()
	w.restart()
	// The controller dies while the push runs, so nobody has its reply.
	if err := os.Remove(filepath.Join(w.world, "writes")); err != nil {
		t.Fatal(err)
	}
	w.set("block", "")
	w.permit("list", "source", &v1.ShippingInstruction{}, "publish git-ref main")
	ctx, die := context.WithCancel(t.Context())
	w.launch(ctx)
	die()
	w.Wait()
	w.restart()
	w.pass("list")
	if w.ran("hosted") != 0 {
		t.Fatal("the check ran before the push was confirmed")
	}
	if err := os.Remove(filepath.Join(w.world, "block")); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.writes(1)
	w.restart()
	w.settle()
	if r := w.released("list"); !r.Released {
		t.Fatalf("the hosted check held the publication back: %v", r)
	}
	ran, err := os.ReadFile(w.target("hosted"))
	if err != nil || string(ran) != revision+"\n" || w.waking("list", "hosted check failed at "+revision) != 1 {
		t.Fatalf("want one check of %s that woke its Engineer once: %q, %v, %d",
			revision, ran, err, w.waking("list", "hosted check failed"))
	}
}

// Two Designs ship one commit without a combination. A failure that arrives
// after the Design with the Release closed goes to the one that is still open.
func TestSharedCommitRoutesItsLateHostedFailure(t *testing.T) {
	t.Parallel()
	for name, delivered := range map[string]bool{"one is open": false, "both are closed": true} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			gate := y.target("gate")
			release := func() {
				if err := os.WriteFile(gate, nil, 0o600); err != nil {
					t.Error(err)
				}
			}
			t.Cleanup(func() { release(); y.Wait() })
			y.policy["hosted"] = []any{map[string]string{
				"id": "ci", "command": "until test -e " + gate + "; do sleep 0.01; done; exit 1",
			}}
			y.agree()
			shared := y.commit(y.base, map[string]string{"list": shippedList})
			y.design("list", shared, nil)
			y.design("other", shared, nil)
			turn := func() {
				for range 6 {
					for _, record := range []string{"list", "other", laneID(y.repo)} {
						y.pass(record)
					}
				}
			}
			turn()
			b := y.lane().Batches[0]
			host, member := b.Host, "list"
			if host == "list" {
				member = "other"
			}
			if len(b.Members) != 2 || host == b.Id {
				t.Fatalf("want one Release of one commit without a combination: %v", b)
			}
			y.settle()
			if y.state(host).release(host+"-candidate").GetExecution() == "" {
				t.Fatal("no Shipper carries the shared commit")
			}
			y.publish(host)
			turn()
			if !y.released(member).GetReleased() {
				t.Fatalf("%s has no shared receipt: %v", member, y.released(member))
			}
			deliver := func(design string) {
				y.edit(design, func(s *state) { s.Delivered = &v1.Fulfillment{Explanation: "It works"} })
			}
			deliver(host)
			if delivered {
				deliver(member)
			}
			release()
			y.turns("the hosted check", turn, func() bool {
				return y.state(host).attempt(hostedOrigin+"/"+host+"-candidate/ci").GetEnded() != 0
			})
			y.Controller = y.restarted()
			y.settle()
			y.settle()
			want := 1
			if delivered {
				want = 0
			}
			const cause = "hosted check failed"
			if y.waking(member, cause) != want || y.waking(host, cause) != 0 {
				t.Fatalf("want %d wakes in %s: %d, and %d in the closed %s",
					want, member, y.waking(member, cause), y.waking(host, cause), host)
			}
			if !y.state(host).observed(hostedOrigin + "/" + host + "-candidate/ci") {
				t.Fatal("the closed Design lost the result")
			}
		})
	}
}

// signer stands in for the project's own signing and counts what it was asked to sign.
type signer struct {
	fail error
	made []acceptance.Proposal
}

const signature = "gpgsig -----BEGIN SSH SIGNATURE-----\n example\n -----END SSH SIGNATURE-----\n"

func (g *signer) Suitable(ctx context.Context, repository, policy, revision string) (bool, error) {
	if workspace.Object(ctx, repository, policy, policyFile) == "" {
		return false, errors.New("no policy at " + policy)
	}
	body, err := exec.CommandContext(ctx, "git", "-C", repository, "cat-file", "commit", revision).Output()
	return strings.Contains(string(body), "gpgsig "), err
}

func (g *signer) Prepare(ctx context.Context, _ string, p acceptance.Proposal) (string, error) {
	if g.fail != nil {
		return "", g.fail
	}
	g.made = append(g.made, p)
	return signedCommit(ctx, p.Repository, p.Tree, p.Base, p.Revision)
}

// signedCommit retains a commit with a signature header, which any other tool would have to verify.
func signedCommit(ctx context.Context, repo, tree string, parents ...string) (string, error) {
	text := "tree " + tree + "\n"
	for _, parent := range parents {
		text += "parent " + parent + "\n"
	}
	who := "Owner <owner@example.test> 1700000000 +0000\n"
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "hash-object", "-t", "commit", "-w", "--stdin")
	cmd.Stdin = strings.NewReader(text + "author " + who + "committer " + who + signature + "\nRelease\n")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	revision := strings.TrimSpace(string(out))
	return revision, workspace.Pin(ctx, repo, revision)
}

func (y *yard) sign(tree string, parents ...string) string {
	y.t.Helper()
	revision, err := signedCommit(y.t.Context(), y.repo, tree, parents...)
	if err != nil {
		y.t.Fatal(err)
	}
	return revision
}

// counted is a local check that leaves a line for each run.
func (y *yard) counted(name string) { y.policy["local"] = []string{"echo ran >> " + y.target(name)} }

// A signed Candidate ships as it is, with the checks and the Review that it has.
func TestSignedCandidateShipsUnchanged(t *testing.T) {
	y := newYard(t)
	y.counted("count")
	g := new(signer)
	y.Integrator = g
	y.agree()
	plain := y.commit(y.base, map[string]string{"list": shippedList})
	signed := y.sign(y.git("rev-parse", plain+"^{tree}"), y.base)
	y.design("list", signed, nil)
	y.settle()
	y.publish("list")
	y.settle()
	s := y.state("list")
	if b := y.lane().Batches[0]; b.Host != "list" || b.Revision != signed || !s.release("list-candidate").Released {
		t.Fatalf("want the Candidate itself released: %v", b)
	}
	if len(g.made) != 0 || y.ran("count") != 1 || len(s.Reviews) != 1 {
		t.Fatalf("repeated work: %d signatures, %d checks, %d Reviews", len(g.made), y.ran("count"), len(s.Reviews))
	}
}

// The one Engineer's correction of a conflict is signed too, and the signed commit is what is accepted.
func TestCorrectionIsSigned(t *testing.T) {
	y := newYard(t)
	y.together()
	g := new(signer)
	y.Integrator = g
	y.agree()
	first := y.commit(y.base, map[string]string{"notes": "one\n"})
	second := y.commit(y.base, map[string]string{"notes": "two\n"})
	y.design("first", first, nil)
	y.design("second", second, nil)
	y.settle()
	id := y.lane().Batches[0].Id
	if len(g.made) != 0 || y.waking(id, assemblyConflict) != 1 {
		t.Fatalf("want one Engineer and no signature for a conflict: %v", y.state(id).Invocations)
	}
	merged := y.resolved(id, first, second, map[string]string{"list": shippedList})
	y.settle()
	y.publish(id)
	y.settle()
	s := y.state(id)
	k := s.candidate("merged")
	if len(g.made) != 1 || g.made[0].Revision != merged || k.Revision == merged ||
		k.Constituents[combinationChange] != merged || y.state("first").release("first-candidate").Revision != k.Revision {
		t.Fatalf("want the signed correction released: %v", k)
	}
}

// measured records what an agent of a Design ran and what it reported about its Change, as a capture and an
// Observation do.
func (y *yard) measured(design, change, revision, output string) {
	y.t.Helper()
	y.edit(design, func(s *state) {
		exit, actor := int32(0), s.change(change).Engineer
		about := &v1.Evidence{Subject: subject(changeKind, change), Text: output, Blueprints: []string{"empty"}}
		s.Attempts = append(s.Attempts, &v1.CommandAttempt{
			Id: change + "-run", Actor: actor, Origin: workspaceCapture, Started: 1, Ended: 2, Execution: "gone",
			Observation: change + "-run", Status: status(passed, "completed", "", 2),
			Manifest: &v1.InputManifest{Revision: revision, Argv: []string{"./measure"}},
		})
		s.Observations = append(s.Observations, &v1.Observation{
			Id: change + "-run", Attempt: change + "-run", Actor: actor, Origin: workspaceCapture, Revision: revision,
			Argv: []string{"./measure"}, ExitCode: &exit, Evidence: about,
		}, &v1.Observation{
			Id: change + "-report", Actor: actor, Origin: "reported", Revision: revision,
			Evidence: &v1.Evidence{
				Subject: subject(changeKind, change), Text: "Fast enough.", Observations: []string{change + "-run"},
			},
		})
	})
}

// evidenceFor is what an adjudicating Reviewer of a record's last Candidate reads under an Observation's ID.
func (y *yard) evidenceFor(id, observation string) *v1.Design {
	y.t.Helper()
	s := y.state(id)
	reader := &v1.Invocation{Role: reviewer, ReviewTask: &v1.ReviewTask{Stage: materiality}}
	out := &v1.InspectResponse{Design: new(v1.Design)}
	if _, err := y.reviewEvidence(y.t.Context(), s, reader, out, &v1.InspectRequest{Id: observation}); err != nil {
		y.t.Fatal(err)
	}
	return out.Design
}

// Reviewers of a combination can judge whether what was measured on a source still applies. It is attributed to its
// source and revision, and it stands in for no check and no Review.
func TestCombinationReadsItsSourcesEvidence(t *testing.T) {
	y := newYard(t)
	y.together()
	y.agree()
	long := strings.Repeat("12 ms\n", 100)
	list := y.commit(y.base, map[string]string{"list": shippedList})
	y.design("list", list, func(d *v1.Design) {
		d.Changes[0].Commission.Target = targetAccepted
		d.Changes = append(d.Changes, &v1.Change{
			Commission: &v1.Commission{Id: "unrelated", Owned: []string{"else"}}, Generation: 1, Engineer: "other",
		})
		d.Invocations = append(d.Invocations, &v1.Invocation{Id: "other", Role: engineer, State: ended})
	})
	y.measured("list", "list-change", list, long)
	y.measured("list", "unrelated", list, "Not shipped here.")
	y.edit("list", func(s *state) { s.Changes[0].Commission.Target = "" })
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two notes\n"}), nil)
	y.settle()
	id := y.lane().Batches[0].Id

	d := y.evidenceFor(id, "list/list-change-run")
	if len(d.Observations) != 1 || len(d.Attempts) != 1 {
		t.Fatalf("the combination's Reviewer cannot read what was measured on its source: %v", y.state(id).Observations)
	}
	o := d.Observations[0]
	if o.Evidence.Text != long || o.Revision != list || o.Actor != "list-engineer" ||
		o.Evidence.Blueprints[0] != "list.empty" || d.Attempts[0].Manifest.Revision != list {
		t.Fatalf("the evidence lost its output or its origin: %v", d)
	}
	if d = y.evidenceFor(id, "list/list-change-report"); d.Observations[0].Evidence.Observations[0] != o.Id {
		t.Fatalf("the report does not lead to its measurement: %v", d.Observations[0])
	}
	for _, o := range y.state(id).Observations {
		if strings.Contains(o.Id, "unrelated") {
			t.Fatalf("evidence about another Change came along: %v", o)
		}
	}
	view, err := y.acceptanceView(t.Context(), y.state(id), y.state(id).Candidates[0].Submission.Id)
	if err != nil || !view.Accepted || y.state(id).release(view.Candidate) == nil {
		t.Fatalf("the integrated revision did not pass its checks: %v, %v", view, err)
	}
	for _, item := range view.Items {
		if item.Observation == o.Id {
			t.Fatalf("evidence from a source counts as %v", item)
		}
	}
}

// What was measured while an Engineer corrected a conflict is still there when main moves and the sources are combined
// again. Each fact comes along once.
func TestMovedMainKeepsTheCorrectionsEvidence(t *testing.T) {
	y := newYard(t)
	y.together()
	y.agree()
	first := y.commit(y.base, map[string]string{"notes": "one\n"})
	second := y.commit(y.base, map[string]string{"notes": "two\n"})
	y.design("first", first, nil)
	y.design("second", second, nil)
	y.measured("first", "first-change", first, "12 ms")
	y.settle()
	id := y.lane().Batches[0].Id
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	y.settle()
	y.publish("list")
	merged := y.resolved(id, first, second, nil)
	y.measured(id, combinationChange, merged, "14 ms")
	y.settle()
	y.wantStates("dissolved first second; released list; active first second")
	again := y.lane().Batches[2].Id
	carried := y.state(again).Observations
	got := make([]string, 0, len(carried))
	for _, o := range carried {
		got = append(got, o.Id)
	}
	want := []string{
		"first/first-change-run", "first/first-change-report", id + "/combination-run", id + "/combination-report",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("the new combination has evidence %v, want %v", got, want)
	}
}

// Main gains only prose. The new revision still owes every mandatory check once. What was
// measured on the source is there to be judged, so nobody is started to measure it again. The prose is the delivery guide,
// and its Release follows the new text.
func TestProseOnlyMoveRepeatsOnlyWhatIsOwed(t *testing.T) {
	y := newYard(t)
	y.counted("count")
	y.policy["base"] = "refs/heads/main"
	y.agree()
	list := y.commit(y.base, map[string]string{"list": shippedList})
	y.main(map[string]string{guidance.Guide: "Push to deploy.\n"})
	y.design("list", list, func(d *v1.Design) { d.Changes[0].Commission.Target = targetAccepted })
	y.measured("list", "list-change", list, "12 ms")
	y.edit("list", func(s *state) { s.Changes[0].Commission.Target = "" })
	y.settle()
	id := y.lane().Batches[0].Host
	if id == "list" {
		t.Fatal("the stale revision would ship as it is")
	}
	y.Controller = y.restarted()
	y.settle()
	if len(y.state(id).Reviews) != 0 || len(y.state(id).Releases) != 1 {
		t.Fatal("a prose change must not reopen discovery or stall the Release")
	}
	y.edit(id, func(s *state) {
		if err := y.planGuidance(t.Context(), s, s.release(s.Candidates[0].Submission.Id)); err != nil {
			t.Fatal(err)
		}
	})
	y.publish(id)
	y.settle()
	s := y.state(id)
	revision := s.Candidates[0].Revision
	if g := latestGuidance(s.release(s.Candidates[0].Submission.Id)); len(g.GetDocuments()) != 1 ||
		g.Documents[0].Source != guidance.Both || g.Shipped != revision {
		t.Fatalf("the Release does not follow the guide it was assembled with: %v", g)
	}
	if r := y.state("list").release("list-candidate"); !r.GetReleased() || r.Revision != revision || revision == list {
		t.Fatalf("want the assembled revision released: %v", r)
	}
	if y.ran("count") != 2 || len(s.Reviews) != 0 || len(y.state("list").Reviews) != 1 {
		t.Fatalf("%d checks and %d Reviews", y.ran("count"), len(s.Reviews))
	}
	for _, i := range s.Invocations {
		if i.Role == engineer && i.Cause != "assembly" {
			t.Fatalf("started an Engineer for %q", i.Cause)
		}
	}
	d := y.evidenceFor(id, "list/list-change-run")
	if len(d.Observations) != 1 || d.Observations[0].Revision != list {
		t.Fatalf("the measurement is not attributed to its source: %v", d.Observations)
	}
}

// Concurrent checks can admit either source first. A moved target must
// preserve the selected Candidates in their original order.
func (y *yard) wantRebasedPair() {
	y.t.Helper()
	batches := y.lane().Batches
	if len(batches) != 2 || batches[0].State != batchDissolved || batches[1].State != batchReleased ||
		len(batches[0].Members) != 2 || !slices.Equal(members(batches[0]), members(batches[1])) {
		y.t.Fatalf("expected the same pair on the new target, got %s", y.states())
	}
}

func TestMainMovesAfterConflictResolution(t *testing.T) {
	y := newYard(t)
	y.together()
	y.policy["base"] = "refs/heads/main"
	y.counted("count")
	y.agree()
	first := y.commit(y.base, map[string]string{"notes": "one\n"})
	second := y.commit(y.base, map[string]string{"notes": "two\n"})
	y.design("first", first, nil)
	y.design("second", second, nil)
	y.settle()
	id := y.lane().Batches[0].Id
	merged := y.resolved(id, first, second, map[string]string{"list": shippedList, "glue": "kept\n"})
	y.settle()
	if y.ran("count") != 3 || y.state(id).release("merged") == nil {
		t.Fatal("the resolution did not pass the project checks")
	}
	y.git("checkout", "-q", "main")
	y.move()
	y.Controller = y.restarted()
	y.settle()
	next := y.lane().Batches[1]
	s := y.state(next.Id)
	if len(s.Reviews) != 0 || len(s.Releases) != 1 || y.ran("count") != 4 {
		t.Fatalf("expected the existing resolution and fresh checks, history %v", s.History)
	}
	head := s.Releases[0].Revision
	y.git("merge-base", "--is-ancestor", merged, head)
	y.git("merge-base", "--is-ancestor", "main", head)
	if y.git("show", head+":glue") != "kept" {
		t.Fatal("lost the integration fix")
	}
	y.publish(next.Id)
	y.settle()
	y.wantRebasedPair()
}

func TestUpgradeAfterShippingSubmit(t *testing.T) {
	y := newYard(t)
	id := y.pair()
	s := y.state(id)
	ch := s.change(combinationChange)
	// Restore the boundary between a pre-upgrade submit and ready return.
	s.Releases, ch.Phase = nil, "submitted"
	l, err := s.acceptances()
	if err != nil {
		t.Fatal(err)
	}
	l.Merges[0].Subject.Policy.Bounded = true
	if err := s.keepLedger(l); err != nil {
		t.Fatal(err)
	}
	s.engineered(s.invocation(ch.Engineer), y.Controller.now())
	if len(s.Reviews) != 1 || s.publishable(s.Candidates[0]) {
		t.Fatal("lost the outstanding Review on an old integration")
	}
}

// A forward fix can put the whole integration on main before rollout.
// Ancestry alone cannot establish that the fix survived. Once verified,
// the Shipper must be able to submit that exact head without an extra commit.
func TestShipVerifiedTargetAfterForwardFix(t *testing.T) {
	y := newYard(t)
	y.together()
	y.policy["base"] = "refs/heads/main"
	y.counted("count")
	y.agree()
	first := y.commit(y.base, map[string]string{"notes": "one\n"})
	second := y.commit(y.base, map[string]string{"notes": "two\n"})
	y.design("first", first, nil)
	y.design("second", second, nil)
	y.settle()
	id := y.lane().Batches[0].Id
	merged := y.resolved(id, first, second, map[string]string{"list": shippedList})
	y.settle()
	head := y.commit(merged, map[string]string{"fix": "forward\n"})
	y.git("checkout", "-q", "main")
	y.git("merge", "--ff-only", head)
	y.Controller = y.restarted()
	y.settle()
	next := y.lane().Batches[1].Id
	if s := y.state(next); len(s.Releases) != 0 || s.change(combinationChange).Engineer == "" {
		t.Fatal("a possible revert must reach the Shipper before publication")
	}
	before := y.ran("count")
	y.submitResolution(next, head)
	y.settle()
	s := y.state(next)
	if len(s.Reviews) != 0 || len(s.Releases) != 1 || s.Releases[0].Revision != head || y.ran("count") != before+1 {
		t.Fatalf("expected fresh checks on the verified target, history %v", s.History)
	}
	y.publish(next)
	y.settle()
	y.wantRebasedPair()
}
