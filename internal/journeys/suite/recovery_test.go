package suite

import (
	"context"
	"errors"
	"strings"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/restart"
)

func adoption() journeys.Scenario {
	rt := new(runtime)
	return journeys.Scenario{
		Name: "recovery-adoption", Sad: true, Groups: []string{"recovery"}, Required: restart.Required(),
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			return rt.start(ctx, rec, func(_ context.Context, t *turn) (string, error) {
				if t.Caller != restart.SessionID {
					return "", errors.New("wrong recipient")
				}
				switch {
				case strings.Contains(t.Prompt, restart.First):
					return restart.ReplyOne + strings.Repeat("a", holder.DefaultSegmentBytes+1<<19), nil
				case strings.Contains(t.Prompt, restart.Second):
					return restart.ReplyTwo, nil
				}
				return "", errors.New("unexpected restart prompt")
			})
		},
		Actor: func(ctx context.Context, rec journeys.Recorder) error {
			return restart.Run(ctx, rt.World, rt.client, rec)
		},
		Verdict: restart.Checks, Cleanup: rt.close,
	}
}
