package suite

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// taskStages requires the verdict of every task stage from the question the
// controller actually asked. The baseline and the witness judge the agreed
// base. The task gate and the candidate judge the writer's one commit.
func taskStages(events []journeys.Event) bool {
	var questions []policyQuestion
	var outcomes []string
	var origin string
	paths := map[string]string{}
	for _, e := range events {
		if e.Source == "peer" && e.Kind == journeys.Prompt && e.Phase == "start" && e.Role == "verifier" &&
			ordinaryReviewPrompt(string(e.Data)) {
			p, err := parseOrdinaryReview(string(e.Data))
			if err != nil || origin != "" {
				return false
			}
			origin = p.brief.Origin
		}
		if e.Name != policyQuestionEvent {
			continue
		}
		var q policyQuestion
		// Every task judgment precedes the integrated review.
		if e.Source != "observer" || e.Role != "verifier" || origin != "" || json.Unmarshal(e.Data, &q) != nil {
			return false
		}
		if q.Path != "" {
			paths[q.Key] = q.Path
		}
		questions, outcomes = append(questions, q), append(outcomes, e.Outcome)
	}
	var got []string
	var solution string
	for i, q := range questions {
		stage := paths[q.Key]
		switch {
		case q.Ask == policyIdentify:
			stage = enginehost.TaskWitness
		case stage != "" || q.Key == "":
		case q.Phase == "red":
			stage = enginehost.TaskBaseline
		case q.Phase == "check" || q.Phase == "claim":
			stage = enginehost.TaskGate
		}
		switch stage {
		case enginehost.TaskBaseline, enginehost.TaskWitness:
			if q.Candidate != origin {
				return false
			}
		case enginehost.TaskGate, enginehost.TaskCandidate:
			if solution == "" {
				solution = q.Candidate
			}
			if q.Candidate == origin || q.Candidate != solution {
				return false
			}
		default:
			return false
		}
		got = append(got, stage+" "+outcomes[i])
	}
	want := policyStages()
	// The gate's two obligations may be judged in either order.
	if len(got) == len(want) {
		slices.Sort(got[1:3])
	}
	return origin != "" && slices.Equal(got, want)
}

func policyStages() []string {
	return []string{
		"task-baseline assess/accepted-claim/SUCCEEDED-FAILED",
		"task-gate assess/accepted-claim/SUCCEEDED-SUCCEEDED",
		"task-gate assess/greeting-test/SUCCEEDED-SUCCEEDED",
		"task-witness identify/accepted-claim",
		"task-witness apply/accepted-claim",
		"task-witness command/accepted-claim/FAILED-SUCCEEDED",
		"task-candidate apply/accepted-claim",
		"task-candidate command/accepted-claim/SUCCEEDED-SUCCEEDED",
	}
}

// stageRecipes counts what the project's reporter physically ran. The task
// baseline, witness and candidate each run the accepted claim. The task gate,
// release and fulfillment each run the claim and the named test.
func stageRecipes(events []journeys.Event) bool {
	var launches []gateLaunch
	if !gateRead(events, gateFactsEvent, &launches) {
		return false
	}
	runs := map[string]int{}
	for _, l := range gateEvery(launches, gateProofScript, gateRun) {
		runs[l.Recipe]++
	}
	return maps.Equal(runs, map[string]int{"claims": 6, "greeting": 3})
}

// withoutTaskQuestions leaves the release decisions the roster case judges.
// policyWork still counts every start and prompt removed here.
func withoutTaskQuestions(events []journeys.Event) []journeys.Event {
	task := map[string]bool{}
	for _, e := range events {
		if e.Source == "peer" && e.Kind == journeys.Prompt && e.Phase == "start" && e.Role == "verifier" &&
			!ordinaryReviewPrompt(string(e.Data)) {
			task[e.Attempt] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(events), func(e journeys.Event) bool {
		return e.Role == "verifier" && task[e.Attempt]
	})
}

func policyCounts() released.Counts {
	return released.Counts{Published: 1, Checked: 2, Discover: 46, Run: 9, Gates: 1}
}

// policyBudget is the ordinary delivery plus what each policy adds. The
// roster alone also launches the package gate on the task, because its floor
// reviews a checked commit. Here the bound task proof takes that launch's place.
func policyBudget(events []journeys.Event) map[string]int {
	b := ordinaryCommands(events)
	b["gate/gate-observation"], b["reviewer/ordinary-review"] = 1, 1
	b["gate/recipe-discovery"], b["gate/recipe-run"], b["gate/package-gate"] = 12, 4, 1
	// The default roster adds five independent reviewers.
	for _, role := range append(changeReviewers(), floorRole, releaseRole) {
		b["start/"+role], b["prompt/"+role], b[role+"/git"] = 1, 1, 5
	}
	// Task proof adds eight questions, five recipe runs and their discoveries.
	b["start/verifier"] += 8
	b["prompt/verifier"] += 8
	b["reviewer/assessment"], b["reviewer/claim"] = 5, 3
	b["gate/recipe-discovery"] += 26
	b["gate/recipe-run"] += 5
	b["verifier/git"] += 17
	b["verifier/orrery"] += 24
	// The accepted claim then retains one more output, which the release
	// reviewer and the Director each open, and the Requirement's added task
	// evidence no longer fits one of the Director's plan_get pages.
	b["verifier/orrery"]++
	b["director/orrery"] += 2
	return b
}

// policyWork compares every start, prompt, command, gate and proof launch.
func policyWork(events []journeys.Event, retry bool) bool {
	got := map[string]int{}
	for _, e := range events {
		if key := commissionKey(e); key != "" {
			got[key]++
		}
	}
	want := policyBudget(events)
	if retry {
		want["start/planner"]++
		want["prompt/planner"]++
		want["start/verifier"]++
		want["prompt/verifier"]++
		want["verifier/git"] += 3
		want["reviewer/identification"]++
	}
	return maps.Equal(got, want) && repairAttempts(events) && commissionAttribution(events)
}

func policyVerdict(t *testing.T, events []journeys.Event, name string) bool {
	t.Helper()
	cases, err := selectCases("case-"+policyCase, true)
	if err != nil || len(cases) != 1 || cases[0].Smoke || !slices.Contains(cases[0].Required, name) {
		t.Fatalf("select %s with %s: %v", policyCase, name, err)
	}
	return slices.ContainsFunc(cases[0].Verdict(events), func(c journeys.Check) bool {
		return c.Name == name && c.Pass
	})
}

// policyQuestions is the trace of a complete task followed by its release review.
func policyQuestions(t *testing.T) []journeys.Event {
	t.Helper()
	solution := strings.Repeat("b", 40)
	var events []journeys.Event
	ask := func(q policyQuestion, outcome string) {
		data, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, journeys.Event{
			Source: "observer", Kind: journeys.Proof, Name: policyQuestionEvent, Role: "verifier",
			Outcome: q.Ask + "/" + q.Obligation + outcome, Data: data,
		})
	}
	const claim, passed = "accepted-claim", "/SUCCEEDED-SUCCEEDED"
	ask(policyQuestion{policyAssess, "k1", "", "red", claim, "base"}, "/SUCCEEDED-FAILED")
	ask(policyQuestion{policyAssess, "k2", "", "check", "greeting-test", solution}, passed)
	ask(policyQuestion{policyAssess, "k2", "", "claim", claim, solution}, passed)
	ask(policyQuestion{policyIdentify, "", "", "red", claim, "base"}, "")
	ask(policyQuestion{policyApply, "k3", "", "red", claim, "base"}, "")
	ask(policyQuestion{policyCommand, "k3", "task-witness", "red", claim, "base"}, "/FAILED-SUCCEEDED")
	ask(policyQuestion{policyApply, "k4", "", "green", claim, solution}, "")
	ask(policyQuestion{policyCommand, "k4", "task-candidate", "green", claim, solution}, passed)
	return append(events, journeys.Event{
		Source: "peer", Kind: journeys.Prompt, Name: "turn", Role: "verifier", Phase: "start",
		Data: []byte(ordinaryTestPrompt(t, ordinaryTestBrief, ordinaryObligations()...)),
	})
}

func TestDeliveryPolicyTaskStages(t *testing.T) {
	t.Parallel()
	events := policyQuestions(t)
	if !policyVerdict(t, events, "task-stages") {
		t.Fatal("rejected a complete task")
	}
	for i := range events {
		if policyVerdict(t, slices.Delete(slices.Clone(events), i, i+1), "task-stages") {
			t.Errorf("accepted a task without event %d", i)
		}
		if policyVerdict(t, slices.Insert(slices.Clone(events), i, events[i]), "task-stages") {
			t.Errorf("accepted repeated event %d", i)
		}
	}
	change := func(i int, edit func(*policyQuestion)) []journeys.Event {
		out := slices.Clone(events)
		var q policyQuestion
		if err := json.Unmarshal(out[i].Data, &q); err != nil {
			t.Fatal(err)
		}
		edit(&q)
		out[i].Data = routeJSON(t, q)
		return out
	}
	for i := range len(events) - 1 {
		moved := change(i, func(q *policyQuestion) { q.Candidate = strings.Repeat("c", 40) })
		if policyVerdict(t, moved, "task-stages") {
			t.Errorf("accepted question %d about another revision", i)
		}
		failed := slices.Clone(events)
		failed[i].Outcome += "?"
		if policyVerdict(t, failed, "task-stages") {
			t.Errorf("accepted another outcome of question %d", i)
		}
	}
	if policyVerdict(t, change(5, func(q *policyQuestion) { q.Path = "task-candidate" }), "task-stages") ||
		policyVerdict(t, change(4, func(q *policyQuestion) { q.Key = "k9" }), "task-stages") {
		t.Error("accepted a witness from another stage")
	}
	late := append(slices.Clone(events[1:]), events[0])
	if policyVerdict(t, late, "task-stages") {
		t.Error("accepted a task judgment after the integrated review")
	}
}

func TestDeliveryPolicyWork(t *testing.T) {
	t.Parallel()
	// Attribute each launch as the live trace does. The budget alone decides the rest.
	var events []journeys.Event
	budget := policyBudget(nil)
	reviews := slices.Concat(
		[]string{"ordinary-review"},
		slices.Repeat([]string{"assessment"}, budget["reviewer/assessment"]),
		slices.Repeat([]string{"claim"}, budget["reviewer/claim"]),
	)
	for _, key := range slices.Sorted(maps.Keys(budget)) {
		role, ok := strings.CutPrefix(key, "start/")
		if !ok {
			continue
		}
		for n := range budget[key] {
			start := budgetExample(key)
			start.Attempt = role + strings.Repeat("+", n)
			prompts := 1
			if role == "director" {
				prompts = budget["prompt/director"]
			}
			events = append(events, start)
			for range prompts {
				prompt := budgetExample("prompt/" + role)
				prompt.Attempt = start.Attempt
				events = append(events, prompt)
			}
			if role == "verifier" {
				events = append(events, journeys.Event{Source: "reviewer", Name: reviews[n], Attempt: start.Attempt})
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(budget)) {
		kind, _, _ := strings.Cut(key, "/")
		if kind == "start" || kind == "prompt" || kind == "reviewer" {
			continue
		}
		for range budget[key] {
			e := budgetExample(key)
			if e.Source == "peer" {
				e.Attempt = e.Role
			}
			events = append(events, e)
		}
	}
	if !policyVerdict(t, events, "delivery-work") {
		t.Fatal("rejected the planned work")
	}
	tried := map[string]bool{}
	for i, e := range events {
		key := commissionKey(e)
		if tried[key] {
			continue
		}
		tried[key] = true
		if policyVerdict(t, slices.Delete(slices.Clone(events), i, i+1), "delivery-work") {
			t.Errorf("accepted missing %s", key)
		}
		if policyVerdict(t, append(slices.Clone(events), e), "delivery-work") {
			t.Errorf("accepted extra %s", key)
		}
	}
	if len(tried) != len(budget) {
		t.Fatalf("challenged %d kinds of work, want %d", len(tried), len(budget))
	}
	for _, e := range []journeys.Event{
		{Source: "owner", Kind: journeys.Intervention, Name: "ask"},
		{Source: "warden", Kind: journeys.Ruling, Name: "grant"},
		{Source: "owner", Kind: journeys.Recovery, Name: "retry"},
	} {
		if policyVerdict(t, append(slices.Clone(events), e), "delivery-work") {
			t.Errorf("accepted unplanned %s", e.Kind)
		}
	}
}

func TestDeliveryPolicyStageRecipes(t *testing.T) {
	t.Parallel()
	launches := func(claims, greeting int) []journeys.Event {
		var all []gateLaunch
		for recipe, n := range map[string]int{"claims": claims, "greeting": greeting} {
			for range n {
				all = append(all, gateLaunch{Script: gateProofScript, Action: gateRun, Recipe: recipe})
			}
		}
		return []journeys.Event{gateEvent(t, gateFactsEvent, all)}
	}
	if !policyVerdict(t, launches(6, 3), "stage-recipes") {
		t.Fatal("rejected one run per due obligation")
	}
	// The second pair is what the roster runs without task-stage proof.
	for _, n := range [][2]int{{5, 3}, {2, 2}, {7, 3}, {6, 2}, {6, 4}, {5, 4}} {
		if policyVerdict(t, launches(n[0], n[1]), "stage-recipes") {
			t.Errorf("accepted %d claim and %d named runs", n[0], n[1])
		}
	}
}

func TestDeliveryPolicyRetry(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-delivery-policy-retry", true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("missing full policy recovery: %v", err)
	}
	for _, name := range []string{"retry-decision", "go-test-invocations", "task-stages", "default-reviewers",
		"delivery-work", "release-credits", "publication"} {
		if !slices.Contains(cases[0].Required, name) {
			t.Errorf("missing retry check %s", name)
		}
	}
}

// Check the recovery separately from the normal roster sequence. Only the
// planner answering the recorded doubt is additional to that sequence.
func policyRecovery(events, release []journeys.Event) ([]journeys.Event, bool) {
	var retry string
	for _, e := range events {
		if e.Source == "peer" && e.Kind == journeys.Prompt && e.Phase == "start" && e.Role == "planner" &&
			strings.Contains(string(e.Data), witnessDoubt) {
			if retry != "" {
				return nil, false
			}
			retry = e.Attempt
		}
	}
	if retry == "" || !reportOrder(events, "identification", "policy-retry", "fresh-identification", "publication") {
		return nil, false
	}
	return slices.DeleteFunc(
		release,
		func(e journeys.Event) bool { return e.Role == "planner" && e.Attempt == retry },
	), true
}

func TestDeliveryPolicyRequiresDistinctRecovery(t *testing.T) {
	t.Parallel()
	events := []journeys.Event{
		{Source: "reviewer", Name: "identification", Outcome: "ambiguous"},
		{
			Source:  "peer",
			Kind:    journeys.Prompt,
			Phase:   "start",
			Role:    "planner",
			Attempt: "retry",
			Data:    []byte(witnessDoubt),
		},
		{Source: "observer", Role: "planner", Attempt: "retry", Name: "policy-retry"},
		{Source: "observer", Role: "verifier", Attempt: "next", Name: "fresh-identification"},
		{Source: "observer", Name: "publication"},
	}
	check := func(es []journeys.Event) bool {
		_, ok := policyRecovery(es, slices.Clone(es))
		return ok
	}
	if !check(events) {
		t.Fatal("missing recovery")
	}
	for i := range events {
		if check(slices.Delete(slices.Clone(events), i, i+1)) {
			t.Errorf("accepted missing event %d", i)
		}
	}
	events[2], events[3] = events[3], events[2]
	if check(events) {
		t.Error("accepted identification before retry")
	}
}
