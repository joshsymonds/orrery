package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestReviewedOriginColdConfigureThenPublish configures the installed services from the snapshot a cold daemon starts
// with. That snapshot has no deployment connection and so no occurrence store. A verified generation is published
// afterwards, and the reviewed origin Configure wired must read that current generation. An approved reviewed original
// stored under it is then refused by the origin, not passed on as ordinary access.
func TestReviewedOriginColdConfigureThenPublish(t *testing.T) {
	ctx := t.Context()
	h := productionFixture(t)
	cold, err := productionController(ctx, h.state, h.connections, h.executable)
	stagingCheck(t, err)
	if cold.Work.jobs != nil {
		t.Fatal("cold start already carries an occurrence store")
	}
	cfg := enginehost.FleetCutoverConfig{Getenv: h.Getenv, StateDir: h.State}
	cfg.Controller.Broker.Store = h.Store
	cfg.Controller.Broker.Clock = h.state.Clock
	stagingCheck(t, cold.Configure(ctx, &cfg))

	// The origin Configure wired is the one the inventory factory hands to every site it builds.
	site, err := cfg.Factories.Inventory(ctx, h.state.FleetInstallation, enginehost.FleetProvider{})
	stagingCheck(t, err)
	configured, ok := site.(verifiedWorkSite)
	if !ok {
		t.Fatalf("inventory is %T, not the verified work site", site)
	}
	wired := configured.reviewed

	d := fi.DeploymentID{
		Commit:           h.accepted.Runtime.Commit,
		DescriptorSHA256: h.accepted.Runtime.DescriptorSHA256,
		PolicySHA256:     h.accepted.PolicySHA256,
		Generation:       "verified-install",
	}
	h.connections.Deployment = func(context.Context) (fi.DeploymentID, error) { return d, nil }
	warm, err := productionController(ctx, h.state, h.connections, h.executable)
	stagingCheck(t, err)
	warm = awaitControllerSettled(t, warm)
	if warm.Work.jobs == nil {
		t.Fatal("published generation carries no occurrence store")
	}
	cold.live.publish(warm)

	const id = "later"
	b := h.jobs[id].Binding
	repo := b.Selection.Repository
	stagingCheck(t, h.Store.CreateEpic(ctx, store.ChangeRow{
		ID: id, Host: h.origin.Name, Repository: repo, Title: id, Phase: "accepted", Created: h.At, Changed: h.At,
	}))
	stagingCheck(t, h.Store.AddNodeCheck(ctx, store.NodeCheck{
		ID: "check-" + id, Epic: id, Gate: "ordinary", Revision: b.Selection.CodeCommit, Argv: b.Argv, Limit: 30,
	}, h.At))
	authority, err := cfg.Factories.Work(ctx, h.state.FleetInstallation, nil)
	stagingCheck(t, err)
	inv := enginehost.FleetInvocation{
		Kind: grants.KindNodeCheck, ID: "check-" + id, Epic: id, Host: h.origin.Name, Gate: "ordinary",
		Revision: b.Selection.CodeCommit, Repository: repo, Workspace: repo, Argv: b.Argv, Launch: b.Argv,
		Limit: 30 * time.Second,
	}
	source, err := authority.Resolve(ctx, inv)
	stagingCheck(t, err)
	input := source.Inputs
	b.RequestID, b.Arrived = input.RequestID, source.Arrived
	b.Keys = h.jobs[id].Binding.Keys
	b.Selection, b.Checkout = input.Selection, input.Checkout
	b.Policy, b.Capabilities, b.Runner = input.Policy, input.Capabilities, input.Runner
	b.Submitted, b.Prior, b.Provenance = input.Submitted, input.Prior, input.Provenance
	req, err := authority.Bind(ctx, b)
	stagingCheck(t, err)
	stagingCheck(t, h.Store.SaveFleetRequest(ctx, req))

	// The approved reviewed original is stored under the published generation, as the occurrence store keeps it.
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	stagingCheck(t, err)
	job, err := warm.Work.jobs.derive(ctx, d, b, req, reviewedOriginal())
	stagingCheck(t, err)
	if fmt.Sprintf("%x", sha256.Sum256(data)) != job.RequestSHA256 {
		t.Fatal("derived occurrence does not name the saved request")
	}
	record, err := warm.Work.jobs.record(d, req.RequestId)
	stagingCheck(t, err)
	stagingCheck(
		t,
		record.Publish(ctx, originalJob{Deployment: d, Request: data, Original: reviewedOriginal(), Job: job}),
	)

	if wired == nil {
		t.Fatal("reviewed origin wired at Configure is nil after a verified generation was published: " +
			"an approved reviewed original is passed on as ordinary access")
	}
	fixture := stagingFixture{installedHome: h.installedHome}
	fixture.grant(t, req)
	access, err := wired.authorize(ctx, fixture.intent.Grant, fleet.Route{Name: "route"}, ft.Access{})
	if err == nil || access.Reviewed != nil {
		t.Fatalf("approved reviewed original was not refused: err=%v reviewed=%v", err, access.Reviewed != nil)
	}
	t.Logf("reviewed original refused by the wired origin: %v", err)

	// A later verified generation is read by the same wired origin, so the refusal holds after a refresh too.
	refreshed, err := productionController(ctx, h.state, h.connections, h.executable)
	stagingCheck(t, err)
	cold.live.publish(awaitControllerSettled(t, refreshed))
	access, err = wired.authorize(ctx, fixture.intent.Grant, fleet.Route{Name: "route"}, ft.Access{})
	if err == nil || access.Reviewed != nil {
		t.Fatalf("refreshed generation did not refuse the approved original: err=%v reviewed=%v",
			err, access.Reviewed != nil)
	}
}
