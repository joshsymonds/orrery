package delivery

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/knowledge"
	"github.com/joshsymonds/orrery/internal/delivery/publication"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

func (s *state) authorized(i *v1.Invocation) bool {
	if i == nil || i.Generation != s.Generation || s.Execution != active || s.Delivered != nil {
		return false
	}
	return s.responsible(i)
}

func (s *state) responsible(i *v1.Invocation) bool {
	switch i.Role {
	case engineer:
		return s.change(i.Subject.Id).Engineer == i.Id
	case reviewer, shipper:
		if i.Consultation != "" {
			lead := s.invocation(i.Recipient)
			return lead != nil && lead.State == running && s.current(s.candidate(i.Subject.Id)) && s.latest(lead)
		}
		return s.current(s.candidate(i.Subject.Id)) && s.latest(i)
	case implementer:
		return s.assignment(i.Subject.Id).Execution == i.Id
	default:
		return true
	}
}

// Act records one decision of an authorized execution.
func (c *Controller) Act(
	ctx context.Context,
	r *connect.Request[v1.ActRequest],
) (*connect.Response[v1.ActResponse], error) {
	actor := r.Header().Get(protocol.HeaderSession)
	if err := c.authorize(ctx, actor); err != nil {
		return nil, err
	}
	if actor == "" {
		return nil, denied("act from a commissioned role")
	}
	m := r.Msg
	out := &v1.ActResponse{Id: m.OperationId}
	err := c.write(ctx, actor, m, out, func(s *state) error {
		i := s.invocation(actor)
		if i == nil {
			return denied("use the assigned session")
		}
		if i.State != running || m.Generation != s.Generation || i.Generation != s.Generation || !s.responsible(i) {
			return stale("execution or generation is no longer current")
		}
		if s.Execution == paused && m.GetObserve() == nil && m.GetFinding() == nil && m.GetNote() == "" {
			return stale("execution paused; report observations, findings or notes, or wait for resume")
		}
		if err := c.act(ctx, s, i, m, out); err != nil {
			return err
		}
		out.Version = s.version + 1
		c.decisionHistory(s, i, m)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(out), nil
}

func (c *Controller) act(ctx context.Context, s *state, i *v1.Invocation, m *v1.ActRequest, out *v1.ActResponse) error {
	switch a := m.Action.(type) {
	case *v1.ActRequest_Observe, *v1.ActRequest_Finding, *v1.ActRequest_Resolve, *v1.ActRequest_Note:
		id, err := knowledge.Record(s.Design, i, m, c.now())
		if err != nil {
			return invalid(err.Error())
		}
		out.Id = id
		return nil
	case *v1.ActRequest_Capture:
		return c.observe(ctx, s, i, m, out)
	case *v1.ActRequest_Assess:
		return s.assess(i, a.Assess)
	case *v1.ActRequest_Wait:
		return s.wait(i, a.Wait, out)
	case *v1.ActRequest_Ask:
		if err := s.wait(i, a.Ask, out); err != nil {
			return err
		}
		s.ask(i, a.Ask)
		return nil
	case *v1.ActRequest_Acknowledge:
		return s.acknowledge(i.Id, a.Acknowledge)
	default:
		return c.decision(ctx, s, i, m, out)
	}
}

func (c *Controller) decision(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
) error {
	switch a := m.Action.(type) {
	case *v1.ActRequest_Consult:
		if i.Role == reviewer && i.Consultation == "" {
			if strings.TrimSpace(a.Consult) == "" {
				return invalid("supply the specialist question")
			}
			peer := s.enqueue(reviewer, "specialist", i.Base, i.Subject)
			peer.Recipient = i.Id
			peer.Consultation = capture.Sanitize(a.Consult).Text
			out.Id = peer.Id
			return nil
		}
	case *v1.ActRequest_Commission:
		if i.Role == director {
			out.Id = a.Commission.Id
			return s.commission(ctx, a.Commission)
		}
	case *v1.ActRequest_Delegate:
		if i.Role == engineer {
			out.Id = a.Delegate.Id
			return s.delegate(ctx, i, a.Delegate)
		}
	case *v1.ActRequest_Submit:
		if i.Role == engineer {
			out.Id = a.Submit.Id
			return s.submit(ctx, i, a.Submit)
		}
	case *v1.ActRequest_Publish:
		if i.Role == shipper {
			return c.publish(ctx, s, i, m, out)
		}
	default:
		return s.judge(i, m)
	}
	return denied("outside this role; ask the responsible party")
}

func (s *state) judge(i *v1.Invocation, m *v1.ActRequest) error {
	switch a := m.Action.(type) {
	case *v1.ActRequest_Correct:
		if i.Role == director || i.Role == reviewer && i.Consultation == "" {
			return s.correct(i, a.Correct)
		}
	case *v1.ActRequest_Fulfill:
		if i.Role == director {
			return s.fulfill(i, a.Fulfill)
		}
	case *v1.ActRequest_Answer:
		if i.Role == director {
			return s.signal(a.Answer)
		}
		if i.Role == engineer {
			return s.answer(i, a.Answer)
		}
	default:
		return invalid("choose an action")
	}
	return denied("outside this role; ask the responsible party")
}

func (s *state) notify(recipient, source, cause string) {
	n := &v1.Notice{Id: fmt.Sprintf("notice-%d", len(s.Notices)+1), Recipient: recipient, Source: source, Cause: cause}
	s.Notices = append(s.Notices, n)
}

func (s *state) wait(i *v1.Invocation, signal *v1.Signal, out *v1.ActResponse) error {
	if signal.Event == "" || signal.Detail == "" {
		return invalid("name an event and the reason to wait")
	}
	w := &v1.Dependency{Reason: signal, Recipient: i.Id}
	s.Waits = append(s.Waits, w)
	for _, prior := range slices.Backward(s.Signals[i.PriorSignals:]) {
		if prior.Event == signal.Event {
			out.Answer = prior
			w.Satisfied = true
			break
		}
	}
	return nil
}

func (s *state) signal(signal *v1.Signal) error {
	if signal.Event == "" {
		return invalid("name the event")
	}
	s.Signals = append(s.Signals, signal)
	for _, w := range s.Waits {
		s.match(w, signal)
	}
	return nil
}

func (s *state) match(w *v1.Dependency, signal *v1.Signal) {
	i := s.invocation(w.Recipient)
	if w.Satisfied || signal.Event != w.Reason.Event {
		return
	}
	w.Satisfied = true
	if i.Generation != s.Generation || !s.responsible(i) {
		return
	}
	switch i.State {
	case ended:
		if awaits(i) {
			s.resume(i, w.Reason.Event)
		}
	case running:
		s.notify(i.Id, w.Reason.Event, "answer "+w.Reason.Event)
	}
}

func (s *state) resume(i *v1.Invocation, cause string) {
	if !s.latest(i) || !s.responsible(i) {
		return
	}
	if i.Role == engineer {
		ch := s.change(i.Subject.Id)
		if ch.Engineer == i.Id {
			s.assign(ch, cause)
		}
		return
	}
	next := s.enqueue(i.Role, cause, i.Base, i.Subject)
	next.Recipient = i.Recipient
	if i.Role == implementer && i.Revision != "" {
		next.Base = i.Revision
	}
	if i.Role == reviewer {
		s.Reviews = append(s.Reviews, &v1.Review{Candidate: i.Subject.Id, Execution: next.Id, Generation: s.Generation})
	}
	if i.Role == implementer {
		a := s.assignment(i.Subject.Id)
		a.Execution = next.Id
		a.Outcome = v1.AssignmentOutcome_ASSIGNMENT_OUTCOME_UNSPECIFIED
		a.Disposition = ""
	}
	if i.Role == shipper {
		s.release(i.Subject.Id).Execution = next.Id
	}
}

func (c *Controller) observe(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
) error {
	a := m.GetCapture()
	if err := knowledge.CheckBlueprints(s.Design, i, a.Blueprints); err != nil {
		return invalid(err.Error())
	}
	if len(a.Argv) == 0 {
		return invalid("supply command arguments")
	}
	dir, rev, origin := i.Workspace, i.Base, "capture"
	sub := i.Subject
	var dirty bool
	switch {
	case a.Release != "":
		if !s.canObserveRelease(i, a.Release, a.Destination, a.Argv[0]) {
			return denied("observe a confirmed executable at its destination")
		}
		sub = subject(releaseKind, a.Release)
		rev = s.candidate(a.Release).Revision
	case a.Revision != "":
		if i.Role != engineer || a.Revision != s.agreement().Base {
			return denied("select the agreed base for comparison")
		}
		rev, origin = a.Revision, "retrospective"
		dir = filepath.Join(c.root, "comparison-"+i.Id+"-"+m.OperationId)
		if err := workspace.Checkout(ctx, s.agreement().Repository, dir, rev); err != nil {
			return invalid(err.Error())
		}
		defer c.cleanup(ctx, s.agreement().Repository, dir)
	case i.Role == engineer || i.Role == implementer:
		var err error
		rev, dirty, err = workspace.Head(ctx, dir)
		if err != nil {
			return stale("cannot identify workspace")
		}
	}
	result, err := c.runCapture(ctx, s, i, m, dir)
	uncertain := errors.Is(err, publication.ErrUncertain)
	if uncertain {
		rev = ""
	} else if err != nil {
		return err
	}
	obs := c.observation(s, i.Id, m.OperationId, rev, sub, a.Argv, result)
	obs.Generation = i.Generation
	obs.Evidence.Blueprints = a.Blueprints
	obs.Origin = origin
	obs.Evidence.Limitations = limitations(a.Release, uncertain, dirty)
	out.Observation = obs
	return nil
}
func limitations(release string, uncertain, dirty bool) string {
	switch {
	case uncertain:
		return "Installed identity changed or could not be confirmed after execution. Revision unknown."
	case dirty:
		return "Workspace had uncommitted changes. Revision identifies HEAD only."
	case release != "":
		return "Verified installed content before and after execution only."
	default:
		return ""
	}
}
func (s *state) acknowledge(recipient, id string) error {
	for _, n := range s.Notices {
		if n.Recipient == recipient && n.Id == id {
			n.Acknowledged = true
			return nil
		}
	}
	return invalid("select a notice addressed to you")
}
func (c *Controller) observation(
	s *state,
	actor, id, rev string,
	sub *v1.Subject,
	argv []string,
	r capture.Result,
) *v1.Observation {
	o := &v1.Observation{
		Id:         id,
		Actor:      actor,
		Revision:   rev,
		Origin:     "capture",
		Generation: s.Generation,
		UnixMillis: c.now().UnixMilli(),
		Host:       r.Host,
		Evidence: &v1.Evidence{
			Subject: sub,
			Text:    r.Text,
		},
		ExitCode:  &r.ExitCode,
		Truncated: r.Truncated,
		Redacted:  r.Redacted,
	}
	var previous string
	for _, arg := range argv {
		clean := capture.Argument(previous, arg)
		previous = arg
		o.Truncated = o.Truncated || clean.Truncated
		o.Argv = append(o.Argv, clean.Text)
		o.Redacted = o.Redacted || clean.Redacted
	}
	s.Observations = append(s.Observations, o)
	return o
}

func (s *state) canObserveRelease(i *v1.Invocation, id, destination, program string) bool {
	r := s.release(id)
	return i.Role == director && r != nil && r.Released && slices.Contains(r.Destinations, destination) &&
		program == destination
}

func (s *state) assess(i *v1.Invocation, m *v1.Assessment) error {
	a := s.assignment(m.Assignment)
	if i.Role != engineer || a == nil || a.Change != i.Subject.Id {
		return denied("assess a contribution to your Change")
	}
	if s.invocation(a.Execution).State != ended || strings.TrimSpace(m.Explanation) == "" {
		return invalid("explain how you will use the returned work")
	}
	a.Disposition = capture.Sanitize(m.Explanation).Text
	return nil
}

func decisionDetail(m *v1.ActRequest) string {
	switch a := m.Action.(type) {
	case *v1.ActRequest_Resolve:
		return a.Resolve.Finding
	case *v1.ActRequest_Correct:
		return a.Correct.Finding
	case *v1.ActRequest_Assess:
		return a.Assess.Assignment
	case *v1.ActRequest_Commission:
		return a.Commission.Id
	case *v1.ActRequest_Delegate:
		return a.Delegate.Id
	case *v1.ActRequest_Submit:
		return a.Submit.Id
	default:
		return capture.Sanitize(m.GetNote()).Text
	}
}

// runCapture reserves the operation before releasing the Design lock. The
// command might have side effects, so a lost reply is never permission to
// run it again. Merge the fact into the latest state even after a pause.
func (c *Controller) runCapture(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	dir string,
) (capture.Result, error) {
	c.history(s, i.Id, m.OperationId, "capture started", "", i.Subject)
	if err := c.save(ctx, s); err != nil {
		return capture.Result{}, err
	}
	gate := s.gate
	gate.Unlock()
	a := m.GetCapture()
	var result capture.Result
	var runErr error
	if a.Release == "" {
		result, runErr = capture.Run(ctx, dir, a.Argv)
	} else {
		target := publication.Target{
			Repository:  s.agreement().Repository,
			Revision:    s.candidate(a.Release).Revision,
			Artifact:    s.agreement().Artifact,
			Destination: a.Destination,
		}
		result, runErr = target.Capture(ctx, a.Argv)
	}
	gate.Lock()
	if runErr != nil && !errors.Is(runErr, publication.ErrUncertain) {
		return capture.Result{}, invalid(runErr.Error())
	}
	current, err := c.load(ctx, s.id)
	if err != nil {
		return capture.Result{}, err
	}
	*s = *current
	if runErr != nil {
		return result, fmt.Errorf("capture Release: %w", runErr)
	}
	return result, nil
}

func (c *Controller) decisionHistory(s *state, i *v1.Invocation, m *v1.ActRequest) {
	c.history(s, i.Id, m.OperationId, actionName(m), decisionDetail(m), i.Subject)
	h := s.History[len(s.History)-1]
	h.Generation = i.Generation
	switch a := m.Action.(type) {
	case *v1.ActRequest_Commission:
		h.Subject = subject(changeKind, a.Commission.Id)
		h.Commission = a.Commission
	case *v1.ActRequest_Assess:
		id := a.Assess.Assignment
		h.Subject = subject(assignmentKind, id)
		h.Assessment = &v1.Assessment{Assignment: id, Explanation: s.assignment(id).Disposition}
	}
}
