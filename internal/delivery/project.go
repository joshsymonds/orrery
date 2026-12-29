package delivery

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

const projectPrefix = "source-project-"
const projectFile = ".orrery.toml"
const projectCommand = wire.CommandOperation_COMMAND_OPERATION_PROJECT

type projectConfig struct {
	Environment struct {
		Activate string   `toml:"activate"`
		Shell    string   `toml:"shell"`
		Inputs   []string `toml:"inputs"`
	} `toml:"environment"`
	Scheduling struct {
		Hosts  []string `toml:"hosts"`
		CPUs   int64    `toml:"cpus"`
		Memory int64    `toml:"memory_mib"`
	} `toml:"scheduling"`
}

func parseProject(data string) (*projectConfig, error) {
	var config projectConfig
	md, err := toml.Decode(data, &config)
	if err != nil {
		return nil, fmt.Errorf("read .orrery.toml: %w", err)
	}
	slices.Sort(config.Scheduling.Hosts)
	slices.Sort(config.Environment.Inputs)
	if unknown := md.Undecoded(); len(unknown) > 0 {
		return nil, fmt.Errorf("unknown .orrery.toml setting %s", unknown[0])
	}
	env, n := config.Environment, config.Scheduling
	if env.Shell != "" && env.Activate != flakeTools {
		return nil, errors.New("shell requires flake activation")
	}
	if md.IsDefined("scheduling", "hosts") && len(n.Hosts) == 0 {
		return nil, errors.New("list scheduling.hosts in .orrery.toml")
	}
	if n.CPUs != 0 || n.Memory != 0 {
		if failure := checkSchedule(&v1.Schedule{Cpus: n.CPUs, MemoryMib: n.Memory}); failure != nil {
			return nil, failure
		}
	}
	if failure := checkPolicy(config.recipe().Scheduling); failure != nil {
		return nil, failure
	}
	return &config, nil
}

func (p *projectConfig) recipe() *v1.ProjectRecipe {
	policy := &v1.SchedulingPolicy{}
	for _, host := range p.Scheduling.Hosts {
		policy.Hosts = append(policy.Hosts, &v1.HostGrant{Host: host})
	}
	e := p.Environment
	return &v1.ProjectRecipe{Activate: e.Activate, Shell: e.Shell, Inputs: e.Inputs, Scheduling: policy}
}

func nodeProject(ctx context.Context, dir string) (*wire.CommandProject, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("select an absolute project checkout")
	}
	var project *wire.CommandProject
	id, err := withCheckout(ctx, dir, func(checkout transport.Workspace) error {
		var failure error
		project, failure = checkoutProject(ctx, checkout)
		return failure
	})
	if err != nil {
		return nil, err
	}
	project.Checkout = id
	return project, nil
}

func checkoutProject(ctx context.Context, checkout transport.Workspace) (*wire.CommandProject, error) {
	dir := checkout.Root
	head, err := checkout.Head(ctx)
	if err != nil {
		return nil, fmt.Errorf("select the root of a committed checkout: %w", err)
	}
	key := workspace.CheckoutID(dir)
	data, err := privateFile(dir, projectFile)
	if errors.Is(err, os.ErrNotExist) {
		tracked, failure := workspace.HasEntry(ctx, dir, head, projectFile)
		if failure != nil {
			return nil, fmt.Errorf("check project configuration: %w", failure)
		}
		if tracked {
			return nil, errors.New("restore committed .orrery.toml before scheduling")
		}
		return &wire.CommandProject{CheckoutId: key, Revision: head}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read .orrery.toml: %w", err)
	}
	if key == "" {
		return nil, errors.New("cannot identify project checkout")
	}
	blob := workspace.Object(ctx, dir, head, projectFile)
	if blob == "" || !workspace.Matches(ctx, dir, blob, data) {
		return nil, errors.New("commit .orrery.toml before scheduling from this checkout")
	}
	config, err := parseProject(string(data))
	if err != nil {
		return nil, err
	}
	recipe := config.recipe()
	recipe.ApprovedRevision = head
	var p profile
	if failure := p.pinInputs(ctx, dir, recipe); failure != nil {
		return nil, failure
	}
	return &wire.CommandProject{CheckoutId: key, Revision: head, Configuration: string(data), Inputs: p.Trusted}, nil
}

func inspectCheckout(ctx context.Context, q *wire.CommandWork, answer *wire.CommandAnswer) error {
	var err error
	switch {
	case q.Operation == projectCommand:
		answer.Project, err = nodeProject(ctx, q.Directory)
		// A base v8 controller treats a nonempty PROJECT revision as proof
		// of configuration. Keep bare HEAD in Source for snapshot checks.
		if project := answer.Project; project != nil && project.Configuration == "" {
			answer.Source = &wire.CommandSource{Revision: project.Revision}
			project.Revision = ""
		}
	case q.Repository == "" && q.Comparison == "":
		answer.Project, err = checkoutAddress(ctx, q.Directory)
	default:
		answer.Source, err = roleCheckout(ctx, q)
	}
	return err
}

// Inspect identity without activating or parsing a recipe that a Delivery
// profile may supersede. CHECKOUT with a repository validates a placed role.
func checkoutAddress(ctx context.Context, dir string) (*wire.CommandProject, error) {
	var key string
	id, err := withCheckout(ctx, dir, func(w transport.Workspace) error {
		key = workspace.CheckoutID(w.Root)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &wire.CommandProject{Checkout: id, CheckoutId: key}, nil
}

const checkoutCommand = wire.CommandOperation_COMMAND_OPERATION_CHECKOUT

func (c *Controller) readCheckout(
	ctx context.Context,
	source, dir string,
	op wire.CommandOperation,
) (*wire.CommandProject, error) {
	target, err := c.target(source)
	if err != nil {
		return nil, err
	}
	answer, err := target.send(
		ctx,
		&wire.CommandWork{Operation: op, Execution: rand.Text(), Directory: dir},
	)
	if err != nil {
		return nil, fmt.Errorf("inspect project on %s: %w", source, err)
	}
	if answer.GetProject() == nil {
		return nil, invalid("update the source node to inspect project configuration")
	}
	if op == projectCommand && answer.Project.Configuration == "" {
		answer.Project.Revision = answer.GetSource().GetRevision()
	}
	return answer.Project, nil
}

type projectSelection struct {
	*wire.CommandProject
	grant    *profile
	fresh    bool
	previous *v1.ProjectEnvironment
}

func projectDefaults(schedule *v1.Schedule) bool {
	return schedule.Cpus == 0 && schedule.MemoryMib == 0
}

func (c *Controller) sessionProject(
	ctx context.Context,
	actor, source, dir string,
	q *v1.RunCommandRequest,
) (*v1.ProjectEnvironment, *projectSelection, error) {
	address, err := c.readCheckout(ctx, source, dir, checkoutCommand)
	if err != nil {
		return nil, nil, err
	}
	env, err := c.checkoutEnvironment(ctx, source, dir, address)
	if err != nil {
		return nil, nil, err
	}
	selection := &projectSelection{CommandProject: address}
	standalone := strings.HasPrefix(env.Version, "git-")
	if !standalone && !projectDefaults(q.Schedule) {
		return env, selection, nil
	}
	project, err := c.readCheckout(ctx, source, dir, projectCommand)
	if err != nil {
		return nil, nil, err
	}
	if !proto.Equal(address.Checkout, project.Checkout) || address.CheckoutId != project.CheckoutId ||
		project.Revision == "" {
		return nil, nil, stale("source checkout changed during snapshot")
	}
	selection.CommandProject = project
	if project.Configuration == "" {
		if standalone {
			env, err = c.bareProject(env, project)
		}
		return env, selection, err
	}
	config, err := parseProject(project.Configuration)
	if err != nil {
		return nil, nil, err
	}
	if projectDefaults(q.Schedule) {
		q.Schedule.Cpus, q.Schedule.MemoryMib = config.Scheduling.CPUs, config.Scheduling.Memory
	}
	if !standalone {
		return env, selection, nil
	}
	return c.standaloneProject(ctx, actor, source, dir, q, config, selection)
}

// Mapped workspaces and explicit Delivery profiles keep their own inputs.
func (c *Controller) checkoutEnvironment(
	ctx context.Context,
	source, dir string,
	address *wire.CommandProject,
) (*v1.ProjectEnvironment, error) {
	env, err := c.sessionEnvironment(ctx, source, dir, address.Checkout)
	if err != nil || !strings.HasPrefix(env.Version, "git-") || address.CheckoutId == "" {
		return env, err
	}
	return c.retainedEnvironment(ctx, env, address.CheckoutId)
}

// Even a versionless standalone approval requires its configured inputs.
func (c *Controller) bareProject(
	env *v1.ProjectEnvironment, project *wire.CommandProject,
) (*v1.ProjectEnvironment, error) {
	c.sourceMu.Lock()
	defer c.sourceMu.Unlock()
	key := sourceKey(&v1.ProjectEnvironment{Host: env.Host, CheckoutId: project.CheckoutId})
	if project.CheckoutId != "" && (c.knownSources[key] != nil || exists(filepath.Join(c.root, "profiles"), key)) {
		return nil, stale("restore the approved .orrery.toml")
	}
	// Keep the discovered host profile only for a genuinely bare checkout.
	if env.Host == c.host {
		local := sourceWithIDs(env, project.Checkout.CommonId, project.Checkout.AdminId)
		if p := c.sourceProfile(local); p != nil && p.FromHost {
			if err := c.checkOrigin(env.Version, "", ""); err != nil {
				return nil, err
			}
			return c.publicCommandProfile(p)
		}
	}
	return env, c.hostToolsCurrent(env.Version)
}

func (c *Controller) retainedEnvironment(
	ctx context.Context,
	fallback *v1.ProjectEnvironment,
	checkout string,
) (*v1.ProjectEnvironment, error) {
	key := sourceKey(&v1.ProjectEnvironment{Host: fallback.Host, CheckoutId: checkout})
	c.sourceMu.Lock()
	defer c.sourceMu.Unlock()
	retained := c.retainedSource(key)
	if err := c.recoverSource(ctx, key); err != nil {
		return nil, err
	}
	if err := c.recoverSource(ctx, retained); err != nil {
		return nil, err
	}
	if err := c.checkOrigin(fallback.Version, key, retained); err != nil {
		return nil, err
	}
	// The source may have been offline during upgrade. This inspection
	// already verified the path-bound checkout ID and both Git identities.
	if fallback.Host != c.host && (missingOrigin(c.knownSources[key]) || missingOrigin(c.knownSources[retained])) {
		if err := c.saveOrigin(key, fallback.Version); err != nil {
			return nil, err
		}
	}
	p := c.sourceProfile(retained)
	if p == nil {
		if c.knownSources[retained] != nil || exists(filepath.Join(c.root, "profiles"), retained) {
			return nil, stale("restore the retained project environment")
		}
		return fallback, nil
	}
	if p.FromCheckout || p.FromHost {
		return fallback, nil
	}
	return c.publicCommandProfile(p)
}

// The path-bound approvals of a moved checkout cannot be silently
// replaced by a fresh standalone profile. The caller holds sourceMu.
func (c *Controller) checkOrigin(version, key, retained string) error {
	if c.knownSources == nil {
		if err := c.indexSources(); err != nil {
			return err
		}
	}
	for source, env := range c.knownSources {
		if env.OriginVersion == version && source != key && source != retained {
			// A standalone checkout can be reapproved at its new path.
			// Host tools and other Delivery policies still fail closed.
			if key != "" && strings.HasPrefix(source, projectPrefix) && c.sourceProfile(source) != nil &&
				c.automaticPolicy(c.retainedSource(source)) {
				continue
			}
			return stale("restore or reapprove the original checkout environment")
		}
	}
	return nil
}

func (c *Controller) standaloneProject(ctx context.Context, actor, source, dir string, q *v1.RunCommandRequest,
	config *projectConfig, selection *projectSelection) (*v1.ProjectEnvironment, *projectSelection, error) {
	env := &v1.ProjectEnvironment{
		Host:          source,
		Repository:    dir,
		CheckoutId:    selection.CheckoutId,
		OriginVersion: checkoutVersion(source, selection.Checkout),
		Recipe:        config.recipe(),
	}
	if source == c.host {
		env.Repository, env.Worktree = selection.Checkout.Common, selection.Checkout.Admin
	}
	p := &profile{Public: env, Source: sourceKey(env), Trusted: selection.Inputs}
	approved, failure := c.useProject(ctx, actor, q.OwnerInstruction, p, selection)
	return approved, selection, failure
}

func (c *Controller) currentProject(o *order) bool {
	key := policyKey(o.Request)
	if !strings.HasPrefix(key, projectPrefix) {
		return true
	}
	c.sourceMu.Lock()
	defer c.sourceMu.Unlock()
	var current v1.ProjectEnvironment
	if readPrivate(profilePath(c.root, key), &current) != nil || current.Version != o.Environment {
		return false
	}
	return (current.Host != c.host || workspace.CheckoutID(o.Repository) == current.CheckoutId) &&
		c.standaloneAllowed(&current)
}

// Explicit owner controls supersede standalone permissions before sending
// source bytes as well as before launch and reuse.
func (c *Controller) standaloneAllowed(env *v1.ProjectEnvironment) bool {
	key := sourceKey(env)
	retained := c.retainedSource(key)
	version := c.originVersion(env)
	if version == "" || c.checkOrigin(version, key, retained) != nil {
		return false
	}
	if env.Host == c.host {
		local := &v1.ProjectEnvironment{Host: c.host, Repository: env.Repository, Worktree: env.Worktree}
		if !c.automaticPolicy(sourceKey(local)) {
			return false
		}
	}
	return c.automaticPolicy(retained)
}

func (c *Controller) automaticPolicy(key string) bool {
	if exists(filepath.Join(c.root, "profiles"), publicationPrefix+key) {
		return false
	}
	p := c.sourceProfile(key)
	if p == nil {
		return c.knownSources[key] == nil && !exists(filepath.Join(c.root, "profiles"), key)
	}
	return p.FromCheckout || p.FromHost
}

// Resource defaults belong to the request. Changes to the selected shell,
// pinned activation inputs or host access need a fresh owner instruction.
func (c *Controller) useProject(
	ctx context.Context,
	actor, words string,
	p *profile,
	selection *projectSelection,
) (*v1.ProjectEnvironment, error) {
	c.sourceMu.Lock()
	defer c.sourceMu.Unlock()
	if err := c.recoverSource(ctx, p.Source); err != nil {
		return nil, err
	}
	previous := c.sourceProfile(p.Source)
	if previous != nil {
		if withinProject(previous, p) {
			if c.originVersion(previous.Public) == p.Public.OriginVersion &&
				proto.Equal(previous.Public.Recipe.Scheduling, p.Public.Recipe.Scheduling) {
				return previous.Public, nil
			}
			p.Public.Provenance = previous.Public.Provenance
		}
		selection.previous = previous.Public
	} else if exists(filepath.Join(c.root, "profiles"), p.Source) {
		return nil, stale("restore the project's unreadable scheduling profile")
	}
	env := p.Public
	if env.Provenance == "" {
		selection.fresh = true
		if failure := c.projectInstruction(ctx, actor, words, p); failure != nil {
			return nil, failure
		}
	}
	env.Version = rand.Text()
	env.Recipe.ApprovedRevision = selection.Revision
	selection.grant = p
	return env, nil
}

func withinProject(previous, p *profile) bool {
	prior := proto.CloneOf(previous.Public.Recipe)
	prior.ApprovedRevision = ""
	for _, grant := range p.Public.Recipe.Scheduling.Hosts {
		if !slices.ContainsFunc(prior.Scheduling.Hosts, func(h *v1.HostGrant) bool { return grant.Host == h.Host }) {
			return false
		}
	}
	prior.Scheduling = p.Public.Recipe.Scheduling
	return proto.Equal(prior, p.Public.Recipe) && maps.Equal(previous.Trusted, p.Trusted)
}

func (c *Controller) projectInstruction(ctx context.Context, actor, words string, p *profile) error {
	env := p.Public
	if actor != "" {
		seq, text, err := c.db.DesignInstruction(ctx, actor)
		if err != nil {
			return fmt.Errorf("read scheduling instruction: %w", err)
		}
		if seq == 0 || strings.TrimSpace(words) == "" ||
			strings.TrimSpace(text) != strings.TrimSpace(words) {
			return denied(
				"for new hosts or activation inputs cite the current request to use this project's .orrery.toml in ownerInstruction",
			)
		}
		env.Provenance = fmt.Sprintf("owner message %d in %s", seq, actor)
	} else {
		env.Provenance = ownerCommand
	}
	return nil
}

// A verified message can install one grant across all checkouts, including
// after a session move. An interrupted attempt only counts if its plan exists.
type projectDecision struct {
	Plan    string
	Version string
}

func (c *Controller) claimInstruction(id string, env *v1.ProjectEnvironment) error {
	if env.Provenance == ownerCommand {
		return nil
	}
	path := profilePath(c.root, "instruction-"+digestOf(env.Provenance))
	var prior projectDecision
	if err := readPrivate(path, &prior); err == nil {
		var plan sessionPlan
		err = readPrivate(filepath.Join(c.planDir(prior.Plan), planFile), &plan)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if plan.Environment.GetVersion() == prior.Version {
			return denied("use a fresh owner request for this checkout or changed permissions")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return persist(path, projectDecision{Plan: id, Version: env.Version})
}

const ownerCommand = "owner command"

// The scheduled plan is the commit record. Until it exists the prior grant
// remains effective. Recovery finishes the same publication after a restart.
func (c *Controller) commitSession(ctx context.Context, s *state, selection *projectSelection) error {
	// The RPC can fail after rename (directory sync or grant publication)
	// and never reach advancePlan. Let live retries reopen the committed
	// plan under the command gate, just as startup would.
	commit := func() error {
		dir := c.planDir(s.id)
		err := persist(filepath.Join(dir, planFile), s.sessionPlan)
		if err == nil || exists(dir, planFile) {
			c.liveCommands.Store(strings.TrimPrefix(s.id, "@"), true)
		}
		return err
	}
	p := selection.grant
	if p == nil {
		return commit()
	}
	c.sourceMu.Lock()
	defer c.sourceMu.Unlock()
	if err := c.recoverSource(ctx, p.Source); err != nil {
		return err
	}
	if failure := holder.PrepareDir(filepath.Join(c.root, "profiles")); failure != nil {
		return fmt.Errorf("prepare project profiles: %w", failure)
	}
	var current *v1.ProjectEnvironment
	if err := readPrivate(profilePath(c.root, p.Source), &current); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !proto.Equal(current, selection.previous) {
		return stale("project grant changed during submission")
	}
	if current == nil {
		if err := c.checkFirstApproval(ctx, p.Public); err != nil {
			return err
		}
	}
	if selection.fresh {
		if err := c.claimInstruction(s.id, p.Public); err != nil {
			return err
		}
	}
	if err := persist(profilePath(c.root, p.Public.Version), p); err != nil {
		return err
	}
	intent := sourcePublication{Design: s.id, Previous: current, Next: p.Public}
	if err := persist(profilePath(c.root, publicationPrefix+p.Source), intent); err != nil {
		return err
	}
	err := commit()
	return errors.Join(err, c.recoverSource(ctx, p.Source))
}
