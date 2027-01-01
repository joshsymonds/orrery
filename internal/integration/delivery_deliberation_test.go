package integration_test

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/vada/internal/waittest"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// Scripted peers exercise handoffs and authority. Their judgments are fixture data.
func TestConversationDeliberation(t *testing.T) {
	deliberate(t, "", false)
}

func TestDraftDefaultPlacement(t *testing.T) {
	deliberate(t, "destination", true)
}

func TestDraftWorkspaceRecovery(t *testing.T) {
	deliberate(t, testHost, false)
}

func TestDraftDefaultReconnect(t *testing.T) {
	deliberate(t, "destination", false)
}

func deliberate(t *testing.T, selected string, remoteDirector bool) {
	t.Helper()
	fleet := selected != ""
	p := newDeliveryProject(t)
	stepReadoptWrite(
		t,
		filepath.Join(p.root, "config", "vada", "role-definitions.toml"),
		"[astra-high]\nharness = \"claude\"\n",
	)
	stepReadoptWrite(t, filepath.Join(p.repo, "README.md"), "Installation is per host.\n")
	p.git(t, "add", "README.md")
	p.git(t, "commit", "-qm", "Describe installation")
	p.base = p.git(t, "rev-parse", "HEAD")
	startDaemon := func() *vadaProcess { return p.startVadad(t, true) }
	var addr, secret string
	if fleet {
		if selected == "destination" {
			secret = p.destinationWithDefault(t, selected)
		} else {
			secret = p.destination(t)
		}
		startDaemon, addr = portableController(t, p, secret)
	}
	daemon := startDaemon()
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	const request = "I want to go to bed and wake up to a deployed list command."
	const fact = "Installation is per host."
	permission := "Steelman the draft, no implementation."
	if !fleet {
		permission = "Steelman the draft and start work on the revised Design."
	}
	const extra = "operator primes each release"
	const positive = "Sleep through two successful releases"
	const negative = "Every release needs manual operator preparation"
	const reuse = "check covers empty and populated output. After two unattended releases, check the installed ./list 3 in that same launch."
	dir := p.repo
	if fleet {
		// The controller can read this checkout, but its node admits only p.root.
		checkout := t.TempDir()
		p.git(t, "clone", "--quiet", "--no-local", p.repo, checkout)
		p.repo = checkout
		t.Logf("controller %s node root %s, checkout %s, initial host %s", testHost, p.root, p.repo, selected)
	}
	var d *deliveryPeer
	switch {
	case remoteDirector:
		node := portableNode(t, p, addr, secret)
		t.Cleanup(func() { wantExit(t, node.stop(t), 0) })
		waittest.Until(t, node.done, "destination ready", func() bool {
			for _, r := range p.hostReports(t) {
				if r.Host == "destination" {
					return true
				}
			}
			return false
		})
		d = p.startedConversation(t, p.start(t, dir, request))
		out := p.vada(t, "session", "inspect", d.Session)
		wantExit(t, out, 0)
		var place v1.Placement
		if err := protojson.Unmarshal(
			[]byte(out.stdout),
			&place,
		); err != nil || place.GetActual().GetHost() != "destination" || place.GetActual().GetDir() != d.Cwd ||
			place.PlacementReason != "hosts.toml default" {
			t.Fatalf("default Director in %q: %s %v", d.Cwd, out.stdout, err)
		}
	case fleet:
		// An existing conversation stays on A when B is offline.
		out := p.vada(t, "session", "start", "--host", testHost, dir, request)
		wantExit(t, out, 0)
		d = p.startedConversation(t, strings.TrimSpace(out.stdout))
	default:
		d = p.conversation(t, request)
	}
	draft := p.proposal("list", "DRAFT", request)
	draft["intent"] = "Director proposal: " + extra
	if got := submitDesigns(t, d, draft); strings.Contains(got, "refusal") {
		t.Fatal(got)
	}
	say := func(words string) {
		t.Helper()
		wantExit(t, p.vada(t, "session", "say", d.Session, words), 0)
		if got := d.run(t, fields{"notice": true}, true); !strings.Contains(got, words) {
			t.Fatal(got)
		}
	}
	say(permission)
	review := fields{
		"operationId":      "challenge",
		"designId":         "list",
		"expectedDraft":    "record-list",
		"decision":         "DESIGN_DECISION_DRAFT",
		"ownerInstruction": permission,
		"review":           fields{"ownerWords": []string{extra}},
	}
	if got := submitDesigns(t, d, review); !strings.Contains(got, "refusal") {
		t.Fatal("Director intent passed as owner words", got)
	}
	review["review"] = fields{
		"ownerWords":   []string{request},
		"projectFacts": []fields{{"path": "README.md", "quote": fact}},
	}
	receipt := d.run(t, fields{"mcp": "delivery_submit", "input": fields{"designs": []fields{review}}}, true)
	if strings.Contains(receipt, "refusal") {
		t.Fatal(receipt)
	}
	if remoteDirector {
		p.runningDiscovery(t, "hosts.toml default")
	} else if fleet {
		p.recoverDiscovery(t, addr, secret, selected)
		if selected == "destination" {
			return
		}
	}
	// All six must be dispatched before a single handoff.
	peers := map[string]*deliveryPeer{}
	launches := map[string]struct{ dir, head string }{}
	witness := func(r *deliveryPeer) *deliveryPeer {
		t.Helper()
		if fleet {
			head := r.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true)
			launches[r.Session] = struct{ dir, head string }{r.Cwd, head}
		}
		return r
	}
	for range 6 {
		r := witness(p.next(t, "Reviewer", "discovery"))
		r.generation = 0
		for _, scope := range []string{"steelman", "rigidity", "security", "performance", "test parsimony", "independent acceptance"} {
			if strings.Contains(r.Prompt, "Independent read-only "+scope) {
				peers[scope] = r
			}
		}
		if !strings.Contains(r.Prompt, fact) || !strings.Contains(r.Prompt, request) ||
			!strings.Contains(r.Prompt, p.base) ||
			strings.Contains(r.Prompt, permission) {
			t.Fatal(r.Prompt)
		}
	}
	if len(peers) != 6 {
		t.Fatal(peers)
	}
	read := func(peer *deliveryPeer, part, id string, pass bool) string {
		t.Helper()
		return peer.run(
			t,
			fields{"tool": "delivery_inspect", "input": fields{"designId": "list", "part": part, "id": id}},
			pass,
		)
	}
	for scope, r := range peers {
		if strings.Contains(r.Prompt, extra) == (scope == "independent acceptance") {
			t.Fatal(scope, r.Prompt)
		}
	}
	a := peers["independent acceptance"]
	// Exercise the CLI denial matrix once. On each remote route, contrast
	// access to the same source from the two Discovery scopes.
	read(a, "source", "check", false)
	if !fleet {
		for _, part := range []string{"search", "agreement", "history", "work", "deliberation", "findings"} {
			read(a, part, "check", false)
		}
	}
	test := peers["test parsimony"]
	if got := read(test, "source", "check", true); !strings.Contains(got, "./list 3") {
		t.Fatal(got)
	}
	test.run(t, test.action("no", "capture", fields{"argv": []string{"./check"}}), false)
	packet := test.action("fixture", "finding", fields{"text": reuse})
	delete(packet, "tool")
	packet["mcp"] = "delivery_act"
	test.run(t, packet, true)
	peers["rigidity"].act(t, "prep", "finding", fields{"text": negative})
	a.act(t, "sleep", "finding", fields{"text": positive})
	wantExit(t, daemon.stop(t), 0)
	daemon = startDaemon()
	if got := submitDesigns(t, d, review); got != receipt {
		t.Fatal(got)
	}
	for scope, r := range peers {
		if scope == "steelman" {
			r.send(t, fields{"die": true})
			continue
		}
		if scope == "performance" {
			r.finish(t, "blocked", "No load history")
			continue
		}
		r.finish(t, "done", "No other concerns")
	}
	wait := func() string {
		t.Helper()
		return d.run(
			t,
			fields{
				"tool":  "delivery_inspect",
				"input": fields{"designId": "list", "part": "deliberation", "await": true},
			},
			true,
		)
	}
	got := wait()
	for _, want := range []string{negative, positive, reuse, "No load history", "fault"} {
		if !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	revised := p.proposal("list", "DRAFT", permission)
	revised["operationId"] = "revision"
	revised["expectedDraft"] = "challenge"
	revised["intent"] = "Unattended deployment"
	revised["synthesis"] = fields{
		"summary": "The draft required manual preparation. Remove it.",
		"extras":  extra,

		"resolutions": []fields{
			{"finding": "prep", "result": "adopt", "blueprint": "empty", "unacceptable": negative},
			{
				"finding":     "sleep",
				"result":      "adopt",
				"explanation": "private-lobbying",
				"blueprint":   "empty",
				"acceptance":  positive,
			},
			{"finding": "fixture", "result": "adopt", "blueprint": "empty", "reuse": reuse},
		},
	}
	result := submitDesigns(t, d, revised)
	if strings.Contains(result, "refusal") {
		t.Fatal(result)
	}
	if got := p.inspect(t, 0).Design.Deliberations[0].ScopeReviewers; len(got) != 2 {
		t.Fatalf("expected independent scope reviewers after synthesis, got %v", got)
	}
	pair := scopePair(t, p)
	for n, peer := range pair {
		c := witness(peer)
		c.generation = 0
		if !strings.Contains(c.Prompt, request) || strings.Contains(c.Prompt, negative) {
			t.Fatal(c.Prompt)
		}
		view := scopeComparison(t, c, "private-lobbying", reuse, "No load history")
		if !strings.Contains(view, positive) || !strings.Contains(view, negative) || !strings.Contains(view, extra) {
			t.Fatal(view)
		}
		if n == 0 {
			c.run(t, c.action("more", "finding", fields{"text": "another search"}), false)
			scopeReturn(
				t,
				c,
				fields{
					"subjects":       []string{"empty"},
					"basis":          request,
					"counterexample": "First installation still unclear",
				},
			)
			p.returned(t, c.Session)
			if !fleet {
				if partial := read(
					d,
					"deliberation",
					"",
					true,
				); strings.Contains(
					partial,
					"First installation still unclear",
				) {
					t.Fatal("early disclosure", partial)
				}
				premature := fields{
					"designId":         "list",
					"operationId":      "early-start",
					"expectedDraft":    "revision",
					"decision":         "DESIGN_DECISION_START",
					"ownerInstruction": permission,
				}
				if got := submitDesigns(t, d, premature); !strings.Contains(got, "refusal") {
					t.Fatal("adopted before both reports", got)
				}
			}
			continue
		}
		scopeReturn(t, c)
	}
	if got = wait(); !strings.Contains(got, "First installation still unclear") ||
		!strings.Contains(got, "Things you did not ask for") {
		t.Fatal(got)
	}
	if index := read(
		d,
		"index",
		"",
		true,
	); !strings.Contains(index, "Things you did not ask for") ||
		strings.Contains(index, "resolutions") {
		t.Fatal(index)
	}
	if again := submitDesigns(t, d, revised); again != result {
		t.Fatal(again)
	}
	if s := p.inspect(t, 0).Design; s.Generation != 0 || len(s.Invocations) != len(peers)+2 || len(s.Agreements) != 0 {
		t.Fatal(s)
	}
	start := permission
	if fleet {
		start = "First installation is fine. Agree and start this revision."
		say(start)
	}
	if got = submitDesigns(
		t,
		d,
		fields{
			"designId":         "list",
			"operationId":      "start",
			"scopeResolution":  "The first install is covered by the existing host setup.",
			"expectedDraft":    "revision",
			"decision":         "DESIGN_DECISION_START",
			"ownerInstruction": start,
		},
	); !strings.Contains(
		got,
		"EXECUTION_INTENT_ACTIVE",
	) {
		t.Fatal(got)
	}
	if text := d.run(t, fields{"notice": true}, true); !strings.Contains(text, "Design list, generation 1") {
		t.Fatal(text)
	}
	d.design, d.generation = "list", 1
	// TestDeliveryPortableRescue covers Engineer and Review placement after a move.
	if selected != testHost {
		d.act(t, "commission", "commission", orderedChange("render", "list"))
		e := witness(p.next(t, "Engineer", "commission"))
		if !strings.Contains(e.Prompt, reuse) || !strings.Contains(e.Prompt, negative) {
			t.Fatal(e.Prompt)
		}
		e.commit(t, repairList)
		e.act(t, "submit", "submit", fields{"id": "fixed"})
		e.finish(t, "ready", "repaired")
		for _, r := range wave(t, p, p.base) {
			witness(r)
			if !strings.Contains(r.Prompt, negative) || !strings.Contains(r.Prompt, positive) ||
				!strings.Contains(r.Prompt, reuse) {
				t.Fatal(r.Prompt)
			}
		}
	}

	if !fleet {
		return
	}
	data, err := os.ReadFile(filepath.Join(p.root, "destination", "peers"))
	if err != nil {
		t.Fatal(err)
	}
	// The provider can report its checkout before the controller commits
	// the launch. Wait for that transition before comparing placements.
	s := p.until(t, func(d *v1.Design) bool {
		return !slices.ContainsFunc(d.Invocations, func(i *v1.Invocation) bool {
			_, witnessed := launches[i.Id]
			return witnessed && i.State == "queued"
		})
	})
	if s.DirectorSession != d.Session {
		t.Fatalf("Director changed from %s to %s", d.Session, s.DirectorSession)
	}
	expected := slices.Sorted(maps.Keys(launches))
	if remoteDirector {
		expected = append(expected, d.Session)
		slices.Sort(expected)
	}
	if !sameLaunches(string(data), expected) {
		t.Fatalf("destination ran %q, witnessed %v", data, launches)
	}
	if len(s.Invocations) != len(launches) {
		t.Fatalf("%d invocations for %d witnessed launches", len(s.Invocations), len(launches))
	}
	for _, i := range s.Invocations {
		if i.Host != "destination" || i.Workspace == "" ||
			i.Workspace == p.repo || launches[i.Id].dir != i.Workspace || launches[i.Id].head != i.Base {
			t.Errorf("destination provider reported %v for %v", launches[i.Id], i)
		}
	}
}

func (p *deliveryProject) recoverDiscovery(t *testing.T, addr, secret, selected string) {
	t.Helper()
	waiting := p.until(t, func(s *v1.Design) bool {
		return strings.Contains(s.Placement.GetStatus(), "waiting") || s.Placement.GetObservedHost() != "" ||
			len(s.Invocations) > 0 && s.Invocations[0].State == "ended"
	})
	if waiting.Placement.Host != selected || len(waiting.Invocations) != 6 {
		t.Fatal(waiting.Placement)
	}
	reason := "hosts.toml default"
	if selected == testHost {
		if !strings.Contains(waiting.Placement.Status, p.repo) || !strings.Contains(waiting.Placement.Status, "roots") {
			t.Fatal(waiting.Placement, waiting.Invocations[0].Fault)
		}
		wantExit(t, p.vada(t, "delivery", "move", "list", "--host", "destination"), 0)
		reason = "Owner move"
	} else if !strings.Contains(waiting.Placement.Status, "Reconnect") {
		t.Fatal(waiting.Placement)
	}
	for _, i := range waiting.Invocations {
		if i.State != "queued" {
			t.Fatal(i)
		}
	}
	node := portableNode(t, p, addr, secret)
	t.Cleanup(func() { wantExit(t, node.stop(t), 0) })
	p.runningDiscovery(t, reason)
}

func (p *deliveryProject) runningDiscovery(t *testing.T, reason string) {
	t.Helper()
	s := p.until(t, func(s *v1.Design) bool {
		for _, i := range s.Invocations {
			if i.State == "queued" {
				return false
			}
		}
		return len(s.Invocations) == 6
	})
	if s.Placement.GetReason() != reason || s.Placement.GetObservedHost() != "destination" {
		t.Errorf("placement %v", s.Placement)
	}
	for _, i := range s.Invocations {
		if i.Host != "destination" || i.State != "running" {
			t.Errorf("draft %s %s host=%q state=%s fault=%s", i.Id, i.ReviewTask.Scope, i.Host, i.State, i.Fault)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
}

func sameLaunches(log string, expected []string) bool {
	got := strings.Fields(log)
	slices.Sort(got)
	return slices.Equal(got, expected)
}

func TestDestinationLaunches(t *testing.T) {
	want := []string{"closure", "discovery"}
	if !sameLaunches("discovery\nclosure\n", want) {
		t.Fatal("launch order should not matter")
	}
	for _, log := range []string{"discovery\nclosure\ndirector\n", "discovery\nclosure-extra\n", "closure\nclosure\n"} {
		if sameLaunches(log, want) {
			t.Errorf("accepted destination launches %q", log)
		}
	}
}
