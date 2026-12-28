package delivery

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/delivery/brief"
	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func (c *Controller) takeDirection(ctx context.Context, s *state, id string) error {
	if id == "" || id != s.record.Conversation {
		return invalid("select the originating owner conversation")
	}
	row, err := c.db.EngineSession(ctx, id)
	if err != nil || row.Kind != store.KindEngine {
		return stale("the originating conversation is unavailable")
	}
	// Launch records the step before saving its running state. Leave recovery
	// responsible for that step even if the controller crashed in between.
	for _, i := range s.Invocations {
		if i.Role != director || i.State != queued {
			continue
		}
		if _, err = c.db.Step(ctx, i.Id); !errors.Is(err, store.ErrNoStep) {
			return stale("let the controller reconcile the queued Director before transfer")
		}
	}
	return s.transferDirector(id)
}

// A session may direct several Designs whose local notice IDs are identical.
func directorPromptID(s *state, n *v1.Notice) string { return "delivery-" + s.id + "-" + n.Id }

// Caller marks are cleared transactionally when an unstarted prompt is
// discarded. DeliveredTo alone cannot tell whether a holder took the event.
func (c *Controller) dispatchDirector(ctx context.Context, s *state) error {
	if s.DirectorSession == "" || s.gate.notifying != nil || !s.authorized(s.invocation(s.DirectorSession)) {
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
		req := enginehost.DeliverRequest{ID: n.Recipient, PromptID: key, Text: fmt.Sprintf(
			"You direct Design %s, generation %d. Inspect with delivery_inspect and record decisions with delivery_act.\n%s",
			s.id,
			s.Generation,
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
	if s.authorized(s.invocation(s.DirectorSession)) {
		for _, n := range s.Notices {
			if n.Id == s.gate.noticeID && n.SupersededBy == 0 && !n.Acknowledged {
				return
			}
		}
	}
	s.gate.notifying()
}
