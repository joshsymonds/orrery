package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// A failed receipt ends sender recovery. Close only its outstanding prompt
// in this same transaction. The requested effect may already have happened.
func finishFailedService(ctx context.Context, q *sqlcgen.Queries, id string, at int64) error {
	msg, err := q.GetClientMessage(ctx, id)
	if err != nil {
		return fmt.Errorf("read failed message: %w", err)
	}
	thread, ok := strings.CutPrefix(msg.Target, "session:")
	if msg.Kind != ServiceSay || !ok {
		return nil
	}
	events, err := q.ServiceHistory(ctx, sqlcgen.ServiceHistoryParams{SessionID: thread, EventCount: 1})
	if err != nil {
		return fmt.Errorf("read failed service turn: %w", err)
	}
	if len(events) == 0 || events[len(events)-1].Kind != EventEnginePrompt {
		return nil
	}
	var prompt enginePromptPayload
	if err = json.Unmarshal([]byte(events[len(events)-1].Payload), &prompt); err != nil {
		return fmt.Errorf("decode failed service prompt: %w", err)
	}
	if prompt.PromptID != id || !prompt.OwnerVerified || prompt.Sender != PromptSenderOwner {
		return nil
	}
	now := time.Unix(at, 0)
	reply := ServiceReply{
		ID: thread, Message: "failed/" + id,
		Text: "I couldn't confirm the result. Check current status before requesting another change.",
	}
	if replyErr := reply.applyEngine(ctx, q, now); replyErr != nil {
		return replyErr
	}
	done := "done"
	return (EngineSet{ID: thread, Changes: EngineChanges{State: &done}}).applyEngine(ctx, q, now)
}
