package delivery

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipChatCompoundHoldLiteral(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	y.tell("list", "demo", &v1.ShippingInstruction{Hold: true, Text: "Wait"})
	y.tell("list", "demo.", &v1.ShippingInstruction{Hold: true, WaitSeconds: new(int64(60)), Text: "Wait for review"})
	reply, _ := y.chat("send", "lift list/demo.", "[]",
		`{"action":"lift","target":"list/demo","intent":"lift list/demo."}`)
	if !strings.Contains(reply, "No change") || len(y.state("list").Instructions) != 2 {
		t.Fatal(reply)
	}
}

func TestShipChatScoped(t *testing.T) {
	y := newYard(t)
	l := y.lane()
	l.Repository = y.repo
	if got := y.shipperStatus(l, nil); !strings.Contains(got, "unconfigured") {
		t.Fatal(got)
	}
	l.PolicyVersion = "configured"
	if got := y.shipperStatus(l, nil); !strings.Contains(got, "idle") {
		t.Fatal(got)
	}
	reply, _ := y.chat("check", "Is there a queue?", "[]", `{"action":"status","target":"","intent":""}`)
	if !strings.Contains(reply, "unconfigured") || y.lane().version != 0 {
		t.Fatal(reply)
	}

	y.singleton(shippedList, "app")
	y.tell("list", "demo", &v1.ShippingInstruction{Text: "Wait", Hold: true})
	y.tell("list", "other", &v1.ShippingInstruction{Text: "Independent", Hold: true})
	_, refs := y.chat("ask", "Why?", "[]", `{"action":"status","target":"","intent":""}`)
	history := `[{"references":` + stringQuoted(refs) + `}]`
	for words, decision := range map[string]string{
		"lift that one":                 `{"action":"lift","target":"list/demo","intent":"lift that one"}`,
		"lift elsewhere/demo":           `{"action":"lift","target":"elsewhere/demo","intent":"lift elsewhere/demo"}`,
		"lift list/demo-2":              `{"action":"lift","target":"list/demo","intent":"lift list/demo-2"}`,
		"ship now":                      `{"action":"publish","target":"list/demo","intent":"ship now","reply":"Published!"}`,
		"lift list/demo and list/other": `{"action":"lift","target":"list/demo","intent":"lift list/demo and list/other"}`,
	} {
		reply, _ := y.chat(identity(words), words, history, decision)
		if !strings.Contains(reply, "No change") || strings.Contains(reply, "Published!") ||
			len(y.state("list").Instructions) != 2 {
			t.Fatal(words, reply)
		}
	}
	reply, _ = y.chat(
		"send",
		"lift list/demo",
		history,
		`{"action":"lift","target":"list/demo","intent":"lift list/demo"}`,
	)
	y.tell("list", "freeze", &v1.ShippingInstruction{Repository: true, Hold: true, Text: "Wait for site"})
	y.settle()
	y.edit("list", func(s *state) { s.Delivered = &v1.Fulfillment{Explanation: "done"} })
	y.design("notes", y.commit(y.base, map[string]string{"notes": "notes2"}), nil)
	y.tell("notes", "demo", &v1.ShippingInstruction{Hold: true, Text: "Wait"})
	before := y.state("list").version
	retry, _ := y.chat("send", "lift list/demo", history, "")
	if reply != retry || !strings.Contains(reply, "Lifted") || len(y.state("notes").Instructions) != 1 ||
		y.state("list").version != before {
		t.Fatal(reply, retry)
	}
	lifted, _ := y.chat(
		"repo",
		"lift list/freeze",
		"[]",
		`{"action":"lift","target":"list/freeze","intent":"lift list/freeze"}`,
	)
	if ins := y.state(
		"notes",
	).Instructions; len(ins) != 2 || ins[1].Withdraw != "list/freeze" ||
		y.state("list").version != before {
		t.Error(lifted, ins)
	}
}

func TestShipChatStaleDuringDecision(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	y.tell("list", "demo", &v1.ShippingInstruction{Text: "Wait for demo", Hold: true})
	y.tell("list", "other", &v1.ShippingInstruction{Hold: true, WaitSeconds: new(int64(60)), Text: "Wait for review"})
	status, refs := y.chat("status", "Why held?", "[]", `{"action":"status","target":"","intent":""}`)
	history := `[{"references":` + stringQuoted(refs) + `}]`
	refused, _ := y.chat(
		"ambiguous",
		"lift that one",
		history,
		`{"action":"lift","target":"","intent":"lift that one"}`,
	)
	if !strings.Contains(status, "list/demo") || !strings.Contains(status, "list/other") ||
		!strings.Contains(refused, shipClarification) ||
		len(y.state("list").Instructions) != 2 {
		t.Fatal(status, refused)
	}
	y.ShipperChat = chatScript(func(string) string {
		y.tell("list", "close", &v1.ShippingInstruction{Text: "cancel", Withdraw: "demo"})
		y.tell("list", "replace", &v1.ShippingInstruction{Text: "Wait for demo", Hold: true})
		return `{"action":"lift","target":"list/demo","intent":"lift list/demo"}`
	})
	reply, _, err := y.shipperTurn(t.Context(), y.repo, "send", "lift list/demo", "[]")
	if err != nil || !strings.Contains(reply, "No change") || len(y.state("list").Instructions) != 4 {
		t.Fatal(reply, err)
	}
}

func TestShipChatMandate(t *testing.T) {
	y := newYard(t)
	y.delegatedService()
	y.tell("list", "freeze", &v1.ShippingInstruction{Hold: true, Text: "Wait for signoff"})
	for _, id := range []string{"list/deliver", "list/freeze"} {
		words := "lift " + id
		reply, _ := y.chat(identity(words), words, "[]", `{"action":"lift","target":"`+id+`","intent":"`+words+`"}`)
		s := y.state("list")
		if !s.delegated() || (id == "list/deliver") != strings.Contains(reply, "No change") {
			t.Fatal(reply, s.Instructions)
		}
	}
	if ins := y.state("list").Instructions; len(ins) != 3 || ins[2].Withdraw != "list/freeze" {
		t.Fatal(ins)
	}
}

func TestShipChatDelegatedRetry(t *testing.T) {
	y := newYard(t)
	y.delegatedService()
	before := y.shipper().Id
	y.edit("list", func(s *state) {
		i := s.invocation(before)
		i.Status, i.Summary = blocked, "The builder was unavailable."
		y.end(t.Context(), s, i, store.StepRow{End: "returned"})
	})
	status, refs := y.chat("check", "What happened?", "[]", `{"action":"status","target":"","intent":""}`)
	if !strings.Contains(status, "builder was unavailable") || !strings.Contains(status, "retry") {
		t.Fatal(status)
	}
	history := `[{"references":` + stringQuoted(refs) + `}]`
	const words = "Please retry it"
	reply, _ := y.chat("again", words, history, `{"action":"retry","target":"","intent":"Please retry it"}`)
	after := y.shipper()
	if before == after.Id || after.State != queued || !strings.Contains(reply, "queued") {
		t.Fatal(reply, after)
	}
	replay, _ := y.chat("again", words, history, "")
	if replay != reply || y.shipper().Id != after.Id {
		t.Fatal("retried a second time", replay)
	}
}

func TestShipChatLiteralValues(t *testing.T) {
	f := shipFacts{targets: []shipTarget{
		{Action: shipLift, ID: "list/demo."},
		{Action: shipLift, ID: "list/demo"},
		{Action: shipAnswer, ID: "list/site"},
	}}
	for _, tt := range []struct {
		action, target, words string
		allow                 bool
	}{
		{shipLift, "list/demo.", "lift list/demo.", true},
		{shipLift, "list/demo", "lift list/demo.", false},
		{shipLift, "list/demo.", "lift “list/demo.”", true},
		{shipLift, "list/demo", "lift list/demo.extra", false},
		{shipAnswer, "list/site", "Answer list/site use /srv/site", true},
		{shipAnswer, "list/site", "Answer list/site use /srv/site?mode=preview", true},
		{shipAnswer, "list/site", "Answer list/site or list/other", false},
	} {
		got, ok := f.resolve(shipChoice{Action: tt.action, Target: tt.target, Intent: tt.words}, tt.words, "[]")
		if ok != tt.allow || ok && got.ID != tt.target {
			t.Errorf("%q target %q got %v %v", tt.words, tt.target, got, ok)
		}
	}
}

func TestShipChatTruncatedLiteral(t *testing.T) {
	f := shipFacts{targets: []shipTarget{{Action: shipLift, ID: "list/demo."}, {Action: shipLift, ID: "list/demo"}}}
	choice := shipChoice{Action: shipLift, Target: "list/demo", Intent: "lift list/demo"}
	if got, ok := f.resolve(choice, "lift list/demo.", "[]"); ok {
		t.Fatal("shortened literal", got)
	}
}

func TestShipChatQuotedIDOnly(t *testing.T) {
	f := shipFacts{targets: []shipTarget{{Action: shipLift, ID: "list/demo"}}}
	choice := shipChoice{Action: shipLift, Target: "list/demo", Intent: "“list/demo”"}
	if got, ok := f.resolve(choice, choice.Intent, "[]"); ok {
		t.Fatal("quoted ID alone", got)
	}
}
