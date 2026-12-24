package delivery

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/joshsymonds/orrery/internal/delivery/capture"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/delivery/knowledge"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const attemptPart = "attempt"

var errAwait = errors.New("await command change")

func (c *Controller) executionView(
	ctx context.Context,
	s *state,
	actor string,
	r *v1.InspectRequest,
) (*connect.Response[v1.InspectResponse], error) {
	i := s.invocation(actor)
	if actor != "" && i.GetState() != running {
		return nil, denied("inspect from an active commission")
	}
	if i.GetReviewTask() != nil && (!s.authorized(i) || !c.beforeDeadline(i) || r.Part != attemptPart) {
		return nil, denied("inspect only your captures and check results during Review")
	}
	out := &v1.InspectResponse{Version: s.version}
	var st *v1.ExecutionStatus
	switch r.Part {
	case environmentPart:
		out.Environment = s.Environment
		st = out.Environment.GetStatus()
	case "batch":
		b := s.batch(r.Id)
		if !canReadBatch(i, b) {
			return nil, denied("select an accessible retry batch")
		}
		out.Batch = b
		st = b.Status
	case attemptPart:
		a := s.visibleAttempt(i, r.Id)
		if a == nil {
			return nil, denied("select an accessible attempt")
		}
		out.Attempt = a
		st = a.Status
		if failure := c.outputSince(ctx, s, i, r, out); failure != nil {
			return nil, failure
		}

	default:
		return nil, invalid("await a batch or attempt by id")
	}
	if r.Await && inProgress(st) {
		return nil, errAwait
	}
	return connect.NewResponse(out), nil
}

func (c *Controller) outputSince(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	r *v1.InspectRequest,
	out *v1.InspectResponse,
) error {
	if out.Attempt.Observation != "" {
		d, err := knowledge.View(s.Design, i, "observations", out.Attempt.Observation)
		if err != nil || len(d.Observations) != 1 {
			return denied("observation outside this commission")
		}
		o := d.Observations[0]
		if failure := c.restoreOutput(ctx, s, o); failure != nil {
			return failure
		}
		out.Observation = o
	} else if out.Attempt.Execution != "" {
		var partial capture.Result
		if readPrivate(filepath.Join(c.spool(out.Attempt), "progress"), &partial) == nil {
			out.Observation = &v1.Observation{
				Attempt:   out.Attempt.Id,
				Redacted:  partial.Redacted,
				Truncated: true,
				Evidence:  &v1.Evidence{Subject: out.Attempt.Subject, Text: partial.Text, Limitations: "In progress"},
			}
		}
	}
	if o := out.Observation; o != nil {
		text := []rune(o.Evidence.Text)
		out.Cursor = int64(len(text))
		if r.Cursor < 0 || r.Cursor > out.Cursor {
			return invalid(fmt.Sprintf("select a cursor through %d", out.Cursor))
		}
		o.Evidence.Text = string(text[r.Cursor:])
	}
	return nil
}

func inProgress(st *v1.ExecutionStatus) bool {
	return st != nil && (st.Phase == pending || st.Phase == running)
}
func canReadBatch(i *v1.Invocation, b *v1.RetryBatch) bool {
	return b != nil && (i == nil || i.Role == director || b.Actor == i.Id)
}

func (s *state) visibleAttempt(i *v1.Invocation, id string) *v1.CommandAttempt {
	if linked := s.record.Consumers[id]; linked != "" {
		id = linked
	}
	a := s.attempt(id)
	if a == nil || !knowledge.CanRead(s.Design, i, a.Subject) {
		return nil
	}
	if i.GetReviewTask() != nil && a.Actor != i.Id &&
		!slices.Contains(s.candidate(i.Subject.Id).Checks, a.Observation) {
		return nil
	}
	return a
}
