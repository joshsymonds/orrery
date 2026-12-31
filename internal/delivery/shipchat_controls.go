package delivery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/store"
)

// The envelope pins both halves before either service commits. Replaying it
// never asks a model to reinterpret the shipping half or selects a new project.
type repositoryDecision struct {
	Project   string              `json:"project,omitempty"`
	Checkout  *v1.ProjectCheckout `json:"checkout,omitempty"`
	Defaults  *repositoryRecord   `json:"defaults,omitempty"`
	Schedule  bool                `json:"schedule,omitempty"`
	History   string              `json:"history,omitempty"` // Only present on older decisions.
	Scheduler *schedulerDecision  `json:"scheduler,omitempty"`
	Control   []byte              `json:"control,omitempty"`
	Version   int64               `json:"version,omitempty"`
}

func shipLiteral(words, id string) bool {
	if strings.TrimSpace(id) == "" {
		return false
	}
	for start := 0; start < len(words); {
		offset := strings.Index(words[start:], id)
		if offset < 0 {
			break
		}
		at := start + offset
		after := words[at+len(id):]
		if (at == 0 || strings.ContainsAny(words[at-1:at], " \t\n(,")) &&
			(after == "" || strings.ContainsAny(after[:1], " \t\n),;:!") || after == "." || strings.HasPrefix(after, ". ")) {
			return true
		}
		start = at + 1
	}
	return false
}

func (c *Controller) planRepository(
	ctx context.Context,
	v repositoryContext,
	designs []*state,
	choice shipChoice,
	message, words, history string,
) (string, string, error) {
	clause, direct := choice.repositoryInstruction(words)
	if !direct || v.Project == "" {
		return "No change. Use a direct instruction for this verified checkout, without secrets.", "", nil
	}
	plan := &repositoryDecision{Project: v.Project, Checkout: v.Checkout, Schedule: choice.Scheduling}

	var err error
	switch choice.Action {
	case "defaults":
		var edit repositoryEdit
		dec := json.NewDecoder(strings.NewReader(choice.Details))
		dec.DisallowUnknownFields()
		if !edit.decode(dec) || !edit.specified() || choice.Target != "" {
			return "No change. Clarify the project defaults to change.", "", nil
		}
		var next repositoryRecord
		next, err = v.update(edit, clause, message, c.now().UnixMilli())
		plan.Defaults = &next
	case "schedule":
		if !plan.Schedule || choice.Target != "" {
			return "No change. Specify a scheduling preference for this project.", "", nil
		}
	default:
		plan.Control, plan.Version, err = choice.control(designs, clause, message)
	}
	if err != nil {
		return shipRefusal(err)
	}
	decision := shipDecision{Repository: v.Repository, Words: words, Plan: plan}
	return c.pinRepository(ctx, v, decision, message, history)
}

func (c *Controller) pinRepository(
	ctx context.Context,
	view repositoryContext,
	d shipDecision,
	message, history string,
) (string, string, error) {
	if view.Original.Identity != digestID(d.Repository, view.Project, d.Words) {
		return "No change. Please repeat the instruction for the current checkout.", "", nil
	}
	if d.Plan != nil && d.Plan.Defaults != nil && view.Original.Defaults != view.Version {
		return "No change. The project defaults changed during this request.", "", nil
	}
	if d.Plan != nil && d.Plan.Schedule {
		if view.Project == "" || view.Scheduling == nil {
			return "No change. Verify the project and current Scheduler preferences first.", "", nil
		}
		key := "scheduler.project." + digestOf(message)
		schedule, err := c.interpretSchedule(
			ctx,
			key,
			d.Words,
			history,
			*view.Scheduling,
			c.schedulerProjects(ctx),
			roster{},
			view.Project,
		)
		if err != nil {
			return "", "", err
		}
		view.Original.checkSchedule(&schedule)
		d.Plan.Scheduler = &schedule
	}
	return c.pinShipDecision(ctx, "shipchat/"+message, message, d)
}

func (e *repositoryEdit) specified() bool {
	return e.InheritLimit || e.InheritWait || e.Audience != nil || e.Verification != nil || e.Recovery != nil ||
		e.Hold != nil ||
		e.Mandate != nil ||
		e.Revoked != nil ||
		e.Limit != nil ||
		e.WaitSeconds != nil ||
		e.Windows != nil ||
		len(e.Destinations)+len(e.Exclusions)+len(e.RemoveDestinations)+len(e.RemoveExclusions) > 0
}

func (choice shipChoice) control(designs []*state, clause, message string) ([]byte, int64, error) {
	s := find(designs, choice.Target)
	if s == nil || s.closed() || !shipLiteral(clause, s.id) && !strings.Contains(" "+clause, " "+s.id+"/") {
		return nil, 0, invalid("name the exact open Design in your instruction")
	}
	m := &v1.ControlRequest{DesignId: s.id, Generation: s.Generation, OperationId: "shipchat-" + message}
	var body proto.Message
	switch choice.Action {
	case shipControl:
		i := new(v1.ShippingInstruction)
		m.Action = &v1.ControlRequest_Shipping{Shipping: i}
		body = i
	case grantApproval:
		g := new(v1.PublicationGrant)
		m.Action = &v1.ControlRequest_Grant{Grant: g}
		body = g
	case shipAudience:
		a := new(v1.AudienceDecision)
		m.Action = &v1.ControlRequest_Audience{Audience: a}
		body = a
	case "rollout":
		r := new(v1.RolloutDecision)
		m.Action = &v1.ControlRequest_Rollout{Rollout: r}
		body = r
	default:
		return nil, 0, invalid("unknown shipping action")
	}
	if err := protojson.Unmarshal([]byte(choice.Details), body); err != nil {
		return nil, 0, invalid("clarify the shipping settings")
	}
	if competingDesign(designs, m, clause) {
		return nil, 0, invalid("which Design should change?")
	}
	if !literalControl(m, clause) {
		return nil, 0, invalid("name the exact destinations, Candidate, instruction, batch or command in your request")
	}
	data, err := proto.Marshal(m)
	return data, s.version, errors.Join(err)
}

func competingDesign(designs []*state, m *v1.ControlRequest, clause string) bool {
	for _, other := range designs {
		if other.id == m.DesignId {
			continue
		}
		if strings.Contains(" "+clause, " "+other.id+"/") ||
			shipLiteral(clause, other.id) && !audienceReference(m.GetAudience(), clause, other.id) {
			return true
		}
	}
	return false
}

// A member named in a distinct audience role need not be a second Design.
// Never let the model erase a competing mention by adding it to members.
func audienceReference(a *v1.AudienceDecision, clause, id string) bool {
	if !slices.ContainsFunc(a.GetMembers(), func(member *v1.AudienceMember) bool {
		return member.Target == id || slices.Contains(member.Destinations, id)
	}) {
		return false
	}
	fields := strings.Fields(clause)
	for j, field := range fields {
		if !shipLiteral(field, id) {
			continue
		}
		if j == 0 {
			return false
		}
		role := strings.TrimSuffix(strings.ToLower(fields[j-1]), ":")
		if role == "to" && j >= 2 && strings.EqualFold(fields[j-2], shipAudience) {
			role = shipAudience
		}
		switch role {
		case "require", "exclude", "defer", "target", "destination", shipAudience:
			return !shipLiteral(strings.Join(fields[j+1:], " "), id)
		default:
			return false
		}
	}
	return false
}

func literalControl(m *v1.ControlRequest, words string) bool {
	var names []string
	var candidate string
	switch {
	case m.GetGrant() != nil:
		g := m.GetGrant()
		candidate = g.Candidate
		names = g.Destinations
	case m.GetRollout() != nil:
		r := m.GetRollout()
		r.Reason = words
		candidate = r.Candidate
		names = slices.Clone(r.Rollback)
		for _, name := range []string{r.Transition, r.Settled, r.Incident} {
			if name != "" {
				names = append(names, name)
			}
		}
	case m.GetAudience() != nil:
		a := m.GetAudience()
		a.OwnerInstruction, a.Source, a.Observed = "", words, 0
		for _, member := range a.Members {
			names = append(names, member.Target)
			names = append(names, member.Destinations...)
			member.Reason = ""
			if member.State != v1.AudienceState_AUDIENCE_STATE_REQUIRED {
				member.Reason = "Owner instruction in audience decision source"
			}
		}
	default:
		return literalInstruction(m.GetShipping(), words)
	}
	if candidate != "" && !shipLiteral(words, m.DesignId+"/"+candidate) && !shipLiteral(words, candidate) {
		return false
	}
	return !slices.ContainsFunc(names, func(name string) bool { return !shipLiteral(words, name) })
}

func (c *Controller) pinShipDecision(ctx context.Context, key, message string, d shipDecision) (string, string, error) {
	data, err := json.Marshal(d)
	if err != nil {
		return "", "", fmt.Errorf("encode Shipper decision: %w", err)
	}
	row := store.DeliveryRecord{ID: key, Version: 1, Closed: true, Data: data}
	if err = c.db.SaveDeliveryVersion(ctx, row, nil, nil); err != nil {
		return "", "", fmt.Errorf("save Shipper decision: %w", err)
	}
	return c.applyShipDecision(ctx, row, d.Repository, message, d.Words)
}

func (c *Controller) applyRepository(ctx context.Context, d shipDecision, message string) (string, string, error) {
	plan := d.Plan
	id, err := c.repositoryID(ctx, d.Repository, plan.Checkout)
	if err != nil {
		return "", "", err
	}
	if id == "" || id != plan.Project {
		return "No change. The checkout identity changed.", "", nil
	}
	var reply string
	switch {
	case plan.Defaults != nil:
		reply, err = c.applyDefaults(ctx, d.Repository, *plan.Defaults)
	case plan.Control != nil:
		reply, err = c.applyShippingControl(ctx, d.Repository, plan)
	case d.Target.Action != "":
		reply, _, err = c.applyShipTarget(ctx, d, message)
	}
	if err != nil {
		switch connect.CodeOf(err) {
		case connect.CodeFailedPrecondition,
			connect.CodePermissionDenied,
			connect.CodeInvalidArgument,
			connect.CodeAlreadyExists:
			return shipRefusal(err)
		default:
			return "", "", err
		}
	}
	if plan.Schedule {
		answer, failure := c.applyProjectSchedule(ctx, message, d)
		if failure != nil {
			if ctx.Err() != nil {
				return "", "", errors.Join(ctx.Err())
			}
			answer = "Scheduling unconfirmed. Check current preferences."
		}
		reply = strings.TrimSpace(reply + "\nScheduler · " + answer)
	}
	return reply, "", nil
}

func (c *Controller) applyProjectSchedule(ctx context.Context, message string, d shipDecision) (string, error) {
	key := "scheduler.project." + digestOf(message)
	schedule := d.Plan.Scheduler
	if schedule == nil {
		// Older envelopes stored only the request. Replay an existing
		// Scheduler decision, never interpret old words against new limits.
		version, _, err := c.db.SchedulingRecord(ctx, key)
		if err != nil {
			return "", fmt.Errorf("read prior Scheduler decision: %w", err)
		}
		if version == 0 {
			return "No confirmed scheduling decision. Check current preferences.", nil
		}
		return c.projectSchedulingTurn(ctx, message, d.Words, d.Plan.History, d.Plan.Project)
	}
	if schedule.ProjectID != d.Plan.Project || schedule.Words != digestOf(d.Words) {
		return "", invalid("Scheduler decision changed")
	}
	if err := c.applySchedulerDecision(ctx, key, schedule); err != nil {
		return "", err
	}
	return c.schedulerReadback(ctx, c.schedulerProjects(ctx), *schedule)
}

func (c *Controller) applyDefaults(ctx context.Context, repo string, next repositoryRecord) (string, error) {
	current, err := c.readRepository(ctx, next.Project)
	if err != nil {
		return "", err
	}
	if current.Version == next.Version && current.Policy.Provenance == next.Policy.Provenance {
		return current.Policy.display(), nil
	}
	if current.Version > next.Version {
		receipt, failure := c.db.DeliveryOutput(ctx, "repository/"+next.Project, next.Policy.Provenance)
		if failure != nil && !errors.Is(failure, sql.ErrNoRows) {
			return "", fmt.Errorf("read project decision receipt: %w", failure)
		}
		if string(receipt) == fmt.Sprint(next.Version) {
			return "Recorded earlier. Current terms · " + current.Policy.display(), nil
		}
	}
	if current.Version+1 != next.Version {
		return "", stale("project defaults changed. Check the current terms")
	}
	if failure := c.saveRepository(ctx, next); failure != nil {
		return "", failure
	}
	c.notifyShipper(repo)
	c.wakeDesign(laneID(repo))
	return next.Policy.display(), nil
}

func (c *Controller) applyShippingControl(ctx context.Context, repo string, p *repositoryDecision) (string, error) {
	m := new(v1.ControlRequest)
	if err := proto.Unmarshal(p.Control, m); err != nil {
		return "", invalid("unreadable shipping decision")
	}
	out := new(v1.ControlResponse)
	err := c.write(ctx, owner, m, out, func(s *state) error {
		if s.closed() || s.Generation != m.Generation || s.version != p.Version || s.agreement().Repository != repo {
			return stale("the Design changed. Review current shipping terms")
		}
		if err := c.shippingControl(ctx, s, m); err != nil {
			return err
		}
		out.Version = s.version + 1
		c.history(s, owner, m.OperationId, actionName(m), controlDetail(m), subject(designKind, s.id))
		return nil
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(
		"Recorded owner decision %s/%s for generation %d. %s",
		m.DesignId,
		m.OperationId,
		m.Generation,
		controlDetail(m),
	), nil
}

func shipRefusal(err error) (string, string, error) {
	return "No change. " + err.Error(), "", nil
}

func (e *repositoryEdit) decode(dec *json.Decoder) bool {
	return dec.Decode(e) == nil && errors.Is(dec.Decode(new(any)), io.EOF)
}

func literalInstruction(i *v1.ShippingInstruction, words string) bool {
	var names []string
	i.Text = words
	for _, name := range []string{i.Destination, i.Change, i.Dissolve, i.Withdraw} {
		if name != "" {
			names = append(names, name)
		}
	}
	names = append(names, i.Approve...)
	for _, effect := range i.Effects {
		names = append(names, effect.Kind, effect.Id, effect.Action)
	}
	if b := i.Binding; b != nil {
		names = append(names, b.Id)
		if b.Host != "" {
			names = append(names, b.Host)
		}
		if b.Revision != "" {
			names = append(names, b.Revision)
		}
		if !literalBindingCommand(words, b.Command) {
			return false
		}
		for _, w := range b.Writes {
			names = append(names, w.Kind, w.Id, w.Action)
		}
	}
	return !slices.ContainsFunc(names, func(name string) bool { return !shipLiteral(words, name) })
}
