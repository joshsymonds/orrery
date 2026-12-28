package integration_test

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/cli"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// receives gives the project's owner a disposable phone.
func (p *deliveryProject) receives(t *testing.T) *pushEndpoint {
	t.Helper()
	ep := newPushEndpoint(t)
	registerPush(t, filepath.Join(p.root, "state"), ep)
	roots := filepath.Join(p.root, "push-roots.pem")
	writeFile(t, roots, string(pem.EncodeToMemory(&pem.Block{
		Type: "CERTIFICATE", Bytes: ep.server.Certificate().Raw,
	})), 0o600)
	p.env = append(p.env, "SSL_CERT_FILE="+roots)
	return ep
}

// rings returns the next push that makes the phone ring. Clears and quiet
// alerts do not.
func (p *deliveryProject) rings(t *testing.T, phone *pushEndpoint) map[string]string {
	t.Helper()
	for {
		if note := nextNote(
			t,
			phone,
		); !p.isDirector(note["session"]) && note["kind"] != "clear" &&
			note["silent"] != "true" {
			return note
		}
	}
}

// inbox lists the owner's open alerts, as a client that connects now does.
func (p *deliveryProject) inbox(t *testing.T) []*orreryv1.Alert {
	t.Helper()
	res, err := enginev1connect.NewInboxClient(p.client, cli.SessionBaseURL).List(
		t.Context(), connect.NewRequest(&v1.InboxListRequest{
			Login: "owner@example.com", Device: "example-device", Request: new(orreryv1.InboxListRequest),
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	// Completed conversation turns have their own, unrelated session alerts.
	return slices.DeleteFunc(res.Msg.GetResponse().GetAlerts(), func(a *orreryv1.Alert) bool {
		return strings.HasPrefix(a.Key, "session:") && p.isDirector(strings.TrimPrefix(a.Key, "session:"))
	})
}

// owner runs one of the owner's delivery operations with the CLI.
func (p *deliveryProject) owner(t *testing.T, operation string, input fields) outcome {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return runCommand(t, "orrery", string(raw), p.env, "delivery", operation)
}

// stops defines two Designs that ship together, with a canary whose health
// check waits for the test. The destination after it can pick the canary's
// version up by itself.
func (p *deliveryProject) stops(t *testing.T) (gate string) {
	t.Helper()
	p.extra = p.target + "-everyone"
	for _, path := range []string{p.target, p.extra} {
		stepReadoptWrite(t, path, "#!"+p.shell+"\necho '[null]'\n")
		if err := os.Chmod(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	gate = p.gate(t, "smoke")
	first := local(p.target)
	first["verify"] = fields{
		"running": fields{"command": []string{p.target}},
		"checks": []fields{{
			"name": "smoke", "argv": []string{p.shell, "-c", "read line <" + gate + "; echo $line"}, "expect": "ready",
		}},
		// The check waits for the test, across a restart.
		"deadlineSeconds": 1800,
	}
	first["exposes"] = []fields{{"resource": p.extra, "how": "an ordinary switch"}}
	policy := p.together()
	policy["stages"] = []fields{stage("canary", first), stage("everyone", local(p.extra))}
	p.policy(t, policy)
	return gate
}

// unread waits until the command that read the gate has closed it, so that the next one to be reached is another.
func unread(t *testing.T, gate *os.File) {
	t.Helper()
	// Linux reports an error on the writing end once nobody holds the other.
	ends := []unix.PollFd{{Fd: int32(gate.Fd())}}
	for {
		_, err := unix.Poll(ends, int(time.Minute.Milliseconds()))
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil || ends[0].Revents&unix.POLLERR == 0 {
			t.Fatalf("the gate is still read: %v", err)
		}
		return
	}
}

// installing carries both Designs to the canary, whose health check has begun.
// With lose, the Shipper dies before the reply to its publication.
func (p *deliveryProject) installing(
	t *testing.T,
	gate string,
	lose bool,
) (id string, shipper *deliveryPeer, asked *os.File) {
	t.Helper()
	both := []string{p.target, p.extra}
	list, notes := p.started(t, "list", "list", both...), p.started(t, "notes", ".", both...)
	companion(t, list)
	p.accepted(t, list, repairList)
	p.accepted(t, notes, writeNotes)
	id = p.queue(t, batches(1)).Batches[0].Batch.Id
	p.verdict(t, id)
	shipper = p.role(t, id, "Shipper", "accepted")
	shipper.send(t, fields{"tool": "delivery_act", "lose": lose, "input": fields{
		"generation": 1, "operationId": "first", "designId": id, "publish": p.target,
	}})
	return id, shipper, reached(t, gate)
}

func stoppedAt(d *v1.Design, n int) bool {
	return len(d.Incidents) == n && d.Incidents[n-1].Resolved == 0 && d.Incidents[n-1].Alerted != 0
}

// A shared Release stops while its Shipper still runs, and the controller dies
// after it. The phone rings once. Both Directors start once, after the
// Shipper ended. An answer to the first stop is refused after the second, and
// the recovery is quiet.
func TestShippingIncidentAlert(t *testing.T) {
	p := newDeliveryProject(t)
	phone, gate := p.receives(t), p.stops(t)
	daemon := p.startOrreryd(t, true, "--push-host", "127.0.0.1")
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	id, shipper, asked := p.installing(t, gate, false)
	answer(t, asked, "password-example")
	var reply struct{ Code int }
	if err := shipper.in.Decode(&reply); err != nil || reply.Code != 0 {
		t.Fatalf("the canary was not installed: %v %v", reply, err)
	}

	note := p.rings(t, phone)
	first := p.await(t, id, func(d *v1.Design) bool { return stoppedAt(d, 1) }).Incidents[0]
	open := p.inbox(t)
	if len(open) != 1 || open[0].Id != first.Alert || note["id"] != first.Alert || open[0].Quiet {
		t.Fatalf("want one alert in the inbox and on the phone: %v %v", open, note)
	}
	for _, want := range []string{"list, notes", p.target, "Untouched: " + p.extra, "an ordinary switch"} {
		if !strings.Contains(open[0].Body, want) {
			t.Errorf("the alert misses %q: %s", want, open[0].Body)
		}
	}
	if strings.Contains(open[0].Body+note["summary"], "password-example") {
		t.Fatalf("a device got what the check printed: %s", open[0].Body)
	}
	if ship := p.design(t, id).Invocations; ship[len(ship)-1].State != "running" || first.Unattended {
		t.Fatalf("the alert should not wait for the Shipper: %v", first)
	}
	killOrreryd(t, daemon)
	daemon = p.startOrreryd(t, true, "--push-host", "127.0.0.1")
	shipper.finish(t, "blocked", "The canary is unhealthy")
	directors := p.directors(t, "release stopped", "list", "notes")
	for design, director := range directors {
		linked := p.design(t, design).Incidents
		if len(linked) != 1 || linked[0].Id != first.Id || !strings.Contains(director.Prompt, first.Id) {
			t.Fatalf("%s does not link the incident: %v %s", design, linked, director.Prompt)
		}
		read := director.run(t, fields{"tool": "delivery_director_inspect", "input": fields{
			"designId": design, "part": "releases",
		}}, true)
		if !strings.Contains(read, first.Id) || !strings.Contains(read, p.extra) {
			t.Fatalf("the Director's tool does not show the incident: %s", read)
		}
		director.finish(t, "done", "The owner decides")
	}

	again := fields{"candidate": first.Candidate, "reason": "Look again", "incident": first.Id}
	decided := make(chan struct{})
	go func() {
		defer close(decided)
		p.owner(t, "control", fields{"designId": id, "operationId": "again", "generation": "1", "rollout": again})
	}()
	answer(t, reached(t, gate), "still broken")
	<-decided
	second := p.await(t, id, func(d *v1.Design) bool { return stoppedAt(d, 2) }).Incidents[1]
	// The kill can fall between a push and its receipt. The next daemon then sends the first alert again, under its ID.
	if note = p.rings(t, phone); note["id"] == first.Alert {
		note = p.rings(t, phone)
	}
	if note["id"] != second.Alert || second.Id == first.Id {
		t.Fatalf("the second stop needs an alert of its own: %v", note)
	}
	for _, director := range p.directors(t, "release stopped", "list", "notes") {
		director.finish(t, "done", "The owner decides again")
	}
	stale := p.owner(t, "control", fields{"designId": id, "operationId": "stale", "generation": "1", "rollout": again})
	if stale.code == 0 || !strings.Contains(stale.stderr, "over") {
		t.Fatalf("an answer to an earlier stop was accepted: %+v", stale)
	}
	runs(t, p.extra, "[null]")

	again["incident"] = second.Id
	decided = make(chan struct{})
	go func() {
		defer close(decided)
		p.owner(t, "control", fields{"designId": id, "operationId": "repaired", "generation": "1", "rollout": again})
	}()
	asked = reached(t, gate)
	if _, err := fmt.Fprintln(asked, "ready"); err != nil {
		t.Fatal(err)
	}
	unread(t, asked)
	// The canary is looked at once more before the later stage writes.
	before := reached(t, gate)
	runs(t, p.extra, "[null]")
	answer(t, before, "ready")
	<-decided
	p.directors(t, "released", "list", "notes")
	p.await(t, "notes", func(d *v1.Design) bool {
		return len(d.Incidents) == 2 && d.Incidents[1].Recovered
	})
	p.await(t, id, func(d *v1.Design) bool { return d.Incidents[1].Settled != 0 })
	runs(t, p.extra, "[]")
	if open = p.inbox(t); len(open) != 1 || !open[0].Quiet || !strings.Contains(open[0].Title, "recovered") {
		t.Fatalf("want only a quiet recovery: %v", open)
	}
	view := p.owner(t, "inspect", fields{"designId": "list", "part": "releases"})
	shown := new(v1.InspectResponse)
	if err := protojson.Unmarshal([]byte(view.stdout), shown); err != nil || len(shown.Design.GetIncidents()) != 2 {
		t.Fatalf("the CLI does not show both incidents: %v %+v", err, view)
	}
	for len(phone.requests) > 0 {
		if late := nextNote(
			t,
			phone,
		); !p.isDirector(late["session"]) && late["kind"] != "clear" &&
			late["silent"] != "true" {
			t.Fatalf("the phone rang again: %v", late)
		}
	}
}

// The controller is gone while it activates. The owner is told once by a watch
// that needs nothing from it; that watch is driven for real in
// delivery_fleet_test.go, not here. This test supplies the incident ID that
// report would carry. The controller comes back, learns of that delivery, and
// files the stop it then finds under the same incident without a page. The
// report alone starts no restoration.
func TestShippingIncidentOutage(t *testing.T) {
	p := newDeliveryProject(t)
	phone, gate := p.receives(t), p.stops(t)
	daemon := p.startOrreryd(t, true, "--push-host", "127.0.0.1")
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	id, _, asked := p.installing(t, gate, true)
	// The owner's report carries the identity that a stop of this effect will have.
	release := p.design(t, id).Releases[0]
	incident := release.Attempts[0].OperationId + "/stopped/0"
	killOrreryd(t, daemon)
	asked.Close()
	if _, err := p.client.Get("http://localhost/"); err == nil {
		t.Fatal("the controller still answers")
	}

	daemon = p.startOrreryd(t, true, "--push-host", "127.0.0.1")
	asked = reached(t, gate)
	for _, op := range []string{"watch", "watch-again"} {
		wantExit(
			t,
			p.owner(
				t,
				"control",
				fields{"designId": id, "operationId": op, "generation": "1", "deliveredElsewhere": fields{
					"incident": incident, "candidate": release.Candidate, "route": "example-watch",
					"detail": "the controller does not answer", "delivered": "1700000000000",
				}},
			),
			0,
		)
	}
	// The health check still runs, so the outcome is unknown.
	d := p.design(t, id)
	if len(d.Incidents) != 1 || d.Incidents[0].Condition != "unreported" || len(d.Incidents[0].Actions) != 0 ||
		len(d.Releases[0].Attempts) != 1 {
		t.Fatalf("a lost connection decided something: %v", d.Incidents)
	}
	runs(t, p.target, "[]")
	answer(t, asked, "broken")
	d = p.await(t, id, func(d *v1.Design) bool { return d.Incidents[0].Condition == "stopped" && stoppedAt(d, 1) })
	if i := d.Incidents[0]; len(d.Incidents) != 1 || i.Id != incident || i.Elsewhere.GetRoute() != "example-watch" ||
		!slices.ContainsFunc(i.Actions, func(a *v1.IncidentAction) bool { return a.Name == "restore" }) {
		t.Fatalf("want the watch's incident with the owner's choices: %v", d.Incidents)
	}
	if open := p.inbox(t); len(open) != 1 || open[0].Id != d.Incidents[0].Alert || !open[0].Quiet {
		t.Fatalf("want one quiet record: %v", open)
	}
	for len(phone.requests) > 0 {
		if note := nextNote(t, phone); !p.isDirector(note["session"]) {
			t.Fatalf("unexpected page %v", note)
		}
	}
	if len(d.Releases[0].Attempts) != 1 {
		t.Fatalf("want no restoration and no second page: %v", d.Releases[0].Attempts)
	}
	runs(t, p.target, "[]")
}
