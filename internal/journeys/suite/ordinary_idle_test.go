package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/journeys/director"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
)

// The final answer alone does not settle a delivery. Wait for the owner
// projection of the closure verdict and the metadata of that same turn.
func (rt *runtime) ordinaryIdle(ctx context.Context, rec journeys.Recorder) error {
	event := journeys.Event{Source: "owner", Kind: journeys.Barrier, Name: "ordinary-closure", Phase: "wait"}
	rec.Emit(event)
	delay := 20 * time.Millisecond
	for {
		page, err := rt.client.Sessions.ListHeadless(ctx, connect.NewRequest(new(v1.ListHeadlessRequest)))
		if err != nil {
			return fmt.Errorf("read closed delivery: %w", err)
		}
		for _, s := range page.Msg.GetSessions() {
			if s.GetId() == sessionID && s.GetState() == "done" && s.GetEnded() &&
				s.GetConversationSummary() == "The released greeting is verified." {
				event.Phase = "met"
				rec.Emit(event)
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
			delay = min(2*delay, 500*time.Millisecond)
		}
	}
}

// Require the approved independent review and both claims before looking
// at either destination. An omitted, additional or blocking review fails.
func approvedCandidate(events []journeys.Event) (string, error) {
	var candidate string
	for _, e := range events {
		if e.Name != ordinaryReviewEvent {
			continue
		}
		var r ordinaryReviewed
		if e.Kind != journeys.Proof || e.Source != "reviewer" || e.Role != "verifier" ||
			e.Outcome != ordinaryApproved ||
			candidate != "" ||
			json.Unmarshal(e.Data, &r) != nil ||
			!findingCommitID.MatchString(r.Candidate) ||
			len(r.Blocking) > 0 {
			return "", errors.New("missing independent approval")
		}
		slices.Sort(r.Claims)
		if !slices.Equal(r.Claims, ordinaryObligations()) {
			return "", errors.New("incomplete review")
		}
		candidate = r.Candidate
	}
	if candidate == "" {
		return "", errors.New("no approved candidate")
	}
	return candidate, nil
}

func ordinaryConversation(events []journeys.Event) bool {
	var prompts, replies []string
	for _, e := range events {
		if e.Source != "owner" || e.Name != "conversation-item" {
			continue
		}
		item := new(v1.ConversationItem)
		if proto.Unmarshal(e.Data, item) != nil {
			return false
		}
		switch item.GetKind() {
		case "prompt":
			prompts = append(prompts, item.GetText())
		case "reply":
			replies = append(replies, item.GetText())
		}
	}
	return len(prompts) == 2 && prompts[0] == director.Prompt &&
		strings.Contains(prompts[1], "verify the combined delivered result.") &&
		slices.Equal(replies, []string{"Review the proposed agreement and plan.", "The released greeting is verified."})
}
