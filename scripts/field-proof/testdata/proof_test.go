package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	engine "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	api "github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/waittest"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestFieldProof(t *testing.T) {
	p := newDeliveryProject(t)
	secret := p.destination(t)
	start, addr := portableController(t, p, secret)
	daemon := start()
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	node := portableNode(t, p, addr, secret)
	defer func() { wantExit(t, node.stop(t), 0) }()
	waittest.Until(t, node.done, "destination report", func() bool {
		for _, r := range p.hostReports(t) {
			if r.Host == "destination" {
				return true
			}
		}
		return false
	})
	serve := startBinary(t, vadaExe, p.env, "-L", p.server, "serve", "--listen", loopbackListen(t), "--allow-login", exampleLogin, "--fleet-secret", secret)
	defer func() { wantExit(t, serve.stop(t), 0) }()
	base := "http://" + serve.serveAddr(t)
	registerServeDevices(t, base, exampleLogin)

	ids := map[string]string{}
	for _, name := range []string{"list", "lists"} {
		words := "Agree to keep " + name + " empty."
		d := p.conversation(t, words)
		if got := submitDesigns(t, d, p.proposal(name, "AGREE", words)); !strings.Contains(got, "DESIGN_DECISION_AGREE") {
			t.Fatal(got)
		}
		ids[name] = d.Session
		d.send(t, fields{"prose": "Decision for " + name + " was an empty array."})
		p.waitForHistory(t, d.Session, turnDone)
	}
	if ids["list"] == ids["lists"] {
		t.Fatal(ids)
	}
	check := func() {
		for name, id := range ids {
			got := p.design(t, name).DirectorSession
			t.Logf("design=%s binding=%s peer=%s", name, got, id)
			if got != id {
				t.Fatal("binding changed")
			}
		}
	}
	check()
	control := api.NewControlClient(&http.Client{}, base)
	id := ids["list"]
	for i, question := range []string{"Why did we pick an empty array?", "Does that decision still hold after moving?"} {
		if i == 1 {
			wantExit(t, p.vada(t, "session", "move", id, "--host", "destination"), 0)
			t.Cleanup(func() { clearHolder(t, filepath.Join(p.root, "destination", "vada", "holders", id)) })
			waittest.Until(t, node.done, "moved Director", func() bool {
				out := p.vada(t, "session", "inspect", id)
				wantExit(t, out, 0)
				var placement engine.Placement
				if err := protojson.Unmarshal([]byte(out.stdout), &placement); err != nil {
					t.Fatal(err)
				}
				if placement.GetActual().GetHost() != "destination" {
					return false
				}
				t.Log(out.stdout)
				return true
			})
			check()
		}
		proofWatch(t, base, id, "Decision for list was an empty array.")
		req := &v1.SayRequest{Id: id, Text: question, PromptId: fmt.Sprintf("%032x", i+1)}
		t.Log(req)
		if _, err := control.Say(t.Context(), guardedRequest(req)); err != nil {
			t.Fatal(err)
		}
		d := p.startedConversation(t, id)
		t.Logf("recipient=%s prompt=%s", d.Session, d.Prompt)
		if !strings.Contains(d.Prompt, question) {
			t.Fatal("wrong reply")
		}
		answer := fmt.Sprintf("List answer %d", i)
		d.send(t, fields{"prose": answer})
		p.waitForHistory(t, id, turnDone)
		proofWatch(t, base, id, answer)
	}
	peers, err := os.ReadFile(filepath.Join(p.root, "destination", "peers"))
	if err != nil || strings.TrimSpace(string(peers)) != id {
		t.Fatalf("destination peers %s %v", peers, err)
	}
	t.Logf("destination launched %s", peers)
	p.assertGoalTurns(t, 4)
	proofOrdinary(t, p, base)
}

func proofWatch(t *testing.T, base, id, decision string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream, err := api.NewSessionsClient(&http.Client{}, base).WatchConversation(ctx, guardedRequest(&v1.SessionsWatchConversationRequest{Id: id, Limit: 50}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() {
		t.Fatal(stream.Err())
	}
	delta := stream.Msg()
	t.Logf("watch=%s transcript=%s seq=%d want=%q", id, delta.Transcript, delta.Seq, decision)
	if delta.Transcript != id || !delta.Reset || !strings.Contains(delta.String(), decision) {
		t.Fatal(delta)
	}
}

func proofOrdinary(t *testing.T, p *deliveryProject, base string) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../../scripts/field-proof/testdata/busy.py")
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(p.root, "busy.jsonl")
	writeFile(t, p.fakeClaude, fmt.Sprintf("#!%s\nexec %q %q %q\n", p.shell, python, script, log), 0700)
	req := &v1.StartRequest{Id: "1234567890abcdef1234567890abcdef", Prompt: "List the choices.", Dir: p.repo, Host: testHost, Harness: "claude"}
	data, err := protojson.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("start %s", data)
	// Suppress the successful response before Connect can decode it.
	lost := api.NewControlClient(dropStart{t}, base)
	if _, err = lost.Start(t.Context(), guardedRequest(req)); err == nil || !strings.Contains(err.Error(), "lost receipt") {
		t.Fatal(err)
	}
	var replay v1.StartRequest
	if err = protojson.Unmarshal(data, &replay); err != nil {
		t.Fatal(err)
	}
	control := api.NewControlClient(&http.Client{}, base)
	result, err := control.Start(t.Context(), guardedRequest(&replay))
	if err != nil || result.Msg.Id != req.Id {
		t.Fatal(result, err)
	}
	t.Logf("replayed %s receipt %s", &replay, result.Msg)
	follow := &v1.SayRequest{Id: req.Id, Text: "Compare the choices.", PromptId: "2234567890abcdef1234567890abcdef"}
	t.Log(follow)
	if _, err = control.Say(t.Context(), guardedRequest(follow)); err != nil {
		t.Fatal(err)
	}
	stop, err := control.Interrupt(t.Context(), guardedRequest(&v1.InterruptRequest{Id: req.Id}))
	if err != nil {
		t.Fatal(err)
	}
	events, err := os.ReadFile(log)
	t.Logf("busy peer %s interrupt %s", events, stop.Msg)
	if err != nil || len(stop.Msg.Texts) != 1 || stop.Msg.Texts[0] != follow.Text {
		t.Fatal("wrong cancellation", err)
	}
	lines := strings.Split(strings.TrimSpace(string(events)), "\n")
	if len(lines) != 4 {
		t.Fatal("expected one launch, two prompts and interrupt")
	}
	for i, line := range lines {
		var e struct {
			Session, Cwd string
			Event        struct{ Type, UUID string }
		}
		if json.Unmarshal([]byte(line), &e) != nil || e.Session != req.Id || e.Cwd != req.Dir || e.Event.Type != []string{"launch", "user", "user", "control_request"}[i] || !strings.Contains(line, []string{"", req.Prompt, follow.Text, "interrupt"}[i]) {
			t.Fatal(line)
		}
	}
}

type dropStart struct{ t *testing.T }

func (d dropStart) Do(req *http.Request) (*http.Response, error) {
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var receipt fields
	if err = json.NewDecoder(res.Body).Decode(&receipt); err != nil || res.StatusCode != 200 {
		return nil, fmt.Errorf("start %d %v %v", res.StatusCode, receipt, err)
	}
	d.t.Logf("discarding accepted receipt %v", receipt)
	return nil, fmt.Errorf("lost receipt")
}
