package delivery

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
)

// Only names cross the model boundary. The controller binds an owner's literal
// to one project identity before recording a decision, never during replay.
type schedulerProjects map[string]struct{ name, label string }

func (c *Controller) schedulerProjects(ctx context.Context) schedulerProjects {
	c.recoverOrigins(ctx)
	return c.projectLabels(ctx, true)
}

// Status only needs labels. Revalidate local identities with Git when
// resolving a conversation that can change policy.
func (c *Controller) projectLabels(ctx context.Context, forPolicy bool) schedulerProjects {
	paths, err := c.scheduledProjects()
	if err != nil {
		return nil
	}
	d, err := c.directory(ctx)
	if err != nil {
		return nil
	}
	// A local conversation can precede the first scheduled command. A remote
	// directory alone cannot identify a source on the controller.
	for _, p := range d.projects {
		if originalCheckout(paths, p) {
			continue
		}
		if p.location.host != "" || !filepath.IsAbs(p.location.dir) || workspace.ProjectRoot(p.location.dir) == "" {
			continue
		}
		var common string
		if forPolicy {
			common, _, err = workspace.Source(ctx, p.location.dir)
			if err != nil {
				continue
			}
		} else {
			common = workspace.ProjectCommonDir(p.location.dir)
		}
		if id := gitProject(c.host, sourceID(common)); id != "" {
			paths[id] = p.location.dir
		}
	}
	return projectNames(paths)
}

// Retention creates a controller copy for shipping. Keep the original
// checkout address for Scheduler names and avoid a second project.
func originalCheckout(paths map[string]string, p *projectView) bool {
	for _, s := range p.designs {
		src := s.Checkout
		if src != nil && src.Repository == p.repository && src.OriginVersion != "" {
			project, _, _ := strings.Cut(src.OriginVersion, ".")
			paths[project] = src.Directory
			return true
		}
	}
	return false
}

func projectNames(paths map[string]string) schedulerProjects {
	names := schedulerProjects{}
	counts := map[string]int{}
	for id, path := range paths {
		name := filepath.Base(path)
		if name != "." && name != "/" && !strings.ContainsFunc(name, unicode.IsControl) {
			names[id] = struct{ name, label string }{name, name}
			counts[familiarName(name)]++
		}
	}
	for id, project := range names {
		if counts[familiarName(project.name)] > 1 {
			project.label += "@" + digestID(id)[:8]
			names[id] = project
		}
	}
	return names
}

func familiarName(name string) string {
	key := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '-' || r == '_' {
			return -1
		}
		return unicode.ToLower(r)
	}, name)
	// A checkout such as "_" has no letters to normalize. Match it literally.
	if key == "" {
		return name
	}
	return key
}

func (p schedulerProjects) label(id string) string {
	if name := p[id].label; name != "" {
		return name
	}
	return id
}

func (p schedulerProjects) choices() []string {
	names := make([]string, 0, len(p))
	for id := range p {
		names = append(names, p.label(id))
	}
	slices.Sort(names)
	return names
}

func (p schedulerProjects) resolve(literal string) (string, string) {
	if p == nil {
		return "", "I couldn’t read the project list. No change was made."
	}
	key := familiarName(literal)
	var matches []string
	for id, project := range p {
		if key != "" && (key == familiarName(project.name) || key == familiarName(project.label)) {
			matches = append(matches, id)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], ""
	case 0:
		return "", "No change. Which known project did you mean? " + strings.Join(p.choices(), ", ")
	default:
		for j, id := range matches {
			matches[j] = p.label(id)
		}
		slices.Sort(matches)
		return "", "No change. Which project did you mean? Repeat the instruction with " + strings.Join(
			matches,
			" or ",
		) + "."
	}
}

// Require a whole, verbatim project reference in the same direct clause.
// A model must not silently qualify an ambiguous name or borrow one from history.
func (i schedulerIntent) direct(words string) bool {
	if i.Project == "" {
		return directInstruction(words, i.Intent, i.Host)
	}
	const boundary = `[^\pL\pN_@-]`
	literal, err := regexp.Compile("(^|" + boundary + ")" + regexp.QuoteMeta(i.Project) + "(" + boundary + "|$)")
	if err != nil || strings.TrimSpace(i.Project) != i.Project || !literal.MatchString(i.Intent) {
		return false
	}
	_, ok := instructionWithProject(words, i.Intent, i.Host, i.Project)
	return ok
}

const (
	preferProject    = "prefer"
	unpreferProject  = "unprefer"
	onlyProject      = "only"
	unonlyProject    = "unonly"
	excludeProject   = "exclude"
	unexcludeProject = "unexclude"
)

func (i schedulerIntent) projectChange(p schedulerProjects, owner fleet.OwnerPolicy) (string, string) {
	// An absent checkout is shown by its ledger ID. Accept that exact
	// reference only to lift the corresponding rule on this host.
	if p[i.Project].name == "" && i.removesRule(owner) {
		return i.Project, ""
	}
	id, reply := p.resolve(i.Project)
	if reply != "" {
		return "", reply
	}
	switch {
	case i.Action == onlyProject && slices.Contains(owner.Excluded, id):
		return "", "No change. Please remove the exclusion of " + p.label(id) + " first."
	case i.Action == excludeProject && owner.Only == id:
		return "", "No change. Please remove the exclusive rule for " + p.label(owner.Only) + " first."
	case i.Action == unonlyProject && owner.Only != id:
		return "", "No change. Which exclusive rule did you mean?"
	}
	return id, ""
}

func (i schedulerIntent) removesRule(owner fleet.OwnerPolicy) bool {
	switch i.Action {
	case unonlyProject:
		return owner.Only == i.Project
	case unexcludeProject:
		return slices.Contains(owner.Excluded, i.Project)
	case unpreferProject:
		return slices.Contains(owner.Preferred, i.Project)
	}
	return false
}

func (p schedulerProjects) policyLabels(o fleet.OwnerPolicy) []string {
	var labels []string
	for _, id := range o.Preferred {
		labels = append(labels, "Prefer "+p.label(id))
	}
	if o.Only != "" {
		labels = append(labels, "Only "+p.label(o.Only))
	}
	for _, id := range o.Excluded {
		labels = append(labels, "Exclude "+p.label(id))
	}
	return labels
}

func (p schedulerProjects) projectResult(change fleet.PolicyChange, owner fleet.OwnerPolicy) string {
	host, name := change.Host, p.label(change.Project)
	switch change.Action {
	case preferProject:
		if owner.ProjectReason(change.Project) != nil {
			return "Preference saved. An explicit restriction still prevents " + name + " from using " + host + "."
		}
		return fmt.Sprintf(
			"I’ll favor %s on %s under contention. Other eligible projects can use idle capacity.",
			name,
			host,
		)
	case unpreferProject:
		return "Removed the preference for " + name + " on " + host + "."
	case onlyProject:
		return host + " accepts scheduled work only for " + name + ". This does not pin it here."
	case unonlyProject:
		return host + " is no longer exclusive to " + name + "."
	case excludeProject:
		return "Excluded " + name + " from " + host + "."
	case unexcludeProject:
		return "Removed the exclusion of " + name + " on " + host + "."
	}
	return ""
}

func (p schedulerProjects) workTitle(r fleet.Request) string {
	if p[r.Project].name == "" {
		return r.Title
	}
	return r.Title + " (" + p.label(r.Project) + ")"
}

func (p schedulerProjects) explanation(why string) string {
	for id := range p {
		if strings.Contains(why, id) {
			why = strings.ReplaceAll(why, id, p.label(id))
		}
	}
	return why
}
