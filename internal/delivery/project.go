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
	if len(n.Hosts) == 0 {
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
	head, err := transport.WorkspaceHead(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("select the root of a committed checkout: %w", err)
	}
	key := workspace.CheckoutID(dir)
	if key == "" {
		return nil, errors.New("cannot identify project checkout")
	}
	data, err := privateFile(dir, projectFile)
	if errors.Is(err, os.ErrNotExist) {
		return &wire.CommandProject{CheckoutId: key}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read .orrery.toml: %w", err)
	}
	id := workspace.Object(ctx, dir, head, projectFile)
	if id == "" || !workspace.Matches(ctx, dir, id, data) {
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

func (c *Controller) inspectProject(ctx context.Context, source, dir string) (*wire.CommandProject, error) {
	target, err := c.target(source)
	if err != nil {
		return nil, err
	}
	answer, err := target.send(
		ctx,
		&wire.CommandWork{Operation: projectCommand, Execution: rand.Text(), Directory: dir},
	)
	if err != nil {
		return nil, fmt.Errorf("inspect project on %s: %w", source, err)
	}
	if answer.GetProject() == nil {
		return nil, invalid("update the source node to inspect project configuration")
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
	// Existing explicit profiles own placement policy, including spending and
	// output permissions. An explicit resource request needs no TOML discovery.
	env, err := c.sessionEnvironment(ctx, source, dir, q.Host)
	if err != nil && !errors.Is(err, errNoSchedulingProfile) {
		return nil, nil, err
	}
	selection := &projectSelection{CommandProject: &wire.CommandProject{}}
	if env != nil && !projectDefaults(q.Schedule) {
		return env, selection, nil
	}
	project, err := c.inspectProject(ctx, source, dir)
	if err != nil {
		return nil, nil, err
	}
	if env == nil {
		env, err = c.retainedEnvironment(source, project.CheckoutId, q.Host)
		if err != nil && !errors.Is(err, errNoSchedulingProfile) {
			return nil, nil, err
		}
	}
	selection.CommandProject = project
	if project.Configuration == "" {
		if env != nil {
			return env, selection, nil
		}
		return nil, nil, invalid(
			"commit .orrery.toml with environment and scheduling.hosts or use a configured project environment",
		)
	}
	config, err := parseProject(project.Configuration)
	if err != nil {
		return nil, nil, err
	}
	if projectDefaults(q.Schedule) {
		q.Schedule.Cpus, q.Schedule.MemoryMib = config.Scheduling.CPUs, config.Scheduling.Memory
	}
	if env != nil {
		return env, selection, nil
	}
	return c.standaloneProject(ctx, actor, source, dir, q, config, selection)
}

func (c *Controller) retainedEnvironment(source, checkout, host string) (*v1.ProjectEnvironment, error) {
	if checkout == "" {
		return nil, errNoSchedulingProfile
	}
	key := sourceKey(&v1.ProjectEnvironment{Host: source, CheckoutId: checkout})
	return c.explicitEnvironment(c.retainedSource(key), host)
}

func (c *Controller) standaloneProject(ctx context.Context, actor, source, dir string, q *v1.RunCommandRequest,
	config *projectConfig, selection *projectSelection) (*v1.ProjectEnvironment, *projectSelection, error) {
	if q.Host != "" && !slices.Contains(config.Scheduling.Hosts, q.Host) {
		return nil, nil, denied("select a host listed in .orrery.toml")
	}
	env := &v1.ProjectEnvironment{
		Host:       source,
		Repository: dir,
		CheckoutId: selection.CheckoutId,
		Recipe:     config.recipe(),
	}
	if source == c.host {
		common, admin, failure := workspace.Source(ctx, dir)
		if failure != nil {
			return nil, nil, invalid("identify local checkout")
		}
		env.Repository, env.Worktree = common, admin
	}
	p := &profile{Public: env, Source: sourceKey(env), Trusted: selection.Inputs}
	approved, failure := c.useProject(ctx, actor, q.OwnerInstruction, p, selection)
	return approved, selection, failure
}

func (c *Controller) currentProject(o *order) bool {
	if !strings.HasPrefix(o.Request.Project, projectPrefix) {
		return true
	}
	var current v1.ProjectEnvironment
	if readPrivate(profilePath(c.root, o.Request.Project), &current) != nil || current.Version != o.Environment {
		return false
	}
	return (current.Host != c.host || workspace.CheckoutID(o.Repository) == current.CheckoutId) &&
		c.standaloneAllowed(&current)
}

// Explicit owner controls supersede standalone permissions before sending
// source bytes as well as before launch and reuse.
func (c *Controller) standaloneAllowed(env *v1.ProjectEnvironment) bool {
	if env.Host == c.host {
		local := &v1.ProjectEnvironment{Host: c.host, Repository: env.Repository, Worktree: env.Worktree}
		if !c.automaticPolicy(sourceKey(local)) {
			return false
		}
	}
	return c.automaticPolicy(c.retainedSource(sourceKey(env)))
}

func (c *Controller) automaticPolicy(key string) bool {
	if exists(filepath.Join(c.root, "profiles"), publicationPrefix+key) {
		return false
	}
	p := c.sourceProfile(key)
	if p == nil {
		return !exists(filepath.Join(c.root, "profiles"), key)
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
			if proto.Equal(previous.Public.Recipe.Scheduling, p.Public.Recipe.Scheduling) {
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
