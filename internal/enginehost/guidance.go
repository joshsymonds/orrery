package enginehost

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/store"
)

// GuidanceSource names a repository on a host by its path there. Host is resolved as Steps' Hosts resolve host names.
type GuidanceSource struct {
	Request, Grant string
	Host           string
	Repository     string
}

// GuidanceSources lists the repositories whose guidance a step reads, in the order they are listed (see StepStart.Guidance).
type GuidanceSources struct {
	Repositories []GuidanceSource
	Wake         string
}

// guidancePath is the file of the owner's guidance: prose beside project.toml, read at origin's default branch.
const guidancePath = ".orrery/guidance.md"

// guidanceBound is the most bytes of the guidance file a section gives. A longer file is cut back to its last whole
// line within the bound (see guidanceBody), and recorded in the failure ledger (see recordLongGuidance).
const guidanceBound = 2000

// orClearTimeout returns bound, or clearTimeout when bound is zero. It is the bound a guidance read or a guidance
// resolution on a host runs under, unless a test sets another (see Steps.readBound and GuidanceMatcher.bound).
func orClearTimeout(bound time.Duration) time.Duration {
	if bound > 0 {
		return bound
	}
	return clearTimeout
}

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

// judgesWithGuidance reports whether a step of role judges, and so ends its prompt with the owner's guidance. The
// roles that carry out what another step decided do not, nor does the empty role of a session's step. Any other role
// judges, so a role added later gets the section unless it joins the exceptions.
func judgesWithGuidance(role string) bool {
	switch role {
	case "",
		"take-main",
		guidanceRoleImplementer,
		guidanceRoleAgentNode,
		guidanceRoleReleaseStep,
		guidanceRoleTestRunner,
		evidenceGathererRole:
		return false
	}
	return true
}

// guidanceRead is what reading a repository's guidance finds: the repository's common git directory, which names it,
// and the guidance file at origin's default branch. Text is the file's bytes and Blob its blob id, both empty when the
// repository records no default branch or the file is missing. Commit is the commit of the tracking ref the file was
// read at, empty in the same cases.
type guidanceRead struct {
	GitDir string
	Commit string
	Blob   string
	Text   string
}

// readGuidance reads the guidance of the repository at dir on host. The file is read at the tracking ref of origin's
// default branch that the repository records (hostrepo.DefaultBranch), not at the commit the repository's own checkout
// is at, and nothing is fetched. A missing file is not found, and so is a repository with no recorded default branch.
// A read that fails is an error, and so is a read that runs past bound: its git calls all run under a context that
// bound ends.
func readGuidance(ctx context.Context, host hostexec.Host, dir string, bound time.Duration) (guidanceRead, error) {
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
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
	commit, err := stepGitResolve(ctx, host, dir, ref)
	if err != nil {
		return guidanceRead{}, fmt.Errorf("resolve %s in %s: %w", ref, dir, err)
	}
	text, found, err := baseReader(ctx, host, dir, commit)(guidancePath)
	if err != nil {
		return guidanceRead{}, fmt.Errorf("read %s at %s in %s: %w", guidancePath, ref, dir, err)
	}
	if !found {
		return read, nil
	}
	blob, err := stepGit(ctx, host, dir, "rev-parse", "--verify", "--end-of-options", commit+":"+guidancePath)
	if err != nil {
		return guidanceRead{}, fmt.Errorf("find the blob of %s at %s in %s: %w", guidancePath, ref, dir, err)
	}
	read.Commit = commit
	read.Blob = blob
	read.Text = string(text)
	return read, nil
}

// guidanceIsText reports whether text is text a section can show: valid UTF-8 with no NUL byte.
func guidanceIsText(text string) bool {
	return utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

// guidanceBody returns the body of the section for read's file. A file that is not text gives no section. A file of
// guidanceBound bytes or fewer is given whole, and false when it is empty or only white space, so no section is
// added. A longer file is given up to the end of its last whole line within the bound, followed by the engine line
// guidanceCutLine gives. When the first line runs past the bound, that line is the whole body.
func guidanceBody(read guidanceRead) (string, bool) {
	text := read.Text
	if !guidanceIsText(text) {
		return "", false
	}
	if len(text) <= guidanceBound {
		return text, strings.TrimSpace(text) != ""
	}
	shown := ""
	if i := strings.LastIndexByte(text[:guidanceBound], '\n'); i >= 0 {
		shown = text[:i+1]
	}
	return shown + guidanceCutLine(len(shown), len(text)) + "\n", true
}

// guidanceCutLine returns the engine line a cut section ends with: how many of the file's total bytes are shown, and
// where the whole is.
func guidanceCutLine(shown, total int) string {
	return fmt.Sprintf("cut, %d of %d bytes shown, the whole is %s on origin's default branch, "+
		"which you can read with git in your checkout", shown, total, guidancePath)
}

// guidanceSection returns what a judging step's prompt ends with for body: a blank line, guidanceHeading, the engine
// line, a blank line and the body.
func guidanceSection(body string) string {
	return "\n\n" + guidanceHeading + "\n" + guidanceLine + "\n\n" + body
}

// withGuidance returns start with the owner's guidance section added to its prompt, for a judging step (see
// judgesWithGuidance). A start with no Guidance reads the guidance of its workspace repository, on host; a start with
// Guidance reads the repositories it lists (see sourcesGuidance). A guidance read that fails, or runs past its bound
// (see readGuidance), is logged with the step's id, and the step starts with its prompt as given, as does a step with
// no guidance text to show.
func (s *Steps) withGuidance(ctx context.Context, hostName string, host hostexec.Host, start StepStart) StepStart {
	if !judgesWithGuidance(start.Role) {
		return start
	}
	var body string
	if start.Guidance != nil {
		// Read all sources for changes, even those outside the presentation budget.
		body = s.sourcesGuidance(ctx, start.ID, hostName, start.Guidance)
	} else {
		read, err := readGuidance(ctx, host, start.Workspace, orClearTimeout(s.readBound))
		if err != nil {
			s.logger.WarnContext(ctx, "read owner guidance", "step", start.ID, "err", err)
			return start
		}
		s.noteGuidance(ctx, hostName, read)
		s.recordLongGuidance(ctx, read)
		body = shownGuidance(start.Role, read)
	}
	if body == "" {
		return start
	}
	start.Prompt += guidanceSection(body)
	return start
}

// shownGuidance returns the body a step of role shows of its workspace's guidance, or "" when it has none to show.
func shownGuidance(role string, read guidanceRead) string {
	if role == "exceptional-ruling" {
		read.Text = judgeSafe(read.Text)
	}
	body, ok := guidanceBody(read)
	if !ok {
		return ""
	}
	return body
}

// PromptFrame returns what Start would add now before and after the prompt of start: the accepted Blueprints and the
// guidance of its workspace. Start goes on without guidance it cannot read. Here that is an error, so a caller that
// compares two questions never takes unread guidance for none.
func (s *Steps) PromptFrame(ctx context.Context, start StepStart) (before, after string, err error) {
	_, host, err := s.startHost(ctx, start)
	if err != nil {
		return "", "", err
	}
	start.Prompt = ""
	framed, err := s.withBlueprints(ctx, start)
	if err != nil || !judgesWithGuidance(start.Role) {
		return framed.Prompt, "", err
	}
	read, err := readGuidance(ctx, host, start.Workspace, orClearTimeout(s.readBound))
	if err != nil {
		return "", "", err
	}
	if body := shownGuidance(start.Role, read); body != "" {
		after = guidanceSection(body)
	}
	return framed.Prompt, after, nil
}

type sourceRead struct {
	read guidanceRead
	err  error
}

// sourcesGuidance returns the guidance text of the repositories the start id lists in StepStart.Guidance. Each
// source's host is resolved as hostNamed resolves it, and its repository is read (see readGuidance). The reads run at
// once, each under its own bound, so a start waits for guidance at most about one bound however many hosts are silent.
// A read that fails, runs past its bound, or whose host resolves to none, is logged with the id and the source's host
// and repository, and the source is left out. Each read that succeeds is noted and recorded, in the order of the
// sources, and one entry is kept per common git directory on a host, the first source naming it, so the worktrees of
// one repository give their guidance once. An entry with a body is a line naming the repository and its host, then the
// body, which is cut to its own bound (see guidanceBody). It returns "" when no source has a body.
func (s *Steps) sourcesGuidance(ctx context.Context, id, hostName string, guidance *GuidanceSources) string {
	sources := slices.Clone(guidance.Repositories)
	for i := range sources {
		if sources[i].Host == "" {
			sources[i].Host = hostName
		}
	}
	reads := make([]sourceRead, len(sources))
	reader := s.readSources
	if reader == nil {
		reader = readGuidance
	}
	var wg sync.WaitGroup
	for i, source := range sources {
		host, err := s.hostNamed(source.Host)
		if err != nil {
			reads[i].err = err
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			reads[i].read, reads[i].err = reader(ctx, host, source.Repository, orClearTimeout(s.readBound))
		}()
	}
	wg.Wait()
	// Show the source that triggered this look even when its normal queue position is outside the preview.
	if strings.Contains(guidance.Wake, "owner guidance changed in ") {
		sources = prioritizeGuidance(guidance.Wake, sources, reads)
	}
	return s.guidanceEntries(ctx, id, sources, reads)
}

func prioritizeGuidance(wake string, sources []GuidanceSource, reads []sourceRead) []GuidanceSource {
	ordered := sources
	lines := strings.Split(wake, "\n")
	next := 0
	for i, item := range reads {
		if item.read.GitDir != "" && slices.Contains(lines, "owner guidance changed in "+item.read.GitDir) {
			ordered[next], ordered[i] = ordered[i], ordered[next]
			reads[next], reads[i] = reads[i], reads[next]
			next++
		}
	}
	return ordered
}

func (s *Steps) guidanceEntries(ctx context.Context, id string, sources []GuidanceSource, reads []sourceRead) string {
	type repositoryOn struct{ host, gitDir string }
	seen := make(map[repositoryOn]bool, len(sources))
	var entries []string
	var omitted, used int
	var next string
	const reserve = 768
	for i, source := range sources {
		read, err := reads[i].read, reads[i].err
		if err != nil {
			s.logger.WarnContext(ctx, "read owner guidance", "step", id, "host", source.Host,
				"repository", source.Repository, "err", err)
			continue
		}
		s.noteGuidance(ctx, source.Host, read)
		s.recordLongGuidance(ctx, read)
		key := repositoryOn{host: source.Host, gitDir: read.GitDir}
		if seen[key] {
			continue
		}
		seen[key] = true
		read.Text = judgeSafe(read.Text)
		body, ok := guidanceBody(read)
		if !ok {
			continue
		}
		entry := fmt.Sprintf("From %s on %s:\n%s", judgeSafe(source.Repository), judgeSafe(source.Host), body)
		if !strings.HasSuffix(body, "\n") {
			entry += "\n"
		}
		call := boardCall(source.Request, source.Grant, "guidance")
		if len(read.Text) > guidanceBound {
			entry += fmt.Sprintf("Detail at blob %s: %s\n", read.Blob, call)
		}
		if used+len(entry)+1 > judgeGuidanceBytes-reserve || len(entries) >= judgeRows {
			if omitted == 0 {
				next = fmt.Sprintf("%s (blob %s)", call, read.Blob)
			}
			omitted++
			continue
		}
		used += len(entry) + 1
		entries = append(entries, entry)
	}
	if omitted > 0 {
		entries = append(
			entries,
			fmt.Sprintf("Guidance: %d sources, %d omitted; next %s\n", len(entries)+omitted, omitted, next),
		)
	}
	return strings.Join(entries, "\n")
}

// boardGuidance returns the guidance sources of a host's board: the running and the waiting requests that name a
// repository, in board order, running first, as the warden's prompt lists them. Each names its repository on
// RepositoryHost.
func boardGuidance(board grants.Board) *GuidanceSources {
	sources := &GuidanceSources{Repositories: []GuidanceSource{}}
	for _, run := range board.Running {
		sources.add(run.RepositoryHost, run.Repository, "", run.Grant)
	}
	for _, wait := range board.Waiting {
		sources.add(wait.RepositoryHost, wait.Repository, wait.Request, "")
	}
	return sources
}

// fleetGuidance returns the guidance sources of the fleet's board: the first waiting requests that name a repository,
// in queue order. Each names its repository on RepositoryHost.
func fleetGuidance(board grants.FleetBoard) *GuidanceSources {
	sources := &GuidanceSources{Repositories: []GuidanceSource{}}
	for _, wait := range board.First {
		sources.add(wait.RepositoryHost, wait.Repository, wait.Request, "")
	}
	return sources
}

// add appends the source of repository on host, and does nothing for a request that names no repository.
func (g *GuidanceSources) add(host, repository, request, grant string) {
	if repository == "" {
		return
	}
	g.Repositories = append(
		g.Repositories,
		GuidanceSource{Host: host, Repository: repository, Request: request, Grant: grant},
	)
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
// resolves, so a repository is resolved once however many changes it is matched against. bound is how long one
// resolution may run (see commonDir); zero is clearTimeout.
type GuidanceMatcher struct {
	hosts  hostexec.Hosts
	logger *slog.Logger
	bound  time.Duration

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
// worktrees of one repository all match. A pair whose repository does not resolve, or does not resolve within the bound
// (see commonDir), matches nothing, and the failure is logged; it is not remembered, so the next change tries it again.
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
// The resolution runs under the matcher's bound, so a host that does not answer in time fails it. A failed resolution
// is an error and is not remembered.
func (m *GuidanceMatcher) commonDir(ctx context.Context, host, repository string) (string, error) {
	pair := guidancePair{host: host, repository: repository}
	m.mu.Lock()
	dir, ok := m.common[pair]
	m.mu.Unlock()
	if ok {
		return dir, nil
	}
	gitHost, err := m.hosts.Host(host)
	if err != nil {
		return "", fmt.Errorf("find host %q: %w", host, err)
	}
	ctx, cancel := context.WithTimeout(ctx, orClearTimeout(m.bound))
	defer cancel()
	dir, err = stepGit(ctx, gitHost, repository, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("find common git directory of %s: %w", repository, err)
	}
	m.mu.Lock()
	m.common[pair] = dir
	m.mu.Unlock()
	return dir, nil
}

// recordLongGuidance records the guidance file read as read in the failure ledger of its repository when the file is
// longer than guidanceBound or is not text, as one occurrence of an item keyed by the file. The occurrence's source is
// the file's blob, so one version is recorded once however many steps read it. A nil upkeep records none, and a write
// that fails is logged.
func (s *Steps) recordLongGuidance(ctx context.Context, read guidanceRead) {
	if s.upkeep == nil || read.Blob == "" {
		return
	}
	text := read.Text
	if guidanceIsText(text) && len(text) <= guidanceBound {
		return
	}
	rec := store.FailureRecord{
		Repository: guidanceRepository(read.GitDir),
		Source:     "guidance:" + read.Blob,
		Commit:     read.Commit,
		Ruling:     store.FailureRulingUpkeep,
		Identity: store.FailureIdentity{
			File:        guidancePath,
			Kind:        store.FailureKindOther,
			Description: guidanceFailureDescription(text),
		},
	}
	if err := s.upkeep.RecordFailure(ctx, rec, s.now()); err != nil {
		s.logger.ErrorContext(ctx, "record long owner guidance", "file", guidancePath, "err", err)
	}
}

// guidanceRepository returns the main worktree of the repository whose common git directory is commonDir: its parent
// when commonDir ends in /.git, and commonDir itself otherwise.
func guidanceRepository(commonDir string) string {
	if strings.HasSuffix(commonDir, string(filepath.Separator)+".git") {
		return filepath.Dir(commonDir)
	}
	return commonDir
}

// guidanceFailureDescription returns the description of the ledger item for the guidance file holding text: its size in
// bytes against guidanceBound, or that it is not text.
func guidanceFailureDescription(text string) string {
	if !guidanceIsText(text) {
		return fmt.Sprintf(
			"%s is not text (not valid UTF-8, or holds a NUL byte); it is %d bytes and the bound is %d bytes",
			guidancePath, len(text), guidanceBound)
	}
	return fmt.Sprintf("%s is %d bytes, over the %d-byte bound", guidancePath, len(text), guidanceBound)
}

// withoutGuidance returns prompt with the guidance section taken out, so the judge reads the step's own prompt: prompt
// cut at the start of its last blank line and guidanceHeading, or unchanged when it holds none.
func withoutGuidance(prompt string) string {
	i := strings.LastIndex(prompt, "\n\n"+guidanceHeading)
	if i < 0 {
		return prompt
	}
	return prompt[:i]
}

// SignalGuidance uses the same fixed file and tracking ref as the prompt but
// retains the entire text. The only input is a source from the broker cut.
func (s *Steps) SignalGuidance(ctx context.Context, source GuidanceSource) (*v1.SignalDetail, error) {
	host, err := s.hostNamed(source.Host)
	if err != nil {
		return nil, err
	}
	read, err := readGuidance(ctx, host, source.Repository, orClearTimeout(s.readBound))
	if err != nil {
		return nil, err
	}
	if read.Blob == "" || !guidanceIsText(read.Text) {
		return &v1.SignalDetail{}, nil
	}
	return &v1.SignalDetail{
		Kind:   "guidance",
		Source: source.Host + ":" + source.Repository + "/" + guidancePath + "@" + read.Commit + ":" + read.Blob,
		Text:   read.Text,
	}, nil
}
