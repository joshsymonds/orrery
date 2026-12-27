package delivery

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

type chatScript func(string) string

func (f chatScript) Call(_ context.Context, _, input string) (json.RawMessage, error) {
	return json.RawMessage(f(input)), nil
}

func (y *yard) chat(id, words, history, decision string) (string, string) {
	y.t.Helper()
	y.ShipperChat = chatScript(func(input string) string {
		if decision == "" || !strings.Contains(input, y.repo) {
			y.t.Fatal("unexpected model call", input)
		}
		return decision
	})
	reply, refs, err := y.shipperTurn(y.t.Context(), y.repo, id, words, history)
	if err != nil {
		y.t.Fatal(err)
	}
	return reply, refs
}

func TestShipChatReconnect(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	y.tell("list", "demo", &v1.ShippingInstruction{Text: "Wait for demo", Hold: true})
	reply, refs := y.chat("one", "Why held?", "[]", `{"action":"status","target":"","intent":""}`)
	if !strings.Contains(reply, "Wait for demo") || !strings.Contains(reply, "lift") ||
		len(y.state("list").Instructions) != 1 {
		t.Fatal(reply)
	}
	history := `[{"owner":"Why held?","reply":"Wait for demo","references":` + stringQuoted(refs) + `}]`
	y.tell("list", "later", &v1.ShippingInstruction{Text: "Wait for signoff", Hold: true})
	const lift = `{"action":"lift","target":"","intent":"lift that one"}`
	before := y.state("list").version
	for _, words := range []string{"Why held?", `They wrote "lift that one"`, "lift that one?", "Example\n> lift that one", "Example 'lift that one'", "Example:'lift that one'", "They said lift that one"} {
		decision := `{"action":"lift","target":"list/demo","intent":` + stringQuoted(words) + `}`
		refused, _ := y.chat("bad"+identity(words), words, history, decision)
		if !strings.Contains(refused, "No change") || y.state("list").version != before {
			t.Fatal(words, refused)
		}
	}
	if len(y.state("list").Instructions) != 2 {
		t.Fatal("quoted or stale intent accepted")
	}
	reply, _ = y.chat("two", "lift that one", history, lift)
	retry, _ := y.chat("two", "lift that one", history, "")
	ins := y.state("list").Instructions
	if len(ins) != 3 || ins[2].Withdraw != "list/demo" || retry != reply || !strings.Contains(reply, "list/demo") {
		t.Fatal(reply, retry, ins)
	}
	stale, _ := y.chat("three", "lift that one", history, lift)
	if len(y.state("list").Instructions) != 3 || !strings.Contains(stale, "which") {
		t.Fatal(stale)
	}
}

func stringQuoted(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestShipChatStandalone(t *testing.T) {
	y := alone(t, "app")
	s := y.state("list")
	before := y.lane().version
	status := y.shipperStatus(y.lane(), []*state{s})
	if !strings.Contains(status, releaseID) || !strings.Contains(status, "unconfigured") || y.lane().version != before {
		t.Fatal(status)
	}
}
