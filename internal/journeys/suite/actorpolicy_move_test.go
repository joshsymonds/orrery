package suite

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/journeys"
)

// The moving delivery (ordinaryMove) runs the writer, the first release review, the release integrator that merges
// the advanced destination and, when the merged check passes, a fresh review of the merge. Each records its turn with
// observeParticipant. movePolicyChecks judges those facts under the names policyRequired gives, with the production
// expectations policyChecks applies to the writer and the verifier, and adds the integrator and the merged review.

const (
	moveIntegrator = "integrator"
	// moveCheckRunner names the command the integrator runs its mandatory check through: env -C <worktree>
	// /bin/orrery command run ... scripts/check. mergeGateCommand separately checks the full invocation.
	moveCheckRunner = "env"
)

// moveParticipants is the order in which the moving delivery's participants finish their turns.
func moveParticipants(broken bool) []string {
	roles := []string{"implementer", "verifier", moveIntegrator}
	if broken {
		return roles
	}
	return append(roles, "verifier")
}

// movePolicyChecks judges the participant facts of ordinaryMove's delivery. Exactly moveParticipants finish, in
// order, each in its own process and step, and every turn of a participant role has a fact. Each runs on its role's
// fixture model under its production launch policy and schema, the integrator interpret.IntegratorSchema with upkeep.
// The verifiers only read, and the review after the integrator may also list the paths the merge changed from the
// approved candidate. The integrator runs only git and its check runner, and must run the check. Every command
// succeeds except, when broken, the integrator's last: the check, which fails as its own process reported. Each
// answers done with its structured return as its reply, except the integrator, which answers blocked when broken. No
// participant's end wakes the Director. Every check fails when any fact does not decode.
func movePolicyChecks(events []journeys.Event, broken bool) []journeys.Check {
	v := policyRead(events)
	merge := slices.IndexFunc(v.facts, func(f policyObserved) bool { return f.Role == moveIntegrator })
	return v.judged([]journeys.Check{
		{Name: "participant-roles", Pass: moveObserved(v, moveParticipants(broken)) && v.every(v.ran)},
		{Name: "participant-route", Pass: v.every(policyRouted)},
		{Name: "participant-policy", Pass: v.every(policyPermitted)},
		{Name: "participant-schema", Pass: v.every(func(f policyObserved) bool {
			if f.Policy == nil {
				return false
			}
			if f.Role == moveIntegrator {
				return moveIntegratorOffered(f.Policy.Schema)
			}
			return policyOffered(f.Policy.Schema, f.Role)
		})},
		{Name: "participant-tools", Pass: v.everyAt(func(i int, f policyObserved) bool {
			commands := v.commands[policyKey(f.at)]
			switch {
			case f.Role == moveIntegrator:
				return moveIntegrated(commands, broken, func(name string) bool {
					return moveReported(events, f, name)
				})
			case f.Role == "verifier" && merge >= 0 && i > merge:
				return policyRan(commands, func(c journeys.Event) bool {
					return verifierRead(c) || moveMergeRead(c)
				})
			}
			return policyTooled(commands, f.Role)
		})},
		{Name: "participant-return", Pass: v.every(func(f policyObserved) bool {
			if f.Role == moveIntegrator && broken {
				return policyReturnedAs(f, "blocked")
			}
			return policyReturned(f)
		})},
		{Name: "participant-recipient", Pass: len(v.wakes) > 0 && v.every(v.unannounced)},
	})
}

// moveObserved reports whether the facts' roles are want in order, each fact from its own process and step, and
// whether every turn of a process whose role want names has a fact.
func moveObserved(v policyView, want []string) bool {
	roles := make([]string, 0, len(v.facts))
	attempts, steps, observed := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, f := range v.facts {
		roles = append(roles, f.Role)
		attempts[f.at.Attempt], steps[f.Caller], observed[policyKey(f.at)] = true, true, true
	}
	if !slices.Equal(roles, want) || len(attempts) != len(v.facts) || len(steps) != len(v.facts) {
		return false
	}
	for key := range v.ends {
		if role, _, _ := strings.Cut(key, "/"); slices.Contains(want, role) && !observed[key] {
			return false
		}
	}
	return true
}

// moveIntegratorOffered reports whether raw is interpret.IntegratorSchema with the upkeep array production adds to a
// step with an epic.
func moveIntegratorOffered(raw json.RawMessage) bool {
	var offered, base map[string]any
	if json.Unmarshal(raw, &offered) != nil || json.Unmarshal([]byte(interpret.IntegratorSchema), &base) != nil {
		return false
	}
	properties, ok := offered["properties"].(map[string]any)
	if !ok {
		return false
	}
	upkeep, ok := properties["upkeep"].(map[string]any)
	if !ok || upkeep["type"] != "array" {
		return false
	}
	delete(properties, "upkeep")
	return reflect.DeepEqual(offered, base)
}

// moveIntegrated reports whether the release integrator ran only git and its check runner, ran the check, and ended
// every command ok, except, when broken, its last: the check, which failed. reported tells whether the integrator's
// own process reported the merged check under a name: merge-checked, or merge-failed when broken.
func moveIntegrated(commands []journeys.Event, broken bool, reported func(string) bool) bool {
	var ended []journeys.Event
	for _, c := range commands {
		if c.Name != "git" && c.Name != moveCheckRunner {
			return false
		}
		if c.Phase == "end" {
			ended = append(ended, c)
		}
	}
	failed := slices.IndexFunc(ended, func(c journeys.Event) bool { return c.Outcome != "ok" })
	if !broken {
		checked := slices.ContainsFunc(ended, func(c journeys.Event) bool { return c.Name == moveCheckRunner })
		return checked && failed < 0 && reported("merge-checked")
	}
	last := len(ended) - 1
	return last >= 0 && failed == last && ended[last].Name == moveCheckRunner && ended[last].Outcome == "failed" &&
		reported("merge-failed")
}

// moveReported reports whether the process that carried f recorded the observer fact name (see moveFact).
func moveReported(events []journeys.Event, f policyObserved, name string) bool {
	return slices.ContainsFunc(events, func(e journeys.Event) bool {
		return e.Source == "observer" && e.Kind == journeys.Proof && e.Name == name && e.Outcome == "ok" &&
			e.Role == f.at.Role && e.Attempt == f.at.Attempt
	})
}

// moveMergeRead matches the one comparison the merged review adds to verifierRead: the paths between two full
// revisions, the approved candidate and the merge (reviewMerge).
func moveMergeRead(c journeys.Event) bool {
	argv := strings.Split(string(c.Data), "\x00")
	return c.Name == "git" && len(argv) == 6 && slices.Equal(argv[:3], []string{"git", "diff", "--name-only"}) &&
		findingCommitID.MatchString(argv[3]) && findingCommitID.MatchString(argv[4]) && argv[5] == "--"
}

const (
	moveIntegratorStep = "2123456789abcdef0123456789abcdef"
	moveMergedStep     = "edcba9876543210fedcba9876543210f"
	// The processes of policyFacts' verifier, the integrator and the merged review.
	moveFirstReview  = "process-12"
	moveIntegration  = "process-13"
	moveMergedReview = "process-14"
)

// moveFacts is one correct fact for each of moveParticipants.
func moveFacts(t *testing.T, broken bool) []participantFact {
	t.Helper()
	facts := policyFacts(t)
	writer, review := facts[0], facts[1]
	launch := *writer.Policy
	launch.Agent, launch.Schema = moveIntegrator, policyUpkeep(t, interpret.IntegratorSchema)
	integrator := participantFact{
		Role: moveIntegrator, Caller: moveIntegratorStep, Attempt: moveIntegration, Harness: "claude",
		Model: "fixture-integrator", Policy: &launch, Status: "done", Echoed: true,
		Keys: []string{
			"checks", "commit", "evidence", "gates", "other_changes", "resolutions", "reviews", "status", "unresolved",
		},
	}
	if broken {
		integrator.Status = "blocked"
		return []participantFact{writer, review, integrator}
	}
	merged := review
	merged.Caller, merged.Attempt = moveMergedStep, moveMergedReview
	return []participantFact{writer, review, integrator, merged}
}

// movePolicyCommand is one command a participant's process ran, as turn.command records it: the verifier and integrator keep
// its argv.
func movePolicyCommand(at journeys.Event, outcome string, argv ...string) []journeys.Event {
	start := at
	start.Kind, start.Name, start.Phase = journeys.Command, filepath.Base(argv[0]), "start"
	if at.Role == "verifier" {
		start.Data = []byte(strings.Join(argv, "\x00"))
	}
	end := start
	end.Phase, end.Outcome = "end", outcome
	return []journeys.Event{start, end}
}

// moveTrace is the focused slice of a moving delivery the checks read: one Director wake, and for each participant
// its commands, the integrator's merge facts, its participant fact and its turn's end.
func moveTrace(t *testing.T, broken bool) []journeys.Event {
	t.Helper()
	events := []journeys.Event{{
		Source: "peer", Kind: journeys.Prompt, Name: "turn", Phase: "start", Role: "director", Attempt: "process-10",
		Data: []byte(`<orrery-event kind="tell" id="epic:c1:tell:1">`),
	}}
	approved, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, f := range moveFacts(t, broken) {
		at := journeys.Event{Source: "peer", Role: f.Role, Attempt: f.Attempt}
		switch {
		case f.Role == "implementer":
			events = slices.Concat(events, movePolicyCommand(at, "ok", "git", "rev-parse", "HEAD"),
				movePolicyCommand(at, "ok", "tee", "greeting.go"))
		case f.Role == moveIntegrator:
			merged := movePolicyFact(at, "merge-commit", head)
			check, checked := "ok", movePolicyFact(at, "merge-checked", head)
			if broken {
				check, checked = "failed", movePolicyFact(at, "merge-failed", head)
			}
			events = slices.Concat(events, movePolicyCommand(at, "ok", "git", "ls-files", "-u"),
				movePolicyCommand(at, "ok", "git", "diff", "--cached", "--name-only", "HEAD", "--"),
				movePolicyCommand(at, "ok", "git", "commit", "-q", "-m", "Merge main"),
				movePolicyCommand(at, "ok", "git", "show", "-s", "--format=%H %P", "HEAD"), merged,
				movePolicyCommand(at, check, moveCheckRunner, "-C", "wt", "/bin/orrery", "command", "run", "--",
					"scripts/check"),
				checked)
		default:
			events = slices.Concat(events, movePolicyCommand(at, "ok", "/bin/orrery", "tool", "proof_get"),
				movePolicyCommand(at, "ok", "git", "show", approved+":hello.go"))
			if f.Attempt == moveMergedReview {
				events = append(events,
					movePolicyCommand(at, "ok", "git", "diff", "--name-only", approved, head, "--")...)
			}
		}
		fact, done := at, at
		fact.Kind, fact.Name, fact.Phase, fact.Data = journeys.Protocol, participantEvent, "end", routeJSON(t, f)
		fact.Harness, fact.Model = f.Harness, f.Model
		done.Kind, done.Name, done.Phase, done.Outcome = journeys.Prompt, "turn", "end", "ok"
		done.Harness, done.Model = f.Harness, f.Model
		events = append(events, fact, done)
	}
	return events
}

// movePolicyFact is the observer fact name that the integrator's process at records about the merge head, as
// moveFact records it.
func movePolicyFact(at journeys.Event, name, head string) []journeys.Event {
	return []journeys.Event{{
		Source: "observer", Kind: journeys.Proof, Name: name, Role: at.Role, Attempt: at.Attempt, Outcome: "ok",
		Data: []byte(head),
	}}
}

func TestMovePolicyChecksAcceptTheMovedParticipants(t *testing.T) {
	t.Parallel()
	for _, broken := range []bool{false, true} {
		if err := journeys.Verify(policyRequired(), movePolicyChecks(moveTrace(t, broken), broken)); err != nil {
			t.Errorf("broken %t: %v", broken, err)
		}
	}
}

func TestMovePolicyChecksRejectDepartures(t *testing.T) {
	t.Parallel()
	names := policyRequired()
	roles, route, settings, schema, tools, returned, recipient :=
		names[0], names[1], names[2], names[3], names[4], names[5], names[6]
	if slices.ContainsFunc(policyChecks(moveTrace(t, false)), func(c journeys.Check) bool {
		return c.Name == roles && c.Pass
	}) {
		t.Error("the ordinary participant checks accepted the integrator")
	}
	fact := func(attempt string, f func(*participantFact)) routeEdit {
		return editEvents(participantEvent, func(x *participantFact) {
			if x.Attempt == attempt {
				f(x)
			}
		})
	}
	of := func(attempt string, kind journeys.Kind, name, phase string) func(journeys.Event) bool {
		return func(e journeys.Event) bool {
			return e.Attempt == attempt && e.Kind == kind && e.Name == name && (phase == "" || e.Phase == phase)
		}
	}
	wake := func(step string) routeEdit {
		return policyEdit(func(e journeys.Event) bool { return e.Role == "director" }, func(e *journeys.Event) {
			e.Data = []byte(`<orrery-event kind="step_end" id="step:` + step + `">`)
		})
	}
	then := func(edits ...routeEdit) routeEdit {
		return func(t *testing.T, events []journeys.Event) []journeys.Event {
			t.Helper()
			for _, edit := range edits {
				events = edit(t, events)
			}
			return events
		}
	}
	trace := func(broken bool) routeEdit {
		return func(t *testing.T, _ []journeys.Event) []journeys.Event {
			t.Helper()
			return moveTrace(t, broken)
		}
	}
	integration := journeys.Event{Source: "peer", Role: moveIntegrator, Attempt: moveIntegration}
	unobserved := func(t *testing.T, events []journeys.Event) []journeys.Event {
		t.Helper()
		again := integration
		again.Attempt, again.Kind, again.Name, again.Phase, again.Outcome =
			"process-15", journeys.Prompt, "turn", "end", "ok"
		return append(slices.Clone(events), again)
	}
	checkThenGit := func(t *testing.T, events []journeys.Event) []journeys.Event {
		t.Helper()
		i := slices.IndexFunc(events, of(moveIntegration, journeys.Command, moveCheckRunner, "end"))
		return slices.Insert(slices.Clone(events), i+1, movePolicyCommand(integration, "ok", "git", "status")...)
	}
	type fx = participantFact
	for _, tc := range []struct {
		name, check string
		broken      bool
		edit        routeEdit
	}{
		{"integrator unobserved", roles, false,
			policyDrop(of(moveIntegration, journeys.Protocol, participantEvent, ""))},
		{"merged review unobserved", roles, false,
			policyDrop(of(moveMergedReview, journeys.Protocol, participantEvent, ""))},
		{"no fresh review of the merge", roles, false, trace(true)},
		{"review after a failed check", roles, true, trace(false)},
		{"participant turn unobserved", roles, false, unobserved},
		{"merged review by the first step", roles, false, fact(moveMergedReview, func(x *fx) {
			x.Caller = policyVerifierStep
		})},
		{"merged review in the first process", roles, false, then(
			policyEdit(func(e journeys.Event) bool { return e.Attempt == moveMergedReview },
				func(e *journeys.Event) { e.Attempt = moveFirstReview }),
			fact(moveMergedReview, func(x *fx) { x.Attempt = moveFirstReview }))},
		{"integrator turn failed", roles, true, policyEdit(of(moveIntegration, journeys.Prompt, "turn", "end"),
			func(e *journeys.Event) { e.Outcome = "failed" })},
		{"integrator in the Director's session", roles, false, fact(moveIntegration, func(x *fx) {
			x.Caller = sessionID
		})},
		{"integrator on the writer's model", route, false, fact(moveIntegration, func(x *fx) {
			x.Model = "fixture-implementer"
		})},
		{"merged review on another harness", route, false, fact(moveMergedReview, func(x *fx) { x.Harness = "codex" })},
		{"integrator as the writer", settings, true, fact(moveIntegration, func(x *fx) {
			x.Policy.Agent = "implementer"
		})},
		{"integrator shell denied", settings, false, fact(moveIntegration, func(x *fx) {
			x.Policy.Disallowed, x.Policy.ShellTool = []string{"Bash"}, false
		})},
		{"merged review resumed", settings, false, fact(moveMergedReview, func(x *fx) { x.Policy.Resumed = true })},
		{"integrator offered the writer's schema", schema, false, fact(moveIntegration, func(x *fx) {
			x.Policy.Schema = policyUpkeep(t, build.ImplementerSchema)
		})},
		{"integrator offered no upkeep", schema, true, fact(moveIntegration, func(x *fx) {
			x.Policy.Schema = json.RawMessage(interpret.IntegratorSchema)
		})},
		{"integrator cannot block", schema, true, fact(moveIntegration, func(x *fx) {
			x.Policy.Schema = policyUpkeep(t, strings.Replace(interpret.IntegratorSchema,
				`["done", "blocked"]`, `["done"]`, 1))
		})},
		{"merged review may block", schema, false, fact(moveMergedReview, func(x *fx) {
			widened := strings.Replace(policyVerifierSchema, `["done"]`, `["done","blocked"]`, 1)
			x.Policy.Schema = json.RawMessage(widened)
		})},
		{"merged check failed", tools, false, policyEdit(of(moveIntegration, journeys.Command, moveCheckRunner, "end"),
			func(e *journeys.Event) { e.Outcome = "failed" })},
		{"merged check skipped", tools, false,
			policyDrop(of(moveIntegration, journeys.Command, moveCheckRunner, ""))},
		{"merged check unreported", tools, false, policyDrop(func(e journeys.Event) bool {
			return e.Source == "observer" && e.Name == "merge-checked"
		})},
		{"failing check passed", tools, true, policyEdit(of(moveIntegration, journeys.Command, moveCheckRunner, "end"),
			func(e *journeys.Event) { e.Outcome = "ok" })},
		{"merge commit failed", tools, true, policyEdit(of(moveIntegration, journeys.Command, "git", "end"),
			func(e *journeys.Event) { e.Outcome = "failed" })},
		{"command after the failed check", tools, true, checkThenGit},
		{"check failure reported by another process", tools, true, policyEdit(func(e journeys.Event) bool {
			return e.Source == "observer" && e.Name == "merge-failed"
		}, func(e *journeys.Event) { e.Attempt = moveFirstReview })},
		{"integrator ran another tool", tools, false, policyEdit(of(moveIntegration, journeys.Command, "git", ""),
			func(e *journeys.Event) { e.Name = "tee" })},
		{"integrator ran nothing", tools, false, policyDrop(func(e journeys.Event) bool {
			return e.Attempt == moveIntegration && e.Kind == journeys.Command
		})},
		{"merged review writes", tools, false, policyEdit(of(moveMergedReview, journeys.Command, "git", ""),
			func(e *journeys.Event) { e.Data = []byte("git\x00commit\x00-m\x00wrong") })},
		{"merged comparison redirected", tools, false, policyEdit(of(moveMergedReview, journeys.Command, "git", ""),
			func(e *journeys.Event) {
				e.Data = []byte("git\x00diff\x00--name-only\x00--output=hello.go\x00" + strings.Repeat("b", 40) +
					"\x00--")
			})},
		{"first review compares the merge", tools, false, policyEdit(of(moveFirstReview, journeys.Command, "git", ""),
			func(e *journeys.Event) {
				e.Data = []byte("git\x00diff\x00--name-only\x00" + strings.Repeat("a", 40) + "\x00" +
					strings.Repeat("b", 40) + "\x00--")
			})},
		{"integrator done after a failed check", returned, true, fact(moveIntegration, func(x *fx) {
			x.Status = "done"
		})},
		{"integrator blocked on a passing merge", returned, false, fact(moveIntegration, func(x *fx) {
			x.Status = "blocked"
		})},
		{"integrator evidence missing", returned, true, fact(moveIntegration, func(x *fx) {
			x.Keys = slices.DeleteFunc(slices.Clone(x.Keys), func(k string) bool { return k == "evidence" })
		})},
		{"integrator reply differs", returned, false, fact(moveIntegration, func(x *fx) { x.Echoed = false })},
		{"merged review blocked", returned, false, fact(moveMergedReview, func(x *fx) { x.Status = "blocked" })},
		{"integrator woke Director", recipient, true, wake(moveIntegratorStep)},
		{"merged review woke Director", recipient, false, wake(moveMergedStep)},
	} {
		checks := movePolicyChecks(tc.edit(t, moveTrace(t, tc.broken)), tc.broken)
		if !slices.ContainsFunc(checks, func(c journeys.Check) bool { return c.Name == tc.check && !c.Pass }) {
			t.Errorf("%s: %s not rejected", tc.name, tc.check)
		}
	}
	for _, broken := range []bool{false, true} {
		undecodable := policyEdit(func(e journeys.Event) bool { return e.Name == participantEvent },
			func(e *journeys.Event) { e.Data = []byte("{") })
		checks := movePolicyChecks(undecodable(t, moveTrace(t, broken)), broken)
		if len(checks) != len(names) || slices.ContainsFunc(checks, func(c journeys.Check) bool { return c.Pass }) {
			t.Errorf("broken %t: undecodable fact accepted: %+v", broken, checks)
		}
	}
}
