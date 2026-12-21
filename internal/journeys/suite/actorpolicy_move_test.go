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
// the advanced destination and, when the controller's check of the merge passes, a fresh review of the merge. Each
// records its turn with observeParticipant. movePolicyChecks judges those facts under the names policyRequired gives,
// with the production expectations policyChecks applies to the writer and the verifier, and adds the integrator and
// the merged review. The controller, not a participant, checks the merge (movementGateChecks).

const moveIntegrator = "integrator"

// moveParticipants is the order in which the moving delivery's participants finish their turns.
func moveParticipants(broken bool) []string {
	roles := []string{"implementer", "verifier", moveIntegrator, "verifier"}
	if broken {
		return roles[:3]
	}
	return roles
}

// movePolicyChecks judges the participant facts of ordinaryMove's delivery. Exactly moveParticipants finish, in
// order, each in its own process and step, and every turn of a participant role has a fact. Each runs on its role's
// fixture model under its production launch policy and schema, the integrator interpret.OrdinaryIntegratorSchema with upkeep.
// The verifiers only read, and the review after the integrator may also list the paths the merge changed from the
// approved candidate. The integrator only finishes the clean merge (moveIntegrated), and its own process reports the
// merge commit. Every command succeeds. Each answers done with its structured return as its reply, the integrator
// also when the controller's check of the merge then fails. No participant's end wakes the Director. Every check fails
// when any fact does not decode.
func movePolicyChecks(events []journeys.Event, broken bool) []journeys.Check {
	return movePolicyFor(events, moveParticipants(broken))
}

func movePolicyFor(events []journeys.Event, roles []string) []journeys.Check {
	v := policyRead(events)
	merge := slices.IndexFunc(v.facts, func(f policyObserved) bool { return f.Role == moveIntegrator })
	return v.judged([]journeys.Check{
		{Name: "participant-roles", Pass: moveObserved(v, roles) && v.every(v.ran)},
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
				return moveIntegrated(commands) && moveReported(events, f, "merge-commit")
			case f.Role == "verifier" && merge >= 0 && i > merge:
				return policyRan(commands, func(c journeys.Event) bool {
					return verifierRead(c) || moveMergeRead(c)
				})
			}
			return policyTooled(commands, f.Role)
		})},
		{Name: "participant-return", Pass: v.every(func(f policyObserved) bool {
			// A blocked integrator can omit evidence for unresolved paths.
			// This Journey expects a completed merge on either gate outcome.
			return policyReturned(f) && (f.Role != moveIntegrator ||
				(slices.Contains(f.Keys, "evidence") && !slices.Contains(f.Keys, "unresolved")))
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

// moveIntegratorOffered reports whether raw is interpret.OrdinaryIntegratorSchema with the upkeep array production adds to a
// step with an epic.
func moveIntegratorOffered(raw json.RawMessage) bool {
	var offered, base map[string]any
	if json.Unmarshal(raw, &offered) != nil ||
		json.Unmarshal([]byte(interpret.OrdinaryIntegratorSchema), &base) != nil {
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

// moveIntegrated reports whether the release integrator's process ran exactly the four git commands that finish a
// clean merge (finishMerge), in order and in one worktree, each started and ended ok: the unmerged paths, the staged
// paths, the commit with its message, and the merge's id and parents. It runs no gate, test or other command.
func moveIntegrated(commands []journeys.Event) bool {
	want := [][]string{
		{"ls-files", "-u"},
		{"diff", "--cached", "--name-only", "HEAD", "--"},
		{"commit", "-q", "-m"},
		{"show", "-s", "--format=%H %P", "HEAD"},
	}
	var worktree string
	ran := map[string][][]string{}
	for _, c := range commands {
		argv := strings.Split(string(c.Data), "\x00")
		if c.Name != "git" || len(argv) < 4 || argv[0] != "git" || argv[1] != "-C" || argv[2] == "" ||
			worktree != "" && argv[2] != worktree || c.Phase == "end" && c.Outcome != "ok" {
			return false
		}
		worktree = argv[2]
		ran[c.Phase] = append(ran[c.Phase], argv[3:])
	}
	merged := func(got [][]string) bool {
		return slices.EqualFunc(got, want, func(g, w []string) bool {
			if w[0] == "commit" {
				return len(g) == len(w)+1 && slices.Equal(g[:len(w)], w) && g[len(w)] != ""
			}
			return slices.Equal(g, w)
		})
	}
	return len(ran) == 2 && merged(ran["start"]) && merged(ran["end"])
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
	// moveMergeTree is the worktree the integrator's assignment names.
	moveMergeTree = "/work/merge"
)

// moveFacts is one correct fact for each of moveParticipants.
func moveFacts(t *testing.T, broken bool) []participantFact {
	t.Helper()
	facts := policyFacts(t)
	writer, review := facts[0], facts[1]
	launch := *writer.Policy
	launch.Agent, launch.Schema = moveIntegrator, policyUpkeep(t, interpret.OrdinaryIntegratorSchema)
	integrator := participantFact{
		Role: moveIntegrator, Caller: moveIntegratorStep, Attempt: moveIntegration, Harness: "claude",
		Model: "fixture-integrator", Policy: &launch, Status: "done", Echoed: true,
		Keys: []string{
			"evidence", "gates", "other_changes", "resolutions", "reviews", "status",
		},
	}
	if broken {
		return []participantFact{writer, review, integrator}
	}
	merged := review
	merged.Caller, merged.Attempt = moveMergedStep, moveMergedReview
	return []participantFact{writer, review, integrator, merged}
}

// movePolicyCommand is one command a participant's process ran, as turn.command records it: the verifier and
// integrator keep its argv.
func movePolicyCommand(at journeys.Event, outcome string, argv ...string) []journeys.Event {
	start := at
	start.Kind, start.Name, start.Phase = journeys.Command, filepath.Base(argv[0]), "start"
	if at.Role == "verifier" || at.Role == moveIntegrator {
		start.Data = []byte(strings.Join(argv, "\x00"))
	}
	end := start
	end.Phase, end.Outcome = "end", outcome
	return []journeys.Event{start, end}
}

// moveTrace is the focused slice of a moving delivery the checks read: one Director wake, and for each participant
// its commands, the integrator's merge commit fact, its participant fact and its turn's end. The integrator's turn is
// the same whether or not the merge's check then fails.
func moveTrace(t *testing.T, broken bool) []journeys.Event {
	t.Helper()
	events := []journeys.Event{{
		Source: "peer", Kind: journeys.Prompt, Name: "turn", Phase: "start", Role: "director", Attempt: "process-10",
		Data: []byte(`<orrery-event kind="tell" id="epic:c1:tell:1">`),
	}}
	approved, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, f := range moveFacts(t, broken) {
		at := journeys.Event{Source: "peer", Role: f.Role, Attempt: f.Attempt}
		switch f.Role {
		case "implementer":
			events = slices.Concat(events, movePolicyCommand(at, "ok", "git", "rev-parse", "HEAD"),
				movePolicyCommand(at, "ok", "tee", "greeting.go"))
		case moveIntegrator:
			git := func(args ...string) []journeys.Event {
				return movePolicyCommand(at, "ok", append([]string{"git", "-C", moveMergeTree}, args...)...)
			}
			events = slices.Concat(events, git("ls-files", "-u"),
				git("diff", "--cached", "--name-only", "HEAD", "--"),
				git("commit", "-q", "-m", "Merge main"),
				git("show", "-s", "--format=%H %P", "HEAD"),
				movePolicyFact(at, "merge-commit", head))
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
	// merging matches the integrator's git command sub, at phase when it is not empty.
	merging := func(sub, phase string) func(journeys.Event) bool {
		return func(e journeys.Event) bool {
			return of(moveIntegration, journeys.Command, "git", phase)(e) &&
				strings.Contains(string(e.Data), "\x00"+sub+"\x00")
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
	mergedReview := journeys.Event{Source: "peer", Role: "verifier", Attempt: moveMergedReview}
	// ranToo is at's process also running argv, after its last command, ending as outcome.
	ranToo := func(at journeys.Event, outcome string, argv ...string) routeEdit {
		return func(t *testing.T, events []journeys.Event) []journeys.Event {
			t.Helper()
			last := -1
			for i, e := range events {
				if e.Attempt == at.Attempt && e.Kind == journeys.Command {
					last = i
				}
			}
			return slices.Insert(slices.Clone(events), last+1, movePolicyCommand(at, outcome, argv...)...)
		}
	}
	gate := []string{
		"env", "-C", moveMergeTree, "/bin/orrery", "command", "run", "--limit", "437", "--", "scripts/check",
	}
	unobserved := func(t *testing.T, events []journeys.Event) []journeys.Event {
		t.Helper()
		again := integration
		again.Attempt, again.Kind, again.Name, again.Phase, again.Outcome =
			"process-15", journeys.Prompt, "turn", "end", "ok"
		return append(slices.Clone(events), again)
	}
	commitData := func(edit func(string) string) routeEdit {
		return policyEdit(merging("commit", ""), func(e *journeys.Event) { e.Data = []byte(edit(string(e.Data))) })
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
		{"review after a failing merge check", roles, true, trace(false)},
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
			x.Policy.Schema = json.RawMessage(interpret.OrdinaryIntegratorSchema)
		})},
		{"integrator cannot block", schema, true, fact(moveIntegration, func(x *fx) {
			x.Policy.Schema = policyUpkeep(t, strings.Replace(interpret.OrdinaryIntegratorSchema,
				`["done", "blocked"]`, `["done"]`, 1))
		})},
		{"merged review may block", schema, false, fact(moveMergedReview, func(x *fx) {
			widened := strings.Replace(policyVerifierSchema, `["done"]`, `["done","blocked"]`, 1)
			x.Policy.Schema = json.RawMessage(widened)
		})},
		// The controller checks the merge. A gate, test or check the integrator starts itself is a departure,
		// passing or failing.
		{"integrator ran the merge gate", tools, false, ranToo(integration, "ok", gate...)},
		{"integrator's merge gate failed", tools, true, ranToo(integration, "failed", gate...)},
		{"integrator ran the gate directly", tools, false,
			ranToo(integration, "ok", "/bin/orrery", "command", "run", "--", "scripts/check")},
		{"integrator ran the check script", tools, true, ranToo(integration, "failed", "scripts/check")},
		{"integrator ran the tests", tools, true, ranToo(integration, "failed", "go", "test", "./...")},
		{"integrator ran another git command", tools, false,
			ranToo(integration, "ok", "git", "-C", moveMergeTree, "status")},
		{"integrator committed twice", tools, false,
			ranToo(integration, "ok", "git", "-C", moveMergeTree, "commit", "-q", "-m", "Merge main")},
		{"integrator ran another tool", tools, false, policyEdit(of(moveIntegration, journeys.Command, "git", ""),
			func(e *journeys.Event) { e.Name = "tee" })},
		{"integrator ran nothing", tools, false, policyDrop(func(e journeys.Event) bool {
			return e.Attempt == moveIntegration && e.Kind == journeys.Command
		})},
		{"unmerged paths unlisted", tools, false, policyDrop(merging("ls-files", ""))},
		{"merge parents unread", tools, true, policyDrop(merging("show", ""))},
		{"merge commit unfinished", tools, false, policyDrop(merging("commit", "end"))},
		{"unmerged paths listed after the commit", tools, false, then(policyDrop(merging("ls-files", "")),
			ranToo(integration, "ok", "git", "-C", moveMergeTree, "ls-files", "-u"))},
		{"unmerged paths list failed", tools, false, policyEdit(merging("ls-files", "end"),
			func(e *journeys.Event) { e.Outcome = "failed" })},
		{"merge commit failed", tools, true, policyEdit(merging("commit", "end"),
			func(e *journeys.Event) { e.Outcome = "failed" })},
		{"merge commit without a message", tools, false, commitData(func(argv string) string {
			return strings.TrimSuffix(argv, "\x00Merge main")
		})},
		{"merge commit amended", tools, false, commitData(func(argv string) string {
			return strings.Replace(argv, "\x00-q\x00", "\x00--amend\x00", 1)
		})},
		{"merge read in another worktree", tools, false, policyEdit(merging("show", ""), func(e *journeys.Event) {
			e.Data = []byte(strings.Replace(string(e.Data), moveMergeTree, "/work/other", 1))
		})},
		{"merge commit unreported", tools, true, policyDrop(func(e journeys.Event) bool {
			return e.Source == "observer" && e.Name == "merge-commit"
		})},
		{"merge commit reported by another process", tools, false, policyEdit(func(e journeys.Event) bool {
			return e.Source == "observer" && e.Name == "merge-commit"
		}, func(e *journeys.Event) { e.Attempt = moveFirstReview })},
		{"merged review ran the merge gate", tools, false, ranToo(mergedReview, "ok", gate...)},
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
		{"integrator blocked on a failing merge", returned, true, fact(moveIntegration, func(x *fx) {
			x.Status = "blocked"
		})},
		{"integrator blocked on a passing merge", returned, false, fact(moveIntegration, func(x *fx) {
			x.Status = "blocked"
		})},
		{"integrator invents commit", returned, true, fact(moveIntegration, func(x *fx) {
			x.Keys = append(slices.Clone(x.Keys), "commit")
		})},
		{"integrator evidence missing", returned, true, fact(moveIntegration, func(x *fx) {
			x.Keys = slices.DeleteFunc(slices.Clone(x.Keys), func(k string) bool { return k == "evidence" })
		})},
		{"done integrator reports unresolved paths", returned, true, fact(moveIntegration, func(x *fx) {
			x.Keys = append(slices.Clone(x.Keys), "unresolved")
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
