package delivery

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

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
	if refused, _ := y.chat(
		"corner",
		"「lift that one」",
		history,
		`{"action":"lift","target":"","intent":"「lift that one」"}`,
	); !strings.Contains(refused, "No change") ||
		len(y.state("list").Instructions) != 1 {
		t.Fatal("quoted withdrawal", refused)
	}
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
	before = y.state("list").version
	stale, _ := y.chat("three", "lift that one", history, lift)
	if len(y.state("list").Instructions) != 3 || !strings.Contains(stale, "No change") ||
		!strings.Contains(stale, shipClarification) ||
		y.state("list").version != before {
		t.Fatal(stale)
	}
}

func stringQuoted(s string) string { b, _ := json.Marshal(s); return string(b) }

func BenchmarkShipChatWithdrawn(b *testing.B) {
	c := &Controller{now: time.Now}
	for _, n := range []int{500, 1000} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			l := &lane{ShippingLane: &v1.ShippingLane{PolicyVersion: "configured"}}
			for j := range n {
				id := "list/" + strconv.Itoa(j)
				l.Instructions = append(
					l.Instructions,
					&v1.ShippingInstruction{Id: id, Repository: true, Hold: true},
					&v1.ShippingInstruction{Id: id + "-end", Withdraw: id},
				)
			}
			for b.Loop() {
				if got := c.shipperStatus(l, nil); got != "Release queue idle" {
					b.Fatal(got)
				}
			}
		})
	}
}

func BenchmarkShipChatReleases(b *testing.B) {
	for _, n := range []int{500, 1000} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			s := &state{Design: &v1.Design{}}
			for j := range n {
				s.Releases = append(s.Releases, &v1.Release{Candidate: strconv.Itoa(j), Released: true})
			}
			for b.Loop() {
				var f shipFacts
				f.releaseRows(s)
				if len(f.rows)+len(f.pending) != 0 {
					b.Fatal("completed Release displayed")
				}
			}
		})
	}
}

func TestShipChatLatestReleaseOrder(t *testing.T) {
	s := &state{Design: &v1.Design{Releases: []*v1.Release{
		{Candidate: "a", Failure: "old"},
		{Candidate: "b", Failure: "old"},
		{Candidate: "c", Failure: "first"},
		{Candidate: "a", Released: true},
		{Candidate: "b", Failure: "second"},
	}}}
	var f shipFacts
	f.releaseRows(s)
	if got := strings.Join(f.rows, ", "); got != "c · first, b · second" || len(f.pending) != 0 {
		t.Fatal(got, f.pending)
	}
}

func TestShipChatQuotedFocus(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	for _, id := range []string{"demo", "other"} {
		y.tell("list", id, &v1.ShippingInstruction{Text: "Wait", Hold: true})
	}
	_, refs := y.chat("focus", "Why is “list/demo” held?", "[]", `{"action":"status","target":"list/demo","intent":""}`)
	history := `[{"references":` + stringQuoted(refs) + `}]`
	reply, _ := y.chat("follow", "lift that one", history, `{"action":"lift","target":"","intent":"lift that one"}`)
	if ins := y.state("list").Instructions; len(ins) != 3 || ins[2].Withdraw != "list/demo" {
		t.Fatal(reply, refs, ins)
	}
}
