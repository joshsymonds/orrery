package enginehost

import (
	"testing"

	"google.golang.org/protobuf/proto"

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
	want := &v1.ConversationModelsResponse{Groups: []*v1.ConversationModelGroup{
		{Harness: "codex", Models: []*v1.ConversationModel{
			{Id: "gpt-6-sol", Preset: true},
			{Id: "gpt-6-sol+daybreak", Preset: true},
			{Id: "gpt-6.3-astra", Preset: true},
		}},
		{Harness: "antigravity", Models: []*v1.ConversationModel{{Id: "gpt-6.3-astra"}, {Id: "gemini-4-neon-high"}}},
		{Harness: "muse", Unavailable: true},
	}}
	catalog := conversationCatalog(models, routing, nil)
	if !proto.Equal(catalog, want) {
		t.Errorf("catalog = %v, want %v", catalog, want)
	}
	for _, g := range catalog.Groups {
		for _, model := range g.Models {
			sp, err := sessionSpawnBy(g.Harness, model.Id, func() (roles.Routing, error) { return routing, nil })
			if err != nil || sp.harness != g.Harness || sp.model != model.Id {
				t.Fatalf("changed selection %s %s: %v %v", g.Harness, model.Id, sp, err)
			}
		}
	}
	want.Groups[0] = &v1.ConversationModelGroup{Harness: "codex", Unavailable: true}
	if bad := conversationCatalog(models, roles.Routing{}, ErrBadModel); !proto.Equal(bad, want) {
		t.Errorf("catalog after routing error = %v, want %v", bad, want)
	}
}
