package integration_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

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
		if got := submitDesigns(
			t,
			peer,
			p.proposal(id, "AGREE", words),
		); !strings.Contains(
			got,
			"DESIGN_DECISION_AGREE",
		) {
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
}
