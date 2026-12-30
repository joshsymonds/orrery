package delivery

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	wire "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	"github.com/joshsymonds/vada/internal/holder"
	"github.com/joshsymonds/vada/internal/portable"
	"github.com/joshsymonds/vada/internal/store"
)

func fileID(info os.FileInfo) string {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d-%d", stat.Dev, stat.Ino)
	}
	return ""
}

func sourceID(dir string) string {
	info, err := os.Stat(dir)
	if err != nil {
		return ""
	}
	return fileID(info)
}

type profile struct {
	FromHost     bool `json:"fromHost,omitempty"`
	FromCheckout bool `json:"fromCheckout,omitempty"`
	replaces     string
	Public       *v1.ProjectEnvironment `json:"public"`
	Values       map[string]string      `json:"values"`
	Files        map[string][]byte      `json:"files"`
	Approved     []map[string]string    `json:"approved"`
	Trusted      map[string]string      `json:"trusted"`
	Source       string                 `json:"source"`
	Setup        string                 `json:"setup"`
	CheckoutName string                 `json:"checkoutName,omitempty"` // Unmapped remote session, for Scheduler display only.
	automatic    bool                   // Discovery may only install the first source profile.
}

func profilePath(root, version string) string { return filepath.Join(root, "profiles", version) }
func sourceKey(e *v1.ProjectEnvironment) string {
	if e.CheckoutId != "" {
		return projectPrefix + digestOf([]string{e.Host, e.CheckoutId})
	}
	if strings.HasPrefix(e.GetVersion(), "git-") {
		return e.Version
	}
	return sourceWithIDs(e, sourceID(e.Repository), sourceID(e.Worktree))
}

func sourceWithIDs(e *v1.ProjectEnvironment, common, admin string) string {
	return fmt.Sprintf(
		"source-%x",
		sha256.Sum256(
			[]byte(
				e.Host+"\x00"+e.Repository+"\x00"+e.Worktree+"\x00"+common+"\x00"+admin,
			),
		),
	)
}

// Retention isolates the release queue. Use the original local checkout
// for both environment discovery and mapped workspace scheduling.
func (c *Controller) approvalDirectory(src *v1.ProjectCheckout, repo string) string {
	if src == nil || src.Host != c.host || src.Repository != repo {
		return repo
	}
	if src.CheckoutId == "" || workspace.CheckoutID(src.Directory) != src.CheckoutId {
		return ""
	}
	return src.Directory
}

func (c *Controller) source(ctx context.Context, s *state) *v1.ProjectEnvironment {
	repo := c.approvalDirectory(s.Checkout, s.agreement().Repository)
	if repo == "" {
		return &v1.ProjectEnvironment{Host: c.host}
	}
	common, admin, err := workspace.Source(ctx, repo)
	if err != nil {
		admin = repo
	}
	env := &v1.ProjectEnvironment{Host: c.host, Repository: common, Worktree: admin}
	if src := s.Checkout; src != nil && src.Host != c.host && src.Repository == repo {
		env.OriginVersion = src.OriginVersion
	}
	return env
}

// Older controllers queued authorized work until the owner selected a profile.
// Only retire that initial choice, never a wait for an existing approval.
func (s *state) waitingForEnvironmentChoice() bool {
	e := s.Environment
	return e != nil && e.Version == "" && e.Recipe == nil && e.Status.GetPhase() == waiting &&
		e.Status.GetCondition().GetReason() == "configure environment for "+s.agreement().Repository+
			" with owner control (activate host or approve project inputs)"
}

// The old wait stored paths but no inode IDs. Require the original Git pin
// and evidence that both administrative directories predate the hold.
func (s *state) retainedCheckout(ctx context.Context, current *v1.ProjectEnvironment) bool {
	prior := s.Environment
	if prior.Host != current.Host || prior.Repository != current.Repository || prior.Worktree != current.Worktree {
		return false
	}
	for _, dir := range []string{current.Repository, current.Worktree} {
		var st unix.Statx_t
		if unix.Statx(unix.AT_FDCWD, dir, 0, unix.STATX_BTIME, &st) != nil || st.Mask&unix.STATX_BTIME == 0 ||
			time.Unix(st.Btime.Sec, int64(st.Btime.Nsec)).UnixMilli() > prior.Status.Condition.UnixMillis {
			return false
		}
	}
	a := s.agreement()
	return workspace.Pinned(ctx, a.Repository, a.Base)
}

func (c *Controller) discover(ctx context.Context, s *state) {
	env := c.source(ctx, s)
	repo := s.agreement().Repository
	legacy := s.waitingForEnvironmentChoice()
	if env.Repository == "" || legacy && !s.retainedCheckout(ctx, env) {
		s.Environment = env
		c.prerequisite(s, "restore the agreed project checkout")
		return
	}
	s.Environment = env
	c.sourceMu.Lock()
	defer c.sourceMu.Unlock()
	if err := c.recoverSource(ctx, sourceKey(env)); err != nil {
		c.prerequisite(s, "restore source publication: "+err.Error())
		return
	}
	var saved v1.ProjectEnvironment
	err := readPrivate(profilePath(c.root, sourceKey(env)), &saved)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		c.prerequisite(s, "restore the saved project environment")
		return
	}
	if err == nil && !c.refreshCheckout(s, &saved) {
		if legacy {
			c.rebind(s, &saved)
		} else {
			s.Environment = &saved
		}
		if s.Checkout != nil {
			s.observedSource = &saved
		}
		return
	}
	if s.GetCheckout().GetRepository() == repo && s.Checkout != nil {
		if failure := c.configureCheckout(ctx, s, saved.Version); failure != nil {
			c.prerequisite(s, failure.Error())
		}
		return
	}
	c.defaultEnvironment(ctx, s)
}

// An agreed base needs no additional setup or private bindings to start.
func (c *Controller) defaultEnvironment(ctx context.Context, s *state) {
	env := s.Environment
	id := &wire.CheckoutIdentity{CommonId: sourceID(env.Repository), AdminId: sourceID(env.Worktree)}
	if err := c.checkNewSource(sourceKey(env), id); err != nil {
		c.prerequisite(s, "restore the saved project environment")
		return
	}
	recipe := &v1.ProjectRecipe{Activate: hostTools, ApprovedRevision: s.agreement().Base}
	if failure := c.configureProfile(ctx, s, recipe, hostTools); failure != nil {
		c.prerequisite(s, failure.Error())
		return
	}
	if s.publishProfile != nil {
		s.publishProfile.automatic = true
	}
}

func suggestEnvironment(env *v1.ProjectEnvironment, repo string) {
	for _, name := range []string{"flake.nix", "devenv.nix", ".envrc", "package.json", "Makefile", "justfile", ".vada.json"} {
		if exists(repo, name) {
			env.Proposal = append(env.Proposal, name)
		}
	}
	env.Proposal = append(env.Proposal, recipeProposal(repo)...)
	env.Proposal = append(env.Proposal, hostTools)
}

func (c *Controller) prerequisite(s *state, reason string) {
	e := s.Environment
	if e.Status.GetPhase() == waiting {
		return
	}
	if e.Status == nil {
		e.Status = &v1.ExecutionStatus{Generation: 1}
	}
	assess(e.Status, waiting, reason, e.Version, c.now().UnixMilli())
	e.Status.Condition.Name = readyCondition
	s.notify(owner, environmentPart, reason)
}

func (c *Controller) configure(ctx context.Context, s *state, r *v1.ProjectRecipe, preserve string) error {
	if preserve != "" {
		return invalid("preserveChecksFrom is retired")
	}
	if r.Activate == reuseRelease {
		return c.reuseRelease(ctx, s, r)
	}
	return c.configureProfile(ctx, s, r, "")
}

func (c *Controller) configureProfile(ctx context.Context, s *state, r *v1.ProjectRecipe, discovery string) error {
	env := c.source(ctx, s)
	if env.Repository == "" {
		return invalid("source worktree unavailable")
	}
	repo := s.agreement().Repository
	// Explicit local approvals include the owner's current inputs and private
	// files. Automatic discovery reads only the retained agreed base.
	if src := s.Checkout; discovery == "" && src != nil && src.Host == c.host && src.Repository == repo {
		repo = src.Directory
	}
	if r.Recipe != "" {
		merged, err := sourceRecipe(ctx, repo, r)
		if err != nil {
			return err
		}
		r = merged
	}
	if err := checkPolicy(r.Scheduling); err != nil {
		return invalid(err.Error())
	}
	p := profile{
		FromCheckout: discovery == projectFile, FromHost: discovery == hostTools,
		Public: env,
		Values: map[string]string{},
		Files:  map[string][]byte{},
		Source: sourceKey(env),
	}
	env.Provenance = "source approval"
	if p.FromHost {
		env.Provenance = "default host tools"
		suggestEnvironment(env, repo)
	}
	if err := p.pinInputs(ctx, repo, r); err != nil {
		return invalid(err.Error())
	}
	if err := p.approveBindings(ctx, repo, r); err != nil {
		return invalid(err.Error())
	}
	env.Recipe = proto.CloneOf(r)
	env.Recipe.Bindings = nil
	return c.saveProfile(s, &p)
}

// Only the owner can extend the current source grant. Read the published
// objects with its existing recipe and private snapshots, never checkout data.
func (c *Controller) reuseRelease(ctx context.Context, s *state, r *v1.ProjectRecipe) error {
	rev := r.ApprovedRevision
	if rev == "" || !proto.Equal(r, &v1.ProjectRecipe{Activate: reuseRelease, ApprovedRevision: rev}) {
		return invalid("supply only activate reuse-release and the full published approvedRevision")
	}
	if !slices.ContainsFunc(s.Releases, func(rel *v1.Release) bool {
		return rel.Released && s.release(rel.Candidate) == rel && s.publishedRevision(rel.Candidate) == rev
	}) {
		return invalid("choose the exact published revision of a Release on this Design")
	}
	p, err := c.currentProfile(ctx, s)
	if err != nil {
		return err
	}
	recipe := p.Public.Recipe
	recipe.ApprovedRevision = rev
	prior := p.Trusted
	if err = p.pinInputs(ctx, s.agreement().Repository, recipe); err != nil {
		return invalid(err.Error())
	}
	if recipe.Recipe != "" && prior[recipe.Recipe] != p.Trusted[recipe.Recipe] {
		return invalid("tracked recipe changed; review and approve the environment explicitly")
	}
	p.Public.Provenance = "Release " + rev + " of " + s.id
	return c.saveProfile(s, p)
}

// sourceProfile reads only the current grant, including its private inputs.
// Searching earlier versions for a match could revive a superseded grant.
func (c *Controller) sourceProfile(key string) *profile {
	var current v1.ProjectEnvironment
	var p profile
	if readPrivate(profilePath(c.root, key), &current) != nil || current.Version == "" ||
		readPrivate(profilePath(c.root, current.Version), &p) != nil || p.Source != key ||
		current.Recipe == nil || p.Public.GetRecipe() == nil {
		return nil
	}
	// Scheduling is a mutable grant. The versioned private inputs stay fixed.
	p.Public.Recipe.Scheduling = current.Recipe.Scheduling
	if !proto.Equal(p.Public, &current) {
		return nil
	}
	return &p
}

func (c *Controller) currentProfile(ctx context.Context, s *state) (*profile, error) {
	p := c.sourceProfile(sourceKey(c.source(ctx, s)))
	if p == nil || p.Public.Version != s.Environment.GetVersion() ||
		!proto.Equal(inputRecipe(p.Public), inputRecipe(s.Environment)) {
		return nil, stale("restore the current source profile or approve the environment explicitly")
	}
	return p, nil
}

func (c *Controller) saveProfile(s *state, p *profile) error {
	env := p.Public
	c.retainTrust(s, p)
	if saved := c.sourceProfile(p.Source); saved != nil && equivalentProfile(*saved, *p) &&
		slices.EqualFunc(saved.Approved, p.Approved, maps.Equal) && slices.Equal(saved.Public.Absent, env.Absent) {
		if !proto.Equal(saved.Public.Recipe.Scheduling, env.Recipe.Scheduling) {
			saved.Public.Recipe.Scheduling = env.Recipe.Scheduling
			s.publishProfile = saved
		}
		if !s.closed() {
			c.rebind(s, saved.Public)
		}
		return nil
	}
	env.Version = rand.Text()
	env.Status = &v1.ExecutionStatus{Generation: s.Environment.GetStatus().GetGeneration() + 1}
	assess(env.Status, "ready", "approved source profile", env.Version, c.now().UnixMilli())
	env.Status.Condition.Name = readyCondition
	if err := holder.PrepareDir(filepath.Join(c.root, "profiles")); err != nil {
		return fmt.Errorf("protect profiles: %w", err)
	}
	if failure := persist(profilePath(c.root, env.Version), p); failure != nil {
		return failure
	}
	s.publishProfile = p
	if !s.closed() {
		c.rebind(s, env)
	}

	return nil
}

func (p *profile) pinInputs(ctx context.Context, repo string, r *v1.ProjectRecipe) error {
	p.Trusted = map[string]string{}
	if err := approveRevision(ctx, repo, r); err != nil {
		return err
	}
	revision := r.ApprovedRevision
	inputs := slices.Clone(r.Inputs)
	switch r.Activate {
	case hostTools:
	case flakeTools:
		inputs = append(inputs, "flake.nix", "flake.lock")
	case devenvTools:
		inputs = append(inputs, "devenv.nix", "devenv.yaml", "devenv.lock")
	case direnvTools:
		inputs = append(inputs, ".envrc")
		for _, name := range []string{"flake.nix", "flake.lock", "devenv.nix", "devenv.yaml", "devenv.lock"} {
			p.Trusted[name] = workspace.Object(ctx, repo, revision, name)
		}
	default:
		return errors.New("select host, flake, devenv or direnv")
	}
	if r.Recipe != "" {
		inputs = append(inputs, r.Recipe)
	}
	for _, name := range inputs {
		if !localPath(name) {
			return fmt.Errorf("invalid activation input %q", name)
		}
		id := workspace.Object(ctx, repo, revision, name)
		if id == "" {
			return fmt.Errorf("missing locked input %s", name)
		}
		p.Trusted[name] = id
	}
	return nil
}

func localPath(name string) bool {
	return filepath.IsLocal(name) && filepath.Clean(name) == name && name != "." &&
		!slices.Contains(strings.Split(name, "/"), ".git")
}

func (p *profile) bind(name, value string) error {
	valid, err := regexp.MatchString("^[a-zA-Z_][a-zA-Z0-9_]*$", name)
	_, duplicate := p.Values[name]
	if err != nil || !valid || duplicate || protected(name) || strings.ContainsRune(value, 0) {
		return fmt.Errorf("invalid, conflicting or protected variable %s", name)
	}
	p.Values[name] = value
	return nil
}

func protected(name string) bool {
	return strings.HasPrefix(name, "VADA_") || strings.HasPrefix(name, "GIT_") || strings.HasPrefix(name, "LD_") ||
		slices.Contains(
			[]string{pathName, "HOME", "SHELL", "PWD", "OLDPWD", "ENV", "BASH_ENV", "TMP", "TEMP", "TMPDIR"},
			name,
		)
}

func (p *profile) file(ctx context.Context, repo string, f *v1.ProjectFile) error {
	if !localPath(f.Source) || workspace.Object(ctx, repo, "HEAD", f.Source) != "" {
		return errors.New("private file needs an untracked local source")
	}
	data, err := privateFile(repo, f.Source)
	if f.Optional && errors.Is(err, os.ErrNotExist) {
		p.Public.Absent = append(p.Public.Absent, f.Source)
		return nil
	}
	if err != nil {
		return fmt.Errorf("private file %s unavailable or unsafe", f.Source)
	}
	if len(f.Names) > 0 {
		if f.Destination != "" {
			return errors.New("choose a private file or named dotenv exports")
		}
		return p.dotenv(data, f.Names)
	}
	if f.Destination == "" {
		f.Destination = f.Source
	}
	if _, dup := p.Files[f.Destination]; dup || !localPath(f.Destination) ||
		!workspace.Ignored(ctx, repo, f.Destination) {
		return errors.New("private file destination must be unique, ignored and untracked")
	}
	p.Files[f.Destination] = data
	return nil
}

func (p *profile) dotenv(data []byte, names []string) error {
	seen := map[string]bool{}
	for line := range strings.SplitSeq(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || !slices.Contains(names, key) {
			continue
		}
		if len(value) >= 2 && (value[0] == '"' || value[0] == 39) && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		if failure := p.bind(key, value); failure != nil {
			return failure
		}
		seen[key] = true
	}
	for _, key := range names {
		if !seen[key] {
			return fmt.Errorf("missing dotenv export %s", key)
		}
	}
	return nil
}

func privateFile(repo, name string) ([]byte, error) {
	const limit = 1 << 20
	if !localPath(name) {
		return nil, errors.New("invalid private file")
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return nil, fmt.Errorf("open source: %w", err)
	}
	defer closeRoot(root)
	if failure := noLinks(root, name); failure != nil {
		return nil, failure
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("open private file: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(data) > limit || err != nil {
		return nil, errors.New("unreadable or oversized private file")
	}
	return data, nil
}

func noLinks(root *os.Root, name string) error {
	current := ""
	for part := range strings.SplitSeq(name, "/") {
		current = filepath.Join(current, part)
		info, err := root.Lstat(current)
		if err != nil {
			return fmt.Errorf("path unavailable: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 || current == name && !info.Mode().IsRegular() {
			return errors.New("unsafe private file")
		}
	}
	return nil
}

func (c *Controller) rebind(s *state, env *v1.ProjectEnvironment) {
	s.Environment = env
	s.record.Prerequisites = nil
	for _, n := range s.Notices {
		if n.Source == environmentPart && n.Recipient == owner {
			n.Acknowledged = true
		}
	}
	for _, a := range s.Attempts {
		if a.Started == 0 && a.Ended == 0 {
			a.Manifest.Environment = env.Version
			a.Status.Generation++
			assess(a.Status, pending, "rebound by owner", env.Version, c.now().UnixMilli())
		}
	}
	c.updateBatches(s)
}

func (p *profile) approveBindings(ctx context.Context, repo string, r *v1.ProjectRecipe) error {
	for _, dep := range r.Dependencies {
		if len(dep.Prepare) == 0 || len(dep.Outputs) == 0 {
			return errors.New("supply dependency command and outputs")
		}
		for _, name := range slices.Concat(dep.Inputs, dep.Outputs) {
			if !localPath(name) {
				return errors.New("invalid dependency path")
			}
		}
	}
	for _, name := range r.Export {
		value, ok := r.Bindings[name]
		if !ok {
			return fmt.Errorf("export %s from the source CLI", name)
		}
		if failure := p.bind(name, value); failure != nil {
			return failure
		}
	}
	for _, f := range r.Files {
		if failure := p.file(ctx, repo, f); failure != nil {
			return failure
		}
	}
	return nil
}

func closeRoot(root *os.Root) {
	if err := root.Close(); err != nil {
		return
	}
}

const (
	flakeTools       = "flake"
	hostTools        = "host"
	shellFlags       = "-ec"
	direnvTools      = "direnv"
	devenvTools      = "devenv"
	pathName         = "PATH"
	workspaceCapture = "capture"
	baseCapture      = "retrospective"
	installedCapture = "installation"
	environmentPart  = "environment"
	reuseRelease     = "reuse-release"
)

func approveRevision(ctx context.Context, repo string, r *v1.ProjectRecipe) error {
	revision := r.ApprovedRevision
	if revision == "" {
		var err error
		revision, _, err = workspace.Head(ctx, repo)
		if err != nil {
			return errors.New("select a committed source checkout")
		}
		r.ApprovedRevision = revision
	}
	if ok, err := exactAncestor(ctx, repo, revision, revision); err != nil || !ok {
		return errors.New("select a retained approval revision")
	}
	return nil
}

// Present declarations for inspection. Discovery never executes a recipe.
func recipeProposal(repo string) []string {
	data, err := privateFile(repo, ".vada.json")
	var r v1.ProjectRecipe
	if err != nil || protojson.Unmarshal(data, &r) != nil || r.Bindings != nil {
		return nil
	}
	proposed := append([]string{r.Activate}, r.Export...)
	for _, f := range r.Files {
		proposed = append(proposed, f.Source)
		proposed = append(proposed, f.Names...)
	}
	for _, dep := range r.Dependencies {
		proposed = append(proposed, strings.Join(displayArgs(dep.Prepare), " "))
	}
	return proposed
}

func sourceRecipe(ctx context.Context, repo string, r *v1.ProjectRecipe) (*v1.ProjectRecipe, error) {
	if failure := approveRevision(ctx, repo, r); failure != nil {
		return nil, invalid(failure.Error())
	}
	data, err := privateFile(repo, r.Recipe)
	id := workspace.Object(ctx, repo, r.ApprovedRevision, r.Recipe)
	if err != nil || id == "" || !workspace.Matches(ctx, repo, id, data) {
		return nil, invalid("approve a tracked recipe matching the selected source revision")
	}
	base := new(v1.ProjectRecipe)
	if protojson.Unmarshal(data, base) != nil || base.Bindings != nil || base.Recipe != "" ||
		base.ApprovedRevision != "" || len(base.BindingHosts)+len(base.CommandHosts) != 0 {
		return nil, invalid("invalid source recipe")
	}
	// Only an explicit owner export can populate a declared name.
	base.Export = slices.DeleteFunc(base.Export, func(name string) bool { return slices.Contains(r.Export, name) })
	proto.Merge(base, r)
	return base, nil
}

func inputRecipe(e *v1.ProjectEnvironment) *v1.ProjectRecipe {
	r := proto.CloneOf(e.GetRecipe())
	if r != nil {
		r.Scheduling = nil
	}
	return r
}

func equivalentProfile(prev, next profile) bool {
	return prev.FromHost == next.FromHost && prev.FromCheckout == next.FromCheckout && prev.Setup == next.Setup &&
		prev.Source == next.Source && prev.Public.OriginVersion == next.Public.OriginVersion &&
		proto.Equal(inputRecipe(prev.Public), inputRecipe(next.Public)) &&
		maps.Equal(prev.Trusted, next.Trusted) &&
		maps.Equal(prev.Values, next.Values) &&
		maps.EqualFunc(prev.Files, next.Files, bytes.Equal)
}

// Keep complete previously approved sets for the same grant. Never form
// an unreviewed combination of activation files, or transfer an approval
// to a different binding or recipe.
func (c *Controller) retainTrust(s *state, p *profile) {
	var prev profile
	if s.Environment.GetVersion() == "" || readPrivate(profilePath(c.root, s.Environment.Version), &prev) != nil {
		return
	}
	old := proto.CloneOf(prev.Public.GetRecipe())
	if old == nil {
		return
	}
	old.ApprovedRevision = p.Public.Recipe.ApprovedRevision
	prev.Public.Recipe = old
	trusted := prev.Trusted
	prev.Trusted = p.Trusted
	if !equivalentProfile(prev, *p) {
		return
	}
	p.Approved = prev.Approved
	if !maps.Equal(trusted, p.Trusted) &&
		!slices.ContainsFunc(p.Approved, func(v map[string]string) bool { return maps.Equal(v, trusted) }) {
		p.Approved = append(p.Approved, trusted)
	}
}

// The public source file is itself the grant, including for readers outside
// the controller. Journal both outcomes and durably remove it before commit.
// Keep the journal outside the source- namespace scanned by syncGrants.
type sourcePublication struct {
	Branch         *v1.ProjectCheckout `json:"branch,omitempty"`
	Design         string
	Version        int64
	Snapshot       [sha256.Size]byte
	ReceiptBatch   []byte
	Previous, Next *v1.ProjectEnvironment
}

const publicationPrefix = ".pending-"

func (c *Controller) checkObservedSource(ctx context.Context, prior *v1.ProjectEnvironment) error {
	key := sourceKey(prior)
	if err := c.recoverSource(ctx, key); err != nil {
		return err
	}
	current := c.sourceProfile(key)
	if current == nil || !proto.Equal(prior, current.Public) {
		return stale("project policy changed before commit; retry the submission")
	}
	return nil
}

// Another Design may have approved the source since discovery. Resolve any
// interrupted approval and adopt the winner before encoding our snapshot.
// The caller holds sourceMu through publication.
func (c *Controller) reconcileDiscovery(ctx context.Context, s *state) error {
	if prior := s.observedSource; prior != nil {
		if err := c.checkObservedSource(ctx, prior); err != nil {
			return err
		}
	}
	if s.publishProfile == nil || !s.publishProfile.automatic {
		return nil
	}
	key := s.publishProfile.Source
	if err := c.recoverSource(ctx, key); err != nil {
		return err
	}
	var current v1.ProjectEnvironment
	if err := readPrivate(profilePath(c.root, key), &current); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if s.publishProfile.replaces == current.Version && current.Version != "" {
		return nil
	}
	if s.publishProfile.FromCheckout {
		return stale("project policy changed while agreeing this base; retry the submission")
	}
	s.publishProfile = nil
	c.rebind(s, &current)
	return nil
}

func (c *Controller) stageSource(ctx context.Context, s *state, row store.DeliveryRecord, history []byte) error {
	p := s.publishProfile
	if err := c.recoverSource(ctx, p.Source); err != nil {
		return err
	}
	path := profilePath(c.root, p.Source)
	intent := sourcePublication{
		Design: s.id, Version: row.Version, Snapshot: sha256.Sum256(row.Data), Next: p.Public,
	}
	if s.operation != "" {
		digest := sha256.Sum256(history)
		intent.ReceiptBatch = digest[:]
	}
	if err := readPrivate(path, &intent.Previous); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if intent.Previous == nil {
		if err := c.checkFirstApproval(ctx, p.Public); err != nil {
			return err
		}
	}
	if err := persist(profilePath(c.root, publicationPrefix+p.Source), intent); err != nil {
		return err
	}
	if intent.Previous != nil {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("withdraw source: %w", err)
		}
		return syncDirectory(filepath.Dir(path))
	}
	return nil
}

func (c *Controller) finishSource(key string, env *v1.ProjectEnvironment) error {
	path := profilePath(c.root, key)
	if env != nil {
		if c.knownSources != nil {
			c.noteSource(key, env)
		}
		if err := persist(path, env); err != nil {
			return err
		}
	}
	if err := os.Remove(profilePath(c.root, publicationPrefix+key)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("clear source publication: %w", err)
	}
	return syncDirectory(filepath.Dir(path))
}

func (c *Controller) resumeSource(ctx context.Context, key string) error {
	c.sourceMu.Lock()
	defer c.sourceMu.Unlock()
	return c.recoverSource(ctx, key)
}

func (c *Controller) recoverSources(ctx context.Context) {
	defer c.recoverOrigins(ctx)
	files, err := os.ReadDir(filepath.Join(c.root, "profiles"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		c.log.ErrorContext(ctx, "list pending sources", "error", err)
	}
	for _, file := range files {
		if key, ok := strings.CutPrefix(file.Name(), publicationPrefix); ok && strings.HasPrefix(key, "source-") {
			if failure := c.recoverSource(ctx, key); failure != nil {
				c.log.ErrorContext(ctx, "recover source publication", "error", failure)
			}
		}
	}
}

func (c *Controller) recoverSource(ctx context.Context, key string) error {
	var pending sourcePublication
	if err := readPrivate(profilePath(c.root, publicationPrefix+key), &pending); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	committed, err := pending.committed(ctx, c)
	if err != nil {
		return err
	}
	env := pending.Previous
	if committed {
		env = pending.Next
		if b := pending.Branch; b != nil {
			if failure := portable.AdvanceBranch(
				ctx,
				localSource(b.Repository),
				b.Branch,
				b.Tip,
				true,
			); failure != nil {
				return fmt.Errorf("publish shipping branch: %w", failure)
			}
		}
	}
	if failure := c.finishSource(key, env); failure != nil {
		return failure
	}
	c.wakeFleet()
	c.wakeDesign("")
	return nil
}

// Compare the actual snapshot, since a failed transaction leaves its
// version available to another write. Later versions retain owner receipts.
// Automatic discovery has no operation and creates a unique input version.
func (p *sourcePublication) committed(ctx context.Context, c *Controller) (bool, error) {
	if isPlan(p.Design) {
		var plan sessionPlan
		err := readPrivate(filepath.Join(c.planDir(p.Design), planFile), &plan)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return proto.Equal(plan.Environment, p.Next), err
	}
	row, _, err := c.db.Delivery(ctx, p.Design)
	if err != nil {
		return false, fmt.Errorf("read source decision: %w", err)
	}
	if row.Version <= p.Version {
		return row.Version == p.Version && sha256.Sum256(row.Data) == p.Snapshot, nil
	}
	if p.ReceiptBatch != nil {
		batches, failure := c.db.DeliveryHistory(ctx, p.Design, p.Version)
		if failure != nil {
			return false, fmt.Errorf("read source receipt: %w", failure)
		}
		if len(batches) == 0 {
			return false, errors.New("missing source decision history")
		}
		digest := sha256.Sum256(batches[len(batches)-1])
		return bytes.Equal(digest[:], p.ReceiptBatch), nil
	}
	s, err := c.snapshot(ctx, p.Design)
	if err != nil {
		return false, err
	}
	return s.Environment.GetVersion() == p.Next.Version && proto.Equal(s.Environment.GetRecipe(), p.Next.Recipe), nil
}
