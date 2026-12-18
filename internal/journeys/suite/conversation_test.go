package suite

import (
	"context"
	"errors"
	"maps"
	"strconv"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/conversation"
)

func dialog(variant string) journeys.Scenario {
	rt := new(runtime)
	drop, wrong := variant == "dropped-stream", variant == "misdelivery"
	const decoy = "Jupiter."
	return journeys.Scenario{
		Name: "conversation-" + variant, Smoke: variant == "happy", Sad: variant != "happy",
		Groups: []string{"conversation"}, Required: append(conversation.Required(drop), "model-work"),
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			return rt.start(ctx, rec, func(ctx context.Context, t *turn) (string, error) {
				if t.Caller != conversation.SessionID {
					return "", errors.New("wrong conversation")
				}
				switch {
				case strings.Contains(t.Prompt, conversation.Prompt):
					if drop {
						if _, err := rec.Await(ctx, conversation.Resumed); err != nil {
							return "", err
						}
					}
					if wrong {
						return decoy, nil
					}
					return conversation.Reply, nil
				case strings.Contains(t.Prompt, conversation.Ready):
					return conversation.ReadyReply, nil
				}
				return "", errors.New("unexpected conversation turn")
			})
		},
		Actor: func(ctx context.Context, rec journeys.Recorder) error {
			if err := conversation.Run(ctx, rt.client, rt.URL, rt.Repo, rec, drop); err != nil {
				return err
			}
			left := map[string]int{"title": 1, "headline": 1, "closure": 2}
			_, err := rec.Await(ctx, func(e journeys.Event) bool {
				if e.Name == "metadata" && e.Phase == "end" {
					left[e.Role]--
					if left[e.Role] <= 0 {
						delete(left, e.Role)
					}
				}
				return len(left) == 0
			})
			return err
		},
		Verdict: func(events []journeys.Event) []journeys.Check {
			checks := conversation.Checks(events, drop)
			if wrong {
				for i, c := range checks {
					if c.Name == conversation.CheckReply {
						checks[i].Pass = !c.Pass && conversation.Received(events, decoy)
					}
				}
			}
			return append(checks, journeys.Check{Name: "model-work", Pass: conversationBudget(events)})
		},
		Cleanup: rt.close,
	}
}

func TestConversationBudgetRejectsDuplicateModelWork(t *testing.T) {
	t.Parallel()
	events := []journeys.Event{}
	for i, role := range []string{"title", "director", "headline", "closure", "closure"} {
		e := journeys.Event{
			Source:  "peer",
			Role:    role,
			Attempt: strconv.Itoa(i),
			Kind:    journeys.Process,
			Phase:   "start",
			Harness: "claude",
		}
		events = append(events, e)
		e.Kind = journeys.Prompt
		events = append(events, e)
		if role == "director" {
			events = append(events, e)
		}
	}
	if !conversationBudget(events) || conversationBudget(append(events, events[0])) ||
		conversationBudget(events[:len(events)-1]) {
		t.Fatal("wrong budget for conversation")
	}
}

// The second prompt reuses the Director. It needs a new closure judgment,
// but neither title nor headline is rewritten for this conversation.
func conversationBudget(events []journeys.Event) bool {
	launches, prompts := map[string]int{}, map[string]int{}
	roles := map[string]string{}
	for _, e := range events {
		if e.Kind == journeys.Proof || e.Kind == journeys.Ruling || e.Kind == journeys.Intervention ||
			e.Kind == journeys.Command {
			return false
		}
		if e.Source != "peer" || e.Phase != "start" {
			continue
		}
		if e.Harness != "claude" || e.Attempt == "" {
			return false
		}
		switch e.Kind {
		case journeys.Process:
			if roles[e.Attempt] != "" {
				return false
			}
			roles[e.Attempt] = e.Role
			launches[e.Role]++
		case journeys.Prompt:
			if roles[e.Attempt] != e.Role {
				return false
			}
			prompts[e.Role]++
		default:
			return false
		}
	}
	return maps.Equal(launches, map[string]int{"director": 1, "title": 1, "headline": 1, "closure": 2}) &&
		maps.Equal(prompts, map[string]int{"director": 2, "title": 1, "headline": 1, "closure": 2})
}
