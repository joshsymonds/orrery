package integration_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// The caller has no live provider when the child ends. Only the completion
// can launch the replacement. Sending an owner message would mask a lost wake.
func TestWakeMove(t *testing.T) {
	p := newDeliveryProject(t)
	secret := p.destination(t)
	start, addr := portableController(t, p, secret)
	daemon := start()
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "Delegate a parser check here")
	child := p.wakeStep(t, d)
	p.yieldWake(t, d, "Delegated")
	source := holderPID(t, filepath.Join(filepath.Dir(p.dbPath), "holders", d.Session))
	wantExit(t, p.orrery(t, "session", "move", d.Session, "--host", "destination"), 0)

	inspect := func() *v1.Placement {
		t.Helper()
		out := p.orrery(t, "session", "inspect", d.Session)
		wantExit(t, out, 0)
		var placement v1.Placement
		if err := protojson.Unmarshal([]byte(out.stdout), &placement); err != nil {
			t.Fatal(err)
		}
		return &placement
	}
	waitGone(t, source)
	if move := inspect(); move.Phase != "pending" || move.GetActual().GetHost() != testHost ||
		move.GetDesired().GetHost() != "destination" {
		t.Fatal(move)
	}
	child.send(t, fields{"return": fields{"status": "done", "result": "checked while offline"}})
	rig := stepReadoptRig{f: p.engineFixture}
	if step := rig.awaitEnd(t, daemon, child.Session); step.End != "done" {
		t.Fatal(step)
	}
	if move := inspect(); move.Phase != "pending" || move.GetActual().GetHost() != testHost {
		t.Fatal(move)
	}
	p.assertGoalTurns(t, 2)
	wantExit(t, daemon.stop(t), 0)
	daemon = start()
	node := portableNode(t, p, addr, secret)
	defer func() { wantExit(t, node.stop(t), 0) }()
	t.Cleanup(func() { clearHolder(t, filepath.Join(p.root, "destination", "orrery", "holders", d.Session)) })
	waittest.Until(t, node.done, "destination report", func() bool {
		for _, report := range p.hostReports(t) {
			if report.Host == "destination" {
				return true
			}
		}
		return false
	})
	defer func() {
		if t.Failed() {
			t.Logf("placement after reconnect: %v", inspect())
		}
	}()
	next := p.wakeEvent(t, d.Session, "step_end", `id="step:`+child.Session+`"`, "checked while offline")
	p.yieldWake(t, next, "Received on destination")
	move := inspect()
	if move.Phase != "placed" || move.GetActual().GetHost() != "destination" ||
		move.GetActual().GetDir() != next.Cwd || next.Cwd == p.repo {
		t.Fatalf("unexpected placement for provider in %s: %v", next.Cwd, move)
	}
	peers, err := os.ReadFile(filepath.Join(p.root, "destination", "peers"))
	if err != nil || strings.TrimSpace(string(peers)) != d.Session {
		t.Fatalf("destination launches %q: %v", peers, err)
	}
	p.assertGoalTurns(t, 3)
}
