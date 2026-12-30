package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/store"
)

// The envelope pins both halves before either service commits. Replaying it
// never asks a model to reinterpret the shipping half or selects a new project.
type repositoryDecision struct {
	Project  string              `json:"project,omitempty"`
	Checkout *v1.ProjectCheckout `json:"checkout,omitempty"`
	Defaults *repositoryRecord   `json:"defaults,omitempty"`
	Schedule bool                `json:"schedule,omitempty"`
	History  string              `json:"history,omitempty"`
	Control  []byte              `json:"control,omitempty"`
	Version  int64               `json:"version,omitempty"`
}

func shipLiteral(words, id string) bool {
	if strings.TrimSpace(id) == "" {
		return false
	}
	for before, after, found := strings.Cut(words, id); found; before, after, found = strings.Cut(after, id) {
		if (before == "" || strings.ContainsAny(before[len(before)-1:], " \t\n(,")) &&
			(after == "" || strings.ContainsAny(after[:1], " \t\n),;:!") || after == "." || strings.HasPrefix(after, ". ")) {
			return true
		}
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
	clause, direct := instructionClause(words, choice.Intent, choice.Target)
	if _, masked := capture.Prose(words); !direct || masked || v.Project == "" {
		return "No change. Use a direct instruction for this verified checkout, without secrets.", "", nil
	}
	plan := &repositoryDecision{Project: v.Project, Checkout: v.Checkout, Schedule: choice.Scheduling}
	if plan.Schedule {
		plan.History = history
	}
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
	return c.pinShipDecision(ctx, "shipchat/"+message, message, decision)
}

func (e *repositoryEdit) specified() bool {
	return e.Audience != nil || e.Verification != nil || e.Recovery != nil || e.Hold != nil ||
		e.Mandate != nil || e.Revoked != nil ||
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
	for _, other := range designs {
		if other.id != s.id && (shipLiteral(clause, other.id) || strings.Contains(" "+clause, " "+other.id+"/")) {
			return nil, 0, invalid("which Design should change?")
		}
	}
	m := &v1.ControlRequest{DesignId: s.id, Generation: s.Generation, OperationId: "shipchat-" + message}
	var body proto.Message
	switch choice.Action {
	case "shipping":
		i := new(v1.ShippingInstruction)
		m.Action = &v1.ControlRequest_Shipping{Shipping: i}
		body = i
	case grantApproval:
		g := new(v1.PublicationGrant)
		m.Action = &v1.ControlRequest_Grant{Grant: g}
		body = g
	case "audience":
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
	if !literalControl(m, clause) {
		return nil, 0, invalid("name the exact destinations, Candidate, instruction, batch or command in your request")
	}
	data, err := proto.Marshal(m)
	return data, s.version, errors.Join(err)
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
			member.Reason = words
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
		answer, failure := c.projectSchedulingTurn(ctx, message, d.Words, plan.History, id)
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

func (c *Controller) applyDefaults(ctx context.Context, repo string, next repositoryRecord) (string, error) {
	current, err := c.readRepository(ctx, next.Project)
	if err != nil {
		return "", err
	}
	if current.Version == next.Version && current.Policy.Provenance == next.Policy.Provenance {
		return current.Policy.display(), nil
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
		if !shipLiteral(words, strings.Join(b.Command, " ")) {
			return false
		}
		for _, w := range b.Writes {
			names = append(names, w.Kind, w.Id, w.Action)
		}
	}
	return !slices.ContainsFunc(names, func(name string) bool { return !shipLiteral(words, name) })
}
