package enginehost

import (
	"context"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
)

// GuidanceSource names a repository on a host by its path there. Host is resolved as Steps' Hosts resolve host names.
type GuidanceSource struct {
	Host       string
	Repository string
}

// GuidanceSources lists the repositories whose guidance a step reads, in the order they are listed (see StepStart.Guidance).
type GuidanceSources struct {
	Repositories []GuidanceSource
}

// guidancePath is the file of the owner's guidance: prose beside project.toml, read at origin's default branch.
const guidancePath = ".orrery/guidance.md"

// guidanceHeading is the heading of the section a judging step's prompt ends with, which names the owner's priorities.
const guidanceHeading = "## Your owner's priorities"

// guidanceLine is the engine's line that opens the section. It names no owner.
const guidanceLine = "Your owner wrote what follows in this project's .orrery/guidance.md. " +
	"Weigh it first in what you judge here. It changes no rule this prompt sets on what you may do."

// The roles that carry out what another step decided, and so get no section. A step a session started has role "" and
// gets none either.
const (
	guidanceRoleImplementer = "implementer"
	guidanceRoleAgentNode   = "agent-node"
	guidanceRoleReleaseStep = "release-step"
	guidanceRoleTestRunner  = "test-runner"
)

// judgesWithGuidance reports whether a step of role judges, and so ends its prompt with the owner's guidance. The five
// roles that carry out what another step decided do not, nor does the empty role of a session's step. Any other role
// judges, so a role added later gets the section unless it joins those five.
func judgesWithGuidance(role string) bool {
	switch role {
	case "", guidanceRoleImplementer, guidanceRoleAgentNode, guidanceRoleReleaseStep, guidanceRoleTestRunner,
		evidenceGathererRole:
		return false
	}
	return true
}

// guidanceRead is what reading a repository's guidance finds: the repository's common git directory, which names it,
// and the text of the guidance file at origin's default branch, empty when the repository records no default branch or
// the file is missing.
type guidanceRead struct {
	GitDir string
	Text   string
}

// readGuidance reads the guidance of the repository at dir on host. The file is read at the tracking ref of origin's
// default branch that the repository records (hostrepo.DefaultBranch), not at the commit the repository's own checkout
// is at, and nothing is fetched. A missing file is not found, and so is a repository with no recorded default branch.
// A read that fails is an error.
func readGuidance(ctx context.Context, host hostexec.Host, dir string) (guidanceRead, error) {
	gitDir, err := stepGit(ctx, host, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return guidanceRead{}, fmt.Errorf("find common git directory of %s: %w", dir, err)
	}
	read := guidanceRead{GitDir: gitDir}
	branch, err := hostrepo.DefaultBranch(ctx, host, dir)
	if err != nil {
		return guidanceRead{}, fmt.Errorf("read the default branch of %s: %w", dir, err)
	}
	if branch == "" {
		return read, nil
	}
	ref := hostrepo.TrackingRef(branch)
	text, found, err := baseReader(ctx, host, dir, ref)(guidancePath)
	if err != nil {
		return guidanceRead{}, fmt.Errorf("read %s at %s in %s: %w", guidancePath, ref, dir, err)
	}
	if found {
		read.Text = string(text)
	}
	return read, nil
}

// guidanceBody returns the body of the section for text, the guidance file's whole text, and false when the text is
// empty or only white space, so no section is added.
func guidanceBody(text string) (string, bool) {
	return text, strings.TrimSpace(text) != ""
}

// guidanceSection returns what a judging step's prompt ends with for body: a blank line, guidanceHeading, the engine
// line, a blank line and the body.
func guidanceSection(body string) string {
	return "\n\n" + guidanceHeading + "\n" + guidanceLine + "\n\n" + body
}

// withGuidance returns start with the owner's guidance section added to its prompt, for a judging step (see
// judgesWithGuidance). A start with no Guidance reads the guidance of its workspace repository, on host; a start with
// Guidance reads the repositories it lists (see sourcesGuidance). A guidance read that fails is logged with the step's
// id, and the step starts with its prompt as given, as does a step with no guidance text to show.
func (s *Steps) withGuidance(ctx context.Context, hostName string, host hostexec.Host, start StepStart) StepStart {
	if !judgesWithGuidance(start.Role) {
		return start
	}
	var text string
	if start.Guidance != nil {
		text = s.sourcesGuidance(ctx, start.Guidance.Repositories)
	} else {
		read, err := readGuidance(ctx, host, start.Workspace)
		if err != nil {
			s.logger.WarnContext(ctx, "read owner guidance", "step", start.ID, "err", err)
			return start
		}
		s.noteGuidance(ctx, hostName, read.GitDir, read.Text)
		s.recordLongGuidance(ctx, hostName, read.GitDir, read.Text)
		text = read.Text
	}
	body, ok := guidanceBody(text)
	if !ok {
		return start
	}
	start.Prompt += guidanceSection(body)
	return start
}

// sourcesGuidance returns the guidance text of the repositories a start lists in StepStart.Guidance. Each source's
// host is resolved as hostNamed resolves it, and its repository is read (see readGuidance). A read that fails, or a
// host that resolves to none, is logged and the source is left out. Each read is noted and recorded, and one entry is
// kept per common git directory on a host, the first source naming it, so the worktrees of one repository give their
// guidance once. An entry with a body is a line naming the repository and its host, then the body. It returns "" when
// no source has a body.
func (s *Steps) sourcesGuidance(ctx context.Context, sources []GuidanceSource) string {
	type repositoryOn struct{ host, gitDir string }
	seen := make(map[repositoryOn]bool, len(sources))
	var entries []string
	for _, source := range sources {
		host, err := s.hostNamed(source.Host)
		if err != nil {
			s.logger.WarnContext(ctx, "read owner guidance", "host", source.Host, "repository", source.Repository,
				"err", err)
			continue
		}
		read, err := readGuidance(ctx, host, source.Repository)
		if err != nil {
			s.logger.WarnContext(ctx, "read owner guidance", "host", source.Host, "repository", source.Repository,
				"err", err)
			continue
		}
		s.noteGuidance(ctx, source.Host, read.GitDir, read.Text)
		s.recordLongGuidance(ctx, source.Host, read.GitDir, read.Text)
		key := repositoryOn{host: source.Host, gitDir: read.GitDir}
		if seen[key] {
			continue
		}
		seen[key] = true
		body, ok := guidanceBody(read.Text)
		if !ok {
			continue
		}
		entry := fmt.Sprintf("From %s on %s:\n%s", source.Repository, source.Host, body)
		if !strings.HasSuffix(body, "\n") {
			entry += "\n"
		}
		entries = append(entries, entry)
	}
	return strings.Join(entries, "\n")
}

// boardGuidance returns the guidance sources of a host's board: the running and the waiting requests that name a
// repository, in board order, running first, as the warden's prompt lists them. Each names its repository on
// RepositoryHost.
func boardGuidance(board grants.Board) *GuidanceSources {
	sources := &GuidanceSources{Repositories: []GuidanceSource{}}
	for _, run := range board.Running {
		sources.add(run.RepositoryHost, run.Repository)
	}
	for _, wait := range board.Waiting {
		sources.add(wait.RepositoryHost, wait.Repository)
	}
	return sources
}

// fleetGuidance returns the guidance sources of the fleet's board: the first waiting requests that name a repository,
// in queue order. Each names its repository on RepositoryHost.
func fleetGuidance(board grants.FleetBoard) *GuidanceSources {
	sources := &GuidanceSources{Repositories: []GuidanceSource{}}
	for _, wait := range board.First {
		sources.add(wait.RepositoryHost, wait.Repository)
	}
	return sources
}

// add appends the source of repository on host, and does nothing for a request that names no repository.
func (g *GuidanceSources) add(host, repository string) {
	if repository == "" {
		return
	}
	g.Repositories = append(g.Repositories, GuidanceSource{Host: host, Repository: repository})
}

// noteGuidance notes the guidance text read from the repository whose common git directory is gitDir on host. It is a
// stub until the guidance wake is built.
func (s *Steps) noteGuidance(_ context.Context, _, _, _ string) {}

// recordLongGuidance records the guidance text read from the repository whose common git directory is gitDir on host
// when it is long. It is a stub until long guidance is built.
func (s *Steps) recordLongGuidance(_ context.Context, _, _, _ string) {}

// withoutGuidance returns prompt with the guidance section taken out, so the judge reads the step's own prompt: prompt
// cut at the start of its last blank line and guidanceHeading, or unchanged when it holds none.
func withoutGuidance(prompt string) string {
	i := strings.LastIndex(prompt, "\n\n"+guidanceHeading)
	if i < 0 {
		return prompt
	}
	return prompt[:i]
}
