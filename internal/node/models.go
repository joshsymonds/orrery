package node

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/providercli"
	"github.com/joshsymonds/vada/internal/roles"
)

// Leave room inside the page's control deadline for transport and a
// partial answer if one subscription never responds.
const modelQueryTimeout = 5 * time.Second

func (a *Agent) conversationModels(ctx context.Context) (*v1.ConversationModelsResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("discover models: %w", err)
	}
	// All requests on this Agent use the same subscriptions. Let the
	// lookup's own timeout bound it independently of any one caller.
	result := a.modelQueries.DoChan("models", func() (any, error) {
		return a.queryModels(context.WithoutCancel(ctx)), nil
	})
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("discover models: %w", ctx.Err())
	case r := <-result:
		models, ok := r.Val.(*v1.ConversationModelsResponse)
		if !ok {
			return nil, errors.New("unexpected model discovery result")
		}
		return proto.CloneOf(models), nil
	}
}

func (a *Agent) queryModels(ctx context.Context) *v1.ConversationModelsResponse {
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
				// A malformed string would prevent settlement of the entire fleet Result.
				if !utf8.ValidString(model.ID) || !utf8.ValidString(model.Name) {
					group.Unavailable = true
					group.Models = nil
					return
				}
				group.Models = append(group.Models, &v1.ConversationModel{Id: model.ID, Name: model.Name})
			}
		})
	}
	wg.Wait()
	return out
}
