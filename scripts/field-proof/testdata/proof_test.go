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

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	engine "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	api "github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/waittest"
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
	serve := startBinary(
		t,
		vadaExe,
		p.env,
		"-L",
		p.server,
		"serve",
		"--listen",
		loopbackListen(t),
		"--allow-login",
		exampleLogin,
		"--fleet-secret",
		secret,
	)
	defer func() { wantExit(t, serve.stop(t), 0) }()
	base := "http://" + serve.serveAddr(t)
	registerServeDevices(t, base, exampleLogin)

	ids := map[string]string{}
	for _, name := range []string{"list", "lists"} {
		words := "Agree to represent " + name + " as an empty array."
		d := p.conversation(t, words)
		if got := submitDesigns(
			t,
			d,
			p.proposal(name, "AGREE", words),
		); !strings.Contains(
			got,
			"DESIGN_DECISION_AGREE",
		) {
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
	driver := openProofDriver(t, p, base, ids)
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
		proofWatch(t, base, id, "Agree to represent list as an empty array.")
		req := &v1.SayRequest{Id: id, Text: question, PromptId: fmt.Sprintf("%032x", i+1)}
		if driver != nil {
			r := driver.step(t, "reply", fields{"session": id, "text": question, "moved": i == 1})
			if r.Watch != id {
				t.Fatal("wrong browser watch", r)
			}
			req.PromptId = r.PromptID
		} else if _, err := control.Say(t.Context(), guardedRequest(req)); err != nil {
			t.Fatal(err)
		}
		t.Log(req)
		d := p.startedConversation(t, id)
		t.Logf("recipient=%s prompt=%s", d.Session, d.Prompt)
		if !strings.Contains(d.Prompt, question) {
			t.Fatal("wrong reply")
		}
		answer := fmt.Sprintf("List answer %d", i)
		d.send(t, fields{"prose": answer})
		p.waitForHistory(t, id, turnDone)
		proofWatch(t, base, id, question)
	}
	peers, err := os.ReadFile(filepath.Join(p.root, "destination", "peers"))
	if err != nil || strings.TrimSpace(string(peers)) != id {
		t.Fatalf("destination peers %s %v", peers, err)
	}
	t.Logf("destination launched %s", peers)
	p.assertGoalTurns(t, 4)
	proofOrdinary(t, p, base, driver)
	if driver != nil {
		driver.step(t, "close", fields{})
		if err := driver.cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	p.assertGoalTurns(t, 4)
}

func proofWatch(t *testing.T, base, id, decision string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream, err := api.NewSessionsClient(&http.Client{}, base).
		WatchConversation(ctx, guardedRequest(&v1.SessionsWatchConversationRequest{Id: id, Limit: 50}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() {
		t.Fatal(stream.Err())
	}
	delta := stream.Msg()
	t.Logf("watch=%s transcript=%s seq=%d want=%q", id, delta.Transcript, delta.Seq, decision)
	for _, item := range delta.Items {
		if delta.Transcript == id && delta.Reset_ && item.Kind == "prompt" && item.Text == decision {
			return
		}
	}
	t.Fatal(delta)
}

func proofOrdinary(t *testing.T, p *deliveryProject, base string, driver *proofDriver) {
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
	req := &v1.StartRequest{
		Id:      "1234567890abcdef1234567890abcdef",
		Prompt:  "List the choices.",
		Dir:     p.repo,
		Host:    testHost,
		Harness: "claude",
	}
	var texts []string
	const followText = "Compare the choices."
	if driver != nil {
		r := driver.step(
			t,
			"start",
			fields{"dir": p.repo, "host": testHost, "prompt": req.Prompt, "harness": req.Harness},
		)
		if r.Accepted == "" || r.Accepted != r.Replayed {
			t.Fatal("wrong replay", r)
		}
		req.Id = r.Accepted
		driver.step(t, "queue", fields{"session": req.Id, "text": followText})
		texts = driver.step(t, "interrupt", fields{"session": req.Id}).Texts
	} else {
		texts = proofReplay(t, req, base, followText)
	}
	events, err := os.ReadFile(log)
	t.Logf("busy peer %s interrupt %q", events, texts)
	if err != nil || len(texts) != 1 || texts[0] != followText {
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
		if json.Unmarshal([]byte(line), &e) != nil || e.Session != req.Id || e.Cwd != req.Dir ||
			e.Event.Type != []string{"launch", "user", "user", "control_request"}[i] ||
			!strings.Contains(line, []string{"", req.Prompt, followText, "interrupt"}[i]) {
			t.Fatal(line)
		}
	}
}

type dropStart struct {
	t  *testing.T
	id string
}

func (d dropStart) Do(req *http.Request) (*http.Response, error) {
	req.Header.Set("Accept-Encoding", "identity")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var receipt fields
	if err = json.NewDecoder(res.Body).Decode(&receipt); err != nil || res.StatusCode != 200 || receipt["id"] != d.id {
		return nil, fmt.Errorf("start %d %v %v", res.StatusCode, receipt, err)
	}
	d.t.Logf("discarding accepted receipt %v", receipt)
	return nil, fmt.Errorf("lost receipt")
}

// The optional driver is one process for the entire browser journey.
// Its only control channel is a pair of pipes. See hooks.d.ts.
type proofDriver struct {
	cmd     *exec.Cmd
	send    *json.Encoder
	receive *json.Decoder
}

func openProofDriver(t *testing.T, p *deliveryProject, base string, ids map[string]string) *proofDriver {
	name := os.Getenv("FIELD_PROOF_DRIVER")
	if name == "" {
		return nil
	}
	if !filepath.IsAbs(name) {
		t.Fatal("FIELD_PROOF_DRIVER must be absolute")
	}
	cmd := exec.CommandContext(t.Context(), name)
	cmd.Dir = filepath.Join(p.root, "home")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + cmd.Dir, "TMPDIR=" + p.root}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	d := &proofDriver{cmd, json.NewEncoder(in), json.NewDecoder(out)}
	d.step(t, "open", fields{"base": base, "login": exampleLogin, "host": testHost, "dir": p.repo, "bindings": ids})
	return d
}

type proofReceipt struct {
	Watch, Session, PromptID, Accepted, Replayed string
	Texts                                        []string
}

func (d *proofDriver) step(t *testing.T, stage string, params fields) proofReceipt {
	t.Helper()
	params["stage"] = stage
	if err := d.send.Encode(params); err != nil {
		t.Fatal(err)
	}
	var r proofReceipt
	if err := d.receive.Decode(&r); err != nil {
		t.Fatal(stage, err)
	}
	t.Logf("browser %s %+v", stage, r)
	if id, ok := params["session"]; ok && r.Session != id {
		t.Fatal("wrong session", r)
	}
	if (stage == "reply" || stage == "queue") && r.PromptID == "" {
		t.Fatal("missing prompt ID")
	}
	return r
}

func proofReplay(t *testing.T, req *v1.StartRequest, base, followText string) []string {
	data, err := protojson.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(t.TempDir(), "pending.json")
	writeFile(t, pending, string(data), 0600)
	t.Logf("start %s", data)
	lost := api.NewControlClient(dropStart{t, req.Id}, base, connect.WithProtoJSON())
	if _, err = lost.Start(
		t.Context(),
		guardedRequest(req),
	); err == nil ||
		!strings.Contains(err.Error(), "lost receipt") {
		t.Fatal(err)
	}
	return proofReload(t, pending, base, followText, req.Id)
}

func proofReload(t *testing.T, pending, base, followText, id string) []string {
	data, err := os.ReadFile(pending)
	if err != nil {
		t.Fatal(err)
	}
	var replay v1.StartRequest
	if err = protojson.Unmarshal(data, &replay); err != nil {
		t.Fatal(err)
	}
	control := api.NewControlClient(&http.Client{}, base)
	result, err := control.Start(t.Context(), guardedRequest(&replay))
	if err != nil || result.Msg.Id != id {
		t.Fatal(result, err)
	}
	t.Logf("replayed %s receipt %s", &replay, result.Msg)
	follow := &v1.SayRequest{Id: id, Text: followText, PromptId: "2234567890abcdef1234567890abcdef"}
	t.Log(follow)
	if _, err = control.Say(t.Context(), guardedRequest(follow)); err != nil {
		t.Fatal(err)
	}
	stop, err := control.Interrupt(t.Context(), guardedRequest(&v1.InterruptRequest{Id: id}))
	if err != nil {
		t.Fatal(err)
	}
	return stop.Msg.Texts
}
