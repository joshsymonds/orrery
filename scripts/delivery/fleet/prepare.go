package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var (
	pinned       = regexp.MustCompile(`[0-9a-f]{40}`)
	commit       = regexp.MustCompile(`^[0-9a-f]{40}$`)
	colors       = regexp.MustCompile("\x1b\\[[0-9;]*m")
	changedUnits = regexp.MustCompile(`(?m)^(would .*units): (.*)$`)
	closureDiff  = regexp.MustCompile(`(?m)^([^\s:]+): `)
)

// artifact is one built Orrery package.
type artifact struct {
	Path     string `json:"path"`
	Revision string `json:"revision"`
	NarHash  string `json:"narHash"`
}

type packageRequest struct {
	// ConfigRef is the configuration's flake at a full commit. A branch could change between two hosts.
	ConfigRef string `json:"configRef"`
	Revision  string `json:"revision"`
	// Permit is the start limit of the operation that distributes the package. A push must begin before it.
	Permit permit `json:"permit"`
}

type packageAnswer struct {
	verdict

	Package artifact `json:"package"`
	Built   bool     `json:"built"`
	Pushed  bool     `json:"pushed"`
}

func (h *host) evaluate(ctx context.Context, ref, attribute string) (string, error) {
	if !pinned.MatchString(ref) {
		return "", refuse("the configuration %q does not name a full commit", ref)
	}
	return words(ctx, h.Nix, "eval", "--raw", ref+"#"+attribute+".outPath")
}

// hash returns the content hash of a store path here or in the cache, or nothing when it is not there.
func (h *host) hash(ctx context.Context, store, target string) (string, error) {
	args := []string{"path-info", "--json", "--json-format", "1"}
	if store != "" {
		args = append(args, "--store", store)
	}
	out, err := words(ctx, h.Nix, append(args, target)...)
	if err != nil {
		// Nix answers so for a binary cache, and with null for its own store.
		if strings.Contains(err.Error(), "is not valid") {
			return "", nil
		}
		return "", err
	}
	var found map[string]*struct {
		NarHash string `json:"narHash"`
	}
	err = json.Unmarshal([]byte(out), &found)
	if err != nil {
		return "", fmt.Errorf("read the path information of %s: %w", target, err)
	}
	if found[target] == nil {
		return "", nil
	}
	return found[target].NarHash, nil
}

// realize makes a target valid here and protects it from the garbage collector under a name. A store path has no
// recipe, so Nix can only fetch it.
func (h *host) realize(ctx context.Context, name, target string) (string, error) {
	link := h.path("roots", name)
	if err := os.MkdirAll(filepath.Dir(link), private); err != nil {
		return "", fmt.Errorf("make the roots' directory: %w", err)
	}
	return words(ctx, h.Nix, "build", "--out-link", link, "--print-out-paths", target)
}

func revisionOf(pkg string) string {
	data, err := os.ReadFile(filepath.Join(pkg, "share/orrery/commit")) //nolint:gosec // A file of the built package.
	if err != nil {
		return "unreadable"
	}
	return strings.TrimSpace(string(data))
}

// publish builds the package at most once and confirms that the cache holds the same content. Nix identifies equal
// inputs by the path it evaluates, so a second configuration revision with the same package needs no build either.
func (h *host) publish(ctx context.Context, r packageRequest) (any, error) {
	if !commit.MatchString(r.Revision) {
		return nil, refuse("the revision %q is not a full commit", r.Revision)
	}
	target, err := h.evaluate(ctx, r.ConfigRef, h.Package)
	if err != nil {
		return nil, err
	}
	out := packageAnswer{verdict: verdict{Outcome: outcomeReady}, Package: artifact{Path: target, Revision: r.Revision}}
	before, err := h.hash(ctx, "", target)
	if err != nil {
		return nil, err
	}
	built, err := h.realize(ctx, "package-"+filepath.Base(target), r.ConfigRef+"#"+h.Package)
	if err != nil {
		return nil, err
	}
	out.Built = before == ""
	if got := revisionOf(target); built != target || got != r.Revision {
		out.verdict = verdict{outcomeStopped, fmt.Sprintf("%s was built from %s, not %s", built, got, r.Revision)}
		return out, nil
	}
	if out.Package.NarHash, err = h.hash(ctx, "", target); err != nil {
		return nil, err
	}
	cached, err := h.hash(ctx, h.Cache.URL, target)
	if err == nil && cached == "" {
		// The build may have taken long. The permit is read again directly before the push, which must not begin late.
		if refused := r.Permit.check(); refused != nil {
			return nil, refused
		}
		if _, err = words(ctx, h.Cache.Push, target); err == nil {
			out.Pushed = true
			cached, err = h.hash(ctx, h.Cache.URL, target)
		}
	}
	out.verdict = inCache(out.Package, cached, err)
	return out, nil
}

// cached reads whether the cache holds this package. It builds and pushes nothing.
func (h *host) cached(ctx context.Context, pkg artifact) (any, error) {
	if pkg.Path == "" || pkg.NarHash == "" {
		return nil, refuse("name the package by its path and hash")
	}
	held, err := h.hash(ctx, h.Cache.URL, pkg.Path)
	return inCache(pkg, held, err), nil
}

// inCache judges what the cache answered about a package.
func inCache(pkg artifact, cached string, err error) verdict {
	switch {
	case err != nil:
		return verdict{outcomePending, "the cache cannot be read: " + err.Error()}
	case cached == "":
		return verdict{outcomePending, "the cache does not hold " + pkg.Path}
	case cached != pkg.NarHash:
		return verdict{outcomeStopped, fmt.Sprintf("the cache holds %s with %s, not %s", pkg.Path, cached, pkg.NarHash)}
	default:
		return verdict{Outcome: outcomeReady}
	}
}

type prepareRequest struct {
	ConfigRef string   `json:"configRef"`
	Package   artifact `json:"package"`
	// Expect adds names to the host's own list for this Release.
	Expect []string `json:"expect"`
	// Accept is the digest of a diff that somebody decided to accept with its unexpected changes.
	Accept string `json:"accept"`
}

// changes is what a switch would alter on one host.
type changes struct {
	Digest          string   `json:"digest"`
	Packages        []string `json:"packages"`
	Units           []string `json:"units"`
	EquivalentUnits []string `json:"equivalentUnits,omitempty"`
	Unexpected      []string `json:"unexpected"`
	Closures        string   `json:"closures"`
	Activation      string   `json:"activation"`
}

// preparation is the record that a switch refers to by its diff.
type preparation struct {
	verdict

	ConfigRef string   `json:"configRef"`
	Package   artifact `json:"package"`
	Previous  string   `json:"previous"`
	// PreviousPackage is what the services ran, so that a restoration can be verified.
	PreviousPackage string  `json:"previousPackage"`
	Desired         string  `json:"desired"`
	Diff            changes `json:"diff"`
	Reused          bool    `json:"reused"`
}

func (h *host) prepare(ctx context.Context, r prepareRequest) (any, error) {
	key, err := digest([]any{r.ConfigRef, r.Package})
	if err != nil {
		return nil, err
	}
	key = strings.TrimPrefix(key, "sha256:")
	lock, err := claim(h.lockPath("prepared", key))
	if err != nil {
		return nil, err
	}
	if lock == nil {
		return verdict{outcomeRunning, "another preparation of the same system runs"}, nil
	}
	defer lock.Close()
	var known preparation
	found, err := load(h.record("prepared", key), &known)
	if err != nil {
		return nil, err
	}
	now, err := h.observe(ctx)
	if err != nil {
		return nil, err
	}
	if found && known.Outcome == outcomeReady && now.at(known.Previous) && h.holds(ctx, known) {
		known.Reused = true
		return known, nil
	}
	p := preparation{ConfigRef: r.ConfigRef, Package: r.Package, PreviousPackage: now.Package}
	if p.verdict, err = h.distribute(ctx, r, key); err != nil || p.Outcome != outcomeReady {
		return p, err
	}
	if !now.at(now.System) {
		p.verdict = verdict{
			outcomeStopped,
			fmt.Sprintf("%s runs %s, but its profile is %s", h.name, now.System, now.Profile),
		}
		return p, nil
	}
	p.Previous = now.System
	err = h.system(ctx, r, key, &p)
	if err != nil {
		return nil, err
	}
	err = save(h.record("prepared", key), p)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// holds reports whether what an earlier preparation confirmed is still here.
func (h *host) holds(ctx context.Context, p preparation) bool {
	for _, name := range p.Diff.EquivalentUnits {
		if !slices.Contains(h.EquivalentUnits, name) || !h.equivalentUnit(p.Previous, p.Desired, name) {
			return false
		}
	}
	pkg, err := h.hash(ctx, "", p.Package.Path)
	if err != nil || pkg != p.Package.NarHash {
		return false
	}
	system, err := h.hash(ctx, "", p.Desired)
	return err == nil && system != ""
}

// distribute brings the one built package here from the cache. It never builds: a host that would need another
// package stops before its system is realized.
func (h *host) distribute(ctx context.Context, r prepareRequest, key string) (verdict, error) {
	wanted, err := h.evaluate(ctx, r.ConfigRef, h.Package)
	if err != nil {
		return verdict{}, err
	}
	if wanted != r.Package.Path || r.Package.NarHash == "" {
		return verdict{outcomeStopped, fmt.Sprintf("the configuration gives %s the package %s, not %s", h.name, wanted,
			r.Package.Path)}, nil
	}
	local, err := h.hash(ctx, "", wanted)
	if err != nil {
		return verdict{}, err
	}
	if local == "" {
		cached, cacheErr := h.hash(ctx, h.Cache.URL, wanted)
		if v := inCache(r.Package, cached, cacheErr); v.Outcome != outcomeReady {
			return v, nil
		}
	}
	if _, err = h.realize(ctx, key+"-package", wanted); err != nil {
		//nolint:nilerr // An unavailable cache is an answer that the caller waits on.
		return verdict{outcomePending, "the package could not be fetched: " + err.Error()}, nil
	}
	if local, err = h.hash(ctx, "", wanted); err != nil {
		return verdict{}, err
	}
	if got := revisionOf(wanted); local != r.Package.NarHash || got != r.Package.Revision {
		return verdict{outcomeStopped, fmt.Sprintf("%s has %s from %s here, not %s from %s", wanted, local, got,
			r.Package.NarHash, r.Package.Revision)}, nil
	}
	return verdict{Outcome: outcomeReady}, nil
}

// system realizes this host's own closure and compares it with the running one. Nothing is activated.
func (h *host) system(ctx context.Context, r prepareRequest, key string, p *preparation) error {
	if _, err := h.realize(ctx, key+"-previous", p.Previous); err != nil {
		return err
	}
	desired, err := h.realize(ctx, key+"-desired", r.ConfigRef+"#"+h.System)
	if err != nil {
		return err
	}
	p.Desired = desired
	closure, err := words(ctx, h.Nix, "path-info", "--recursive", desired)
	if err != nil {
		return err
	}
	if !slices.Contains(strings.Fields(closure), r.Package.Path) {
		p.verdict = verdict{outcomeStopped, desired + " does not contain " + r.Package.Path}
		return nil
	}
	if p.Previous == desired {
		p.verdict = verdict{outcomeInstalled, "this is already the running system"}
		return nil
	}
	if p.Diff, err = h.compare(ctx, p.Previous, desired, r.Expect); err != nil {
		return err
	}
	if len(p.Diff.Unexpected) > 0 && r.Accept != p.Diff.Digest {
		p.verdict = verdict{outcomeStopped, "the switch would also change " + strings.Join(p.Diff.Unexpected, ", ") +
			". Accept " + p.Diff.Digest + " to go on"}
	}
	return nil
}

func (h *host) compare(ctx context.Context, previous, desired string, expect []string) (changes, error) {
	var c changes
	closures, err := words(ctx, h.Nix, "store", "diff-closures", previous, desired)
	if err != nil {
		return c, err
	}
	dry := do(ctx, call{argv: []string{activation(desired), "dry-activate"}})
	if dry.code != 0 {
		return c, fmt.Errorf("the dry activation exited with %d: %s", dry.code, brief(dry.both()))
	}
	c.Closures, c.Activation = colors.ReplaceAllString(closures, ""), dry.both()
	c.Packages, c.Units = []string{}, []string{}
	for _, match := range closureDiff.FindAllStringSubmatch(c.Closures, -1) {
		c.Packages = append(c.Packages, match[1])
	}
	actions := map[string][]string{}
	for _, match := range changedUnits.FindAllStringSubmatch(c.Activation, -1) {
		for unit := range strings.SplitSeq(match[2], ",") {
			name := strings.TrimSpace(unit)
			c.Units = append(c.Units, name)
			actions[name] = append(actions[name], match[1])
		}
	}
	if c.Digest, err = digest([]any{previous, desired, c.Packages, c.Units}); err != nil {
		return c, err
	}
	expect = slices.Concat(h.Expect, expect)
	c.Unexpected = []string{}
	for _, name := range slices.Concat(c.Packages, c.Units) {
		if !slices.ContainsFunc(expect, func(pattern string) bool {
			ok, matchErr := path.Match(pattern, name)
			return ok && matchErr == nil
		}) && !slices.Contains(c.Unexpected, name) {
			c.Unexpected = append(c.Unexpected, name)
		}
	}
	// Keep the raw units and digest intact. A package of the same name still needs its own acceptance.
	stopStart := []string{"would stop the following units", "would start the following units"}
	c.Unexpected = slices.DeleteFunc(c.Unexpected, func(name string) bool {
		if slices.Contains(h.EquivalentUnits, name) && !slices.Contains(c.Packages, name) &&
			slices.Equal(actions[name], stopStart) && h.equivalentUnit(previous, desired, name) {
			c.EquivalentUnits = append(c.EquivalentUnits, name)
			return true
		}
		return false
	})
	return c, nil
}

func activation(system string) string { return filepath.Join(system, "bin", "switch-to-configuration") }

type exposureRequest struct {
	ConfigRef string   `json:"configRef"`
	Package   artifact `json:"package"`
}

type exposed struct {
	Host    string `json:"host"`
	Would   string `json:"would"`
	Running string `json:"running,omitempty"`
	AtRisk  bool   `json:"atRisk"`
	Detail  string `json:"detail,omitempty"`
}

type exposureAnswer struct {
	verdict

	AtRisk []string  `json:"atRisk"`
	Hosts  []exposed `json:"hosts"`
}

// exposure tells which hosts an ordinary switch from a published configuration would give a stopped package. A host
// that cannot be read is at risk when its configuration says so.
func (h *host) exposure(ctx context.Context, r exposureRequest) (any, error) {
	out := exposureAnswer{verdict: verdict{Outcome: "clear"}, AtRisk: []string{}}
	for _, name := range slices.Sorted(maps.Keys(h.all)) {
		would, err := h.evaluate(ctx, r.ConfigRef, h.all[name].Package)
		if err != nil {
			return nil, err
		}
		e := exposed{Host: name, Would: would}
		var got observed
		err = h.ask(ctx, name, &got, "observe")
		if err != nil {
			e.Detail = err.Error()
		}
		e.Running = got.Now.Package
		if e.AtRisk = would == r.Package.Path && e.Running != would; e.AtRisk {
			out.AtRisk = append(out.AtRisk, name)
			out.verdict = verdict{"at-risk", "an ordinary switch would install " + would + " on " +
				strings.Join(out.AtRisk, ", ")}
		}
		out.Hosts = append(out.Hosts, e)
	}
	return out, nil
}
