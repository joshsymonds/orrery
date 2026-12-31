package delivery

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
)

const projectSchedulingInstruction = `
This is the current project's owner conversation. Ignore shipping directions and handle scheduling only.
Use status if there is no scheduling edit. For a preference or exclusion for this project only,
use prefer, unprefer, exclude or unexclude. If the owner also restricts private inputs to that host,
set privateOnly true on prefer. A preference alone grants no access and sets no restriction.
If the private host is unclear ask which host. For an explicit additional project scheduling spend ceiling
use limit or include total in a preference or exclusion. Copy the dollar amount including $. Ignore shipping costs.
Use unlimit to lift the additional ceiling. Leave project empty for this project. Include the
entire current direct instruction including any shipping directions in intent. No fleet changes.`

func (c *Controller) projectSchedulingFacts(ctx context.Context, projectID string) (string, error) {
	if projectID == "" {
		return "", invalid("missing scheduling project")
	}
	snap, err := c.schedulingSnapshot(ctx)
	if err != nil {
		return "", err
	}
	return projectScheduleSummary(snap, projectID), nil
}

func projectScheduleSummary(snap fleet.Snapshot, id string) string {
	var out strings.Builder
	out.WriteString(
		"Scheduler — use available eligible hosts. Existing project spending limits and private access grants still apply.",
	)
	if rule, ok := snap.PrivateHosts[id]; ok {
		fmt.Fprintf(
			&out,
			"\nPrivate inputs only on %s for direct and scheduled commands. Existing grants still required.",
			rule.Host,
		)
	}
	if a, ok := snap.ProjectLimits[id]; ok {
		out.WriteString(" " + describeLimit(a))
	}
	for _, h := range snap.Hosts {
		details := ""
		switch {
		case h.Host.Unavailable:
			details = "waiting for verified inventory"
		case h.Host.ForProject != "" && h.Host.ForProject != id || h.Owner.ProjectReason(id) != nil:
			details = "ineligible for this project"
		case h.Draining:
			details = "draining"
		case !h.Owner.ReservedUntil.IsZero():
			details = "reserved"
		case h.Owner.Only == id:
			details = "exclusive to this project"
		}
		if slices.Contains(h.Owner.Preferred, id) {
			details += " · Preferred by owner"
		}
		if slices.Contains(h.Owner.Excluded, id) {
			details += " · Excluded by owner"
		}
		fmt.Fprintf(
			&out,
			"\n%s (%g CPU, %d MiB, %d micros/hour) %s",
			h.Host.ID,
			float64(h.Host.Capacity.MilliCPU)/milliPerCPU,
			h.Host.Capacity.Memory/mebibyte,
			h.Host.MicrosPerHour,
			details,
		)
	}
	return out.String()
}

func (c *Controller) projectSchedulingTurn(
	ctx context.Context,
	messageID, words, history, projectID string,
) (string, error) {
	if projectID == "" {
		return "", invalid("missing scheduling project")
	}
	return c.schedulingTurn(ctx, messageID, words, history, projectID)
}

func (i schedulerIntent) forProject(
	key, words, id string,
	s fleet.Snapshot,
	p schedulerProjects,
) (*fleet.PolicyChange, string) {
	switch i.Action {
	case schedulerRead, schedulerClarify:
		return i.resolve(key, s, p)
	case preferProject, unpreferProject, excludeProject, unexcludeProject:
	default:
		return nil, "No change. Use the fleet Scheduler for changes affecting other projects."
	}
	if !i.direct(words) || !literalName(i.Intent, i.Host) || i.Seconds != 0 || i.Question != "" {
		return nil, "No change. Please give a direct scheduling instruction for this project."
	}
	if i.Project != "" {
		if match, _ := p.resolve(i.Project); match != id {
			return nil, "No change. Please name this project unambiguously."
		}
	}
	for _, h := range s.Hosts {
		if h.Host.ID != i.Host {
			continue
		}
		if i.Action == excludeProject && h.Owner.Only == id {
			return nil, "No change. End the exclusive rule in the fleet Scheduler first."
		}
		change := &fleet.PolicyChange{
			Project:  id,
			Host:     i.Host,
			Action:   i.Action,
			Revision: h.Owner.Revision,
			Message:  key,
		}
		if i.PrivateOnly {
			change.PrivateOnly = true
			change.PriorPrivate = s.PrivateHosts[id].Message
		}
		if i.Total != "" {
			return i.withLimit(change, s)
		}
		return change, ""
	}
	return nil, "Which enrolled host should I use for this project?"
}

const (
	projectLimitAction = "limit"
	projectLiftAction  = "unlimit"
)

func (i schedulerIntent) projectBudget(
	key, words, id string,
	s fleet.Snapshot,
	p schedulerProjects,
) (*fleet.PolicyChange, string) {
	if i.Host != "" || i.Seconds != 0 || i.Question != "" || !i.direct(words) {
		return nil, "No change. Give a direct spending limit for one project."
	}
	if i.Project != "" {
		match, reply := p.resolve(i.Project)
		if reply != "" {
			return nil, reply
		}
		if id != "" && match != id {
			return nil, "No change. That is a different project."
		}
		id = match
	}
	if id == "" {
		return nil, "Which project should this limit apply to?"
	}
	change := &fleet.PolicyChange{Message: key, Project: id, Action: i.Action}
	return i.withLimit(change, s)
}

func (i schedulerIntent) withLimit(change *fleet.PolicyChange, s fleet.Snapshot) (*fleet.PolicyChange, string) {
	total, ok := ownerMicros(i.Intent, i.Total)
	if !ok || (i.Total == "") != (i.Action == projectLiftAction) || i.Hourly != "" {
		return nil, "No change. Give a total project scheduling limit in dollars, or ask to lift it."
	}
	change.Limit = &total
	change.Prior = s.ProjectLimits[change.Project].Message
	return change, ""
}

func describeLimit(a fleet.ProjectLimit) string {
	if a.Lifted {
		return "Owner lifted the additional scheduling limit."
	}
	return fmt.Sprintf(
		"Owner scheduling limit %d micros total, %d settled. Project funding still required.",
		a.Total,
		a.Spent,
	)
}
