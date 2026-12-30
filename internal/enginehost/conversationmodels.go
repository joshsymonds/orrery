package enginehost

import (
	"maps"
	"slices"

	"github.com/joshsymonds/vada/internal/engine/codex"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/roles"
)

// Only the controller knows session routing. Offer native targets that an
// explicit selection leaves intact, never step profiles or registry aliases.
func conversationCatalog(
	node *v1.ConversationModelsResponse,
	routing roles.Routing,
	readErr error,
) *v1.ConversationModelsResponse {
	presets := &v1.ConversationModelGroup{Harness: roles.HarnessCodex, Unavailable: readErr != nil}
	if readErr == nil {
		ids := append([]string{codex.SolModel, codex.SolDaybreak}, slices.Sorted(maps.Values(routing.Models))...)
		seen := map[string]bool{}
		for _, id := range ids {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			sp, err := sessionSpawnBy(roles.HarnessCodex, id, func() (roles.Routing, error) { return routing, nil })
			if err == nil && sp.model == id {
				presets.Models = append(presets.Models, &v1.ConversationModel{Id: id, Preset: true})
			}
		}
	}
	out := &v1.ConversationModelsResponse{Groups: []*v1.ConversationModelGroup{presets}}
	for _, g := range node.Groups {
		if !roles.Bridged(g.Harness) {
			continue
		}
		group := &v1.ConversationModelGroup{Harness: g.Harness}
		for _, m := range g.Models {
			if !g.Unavailable && m.Id != "" && checkModel(m.Id) == nil {
				group.Models = append(group.Models, &v1.ConversationModel{Id: m.Id, Name: m.Name})
			}
		}
		group.Unavailable = len(group.Models) == 0
		out.Groups = append(out.Groups, group)
	}
	return out
}
