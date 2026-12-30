package delivery

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/guidance"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

type repositoryContext struct {
	repositoryRecord
	Repository string
	Checkout   *v1.ProjectCheckout
	Status     string
	Guide      string
}

func (c *Controller) repositoryContext(ctx context.Context, l *lane, designs []*state) (repositoryContext, error) {
	view := repositoryContext{Repository: l.Repository}
	for _, s := range designs {
		if src := s.Checkout; src != nil && src.Repository == l.Repository {
			if view.Checkout != nil && src.CheckoutId != view.Checkout.CheckoutId {
				return view, invalid("ambiguous retained checkout")
			}
			view.Checkout = src
		}
	}
	id, err := c.repositoryID(ctx, l.Repository, view.Checkout)
	if err != nil {
		return view, err
	}
	if view.repositoryRecord, err = c.readRepository(ctx, id); err != nil {
		return view, err
	}
	var status strings.Builder
	fmt.Fprintf(&status, "\nRepository %s\n%s", l.Repository, view.Policy.display())
	if id != "" {
		view.inspect(ctx, &status, l.PolicyRevision)
		status.WriteString(c.repositoryScheduling(ctx, id))
	}
	writeOwnerControls(&status, l, designs)
	view.Status = capture.Sanitize(status.String()).Text
	return view, nil
}

// Read committed public configuration. Omit command bodies, activation inputs,
// private profiles and arbitrary links from model context.
func (v *repositoryContext) inspect(ctx context.Context, out *strings.Builder, revision string) {
	if revision == "" {
		var err error
		revision, err = workspace.Commit(ctx, v.Repository, "HEAD")
		if err != nil {
			return
		}
	}
	if revision == "" {
		return
	}
	if data, blob, err := workspace.File(ctx, v.Repository, revision, projectFile); err == nil && blob != "" {
		writeProjectSettings(out, string(data))
	}
	p, failure := loadPolicy(ctx, v.Repository, revision)
	writeConfiguration(out, p, failure)
	if data, blob, err := workspace.File(ctx, v.Repository, revision, guidance.Guide); err == nil && blob != "" {
		fmt.Fprintf(out, "\nGuidance %s at %s", guidance.Guide, revision)
		v.Guide = capture.Sanitize(string(data)).Text
	}
}

func writeOwnerControls(out *strings.Builder, l *lane, designs []*state) {
	all := slices.Clone(l.Instructions)
	for _, s := range designs {
		if s.closed() {
			continue
		}
		writeDesignShipping(out, s)
		all = merge(all, s.Instructions)
	}
	standing := inEffect(all)
	for _, i := range all {
		if !slices.Contains(standing, i.Id) {
			continue
		}
		summary := proto.CloneOf(i)
		if summary.Binding != nil {
			summary.Binding.Command = nil
			summary.Text = "Approved command omitted"
		}
		fmt.Fprintf(
			out,
			"\nOwner instruction %s · %s · %s",
			i.Id,
			cmp.Or(i.Design, "repository"),
			capture.Sanitize(protojson.Format(summary)).Text,
		)
	}
	for _, batch := range l.Batches {
		if unfinished(batch) {
			fmt.Fprintf(out, "\nBatch %s · %s · %s", batch.Id, batch.State, batch.Destination)
		}
	}
}

func writeConfiguration(out *strings.Builder, p *shippingPolicy, err error) {
	if err != nil {
		out.WriteString("\nCannot read .vada/shipping.json")
	} else if p != nil {
		fmt.Fprintf(
			out,
			"\n.vada/shipping.json · batch limit %d · companion wait %ds · windows %v",
			p.Limit,
			p.WaitSeconds,
			p.Windows,
		)
		for _, stage := range p.Stages {
			for _, d := range stage.Destinations {
				var checks []string
				for _, check := range d.Verify.Checks {
					checks = append(checks, check.Name)
				}
				fmt.Fprintf(
					out,
					"\n%s · %s · approvals %v · verify %v · rollback configured %t",
					stage.Name,
					d.Path,
					d.Approvals,
					checks,
					d.Rollback != nil,
				)
			}
		}
		for _, b := range p.Bindings {
			fmt.Fprintf(out, "\nBinding %s · host %s", b.ID, b.Host)
		}
	}
}

// Require an exact queue in each turn while multiple agreement paths
// resolve to one checkout. History never disambiguates those paths.
func (p *projectView) selectedQueue(words string) string {
	var selected string
	for _, token := range strings.Fields(words) {
		token = strings.Trim(token, "(),.:;!?")
		if !strings.HasPrefix(token, "queue-") {
			continue
		}
		if selected != "" {
			return ""
		}
		for _, repo := range p.queues {
			if token == "queue-"+identity(repo) {
				selected = repo
				break
			}
		}
		if selected == "" {
			return ""
		}
	}
	return selected
}

func (p *projectView) queueChoices() string {
	var out strings.Builder
	if p.conflicting {
		out.WriteString("Multiple shipping queues share this checkout. Name one exact queue in your request.")
	} else {
		out.WriteString("That queue is no longer here. Check the current project before trying again.")
	}
	for _, repo := range p.queues {
		fmt.Fprintf(&out, "\nqueue-%s · %s", identity(repo), repo)
	}
	return out.String()
}

var queueAddress = regexp.MustCompile(`(?:^|[[:space:]])queue-[0-9a-f]{12}\b`)

func (c *Controller) repositoryTurn(
	ctx context.Context,
	p *projectView,
	key, words, history string,
) (string, string, error) {
	if p.location.host != "" {
		return c.remoteRepositoryTurn(ctx, p.location, key, words, history)
	}
	repo := p.repository
	if p.conflicting || queueAddress.MatchString(words) {
		repo = p.selectedQueue(words)
		if repo == "" {
			return p.queueChoices(), "", nil
		}
		history = "[]"
	}
	return c.shipperTurn(ctx, repo, key, words, history)
}

func writeDesignShipping(out *strings.Builder, s *state) {
	a := s.agreement()
	fmt.Fprintf(
		out,
		"\nDesign %s · generation %d · %s · audience %s · destinations %v",
		s.id,
		s.Generation,
		a.Publication,
		a.Audience,
		a.Destinations,
	)
	for _, k := range s.Candidates {
		fmt.Fprintf(out, "\nCandidate %s/%s · destinations %v", s.id, k.Submission.Id, s.authority(k))
	}
	for _, grant := range s.Grants {
		fmt.Fprintf(out, "\nOwner grant %s · %s", grant.Id, protojson.Format(grant.Grant))
	}
	for _, decision := range s.Audience {
		fmt.Fprintf(out, "\nAudience · %s", protojson.Format(decision))
	}
	for _, incident := range s.Incidents {
		if incident.Resolved == 0 {
			fmt.Fprintf(out, "\nIncident %s · %s", incident.Id, incident.Observed)
		}
	}
}
