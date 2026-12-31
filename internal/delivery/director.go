package delivery

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/vada/internal/delivery/brief"
	"github.com/joshsymonds/vada/internal/enginehost"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/store"
)

func (c *Controller) checkDirector(ctx context.Context, s *state, id string) error {
	if id == "" || protocol.DeliverySession(id) || s.record.Conversation != "" && id != s.record.Conversation {
		return invalid("select the originating owner conversation")
	}
	row, err := c.db.EngineSession(ctx, id)
	if err != nil || row.Kind != store.KindEngine {
		return stale("the originating conversation is unavailable")
	}
	return nil
}

func (c *Controller) takeDirection(ctx context.Context, s *state, id string) error {
	if err := c.checkDirector(ctx, s, id); err != nil {
		return err
	}
	if err := c.transferReady(ctx, s); err != nil {
		return err
	}
	if s.record.Conversation == "" && s.combination() == nil {
		s.record.Conversation = id
	}
	return s.transferDirector(id)
}

func (c *Controller) transferReady(ctx context.Context, s *state) error {
	// Launch records the step before saving its running state. Leave recovery
	// responsible for that step even if the controller crashed in between.
	for _, i := range s.Invocations {
		if i.Role != director || i.State != queued {
			continue
		}
		if _, err := c.db.Step(ctx, i.Id); !errors.Is(err, store.ErrNoStep) {
			return stale("let the controller reconcile the queued Director before transfer")
		}
	}
	return nil
}

// A session may direct several Designs whose local notice IDs are identical.
func directorPromptID(s *state, n *v1.Notice) string { return "delivery-" + s.id + "-" + n.Id }

// Caller marks are cleared transactionally when an unstarted prompt is
// discarded. DeliveredTo alone cannot tell whether a holder took the event.
func (c *Controller) dispatchDirector(ctx context.Context, s *state) error {
	if c.DirectorEvent == nil || s.DirectorSession == "" || s.gate.notifying != nil ||
		!s.authorized(s.invocation(s.DirectorSession)) {
		return nil
	}
	for _, n := range s.Notices {
		if n.Recipient != s.DirectorSession || n.Acknowledged || n.SupersededBy != 0 {
			continue
		}
		key := directorPromptID(s, n)
		if n.DeliveredTo != "" {
			marked, err := c.db.CallerEventMarked(ctx, key, n.Recipient)
			if err != nil {
				return fmt.Errorf("read Director notice: %w", err)
			}
			if marked {
				continue
			}
		}
		guidance := ""
		if (n.Cause == agreementCause || n.Cause == "amendment") && s.agreement().GetAuthorizeWork() {
			guidance = "Own build and test setup within the Design. Use project conventions and arrange any fixtures. " +
				"Verify each commissioned Engineer starts and resolve holds before reporting progress.\n"
		}
		req := enginehost.DeliverRequest{ID: n.Recipient, PromptID: key, Text: fmt.Sprintf(
			"You direct Design %s, generation %d. Inspect with delivery_inspect and record decisions with delivery_act.\n%s%s",
			s.id,
			s.Generation,
			guidance,
			brief.Notice(s.Design, n),
		)}
		c.startDirectorNotice(ctx, s, n.Id, req)
		break
	}
	return nil
}

func (c *Controller) startDirectorNotice(
	parent context.Context,
	s *state,
	notice string,
	req enginehost.DeliverRequest,
) {
	ctx, cancel := context.WithCancel(parent)
	gate, id, generation := s.gate, s.id, s.Generation
	gate.notifying = cancel
	gate.noticeID = notice
	gate.noticeSession = req.ID
	c.wg.Go(func() {
		defer cancel()
		err := c.DirectorEvent(ctx, req)
		if err == nil {
			err = c.db.MarkCallerEvent(ctx, req.PromptID, req.ID, c.now())
		}
		gate.Lock()
		defer gate.Unlock()
		gate.notifying = nil
		if ctx.Err() != nil {
			if parent.Err() == nil {
				c.wakeDesign(id)
			}
			return
		}
		if errors.Is(err, enginehost.ErrSessionBusy) || errors.Is(err, enginehost.ErrCallerQuiet) ||
			errors.Is(err, enginehost.ErrCallerStopped) {
			return
		}
		if err == nil {
			err = c.recordDirectorNotice(ctx, id, generation, notice, req.ID)
		}
		if err != nil {
			c.recoverLater(ctx, id, err)
		}
	})
}

// Reload after delivery so a concurrent decision cannot be overwritten.
func (c *Controller) recordDirectorNotice(
	ctx context.Context,
	id string,
	generation int64,
	notice, session string,
) error {
	s, err := c.load(ctx, id)
	if err != nil {
		return err
	}
	if s.closed() || s.Generation != generation || s.DirectorSession != session {
		return nil
	}
	for _, n := range s.Notices {
		if n.Id == notice && n.Recipient == session && !n.Acknowledged {
			n.DeliveredTo = session
			c.history(s, controllerActor, "", "notice", n.Id, subject(designKind, id))
			return c.save(ctx, s)
		}
	}
	c.wakeDesign(id)
	return nil
}

// A pause, amendment, answer or closure can race a remote session resume.
func (s *state) cancelObsoleteNotice() {
	if s.gate.notifying == nil {
		return
	}
	if s.gate.noticeSession == s.DirectorSession && s.authorized(s.invocation(s.DirectorSession)) {
		for _, n := range s.Notices {
			if n.Id == s.gate.noticeID && n.SupersededBy == 0 && !n.Acknowledged {
				return
			}
		}
	}
	s.gate.notifying()
}

// Older records can have an origin but no binding. Recover that identity
// without starting a conversation, reopening work, or answering a question.
func (c *Controller) restoreDirector(ctx context.Context, s *state) error {
	if s.closed() || s.Generation == 0 || s.DirectorSession != "" {
		return nil
	}
	id, err := c.origin(ctx, s)
	if err != nil {
		return err
	}
	if id == "" || protocol.DeliverySession(id) {
		return nil
	}
	row, err := c.db.EngineSession(ctx, id)
	if errors.Is(err, store.ErrNoEngineSession) || err == nil && row.Kind != store.KindEngine {
		return nil
	}
	if err != nil {
		return fmt.Errorf("recover Director conversation: %w", err)
	}
	if !c.transferSettled(ctx, s) {
		return nil
	}
	s.record.Conversation = id
	if failure := s.transferDirector(id); failure != nil {
		return failure
	}
	c.history(s, controllerActor, "", "Director restored", id, subject(designKind, s.id))
	return c.save(ctx, s)
}

// An already launched legacy turn needs reconciliation before transfer.
func (c *Controller) transferSettled(ctx context.Context, s *state) bool {
	return c.transferReady(ctx, s) == nil &&
		!slices.ContainsFunc(
			s.Invocations,
			func(i *v1.Invocation) bool { return i.Role == director && i.State == running },
		)
}

func (c *Controller) origin(ctx context.Context, s *state) (string, error) {
	id := s.record.Conversation
	if b := s.combination(); b != nil {
		for _, m := range slices.Backward(b.Members) {
			source, err := c.snapshot(ctx, m.Design)
			if err != nil {
				return "", err
			}
			id = cmp.Or(source.DirectorSession, source.record.Conversation)
			if id != "" && !protocol.DeliverySession(id) {
				break
			}
		}
	}
	return id, nil
}

func (c *Controller) indexDirector(s *state) {
	if s.closed() || s.DirectorSession == "" {
		c.directors.Delete(s.id)
		return
	}
	c.directors.Store(s.id, s.DirectorSession)
}

// TurnEnded reconciles unanswered questions when their conversation finishes.
// Multiple Designs can share a conversation. The store callback never waits on a Design lock.
func (c *Controller) TurnEnded(session string) {
	if protocol.DeliverySession(session) {
		return
	}
	c.directors.Range(func(id, value any) bool {
		if design, ok := id.(string); ok && value == session {
			c.wakeDesign(design)
		}
		return true
	})
}
