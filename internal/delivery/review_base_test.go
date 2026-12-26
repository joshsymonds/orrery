package delivery

import (
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestReviewMergedMain(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	y := &yard{t: t, repo: t.TempDir()}
	y.git("init", "-q", "-b", "main")
	y.git("config", "user.name", "Example")
	y.git("config", "user.email", "author@example.test")
	y.write("conflict", "agreed\n")
	y.agree()
	work := y.commit(y.base, map[string]string{"feature": "work\n", "conflict": "feature\n", "withdrawn": "prior\n"})
	y.write("unrelated", "independent\n")
	y.write("conflict", "upstream\n")
	y.write("api.go", "package api\nfunc Serve() {}\n")
	y.git("add", ".")
	y.git("commit", "-qm", "upstream")
	upstream := y.git("rev-parse", "HEAD")
	y.git("commit", "--allow-empty", "-qm", "later")
	y.git("checkout", "-q", "--detach", work)
	y.git("merge", "--no-commit", "-Xours", upstream)
	y.git("rm", "-q", "withdrawn")
	y.write("conflict", "resolution\n")
	y.write(policyFile, `{"base":"refs/heads/untrusted"}`)
	y.write("client.go", "package api\nfunc Client() { Serve() }\n")
	y.git("add", ".")
	y.git("commit", "-qm", "assemble")
	head := y.git("rev-parse", "HEAD")

	plan := func(correction bool) (*state, *v1.Review) {
		s := sampleState()
		s.agreement().Repository, s.agreement().Base = y.repo, y.base
		s.Changes = []*v1.Change{{Commission: &v1.Commission{Id: "render"}, Candidate: "new", Generation: 1}}
		for id, revision := range map[string]string{"prior": work, "new": head} {
			s.Candidates = append(s.Candidates, &v1.Candidate{
				Submission:   &v1.Submission{Id: id, Base: y.base, Changes: []string{"render"}},
				Revision:     revision,
				Generation:   1,
				Assembler:    "render",
				Constituents: map[string]string{"render": revision},
			})
		}
		r := &v1.Review{Stage: planning, Candidate: "new", Generation: 1, Discovered: []string{"render"}}
		if correction {
			r.Discovered, r.Prior = nil, []string{"prior"}
		}
		s.Reviews = []*v1.Review{r}
		c := &Controller{now: time.Now}
		c.plan(t.Context(), s, r)
		return s, r
	}
	s, r := plan(false)
	_, correction := plan(true)
	for isDelta, p := range map[bool]*v1.ReviewPlan{false: r.Plan, true: correction.Delta} {
		primary, shared := map[string]bool{}, map[string]bool{}
		for _, g := range p.GetGroups() {
			for _, f := range g.Primary {
				primary[f.Path] = true
			}
			for _, f := range g.Shared {
				shared[f.Path] = true
			}
		}
		if primary["unrelated"] || primary["api.go"] || !primary["conflict"] || !primary["client.go"] ||
			primary["feature"] == isDelta || primary["withdrawn"] != isDelta || !shared["api.go"] || s.candidate("new").Submission.Base != y.base {
			t.Errorf("correction %t, primary %v, shared %v, gap %s", isDelta, primary, shared, r.Gap)
		}
	}
	k := s.candidate("new")
	unplanned := &v1.Review{Candidate: r.Candidate, Stage: planning}
	k.Constituents["other"] = upstream
	if base, err := s.reviewBase(t.Context(), unplanned); err != nil || base != y.base {
		t.Fatalf("hid constituent in main: %s, %v", base, err)
	}
	delete(k.Constituents, "other")
	legacy := &v1.Review{Candidate: r.Candidate, Stage: discovery, Plan: &v1.ReviewPlan{}}
	if base, err := s.reviewBase(t.Context(), legacy); err != nil || base != y.base {
		t.Fatalf("changed a pre-upgrade comparison: %s, %v", base, err)
	}
	data, err := marshalSnapshot(&v1.DeliveryRecord{Design: s.Design})
	if err != nil {
		t.Fatal(err)
	}
	y.git("branch", "-f", "main", head)
	y.git("checkout", "-q", "--detach", y.base)
	var record v1.DeliveryRecord
	if err = proto.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	s.Design = record.Design
	if base, failure := s.reviewBase(t.Context(), s.Reviews[0]); failure != nil || base != upstream {
		t.Fatalf("recovered comparison: %s, %v", base, failure)
	}
	actor := s.invocation(r.Assignments[0])
	for _, req := range []*v1.InspectRequest{
		{Part: "files"}, {Part: "diff", Id: "new"}, {Part: "patch", Id: "conflict"},
	} {
		out := new(v1.InspectResponse)
		if err := s.reviewDiff(t.Context(), actor, req, out); err != nil ||
			strings.Contains(out.Diff, "unrelated") || !strings.Contains(out.Diff, "conflict") ||
			req.Part == "patch" && !strings.Contains(out.Diff, "-upstream") {
			t.Errorf("wrong comparison after restart for %s: %v, %s", req.Part, err, out.Diff)
		}
	}
	prompt, err := s.reviewPrompt(t.Context(), s.invocation(r.Assignments[0]))
	if err != nil || !strings.Contains(prompt, upstream) {
		t.Errorf("lost comparison on recovery: %v, %s", err, prompt)
	}
	if base, failure := s.reviewBase(t.Context(), unplanned); failure != nil || base != y.base {
		t.Error("excluded work when main already includes the Candidate")
	}
	y.git("branch", "-f", "main", upstream)
	y.git("checkout", "-q", "--detach", head)
	y.git("checkout", upstream, "--", "conflict")
	y.git("commit", "-qm", "take upstream version")
	s.candidate("new").Revision = y.git("rev-parse", "HEAD")
	if base, failure := s.reviewBase(t.Context(), unplanned); failure != nil || base != y.base {
		t.Fatalf("lost resolution taking upstream over the contribution: %s, %v", base, failure)
	}
}
