package integration_test

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	api "github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
)

// Two ordinary conversations have the same opening words and directory.
// Follow only the binding exposed to an authorized public client.
func TestFieldDirectorRecipient(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	serve, base := startAPIServe(t, p.env, p.server)
	defer func() { wantExit(t, serve.stop(t), 0) }()
	registerServeDevices(t, base, exampleLogin)
	const words = "Agree on rendering lists as JSON without starting work."
	first := p.conversation(t, words)
	second := p.conversation(t, words)
	for id, peer := range map[string]*deliveryPeer{"list": first, "lists": second} {
		got := submitDesigns(t, peer, p.proposal(id, "AGREE", words))
		if !strings.Contains(got, "DESIGN_DECISION_AGREE") {
			t.Fatal(got)
		}
	}
	sessions := api.NewSessionsClient(&http.Client{}, base)
	rows, err := sessions.ListHeadless(t.Context(), guardedRequest(&v1.ListHeadlessRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var recipient string
	for _, row := range rows.Msg.Sessions {
		if slices.Contains(row.DirectorDesignIds, "lists") {
			if recipient != "" || row.Id != second.Session || row.Id == first.Session {
				t.Fatal(row)
			}
			recipient = row.Id
		}
	}
	if recipient == "" {
		t.Fatal("missing Director binding")
	}
	stream, err := sessions.WatchConversation(
		t.Context(),
		guardedRequest(&v1.SessionsWatchConversationRequest{Id: recipient, Limit: 1}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() || stream.Msg().GetState().GetSession().GetId() != second.Session {
		t.Fatalf("wrong thread: %v %v", stream.Msg(), stream.Err())
	}
	const question = "Why did we choose JSON for lists?"
	promptCount := func(peer *deliveryPeer) int {
		return promptsStoredWith(t, p.historyOf(t, peer.Session), "")
	}
	beforeFirst, beforeSecond := promptCount(first), promptCount(second)
	inbox := api.NewInboxClient(&http.Client{}, base)
	_, err = inbox.Send(t.Context(), guardedRequest(&v1.InboxSendRequest{Message: &v1.ClientMessage{
		Id:        "ask-about-lists",
		DeviceSeq: 1,
		Body:      &v1.ClientMessage_Say{Say: &v1.SayRequest{Id: recipient, Text: question}},
	}}))
	if err != nil {
		t.Fatal(err)
	}
	if got := second.run(t, fields{"notice": true}, true); !strings.Contains(got, question) {
		t.Fatal(got)
	}
	firstDelta, secondDelta := promptCount(first)-beforeFirst, promptCount(second)-beforeSecond
	if firstDelta != 0 || secondDelta != 1 {
		t.Fatalf("new prompts for list and lists = (%d, %d), want (0, 1)", firstDelta, secondDelta)
	}
}

// After discovery, even the approved absolute path can become a link.
// Refuse before recording the opener, then allow the same ID once corrected.
func checkFieldStart(t *testing.T, host api.HostClient, control api.ControlClient, id, dir, key string) {
	t.Helper()
	path := filepath.Join(dir, "approved")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	resolved, err := host.ResolveProject(t.Context(), guardedRequest(&v1.ResolveProjectRequest{
		Host: "destination", Dir: path,
	}))
	if err != nil || resolved.Msg.Dir != path || resolved.Msg.RepositoryId == "" || resolved.Msg.RepositoryId == key {
		t.Fatalf("expected distinct project: %v, %v", resolved, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, path); err != nil {
		t.Fatal(err)
	}
	start := func(folder, expected string) error {
		t.Helper()
		res, err := control.Start(t.Context(), guardedRequest(&v1.StartRequest{
			Id: id, Host: "destination", Dir: folder, Prompt: "hello", ExpectedRepositoryId: expected,
		}))
		if err == nil && res.Msg.Id != id {
			t.Fatalf("got %q, want %q", res.Msg.Id, id)
		}
		return err
	}
	if err := start(path, resolved.Msg.RepositoryId); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("retargeted directory: %v", err)
	}
	if err := start(path, key); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("canonical directory changed within selected project: %v", err)
	}
	if err := start(dir, resolved.Msg.RepositoryId); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("wrong project at unchanged path: %v", err)
	}
	if err := start(dir, key); err != nil {
		t.Fatal(err)
	}
	if err := start(path, resolved.Msg.RepositoryId); err != nil {
		t.Fatalf("accepted ID must replay before fresh admission: %v", err)
	}
}

// Only the destination has a subscription. Use the running nodes and the
// same host and path choices as the starts checked by TestSessionDefaultPlacement.
func checkFieldDiscovery(t *testing.T, p *deliveryProject, host api.HostClient, dir string) map[string]string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "vada", "agy-home"), 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(
		t,
		filepath.Join(dir, "bin", "agy"),
		"#!"+p.shell+"\n[ \"$*\" = models ] && echo gemini-4-neon-high\n",
		0700,
	)
	keys := map[string]string{}
	for name, path := range map[string]string{testHost: p.repo, "destination": dir} {
		models, err := host.ConversationModels(t.Context(), guardedRequest(&v1.ConversationModelsRequest{Host: name}))
		if err != nil {
			t.Fatal(err)
		}
		groups := models.Msg.Groups
		if len(groups) != 3 || groups[1].Harness != "antigravity" || !groups[2].Unavailable {
			t.Fatal(groups)
		}
		if name == testHost {
			if !groups[1].Unavailable {
				t.Fatal("destination inventory on controller", groups)
			}
		} else if len(groups[1].Models) != 1 || groups[1].Models[0].Id != "gemini-4-neon-high" || groups[1].Models[0].Preset {
			t.Fatal(groups)
		}
		target, err := host.ResolveProject(
			t.Context(),
			guardedRequest(&v1.ResolveProjectRequest{Host: name, Dir: path}),
		)
		if err != nil || target.Msg.Dir != path || target.Msg.RepositoryId == "" {
			t.Fatalf("%s: %v, %v", name, target, err)
		}
		keys[name] = target.Msg.RepositoryId
	}
	if keys[testHost] == keys["destination"] {
		t.Fatal(keys)
	}
	return keys
}
