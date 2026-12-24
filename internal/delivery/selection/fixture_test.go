package selection_test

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

	"github.com/joshsymonds/orrery/internal/delivery/publication"
	"github.com/joshsymonds/orrery/internal/delivery/selection"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	repository  = "/projects/list"
	destination = "/private/bin/list"
	program     = "bin/list"
)

// noon is a Wednesday, inside the office window.
func noon() time.Time { return time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC) }

func office() []selection.Window {
	return []selection.Window{{Days: []string{"mon", "tue", "wed", "thu", "fri"}, Start: "09:00", End: "17:00"}}
}

// line is one target with a fake clock. It keeps the State only as JSON, so every call is a restart.
type line struct {
	in    selection.Input
	saved []byte
}

func newLine(policy selection.Policy, designs ...*v1.Design) *line {
	policy.Version = "policy-1"
	if policy.Publisher == "" {
		policy.Publisher = "local"
	}
	return &line{in: selection.Input{
		Now:      noon(),
		Target:   selection.Target{Repository: repository, Destination: destination},
		Designs:  designs,
		Policies: []selection.Policy{policy},
	}}
}

func (l *line) load(t *testing.T) selection.Input {
	t.Helper()
	in := l.in
	in.State = selection.State{}
	if l.saved != nil {
		if err := json.Unmarshal(l.saved, &in.State); err != nil {
			t.Fatal(err)
		}
	}
	return in
}

func (l *line) save(t *testing.T, s selection.State) {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	l.saved = data
}

func (l *line) decide(t *testing.T) selection.Decision {
	t.Helper()
	d, s, err := selection.Decide(l.load(t))
	if err != nil {
		t.Fatal(err)
	}
	l.save(t, s)
	return d
}

func (l *line) expect(t *testing.T, action selection.Action, candidates ...string) selection.Decision {
	t.Helper()
	d := l.decide(t)
	if d.Action != action {
		t.Fatalf("action %s (%s), want %s\nready %+v\ncoming %+v", d.Action, d.Why, action, d.Ready, d.Coming)
	}
	if d.Why == "" {
		t.Fatal("a decision without an explanation")
	}
	if got := members(d.Batch); !slices.Equal(got, candidates) {
		t.Fatalf("batch %v, want %v", got, candidates)
	}
	return d
}

func (l *line) finish(t *testing.T, batch string, outcome selection.Outcome) {
	t.Helper()
	s, err := selection.Finish(l.load(t).State, batch, outcome)
	if err != nil {
		t.Fatal(err)
	}
	l.save(t, s)
}

// refused returns the refusal of an effect, or nil when timing permits it.
func (l *line) refused(t *testing.T, e selection.Effect) *selection.RefusedError {
	t.Helper()
	err := selection.Validate(l.load(t), e)
	if err == nil {
		return nil
	}
	refusal, ok := errors.AsType[*selection.RefusedError](err)
	if !ok {
		t.Fatal(err)
	}
	return refusal
}

func (l *line) refusal(t *testing.T, batch string, kind selection.BlockerKind) *selection.RefusedError {
	t.Helper()
	r := l.refused(t, selection.Effect{Batch: batch})
	if r == nil || !slices.ContainsFunc(r.Blockers, func(b selection.Blocker) bool { return b.Kind == kind }) {
		t.Fatalf("refusal %v, want %s", r, kind)
	}
	return r
}

func members(b *selection.Batch) []string {
	var ids []string
	if b == nil {
		return ids
	}
	for _, m := range b.Members {
		for _, c := range m.Covers {
			ids = append(ids, c.Design+"/"+c.Candidate)
		}
	}
	return ids
}

// entry returns the queue entry that covers a Change.
func entry(t *testing.T, entries []selection.Entry, design, change string) selection.Entry {
	t.Helper()
	for _, e := range entries {
		for _, c := range e.Covers {
			if c.Design == design && slices.Contains(c.Changes, change) {
				return e
			}
		}
	}
	t.Fatalf("no entry for %s/%s in %+v", design, change, entries)
	return selection.Entry{}
}

func kinds(e selection.Entry) []selection.BlockerKind {
	out := make([]selection.BlockerKind, 0, len(e.Blockers))
	for _, b := range e.Blockers {
		out = append(out, b.Kind)
	}
	return out
}

func ref(design, change string) selection.ChangeRef {
	return selection.ChangeRef{Design: design, Change: change}
}

// agreed is an active Design that grants the destination and requires one check.
func agreed(id string, changes ...string) *v1.Design {
	d := &v1.Design{
		Agreements: []*v1.AgreeRequest{{
			DesignId:     id,
			Repository:   repository,
			Destinations: []string{destination},
			Artifact:     program,
			Checks:       []string{"just check"},
		}},
		Generation: 1,
		Execution:  v1.ExecutionIntent_EXECUTION_INTENT_ACTIVE,
	}
	for _, c := range changes {
		d.Changes = append(d.Changes, &v1.Change{
			Commission: &v1.Commission{Id: c}, Generation: 1, Engineer: "engineer-" + c, Phase: "engineering",
		})
	}
	return d
}

func change(d *v1.Design, id string) *v1.Change {
	return d.Changes[slices.IndexFunc(d.Changes, func(c *v1.Change) bool { return c.Commission.Id == id })]
}

// submit records a Candidate of the Changes, with neither a Review nor a check.
func submit(d *v1.Design, id, revision string, changes ...string) {
	k := &v1.Candidate{
		Submission:   &v1.Submission{Id: id, Changes: changes},
		Revision:     revision,
		Generation:   d.Generation,
		Constituents: map[string]string{},
	}
	for _, c := range changes {
		ch := change(d, c)
		ch.Candidate, ch.Revision, ch.Phase = id, revision, "reviewing"
		k.Constituents[c] = revision
	}
	d.Candidates = append(d.Candidates, k)
}

// review records a conclusion of an independent Reviewer.
func review(d *v1.Design, id string, conclusion v1.Conclusion, at time.Time) {
	reviewer := "review-" + id
	d.Reviews = append(d.Reviews, &v1.Review{
		Candidate: id, Execution: reviewer, Generation: d.Generation, Conclusion: conclusion,
	})
	d.History = append(d.History, &v1.HistoryEntry{Actor: reviewer, Cause: "return", UnixMillis: at.UnixMilli()})
}

// check records the result of the agreement's check.
func check(d *v1.Design, id string, exit int32, at time.Time) {
	k := d.Candidates[slices.IndexFunc(d.Candidates, func(k *v1.Candidate) bool { return k.Submission.Id == id })]
	o := &v1.Observation{
		Id: fmt.Sprintf(
			"check/%s/0/r%d",
			id,
			len(k.Checks),
		),
		Actor:      "controller",
		Generation: d.Generation,
		UnixMillis: at.UnixMilli(),
		Revision:   k.Revision,
		ExitCode:   proto.Int32(exit),
		Evidence:   &v1.Evidence{Subject: &v1.Subject{Kind: v1.SubjectKind_SUBJECT_KIND_CANDIDATE, Id: id}},
	}
	k.Checks = append(k.Checks, o.Id)
	d.Observations = append(d.Observations, o)
}

// accept submits a Candidate and records its favorable Review, and its passing check at the given time.
func accept(d *v1.Design, id, revision string, at time.Time, changes ...string) {
	submit(d, id, revision, changes...)
	review(d, id, v1.Conclusion_CONCLUSION_ACCEPTED, at.Add(-time.Minute))
	check(d, id, 0, at)
}

// release records a Release for every granted destination, with attempts at some of them.
func release(d *v1.Design, id string, at time.Time, confirmed bool, destinations ...string) {
	r := &v1.Release{Candidate: id, Destinations: d.Agreements[0].Destinations}
	for _, dest := range destinations {
		e := &v1.Effect{Destination: dest, Confirmed: confirmed, UnixMillis: at.UnixMilli()}
		if !confirmed {
			e.Uncertainty = "reply lost"
		}
		r.Attempts = append(r.Attempts, e)
	}
	d.Releases = append(d.Releases, r)
}

// site is a disposable repository and private directory to publish to.
type site struct {
	dir, repo, target string
	installs          int
}

func newSite(t *testing.T) *site {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	s := &site{dir: t.TempDir()}
	s.repo, s.target = filepath.Join(s.dir, "repo"), filepath.Join(s.dir, "bin", "list")
	for _, dir := range []string{filepath.Join(s.repo, "bin"), filepath.Dir(s.target)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	s.git(t, "init", "-q", "-b", "main")
	return s
}

func (s *site) git(t *testing.T, args ...string) string {
	t.Helper()
	args = append([]string{"-C", s.repo, "-c", "user.name=Example", "-c", "user.email=author@example.test"}, args...)
	out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit writes files as executables and returns the commit.
func (s *site) commit(t *testing.T, files map[string]string) string {
	t.Helper()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(s.repo, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	s.git(t, "add", "-A")
	s.git(t, "commit", "-q", "-m", "Example")
	return s.git(t, "rev-parse", "HEAD")
}

// publish is the caller's effect: it installs only when Validate permits it.
func (s *site) publish(t *testing.T, l *line, e selection.Effect, revision string) error {
	t.Helper()
	if err := selection.Validate(l.load(t), e); err != nil {
		return err
	}
	receipt, err := publication.Target{
		Repository: s.repo, Revision: revision, Artifact: program, Destination: s.target,
	}.Install(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Changed {
		s.installs++
	}
	return nil
}

func (s *site) run(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), s.target, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}
