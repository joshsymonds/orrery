package delivery

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/acceptance"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	"github.com/joshsymonds/orrery/internal/delivery/selection"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// policyFile is the project's shipping policy, tracked in its repository.
const policyFile = ".orrery/shipping.json"

// shippingPolicy is what a project decides about its own releases. It is read
// at an agreed base and never from a Candidate, which could widen it.
type shippingPolicy struct {
	// WaitSeconds is the longest that ready work waits for a named companion.
	WaitSeconds int64 `json:"waitSeconds"`
	// Limit is the most entries in one batch.
	Limit   int                `json:"limit"`
	Windows []selection.Window `json:"windows"`
	// Base is the full ref name whose commit a Candidate must be built on.
	Base string `json:"base"`
	// Local lists checks of release inputs, in order. An absent list requires no work.
	Local []string `json:"local"`
	// Interface checks exercise the sources of a combination together.
	Interface []acceptance.InterfaceCheck `json:"interface"`
	// Artifact says how the project produces an executable it does not track.
	Artifact *artifactPolicy `json:"artifact"`
	// Hosted checks run beside a rollout. They never hold it back.
	Hosted []hostedCheck `json:"hosted"`
	// Stages defines the publisher, health and rollback of each destination,
	// in the order that a rollout reaches them.
	Stages []rollout.Stage `json:"stages"`
	// Bindings are the commands that a Shipper may plan with, and all of their
	// effects. They grant none of these.
	Bindings []rollout.Binding `json:"bindings"`
	// Integrator makes the commit that the project publishes, for one that signs its releases.
	Integrator *integratorPolicy `json:"integrator"`

	version string
	// head is the commit that Base named when the policy was read.
	head string
}

type artifactPolicy struct {
	Configuration string `json:"configuration"`
	Build         string `json:"build"`
	// Output is the file the build leaves. It defaults to the agreed artifact.
	Output         string `json:"output"`
	TimeoutSeconds int64  `json:"timeoutSeconds"`
	// Trusted is the directory of this host that holds accepted packages by digest.
	Trusted string `json:"trusted"`
}

type hostedCheck struct {
	ID      string `json:"id"`
	Command string `json:"command"`
}

// readPolicy returns the policy that governs decisions now, with its base
// resolved. It returns nil when the revision has no policy.
func readPolicy(ctx context.Context, repo, revision string) (*shippingPolicy, error) {
	p, err := loadPolicy(ctx, repo, revision)
	if err != nil || p == nil || p.Base == "" {
		return p, err
	}
	if p.head, err = workspace.Reference(ctx, repo, p.Base); err != nil {
		return nil, fmt.Errorf("%s %s names a base that cannot be read: %w", policyFile, p.version, err)
	}
	return p, nil
}

// loadPolicy reads a policy as it was written.
func loadPolicy(ctx context.Context, repo, revision string) (*shippingPolicy, error) {
	data, version, err := workspace.File(ctx, repo, revision, policyFile)
	if err != nil || version == "" {
		return nil, errors.Join(err)
	}
	p, err := parsePolicy(data)
	if err != nil {
		return nil, fmt.Errorf("%s %s at %s: %w", policyFile, version, revision, err)
	}
	p.version = version
	return p, nil
}

// base is the commit that every revision must contain, or empty.
func (p *shippingPolicy) base() string {
	if p == nil {
		return ""
	}
	return p.head
}

func parsePolicy(data []byte) (*shippingPolicy, error) {
	p := new(shippingPolicy)
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(p); err != nil {
		return nil, fmt.Errorf("read the policy: %w", err)
	}
	err := p.validate()
	return p, err
}

func (p *shippingPolicy) validate() error {
	for _, command := range p.Local {
		if strings.TrimSpace(command) == "" {
			return errors.New("give each local check a command")
		}
	}
	if err := errors.Join(p.validateDestinations(), p.validateBindings()); err != nil {
		return err
	}
	if err := errors.Join(p.validateHosted(), p.Integrator.validate()); err != nil {
		return err
	}
	if a := p.Artifact; a != nil && a.Build != "" && a.Configuration == "" {
		return errors.New("name the configuration that the build produces")
	}
	return validTiming(p.Windows, p.WaitSeconds, p.Limit)
}

func (p *shippingPolicy) validateDestinations() error {
	seen, operations := map[string]bool{}, 0
	for n := range p.Stages {
		for m := range p.Stages[n].Destinations {
			d := &p.Stages[n].Destinations[m]
			d.ID = cmp.Or(d.ID, d.Path)
			if d.Path == "" || seen[d.Path] {
				return fmt.Errorf("destination %q needs one path of its own", d.ID)
			}
			if d.Expect != "" {
				return errors.New("leave expect out, because Orrery reads what the destination holds")
			}
			if d.Publisher == guardedPublisher {
				operations++
			}
			if isFile(d.Path) == (d.Publisher == guardedPublisher) {
				return fmt.Errorf(
					"destination %q: publisher %s is for resources such as service:api, and for each of them",
					d.ID,
					guardedPublisher,
				)
			}
			seen[d.Path] = true
		}
	}
	if operations != 0 && operations != len(seen) {
		return errors.New("queue either files or resources of guarded operations, because one batch cannot have both")
	}
	return nil
}

func (p *shippingPolicy) validateHosted() error {
	names := map[string]bool{}
	for _, h := range p.Hosted {
		if !validID(h.ID) || h.Command == "" || names[h.ID] {
			return errors.New("give each hosted check its own ID and a command")
		}
		names[h.ID] = true
	}
	return nil
}

func (p *shippingPolicy) validateBindings() error {
	known := map[string]bool{}
	for _, b := range p.Bindings {
		if err := b.Validate(); err != nil {
			return errors.Join(err)
		}
		if known[b.ID] {
			return fmt.Errorf("binding %q is defined twice", b.ID)
		}
		if b.Source+b.Revision+b.Environment != "" {
			return fmt.Errorf(
				"binding %q: leave out source, revision and environment, which follow from the agreement",
				b.ID,
			)
		}
		known[b.ID] = true
	}
	return nil
}

// validTiming lets the selection package judge its own settings.
func validTiming(windows []selection.Window, waitSeconds int64, limit int) error {
	_, _, err := selection.Decide(selection.Input{
		Now: time.Unix(0, 0), Target: selection.Target{Repository: "-", Destination: "-"},
		Policies: []selection.Policy{{Version: "-", Windows: windows, WaitSeconds: waitSeconds, Limit: limit}},
	})
	return errors.Join(err)
}

// destination returns the definition of a path, or nil.
func (p *shippingPolicy) destination(path string) *rollout.Destination {
	if p == nil {
		return nil
	}
	for n := range p.Stages {
		for m := range p.Stages[n].Destinations {
			if p.Stages[n].Destinations[m].Path == path {
				return &p.Stages[n].Destinations[m]
			}
		}
	}
	return nil
}

// order sorts destinations by stage. The first one identifies the target
// that a batch competes for.
func (p *shippingPolicy) order(destinations []string) []string {
	out := slices.Clone(destinations)
	if p == nil {
		return out
	}
	rank := map[string]int{}
	for _, stage := range p.Stages {
		for _, d := range stage.Destinations {
			rank[d.Path] = len(rank) + 1
		}
	}
	slices.SortStableFunc(out, func(a, b string) int {
		return cmp.Compare(cmp.Or(rank[a], len(rank)+1), cmp.Or(rank[b], len(rank)+1))
	})
	return out
}

// plan freezes the stages that cover the destinations.
func (p *shippingPolicy) plan(release string, destinations []string) (rollout.Plan, error) {
	plan := rollout.Plan{Release: release}
	found := 0
	for _, stage := range p.Stages {
		chosen := rollout.Stage{Name: stage.Name}
		for _, d := range stage.Destinations {
			if slices.Contains(destinations, d.Path) {
				chosen.Destinations = append(chosen.Destinations, d)
				found++
			}
		}
		if len(chosen.Destinations) > 0 {
			plan.Stages = append(plan.Stages, chosen)
		}
	}
	if found != len(destinations) {
		return plan, fmt.Errorf("the policy does not define a publisher for each of %q", destinations)
	}
	return plan, nil
}

// timing is the policy as selection reads it for one target.
func (p *shippingPolicy) timing(destination string) selection.Policy {
	if p == nil {
		// A missing policy adds no wait and no batch, and supplies no publisher.
		return selection.Policy{Version: "no shipping policy", Ceiling: 1}
	}
	out := selection.Policy{
		Version: p.version, WaitSeconds: p.WaitSeconds, Limit: p.Limit, Windows: p.Windows,
	}
	if d := p.destination(destination); d != nil {
		out.Publisher = d.Publisher
	}
	if len(p.Interface) == 0 {
		// Nothing can establish that a combination works, whoever asks for one.
		out.Ceiling = 1
	}
	return out
}

// approve advances the lane to the newest agreed base that descends from the
// one in force. A Design on an older base cannot bring back an older policy.
func (c *Controller) approvePolicy(ctx context.Context, lane *v1.ShippingLane, designs []*state) error {
	for _, s := range designs {
		if s.closed() || !s.agreement().AuthorizeWork || s.combination() != nil {
			continue
		}
		base := s.agreement().Base
		if base == lane.PolicyRevision {
			continue
		}
		if lane.PolicyRevision != "" {
			newer, err := workspace.Contains(ctx, lane.Repository, base, lane.PolicyRevision)
			if err != nil {
				return fmt.Errorf("compare policy revisions: %w", err)
			}
			if !newer {
				continue
			}
		}
		lane.PolicyRevision = base
		lane.PolicyVersion = workspace.Object(ctx, lane.Repository, base, policyFile)
	}
	return nil
}
