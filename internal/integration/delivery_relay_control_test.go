package integration_test

import (
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	"github.com/joshsymonds/vada/internal/waittest"
)

// Exercise the controller boundary from a process of a real remote session,
// including requests that the tool schema may have refused before dispatch.
func (d *deliveryPeer) relayControl(t *testing.T, procedure string, input fields) string {
	t.Helper()
	const call = `import http.client, os, socket, sys
c = http.client.HTTPConnection("localhost")
c.sock = socket.socket(socket.AF_UNIX)
c.sock.connect(os.path.join(os.path.dirname(os.environ["VADA_SOCKET"]), "sessions.sock"))
c.request("POST",sys.argv[1],sys.stdin.buffer.read(),{"Content-Type":"application/json",
    "Connect-Protocol-Version":"1","Vada-Session":os.environ["VADA_SESSION"]})
print(c.getresponse().read().decode())`
	return d.run(t, fields{"argv": []string{"python3", "-c", call, procedure}, "input": input}, true)
}

func TestRemoteConversationControl(t *testing.T) {
	p := newDeliveryProject(t)
	secret := p.destination(t)
	start, addr := portableController(t, p, secret)
	daemon := start()
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	node := portableNode(t, p, addr, secret)
	defer func() { wantExit(t, node.stop(t), 0) }()
	waittest.Until(t, node.done, "destination heartbeat", func() bool {
		for _, r := range p.hostReports(t) {
			if r.Host == "destination" {
				return true
			}
		}
		return false
	})

	const startWords = "Start the list work and stop at acceptance."
	out := p.vada(t, "session", "start", "--host", "destination", p.repo, startWords)
	wantExit(t, out, 0)
	d := p.startedConversation(t, strings.TrimSpace(out.stdout))
	a := p.proposal("list", "START", startWords)
	a["publication"] = "PUBLICATION_ACCEPTANCE_ONLY"
	if receipt := submitDesigns(t, d, a); !strings.Contains(receipt, "EXECUTION_INTENT_ACTIVE") {
		t.Fatal(receipt)
	}
	d.run(t, fields{"notice": true}, true)

	say := func(words string) {
		t.Helper()
		wantExit(t, p.vada(t, "session", "say", d.Session, words), 0)
		if text := d.run(t, fields{"notice": true}, true); !strings.Contains(text, words) {
			t.Fatal(text)
		}
	}
	const pause = "Pause work on list."
	say(pause)
	control := func(op, words, action, value string, allow bool) {
		t.Helper()
		raw := d.relayControl(t, enginev1connect.DeliveryControlProcedure, fields{
			"designId": "list", "generation": 1, "operationId": op, "expectedVersion": p.inspect(t, 0).Version,
			"ownerInstruction": words, action: value,
		})
		var reply struct {
			Code    string
			Version string
		}
		if err := json.Unmarshal([]byte(raw), &reply); err != nil {
			t.Fatalf("relay reply %s: %v", raw, err)
		}
		if allow {
			if reply.Version == "" || reply.Code != "" {
				t.Fatalf("expected an applied decision, got %s", raw)
			}
		} else if reply.Code != "permission_denied" && reply.Code != "failed_precondition" && reply.Code != "aborted" {
			t.Fatalf("expected refusal by controller, got %s", raw)
		}
	}
	control("stale", startWords, "execution", "EXECUTION_INTENT_WITHDRAWN", false)
	control("impersonate", pause, "message", "Ship other projects too", false)
	control("pause", pause, "execution", "EXECUTION_INTENT_PAUSED", true)
	control("repeat", pause, "execution", "EXECUTION_INTENT_ACTIVE", false)
	if s := p.inspect(t, 0).Design; s.Execution != v1.ExecutionIntent_EXECUTION_INTENT_PAUSED {
		t.Fatal("consumed message changed the pause", s)
	}
	placement := func() *v1.Placement {
		t.Helper()
		out := p.vada(t, "session", "inspect", d.Session)
		wantExit(t, out, 0)
		var state v1.Placement
		if err := protojson.Unmarshal([]byte(out.stdout), &state); err != nil {
			t.Fatal(err)
		}
		return &state
	}
	const words = "Move this conversation to " + testHost + "."
	say(words)
	say("Summarize progress on list.")
	before := placement()
	move := func(operation string) string {
		t.Helper()
		return d.relayControl(t, enginev1connect.SessionPlacementMoveProcedure, fields{
			"id": d.Session, "host": testHost, "operation": operation,
			"expectedGeneration": before.Generation, "ownerInstruction": words,
		})
	}
	raw := move("stale-move")
	var refusal struct{ Code, Message string }
	if err := json.Unmarshal([]byte(raw), &refusal); err != nil || refusal.Code != "failed_precondition" ||
		!strings.Contains(refusal.Message, "latest unused direct owner message") {
		t.Fatalf("expected stale instruction refusal, got %s", raw)
	}
	if after := placement(); after.Generation != before.Generation || after.Actual.Host != "destination" {
		t.Fatal("stale message moved the conversation", after)
	}

	say(words)
	raw = move("fresh-move")
	var reply v1.MoveResponse
	err := protojson.Unmarshal([]byte(raw), &reply)
	if err != nil || reply.GetPlacement().GetGeneration() != before.Generation+1 {
		t.Fatalf("expected an accepted move, got %s", raw)
	}
	after := placement()
	if after.Generation != before.Generation+1 || after.GetDesired().GetHost() != testHost ||
		after.Operation != "fresh-move" {
		t.Fatal("fresh move missing from placement", after)
	}
}
