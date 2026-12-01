package push

import (
	"context"
	"maps"
	"net/http"
	"strconv"
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
)

// designDesign and the other design names below are synthetic design keys in the form the engine records them.
const (
	designDesign   = "synthetic-design"
	designEpic     = "synthetic-design-epic"
	designContract = "synthetic-contract"
	designQuestion = "Q1"
	designStep     = "synthetic-step"
)

func TestPushDesignKeyPayloadNotificationCarriesEveryKey(t *testing.T) {
	t.Parallel()
	ep := newPubEndpoint(t, http.StatusOK)
	p := newPubPublisher(t, ep.srv.Client(), ep)

	n := pubNotification("synthetic question?")
	n.Design = designDesign
	n.DesignEpic = designEpic
	n.DesignContract = designContract
	n.DesignQuestion = designQuestion
	n.DesignStep = designStep
	if err := p.Publish(context.Background(), n); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	want := map[string]string{
		"pane":            n.Pane,
		"host":            n.Host,
		"project":         n.Project,
		"state":           string(n.State),
		"summary":         n.Summary,
		"label":           n.Label,
		"question":        n.Question,
		"question_hash":   protocol.QuestionHash(n.Question),
		"time":            strconv.FormatInt(n.Time, 10),
		"design":          designDesign,
		"design_epic":     designEpic,
		"design_contract": designContract,
		"design_question": designQuestion,
		"design_step":     designStep,
	}
	if got := decryptPush(t, onePush(t, ep).body, ep.recipient); !maps.Equal(got, want) {
		t.Errorf("payload = %v, want exactly %v", got, want)
	}
}

func TestPushDesignKeyPayloadClearCarriesEveryKey(t *testing.T) {
	t.Parallel()
	ep := newPubEndpoint(t, http.StatusOK)
	p := newPubPublisher(t, ep.srv.Client(), ep)

	c := Clear{
		Host:           "synthetic-host",
		Seen:           1700000500,
		Design:         designDesign,
		DesignEpic:     designEpic,
		DesignContract: designContract,
		DesignQuestion: designQuestion,
		DesignStep:     designStep,
	}
	if err := p.PublishClear(context.Background(), c); err != nil {
		t.Fatalf("PublishClear: %v", err)
	}

	req := onePush(t, ep)
	assertPushHeaders(t, req)
	want := map[string]string{
		"kind":            "clear",
		"host":            c.Host,
		"seen":            strconv.FormatInt(c.Seen, 10),
		"design":          designDesign,
		"design_epic":     designEpic,
		"design_contract": designContract,
		"design_question": designQuestion,
		"design_step":     designStep,
	}
	if got := decryptPush(t, req.body, ep.recipient); !maps.Equal(got, want) {
		t.Errorf("payload = %v, want exactly %v", got, want)
	}
}

func TestPushDesignKeyPayloadAbsentWithoutDesignKeys(t *testing.T) {
	t.Parallel()
	notice, err := boundedPayload(pubNotification("synthetic question?"))
	if err != nil {
		t.Fatalf("boundedPayload: %v", err)
	}
	wantNotice := map[string]string{
		"pane":          "synthetic-pane",
		"host":          "synthetic-host",
		"project":       "synthetic-project",
		"state":         string(protocol.StateWaiting),
		"summary":       "synthetic summary",
		"label":         "synthetic label",
		"question":      "synthetic question?",
		"question_hash": protocol.QuestionHash("synthetic question?"),
		"time":          "1700000000",
	}
	if got := decodePayload(t, notice); !maps.Equal(got, wantNotice) {
		t.Errorf("notification payload = %v, want exactly %v", got, wantNotice)
	}

	clearBody, err := clearPayload(Clear{Host: "synthetic-host", Seen: 1700000500})
	if err != nil {
		t.Fatalf("clearPayload: %v", err)
	}
	wantClear := map[string]string{
		"kind": "clear",
		"host": "synthetic-host",
		"seen": "1700000500",
	}
	if got := decodePayload(t, clearBody); !maps.Equal(got, wantClear) {
		t.Errorf("clear payload = %v, want exactly %v", got, wantClear)
	}
}
