package delivery

import (
	"context"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/ownerintent"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

const (
	commandHostsOnly = "command-hosts"
	bindingHostsOnly = "binding-hosts"
	revokeHosts      = "revoke-hosts"
)

// Edit the current grant, never restore a stale snapshot or reread local
// secrets. Keep the Scheduler's current decision through source publication.
func (c *Controller) conversationEnvironment(ctx context.Context, s *state, m *v1.ControlRequest) error {
	r := m.GetEnvironment()
	if r == nil || len(r.Bindings)+len(r.Files)+len(r.Export)+len(r.Dependencies) != 0 ||
		r.Share || r.Scheduling != nil || r.Recipe != "" {
		return denied(
			"select tracked activation inputs or hosts here; keep private values and setup commands out of chat",
		)
	}
	p, err := c.currentProfile(ctx, s)
	if err != nil {
		return err
	}
	s.observedSource = proto.CloneOf(p.Public)
	if r.Activate == reuseRelease {
		return c.configure(ctx, s, r, m.PreserveChecksFrom)
	}
	if m.PreserveChecksFrom != "" && m.PreserveChecksFrom != p.Public.Version {
		return stale("select checks from the current environment")
	}
	if failure := c.checkConversationHosts(m.OwnerInstruction, r); failure != nil {
		return failure
	}
	if failure := p.editRecipe(ctx, s.agreement(), m); failure != nil {
		return failure
	}
	return c.saveProfile(s, p)
}

func (p *profile) editRecipe(ctx context.Context, agreement *v1.AgreeRequest, m *v1.ControlRequest) error {
	r := m.GetEnvironment()
	current := p.Public.Recipe
	switch r.Activate {
	case commandHostsOnly, bindingHostsOnly, revokeHosts:
		return replaceHosts(current, r)
	}
	// Only activation approval supersedes automatic input discovery.
	p.FromHost, p.FromCheckout, p.Approved = false, false, nil
	p.Public.Provenance = sourceApproval
	if r.ApprovedRevision == "" {
		r.ApprovedRevision = agreement.Base
	}
	if r.ApprovedRevision != agreement.Base && !ownerintent.Names(m.OwnerInstruction, r.ApprovedRevision) {
		return denied("use the agreed base or name the exact approval revision")
	}
	if current.Recipe != "" {
		return denied("use reuse-release or edit host permissions without replacing the registered recipe")
	}
	current.Activate, current.Shell, current.Inputs = r.Activate, r.Shell, r.Inputs
	current.ApprovedRevision = r.ApprovedRevision
	if len(r.CommandHosts) != 0 {
		current.CommandHosts = r.CommandHosts
	}
	if len(r.BindingHosts) != 0 {
		current.BindingHosts = r.BindingHosts
	}
	if err := p.pinInputs(ctx, agreement.Repository, current); err != nil {
		return invalid(err.Error())
	}
	return nil
}

func (c *Controller) checkConversationHosts(words string, r *v1.ProjectRecipe) error {
	for _, host := range slices.Concat(r.CommandHosts, r.BindingHosts) {
		if host == "" || !ownerintent.Names(words, host) {
			return denied("name each destination host in the owner instruction")
		}
		if r.Activate == revokeHosts {
			continue // A removed node may no longer be reachable or configured.
		}
		if _, err := c.placementFiles(host); err != nil {
			return invalid(err.Error())
		}
	}
	return nil
}

func replaceHosts(current, r *v1.ProjectRecipe) error {
	only := &v1.ProjectRecipe{Activate: r.Activate}
	switch r.Activate {
	case revokeHosts:
		only.CommandHosts, only.BindingHosts = r.CommandHosts, r.BindingHosts
		if !proto.Equal(only, r) || len(r.CommandHosts)+len(r.BindingHosts) == 0 {
			return invalid("supply only the hosts to remove from each list")
		}
		current.CommandHosts = withoutHosts(current.CommandHosts, r.CommandHosts)
		current.BindingHosts = withoutHosts(current.BindingHosts, r.BindingHosts)
		return nil
	case commandHostsOnly:
		only.CommandHosts = r.CommandHosts
	default:
		only.BindingHosts = r.BindingHosts
	}
	if !proto.Equal(only, r) {
		return invalid("replace only the selected host list, omitting it to revoke all additional hosts")
	}
	if r.Activate == commandHostsOnly {
		current.CommandHosts = r.CommandHosts
	} else {
		current.BindingHosts = r.BindingHosts
	}
	return nil
}

func withoutHosts(hosts, removed []string) []string {
	return slices.DeleteFunc(hosts, func(host string) bool { return slices.Contains(removed, host) })
}
