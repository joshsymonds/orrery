package node

import (
	"context"
	"sync"
	"time"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/providercli"
	"github.com/joshsymonds/vada/internal/roles"
)

// Leave room inside the page's control deadline for transport and a
// partial answer if one subscription never responds.
const modelQueryTimeout = 5 * time.Second

func (a *Agent) conversationModels(ctx context.Context) *v1.ConversationModelsResponse {
	ctx, cancel := context.WithTimeout(ctx, modelQueryTimeout)
	defer cancel()
	out := &v1.ConversationModelsResponse{Groups: []*v1.ConversationModelGroup{
		{Harness: roles.HarnessAntigravity},
		{Harness: roles.HarnessMuse},
	}}
	var wg sync.WaitGroup
	for _, group := range out.Groups {
		wg.Go(func() {
			provider, err := providercli.Resolve(a.cfg.StateDir, group.Harness)
			if err != nil {
				group.Unavailable = true
				return
			}
			models, err := provider.Models(ctx)
			if err != nil {
				group.Unavailable = true
				return
			}
			for _, model := range models {
				group.Models = append(group.Models, &v1.ConversationModel{Id: model.ID, Name: model.Name})
			}
		})
	}
	wg.Wait()
	return out
}
