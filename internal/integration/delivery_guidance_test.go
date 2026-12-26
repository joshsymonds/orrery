package integration_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	guideFile    = ".orrery/delivery.md"
	workflowFile = ".github/workflows/deploy.yml"
)

// selection returns the guidance that a role or the owner reads.
func selection(t *testing.T, body string) *v1.ReleaseGuidance {
	t.Helper()
	r := new(v1.InspectResponse)
	if err := protojson.Unmarshal([]byte(body), r); err != nil || len(r.Guidance) != 1 {
		t.Fatalf("read guidance: %s (%v)", body, err)
	}
	return r.Guidance[0]
}

func instruction(t *testing.T, g *v1.ReleaseGuidance, path string) *v1.GuidanceDocument {
	t.Helper()
	for _, d := range g.GetDocuments() {
		if d.Path == path {
			return d
		}
	}
	t.Fatalf("%s is not among %v", path, g)
	return nil
}

func (p *deliveryProject) commits(t *testing.T, files map[string]string) {
	t.Helper()
	for name, text := range files {
		stepReadoptWrite(t, filepath.Join(p.repo, name), text)
	}
	p.git(t, "add", ".")
	p.git(t, "commit", "-qm", "Edit project")
}

// guide asks the owner's CLI, which needs no Design.
func (p *deliveryProject) guide(t *testing.T, query fields) *v1.GuideResponse {
	t.Helper()
	query["repository"] = p.repo
	input, err := json.Marshal(query)
	if err != nil {
		t.Fatal(err)
	}
	got := runCommand(t, "orrery", string(input), p.env, "delivery", "guide")
	wantExit(t, got, 0)
	r := new(v1.GuideResponse)
	if err = protojson.Unmarshal([]byte(got.stdout), r); err != nil {
		t.Fatalf("read guide: %s (%v)", got.stdout, err)
	}
	return r
}

// A Director in an ordinary conversation investigates with read-only tools and
// hands a patch to somebody who may write. No Design exists, and neither
// workflow runs. The scripted peer shows that the tools suffice. Whether a
// model finds the migration by itself is not measured here.
func TestConversationGuide(t *testing.T) {
	p := newDeliveryProject(t)
	stepReadoptWrite(t, filepath.Join(p.root, "config", "orrery", "role-definitions.toml"),
		"[astra-high]\nharness = \"claude\"\n")
	fired := filepath.Join(p.root, "fired")
	p.commits(t, map[string]string{
		workflowFile: "on:\n  push: {branches: [main]}\n  workflow_dispatch: {}\njobs:\n  staging: {if: github.event_name == 'push', run: scripts/ship staging}\n" +
			"  production: {if: github.event_name == 'workflow_dispatch', run: scripts/ship production}\n",
		"scripts/ship":    "echo $1 >>" + fired + "\ntest $1 = staging || . scripts/prepare\n",
		"scripts/prepare": "echo migrated >>" + fired + "\n",
	})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "Learn how we deploy this project to production. Show me what you still need.")
	ask := func(query fields) *v1.GuideResponse {
		query["repository"] = p.repo
		r := new(v1.GuideResponse)
		body := d.run(t, fields{"tool": "delivery_guide", "input": query}, true)
		if err := protojson.Unmarshal([]byte(body), r); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		return r
	}
	if g := ask(fields{}).Guidance; len(g.Documents) != 0 || g.Main == "" {
		t.Fatalf("a project without a guide should say what was read: %v", g)
	}
	// Each source leads to the next one.
	g := ask(fields{"include": []string{workflowFile, "scripts/ship", "scripts/prepare"}}).Guidance
	for name, want := range map[string]string{
		workflowFile: "workflow_dispatch", "scripts/ship": "scripts/prepare", "scripts/prepare": "migrated",
	} {
		if text := instruction(t, g, name).Effective.GetText(); !strings.Contains(text, want) {
			t.Errorf("%s reads %q", name, text)
		}
	}
	const text = "# Delivery\n\nA push to main deploys staging. A dispatch of the [workflow](../" + workflowFile +
		") deploys production.\nIts [preparation](../scripts/prepare) migrates the database.\n" +
		"Open decision: may a production request migrate? The owner has not said.\n"
	proposal := ask(fields{"proposal": text}).Proposal
	if proposal.GetPath() != guideFile || len(proposal.Unresolved) != 0 || p.git(t, "status", "--porcelain") != "" {
		t.Fatalf("want a patch and an untouched checkout: %v", proposal)
	}
	if list := d.run(t, fields{"tool": "delivery_inspect"}, true); list != "{}" {
		t.Fatalf("setup created a Design: %s", list)
	}
	patch := filepath.Join(p.root, "guide.patch")
	stepReadoptWrite(t, patch, proposal.Patch)
	p.git(t, "apply", "--index", patch)
	p.git(t, "commit", "-qm", "Delivery guide")
	base := p.git(t, "rev-parse", "HEAD")

	// What a Release of each branch would get, read by the owner.
	branch := func(name string, files map[string]string) {
		p.git(t, "checkout", "-qb", name, base)
		p.commits(t, files)
		p.git(t, "checkout", "-q", "main")
	}
	branch("stale", map[string]string{"notes": "feature\n"})
	branch("newer", map[string]string{guideFile: "Use the colors.\n"})
	p.commits(t, map[string]string{"unrelated": "x\n"})
	for name, want := range map[string]string{"stale": "both", "newer": "branch"} {
		if got := instruction(t, p.guide(t, fields{"revision": name}).Guidance, guideFile); got.Source != want {
			t.Errorf("%s with an unrelated commit on main takes %v, want %s", name, got, want)
		}
	}
	p.commits(t, map[string]string{guideFile: "Dispatch twice.\n"})
	for name, want := range map[string]string{"stale": "main", "newer": "undecided"} {
		got := instruction(t, p.guide(t, fields{"revision": name}).Guidance, guideFile)
		if got.Source != want || got.Reason == "" {
			t.Errorf("%s with a changed guide on main takes %v, want %s", name, got, want)
		}
	}
	if _, err := os.Stat(fired); !os.IsNotExist(err) {
		t.Fatalf("setup ran a workflow (%v)", err)
	}
}

// A Shipper publishes the canary and ends. Main advances with another trigger,
// and the Design moves to a host that has neither the checkout nor the skill.
// The replacement reads the same guidance there, reassesses the one pending
// destination and finishes, without a second write or Review.
func TestShippingGuidanceHandoff(t *testing.T) {
	p := newDeliveryProject(t)
	p.extra = p.target + "-everyone"
	p.commits(t, map[string]string{
		guideFile:    "Push starts the [workflow](../" + workflowFile + ").\n",
		workflowFile: "on: push\n",
	})
	p.policy(t, fields{"stages": []fields{stage("canary", local(p.target)), stage("everyone", local(p.extra))}})
	writeFile(t, filepath.Join(p.root, "config", "orrery", "hosts.toml"),
		"name = \""+testHost+"\"\n[[hosts]]\nname = \"destination\"\naddress = \"fixture-node:1\"\n", 0o600)
	secret := filepath.Join(p.root, "fleet")
	writeFile(t, secret, "disposable fixture", 0o600)
	start, addr := portableController(t, p, secret)
	daemon := start()
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.accepted(t, p.started(t, "list", "list"), repairList)
	first := p.role(t, "list", "Shipper", "accepted")
	if !strings.Contains(first.Prompt, guideFile+" (both)") {
		t.Fatalf("the brief does not name the guide: %s", first.Prompt)
	}
	p.control(t, "later", "shipping", fields{"text": "Later", "hold": true, "destination": p.extra})
	receipt := first.act(t, "canary", "publish", p.target).GetEffect()
	first.finish(t, "blocked", "The canary runs. Everyone is held.")
	p.returned(t, first.Session)

	p.commits(t, map[string]string{workflowFile: "on: workflow_dispatch\n", "unrelated": "x\n"})
	node := portableNode(t, p, addr, secret)
	defer func() { wantExit(t, node.stop(t), 0) }()
	wantExit(t, runCommand(t, "orrery", "", p.env, "delivery", "move", "list", "--host", "destination"), 0)
	p.control(t, "again", "retry", first.Session)
	next := p.role(t, "list", "Shipper", "retry")
	witness, err := os.ReadFile(filepath.Join(p.root, "destination", "peers"))
	if err != nil || strings.TrimSpace(string(witness)) != next.Session {
		t.Fatalf("the replacement runs elsewhere: %s (%v)", witness, err)
	}
	read := func(id string) *v1.ReleaseGuidance {
		return selection(t, next.run(t, fields{"tool": "delivery_inspect", "input": fields{
			"designId": "list", "part": "guidance", "id": id,
		}}, true))
	}
	g := read("list-candidate")
	if d := instruction(t, g, workflowFile); d.Effective.Text != "on: push\n" || d.LinkedFrom != guideFile ||
		d.Effective.Revision == "" || !slices.Equal(g.Newer, []string{workflowFile}) {
		t.Fatalf("want the recorded text, its source and what is newer: %v", g)
	}
	refreshed := next.act(t, "trigger", "refreshGuidance", fields{
		"reason": "Main replaced the trigger", "reassess": []string{p.extra},
	}).GetGuidance()
	if d := instruction(t, refreshed, workflowFile); refreshed.Id != "guidance-2" || d.Source != "main" {
		t.Fatalf("refreshed %v", refreshed)
	}
	p.control(t, "now", "shipping", fields{"text": "Now", "withdraw": "later"})
	p.queue(t, func(view *v1.ShippingView) bool {
		return strings.Contains(view.Batches[0].Waiting, "instructions changed")
	})
	if _, err = os.Stat(p.extra); !os.IsNotExist(err) {
		t.Fatalf("published before the Shipper reassessed it (%v)", err)
	}
	if e := next.act(t, "rest", "publish", p.extra).GetEffect(); !e.GetConfirmed() {
		t.Fatalf("not published: %v", e)
	}
	next.finish(t, "released", "Both run it")
	p.role(t, "list", "Director", "released")
	d := p.design(t, "list")
	r := d.Releases[0]
	if !r.Released || installs(d) != 2 || len(d.Reviews) != 1 || len(d.Candidates) != 1 ||
		r.Attempts[0].OperationId != receipt.GetOperationId() || r.Attempts[0].UnixMillis != receipt.GetUnixMillis() {
		t.Fatalf("a changed trigger lost or repeated work: %v", r)
	}
	// The owner reads the history with the CLI.
	for id, want := range map[string]string{"guidance-1": "on: push\n", "guidance-2": "on: workflow_dispatch\n"} {
		got := runCommand(t, "orrery", `{"designId":"list","part":"guidance","id":"list-candidate/`+id+`"}`, p.env,
			"delivery", "inspect")
		wantExit(t, got, 0)
		if text := instruction(t, selection(t, got.stdout), workflowFile).Effective.Text; text != want {
			t.Errorf("%s has %q, want %q", id, text, want)
		}
	}
}

const guardedTrigger = `set -eu
world=$1; migrate=$2
[ "$(date +%s)" -lt "$ORRERY_START_BY" ]
echo "$ORRERY_OPERATION" >>"$world/triggers"
echo v2 >"$world/api"
echo "$migrate" >"$world/main"
`

// An investigation finds that one trigger deploys the API and migrates the
// database. Its Shipper proposes it and ends. Then main changes how to migrate.
// The replacement pauses the trigger. Neither the owner's permission, a killed
// controller nor the repeated proposal starts it. The Shipper's decision does,
// once.
func TestGuardedGuidanceHandoff(t *testing.T) {
	p := newDeliveryProject(t)
	world := filepath.Join(p.root, "world")
	for name, text := range map[string]string{"api": "v1\n", "main": "7\n"} {
		stepReadoptWrite(t, filepath.Join(world, name), text)
	}
	for name, script := range map[string]string{"trigger": guardedTrigger, "look": "exec cat \"$1\"\n"} {
		writeFile(t, filepath.Join(p.repo, name), "#!"+p.shell+"\n"+script, 0o700)
	}
	p.commits(t, map[string]string{guideFile: "The trigger deploys and migrates.\n"})
	p.policy(t, fields{"bindings": []fields{
		{
			"id": "trigger", "command": []string{"./trigger", world}, "enforces": true, "synchronous": true,
			"writes": []fields{
				{"kind": "service", "id": "api", "action": "deploy"},
				{"kind": "database", "id": "main", "action": "migrate"},
			},
		},
		{"id": "look", "command": []string{"./look"}},
	}})
	daemon := p.startOrreryd(t, true)
	a := p.agreement()
	a["publication"], a["audience"] = "PUBLICATION_REQUIRED", "everybody who calls the API"
	delete(a, "destinations")
	delete(a, "artifact")
	p.agreed(t, a)
	director := p.next(t, "Director", "agreement")
	director.act(t, "who", "audience", fields{"source": "The service", "members": []fields{
		{"target": "service:api", "state": "AUDIENCE_STATE_REQUIRED"},
	}})
	p.commissioned(t, director)
	p.candidate(t)
	shipper := func() *deliveryPeer {
		t.Helper()
		for {
			// The Director hears of the acceptance and of each investigation meanwhile.
			peer := p.nextPacket(t, "", "", 10_000)
			if strings.Contains(peer.Prompt, "# Role: Shipper") {
				return peer
			}
			peer.finish(t, "done", "Publication goes on")
		}
	}
	change := func(kind, name, action, from, to string) fields {
		return fields{
			"kind": kind, "id": name, "action": action, "expect": from, "desired": to,
			"read": fields{"binding": "look", "args": []string{filepath.Join(world, name)}},
		}
	}
	proposal := fields{
		"id":              "deploy",
		"reason":          "One trigger does both",
		"deadlineSeconds": 60,
		"apply":           fields{"binding": "trigger", "args": []string{"8"}},
		"changes": []fields{
			change("service", "api", "deploy", "v1", "v2"),
			change("database", "main", "migrate", "7", "8"),
		},
	}
	first := shipper()
	first.act(t, "propose", "transition", proposal)
	first.finish(t, "blocked", "The owner has to permit both effects")
	p.returned(t, first.Session)

	p.commits(t, map[string]string{guideFile: "Back the database up, then use the trigger.\n"})
	p.control(t, "again", "retry", first.Session)
	next := shipper()
	const migration = "database:main"
	if g := next.act(t, "pause", "refreshGuidance", fields{
		"reason": "Main changed how to migrate", "reassess": []string{migration},
	}).GetGuidance(); g.GetId() != "guidance-2" || !slices.Equal(g.Reassess, []string{migration}) {
		t.Fatalf("refreshed %v", g)
	}
	p.control(t, "go", "shipping", fields{"text": "Go ahead", "effects": []fields{
		{"action": "deploy", "kind": "service", "id": "api"}, {"action": "migrate", "kind": "database", "id": "main"},
	}})
	held := func(d *v1.Design) bool {
		one := d.Releases[0].Transitions
		return len(one) == 1 && one[0].State == "waiting" && strings.Contains(one[0].Detail, "instructions changed")
	}
	p.until(t, held)
	killOrreryd(t, daemon)
	daemon = p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.until(t, held)
	next.finish(t, "blocked", "Somebody has to back the database up first")
	p.until(t, func(d *v1.Design) bool {
		return slices.ContainsFunc(d.Incidents, func(i *v1.ReleaseIncident) bool {
			return i.Resolved == 0 && i.Destination == migration && slices.ContainsFunc(i.Actions,
				func(a *v1.IncidentAction) bool { return a.GetRetry() == next.Session })
		})
	})
	p.control(t, "once-more", "retry", next.Session)
	last := shipper()
	if !strings.Contains(last.Prompt, "Paused until you reassess: "+migration) {
		t.Fatalf("the replacement does not hear of the pause: %s", last.Prompt)
	}
	// Whether a repeat is refused or harmless, it decides nothing.
	last.try(t, last.action("stale", "transition", proposal))
	if d := p.until(t, held); !slices.Equal(d.Releases[0].Reassessing, []string{migration}) {
		t.Fatalf("a repeated proposal ended the pause: %v", d.Releases[0])
	}
	if _, err := os.Stat(filepath.Join(world, "triggers")); !os.IsNotExist(err) {
		t.Fatalf("the paused trigger ran (%v)", err)
	}
	last.act(t, "resume", "refreshGuidance", fields{"reason": "The backup is made", "resume": []string{migration}})
	d := p.until(t, func(d *v1.Design) bool { return d.Releases[0].Released })
	ran, err := os.ReadFile(filepath.Join(world, "triggers"))
	if err != nil || strings.TrimSpace(string(ran)) != d.Releases[0].Transitions[0].OperationId {
		t.Fatalf("want one run of the operation: %q (%v)", ran, err)
	}
	if len(d.Releases[0].Reassessing) != 0 || len(d.Reviews) != 1 || len(d.Candidates) != 1 {
		t.Fatalf("changed prose repeated accepted work: %v", d)
	}
	last.finish(t, "released", "Both effects are confirmed")
}
