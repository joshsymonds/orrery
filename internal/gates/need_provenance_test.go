package gates

import (
	"slices"
	"testing"
)

func TestFleetR9_NeedProvenance(t *testing.T) {
	t.Parallel()
	member := []Need{{Pool: "gate", Count: 1}}
	other := []Need{{Pool: "build", Count: 2}, {Pool: "gpu", Count: 3}}
	for _, tc := range []struct {
		line                     string
		input, resolved, managed []Need
	}{
		{"", nil, member, nil},
		{"needs = {gate = 1}", member, member, member},
		{"needs = {gpu = 3, build = 2}", []Need{other[1], other[0]}, other, other},
	} {
		def := Definition{Name: "lint", Argv: []string{"/bin/lint"}, Limit: 60, Needs: tc.input}
		g, err := Define(def)
		if err != nil {
			t.Fatal(err)
		}
		check := func(g Gate) {
			t.Helper()
			got := ManagedNeeds(g.Needs, g.NeedProvenance)
			if !slices.Equal(got, tc.managed) || !slices.Equal(g.Needs, tc.resolved) ||
				(tc.input != nil && g.NeedProvenance != "") {
				t.Fatalf("%q resolved %+v, projected %+v", tc.line, g, got)
			}
		}
		check(g)
		for _, p := range parsers() {
			parsed, err := p.parse(
				testPath,
				[]byte(file(table("gates.lint", `argv = ["/bin/lint"]`, "limit = 60", tc.line))),
			)
			if err != nil {
				t.Fatal(err)
			}
			check(parsed[0])
		}
	}
	for _, needs := range [][]Need{{{Pool: "build", Count: 1}}, {{Pool: "gate", Count: 2}}, {member[0], other[0]}} {
		if !slices.Equal(ManagedNeeds(needs, ImplicitDefault), needs) {
			t.Fatalf("lost ambiguous needs %+v", needs)
		}
	}
	if !slices.Equal(ManagedNeeds(member, "future"), member) {
		t.Fatal("unknown provenance removed a hold")
	}
	for _, p := range parsers() {
		for _, line := range []string{`argv = ["/bin/lint"]`, "agent = \"review\"\nmust = [\"passes\"]"} {
			if _, err := p.parse(
				testPath,
				[]byte(file(table("gates.lint", line, "limit = 60", "needs = {}"))),
			); err == nil {
				t.Fatalf("%s accepted empty needs with %s", p.name, line)
			}
		}
	}
	agent := Definition{Name: "lint", Agent: "review", Limit: 60, Must: []string{"passes"}}
	g, err := Define(agent)
	if err != nil || g.NeedProvenance != "" || len(g.Needs) != 0 {
		t.Fatalf("agent %+v: %v", g, err)
	}
	agent.Needs = member
	if _, err := Define(agent); err == nil {
		t.Fatal("agent accepted needs")
	}
}
