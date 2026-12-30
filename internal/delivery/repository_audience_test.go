package delivery

import (
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func TestRepositoryAudienceSize(t *testing.T) {
	a := new(v1.AudienceDecision)
	names := make([]string, 0, 300)
	for i := range 300 {
		name := fmt.Sprintf("machine-%03d", i)
		names = append(names, name)
		a.Members = append(a.Members, &v1.AudienceMember{
			Target: name, State: v1.AudienceState_AUDIENCE_STATE_DEFERRED, Reason: "invented",
		})
	}
	words := "For list defer " + strings.Join(names, ", ") + " until maintenance ends"
	if !literalControl(&v1.ControlRequest{Action: &v1.ControlRequest_Audience{Audience: a}}, words) ||
		a.Source != words || proto.Size(a) > 10*len(words) {
		t.Fatalf("decision size %d for %d bytes", proto.Size(a), len(words))
	}
	for _, m := range a.Members {
		if m.Reason == "" || m.Reason == "invented" {
			t.Fatal(m)
		}
	}
}

func TestRepositoryAudienceFocus(t *testing.T) {
	y := newYard(t)
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"notes": "update"}), intended(publicationRequired))
	s := y.state("list")
	const source = "owner inventory from Friday"
	old := &v1.AudienceDecision{Id: "inventory", Source: source, Actor: owner, Generation: s.Generation}
	for i := range 2000 {
		old.Members = append(old.Members, &v1.AudienceMember{
			Target: fmt.Sprintf("machine-%04d", i), State: v1.AudienceState_AUDIENCE_STATE_REQUIRED, Reason: source,
		})
	}
	old.Members[1000].Destinations = []string{"original-route"}
	s.Audience = []*v1.AudienceDecision{old, {
		Id: "repair", Actor: owner, Generation: s.Generation, Source: "service desk",
		Members: []*v1.AudienceMember{{
			Target: "machine-1000", State: v1.AudienceState_AUDIENCE_STATE_DEFERRED, Reason: "waiting for parts",
		}},
	}}
	designs := []*state{s}
	l := y.lane()
	l.Repository = y.repo
	view, err := y.repositoryContext(t.Context(), l, designs, nil)
	if err != nil {
		t.Fatal(err)
	}
	target := "machine-1000"
	y.ShipperChat = chatScript(func(input string) string {
		if len(input) > 32<<10 || strings.Count(input, source) > 1 {
			t.Errorf("oversized model input %d", len(input))
		}
		return fmt.Sprintf(`{"action":"status","target":%q}`, target)
	})
	reply, _, err := y.consultShipper(t.Context(), view, designs, shipFacts{}, "ask", "Why machine-1000?", "[]")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"list", "machine-1000", "DEFERRED", "original-route", "waiting for parts", "repair", owner, "service desk"} {
		if !strings.Contains(reply, want) {
			t.Errorf("missing %q in %d bytes", want, len(reply))
		}
	}
	target = "machine-0999"
	reply, _, err = y.consultShipper(t.Context(), view, designs, shipFacts{}, "older", "Why machine-0999?", "[]")
	if err != nil || !strings.Contains(reply, target) || strings.Count(reply, source) != 1 {
		t.Fatalf("older decision missing or repeated, %d bytes, %v", len(reply), err)
	}
	reply, _, err = y.consultShipper(t.Context(), view, designs, shipFacts{}, "other", "What is pending?", "[]")
	if err != nil || strings.Contains(reply, source) {
		t.Fatalf("unexpected focus, %d bytes, %v", len(reply), err)
	}
}
