package acceptance_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/acceptance"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// TestMain keeps the owner's Git configuration away from every fixture.
func TestMain(m *testing.M) {
	for _, kv := range [][2]string{
		{"GIT_CONFIG_GLOBAL", "/dev/null"},
		{"GIT_CONFIG_NOSYSTEM", "1"},
		{"GIT_AUTHOR_NAME", "Example"},
		{"GIT_AUTHOR_EMAIL", "author@example.test"},
		{"GIT_COMMITTER_NAME", "Example"},
		{"GIT_COMMITTER_EMAIL", "author@example.test"},
		{"GIT_COMMITTER_DATE", committed},
	} {
		if err := os.Setenv(kv[0], kv[1]); err != nil {
			fmt.Fprintf(os.Stderr, "set %s: %v\n", kv[0], err)
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}

const (
	projectCheck = "./check"
	host         = "local"
	environment  = "environment-1"
	bounded      = "decision"
	committed    = "@1700000000 +0000"
)

// project stands in for the controller around a disposable repository. It runs the commands it is told to run on
// clean checkouts, records them in the controller's own message types and counts every start.
type project struct {
	t      *testing.T
	root   string
	repo   string
	base   string
	now    time.Time
	ledger *acceptance.Ledger
	in     acceptance.Inputs
	checks int
	review int
	trees  int
}

// The base program emits a name and an empty note. Its reader ignores the note. The project check runs the emitter.
func newProject(t *testing.T) *project {
	t.Helper()
	root := t.TempDir()
	p := &project{
		t: t, root: root, repo: filepath.Join(root, "project"), ledger: new(acceptance.Ledger),
		now: time.UnixMilli(1_800_000_000_000),
	}
	p.git(root, "init", "-q", "-b", "main", p.repo)
	p.write("emit", "#!/bin/sh\necho name=one\necho note=\n")
	p.write("show", "#!/bin/sh\n./emit | sed -n s/^name=//p\n")
	p.write("check", "#!/bin/sh\ntest \"$(./emit | head -n1)\" = name=one\n")
	p.write("guide", "guide\n")
	p.base = p.commit("Base")
	return p
}

// fork gives a test its own copy of p's records, evidence and Ledger, for t, over the same repository. A table builds its
// project once and forks it per row. The fork may change its records and evidence, but must not write the repository,
// run a command or assemble into a shared directory: those rows need newProject.
func (p *project) fork(t *testing.T) *project {
	t.Helper()
	ledger := *p.ledger
	f := &project{
		t: t, root: p.root, repo: p.repo, base: p.base, now: p.now, ledger: &ledger,
		in: acceptance.Inputs{
			Designs: make([]acceptance.Record, len(p.in.Designs)),
			Evidence: acceptance.Evidence{
				Attempts:     cloneAll(p.in.Evidence.Attempts),
				Observations: cloneAll(p.in.Evidence.Observations),
				Reviews:      cloneAll(p.in.Evidence.Reviews),
				Invocations:  cloneAll(p.in.Evidence.Invocations),
				Findings:     cloneAll(p.in.Evidence.Findings),
			},
		},
	}
	for n, r := range p.in.Designs {
		f.in.Designs[n] = acceptance.Record{Design: proto.CloneOf(r.Design), Version: r.Version}
	}
	return f
}

func cloneAll[M proto.Message](messages []M) []M {
	if messages == nil {
		return nil
	}
	out := make([]M, len(messages))
	for n, m := range messages {
		out[n] = proto.CloneOf(m)
	}
	return out
}

func (p *project) git(dir string, args ...string) string {
	p.t.Helper()
	out, err := exec.CommandContext(p.t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		p.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (p *project) write(name, content string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.repo, name), []byte(content), 0o755); err != nil {
		p.t.Fatal(err)
	}
}

func (p *project) commit(message string) string {
	p.t.Helper()
	p.git(p.repo, "add", "-A")
	p.git(p.repo, "commit", "-q", "-m", message)
	return p.git(p.repo, "rev-parse", "HEAD")
}

// change commits files on a branch of its own from revision and returns to main.
func (p *project) change(from string, files map[string]string) string {
	p.t.Helper()
	p.git(p.repo, "checkout", "-q", "--detach", from)
	for name, content := range files {
		p.write(name, content)
	}
	revision := p.commit("Change")
	if err := workspace.Pin(p.t.Context(), p.repo, revision); err != nil {
		p.t.Fatal(err)
	}
	p.git(p.repo, "checkout", "-q", "main")
	return revision
}

// The emitter stops printing an absent note. The reader starts requiring one. Each works with the base's other half.
func (p *project) emitter() string {
	return p.change(p.base, map[string]string{"emit": "#!/bin/sh\necho name=one\n"})
}

func (p *project) reader() string {
	return p.change(p.base, map[string]string{
		"show": "#!/bin/sh\n./emit | grep -q ^note= || { echo no note >&2; exit 1; }\n./emit | sed -n s/^name=//p\n",
	})
}

// design records an agreement with one submitted Candidate, as the controller does, with no evidence yet.
func (p *project) design(id, revision string, checks ...string) *v1.Design {
	p.t.Helper()
	if checks == nil {
		checks = []string{projectCheck}
	}
	d := &v1.Design{
		Generation: 1,
		Execution:  v1.ExecutionIntent_EXECUTION_INTENT_ACTIVE,
		Agreements: []*v1.AgreeRequest{{
			DesignId: id, Repository: p.repo, Base: p.base, Checks: checks, AuthorizeWork: true,
			ReviewLimits: &v1.ReviewLimits{Capacity: 4, Starts: 32, Seconds: 1800},
		}},
		Environment: &v1.ProjectEnvironment{
			Host:       host,
			Repository: filepath.Join(p.repo, ".git"),
			Version:    environment,
		},
		Changes: []*v1.Change{{
			Commission: &v1.Commission{Id: id + "-change", Owned: []string{"emit", "show", "guide", "check"}},
			Generation: 1, Engineer: id + "-engineer", Candidate: id + "-candidate", Revision: revision,
		}},
		Candidates: []*v1.Candidate{{
			Submission: &v1.Submission{Id: id + "-candidate", Changes: []string{id + "-change"}, Base: p.base},
			Revision:   revision, Generation: 1, Assembler: id + "-change",
			Constituents: map[string]string{id + "-change": revision},
		}},
	}
	p.in.Designs = append(p.in.Designs, acceptance.Record{Design: d, Version: 7})
	return d
}

func ref(d *v1.Design) acceptance.Ref {
	return acceptance.Ref{Design: d.Agreements[0].DesignId, Candidate: d.Candidates[0].Submission.Id}
}

// accepted is a design whose Candidate passed its checks and Review.
func (p *project) accepted(id, revision string, checks ...string) *v1.Design {
	p.t.Helper()
	d := p.design(id, revision, checks...)
	for n := range d.Agreements[0].Checks {
		p.check(d, n)
	}
	p.verdict(d, v1.Conclusion_CONCLUSION_ACCEPTED)
	p.checks, p.review = 0, 0
	return d
}

func (p *project) execute(revision, command string) int32 {
	p.t.Helper()
	p.trees++
	dir := filepath.Join(p.root, "check", fmt.Sprint(p.trees))
	if err := workspace.Checkout(p.t.Context(), p.repo, dir, revision); err != nil {
		p.t.Fatal(err)
	}
	cmd := exec.CommandContext(p.t.Context(), "sh", "-ec", command)
	cmd.Dir = dir
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		p.t.Fatal(err)
	}
	return int32(cmd.ProcessState.ExitCode())
}

func (p *project) observe(
	id, candidate, revision, command string, generation int64,
) (*v1.CommandAttempt, *v1.Observation) {
	p.t.Helper()
	p.checks++
	p.now = p.now.Add(time.Second)
	sub := &v1.Subject{Kind: v1.SubjectKind_SUBJECT_KIND_CANDIDATE, Id: candidate}
	return &v1.CommandAttempt{
		Id: id, Actor: "controller", Agreement: generation, Candidate: candidate, Host: host, Origin: "mandatory",
		Started: p.now.UnixMilli(), Ended: p.now.UnixMilli(), Observation: id, Subject: sub,
		Manifest: &v1.InputManifest{Revision: revision, Directory: ".", Environment: environment},
	}, &v1.Observation{
		Id: id, Attempt: id, Actor: "controller", Generation: generation, Revision: revision, Host: host,
		ExitCode: proto.Int32(p.execute(revision, command)), UnixMillis: p.now.UnixMilli(),
		Evidence: &v1.Evidence{Subject: sub},
	}
}

// check runs the nth agreed check on the design's Candidate.
func (p *project) check(d *v1.Design, n int) *v1.Observation {
	p.t.Helper()
	k := d.Candidates[0]
	id := fmt.Sprintf("check/%s/%d", k.Submission.Id, n)
	a, o := p.observe(id, k.Submission.Id, k.Revision, d.Agreements[d.Generation-1].Checks[n], d.Generation)
	d.Attempts, d.Observations = append(d.Attempts, a), append(d.Observations, o)
	k.Checks = append(k.Checks, id)
	return o
}

func (p *project) verdict(d *v1.Design, conclusion v1.Conclusion) {
	p.review++
	k := d.Candidates[0]
	d.Reviews = append(d.Reviews, &v1.Review{
		Candidate: k.Submission.Id, Generation: k.Generation, Execution: "review-" + k.Submission.Id,
		Conclusion: conclusion, Stage: bounded, Remaining: 20, Capacity: 4,
		Started: p.now.UnixMilli(), Sealed: p.now.Add(time.Minute).UnixMilli(),
		Deadline: p.now.Add(30 * time.Minute).UnixMilli(),
	})
}

// restart stores and reloads the Ledger. A decision may not depend on anything else held in memory.
func (p *project) restart() {
	p.t.Helper()
	data, err := json.Marshal(p.ledger)
	if err != nil {
		p.t.Fatal(err)
	}
	p.ledger = new(acceptance.Ledger)
	if err = json.Unmarshal(data, p.ledger); err != nil {
		p.t.Fatal(err)
	}
}

func (p *project) inspect(id acceptance.Ref) acceptance.Report {
	p.t.Helper()
	r, err := p.ledger.Inspect(p.t.Context(), p.in, id)
	if err != nil {
		p.t.Fatalf("Inspect %v: %v", id, err)
	}
	return r
}

func (p *project) request(id acceptance.Ref, by string) acceptance.Receipt {
	p.t.Helper()
	r, err := p.ledger.Request(p.t.Context(), p.in, id, by, p.now)
	if err != nil {
		p.t.Fatalf("Request %v: %v", id, err)
	}
	p.restart()
	return r
}

// perform carries out one requested work item and records what happened. It does not settle it.
func (p *project) perform(w acceptance.Work) {
	p.t.Helper()
	if w.Kind == acceptance.KindReview {
		p.judge(w, v1.Conclusion_CONCLUSION_ACCEPTED)
		return
	}
	command, err := p.ledger.Command(p.in, w)
	if err != nil {
		p.t.Fatal(err)
	}
	a, o := p.observe(w.ID, w.Subject.Candidate, w.Revision, command, 1)
	p.in.Evidence.Attempts = append(p.in.Evidence.Attempts, a)
	p.in.Evidence.Observations = append(p.in.Evidence.Observations, o)
}

func (p *project) judge(w acceptance.Work, conclusion v1.Conclusion) {
	p.review++
	execution := "reviewer-of-" + w.Subject.Candidate
	p.in.Evidence.Invocations = append(p.in.Evidence.Invocations, &v1.Invocation{
		Id: execution, Role: "Reviewer", Base: w.Revision, State: "ended",
		Subject: &v1.Subject{Kind: v1.SubjectKind_SUBJECT_KIND_CANDIDATE, Id: w.Subject.Candidate},
	})
	p.in.Evidence.Reviews = append(p.in.Evidence.Reviews, &v1.Review{
		Candidate: w.Subject.Candidate, Execution: execution, Conclusion: conclusion, Stage: bounded,
		Sealed: p.now.UnixMilli(),
	})
}

func (p *project) settle(w acceptance.Work) acceptance.Settlement {
	p.t.Helper()
	s, err := p.ledger.Settle(p.t.Context(), p.in, w.ID, p.now)
	if err != nil {
		p.t.Fatalf("Settle %s: %v", w.ID, err)
	}
	p.restart()
	return s
}

// finish requests, performs and settles everything a subject lacks.
func (p *project) finish(id acceptance.Ref) acceptance.Report {
	p.t.Helper()
	for _, w := range p.request(id, "shipper").Started {
		p.perform(w)
		p.settle(w)
	}
	return p.inspect(id)
}

func (p *project) plan(id string, sources ...*v1.Design) acceptance.Plan {
	plan := acceptance.Plan{
		ID: id, Base: p.base, Directory: filepath.Join(p.root, "assembly", id),
		Interface: []acceptance.InterfaceCheck{{
			ID: "absent-field", Command: `test "$(./show)" = one`, Assertion: "a record without a note is still shown",
		}},
	}
	for _, d := range sources {
		plan.Sources = append(plan.Sources, ref(d))
	}
	return plan
}

func (p *project) assemble(plan acceptance.Plan) acceptance.Assembly {
	p.t.Helper()
	a, err := p.ledger.Assemble(p.t.Context(), p.in, plan, p.now)
	if err != nil {
		p.t.Fatalf("Assemble %s: %v", plan.ID, err)
	}
	p.restart()
	return a
}

func (p *project) refused(err, want error) {
	p.t.Helper()
	if !errors.Is(err, want) {
		p.t.Fatalf("got %v, want %v", err, want)
	}
}

func (p *project) accept(r acceptance.Report, want bool) {
	p.t.Helper()
	if r.Accepted != want || r.Key == "" {
		p.t.Fatalf("accepted %v with key %q, want %v: %s", r.Accepted, r.Key, want, describe(r))
	}
}

func (p *project) counts(checks, reviews int) {
	p.t.Helper()
	if p.checks != checks || p.review != reviews {
		p.t.Fatalf("started %d checks and %d Reviews, want %d and %d", p.checks, p.review, checks, reviews)
	}
}

// snapshot copies the records so a test can prove nothing wrote to them.
func (p *project) snapshot() func() {
	p.t.Helper()
	before := make([]proto.Message, 0, len(p.in.Designs))
	for _, r := range p.in.Designs {
		before = append(before, proto.Clone(r.Design))
	}
	return func() {
		p.t.Helper()
		for n, d := range before {
			if !proto.Equal(d, p.in.Designs[n].Design) {
				p.t.Fatalf("a source Design's record changed: %v", p.in.Designs[n].Design)
			}
		}
	}
}

func item(r acceptance.Report, kind acceptance.Kind) acceptance.Item {
	n := slices.IndexFunc(r.Items, func(i acceptance.Item) bool { return i.Kind == kind })
	if n < 0 {
		return acceptance.Item{}
	}
	return r.Items[n]
}

func describe(r acceptance.Report) string {
	var b strings.Builder
	for _, i := range r.Items {
		fmt.Fprintf(&b, "\n%s %s %s: %s", i.Kind, i.Standing, i.Obligation.Command, i.Reason)
	}
	return b.String()
}
