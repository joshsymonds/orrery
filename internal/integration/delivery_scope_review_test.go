package integration_test

import (
	"strings"
	"testing"
)

// Take both launches before answering either. A sibling cannot learn an opinion
// even after the first Reviewer records it and exits.
func scopePair(t *testing.T, p *deliveryProject) []*deliveryPeer {
	t.Helper()
	a := p.next(t, "Reviewer", "scope")
	b := p.next(t, "Reviewer", "scope")
	if a.Session == b.Session {
		t.Fatal("scope reviewers shared a session")
	}
	return []*deliveryPeer{a, b}
}

func scopeComparison(t *testing.T, peer *deliveryPeer, private ...string) string {
	t.Helper()
	input := fields{"designId": "list", "part": "comparison"}
	peer.run(t, fields{"tool": "delivery_inspect", "input": input}, false)
	prepare := peer.action("baseline-"+peer.Session, "expectations", "Preserve the owner's requested behavior.")
	peer.run(t, fields{"mcp": "delivery_act", "input": prepare["input"]}, true)
	view := peer.run(t, fields{"mcp": "delivery_inspect", "input": input}, true)
	for _, marker := range append(private, "private-sibling", "private-finder-text", "private-impact", "private-assessment", "private-reach") {
		if strings.Contains(peer.Prompt, marker) || strings.Contains(view, marker) {
			t.Fatalf("scope Reviewer received %q in %s or %s", marker, peer.Prompt, view)
		}
	}
	return view
}

func scopeReturn(t *testing.T, peer *deliveryPeer, concerns ...fields) {
	t.Helper()
	if concerns == nil {
		concerns = []fields{}
	}
	report := peer.action("report-"+peer.Session, "scopeReport", fields{"concerns": concerns})
	peer.run(t, fields{"mcp": "delivery_act", "input": report["input"]}, true)
	peer.finish(t, "done", "private-sibling")
}

func clearCorrections(t *testing.T, p *deliveryProject, expected ...string) {
	t.Helper()
	for n, peer := range scopePair(t, p) {
		view := scopeComparison(t, peer)
		for _, obligation := range expected {
			if strings.Contains(peer.Prompt, obligation) || !strings.Contains(view, obligation) {
				t.Fatalf(
					"obligation %q must appear only after expectations, got %s and %s",
					obligation,
					peer.Prompt,
					view,
				)
			}
		}
		scopeReturn(t, peer)
		if n == 0 {
			s := p.returned(t, peer.Session)
			if len(s.Assignments) > 0 || s.Reviews[0].Sealed != 0 {
				t.Fatal("premature corrections", s.Reviews[0])
			}
		}
	}
}

// The combination matters. One counterexample disputes both proposed restrictions.
func disputeAssessment(t *testing.T, p *deliveryProject) {
	t.Helper()
	pair := scopePair(t, p)
	view := scopeComparison(t, pair[0])
	if strings.Count(view, "require confirmation for") != 2 {
		t.Fatal(view)
	}
	const example = "Requiring user input breaks a script that pipes the list into another command."
	scopeReturn(
		t,
		pair[0],
		fields{"subjects": []string{"1", "2"}, "basis": "list prints JSON", "counterexample": example},
	)
	p.returned(t, pair[0].Session)
	scopeComparison(t, pair[1], example)
	scopeReturn(t, pair[1])
	judge := p.next(t, "Reviewer", "arbitration")
	if !strings.Contains(judge.Prompt, example) {
		t.Fatal(judge.Prompt)
	}
	for _, id := range []string{"first", "other"} {
		judge.act(
			t,
			"drop-"+id,
			"verdict",
			fields{"finding": id, "result": "dismiss", "evidence": "The agreement requires no confirmation."},
		)
	}
	judge.finish(t, "done", "Both restrictions were invented.")
}
