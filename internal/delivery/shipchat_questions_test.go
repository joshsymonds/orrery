package delivery

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func askSite(t *testing.T, y *yard, id string) {
	t.Helper()
	y.accept(id)
	y.settle()
	y.edit(id, func(s *state) {
		i := s.invocation(s.release(id + "-1").Execution)
		i.State = running
		q := &v1.Signal{Event: "site", Detail: "Which site?"}
		if err := y.actAs(s, i, &v1.ActRequest{OperationId: "pick", Action: &v1.ActRequest_Ask{Ask: q}}); err != nil {
			t.Fatal(err)
		}
		i.State, i.Status = ended, blocked
	})
}

func TestShipChatCombinationDirector(t *testing.T) {
	y := newYard(t)
	id := y.pair()
	askSite(t, y, id)
	target := id + "/pick"
	words := "answer " + target + " west"
	reply, _ := y.chat("reply", words, "[]",
		`{"action":"answer","target":"`+target+`","intent":"`+words+`"}`)
	if !strings.Contains(reply, "Waiting for Director") || len(y.state(id).Signals) != 0 {
		t.Fatal(reply)
	}
}

func TestShipChatQuestion(t *testing.T) {
	y := newYard(t)
	y.together()
	y.agree()
	// Only a combination without a bound Director routes the question to the owner.
	unbound := func(d *v1.Design) { d.DirectorSession = "" }
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), unbound)
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two notes\n"}), unbound)
	y.settle()
	id := y.lane().Batches[0].Id
	askSite(t, y, id)
	reply, refs := y.chat("ask", "Pending questions?", "[]", `{"action":"status","target":"","intent":""}`)
	if !strings.Contains(reply, "Which site?") {
		t.Fatal(reply)
	}
	before := y.state(id).release(id + "-1").Execution
	y.hold("list")
	y.design("third", y.state("notes").Candidates[0].Revision, nil)
	y.settle()
	y.wantStates("aside list notes; active third")
	y.edit("third", func(s *state) { s.Execution = withdrawn })
	y.settle()
	y.unhold()
	if r := y.state(id).release(id + "-1"); r.GetExecution() == "" || r.Execution == before {
		t.Fatal("no replacement", r)
	}
	history := `[{"references":` + stringQuoted(refs) + `}]`
	const words = "Use https://west.example?site=west"
	answer, _ := y.chat("reply", words, history, `{"action":"answer","target":"","intent":"`+words+`"}`)
	y.chat("reply", words, history, "")
	s := y.state(id)
	if len(s.Signals) != 1 || s.Signals[0].QuestionId != "pick" || s.Signals[0].Detail != words ||
		!s.Waits[0].Satisfied || s.Waits[0].Recipient != s.release(id+"-1").Execution {
		t.Fatal(answer, s.Signals, s.Waits)
	}
	y.tell(id, "freeze", &v1.ShippingInstruction{Repository: true, Hold: true, Text: "Wait"})
	target := id + "/freeze"
	lifted, _ := y.chat(
		"combo",
		"lift "+target,
		"[]",
		`{"action":"lift","target":"`+target+`","intent":"lift `+target+`"}`,
	)
	if ins := y.state(id).Instructions; len(ins) != 2 || ins[1].Withdraw != target {
		t.Error(lifted, ins)
	}
}

func TestShipChatDirectorQuestion(t *testing.T) {
	y := alone(t, "app")
	s := y.state("list")
	before := y.lane().version
	status := y.shipperStatus(y.lane(), []*state{s})
	if !strings.Contains(status, releaseID) || !strings.Contains(status, "unconfigured") || y.lane().version != before {
		t.Fatal(status)
	}
	y.edit("list", func(s *state) {
		i := s.invocation(s.release(releaseID).Execution)
		i.State = running
		q := &v1.Signal{Event: "probe", Detail: "Recheck the adapter?"}
		if err := y.actAs(s, i, &v1.ActRequest{OperationId: "probe", Action: &v1.ActRequest_Ask{Ask: q}}); err != nil {
			t.Fatal(err)
		}
	})
	reply, _ := y.chat(
		"probe",
		"answer list/probe yes",
		"[]",
		`{"action":"answer","target":"list/probe","intent":"answer list/probe yes"}`,
	)
	if !strings.Contains(reply, "Director") || len(y.state("list").Signals) != 0 {
		t.Fatal(reply)
	}
}

func TestShipChatAnswerData(t *testing.T) {
	q := shipTarget{Action: shipAnswer, ID: "list/pick", Design: "list", Event: "site"}
	f := shipFacts{targets: []shipTarget{q}}
	_, refs, err := f.status("Which site?", "")
	if err != nil {
		t.Fatal(err)
	}
	history := `[{"references":` + stringQuoted(refs) + `}]`
	for words, target := range map[string]string{
		"West":                               "",
		"Use ?site=west":                     "",
		"Use https://west.example":           "",
		"list/pick Use https://west.example": "list/pick",
	} {
		choice := shipChoice{Action: shipAnswer, Target: target, Intent: words}
		if got, ok := f.resolve(choice, words, history); !ok || got != q {
			t.Error(words, got, ok)
		}
	}
	for _, words := range []string{"Use https://west.example?", "Use ?site=west?", "other/pick Use https://west.example"} {
		choice := shipChoice{Action: shipAnswer, Intent: words}
		if _, ok := f.resolve(choice, words, history); ok {
			t.Error(words)
		}
	}
}
