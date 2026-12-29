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

// Resolve filesystem identity on the machine owning the checkout. The
// controller adds the authenticated host to the key, even for identical paths.
func checkoutIdentity(ctx context.Context, dir string) (string, error) {
	common, admin, err := workspace.Source(ctx, dir)
	if err != nil {
		return "", fmt.Errorf("identify project checkout: %w", err)
	}
	repoID, treeID := sourceID(common), sourceID(admin)
	if repoID == "" || treeID == "" {
		return "", errors.New("cannot identify project checkout")
	}
	return digestOf([]string{common, admin, repoID, treeID}), nil
}

func nodeProject(ctx context.Context, dir string) (*wire.CommandProject, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("select an absolute project checkout")
	}
	head, err := transport.WorkspaceHead(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("select the root of a committed checkout: %w", err)
	}
	data, err := privateFile(dir, projectFile)
	if errors.Is(err, os.ErrNotExist) {
		return &wire.CommandProject{}, nil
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
	key, err := checkoutIdentity(ctx, dir)
	if err != nil {
		return nil, err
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

func (c *Controller) sessionProject(
	ctx context.Context,
	actor, source, dir string,
	q *v1.RunCommandRequest,
) (*v1.ProjectEnvironment, *wire.CommandProject, error) {
	project, err := c.inspectProject(ctx, source, dir)
	if err != nil {
		return nil, nil, err
	}
	if project.CheckoutId == "" {
		env, failure := c.sessionEnvironment(ctx, source, dir, q.Host)
		return env, project, failure
	}
	config, err := parseProject(project.Configuration)
	if err != nil {
		return nil, nil, err
	}
	if q.Host != "" && !slices.Contains(config.Scheduling.Hosts, q.Host) {
		return nil, nil, denied("select a host listed in .orrery.toml")
	}
	if q.Schedule.Cpus == 0 && q.Schedule.MemoryMib == 0 {
		q.Schedule.Cpus, q.Schedule.MemoryMib = config.Scheduling.CPUs, config.Scheduling.Memory
	}
	if failure := checkSchedule(q.Schedule); failure != nil {
		return nil, nil, failure
	}
	env := &v1.ProjectEnvironment{
		Host:       source,
		Repository: dir,
		CheckoutId: project.CheckoutId,
		Recipe:     config.recipe(),
	}
	p := &profile{Public: env, Source: sourceKey(env), Trusted: project.Inputs}
	approved, failure := c.useProject(ctx, actor, q.OwnerInstruction, p, project.Revision)
	return approved, project, failure
}

func (c *Controller) currentProject(o *order) bool {
	if !strings.HasPrefix(o.Request.Project, projectPrefix) {
		return true
	}
	var current v1.ProjectEnvironment
	return readPrivate(profilePath(c.root, o.Request.Project), &current) == nil && current.Version == o.Environment
}

// Resource defaults belong to the request. Changes to the selected shell,
// pinned activation inputs or host access need a fresh owner instruction.
func (c *Controller) useProject(
	ctx context.Context,
	actor, words string,
	p *profile,
	revision string,
) (*v1.ProjectEnvironment, error) {
	c.sourceMu.Lock()
	defer c.sourceMu.Unlock()
	previous := c.sourceProfile(p.Source)
	if previous != nil {
		if withinProject(previous, p) {
			if proto.Equal(previous.Public.Recipe.Scheduling, p.Public.Recipe.Scheduling) {
				return previous.Public, nil
			}
			p.Public.Provenance = previous.Public.Provenance
		}
		p.Instructions = maps.Clone(previous.Instructions)
	} else if exists(filepath.Join(c.root, "profiles"), p.Source) {
		return nil, stale("restore the project's unreadable scheduling profile")
	}
	env := p.Public
	if env.Provenance == "" {
		if failure := c.projectInstruction(ctx, actor, words, p); failure != nil {
			return nil, failure
		}
	}
	return c.publishProject(p, revision)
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
		if seq <= p.Instructions[actor] || strings.TrimSpace(words) == "" ||
			strings.TrimSpace(text) != strings.TrimSpace(words) {
			return denied(
				"for new hosts or activation inputs cite the current request to use this project's .orrery.toml in ownerInstruction",
			)
		}
		if p.Instructions == nil {
			p.Instructions = map[string]int64{}
		}
		p.Instructions[actor] = seq
		env.Provenance = fmt.Sprintf("owner message %d in %s", seq, actor)
	} else {
		env.Provenance = "owner command"
	}
	return nil
}

func (c *Controller) publishProject(p *profile, revision string) (*v1.ProjectEnvironment, error) {
	env := p.Public
	env.Version = rand.Text()
	env.Recipe.ApprovedRevision = revision
	if err := holder.PrepareDir(filepath.Join(c.root, "profiles")); err != nil {
		return nil, fmt.Errorf("prepare project profiles: %w", err)
	}
	if err := persist(profilePath(c.root, env.Version), p); err != nil {
		return nil, err
	}
	if err := persist(profilePath(c.root, p.Source), env); err != nil {
		return nil, err
	}
	c.wakeFleet()
	return env, nil
}
