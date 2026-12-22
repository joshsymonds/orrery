package suite

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// upstreamPolicy judges the participants of a take of main. Only a conflict
// starts an integrator, between the writer and the review.
func upstreamPolicy(events []journeys.Event, conflict bool) []journeys.Check {
	roles := []string{"implementer", "verifier"}
	if conflict {
		roles = []string{"implementer", moveIntegrator, "verifier"}
	}
	v := policyRead(events)
	// An integrator that ended a turn without a fact is still a participant.
	uninvited := !conflict && slices.ContainsFunc(events, func(e journeys.Event) bool {
		return e.Source == "peer" && e.Role == moveIntegrator
	})
	checks := movePolicyFor(events, roles)
	for i := range checks {
		c := &checks[i]
		switch c.Name {
		case "participant-roles":
			c.Pass = c.Pass && !uninvited
		case "participant-schema":
			c.Pass = v.every(func(f policyObserved) bool {
				if f.Policy == nil {
					return false
				}
				if f.Role == moveIntegrator {
					return policyExtends(f.Policy.Schema, interpret.TaskIntegratorSchema)
				}
				return policyOffered(f.Policy.Schema, f.Role)
			})
		case "participant-tools":
			c.Pass = v.every(func(f policyObserved) bool {
				commands := v.commands[policyKey(f.at)]
				switch f.Role {
				case moveIntegrator:
					return upstreamIntegrated(commands, movedHead(events, upstreamWritten)) &&
						moveReported(events, f, upstreamResolution)
				case "verifier":
					// The reviewer may also list the paths changed from the moved destination.
					return policyRan(commands, func(e journeys.Event) bool {
						return verifierRead(e) || moveMergeRead(e)
					})
				}
				return policyTooled(commands, f.Role)
			})
		case "participant-return":
			c.Pass = v.every(policyReturned)
		}
	}
	return v.judged(checks)
}

// upstreamIntegrated holds when the resolver only read the three sides of the
// conflict, wrote that file and committed its merge of written, in one worktree.
func upstreamIntegrated(commands []journeys.Event, written string) bool {
	const file = workflow.GreetingFile
	first := slices.IndexFunc(commands, func(e journeys.Event) bool { return e.Name == "git" })
	if first < 0 || written == "" {
		return false
	}
	argv := strings.Split(string(commands[first].Data), "\x00")
	if len(argv) < 3 || argv[1] != "-C" || !filepath.IsAbs(argv[2]) {
		return false
	}
	dir := argv[2]
	var want []string
	for _, args := range [][]string{
		{"git", "-C", dir, "show", ":1:" + file},
		{"git", "-C", dir, "show", ":2:" + file},
		{"git", "-C", dir, "show", ":3:" + file},
		{"tee", "--", filepath.Join(dir, file)},
		{"git", "-C", dir, "add", "--", file},
		{"git", "-C", dir, "commit", "--quiet", "--message", "Merge T1 " + written},
		{"git", "-C", dir, "rev-parse", "HEAD"},
		{"git", "-C", dir, "show", "HEAD:" + file},
	} {
		command := strings.Join(args, "\x00")
		want = append(want, "start "+command, "end "+command)
	}
	got := make([]string, 0, len(commands))
	for _, e := range commands {
		if e.Phase == "end" && e.Outcome != "ok" {
			return false
		}
		got = append(got, e.Phase+" "+string(e.Data))
	}
	return slices.Equal(got, want)
}

// upstreamParticipants is one correct writer, the resolver of its conflict
// when there is one, and the review of their integration.
func upstreamParticipants(t *testing.T, conflict bool) []journeys.Event {
	t.Helper()
	events := upstreamTrace()
	written := movedHead(events, upstreamWritten)
	facts := policyFacts(t)
	writer, review := facts[0], facts[1]
	launch := *writer.Policy
	launch.Agent, launch.Schema = moveIntegrator, policyUpkeep(t, interpret.TaskIntegratorSchema)
	resolver := participantFact{
		Role: moveIntegrator, Caller: moveIntegratorStep, Attempt: moveIntegration, Harness: "claude",
		Model: "fixture-integrator", Policy: &launch, Status: "done", Echoed: true,
		Keys: []string{"explanation", "status"},
	}
	turns := []participantFact{writer, review}
	if conflict {
		turns = []participantFact{writer, resolver, review}
	}
	events = append(events, journeys.Event{
		Source: "peer", Kind: journeys.Prompt, Name: "turn", Phase: "start", Role: "director", Attempt: "process-10",
		Data: []byte(`<orrery-event kind="tell" id="epic:c1:tell:1">`),
	})
	for _, f := range turns {
		at := journeys.Event{Source: "peer", Role: f.Role, Attempt: f.Attempt}
		run := func(argv ...string) { events = append(events, movePolicyCommand(at, "ok", argv...)...) }
		switch f.Role {
		case "implementer":
			run("git", "rev-parse", "HEAD")
		case moveIntegrator:
			git := func(args ...string) { run(append([]string{"git", "-C", moveMergeTree}, args...)...) }
			for _, stage := range []string{":1:", ":2:", ":3:"} {
				git("show", stage+workflow.GreetingFile)
			}
			run("tee", "--", moveMergeTree+"/"+workflow.GreetingFile)
			git("add", "--", workflow.GreetingFile)
			git("commit", "--quiet", "--message", "Merge T1 "+written)
			git("rev-parse", "HEAD")
			git("show", "HEAD:"+workflow.GreetingFile)
			events = append(events, movePolicyFact(at, upstreamResolution, wakeCandidate)...)
		default:
			run("/bin/orrery", "tool", "proof_get")
			run("git", "diff", "--name-only", wakeNeighbor, wakeCandidate, "--")
		}
		fact, done := at, at
		fact.Kind, fact.Name, fact.Phase, fact.Data = journeys.Protocol, participantEvent, "end", routeJSON(t, f)
		fact.Harness, fact.Model = f.Harness, f.Model
		done.Kind, done.Name, done.Phase, done.Outcome = journeys.Prompt, "turn", "end", "ok"
		events = append(events, fact, done)
	}
	return events
}

func TestUpstreamPolicyAcceptsEachOutcome(t *testing.T) {
	t.Parallel()
	for _, conflict := range []bool{false, true} {
		if err := journeys.Verify(
			policyRequired(), upstreamPolicy(upstreamParticipants(t, conflict), conflict),
		); err != nil {
			t.Errorf("conflict %t: %v", conflict, err)
		}
	}
}

func TestUpstreamPolicyRejectsDepartures(t *testing.T) {
	t.Parallel()
	resolver := func(f func(*participantFact)) routeEdit {
		return editEvents(participantEvent, func(x *participantFact) {
			if x.Role == moveIntegrator {
				f(x)
			}
		})
	}
	ran := func(old, replaced string) routeEdit {
		return policyEdit(func(e journeys.Event) bool {
			return e.Role == moveIntegrator && e.Kind == journeys.Command
		}, func(e *journeys.Event) { e.Data = []byte(strings.Replace(string(e.Data), old, replaced, 1)) })
	}
	names := policyRequired()
	roles, route, settings, schema, tools, returned :=
		names[0], names[1], names[2], names[3], names[4], names[5]
	type fx = participantFact
	for _, tc := range []struct {
		name, check string
		edit        routeEdit
	}{
		{"resolver unobserved", roles, policyDrop(func(e journeys.Event) bool {
			return e.Role == moveIntegrator && e.Name == participantEvent
		})},
		{"resolver on the writer's model", route, resolver(func(x *fx) { x.Model = "fixture-implementer" })},
		{"resolver as the writer", settings, resolver(func(x *fx) { x.Policy.Agent = "implementer" })},
		{"release integrator's schema", schema, resolver(func(x *fx) {
			x.Policy.Schema = policyUpkeep(t, interpret.OrdinaryIntegratorSchema)
		})},
		{"take main schema", schema, resolver(func(x *fx) {
			x.Policy.Schema = policyUpkeep(t, interpret.TakeMainSchema)
		})},
		{"no upkeep", schema, resolver(func(x *fx) {
			x.Policy.Schema = json.RawMessage(interpret.TaskIntegratorSchema)
		})},
		{"clash", returned, resolver(func(x *fx) { x.Status = "clash" })},
		{"unexplained", returned, resolver(func(x *fx) { x.Keys = []string{"status"} })},
		{"unoffered commit", returned, resolver(func(x *fx) { x.Keys = append(x.Keys, "commit") })},
		{"resolver ran nothing", tools, policyDrop(func(e journeys.Event) bool {
			return e.Role == moveIntegrator && e.Kind == journeys.Command
		})},
		{"merged another commit", tools, ran("Merge T1 "+strings.Repeat("e", 40), "Merge T1 "+wakeCandidate)},
		{"left the conflict unread", tools, ran(":3:", ":2:")},
		{"wrote another path", tools, ran("tee\x00--\x00"+moveMergeTree, "tee\x00--\x00/work/repo")},
		{"command failed", tools, policyEdit(func(e journeys.Event) bool {
			return e.Role == moveIntegrator && e.Name == "tee" && e.Phase == "end"
		}, func(e *journeys.Event) { e.Outcome = "failed" })},
		{"resolution unreported", tools, policyDrop(jointNamed(upstreamResolution))},
	} {
		checks := upstreamPolicy(tc.edit(t, upstreamParticipants(t, true)), true)
		if !slices.ContainsFunc(checks, func(c journeys.Check) bool { return c.Name == tc.check && !c.Pass }) {
			t.Errorf("%s: %s not rejected", tc.name, tc.check)
		}
	}
	unobserved := policyDrop(func(e journeys.Event) bool {
		return e.Role == moveIntegrator && e.Name == participantEvent
	})(t, upstreamParticipants(t, true))
	for name, events := range map[string][]journeys.Event{
		"resolver without a conflict":            upstreamParticipants(t, true),
		"unobserved resolver without a conflict": unobserved,
	} {
		checks := upstreamPolicy(events, false)
		if !slices.ContainsFunc(checks, func(c journeys.Check) bool { return c.Name == roles && !c.Pass }) {
			t.Errorf("accepted %s", name)
		}
	}
	missing := upstreamPolicy(upstreamParticipants(t, false), true)
	if !slices.ContainsFunc(missing, func(c journeys.Check) bool { return c.Name == roles && !c.Pass }) {
		t.Error("accepted a conflict without its resolver")
	}
}

func TestUpstreamAdmissionRequiresEachGrant(t *testing.T) {
	t.Parallel()
	four := func(captures []gateSize) []gateSize { return append(captures, captures[0]) }
	if !upstreamAdmission(gateFactEvents(t, gateEdit{captures: four})) {
		t.Fatal("rejected four admitted captures")
	}
	for name, change := range map[string]func([]gateSize) []gateSize{
		"missing":    func(s []gateSize) []gateSize { return s[:3] },
		"ungranted":  func(s []gateSize) []gateSize { s[1].Granted = false; return s },
		"ruled":      func(s []gateSize) []gateSize { s[2].Ruled = true; return s },
		"wrong kind": func(s []gateSize) []gateSize { s[3].Kind = string(grants.KindCapture); return s },
	} {
		if upstreamAdmission(gateFactEvents(t, gateEdit{captures: func(s []gateSize) []gateSize {
			return change(four(s))
		}})) {
			t.Errorf("accepted %s capture", name)
		}
	}
}
