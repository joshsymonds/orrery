package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/reviewers"
)

const (
	parsimonyCase = "ordinary-parsimony"
	parsimonyName = "test_parsimony"
	parsimonyRole = "orrery-reviewer-" + parsimonyName
	parsimonyFile = ".orrery/reviewers/test_parsimony.md"
)

type parsimonyPolicy struct {
	Declaration, Prompt, Stages string
}

// Send only the reviewer table and its role text across the existing world
// pipe. The real project's commands, runners and release targets stay outside.
func sendParsimony(w io.Writer) error { return sendPolicy(w, "") }
func sendPolicy(w io.Writer, stages string) error {
	var source struct {
		Reviewers []map[string]any `toml:"reviewers"`
	}
	if _, err := toml.DecodeFile("../../../.orrery/project.toml", &source); err != nil {
		return err
	}
	source.Reviewers = slices.DeleteFunc(
		source.Reviewers,
		func(r map[string]any) bool { return r["name"] != parsimonyName },
	)
	if len(source.Reviewers) != 1 || source.Reviewers[0]["prompt_file"] != parsimonyFile ||
		source.Reviewers[0]["gate_output"] != true {
		return errors.New("expected the project's gate output reviewer")
	}
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(source); err != nil {
		return err
	}
	role, err := os.ReadFile("../../../" + parsimonyFile)
	if err != nil {
		return err
	}
	return json.NewEncoder(w).Encode(parsimonyPolicy{b.String(), string(role), stages})
}

func ordinaryParsimony() journeys.Scenario {
	d := newDelivery()
	d.files = project.ParsimonyFiles()
	d.propose = director.ProposeParsimony
	var policy parsimonyPolicy
	var mustNot []string
	configure := func() error {
		if err := json.NewDecoder(os.Stdin).Decode(&policy); err != nil {
			return err
		}
		const config = ".orrery/project.toml"
		entries, err := reviewers.ParseProject(config, []byte(policy.Declaration))
		if err != nil || len(entries) != 1 || len(entries[0].MustNot) != len(parsimonyReasons()) ||
			policy.Prompt == "" {
			return errors.New("missing project policy")
		}
		mustNot = entries[0].MustNot
		d.files[config] += "\n" + policy.Declaration
		d.files[parsimonyFile] = policy.Prompt
		return nil
	}
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		switch t.role {
		case "planner":
			if d.planned.Swap(true) {
				return "", errors.New("unexpected replan")
			}
			plan, err := workflow.GatePlan(
				"check_changed",
				kinds.GateChoice{
					Gate:   "check_changed",
					Run:    true,
					Reason: "The CLI and its example change together. Check the affected package alongside the whole module.",
				},
			)
			t.Structured = plan
			return string(plan), err
		case "implementer":
			text, err := d.standard(ctx, t)
			if err != nil {
				return "", err
			}
			head, err := findingGit(t, "rev-parse", "HEAD")
			if err != nil || !findingCommitID.MatchString(head) {
				return "", errors.New("missing task revision")
			}
			t.rec.Emit(
				journeys.Event{
					Kind:    journeys.Proof,
					Source:  "writer",
					Name:    "task-commit",
					Role:    t.role,
					Attempt: t.Attempt,
					Data:    []byte(head),
				},
			)
			return text, nil
		case parsimonyRole:
			if err := d.noPublication(ctx); err != nil {
				return "", err
			}
			raw, err := d.reviewParsimony(t, policy, mustNot)
			if err == nil {
				t.rec.Emit(
					journeys.Event{
						Kind:    journeys.Proof,
						Source:  "reviewer",
						Name:    "specialist-step",
						Role:    t.role,
						Attempt: t.Attempt,
						Data:    []byte(t.Caller),
					},
				)
			}
			t.Structured = raw
			return string(raw), err
		}
		return d.standard(ctx, t)
	}
	finish := d.finish
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		if err := finish(ctx, rec); err != nil {
			return err
		}
		return d.rt.observeReports(ctx, rec)
	}
	sc := d.scenario()
	sc.Name, sc.Smoke = parsimonyCase, false
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := configure(); err != nil {
			return err
		}
		return setup(ctx, rec)
	}
	sc.Required = append(
		slices.Concat(sc.Required, gateRequired(), policyRequired()),
		"specialist-gate-output",
		"specialist-decisions",
		"specialist-receipt",
		"gate-reports",
		"assessment-reads",
		"owner-conversation",
		"delivery-work",
		"verification-work",
	)
	verify := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		candidate, err := approvedCandidate(events)
		var base string
		if initial := d.initial.Load(); initial != nil {
			base = *initial
		}
		reviewed := err == nil && slices.ContainsFunc(events, func(e journeys.Event) bool {
			if e.Role != parsimonyRole || e.Kind != journeys.Prompt || e.Phase != "start" {
				return false
			}
			prompt := string(e.Data)
			m := findingReviewed.FindStringSubmatch(prompt)
			return len(m) == 3 && m[1] == base && m[2] == candidate && parsimonyOutput(prompt, base, candidate)
		})
		decisions := deliveryDecisions(
			events,
			"director",
			"planner",
			"implementer",
			parsimonyRole,
			"verifier",
			"director",
		)
		budget := ordinaryCommands(events)
		budget["implementer/git"]++ // Observe the task HEAD independently.
		budget["start/"+parsimonyRole], budget["prompt/"+parsimonyRole], budget[parsimonyRole+"/git"] = 1, 1, 5
		return append(slices.Concat(verify(events), gateChecks(events), policyChecks(events)),
			journeys.Check{Name: "specialist-gate-output", Pass: reviewed},
			journeys.Check{Name: "specialist-decisions", Pass: decisions},
			journeys.Check{Name: "specialist-receipt", Pass: reviewed && specialistCarried(events, candidate)},
			journeys.Check{Name: "gate-reports", Pass: parsimonyReports(events, base)},
			journeys.Check{Name: "owner-conversation", Pass: ordinaryConversation(events)},
			journeys.Check{Name: "assessment-reads", Pass: ordinaryAssessmentWork(events)},
			journeys.Check{Name: "verification-work", Pass: ordinaryProofWorkForGates(events, 4)},
			journeys.Check{Name: "delivery-work", Pass: withinDeliveryBudget(events, budget)})
	}
	return sc
}

// This participant only knows how to judge the one CLI edit. A new rule or a
// different diff needs a new judgment, never a generic affirmative response.
func parsimonyReasons() map[string]string {
	return map[string]string{
		"The change adds a test that uses a real wait or a real clock.":                       "Example calls main synchronously and reads no clock.",
		"The change adds a test that starts its own real resource where a shared one exists.": "Example exercises main in process with Go's stdout capture.",
		"The change adds a test in a package that unrelated changes will select.":             "Example lives beside TestGreeting in the CLI package selected by check_changed.",
		"The change adds a redundant or tautological test.":                                   "Removing Println from main breaks Example while TestGreeting still passes.",
		"The change adds an unjustified golden suite.":                                        "Example checks only the requested greeting line with Go's Output directive.",
		"The change adds a test that asserts wall-clock timing.":                              "Example asserts stdout only.",
		"The change adds a test that checks model output deterministically.":                  "main prints the Go greeting without calling a model.",
	}
}

func (d *delivery) reviewParsimony(t *turn, policy parsimonyPolicy, rules []string) ([]byte, error) {
	i := slices.Index(t.Args, "--agents")
	var defs map[string]struct{ Prompt string }
	if t.Harness != "claude" || t.Model != "claude-sonnet-5-6[1m]" || !findingHeldTo(t, gates.VerdictSchema) ||
		t.Policy.Agent != parsimonyRole || !slices.Equal(t.Policy.Tools, []string{"Read", "Bash", "StructuredOutput"}) ||
		i < 0 || i+1 >= len(t.Args) || json.Unmarshal([]byte(t.Args[i+1]), &defs) != nil || defs[parsimonyRole].Prompt != policy.Prompt {
		return nil, errors.New("missing project reviewer role")
	}
	base, commit, count, err := t.reviewRange()
	if err != nil || count != len(rules) || !parsimonyOutput(t.Prompt, base, commit) {
		return nil, errors.New("missing project gate evidence")
	}
	diff, err := t.run("git", "diff", "--name-only", "--no-renames", base, commit, "--")
	if err != nil || string(diff) != "greeting.go\ngreeting_test.go\n" {
		return nil, errors.New("unexpected CLI diff")
	}
	example := "\nfunc Example() {\n\tmain()\n\t// Output: hello\n}\n"
	reasons := parsimonyReasons()
	if d.prompt == director.CLIPrompt || d.prompt == director.QueuedPrompt {
		example = project.CLIExample
		reasons["The change adds a test that uses a real wait or a real clock."] = "The parser and bytes.Buffer run synchronously without a clock."
		reasons["The change adds a test that starts its own real resource where a shared one exists."] = "The flag parser writes into memory."
		reasons["The change adds a redundant or tautological test."] = "TestGreeting checks JSON only. Example protects the plain command."
	}
	for _, file := range []struct{ rev, path, want string }{
		{base, "greeting_test.go", d.files["greeting_test.go"]},
		{commit, "greeting_test.go", d.files["greeting_test.go"] + example},
		{commit, "main.go", d.files["main.go"]},
		{commit, "testdata/test-budget.json", "{}\n"},
	} {
		got, err := t.run("git", "show", file.rev+":"+file.path)
		if err != nil || string(got) != file.want {
			return nil, errors.New("unrecognized test, CLI or CPU budget")
		}
	}
	results := make([]map[string]string, count)
	for i, rule := range rules {
		if reasons[rule] == "" || !strings.Contains(t.Prompt, fmt.Sprintf("\n%d. must not: %s\n", i+1, rule)) {
			return nil, errors.New("unexpected review assertion")
		}
		results[i] = map[string]string{"result": "holds", "evidence": reasons[rule]}
	}
	return json.Marshal(map[string]any{
		"status": "done", "findings": []any{}, "observations": []any{}, "missing_evidence": []any{},
		"test_runner_requests": []any{}, "results": results,
	})
}

// Gate output is sent in separate stdout/stderr sections. A cost line or a
// test result in the base cannot discharge either candidate check.
var parsimonyCost = regexp.MustCompile(
	`(?m)^test-budget: cost \. [0-9]+\.[0-9]+\ntest-budget: \. [0-9]+ cpu-s, no baseline$`,
)

func parsimonyOutput(prompt, base, candidate string) bool {
	_, runs, ok := strings.Cut(prompt, "Gate output:")
	if !ok || base == candidate {
		return false
	}
	var matched []string
	for _, part := range strings.Split(runs, "\nstderr:") {
		label, stdout, found := strings.Cut(part, "\nstdout:\n")
		if !found {
			continue
		}
		if !parsimonyCost.MatchString(stdout) {
			return false
		}
		if strings.Contains(label, "\nbase run: scripts/check (plan baseline on controller, sample ") &&
			strings.HasSuffix(label, ", exit 1)") {
			if !strings.Contains(stdout, "\ntested "+base+" ./... exit 1\n") ||
				!strings.Contains(stdout, "--- FAIL: TestGreeting (") {
				return false
			}
			matched = append(matched, "base")
			continue
		}
		if !strings.Contains(stdout, "--- PASS: TestGreeting (") || !strings.Contains(stdout, "--- PASS: Example (") {
			return false
		}
		switch {
		case strings.HasSuffix(label, "\ncandidate run: scripts/check") && strings.Contains(stdout, "\ntested "+candidate+" ./... exit 0\n"):
			matched = append(matched, "whole")
		case strings.HasSuffix(label, "\ncandidate run: scripts/check changed") && strings.Contains(stdout, "\ntested "+candidate+" . exit 0\n") && strings.HasPrefix(stdout, "changed from "+base+"\n"):
			matched = append(matched, "changed")
		default:
			return false
		}
	}
	slices.Sort(matched)
	return slices.Equal(matched, []string{"base", "changed", "whole"})
}

func TestParsimonyProjectInputs(t *testing.T) {
	t.Parallel()
	if err := sendParsimony(io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestParsimonyRequiresBothGatesOnReviewedRevision(t *testing.T) {
	t.Parallel()
	base, candidate := strings.Repeat("a", 40), strings.Repeat("b", 40)
	const cost = "test-budget: cost . 0.001\ntest-budget: . 0 cpu-s, no baseline\n"
	const pass = "--- PASS: TestGreeting (0.00s)\n--- PASS: Example (0.00s)\n"
	output := strings.Join(reviewers.GateOutputSection([]reviewers.GateRun{
		{Label: "scripts/check", Stdout: pass + "tested " + candidate + " ./... exit 0\n" + cost},
		{
			Label:  "scripts/check changed",
			Stdout: "changed from " + base + "\n" + pass + "tested " + candidate + " . exit 0\n" + cost,
		},
	}, []reviewers.GateRun{
		{
			Label:  "scripts/check (plan baseline on controller, sample X, timestamp, exit 1)",
			Stdout: "--- FAIL: TestGreeting (0.00s)\ntested " + base + " ./... exit 1\n" + cost,
		},
	}), "\n")
	if !parsimonyOutput(output, base, candidate) {
		t.Fatal("rejected matching runs")
	}
	for from, to := range map[string]string{
		"base run: scripts/check": "base run: scripts/check changed",
		"plan baseline":           "unattributed",
		"--- PASS: Example":       "--- PASS: ExampleOther",
		"--- FAIL: TestGreeting":  "--- FAIL: TestGreetingOther",
	} {
		if parsimonyOutput(strings.Replace(output, from, to, 1), base, candidate) {
			t.Errorf("accepted substitution %q", to)
		}
	}
	for name, from := range map[string]string{
		"wrong base":       "tested " + base,
		"wrong candidate":  "tested " + candidate,
		"wrong comparison": "changed from " + base,
		"missing example":  "--- PASS: Example",
		"no cost":          cost,
		"swapped scope":    " . exit 0",
		"no changed run":   "candidate run: scripts/check changed",
	} {
		if parsimonyOutput(strings.Replace(output, from, "missing", 1), base, candidate) {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestParsimonyCreditRequiresAnExactReview(t *testing.T) {
	t.Parallel()
	candidate := strings.Repeat("c", 40)
	receipt := specialistReceipt{Name: parsimonyName, Step: "specialist", Revision: candidate, Verdict: "holds"}
	brief := ordinaryBrief{Candidate: candidate, EpicReviews: []specialistReceipt{receipt}}
	for _, name := range []string{"conformance", "performance", "security", "assurance", "release"} {
		brief.Duties = append(brief.Duties, ordinaryDuty{Name: name})
	}
	if !creditedSpecialist(brief, receipt.Step, candidate) {
		t.Fatal("missing valid credit")
	}
	for _, field := range []string{"step", "verdict", "name", "revision", "duty", "duplicate", "missing", "output"} {
		other := brief
		r := receipt
		switch field {
		case "step":
			r.Step = "other"
		case "verdict":
			r.Verdict = "gap"
		case "name":
			r.Name = "unrelated"
		case "revision":
			r.Revision = strings.Repeat("b", 40)
		case "duty":
			other.Duties = other.Duties[1:]
		case "duplicate":
			other.Duties = append(slices.Clone(brief.Duties), ordinaryDuty{Name: parsimonyName})
		case "output":
			other.GateOutput = json.RawMessage(`"unneeded"`)
		}
		other.EpicReviews = []specialistReceipt{r}
		if field == "missing" {
			other.EpicReviews = nil
		}
		if creditedSpecialist(other, receipt.Step, candidate) {
			t.Errorf("accepted %s", field)
		}
	}
}

type specialistReceipt struct {
	Name     string `json:"name"`
	Step     string `json:"step"`
	Revision string `json:"revision"`
	Verdict  string `json:"verdict"`
}

// Compare the verifier's actual prompt to the step id from the specialist's
// own peer and the candidate whose gate outputs the specialist inspected.
func specialistCarried(events []journeys.Event, candidate string) bool {
	var step string
	for _, e := range events {
		if e.Kind == journeys.Proof && e.Source == "reviewer" && e.Role == parsimonyRole &&
			e.Name == "specialist-step" {
			if step != "" {
				return false
			}
			step = string(e.Data)
		}
		if e.Role == "verifier" && e.Kind == journeys.Prompt && e.Phase == "start" &&
			ordinaryReviewPrompt(string(e.Data)) {
			p, err := parseOrdinaryReview(string(e.Data))
			return err == nil && creditedSpecialist(p.brief, step, candidate)
		}
	}
	return false
}

func creditedSpecialist(b ordinaryBrief, step, candidate string) bool {
	if step == "" || candidate == "" || b.Candidate != candidate || len(b.GateOutput) > 0 || len(b.EpicReviews) != 1 {
		return false
	}
	if b.EpicReviews[0] != (specialistReceipt{Name: parsimonyName, Step: step, Revision: candidate, Verdict: "holds"}) {
		return false
	}
	var names []string
	for _, d := range b.Duties {
		names = append(names, d.Name)
	}
	slices.Sort(names)
	return slices.Equal(names, []string{"assurance", "conformance", "performance", "release", "security"})
}
