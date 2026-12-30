package delivery

import (
	"context"
	"fmt"
	"strings"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/guidance"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/portable"
)

// A host report groups rows. Only a fresh node checkout inspection can
// identify a project for preferences. It never selects a controller queue.
func (c *Controller) remoteRepositoryTurn(
	ctx context.Context,
	loc projectLocation,
	message, words, history string,
) (string, string, error) {
	const unavailable = "This checkout has no verified mapping. Connect the source host and open the project root to set defaults."
	if c.steps == nil {
		return unavailable, "", nil
	}
	row, found, err := c.db.Delivery(ctx, "shipchat/"+message)
	if err != nil {
		return "", "", fmt.Errorf("read remote Shipper decision: %w", err)
	}
	if found {
		return c.applyShipDecision(ctx, row, loc.dir, message, words)
	}
	project, failure := c.readCheckout(ctx, loc.host, loc.dir, projectCommand)
	if failure != nil {
		return shipRefusal(
			invalid(
				"This checkout has no verified mapping. Check the source host and committed project configuration.",
			),
		)
	}
	if project.CheckoutId == "" || project.Checkout.GetCommonId() == "" || project.Revision == "" {
		return unavailable, "", nil
	}
	id := gitProject(loc.host, project.Checkout.CommonId)
	record, err := c.readRepository(ctx, id)
	if err != nil {
		return "", "", err
	}
	view := repositoryContext{repositoryRecord: record, Repository: loc.dir, Checkout: &v1.ProjectCheckout{
		Directory:     loc.dir,
		Host:          loc.host,
		CheckoutId:    project.CheckoutId,
		OriginVersion: checkoutVersion(loc.host, project.Checkout),
	}}
	var status strings.Builder
	fmt.Fprintf(&status, "\n%s on %s\n%s", loc.dir, loc.host, record.Policy.display())
	writeProjectSettings(&status, project.Configuration)
	h, err := c.placementFiles(loc.host)
	if err != nil {
		return "", "", err
	}
	source := portable.Location{Host: h, Dir: loc.dir}
	if data, readErr := roleCommand(ctx, source, "cat-file", "blob", project.Revision+":"+policyFile); readErr == nil {
		policy, parseErr := parsePolicy([]byte(data))
		writeConfiguration(&status, policy, parseErr)
	}
	if data, readErr := roleCommand(
		ctx,
		source,
		"cat-file",
		"blob",
		project.Revision+":"+guidance.Guide,
	); readErr == nil {
		fmt.Fprintf(&status, "\nGuidance %s at %s", guidance.Guide, project.Revision)
		view.Guide = capture.Sanitize(data).Text
	}
	view.Status = status.String() + c.repositoryScheduling(ctx, &view)
	facts := shipFacts{rows: []string{"Shipping unconfigured · no verified mapping to a release queue"}}
	return c.consultShipper(ctx, view, nil, facts, message, words, history)
}

// Keep the snapshot shown to the Shipper as the basis for a mixed answer.
// A concurrent owner decision during either model call must win.
func (c *Controller) repositoryScheduling(ctx context.Context, view *repositoryContext) string {
	snap, err := c.schedulingSnapshot(ctx)
	if err != nil {
		return "\nScheduler · Current preferences unavailable."
	}
	view.Scheduling = &snap
	return "\nScheduler · " + projectScheduleSummary(snap, view.Project)
}

func writeProjectSettings(out *strings.Builder, data string) {
	if data == "" {
		return
	}
	config, err := parseProject(data)
	if err != nil {
		out.WriteString("\nInvalid .vada.toml")
		return
	}
	s := config.Scheduling
	fmt.Fprintf(
		out,
		"\n.vada.toml · hosts %v · CPU %d · memory %d MiB · activation %s",
		s.Hosts,
		s.CPUs,
		s.Memory,
		config.Environment.Activate,
	)
}

func (c *Controller) remoteRepositoryID(ctx context.Context, repo string, src *v1.ProjectCheckout) (string, error) {
	if c.steps == nil || src.Directory != repo || src.Host == "" || src.Host == c.host {
		return "", invalid("verify the original host")
	}
	current, err := c.readCheckout(ctx, src.Host, repo, checkoutCommand)
	if err != nil || current.CheckoutId != src.CheckoutId || current.Checkout.GetCommonId() == "" {
		return "", stale("verify the remote checkout")
	}
	return gitProject(src.Host, current.Checkout.CommonId), nil
}
