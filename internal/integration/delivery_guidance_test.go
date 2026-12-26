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
func (p *deliveryProject) guide(t *testing.T, query fields) *v1.GuidanceReading {
	t.Helper()
	query["repository"] = p.repo
	input, err := json.Marshal(query)
	if err != nil {
		t.Fatal(err)
	}
	got := runCommand(t, "orrery", string(input), p.env, "delivery", "guide")
	wantExit(t, got, 0)
	r := new(v1.GuidanceReading)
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
	ask := func(query fields) *v1.GuidanceReading {
		query["repository"] = p.repo
		r := new(v1.GuidanceReading)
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
