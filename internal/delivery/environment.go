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

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holder"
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
	Public   *v1.ProjectEnvironment `json:"public"`
	Values   map[string]string      `json:"values"`
	Files    map[string][]byte      `json:"files"`
	Approved []map[string]string    `json:"approved"`
	Trusted  map[string]string      `json:"trusted"`
	Source   string                 `json:"source"`
	Setup    string                 `json:"setup"`
}

func profilePath(root, version string) string { return filepath.Join(root, "profiles", version) }
func sourceKey(e *v1.ProjectEnvironment) string {
	return fmt.Sprintf(
		"source-%x",
		sha256.Sum256(
			[]byte(
				e.Host+"\x00"+e.Repository+"\x00"+e.Worktree+"\x00"+sourceID(e.Repository)+"\x00"+sourceID(e.Worktree),
			),
		),
	)
}

func (c *Controller) source(ctx context.Context, s *state) *v1.ProjectEnvironment {
	repo := s.agreement().Repository
	common, admin, err := workspace.Source(ctx, repo)
	if err != nil {
		admin = repo
	}
	return &v1.ProjectEnvironment{Host: c.host, Repository: common, Worktree: admin}
}

func (c *Controller) discover(ctx context.Context, s *state) {
	env := c.source(ctx, s)
	repo := s.agreement().Repository
	s.Environment = env
	var saved v1.ProjectEnvironment
	if readPrivate(profilePath(c.root, sourceKey(env)), &saved) == nil {
		s.Environment = &saved
		return
	}
	if workspace.HostProfile(ctx, repo) {
		if c.configure(ctx, s, &v1.ProjectRecipe{Activate: hostTools}, "") == nil {
			return
		}
	}
	for _, name := range []string{"flake.nix", "devenv.nix", ".envrc", "package.json", "Makefile", "justfile", ".orrery.json"} {
		if exists(repo, name) {
			env.Proposal = append(env.Proposal, name)
		}
	}
	env.Proposal = append(env.Proposal, recipeProposal(repo)...)
	env.Proposal = append(env.Proposal, hostTools)
	c.prerequisite(s, "configure environment for "+repo+" with owner control (activate host or approve project inputs)")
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
	env := c.source(ctx, s)
	if env.Repository == "" {
		return invalid("source worktree unavailable")
	}
	repo := s.agreement().Repository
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
	p := profile{Public: env, Values: map[string]string{}, Files: map[string][]byte{}, Source: sourceKey(env)}
	env.Provenance = "source approval"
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

// An earlier Design must not restore a superseded source grant.
func (c *Controller) currentProfile(ctx context.Context, s *state) (*profile, error) {
	key := sourceKey(c.source(ctx, s))
	version := s.Environment.GetVersion()
	var current v1.ProjectEnvironment
	var p profile
	if version == "" || readPrivate(profilePath(c.root, key), &current) != nil || current.Version != version ||
		readPrivate(profilePath(c.root, version), &p) != nil || p.Public.GetVersion() != version ||
		p.Source != key || p.Public.Recipe == nil || !proto.Equal(current.Recipe, s.Environment.Recipe) || !proto.Equal(inputRecipe(p.Public), inputRecipe(&current)) {
		return nil, stale("restore the current source profile or approve the environment explicitly")
	}
	p.Public.Recipe = current.Recipe
	return &p, nil
}

func (c *Controller) saveProfile(s *state, p *profile) error {
	env := p.Public
	var old profile
	if s.Environment.GetVersion() != "" && readPrivate(profilePath(c.root, s.Environment.Version), &old) == nil &&
		equivalentProfile(old, *p) &&
		!proto.Equal(s.Environment.GetRecipe().GetScheduling(), env.Recipe.GetScheduling()) {
		env.Version = old.Public.Version
		env.Status = proto.CloneOf(s.Environment.Status)
		s.Environment = env
		s.publishProfile = p
		return nil
	}
	env.Version = rand.Text()
	c.retainTrust(s, p)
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
	case "flake":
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
	return strings.HasPrefix(name, "ORRERY_") || strings.HasPrefix(name, "GIT_") || strings.HasPrefix(name, "LD_") ||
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
	data, err := privateFile(repo, ".orrery.json")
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
	return prev.Setup == next.Setup && prev.Source == next.Source &&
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
