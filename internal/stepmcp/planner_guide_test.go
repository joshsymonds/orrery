package stepmcp

import (
	"fmt"
	"strings"
	"testing"
)

func TestPlannerGuideReadsAreLocal(t *testing.T) {
	fake := &fakeEpics{}
	p := newPeer(t, nil, fake)
	for topic, need := range map[string]string{
		"actions": "retry_node names a node", "wait": "A wait holds the Change", "owner": "recommended",
		"parks": "hand_over", "repair": "Every failure the work causes records a try",
		"release": "resume_release", "review": "correct each listed finding", "amend": "amend_evidence",
		"files": "every caller", "planning": "failure_list",
	} {
		s := readPart(t, p, fmt.Sprintf(`{"id":%q,"part":"planner/%s"}`, testEpicID, topic))
		if !strings.Contains(s, need) || strings.Contains(s, "offset 8000 continues") {
			t.Errorf("%s missing %q or too long for one page", topic, need)
		}
	}
	first := readPart(t, p, `{"id":"`+testEpicID+`","part":"planner/actions","limit":11}`)
	if !strings.HasPrefix(first, "In actions,") || !strings.Contains(first, "offset 11 continues") {
		t.Fatalf("wrong first page %q", first)
	}
	for _, args := range []string{
		`"part":"planner/../role"`, `"part":"planner/missing"`,
		`"part":"planner/actions","task":"T1"`, `"part":"planner/wait","offset":-1`,
	} {
		got := p.tool("change_get", `{"id":"`+testEpicID+`",`+args+`}`)
		if !got.isError {
			t.Errorf("accepted %s", args)
		}
	}
	if got := fake.calls().gets; len(got) != 0 {
		t.Errorf("static guidance loaded Change history %d times", len(got))
	}
}
