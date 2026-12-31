package delivery

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/store"
	"github.com/joshsymonds/vada/internal/storetest"
)

// yard drives the lane, the records and their real commands in one process,
// without a model. The integration journeys show the same behavior through
// the public interfaces. These tests reach the refusals and faults between.
type yard struct {
	*Controller

	t      *testing.T
	dir    string
	repo   string
	base   string
	policy map[string]any
	// skew moves the controller ahead of the clock that its commands read.
	skew time.Duration
}

const shippedList = "#!/bin/sh\necho '[]'\n"

func newYard(t *testing.T) *yard {
	t.Helper()
	t.Parallel()
	return newSerialYard(t)
}

func newStoreYard(t *testing.T) *yard {
	t.Helper()
	y := &yard{t: t, dir: t.TempDir()}
	y.repo = filepath.Join(y.dir, "repo")
	if err := os.Mkdir(y.repo, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(y.dir, "private")
	storetest.Seed(t, file)
	db, err := store.Open(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	y.Controller = New(db, nil, y.dir, "local", slog.New(slog.DiscardHandler), nil)
	y.Controller.now = func() time.Time { return time.Now().Add(y.skew) }
	return y
}

func newSerialYard(t *testing.T) *yard {
	t.Helper()
	y := newStoreYard(t)
	y.git("init", "-q", "-b", "main")
	y.write("list", "#!/bin/sh\necho null\n")
	y.write("notes", "notes\n")
	y.policy = map[string]any{"stages": []any{y.stage("local", "app")}}
	return y
}

func (y *yard) git(args ...string) string {
	y.t.Helper()
	out, err := exec.CommandContext(y.t.Context(), "git", append([]string{"-C", y.repo}, args...)...).CombinedOutput()
	if err != nil {
		y.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (y *yard) write(name, content string) {
	y.t.Helper()
	path := filepath.Join(y.repo, name)
	err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o700))
	if err != nil {
		y.t.Fatal(err)
	}
}

func (y *yard) target(name string) string { return filepath.Join(y.dir, name) }

func (y *yard) stage(name string, targets ...string) map[string]any {
	all := make([]any, 0, len(targets))
	for _, target := range targets {
		path := y.target(target)
		verify := map[string]any{
			"running":         map[string]any{"command": []string{path}},
			"checks":          []any{map[string]any{"name": "smoke", "argv": []string{path}, "expect": "[]"}},
			"deadlineSeconds": 60,
		}
		all = append(all, map[string]any{
			"path": path, "publisher": "local-executable", "approvals": []string{"grant"}, "verify": verify,
			"rollback": map[string]any{"approvals": []string{"owner-rollback"}, "verify": map[string]any{
				"running":         map[string]any{"command": []string{path}},
				"checks":          []any{map[string]any{"name": "runs", "argv": []string{path}}},
				"deadlineSeconds": 60,
			}},
		})
	}
	return map[string]any{"name": name, "destinations": all}
}

// agree commits the policy and the files as the base of later Designs.
func (y *yard) agree() {
	y.t.Helper()
	if y.policy != nil {
		data, err := json.Marshal(y.policy)
		if err != nil {
			y.t.Fatal(err)
		}
		y.write(policyFile, string(data))
	}
	y.git("add", "-A")
	y.git("commit", "-qm", "Base")
	y.base = y.git("rev-parse", "HEAD")
}

// commit retains files on top of a revision.
func (y *yard) commit(from string, files map[string]string) string {
	y.t.Helper()
	y.git("checkout", "-q", "--detach", from)
	for name, content := range files {
		y.write(name, content)
	}
	y.git("add", "-A")
	y.git("commit", "-qm", "Change")
	revision := y.git("rev-parse", "HEAD")
	if err := workspace.Pin(y.t.Context(), y.repo, revision); err != nil {
		y.t.Fatal(err)
	}
	y.git("checkout", "-q", "main")
	return revision
}

// design records an agreed Design with one reviewed Candidate.
func (y *yard) design(id, revision string, edit func(*v1.Design)) {
	y.t.Helper()
	s := y.state(id)
	s.Generation, s.Execution = 1, active
	s.DirectorSession = id + "-conversation"
	s.Agreements = []*v1.AgreeRequest{
		{
			DesignId:      id,
			Repository:    y.repo,
			Base:          y.base,
			Artifact:      "list",
			AuthorizeWork: true,
			Profiles:      map[string]string{shipper: "test"},
			Destinations:  []string{y.target("app")},

			CheckTimeoutSeconds: 60,
			Blueprints:          []*v1.Blueprint{{Id: "empty", Expected: "list prints []"}},
		},
	}
	y.discover(y.t.Context(), s)
	y.proposeSource(s, id, revision)
	if edit != nil {
		edit(s.Design)
	}
	s.record.Conversation = s.DirectorSession
	if err := y.save(y.t.Context(), s); err != nil {
		y.t.Fatal(err)
	}
	y.acceptSource(id)
}

// proposeSource adds one reviewable Candidate to a first agreement.
func (y *yard) proposeSource(s *state, id, revision string) {
	s.Invocations = []*v1.Invocation{{
		Id: id + "-engineer", Role: engineer, State: ended, Generation: 1, Subject: subject(changeKind, id+"-change"),
	}}
	s.Changes = []*v1.Change{{
		Commission: &v1.Commission{Id: id + "-change", Owned: []string{"."}, Blueprints: []string{"empty"}},
		Generation: 1, Engineer: id + "-engineer", Candidate: id + "-candidate", Revision: revision, Phase: accepted,
	}}
	s.Candidates = []*v1.Candidate{{
		Submission: &v1.Submission{Id: id + "-candidate", Changes: []string{id + "-change"}, Base: y.base},
		Revision:   revision, Generation: 1, Assembler: id + "-change",
		Constituents: map[string]string{id + "-change": revision},
	}}
}

func (y *yard) state(id string) *state {
	y.t.Helper()
	s, err := y.load(y.t.Context(), id)
	if err != nil {
		y.t.Fatal(err)
	}
	return s
}

func (y *yard) edit(id string, apply func(*state)) {
	y.t.Helper()
	if err := y.change(y.t.Context(), id, func(s *state) bool { apply(s); return true }); err != nil {
		y.t.Fatal(err)
	}
}

// accept records the accepting decision of an independent Review. Like the
// controller, it offers the Candidate once.
func (y *yard) acceptSource(id string) {
	y.t.Helper()
	y.edit(id, func(s *state) {
		k := s.Candidates[len(s.Candidates)-1]
		decision := &v1.Invocation{
			Id: id + "-reviewer-" + k.Submission.Id, Role: reviewer, State: ended, Generation: s.Generation,
			Subject: subject(candidateKind, k.Submission.Id), Base: k.Revision,
			ReviewTask: &v1.ReviewTask{Started: y.Controller.now().UnixMilli()},
		}
		s.Invocations = append(s.Invocations, decision)
		if s.lastReview(k) == nil {
			s.Reviews = append(s.Reviews, &v1.Review{Candidate: k.Submission.Id, Generation: k.Generation})
		}
		r := s.lastReview(k)
		r.Stage, r.Sealed, r.Execution = "decision", y.Controller.now().UnixMilli(), decision.Id
		r.Assignments, r.Conclusion = []string{decision.Id}, v1.Conclusion_CONCLUSION_ACCEPTED
		s.offer(k)
	})
}

// settle repeats the passes that a wake would cause until no record changes.
func (y *yard) settle() {
	y.t.Helper()
	const passes = 40
	last := ""
	for range passes {
		seen := ""
		ids, err := y.db.OpenDeliveryIDs(y.t.Context())
		if err != nil {
			y.t.Fatal(err)
		}
		if lane := laneID(y.repo); !slices.Contains(ids, lane) {
			ids = append(ids, lane)
		}
		for _, id := range ids {
			y.pass(id)
			row, _, rowErr := y.db.Delivery(y.t.Context(), id)
			if rowErr != nil {
				y.t.Fatal(rowErr)
			}
			seen += id + string(rune(row.Version)) + " "
		}
		y.Wait()
		if seen == last {
			return
		}
		last = seen
	}
	y.t.Fatal("the records never settled")
}

func (y *yard) pass(id string) {
	y.t.Helper()
	ctx := y.t.Context()
	if strings.HasPrefix(id, lanePrefix) {
		if err := y.ship(ctx, id); err != nil {
			y.t.Fatal(err)
		}
		return
	}
	if reserved(id) {
		return
	}
	gate := y.gate(id)
	gate.Lock()
	defer gate.Unlock()
	s, err := y.load(ctx, id)
	if err != nil {
		y.t.Fatal(err)
	}
	if err = errors.Join(y.shipments(ctx, s), y.commands(ctx, s)); err != nil {
		y.t.Fatal(err)
	}
}

func (y *yard) lane() *lane {
	y.t.Helper()
	l, err := y.loadLane(y.t.Context(), laneID(y.repo))
	if err != nil {
		y.t.Fatal(err)
	}
	return l
}

func (y *yard) view(id string) *v1.ShippingView {
	y.t.Helper()
	view, err := y.shippingView(y.t.Context(), y.state(id))
	if err != nil {
		y.t.Fatal(err)
	}
	return view
}

// act performs a role's action as its running session would.
func (y *yard) act(id, role string, m *v1.ActRequest) (*v1.ActResponse, error) {
	y.t.Helper()
	gate := y.gate(id)
	gate.Lock()
	defer gate.Unlock()
	s := y.state(id)
	out := new(v1.ActResponse)
	for _, i := range slices.Backward(s.Invocations) {
		if i.Role == role {
			i.State = running
			err := y.shippingAction(y.t.Context(), s, i, m, out)
			if err == nil {
				// A long step inside the action reads the record again.
				s.invocation(i.Id).State = ended
				err = y.save(y.t.Context(), s)
			}
			return out, err
		}
	}
	y.t.Fatalf("%s has no %s", id, role)
	return out, nil
}

func (y *yard) publish(id string) *v1.Effect {
	y.t.Helper()
	out, err := y.act(id, shipper, &v1.ActRequest{
		OperationId: "install", Action: &v1.ActRequest_Publish{Publish: y.target("app")},
	})
	if err != nil {
		y.t.Fatal(err)
	}
	return out.Effect
}

// control performs an owner's decision, on the Design named list by default.
func (y *yard) control(m *v1.ControlRequest) error {
	y.t.Helper()
	m.DesignId = cmp.Or(m.DesignId, "list")
	return y.Controller.write(y.t.Context(), owner, m, new(v1.ControlResponse), func(s *state) error {
		return y.shippingControl(y.t.Context(), s, m)
	})
}

func (y *yard) decide(op string, d *v1.RolloutDecision) error {
	return y.control(&v1.ControlRequest{OperationId: op, Action: &v1.ControlRequest_Rollout{Rollout: d}})
}

func (y *yard) instruct(op string, i *v1.ShippingInstruction) error {
	return y.control(&v1.ControlRequest{OperationId: op, Action: &v1.ControlRequest_Shipping{Shipping: i}})
}

func digest(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func refusedWith(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v, want a refusal with %q", err, want)
	}
}

func TestLaneSharesOneRelease(t *testing.T) {
	y := newYard(t)
	y.policy["local"] = []string{"test -s notes"}
	runs := y.target("hosted-runs")
	y.policy["limit"] = 2
	y.policy["interface"] = []any{map[string]string{
		"id": "both", "command": "grep -q two notes && ./list | grep -q '\\[\\]'", "assertion": "Both changes work",
	}}
	y.policy["hosted"] = []any{map[string]string{"id": "ci", "command": "echo run >>" + runs + "; exit 7"}}
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two\n"}), nil)
	y.settle()

	batch := y.lane().Batches[0]
	combined := y.state(batch.Id)
	if len(batch.Members) != 2 || combined.combination() == nil || len(combined.Candidates) != 1 {
		t.Fatalf("want one combination of two Designs: %v", batch)
	}
	k := combined.Candidates[0]
	view, err := y.acceptanceView(t.Context(), combined, k.Submission.Id)
	if err != nil || !view.Accepted || len(view.Sources) != 2 || len(combined.Reviews) != 0 {
		t.Fatalf("expected both source Reviews and passing integration checks to suffice: %v %v", view, err)
	}
	works := func() string { return string(y.state(batch.Id).record.Acceptance) }
	before := works()
	if err = y.requestAcceptance(t.Context(), combined, "again", k.Submission.Id); err != nil {
		t.Fatal(err)
	}
	if works() != before {
		t.Fatal("a repeated request started work")
	}
	y.settle()
	if e := y.publish(batch.Id); !e.Confirmed {
		t.Fatalf("the accepted combination was not published: %v", e)
	}
	y.settle()
	receipts := make([]string, 0, 2)
	for _, id := range []string{"list", "notes"} {
		s := y.state(id)
		r := s.release(id + "-candidate")
		if !r.GetReleased() || r.Host != batch.Id || r.Health != healthy {
			t.Fatalf("%s has no shared receipt: %v", id, r)
		}
		receipts = append(receipts, r.Attempts[0].OperationId)
	}
	if receipts[0] != receipts[1] {
		t.Fatalf("one write has two identities: %v", receipts)
	}
	last := y.state(batch.Members[1].Design)
	if n := len(last.Observations); n == 0 || last.Observations[n-1].GetExitCode() != 7 ||
		last.Observations[n-1].Revision != k.Revision {
		t.Fatalf("the late failure was not routed with its revision: %v", last.Observations)
	}
	if data, _ := os.ReadFile(runs); string(data) != "run\n" {
		t.Fatalf("hosted check ran %q", data)
	}
	shown := y.view("list")
	if !shown.Batches[0].Released || shown.Batches[0].Checks == 0 || shown.Batches[0].Reviews != 0 ||
		slices.ContainsFunc(shown.Hosted, func(h *v1.HostedResult) bool { return h.State != failed }) {
		t.Fatalf("the queue lost the Release: %v", shown.Batches[0])
	}
	_, err = y.act("list", engineer, &v1.ActRequest{Action: &v1.ActRequest_Rollout{Rollout: &v1.RolloutDecision{}}})
	refusedWith(t, err, "outside this role")
	refusedWith(t, y.decide("elsewhere", &v1.RolloutDecision{Candidate: "list-candidate"}), "decide there")
}

func TestLaneConflictNeedsOneCorrection(t *testing.T) {
	y := newYard(t)
	y.policy["limit"] = 2
	y.policy["interface"] = []any{map[string]string{"id": "runs", "command": "./list", "assertion": "It runs"}}
	y.agree()
	first := y.commit(y.base, map[string]string{"notes": "one\n"})
	second := y.commit(y.base, map[string]string{"notes": "two\n", "list": shippedList})
	placed := func(d *v1.Design) {
		d.Placement = &v1.DesignPlacement{Host: "build", ObservedHost: "build", Status: "started"}
	}
	y.design("first", first, placed)
	y.design("second", second, placed)
	y.settle()
	batch := y.lane().Batches[0]
	s := y.state(batch.Id)
	if y.placementHost(s) != "build" || s.Placement.GetObservedHost() != "" || s.Placement.GetReason() == "" {
		t.Fatalf("want the shared host and reason for the new Engineer, without a prior run: %v", s.Placement)
	}
	if e := s.invocation(
		s.change(combinationChange).Engineer,
	); e.GetCause() != assemblyConflict || e.GetProfile() != "test" ||
		len(s.Candidates) != 0 ||
		!strings.Contains(s.Changes[0].Commission.Objective, "notes") {
		t.Fatalf("want one Engineer with the conflict: %v", s.Changes)
	}
	correction := func(id, revision string) error {
		return y.Controller.write(t.Context(), "engineer", &v1.ActRequest{DesignId: batch.Id, OperationId: id},
			new(v1.ActResponse), func(s *state) error {
				k := s.combined(id, revision)
				if err := s.containsSources(t.Context(), k); err != nil {
					return err
				}
				s.Candidates = append(s.Candidates, k)
				s.change(combinationChange).Candidate = id
				i := s.invocation(s.change(combinationChange).Engineer)
				i.State, i.Status, i.Revision = ended, ready, revision
				if err := y.resolve(t.Context(), s, k.Submission); err != nil {
					return err
				}
				s.engineered(i, y.Controller.now())
				return nil
			})
	}
	refusedWith(t, correction("partial", second), "merge source first/first-candidate")
	y.git("checkout", "-q", "--detach", first)
	y.git("merge", "-q", "-s", "ours", "-m", "Merge both", second)
	y.write("notes", "one\ntwo\n")
	y.write("list", shippedList)
	y.git("commit", "-qam", "Keep both")
	merged := y.git("rev-parse", "HEAD")
	if err := workspace.Pin(t.Context(), y.repo, merged); err != nil {
		t.Fatal(err)
	}
	if err := correction("merged", merged); err != nil {
		t.Fatal(err)
	}
	y.settle()
	if mergedState := y.state(batch.Id); len(mergedState.Reviews) != 0 || len(mergedState.Candidates[0].Checks) != 1 {
		t.Fatal("the conflict resolution needs its interface check without another Review")
	}
	if y.publish(batch.Id); !y.state("first").release("first-candidate").GetReleased() {
		y.settle()
	}
	if r := y.state("first").release("first-candidate"); !r.GetReleased() || r.Revision != merged {
		t.Fatalf("the correction did not ship: %v", r)
	}
}

func TestLaneBuildsOnce(t *testing.T) {
	y := newYard(t)
	builds, ready := y.target("builds"), y.target("ready")
	y.policy["artifact"] = map[string]any{
		"configuration": "release", "output": "dist/list", "timeoutSeconds": 60,
		"build": "echo build >>" + builds + "; test -e " + ready + "; mkdir -p dist; cp source dist/list",
	}
	y.write("source", shippedList)
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"notes": "new\n"}), func(d *v1.Design) {
		d.Agreements[0].Artifact = "dist/list"
	})
	y.settle()
	r := y.state("list").release("list-candidate")
	if !strings.Contains(r.GetWaiting(), "failed") || r.Builds != 1 || r.Execution != "" {
		t.Fatalf("want one failed build and no Shipper: %v", r)
	}
	if n := y.state("list").Notices; n[len(n)-1].Cause != "release blocked" {
		t.Fatalf("nobody can decide about the build: %v", n)
	}
	y.settle()
	if err := os.WriteFile(ready, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := y.decide("again", &v1.RolloutDecision{Candidate: "list-candidate", Reason: "Fixed"}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	if e := y.publish("list"); !e.Confirmed {
		t.Fatalf("the built executable was not published: %v", e)
	}
	if data, _ := os.ReadFile(builds); string(data) != "build\nbuild\n" {
		t.Fatalf("want the failed build and one retry: %q", data)
	}
	y.edit("list", func(s *state) { s.record.Rollouts = nil })
	refusedWith(t, y.decide("none", &v1.RolloutDecision{Candidate: "list-candidate"}), "no staged rollout")
	refusedWith(t, y.decide("what", &v1.RolloutDecision{Candidate: "other"}), "select a Release")
}

func TestLaneWithoutExecutable(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		artifact map[string]any
		trusted  string
		named    *v1.Package
		want     string
	}{
		"nothing defined": {nil, "", nil, "defines no build"},
		"unknown package": {
			map[string]any{}, ".", &v1.Package{Digest: "sha256:" + strings.Repeat("0", 64), Size: 3}, "executable is",
		},
		"no trusted storage": {
			map[string]any{}, "missing", &v1.Package{Digest: "sha256:" + strings.Repeat("0", 64), Size: 3},
			"trusted storage",
		},
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			if c.artifact != nil {
				c.artifact["trusted"] = filepath.Join(y.dir, c.trusted)
				y.policy["artifact"] = c.artifact
			}
			y.agree()
			y.design("list", y.commit(y.base, map[string]string{"notes": "new\n"}), func(d *v1.Design) {
				d.Agreements[0].Artifact = "dist/list"
				d.Candidates[0].Submission.Package = c.named
			})
			y.settle()
			if r := y.state("list").release("list-candidate"); !strings.Contains(r.GetWaiting(), c.want) ||
				r.Execution != "" {
				t.Fatalf("want a block with %q: %v", c.want, r)
			}
		})
	}
}

// A package that storage lacked at first ships after one decision to look
// again. Until then no wake repeats the retrieval.
func TestLaneFindsNamedPackageLater(t *testing.T) {
	y := newYard(t)
	trusted := y.target("trusted")
	if err := os.Mkdir(trusted, 0o700); err != nil {
		t.Fatal(err)
	}
	y.policy["artifact"] = map[string]any{"trusted": trusted}
	y.agree()
	sum := sha256.Sum256([]byte(shippedList))
	name := hex.EncodeToString(sum[:])
	y.design("list", y.commit(y.base, map[string]string{"notes": "new\n"}), func(d *v1.Design) {
		d.Agreements[0].Artifact = "dist/list"
		d.Candidates[0].Submission.Package = &v1.Package{Digest: "sha256:" + name, Size: int64(len(shippedList))}
	})
	y.settle()
	if r := y.state("list").release("list-candidate"); r.Builds != 0 || r.Execution != "" || r.Waiting == "" {
		t.Fatalf("want a block without a build: %v", r)
	}
	if err := os.WriteFile(filepath.Join(trusted, name), []byte(shippedList), 0o600); err != nil {
		t.Fatal(err)
	}
	y.settle()
	if r := y.state("list").release("list-candidate"); r.Execution != "" {
		t.Fatalf("a failed retrieval was repeated without a decision: %v", r)
	}
	if err := y.decide("look", &v1.RolloutDecision{Candidate: "list-candidate", Reason: "Copied"}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	if e := y.publish("list"); !e.Confirmed || !strings.HasSuffix(e.Digest, name) {
		t.Fatalf("the named package was not published: %v", e)
	}
}

func TestLaneStopsAndRestores(t *testing.T) {
	y := newYard(t)
	if err := os.WriteFile(y.target("app"), []byte("#!/bin/sh\necho old\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	y.policy["stages"] = []any{y.stage("canary", "app"), y.stage("all", "rest")}
	y.agree()
	both := []string{y.target("app"), y.target("rest")}
	y.design("list", y.commit(y.base, map[string]string{"list": "#!/bin/sh\necho broken\n"}), func(d *v1.Design) {
		d.Agreements[0].Destinations = both
	})
	y.settle()
	y.publish("list")
	r := y.state("list").release("list-candidate")
	if r.Released || r.Health != "failed" || !strings.Contains(r.Waiting, "stopped") || len(r.Attempts) != 1 {
		t.Fatalf("the canary did not stop: %v", r)
	}
	if err := y.decide("look", &v1.RolloutDecision{Candidate: "list-candidate", Reason: "Look again"}); err != nil {
		t.Fatal(err)
	}
	back := &v1.RolloutDecision{Candidate: "list-candidate", Reason: "Broken", Rollback: both[:1]}
	if err := y.decide("back", back); err != nil {
		t.Fatal(err)
	}
	if r = y.state("list").release("list-candidate"); !strings.Contains(r.Waiting, "owner-rollback") {
		t.Fatalf("the rollback needs its own approval: %v", r)
	}
	if err := y.instruct("approve", &v1.ShippingInstruction{
		Text: "Roll back", Approve: []string{"owner-rollback"}, Destination: both[0], Change: "list-change",
		Until: time.Now().Add(time.Hour).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	y.skew = 2 * lookAgain
	y.settle()
	data, err := os.ReadFile(both[0])
	if err != nil || !strings.Contains(string(data), "old") {
		t.Fatalf("the earlier software is not back: %q %v", data, err)
	}
	if b := y.lane().Batches[0]; b.State != batchDissolved || !strings.Contains(b.Detail, "restored") {
		t.Fatalf("the batch should end with its rollback: %v", b)
	}
}

func TestLaneDissolvesChangedBatches(t *testing.T) {
	y := newYard(t)
	y.policy["base"] = "refs/heads/main"
	later := strings.ToLower(time.Now().UTC().AddDate(0, 0, 3).Weekday().String()[:3])
	y.policy["windows"] = []any{map[string]any{"days": []string{later}, "start": "10:00", "end": "11:00"}}
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	y.settle()
	first := y.lane().Batches[0]
	r := y.state("list").release("list-candidate")
	if first.State != batchActive || r.GetExecution() != "" || !strings.Contains(r.Waiting, "next at") {
		t.Fatalf("a closed window should hold the frozen batch: %v %v", first, r)
	}
	// The target's base moves, so the same Candidate needs a new combination.
	y.write("other", "other\n")
	y.git("add", "-A")
	y.git("commit", "-qm", "Moved")
	y.settle()
	all := y.lane().Batches
	if all[0].State != batchDissolved || !strings.Contains(all[0].Detail, "moved") || len(all) != 2 ||
		all[1].Host != all[1].Id {
		t.Fatalf("want the moved batch combined again: %v", all)
	}
	if next := y.state("list").release("list-candidate"); next.GetBatch() != all[1].Id || next.GetReleased() {
		t.Fatal("expected a new Release held by the same window")
	}
	y.edit("list", func(s *state) { s.Execution = withdrawn })
	y.settle()
	if last := y.lane().Batches[1]; last.State != batchDissolved ||
		y.state(last.Id).combination().State != batchDissolved {
		t.Fatalf("a withdrawn member should end its batch: %v", last)
	}
}

func TestShippingDecisionsRefused(t *testing.T) {
	y := newYard(t)
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	negative := int64(-1)
	for want, i := range map[string]*v1.ShippingInstruction{
		"say what the instruction does": {Text: "Hm"},
		"an end after its start":        {Hold: true, From: 9, Until: 8},
		"no negative setting":           {Limit: &negative},
		"name a Change of this Design":  {Hold: true, Change: "other"},
		"cannot name a Change":          {Hold: true, Repository: true, Change: "list-change"},
		"there is none":                 {Withdraw: "hold"},
		"window":                        {Windows: []*v1.ShippingWindow{{Start: "25:00", End: "26:00"}}},
	} {
		refusedWith(t, y.instruct("op", i), want)
	}
	for want, r := range map[string]*v1.ShippingRelation{
		"companion, requires or conflicts": {Kind: "friend"},
		"your own Change":                  {Kind: "requires", Change: "other"},
		"the Change it relates to":         {Kind: "requires", WithDesign: "list", WithChange: "list-change"},
		"why they ship":                    {Kind: "requires", WithDesign: "notes", WithChange: "notes-change"},
	} {
		_, err := y.act("list", engineer, &v1.ActRequest{Action: &v1.ActRequest_Relate{Relate: r}})
		refusedWith(t, err, want)
	}
	if out, err := y.act("list", engineer, &v1.ActRequest{OperationId: "after", Action: &v1.ActRequest_Relate{
		Relate: &v1.ShippingRelation{
			Kind: "requires", WithDesign: "notes", WithChange: "notes-change", Reason: "It reads the notes",
		},
	}}); err != nil {
		t.Fatal(out, err)
	}
	y.settle()
	entry := y.view("list").Targets[0].Ready[0]
	if len(entry.Dependencies) != 1 || entry.Dependencies[0].Met || len(y.lane().Batches) != 0 {
		t.Fatalf("an unmet dependency should hold the Change: %v", entry)
	}
}

// began starts a Release in a project that has stated no policy and no timing.
func (y *yard) began() func(want string) {
	y.t.Helper()
	y.policy = nil
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	y.settle()
	if r := y.state("list").release("list-candidate"); r.GetExecution() == "" || r.Batch != "" {
		y.t.Fatalf("without a policy the Release starts at once: %v", r)
	}
	return func(want string) {
		y.t.Helper()
		_, err := y.act("list", shipper, &v1.ActRequest{
			OperationId: "install", Action: &v1.ActRequest_Publish{Publish: y.target("app")},
		})
		refusedWith(y.t, err, want)
		if _, err = os.Stat(y.target("app")); !errors.Is(err, os.ErrNotExist) {
			y.t.Fatal("something was written without authority")
		}
	}
}

// Outside the queue only the grant can stop a Release that has started. The
// agreement still defines the publisher there.
func TestStandaloneReleaseObeysRevocation(t *testing.T) {
	y := newYard(t)
	refused := y.began()
	revoke := &v1.PublicationGrant{
		Candidate: "list-candidate", Destinations: []string{y.target("app")}, Revoke: true,
	}
	if err := y.control(&v1.ControlRequest{
		OperationId: "revoke", Action: &v1.ControlRequest_Grant{Grant: revoke},
	}); err != nil {
		t.Fatal(err)
	}
	refused("nothing was written: selection: effect refused: authority")
}

// A Release that began before its project entered the queue writes nothing
// until a policy defines the publisher. The queue then ships it with the
// policy's health checks, and not as it had begun.
func TestStartedReleaseWaitsForPolicy(t *testing.T) {
	y := newYard(t)
	policy := y.policy
	refused := y.began()
	if err := y.instruct("hold", &v1.ShippingInstruction{Text: "Wait", Hold: true}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	refused("list/hold until withdrawn")
	if err := y.instruct("go", &v1.ShippingInstruction{Text: "Go", Withdraw: "hold"}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	refused("nothing was written: selection: effect refused: publisher")

	y.policy = policy
	y.agree()
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two\n"}), nil)
	y.settle()
	y.wantStates("active list notes")
	id := y.lane().Batches[0].Id
	refused("publish only the current accepted Candidate")

	y.settle()
	if e := y.publish(id); !e.Confirmed || e.Health != healthy {
		t.Fatalf("want a verified installation under the new policy: %v", e)
	}
	y.settle()
	if r := y.state("list").release("list-candidate"); r.Batch != id || installs(r) != 1 {
		t.Fatalf("want one installation by the queue: %v", r)
	}
}

func installs(r *v1.Release) int {
	changed := 0
	for _, e := range r.Attempts {
		if e.Changed {
			changed++
		}
	}
	return changed
}
