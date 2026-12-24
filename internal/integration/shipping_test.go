package integration_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// shipping reads the release queue of the project's repository as the owner.
func (p *deliveryProject) shipping(t *testing.T) *v1.ShippingView {
	t.Helper()
	code, body := p.request(t, "Inspect", fields{"designId": "list", "part": "shipping"})
	out := new(v1.InspectResponse)
	if err := protojson.Unmarshal([]byte(body), out); err != nil || code != 200 || out.Shipping == nil {
		t.Fatalf("read the release queue: HTTP %d %s (%v)", code, body, err)
	}
	return out.Shipping
}

func (p *deliveryProject) read(t *testing.T, id string, after int64) *v1.InspectResponse {
	t.Helper()
	code, body := p.request(t, "Inspect", fields{"designId": id, "afterVersion": fmt.Sprint(after)})
	out := new(v1.InspectResponse)
	if err := protojson.Unmarshal([]byte(body), out); err != nil || code != 200 || out.Design == nil {
		t.Fatalf("read Design %s: HTTP %d %s (%v)", id, code, body, err)
	}
	return out
}

// design reads any record of the project, not only the one the helpers of the
// single-Design journeys name.
func (p *deliveryProject) design(t *testing.T, id string) *v1.Design {
	t.Helper()
	return p.read(t, id, 0).Design
}

// await follows one record until it satisfies ready. It waits for versions.
func (p *deliveryProject) await(t *testing.T, id string, ready func(*v1.Design) bool) *v1.Design {
	t.Helper()
	for v := int64(0); ; {
		r := p.read(t, id, v)
		if ready(r.Design) {
			return r.Design
		}
		v = r.Version
	}
}

// queue waits until the release queue shows what ready asks for. The lane
// decides on its own time, so a test cannot read it once.
func (p *deliveryProject) queue(t *testing.T, ready func(*v1.ShippingView) bool) *v1.ShippingView {
	t.Helper()
	var view *v1.ShippingView
	waitUntil(t, func() bool {
		view = p.shipping(t)
		return ready(view)
	})
	return view
}

func (p *deliveryProject) steer(t *testing.T, design, id, action string, value any) (int, string) {
	t.Helper()
	return p.request(t, "Control", fields{"designId": design, "operationId": id, "generation": "1", action: value})
}

func (p *deliveryProject) command(t *testing.T, design, id, action string, value any) {
	t.Helper()
	if code, body := p.steer(t, design, id, action, value); code != 200 {
		t.Fatalf("%s: HTTP %d %s", action, code, body)
	}
}

// installs counts how often a destination was replaced, from the receipts.
// Designs that share a Release share its receipts.
func installs(designs ...*v1.Design) int {
	seen := map[string]bool{}
	for _, d := range designs {
		for _, r := range d.Releases {
			for _, e := range r.Attempts {
				if e.Changed {
					seen[e.Destination+" "+e.OperationId] = true
				}
			}
		}
	}
	return len(seen)
}

func (p *deliveryProject) lines(t *testing.T, name string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.root, name))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return len(strings.Fields(string(data)))
}

func runs(t *testing.T, path, want string) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), path).Output()
	if err != nil || strings.TrimSpace(string(out)) != want {
		t.Fatalf("%s prints %q (%v), want %s", path, out, err, want)
	}
}

// policy commits the project's shipping policy, which the controller reads at
// the agreed base and never from a Candidate.
func (p *deliveryProject) policy(t *testing.T, policy fields) {
	t.Helper()
	data, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(p.repo, ".orrery"), 0o700); err != nil {
		t.Fatal(err)
	}
	stepReadoptWrite(t, filepath.Join(p.repo, ".orrery", "shipping.json"), string(data))
	p.git(t, "add", ".")
	p.git(t, "commit", "-qm", "Shipping policy")
	p.base = p.git(t, "rev-parse", "HEAD")
}

// local defines a destination of this machine. The installed CLI is its own
// smoke journey: it must print an empty list.
func local(path string) fields {
	healthy := func(want string) fields {
		return fields{
			"running":         fields{"command": []string{path}},
			"checks":          []fields{{"name": "smoke", "argv": []string{path}, "expect": want}},
			"deadlineSeconds": 60,
		}
	}
	return fields{
		"path": path, "publisher": "local-executable", "approvals": []string{"grant"}, "verify": healthy("[]"),
		"rollback": fields{"approvals": []string{"owner-rollback"}, "verify": healthy("[null]")},
	}
}

func stage(name string, destinations ...fields) fields {
	return fields{"name": name, "destinations": destinations}
}

// together is a policy under which two Designs can ship as one.
func (p *deliveryProject) together() fields {
	return fields{
		"waitSeconds": 600, "limit": 2,
		"interface": []fields{{
			"id": "both", "command": `test "$(./list)" = '[]' && test -e notes`,
			"assertion": "The repaired list and the notes are both present",
		}},
		"stages": []fields{stage("local", local(p.target))},
	}
}

// The edits of the companions. Only repairList makes the mandatory check pass,
// so notes carries it too. The two changes merge without a conflict.
const (
	repairList = "sed -i 's/:-null/-/' list"
	writeNotes = repairList + "; echo notes >notes"
)

// A role brief and a Review packet both name their Design on one line.
var servedDesign = regexp.MustCompile(`\\nDesign:? (\S+?),? generation`)

// serves returns the Design or combination that a peer works for.
func serves(t *testing.T, peer *deliveryPeer) string {
	t.Helper()
	found := servedDesign.FindStringSubmatch(peer.Prompt)
	if found == nil {
		t.Fatalf("no Design in %s", peer.Prompt)
	}
	return found[1]
}

// role takes the next peer of a Design.
func (p *deliveryProject) role(t *testing.T, design, role, cause string) *deliveryPeer {
	t.Helper()
	peer := p.next(t, role, cause)
	if peer.design = serves(t, peer); peer.design != design {
		t.Fatalf("want %s of Design %s, got %s", role, design, peer.Prompt)
	}
	return peer
}

// each takes one peer of every named Design, in whatever order they arrive.
func (p *deliveryProject) each(t *testing.T, role, cause string, designs ...string) map[string]*deliveryPeer {
	t.Helper()
	peers := map[string]*deliveryPeer{}
	for range designs {
		peer := p.next(t, role, cause)
		peer.design = serves(t, peer)
		if peers[peer.design] != nil || !slices.Contains(designs, peer.design) {
			t.Fatalf("unexpected %s of %s", role, peer.design)
		}
		peers[peer.design] = peer
	}
	return peers
}

// started agrees a Design and returns its working Engineer. From here on the
// Design is a plausible companion for others on the same target.
func (p *deliveryProject) started(t *testing.T, design, owned string, destinations ...string) *deliveryPeer {
	t.Helper()
	a := p.agreement()
	a["designId"], a["operationId"] = design, "agree-"+design
	if len(destinations) > 0 {
		a["destinations"] = destinations
	}
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d := p.role(t, design, "Director", "agreement")
	d.act(t, "commission", "commission", fields{
		"id": design + "-change", "objective": "Deliver " + design,
		"blueprints": []string{"empty", "populated"}, "owned": []string{owned},
	})
	d.finish(t, "done", "Commissioned")
	return p.role(t, design, "Engineer", "commission")
}

// companion records an Engineer's judgement that its Change ships better with
// another Design's.
func companion(t *testing.T, e *deliveryPeer, other string) {
	t.Helper()
	e.act(t, "companion", "relate", fields{
		"kind": "companion", "change": e.design + "-change", "withDesign": other, "withChange": other + "-change",
		"reason": "One announcement covers both",
	})
}

// accepted carries an Engineer's Design to independent acceptance of its one
// Candidate, named after the Design, and returns the revision.
func (p *deliveryProject) accepted(t *testing.T, e *deliveryPeer, script string) string {
	t.Helper()
	revision := e.commit(t, script)
	e.act(t, "submit", "submit", fields{"id": e.design + "-candidate"})
	e.finish(t, "ready", "Both examples pass")
	p.role(t, e.design, "Reviewer", "candidate").finish(t, "accepted", "Conforms")
	return revision
}

// verdict runs the bounded Review of a combination to an accepting decision.
func (p *deliveryProject) verdict(t *testing.T, batch string) {
	t.Helper()
	for range 3 {
		p.role(t, batch, "Reviewer", "discovery").finish(t, "done", "Exercised the combination. No gaps.")
	}
	p.role(t, batch, "Reviewer", "decision").finish(t, "accepted", "The combination works")
}

func members(b *v1.ShippingBatchView) string {
	var names []string
	for _, m := range b.GetBatch().GetMembers() {
		names = append(names, m.Design+"/"+m.Candidate+" "+strings.Join(m.Changes, ","))
	}
	return strings.Join(names, "; ")
}

func batches(n int) func(*v1.ShippingView) bool {
	return func(view *v1.ShippingView) bool { return len(view.Batches) == n }
}

// Journey 1. A lone accepted Candidate, whose artifact Git already holds, has
// nothing to wait for. It ships at once, and nothing is built, reviewed or
// checked a second time.
func TestShippingSingleton(t *testing.T) {
	p := newDeliveryProject(t)
	p.policy(t, fields{"waitSeconds": 600, "stages": []fields{stage("local", local(p.target))}})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	commit := p.repair(t)
	p.accept(t)
	shipper := p.next(t, "Shipper", "accepted")
	view := p.shipping(t)
	if len(view.Batches) != 1 || len(view.Targets) != 1 || len(view.Targets[0].Coming) != 0 {
		t.Fatalf("a lone Candidate should be admitted alone and at once: %v", view)
	}
	if members(view.Batches[0]) != "list/fixed render" || view.Batches[0].Batch.Why == "" {
		t.Fatalf("the decision should name exactly what it covers and why: %v", view.Batches[0])
	}
	if e := shipper.act(t, "install", "publish", p.target).GetEffect(); !e.GetConfirmed() || e.Health != "healthy" {
		t.Fatalf("unconfirmed installation: %v", e)
	}
	shipper.finish(t, "released", "Installed CLI")
	director := p.next(t, "Director", "released")
	batch := p.queue(t, func(view *v1.ShippingView) bool { return view.Batches[0].Batch.State == "released" }).Batches[0]
	if batch.Builds != 0 || !batch.Released || batch.Health != "healthy" || len(batch.Receipts) != 1 ||
		!batch.Receipts[0].Confirmed || batch.Receipts[0].Destination != p.target {
		t.Fatalf("want one confirmed receipt with fresh health and no build: %v", batch)
	}
	d := p.design(t, "list")
	if len(d.Reviews) != 1 || p.lines(t, "checks") != 1 || installs(d) != 1 || d.Candidates[0].Revision != commit {
		t.Fatalf("repeated work: %d Reviews, %d checks, %d installs", len(d.Reviews), p.lines(t, "checks"), installs(d))
	}
	p.fulfill(t, director)
}

// Journey 2. Two Designs finish inside one wait. They ship as one frozen
// combination that was accepted in its own right, and a third arrival cannot
// change it.
func TestShippingPair(t *testing.T) {
	p := newDeliveryProject(t)
	p.policy(t, p.together())
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	list, notes := p.started(t, "list", "list"), p.started(t, "notes", ".")
	companion(t, list, "notes")
	first := p.accepted(t, list, repairList)
	held := p.queue(t, func(view *v1.ShippingView) bool {
		return len(view.Targets[0].Ready) == 1 && len(view.Targets[0].Coming) == 1
	})
	if len(held.Batches) != 0 || held.Targets[0].Action != "waiting" || held.Targets[0].Wake == 0 ||
		len(held.Targets[0].Companions) != 1 || !held.Targets[0].Companions[0].Waiting {
		t.Fatalf("the first Candidate should wait for the named companion: %v", held)
	}
	second := p.accepted(t, notes, writeNotes)
	batch := p.queue(t, batches(1)).Batches[0]
	id, frozen := batch.Batch.Id, members(batch)
	if frozen != "list/list-candidate list-change; notes/notes-candidate notes-change" {
		t.Fatalf("both accepted Candidates belong in one batch: %s", frozen)
	}
	p.verdict(t, id)
	shipper := p.role(t, id, "Shipper", "accepted")
	for _, revision := range []string{first, second} {
		if !strings.Contains(shipper.Prompt, revision) {
			t.Fatalf("the combination does not name source %s: %s", revision, shipper.Prompt)
		}
	}
	p.accepted(t, p.started(t, "late", "."), repairList+"; echo late >late")
	late := p.queue(t, func(view *v1.ShippingView) bool { return len(view.Targets[0].Ready) > 0 })
	if len(late.Batches) != 1 || members(late.Batches[0]) != frozen {
		t.Fatalf("a later arrival changed the frozen batch: %v", late)
	}
	shipper.act(t, "install", "publish", p.target)
	shipper.finish(t, "released", "Installed the combination")
	host := p.design(t, id)
	combined := host.Candidates[0].Revision
	p.git(t, "merge-base", "--is-ancestor", first, combined)
	p.git(t, "merge-base", "--is-ancestor", second, combined)
	checks := host.Agreements[0].Checks
	if len(host.Candidates[0].Checks) != len(checks) || !strings.Contains(strings.Join(checks, "\n"), "test -e notes") {
		t.Fatalf("the interface check did not run on the combination: %v", host.Candidates[0])
	}
	for _, design := range []string{"list", "notes"} {
		d := p.await(t, design, func(d *v1.Design) bool { return len(d.Releases) == 1 && d.Releases[0].Released })
		if d.Releases[0].Revision != combined || d.Releases[0].Batch != id || len(d.Reviews) != 1 {
			t.Fatalf("%s should share the one Release: %v", design, d.Releases)
		}
	}
	runs(t, p.target, "[]")
}

// Journey 10. The controller dies after the one external effect and before
// either Director hears of it. Both Designs recover the same receipt, nothing
// is installed again, and each Director decides alone. What later happens to
// the target cannot reopen a Delivered Design.
func TestShippingSharedReceipt(t *testing.T) {
	p := newDeliveryProject(t)
	p.policy(t, p.together())
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	list, notes := p.started(t, "list", "list"), p.started(t, "notes", ".")
	companion(t, list, "notes")
	p.accepted(t, list, repairList)
	p.accepted(t, notes, writeNotes)
	id := p.queue(t, batches(1)).Batches[0].Batch.Id
	p.verdict(t, id)
	shipper := p.role(t, id, "Shipper", "accepted")
	shipper.act(t, "install", "publish", p.target)
	before, err := os.Stat(p.target)
	if err != nil {
		t.Fatal(err)
	}
	killOrreryd(t, daemon)
	daemon = p.startOrreryd(t, true)
	shipper.finish(t, "released", "Installed once")
	directors := p.each(t, "Director", "released", "list", "notes")
	var records []*v1.Design
	for _, design := range []string{"list", "notes"} {
		records = append(records, p.design(t, design))
	}
	one, two := records[0].Releases, records[1].Releases
	if len(one) != 1 || len(two) != 1 || installs(append(records, p.design(t, id))...) != 1 ||
		one[0].Attempts[0].OperationId != two[0].Attempts[0].OperationId {
		t.Fatalf("want one shared receipt and one write: %v %v", one, two)
	}
	if after, statErr := os.Stat(p.target); statErr != nil || !os.SameFile(before, after) {
		t.Fatal("installed again after the restart")
	}
	if records[0].Delivered != nil || records[1].Delivered != nil {
		t.Fatal("a receipt decided fulfillment")
	}
	directors["list"].act(t, "delivered", "fulfill", fields{
		"releases": []string{"list-candidate"}, "explanation": "The installed list meets both examples",
	})
	directors["list"].finish(t, "done", "Delivered")
	directors["notes"].finish(t, "blocked", "The announcement is missing")
	delivered := p.await(t, "list", func(d *v1.Design) bool {
		return d.Delivered != nil && !slices.ContainsFunc(d.Invocations, func(i *v1.Invocation) bool { return i.State == "running" })
	})
	if p.design(t, "notes").Delivered != nil {
		t.Fatal("one Director decided for the other")
	}
	if err = os.WriteFile(p.target, []byte("#!"+p.shell+"\necho replaced\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	p.started(t, "later", ".")
	if again := p.design(t, "list"); len(again.Invocations) != len(delivered.Invocations) || len(p.requests) != 0 {
		t.Fatalf("a later change reopened the Delivered Design: %v", again.Invocations)
	}
}

// Journey 3. A predicted companion stalls. The first deadline still holds
// after a restart and a longer instruction. The window has closed by then, so
// the batch waits for the next opening, and nothing is written while a hold is
// in force or a grant is gone.
func TestShippingStalledCompanion(t *testing.T) {
	p := newDeliveryProject(t)
	driver := newClockDriver(t) // starts at 09:00 UTC
	p.env = clockEnv(p.env, driver)
	policy := p.together()
	policy["windows"] = []fields{
		{"start": "08:00", "end": "09:05", "zone": "UTC"}, {"start": "14:00", "end": "15:00", "zone": "UTC"},
	}
	p.policy(t, policy)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	list := p.started(t, "list", "list")
	p.started(t, "notes", ".")
	companion(t, list, "notes")
	p.accepted(t, list, repairList)
	waiting := p.queue(t, func(view *v1.ShippingView) bool { return view.Targets[0].Action == "waiting" })
	deadline := waiting.Targets[0].Wake
	if at := time.UnixMilli(deadline).UTC().Format("15:04"); at != "09:10" {
		t.Fatalf("the wait should end ten minutes after readiness, not at %s", at)
	}
	wantExit(t, daemon.stop(t), 0)
	if err := driver.Advance(4 * time.Minute); err != nil {
		t.Fatal(err)
	}
	daemon = p.startOrreryd(t, true)
	p.command(t, "list", "longer", "shipping", fields{"text": "Wait an hour for companions", "waitSeconds": 3600})
	if again := p.shipping(t).Targets[0]; again.Wake != deadline || again.Action != "waiting" {
		t.Fatalf("the deadline moved: %v", again)
	}
	if err := driver.Advance(6 * time.Minute); err != nil {
		t.Fatal(err)
	}
	scheduled := p.queue(t, batches(1)).Targets[0]
	if opening := time.UnixMilli(scheduled.Wake).UTC().Format("15:04"); scheduled.Action != "scheduled" ||
		opening != "14:00" {
		t.Fatalf("the next opening should be 14:00: %v", scheduled)
	}
	p.command(t, "list", "hold", "shipping", fields{"text": "Not before I say so", "hold": true})
	p.command(t, "list", "revoke", "grant", fields{
		"candidate": "list-candidate", "destinations": []string{p.target}, "revoke": true,
	})
	if err := driver.Advance(5 * time.Hour); err != nil {
		t.Fatal(err)
	}
	blocked := func(kind string) func(*v1.ShippingView) bool {
		return func(view *v1.ShippingView) bool {
			return slices.ContainsFunc(view.Targets[0].Ready, func(e *v1.ShippingEntry) bool {
				return slices.ContainsFunc(e.Blockers, func(b *v1.ShippingBlocker) bool { return b.Kind == kind })
			})
		}
	}
	p.queue(t, blocked("hold"))
	p.command(t, "list", "go", "shipping", fields{"text": "Go ahead", "withdraw": "hold"})
	p.queue(t, blocked("authority"))
	if _, err := os.Stat(p.target); !os.IsNotExist(err) || len(p.requests) != 0 {
		t.Fatal("something shipped or started without authority")
	}
	p.command(t, "list", "again", "grant", fields{"candidate": "list-candidate", "destinations": []string{p.target}})
	shipper := p.role(t, "list", "Shipper", "accepted")
	if e := shipper.act(t, "install", "publish", p.target).GetEffect(); !e.GetConfirmed() {
		t.Fatalf("the open window and the grant should permit the write: %v", e)
	}
	shipper.finish(t, "released", "Installed")
	p.role(t, "list", "Director", "released")
}

// A destination that the policy does not define has no publisher. Nothing is
// guessed, and the queue says what is missing.
func TestShippingUndefinedPublisher(t *testing.T) {
	p := newDeliveryProject(t)
	p.policy(t, fields{"stages": []fields{stage("elsewhere", local(p.target+"-other"))}})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.accepted(t, p.started(t, "list", "list"), repairList)
	view := p.queue(t, func(view *v1.ShippingView) bool { return len(view.Targets[0].Ready) == 1 })
	blockers := view.Targets[0].Ready[0].Blockers
	if len(blockers) != 1 || blockers[0].Kind != "publisher" || len(view.Batches) != 0 || len(p.requests) != 0 {
		t.Fatalf("want one missing publisher and no Release: %v", view)
	}
}

// Journey 4. The target's base moves after approval and changes the same file.
// The approved revision no longer ships, one Engineer gets the conflict, and
// unrelated work goes ahead. The correction ships after its own acceptance.
func TestShippingMovedBase(t *testing.T) {
	p := newDeliveryProject(t)
	other := p.target + "-other"
	p.policy(t, fields{
		"base": "refs/heads/main", "stages": []fields{stage("local", local(p.target), local(other))},
	})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	first := p.accepted(t, p.started(t, "list", "list"), repairList)
	shipper := p.role(t, "list", "Shipper", "accepted")
	stepReadoptWrite(t, filepath.Join(p.repo, "list"), "#!"+p.shell+"\necho \"<${1:-null}>\"\n")
	p.git(t, "commit", "-qam", "Another format")
	moved := p.git(t, "rev-parse", "HEAD")
	if e := shipper.act(t, "install", "publish", p.target).GetEffect(); e.GetConfirmed() ||
		!strings.Contains(e.GetUncertainty(), "accept a new assembly") {
		t.Fatalf("a stale revision was not refused: %v", e)
	}
	e := p.next(t, "Engineer", "assembly conflict")
	e.design = serves(t, e)
	batch := p.queue(t, batches(2))
	if batch.Batches[0].Batch.State != "dissolved" || batch.Batches[1].Batch.Id != e.design ||
		!strings.Contains(e.Prompt, "list/list-candidate does not merge") {
		t.Fatalf("the conflict should reach the Engineer of a new combination: %v %s", batch, e.Prompt)
	}
	if _, err := os.Stat(p.target); !os.IsNotExist(err) {
		t.Fatal("the stale revision was published")
	}

	p.base = moved
	p.accepted(t, p.started(t, "notes", ".", other), `printf '#!%s\necho "[$1]"\n' "`+p.shell+`" >list`)
	unrelated := p.role(t, "notes", "Shipper", "accepted")
	unrelated.act(t, "install", "publish", other)
	unrelated.finish(t, "released", "Unrelated work is out")
	p.role(t, "notes", "Director", "released")

	const merge = "git -c user.name=Example -c user.email=writer@example.test merge -q "
	corrected := e.commit(t, merge+moved+" || true; "+merge+first+` || true
printf '#!%s\necho "[$1]"\n' "`+p.shell+`" >list; git add list`)
	e.act(t, "submit", "submit", fields{"id": "resolved"})
	e.finish(t, "ready", "Resolved the format")
	p.verdict(t, e.design)
	again := p.role(t, e.design, "Shipper", "accepted")
	if d := again.act(t, "install", "publish", p.target).GetEffect(); !d.GetConfirmed() {
		t.Fatalf("the accepted correction should ship: %v", d)
	}
	again.finish(t, "released", "Installed the correction")
	p.role(t, "list", "Director", "released")
	d := p.design(t, "list")
	if d.Releases[0].Revision != corrected || len(d.Reviews) != 1 || d.Candidates[0].Revision != first {
		t.Fatalf("the source acceptance should stand and point at the correction: %v", d.Releases)
	}
}
