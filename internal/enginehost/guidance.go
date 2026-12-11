package enginehost

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"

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
		s.noteGuidance(ctx, hostName, read)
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

// sourcesGuidance returns the guidance text of the repositories a start lists in StepStart.Guidance. It is a stub until
// those are read.
func (s *Steps) sourcesGuidance(_ context.Context, _ []GuidanceSource) string {
	return ""
}

// guidanceKey names the owner guidance a host remembers: the repository whose common git directory is gitDir on host.
// Every worktree of a repository reads the same guidance, so they share one key.
type guidanceKey struct {
	host   string
	gitDir string
}

// noteGuidance notes the guidance read on hostName, which holds the text of the repository's guidance file, empty when
// the file is missing. The first read of a repository on a host stores its text and wakes no one, so a Steps that is
// just built wakes no one. A later read of a different text is a change: the text is stored and GuidanceChanged is
// called with the host and the common git directory. A read of the same text wakes no one. Nothing here polls or
// fetches; the read is the step's own.
func (s *Steps) noteGuidance(ctx context.Context, hostName string, read guidanceRead) {
	key := guidanceKey{host: hostName, gitDir: read.GitDir}
	s.guidanceMu.Lock()
	if s.guidanceSeen == nil {
		s.guidanceSeen = map[guidanceKey]string{}
	}
	last, seen := s.guidanceSeen[key]
	s.guidanceSeen[key] = read.Text
	s.guidanceMu.Unlock()
	if seen && last != read.Text && s.guidanceWake != nil {
		s.guidanceWake(ctx, hostName, read.GitDir)
	}
}

// guidancePair is a (host, repository) pair a GuidanceMatcher resolves: the repository is a path on host.
type guidancePair struct {
	host       string
	repository string
}

// GuidanceMatcher matches the repositories a change to owner guidance reaches. Its Match is the match the broker wakes
// its wardens with (see grants.Broker.WakeOwnerGuidance). It remembers the common git directory of each repository it
// resolves, so a repository is resolved once however many changes it is matched against.
type GuidanceMatcher struct {
	hosts  hostexec.Hosts
	logger *slog.Logger

	mu     sync.Mutex
	common map[guidancePair]string
}

// NewGuidanceMatcher returns a GuidanceMatcher over hosts, which resolves the host names of its pairs, and logs a
// resolution that fails on logger. A nil hosts resolves every name to this machine, as a Steps with no Hosts does.
func NewGuidanceMatcher(hosts hostexec.Hosts, logger *slog.Logger) *GuidanceMatcher {
	if hosts == nil {
		hosts = hostexec.LocalHosts()
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &GuidanceMatcher{hosts: hosts, logger: logger, common: map[guidancePair]string{}}
}

// Match returns the match for a change to the owner guidance of the repository whose common git directory is gitDir
// on host. The match reports whether a (host, repository) pair is that repository: the pair's host is host, and the
// pair's repository resolves on host, through git rev-parse --path-format=absolute --git-common-dir, to gitDir. So the
// worktrees of one repository all match. A pair whose repository does not resolve matches nothing, and the failure is
// logged; it is not remembered, so the next change tries it again.
func (m *GuidanceMatcher) Match(ctx context.Context, host, gitDir string) func(pairHost, repository string) bool {
	return func(pairHost, repository string) bool {
		if pairHost != host {
			return false
		}
		common, err := m.commonDir(ctx, pairHost, repository)
		if err != nil {
			m.logger.WarnContext(ctx, "resolve repository of owner guidance",
				"host", pairHost, "repository", repository, "err", err)
			return false
		}
		return common == gitDir
	}
}

// commonDir returns the common git directory of repository on host, from the remembered resolutions when it is there.
// A failed resolution is an error and is not remembered.
func (m *GuidanceMatcher) commonDir(ctx context.Context, host, repository string) (string, error) {
	pair := guidancePair{host: host, repository: repository}
	m.mu.Lock()
	dir, ok := m.common[pair]
	m.mu.Unlock()
	if ok {
		return dir, nil
	}
	h, err := m.hosts.Host(host)
	if err != nil {
		return "", fmt.Errorf("find host %q: %w", host, err)
	}
	dir, err = stepGit(ctx, h, repository, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("find common git directory of %s: %w", repository, err)
	}
	m.mu.Lock()
	m.common[pair] = dir
	m.mu.Unlock()
	return dir, nil
}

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
