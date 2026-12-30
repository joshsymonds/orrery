package enginehost

import (
	"testing"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/roles"
)

func TestConversationModelRouting(t *testing.T) {
	t.Parallel()
	routing := roles.Routing{Models: map[string]string{
		"chatgpt/alpha": "gpt-6.3-astra", "chatgpt/duplicate": "gpt-6.3-astra", "chatgpt/sol": "gpt-6-sol",
		"chatgpt/invalid": "-invalid",
	}}
	models := &v1.ConversationModelsResponse{Groups: []*v1.ConversationModelGroup{
		{Harness: "antigravity", Models: []*v1.ConversationModel{{Id: "gpt-6.3-astra"}, {Id: "gemini-4-neon-high"}}},
		{Harness: "muse", Unavailable: true}, {Harness: "agents", Models: []*v1.ConversationModel{{Id: "private"}}},
	}}
	catalog := conversationCatalog(models, routing, nil)
	if len(catalog.Groups) != 3 || len(catalog.Groups[0].Models) != 3 || len(catalog.Groups[1].Models) != 2 ||
		!catalog.Groups[2].Unavailable {
		t.Fatal(catalog)
	}
	for i, want := range []string{"gpt-6-sol", "gpt-6-sol+daybreak", "gpt-6.3-astra"} {
		if got := catalog.Groups[0].Models[i]; got.Id != want || !got.Preset {
			t.Fatal(got)
		}
	}
	for _, g := range catalog.Groups {
		for _, model := range g.Models {
			sp, err := sessionSpawnBy(g.Harness, model.Id, func() (roles.Routing, error) { return routing, nil })
			if err != nil || sp.harness != g.Harness || sp.model != model.Id {
				t.Fatalf("changed selection %s %s: %v %v", g.Harness, model.Id, sp, err)
			}
		}
	}
	if bad := conversationCatalog(
		models,
		roles.Routing{},
		ErrBadModel,
	); !bad.Groups[0].Unavailable ||
		len(bad.Groups[1].Models) != 2 {
		t.Fatal(bad)
	}
}
