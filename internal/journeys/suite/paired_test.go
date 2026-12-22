package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/planner"
)

const (
	pairedCase       = "delivery-paired"
	pairedBase       = "paired-base"      // Writer: the checkout it started from.
	pairedWritten    = "paired-written"   // Writer: its commit of both repairs.
	pairedParents    = "paired-parents"   // Observer: what the released candidate joins.
	pairedGated      = "paired-gated"     // Observer: the candidate the package gate passed on.
	pairedCombined   = "package-combined" // Observer: the package check with every repair.
	pairedWithout    = "package-without"  // Observer: the prefix of a check with repairs withheld.
	pairedModuleName = "journey.local/greeting"
)

// pairedRepair corrects one part of the greeting. Each part is alone in its file, so the repairs never touch the same
// file, and the greeting is wrong until every part is right.
type pairedRepair struct{ name, broken, fixed string }

func pairedRepairs() []pairedRepair {
	return []pairedRepair{{"opening", "bef", "hel"}, {"closing", "ore", "lo"}}
}

func (r pairedRepair) file() string { return r.name + ".go" }

func (r pairedRepair) source(part string) string {
	return fmt.Sprintf("package main\n\n// %[1]s returns its part of the greeting.\nfunc %[1]s() string {\n\treturn %[2]q\n}\n",
		r.name, part)
}

// pairedDelivery is the greeting project with its defect split across both parts. The caller scripts the writers.
func pairedDelivery() *delivery {
	d := newDelivery()
	d.propose = proposePaired
	d.configure = func() error { return os.Mkdir(mergeGateDir, 0o700) }
	d.files[workflow.GreetingFile] = `package main

// greeting returns the line the program prints.
func greeting() string {
	return opening() + closing()
}
`
	for _, r := range pairedRepairs() {
		d.files[r.file()] = r.source(r.broken)
	}
	return d
}

// proposePaired makes the ordinary greeting agreement and moves only its edit scope to the two parts. The request,
// Requirement, evidence, gate and release stay as agreed.
func proposePaired(ctx context.Context, call director.Call, repo, host string, when time.Time) error {
	edits := []struct {
		from, to string
		left     int
	}{
		{ // The agreement, the Change and the Plan's reason each carry the approach.
			"Change the text greeting() returns in greeting.go from before to hello.",
			"greeting() joins opening() from opening.go and closing() from closing.go. Correct both parts so it " +
				"returns hello.", 3,
		},
		{ // The agreement and the Change each carry the exclusion.
			"Only edit greeting.go and greeting_test.go.",
			"Only edit opening.go, closing.go and greeting_test.go.", 2,
		},
	}
	err := director.Propose(ctx, func(input []byte, argv ...string) ([]byte, error) {
		text := string(input)
		for i := range edits {
			edits[i].left -= strings.Count(text, edits[i].from)
			text = strings.ReplaceAll(text, edits[i].from, edits[i].to)
		}
		return call([]byte(text), argv...)
	}, repo, host, when)
	if err != nil {
		return err
	}
	for _, e := range edits {
		if e.left != 0 {
			return errors.New("the greeting agreement's scope changed")
		}
	}
	return nil
}

// deliveryPaired gives both repairs to one writer in one Task under the existing policy.
func deliveryPaired() journeys.Scenario {
	d := pairedDelivery()
	d.participant = d.pairedTurn
	finish := d.finish
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		if err := finish(ctx, rec); err != nil {
			return err
		}
		return d.observePaired(ctx, rec)
	}
	sc := checkedProposal(d, func(events []journeys.Event) map[string]int {
		b := ordinaryCommands(events)
		b["implementer/git"], b["implementer/tee"] = 4, 3
		b["verifier/git"] = 8 // Ancestry, the paths, and three files at both revisions.
		return b
	})
	sc.Name, sc.Smoke, sc.Groups = pairedCase, false, []string{"paired"}
	sc.Required = append(sc.Required, "mutual-repairs")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(check(events), journeys.Check{Name: "mutual-repairs", Pass: mutuallyRepaired(events)})
	}
	return countTests(sc)
}

func (d *delivery) pairedTurn(ctx context.Context, t *turn) (string, error) {
	var err error
	switch t.role {
	case "planner":
		if d.planned.Swap(true) {
			return "", errors.New("unexpected replan")
		}
		t.Structured, err = pairedPlan()
		return string(t.Structured), err
	case "implementer":
		t.Structured, err = d.writePaired(t)
	case "verifier":
		t.Structured, err = d.reviewPaired(ctx, t)
	default:
		return d.standard(ctx, t)
	}
	if err != nil {
		return "", err
	}
	return string(t.Structured), observeParticipant(t, string(t.Structured))
}

func pairedPlan() ([]byte, error) {
	files := []string{workflow.TestFile}
	for _, r := range pairedRepairs() {
		files = append(files, r.file())
	}
	const why = "TestGreeting needs both parts, so one writer corrects them together."
	return json.Marshal(map[string]any{
		"status": "done", "outcome": "complete", "verification": detourVerification,
		"actions": []any{}, "questions": []any{}, "decisions": []string{why},
		"tasks": []*planner.Task{{
			Title: "Correct both parts of the greeting", Writer: workflow.Writer, WriterReason: why,
			Deliverable: "opening() returns hel and closing() returns lo, so greeting() returns hello. " +
				"Append an Example of main to greeting_test.go.",
			Files: files, TestChanges: []string{workflow.TestFile},
			Requirements: []string{workflow.Requirement}, Contributes: []string{}, Gate: workflow.Gate,
			Evidence: fanoutItem(workflow.TestName, workflow.TestFile),
		}},
	})
}

func (d *delivery) writePaired(t *turn) ([]byte, error) {
	brief, err := readOrdinaryBrief(t.Prompt)
	if err != nil {
		return nil, err
	}
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || head != brief.base || head != *d.initial.Load() {
		return nil, errors.New("the writer needs its failed greeting at the agreed base")
	}
	moveFact(t, pairedBase, head)
	add := []string{"add", "--", workflow.TestFile}
	if _, err = t.call([]byte(fanoutExample), "tee", "-a", "--", workflow.TestFile); err != nil {
		return nil, err
	}
	for _, r := range pairedRepairs() {
		if _, err = t.call([]byte(r.source(r.fixed)), "tee", "--", r.file()); err != nil {
			return nil, err
		}
		add = append(add, r.file())
	}
	if _, err = fanoutGit(t, add...); err != nil {
		return nil, err
	}
	if _, err = fanoutGit(t, "commit", "-qm", "Correct both parts of the greeting"); err != nil {
		return nil, err
	}
	commit, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	moveFact(t, pairedWritten, commit)
	return []byte(`{"status":"done"}`), nil
}

func (d *delivery) reviewPaired(ctx context.Context, t *turn) ([]byte, error) {
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil {
		return nil, err
	}
	if err := d.noPublication(ctx); err != nil {
		return nil, err
	}
	if p.brief.Origin != p.brief.AgreementBase || p.brief.Origin != *d.initial.Load() {
		return nil, errors.New("the paired review expected a stable destination")
	}
	return reviewWithChanges(ctx, t, p, d.pairedChanges)
}

// pairedChanges requires exactly both repairs and the CLI example between the destination and the candidate.
func (d *delivery) pairedChanges(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
	if len(b.Steps) != 2 || len(b.Skips) != 0 || len(b.Requirements) != 1 || !ordinaryReceipts(b.BeforeAfter) {
		return nil, errors.New("unexpected release scope or missing before and after results")
	}
	if _, err := call(nil, "git", "merge-base", "--is-ancestor", b.Origin, b.Candidate); err != nil {
		return nil, err
	}
	want := map[string]string{workflow.TestFile: d.files[workflow.TestFile] + fanoutExample}
	for _, r := range pairedRepairs() {
		want[r.file()] = r.source(r.fixed)
	}
	out, err := call(nil, "git", "diff", "--name-only", "--no-renames", b.Origin, b.Candidate, "--")
	paths := strings.Fields(string(out))
	if err != nil || len(paths) != len(want) {
		return nil, errors.New("unexpected paired diff")
	}
	for _, path := range paths {
		before, beforeErr := call(nil, "git", "show", b.Origin+":"+path)
		after, afterErr := call(nil, "git", "show", b.Candidate+":"+path)
		if beforeErr != nil || afterErr != nil || want[path] == "" || string(before) != d.files[path] ||
			string(after) != want[path] {
			return nil, errors.New("a repair or the CLI example is missing or altered")
		}
	}
	const seen = "The diff corrects opening.go and closing.go and appends the CLI example."
	return []ordinaryChallenge{
		{Source: "agreement", Duty: "conformance", Challenge: "Are both parts corrected?", Finding: seen},
		{Source: "risk", Duty: "security", Challenge: "Does anything else change?", Finding: seen},
		{Source: "risk", Duty: "performance", Challenge: "Is there new work?", Finding: "Both parts stay constant."},
		{
			Source: "destination", Duty: "release", Challenge: "Is publication a fast-forward?",
			Finding: "Git confirmed ancestry.",
		},
		{
			Source: "before-after", Duty: "assurance", Challenge: "Did TestGreeting fail and then pass?",
			Finding: "Retained: " + b.BeforeAfter,
		},
	}, nil
}

// observePaired inspects the released candidate after every participant is done, so it can neither help nor block the
// delivery. It relates the candidate to the writer's commit and to the package gate, then checks each repair alone.
func (d *delivery) observePaired(ctx context.Context, rec journeys.Recorder) error {
	candidate, err := approvedCandidate(rec.Snapshot())
	if err != nil {
		return err
	}
	parents, err := originGit(ctx, "show", "-s", "--format=%P", candidate)
	if err != nil {
		return err
	}
	rec.Emit(wakeFact(pairedParents, strings.TrimSpace(string(parents))))
	if !observedGateResults(mergeGateDir, candidate+" 0") {
		return errors.New("the released candidate is not the one package gate's subject")
	}
	rec.Emit(wakeFact(pairedGated, candidate))
	return observeRepairs(ctx, rec, *d.initial.Load(), candidate)
}

// observeRepairs runs the package gate's own command on candidate with both repairs, either one and neither. Each run
// is in a private clone of origin, where withheld files are restored from base and every other file stays candidate's.
// The runs bypass the delivery's go counter and scripts, and are reported as the observer's own four events.
func observeRepairs(ctx context.Context, rec journeys.Recorder, base, candidate string) (err error) {
	dir, err := os.MkdirTemp(findingHome, "paired-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	git, checkout := findingGitHost(), filepath.Join(dir, "checkout")
	if _, err = git.Git(ctx, hostexec.GitCall{Dir: dir, Remote: true, Args: []string{
		"clone", "-q", "--no-local", "--no-checkout", "--template=", "--", filepath.Join(findingHome, "origin.git"),
		checkout,
	}}); err != nil {
		return errors.New("cannot clone the private destination")
	}
	repairs := pairedRepairs()
	for _, withheld := range [][]pairedRepair{repairs, repairs[:1], repairs[1:], nil} {
		if _, err = fanoutGitIn(ctx, git, checkout, "checkout", "-q", "--force", "--detach", candidate); err != nil {
			return err
		}
		name, files := pairedCombined, []string{}
		if len(withheld) > 0 {
			name = pairedWithout
			for _, r := range withheld {
				name, files = name+"-"+r.name, append(files, r.file())
			}
			args := append([]string{"checkout", "-q", base, "--"}, files...)
			if _, err = fanoutGitIn(ctx, git, checkout, args...); err != nil {
				return err
			}
		}
		changed, diffErr := fanoutGitIn(ctx, git, checkout, "diff", "--name-only", candidate, "--")
		got := strings.Fields(changed)
		slices.Sort(files)
		if diffErr != nil || !slices.Equal(got, files) {
			return errors.New("the private checkout withholds something other than the named repairs")
		}
		result, runErr := pairedPackage(ctx, checkout)
		if runErr != nil {
			return runErr
		}
		e := wakeFact(name, candidate+" "+result)
		if result != pairedPassed {
			e.Outcome = "failed"
		}
		rec.Emit(e)
	}
	return nil
}

const pairedPassed = "passed"

var pairedFailure = regexp.MustCompile(
	`(?m)^--- FAIL: TestGreeting \(.*\n.*: greeting\(\) = "([^"]*)", want "hello"$`)

// pairedPackage runs the package gate's command in dir. It returns pairedPassed, or the greeting TestGreeting rejected.
// A build failure, a missing package or any other failure is an error, since it says nothing about a repair.
func pairedPackage(ctx context.Context, dir string) (string, error) {
	out, err := hostexec.NewLocal().Command(ctx, hostexec.CommandCall{
		Dir: dir, Argv: []string{"/work/bin/real-go", "test", "-count=1", "./..."},
	})
	if err == nil && strings.Contains(string(out), "ok  \t"+pairedModuleName+"\t") {
		return pairedPassed, nil
	}
	var failed *hostexec.CommandError
	m := pairedFailure.FindSubmatch(out)
	if !errors.As(err, &failed) || ctx.Err() != nil || failed.ExitCode != 1 || m == nil {
		return "", errors.New("the private package check gave no verdict on the greeting")
	}
	return string(m[1]), nil
}

// mutuallyRepaired holds when the released candidate joins the agreed base and the one writer's commit, passed the
// package gate, and only the observer's check with both repairs passes. Each failing check names the greeting it saw,
// so an unrelated failure cannot stand in for a missing repair.
func mutuallyRepaired(events []journeys.Event) bool {
	candidate, err := approvedCandidate(events)
	base, written := movedHead(events, pairedBase), movedHead(events, pairedWritten)
	if err != nil || base == "" || written == "" || base == written || movedHead(events, pairedGated) != candidate {
		return false
	}
	want := map[string][2]string{
		pairedBase:                         {"ok", base},
		pairedWritten:                      {"ok", written},
		pairedParents:                      {"ok", base + " " + written},
		pairedGated:                        {"ok", candidate},
		pairedWithout + "-opening-closing": {"failed", candidate + " before"},
		pairedWithout + "-opening":         {"failed", candidate + " beflo"},
		pairedWithout + "-closing":         {"failed", candidate + " helore"},
		pairedCombined:                     {"ok", candidate + " " + pairedPassed},
	}
	writer := ""
	for _, e := range events {
		if !strings.HasPrefix(e.Name, "paired-") && !strings.HasPrefix(e.Name, "package-") {
			continue
		}
		w, ok := want[e.Name]
		if !ok || e.Source != "observer" || e.Kind != journeys.Proof || e.Outcome != w[0] || string(e.Data) != w[1] {
			return false
		}
		if e.Name == pairedBase || e.Name == pairedWritten {
			if e.Role != "implementer" || e.Attempt == "" || writer != "" && writer != e.Attempt {
				return false
			}
			writer = e.Attempt
		}
		delete(want, e.Name)
	}
	return len(want) == 0
}
