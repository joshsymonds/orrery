package integration_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// shipping reads the release queue of the project's repository as the owner.
func (p *deliveryProject) shipping(t *testing.T) *v1.ShippingView {
	t.Helper()
	return p.queued(t, 0).Shipping
}

func (p *deliveryProject) queued(t *testing.T, after int64) *v1.InspectResponse {
	t.Helper()
	code, body := p.request(t, "Inspect", fields{
		"designId": "list", "part": "shipping", "afterVersion": fmt.Sprint(after),
	})
	out := new(v1.InspectResponse)
	if err := protojson.Unmarshal([]byte(body), out); err != nil || code != 200 || out.Shipping == nil {
		t.Fatalf("read the release queue: HTTP %d %s (%v)", code, body, err)
	}
	return out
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
// decides on its own time, so the test waits for its next decisions.
func (p *deliveryProject) queue(t *testing.T, ready func(*v1.ShippingView) bool) *v1.ShippingView {
	t.Helper()
	for v := int64(0); ; {
		r := p.queued(t, v)
		if ready(r.Shipping) {
			return r.Shipping
		}
		v = r.Version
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
	policy["local"] = []string{"./check"}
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

// The edits of the companions. Only repairList passes the local release check,
// so notes carries it too. The two changes merge without a conflict.
const (
	repairList = "sed -i 's/:-null/-/' list"
	writeNotes = repairList + "; echo notes >notes"
)

// A role brief and a Review packet both name their Design on one line.
var servedDesign = regexp.MustCompile(`(?:\\n|You direct )Design:? (\S+?),? generation`)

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

// directors takes the Director of every named Design, in whatever order they arrive.
func (p *deliveryProject) directors(t *testing.T, cause string, designs ...string) map[string]*deliveryPeer {
	t.Helper()
	peers := map[string]*deliveryPeer{}
	for range designs {
		peer := p.next(t, "Director", cause)
		peer.design = serves(t, peer)
		if peers[peer.design] != nil || !slices.Contains(designs, peer.design) {
			t.Fatalf("unexpected Director of %s", peer.design)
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
// the notes.
func companion(t *testing.T, e *deliveryPeer) {
	t.Helper()
	e.act(t, "companion", "relate", fields{
		"kind": "companion", "change": e.design + "-change", "withDesign": "notes", "withChange": "notes-change",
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
	for range 5 {
		p.role(t, batch, "Reviewer", "discovery").finish(t, "done", "Exercised the combination. No gaps.")
	}
	p.role(t, batch, "Reviewer", "materiality").finish(t, "done", "The combination works")
}

func members(b *v1.ShippingBatchView) string {
	names := make([]string, 0, len(b.GetBatch().GetMembers()))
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
	companion(t, list)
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
	companion(t, list)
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
	directors := p.directors(t, "released", "list", "notes")
	records := make([]*v1.Design, 0, 2)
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
		return d.Delivered != nil &&
			!slices.ContainsFunc(d.Invocations, func(i *v1.Invocation) bool { return i.State == "running" })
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
	companion(t, list)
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
	p.control(t, "longer", "shipping", fields{"text": "Wait an hour for companions", "waitSeconds": 3600})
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
	p.control(t, "hold", "shipping", fields{"text": "Not before I say so", "hold": true})
	p.control(t, "revoke", "grant", fields{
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
	p.control(t, "go", "shipping", fields{"text": "Go ahead", "withdraw": "hold"})
	p.queue(t, blocked("authority"))
	if _, err := os.Stat(p.target); !os.IsNotExist(err) || len(p.requests) != 0 {
		t.Fatal("something shipped or started without authority")
	}
	p.control(t, "again", "grant", fields{"candidate": "list-candidate", "destinations": []string{p.target}})
	shipper := p.role(t, "list", "Shipper", "accepted")
	if e := shipper.act(t, "install", "publish", p.target).GetEffect(); !e.GetConfirmed() {
		t.Fatalf("the open window and the grant should permit the write: %v", e)
	}
	shipper.finish(t, "released", "Installed")
	p.role(t, "list", "Director", "released")
}

// Two owners' decisions with one operation ID are two decisions. Ending one
// leaves the other, and an ended repository hold stays ended after the Design
// that ended it has closed.
func TestShippingSeparateHolds(t *testing.T) {
	p := newDeliveryProject(t)
	p.policy(t, p.together())
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	list := p.started(t, "list", "list")
	p.started(t, "notes", ".")
	instruct := func(design, op string, i fields) {
		t.Helper()
		if code, body := p.request(t, "Control", fields{
			"designId": design, "generation": 1, "operationId": op, "shipping": i,
		}); code != 200 {
			t.Fatal(body)
		}
	}
	hold := fields{"text": "Not yet", "hold": true}
	instruct("notes", "hold", hold)
	instruct("list", "hold", hold)
	instruct("notes", "go", fields{"text": "Notes can ship", "withdraw": "hold"})
	instruct("list", "freeze", fields{"text": "Nothing ships", "hold": true, "repository": true})
	p.accepted(t, list, repairList)
	held := func(want int) func(*v1.ShippingView) bool {
		return func(view *v1.ShippingView) bool {
			got := 0
			for _, e := range view.Targets[0].Ready {
				for _, b := range e.Blockers {
					if b.Kind == "hold" {
						got++
					}
				}
			}
			return len(view.Targets[0].Ready) == 1 && got == want
		}
	}
	p.queue(t, held(2))
	if code, body := p.request(t, "Control", fields{
		"designId": "notes", "generation": 1, "operationId": "typo",
		"shipping": fields{"text": "End it", "withdraw": "frezee"},
	}); code == 200 || !strings.Contains(body, "list/freeze") {
		t.Fatalf("an unknown instruction should be refused with those in force: %d %s", code, body)
	}
	instruct("notes", "thaw", fields{"text": "The freeze is over", "withdraw": "list/freeze"})
	p.queue(t, held(1))
	if code, body := p.request(t, "Control", fields{
		"designId": "notes", "generation": 1, "operationId": "drop", "execution": "EXECUTION_INTENT_WITHDRAWN",
	}); code != 200 {
		t.Fatal(body)
	}
	p.queue(t, held(1))
	instruct("list", "go", fields{"text": "List can ship", "withdraw": "hold"})
	p.role(t, "list", "Shipper", "accepted")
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

// Journey 3. An instruction or a relation puts a project without a policy in
// the queue. The grant names a destination and defines neither a publisher nor
// health checks, so nothing starts until a policy does. Ending what put the
// project there does not let its waiting work go around the queue.
func TestShippingMissingPolicy(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	list, notes := p.started(t, "list", "list"), p.started(t, "notes", ".")
	other := p.started(t, "other", ".")
	unpublished := func(b *v1.ShippingBlocker) bool {
		return b.Kind == "publisher" && strings.Contains(b.Detail, "no shipping policy")
	}
	ships := func(i *v1.Invocation) bool { return i.Role == "Shipper" }
	blocked := func(why string, ready ...string) {
		t.Helper()
		view := p.queue(t, func(view *v1.ShippingView) bool {
			return len(view.Targets) == 1 && len(view.Targets[0].Ready) == len(ready)
		})
		for _, e := range view.Targets[0].Ready {
			if !slices.Contains(ready, e.Covers[0].Design) || !slices.ContainsFunc(e.Blockers, unpublished) {
				t.Fatalf("%s: want %v to wait for a publisher: %v", why, ready, view)
			}
		}
		_, err := os.Stat(p.target)
		if len(view.Batches) != 0 || !os.IsNotExist(err) {
			t.Fatalf("%s: something shipped without a publisher: %v (%v)", why, view, err)
		}
		for _, id := range []string{"list", "notes", "other"} {
			if d := p.design(t, id); len(d.Releases) != 0 || slices.ContainsFunc(d.Invocations, ships) {
				t.Fatalf("%s: %s started a Release: %v", why, id, d.Releases)
			}
		}
	}
	companion(t, list)
	p.queue(t, func(view *v1.ShippingView) bool { return len(view.Targets) == 1 })
	p.accepted(t, notes, writeNotes)
	blocked("a relation of another Design", "notes")
	p.control(t, "urgent", "shipping", fields{"text": "Ship outside the window", "ignoreWindows": true})
	p.accepted(t, list, repairList)
	blocked("an instruction", "list", "notes")
	p.control(t, "normal", "shipping", fields{"text": "Nothing special", "withdraw": "urgent"})
	blocked("a withdrawn instruction", "list", "notes")
	p.control(t, "drop", "execution", "EXECUTION_INTENT_WITHDRAWN")
	blocked("a withdrawn Design", "notes")
	p.accepted(t, other, writeNotes)
	blocked("a later arrival", "notes", "other")
}

func checkMovedRefusal(t *testing.T, shipper *deliveryPeer, target, moved string) {
	t.Helper()
	if err := shipper.out.Encode(shipper.action("install", "publish", target)); err != nil {
		if errors.Is(err, unix.EPIPE) {
			return
		}
		t.Fatal(err)
	}
	var reply struct {
		Code   int
		Output string
	}
	if err := shipper.in.Decode(&reply); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, unix.ECONNRESET) {
			return
		}
		t.Fatal(err)
	}
	if reply.Code != 0 {
		// Reconciliation can retire the assignment before the peer pipe closes.
		// The caller verifies the replacement batch's base and absence of a write.
		if strings.HasPrefix(
			reply.Output,
			"failed_precondition: this execution cannot act on amended or reassigned work",
		) {
			return
		}
		t.Fatalf("publication request failed: %s", reply.Output)
	}
	if e := actResponse(t, reply.Output).GetEffect(); e.GetConfirmed() || !strings.Contains(e.GetUncertainty(), moved) {
		t.Fatalf("want a refusal naming the new base %s, got %v", moved, e)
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
	// Reconciliation may already have ended the Shipper. If it replies, verify the refusal.
	checkMovedRefusal(t, shipper, p.target, moved)
	e := p.next(t, "Engineer", "assembly conflict")
	e.design = serves(t, e)
	batch := p.queue(t, batches(2))
	if batch.Batches[0].Batch.State != "dissolved" || batch.Batches[1].Batch.Id != e.design ||
		batch.Batches[1].Batch.Base != moved ||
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

// gate makes a named pipe. A command that reads it stands still until the test
// writes a line, so a journey can act while the command runs.
func (p *deliveryProject) gate(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(p.root, name)
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// reached waits until a command reads the gate, and returns the end to answer.
func reached(t *testing.T, gate string) *os.File {
	t.Helper()
	f, err := os.OpenFile(gate, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func answer(t *testing.T, f *os.File, line string) {
	t.Helper()
	if _, err := fmt.Fprintln(f, line); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

// canary is a policy with two stages. The first stage's health check is given.
func (p *deliveryProject) canary(running fields, check fields) fields {
	first, second := local(p.target), local(p.extra)
	verify := fields{"running": running, "checks": []fields{check}, "deadlineSeconds": 60}
	first["verify"] = verify
	return fields{"stages": []fields{stage("canary", first), stage("everyone", second)}}
}

// Journey 5. The controller dies after it installed the canary and before it
// knew the result. It reads the destination back and installs nothing twice.
// A failed smoke journey then stops the expansion. The rollback needs its own
// approval, is verified by itself, and leaves the failed attempt on record.
func TestShippingCanaryRollback(t *testing.T) {
	p := newDeliveryProject(t)
	p.extra = p.target + "-everyone"
	old := "#!" + p.shell + "\necho '[null]'\n"
	for _, path := range []string{p.target, p.extra} {
		if err := os.WriteFile(path, []byte(old), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	gate := p.gate(t, "smoke")
	p.policy(t, p.canary(
		fields{"command": []string{p.target}},
		fields{
			"name":   "smoke",
			"argv":   []string{p.shell, "-c", "read line <" + gate + "; echo $line"},
			"expect": "ready",
		},
	))
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.accepted(t, p.started(t, "list", "list"), repairList)
	shipper := p.role(t, "list", "Shipper", "accepted")
	shipper.send(t, fields{"tool": "delivery_act", "lose": true, "input": fields{
		"generation": 1, "operationId": "first", "designId": "list", "publish": p.target,
	}})
	asked := reached(t, gate)
	installed, err := os.Stat(p.target)
	if err != nil {
		t.Fatal(err)
	}
	killOrreryd(t, daemon)
	asked.Close()
	daemon = p.startOrreryd(t, true)
	answer(t, reached(t, gate), "broken")
	stopped := p.queue(t, func(view *v1.ShippingView) bool {
		return len(view.Batches) == 1 && strings.Contains(view.Batches[0].Waiting, "stopped")
	}).Batches[0]
	again, err := os.Stat(p.target)
	if err != nil || !os.SameFile(installed, again) || len(stopped.Receipts) != 1 || stopped.Released ||
		stopped.Health != "failed" {
		t.Fatalf("want one canary receipt, read back once, and a stop: %v (%v)", stopped, err)
	}
	runs(t, p.extra, "[null]")

	p.control(t, "restore", "rollout", fields{
		"candidate": "list-candidate", "reason": "The smoke journey fails", "rollback": []string{p.target},
	})
	p.queue(t, func(view *v1.ShippingView) bool {
		return strings.Contains(view.Batches[0].Waiting, `approval "owner-rollback" is missing`)
	})
	runs(t, p.target, "[]")
	p.control(t, "approve", "shipping", fields{"text": "Roll it back", "approve": []string{"owner-rollback"}})
	d := p.await(t, "list", func(d *v1.Design) bool { return d.Releases[0].Failure == "restored" })
	runs(t, p.target, "[null]")
	attempts := d.Releases[0].Attempts
	if len(attempts) != 2 || attempts[0].Rollback || attempts[0].Health != "failed" || !attempts[0].Confirmed ||
		!attempts[1].Rollback || attempts[1].Health != "healthy" || d.Releases[0].Released {
		t.Fatalf("want the failed attempt and its verified rollback: %v", attempts)
	}
}

// Journey 5, the other causes. A process that kept running the earlier
// software and a check without a reading both stop the expansion.
func TestShippingCanaryUnverified(t *testing.T) {
	p := newDeliveryProject(t)
	stale, silent := p.target, p.target+"-silent"
	pid := filepath.Join(p.root, "pid")
	stepReadoptWrite(t, pid, strconv.Itoa(os.Getpid()))
	old, unread := local(stale), local(silent)
	old["verify"] = fields{
		"running": fields{"pidFile": pid}, "checks": []fields{{"name": "smoke", "argv": []string{stale}}},
		"deadlineSeconds": 60,
	}
	unread["verify"] = fields{
		"running": fields{"command": []string{silent}}, "deadlineSeconds": 60,
		"checks": []fields{{"name": "telemetry", "argv": []string{p.shell, "-c", "true"}, "expect": "ready"}},
	}
	p.policy(t, fields{"base": "refs/heads/main", "stages": []fields{
		stage("canary", old, unread), stage("everyone", local(stale+"-rest"), local(silent+"-rest")),
	}})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	for _, one := range []struct{ design, target, want string }{
		{"list", stale, "is running"}, {"notes", silent, "did not report"},
	} {
		p.accepted(t, p.started(t, one.design, ".", one.target, one.target+"-rest"), repairList)
		shipper := p.role(t, one.design, "Shipper", "accepted")
		e := shipper.act(t, "install", "publish", one.target).GetEffect()
		if !e.GetConfirmed() || !strings.Contains(e.GetUncertainty(), one.want) {
			t.Fatalf("%s: want a confirmed canary that is not verified: %v", one.design, e)
		}
		if _, err := os.Stat(one.target + "-rest"); !os.IsNotExist(err) {
			t.Fatalf("%s: expanded past an unverified canary", one.design)
		}
		if p.design(t, one.design).Releases[0].Released {
			t.Fatalf("%s: Released before every destination has it", one.design)
		}
	}
}

// Journey 6. Every destination has the software and one health criterion
// fails. The Release is Released and unhealthy, and the Design stays open. Once
// its Director fulfills it, a late event is recorded and starts nothing.
func TestShippingUnhealthyRelease(t *testing.T) {
	p := newDeliveryProject(t)
	p.extra = p.target + "-second"
	ready, hosted := filepath.Join(p.root, "ready"), p.gate(t, "hosted")
	first, second := local(p.target), local(p.extra)
	second["verify"] = fields{
		"running":         fields{"command": []string{p.extra}},
		"checks":          []fields{{"name": "database", "argv": []string{p.shell, "-c", "test -e " + ready}}},
		"deadlineSeconds": 60,
	}
	p.policy(t, fields{
		"stages": []fields{stage("all", first, second)},
		"hosted": []fields{{"id": "ci", "command": "read line <" + hosted + "; test \"$line\" = passed"}},
	})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.accepted(t, p.started(t, "list", "list"), repairList)
	shipper := p.role(t, "list", "Shipper", "accepted")
	shipper.act(t, "install", "publish", p.target)
	shipper.finish(t, "released", "Published to both. The database check fails.")
	director := p.role(t, "list", "Director", "released")
	d := p.design(t, "list")
	if r := d.Releases[0]; !r.Released || r.Health != "failed" || installs(d) != 2 || d.Delivered != nil {
		t.Fatalf("want Released, failed health and an open Design: %v", r)
	}
	if !strings.Contains(director.Prompt, "health failed") {
		t.Fatalf("the Director does not read the failure: %s", director.Prompt)
	}
	stepReadoptWrite(t, ready, "")
	p.control(t, "again", "rollout", fields{"candidate": "list-candidate", "reason": "The database is up"})
	d = p.design(t, "list")
	if d.Releases[0].Health != "healthy" || installs(d) != 2 {
		t.Fatalf("the second look should verify without installing: %v", d.Releases[0])
	}
	director.act(t, "delivered", "fulfill", fields{
		"releases": []string{"list-candidate"}, "explanation": "Both destinations run it and are healthy",
	})
	director.finish(t, "done", "Delivered")
	closed := p.await(t, "list", func(d *v1.Design) bool {
		return d.Delivered != nil && d.Invocations[len(d.Invocations)-1].State == "ended"
	})
	answer(t, reached(t, hosted), "failed")
	late := p.await(t, "list", func(d *v1.Design) bool {
		return slices.ContainsFunc(d.Observations, func(o *v1.Observation) bool { return o.Origin == "hosted" })
	})
	if len(late.Invocations) != len(closed.Invocations) || len(late.Notices) != len(closed.Notices) ||
		len(p.requests) != 0 || installs(late) != 2 {
		t.Fatalf("a late event restarted work: %v", late.Notices)
	}
}

// packaged is a project whose executable Git does not track.
func (p *deliveryProject) packaged(t *testing.T, artifact fields) []string {
	t.Helper()
	all := make([]string, 0, 3)
	all = append(all, p.target)
	for n := range 2 {
		dir := filepath.Join(p.root, "host-"+strconv.Itoa(n))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		all = append(all, filepath.Join(dir, "list"))
	}
	defined := make([]fields, 0, len(all))
	for _, path := range all {
		defined = append(defined, local(path))
	}
	p.extra = strings.Join(all[1:], " ")
	p.policy(t, fields{"artifact": artifact, "stages": []fields{stage("all", defined...)}})
	return all
}

// Journey 7. Three destinations have nothing of the software. The accepted
// package comes out of trusted storage once, and every destination runs it.
// Nothing is compiled or tested again.
func TestShippingTrustedPackage(t *testing.T) {
	p := newDeliveryProject(t)
	trusted := filepath.Join(p.root, "trusted")
	if err := os.Mkdir(trusted, 0o700); err != nil {
		t.Fatal(err)
	}
	content := "#!" + p.shell + "\necho \"[${1-}]\"\n"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	if err := os.WriteFile(filepath.Join(trusted, sum), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	all := p.packaged(t, fields{"configuration": "release", "trusted": trusted, "output": "dist/list"})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.packagedDesign(t)
	e.commit(t, repairList)
	e.act(t, "submit", "submit", fields{
		"id": "list-candidate", "package": fields{"digest": "sha256:" + sum, "size": len(content)},
	})
	e.finish(t, "ready", "The package was built from this revision")
	p.role(t, "list", "Reviewer", "candidate").finish(t, "accepted", "Conforms")
	p.shipsEverywhere(t, all, "sha256:"+sum, 0)
}

// Journey 7 without a package. The accepted source is built once for all three.
func TestShippingSharedBuild(t *testing.T) {
	p := newDeliveryProject(t)
	builds := filepath.Join(p.root, "builds")
	all := p.packaged(t, fields{
		"configuration": "release", "output": "dist/list",
		"build": "echo build >>" + builds + "; mkdir -p dist; cp list dist/list",
	})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.accepted(t, p.packagedDesign(t), repairList)
	p.shipsEverywhere(t, all, "", 1)
	if n := p.lines(t, "builds"); n != 1 {
		t.Fatalf("the source was built %d times", n)
	}
}

func (p *deliveryProject) packagedDesign(t *testing.T) *deliveryPeer {
	t.Helper()
	p.artifact = "dist/list"
	return p.started(t, "list", ".")
}

func (p *deliveryProject) shipsEverywhere(t *testing.T, all []string, digest string, builds uint32) {
	t.Helper()
	shipper := p.role(t, "list", "Shipper", "accepted")
	shipper.act(t, "install", "publish", all[0])
	shipper.finish(t, "released", "Every destination runs it")
	p.role(t, "list", "Director", "released")
	r := p.design(t, "list").Releases[0]
	if len(r.Attempts) != len(all) || !r.Released || r.Health != "healthy" || r.Builds != builds ||
		digest != "" && r.Digest != digest || p.lines(t, "checks") != 1 {
		t.Fatalf("want one package at every destination, %d builds and one check: %v", builds, r)
	}
	for n, e := range r.Attempts {
		if e.Digest != r.Digest || e.Health != "healthy" || !e.Confirmed {
			t.Fatalf("destination %d runs something else: %v", n, e)
		}
		runs(t, all[n], "[]")
	}
}

// Journey 8. Hosted CI is still running when an approved Release with passing
// local checks is deployed and verified. When it fails later, the responsible
// Engineer gets the failure with the revision it tested.
func TestShippingHostedFailure(t *testing.T) {
	p := newDeliveryProject(t)
	hosted := p.gate(t, "hosted")
	p.policy(t, fields{
		"stages": []fields{stage("local", local(p.target))},
		"hosted": []fields{
			{"id": "ci", "command": "read line <" + hosted + "; echo \"CI $line\"; test \"$line\" = passed"},
		},
	})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	revision := p.accepted(t, p.started(t, "list", "list"), repairList)
	shipper := p.role(t, "list", "Shipper", "accepted")
	if e := shipper.act(t, "install", "publish", p.target).GetEffect(); !e.GetConfirmed() || e.Health != "healthy" {
		t.Fatalf("pending hosted CI held the rollout: %v", e)
	}
	// Hosted CI starts from the publication and still runs while the Release completes.
	pending := reached(t, hosted)
	shipper.finish(t, "released", "Deployed while CI runs")
	director := p.role(t, "list", "Director", "released")
	view := p.shipping(t)
	if len(view.Hosted) != 1 || view.Hosted[0].State != "pending" || view.Hosted[0].Revision != revision {
		t.Fatalf("the owner should see CI pending for the running revision: %v", view.Hosted)
	}
	answer(t, pending, "failed")
	e := p.role(t, "list", "Engineer", "hosted check failed")
	if !strings.Contains(e.Prompt, revision) {
		t.Fatalf("the failure does not name the revision it tested: %s", e.Prompt)
	}
	d := p.design(t, "list")
	n := slices.IndexFunc(d.Observations, func(o *v1.Observation) bool { return o.Origin == "hosted" })
	if n < 0 || d.Observations[n].Revision != revision || d.Observations[n].GetExitCode() == 0 ||
		!d.Releases[0].Released || installs(d) != 1 {
		t.Fatalf("want the failed result beside an unchanged Release: %v", d.Observations)
	}
	director.finish(t, "blocked", "Waiting for the repair")
}

// Journey 8, the control. A failed required check on this host still blocks.
func TestShippingLocalFailure(t *testing.T) {
	p := newDeliveryProject(t)
	p.policy(t, fields{
		"stages": []fields{stage("local", local(p.target))}, "hosted": []fields{{"id": "ci", "command": "true"}},
	})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.started(t, "list", "list")
	e.commit(t, "sed -i 's/:-null/:-nothing/' list")
	e.act(t, "submit", "submit", fields{"id": "list-candidate"})
	e.finish(t, "ready", "Submitted")
	p.role(t, "list", "Reviewer", "candidate").finish(t, "accepted", "Conforms")
	p.role(t, "list", "Engineer", "shipping check failed")
	d := p.design(t, "list")
	if view := p.shipping(t); len(view.Batches) != 0 || len(view.Hosted) != 0 || len(d.Releases) != 0 {
		t.Fatalf("a failed required check started a Release: %v", view)
	}
}

// Journey 9. Two Candidates pass alone and fail only together: the notes read
// a field that the repaired list no longer prints. Nothing ships, the source
// acceptances stand, one Engineer corrects the combination, and it needs a
// verdict of its own. Asking again for acceptance starts nothing.
func TestShippingAbsentField(t *testing.T) {
	p := newDeliveryProject(t)
	policy := p.together()
	policy["interface"] = []fields{{
		"id": "reader", "command": "sh reader", "assertion": "The reader accepts a list without a value",
	}}
	p.policy(t, policy)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	list, notes := p.started(t, "list", "list"), p.started(t, "notes", ".")
	companion(t, list)
	first := p.accepted(t, list, repairList)
	second := p.accepted(t, notes, repairList+`; echo 'test "$(./list)" = "[null]"' >reader`)
	id := p.queue(t, batches(1)).Batches[0].Batch.Id
	for range 5 {
		p.role(t, id, "Reviewer", "discovery").finish(t, "done", "Exercised the combination")
	}
	p.role(t, id, "Reviewer", "materiality").finish(t, "done", "Nothing beyond the failed check")
	e := p.role(t, id, "Engineer", "shipping check failed")
	if _, err := os.Stat(p.target); !os.IsNotExist(err) || len(p.requests) != 0 {
		t.Fatal("published or started more than one correction")
	}
	for design, revision := range map[string]string{"list": first, "notes": second} {
		d := p.design(t, design)
		if d.Candidates[0].Revision != revision || len(d.Reviews) != 1 || d.Changes[0].Phase != "accepted" {
			t.Fatalf("the acceptance of %s changed: %v", design, d.Changes[0])
		}
	}
	e.commit(t, `echo 'test "$(./list)" = "[]"' >reader`)
	e.act(t, "submit", "submit", fields{"id": "agreed"})
	e.act(t, "ask", "request", "agreed")
	e.act(t, "ask-again", "request", "agreed")
	e.finish(t, "ready", "The reader accepts the empty list")
	p.closure(t, id)
	shipper := p.role(t, id, "Shipper", "accepted")
	host := p.design(t, id)
	if n := len(host.Candidates); n != 2 || len(host.Reviews) != 2 || len(host.Candidates[1].Checks) != 2 {
		t.Fatalf("want one new verdict and one run of each check: %v", host.Reviews)
	}
	shipper.act(t, "install", "publish", p.target)
	shipper.finish(t, "released", "Installed the repaired combination")
	p.directors(t, "released", "list", "notes")
}

// closure finishes the Review of a correction, whatever stages it needs.
func (p *deliveryProject) closure(t *testing.T, batch string) {
	t.Helper()
	for {
		r := p.next(t, "Reviewer", "")
		if r.design = serves(t, r); r.design != batch {
			t.Fatalf("want a Review of %s: %s", batch, r.Prompt)
		}
		if strings.Contains(r.Prompt, `\nCause: closure`) {
			r.finish(t, "accepted", "The repaired combination works")
			return
		}
		r.finish(t, "done", "Exercised the correction. No gaps.")
	}
}

// A planned Release gives its place to other work. The Shipper that ran for it
// is stopped and cannot come back. A new one ships what the plan then says.
func TestShippingSetAside(t *testing.T) {
	p := newDeliveryProject(t)
	p.policy(t, fields{
		"base": p.git(t, "symbolic-ref", "HEAD"), "stages": []fields{stage("local", local(p.target))},
	})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	list, notes := p.started(t, "list", "list"), p.started(t, "notes", ".")
	control := func(op string, action fields) (int, string) {
		t.Helper()
		action["designId"], action["generation"], action["operationId"] = "list", 1, op
		return p.request(t, "Control", action)
	}
	p.accepted(t, list, repairList+"; echo '# list' >>list")
	p.role(t, "list", "Shipper", "accepted")
	first := p.design(t, "list").Releases[0].Execution
	if code, body := control("hold", fields{"shipping": fields{"text": "Not yet", "hold": true}}); code != 200 {
		t.Fatal(body)
	}
	p.accepted(t, notes, writeNotes)
	shipper := p.role(t, "notes", "Shipper", "accepted")
	d := p.await(t, "list", func(d *v1.Design) bool {
		return slices.ContainsFunc(
			d.Invocations,
			func(i *v1.Invocation) bool { return i.Id == first && i.State == "ended" },
		)
	})
	if len(d.Releases) != 0 {
		t.Fatalf("the plan of the batch that was set aside is still there: %v", d.Releases)
	}
	if code, body := control("retry", fields{"retry": first}); code == 200 ||
		!strings.Contains(body, "current execution") {
		t.Fatalf("the earlier Shipper should be refused: %d %s", code, body)
	}

	shipper.act(t, "install", "publish", p.target)
	shipper.finish(t, "released", "Installed the notes")
	if code, body := control("go", fields{"shipping": fields{"text": "Go", "withdraw": "hold"}}); code != 200 {
		t.Fatal(body)
	}
	// The Director of notes and the new Shipper of list start in either order.
	for range 2 {
		peer := p.next(t, "", "")
		if peer.design = serves(t, peer); peer.design == "list" {
			shipper = peer
		}
	}
	if e := shipper.act(t, "install", "publish", p.target).GetEffect(); !e.GetConfirmed() || e.Health != "healthy" {
		t.Fatalf("the new plan was not carried out: %v", e)
	}
	if n := installs(p.design(t, "list"), p.design(t, "notes")); n != 2 {
		t.Fatalf("want one installation for each Design, got %d", n)
	}
}
