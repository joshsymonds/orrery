// Command proofreport is the greeting project's proof reporter. It answers one proofproject/v1 exchange, with the
// request on stdin and the result on stdout. "discover RECIPE" inventories the candidate checkout and selects every
// expected member. "run RECIPE" rediscovers to confirm the checkout is the snapshot the request names, then runs each
// selected member there and reports what it did.
//
// A recipe with a go discovery proves Go tests: a member's selector names its Go test in the recipe's package, and the
// tests the request approves for the member run beside it. A recipe with a claim discovery proves the accepted claims
// the request carries, all under its one member: each claim's capture runs in the recipe's package, but only when it
// is a plain go test, and the claim's named tests are its witnesses. The claims themselves are the manifest's one
// external input.
//
// The checkout may hold overlays orreryd applied before the exchange; each path differing from HEAD is measured as an
// actual overlay. A fulfillment's delivery names the local Change and the others: the contribution of each other Change
// in the same repository is measured as the checkout holds it, and the ordered delivery as a whole. A later release the
// local Change precedes is not in the checkout, so it is checked from Git alone and bound by the ordered delivery.
//
// The reporter answers only under the reviewed command environment, scripts/command-env, which it records among the
// manifest's inputs.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

const (
	// version is the exchange version this reporter speaks.
	version = 1
	// commandEnv is the variable scripts/command-env sets.
	commandEnv = "GREETING_COMMAND_ENV"
	// declarationPath is the reviewed proof declaration, relative to the checkout.
	declarationPath = ".orrery/proofs.toml"
	// claimAuthority is the external input that measures the accepted claims a claim batch receives.
	claimAuthority = "accepted claim authority and witnesses"
)

// The orrery.v1.ProofRecord.Outcome values this reporter writes.
const (
	unavailable = 2
	succeeded   = 4
	failed      = 5
	mixed       = 6
	missing     = 7
	skipped     = 11
)

var (
	goTestName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// goEnd is a Go test's result line in go test -v output, as Orrery's testfacts reads it.
	goEnd = regexp.MustCompile(`^\s*--- (PASS|FAIL|SKIP): (\S+)`)
)

type recipeMember struct {
	ID       string `json:"id"`
	Selector string `json:"selector"`
}

type recipe struct {
	ID        string         `json:"id"`
	Argv      []string       `json:"argv"`
	Directory string         `json:"directory"`
	Members   []recipeMember `json:"members"`
	Discovery []struct {
		Kind string `json:"kind"`
	} `json:"discovery"`
}

// claims reports whether the recipe is a claim batch, whose members prove accepted claims.
func (r recipe) claims() bool { return len(r.Discovery) == 1 && r.Discovery[0].Kind == "claim" }

// claim is the part of a proof.RecipeClaim this reporter reads.
type claim struct {
	Agreement *struct {
		Contract string `json:"contract"`
		Version  int64  `json:"version"`
		Plan     int64  `json:"plan"`
	} `json:"agreement"`
	Requirement string            `json:"requirement"`
	Task        string            `json:"task"`
	Run         string            `json:"run"`
	Phase       string            `json:"phase"`
	Conclusion  string            `json:"conclusion"`
	Argv        []string          `json:"argv"`
	Artifacts   []string          `json:"artifacts"`
	Evidence    []json.RawMessage `json:"evidence"`
	Witnesses   []string          `json:"witnesses"`
	Structured  *struct {
		Tests   []string `json:"tests"`
		Literal string   `json:"literal"`
	} `json:"structured"`
}

// valid reports whether c names its agreement, its Requirement or task run, its phase, what it establishes and a
// command to capture it. The greeting reporter runs only command claims, so a claim carrying evidence instead is
// refused.
func (c claim) valid() error {
	switch a := c.Agreement; {
	case a == nil || a.Contract == "" || a.Version <= 0 || a.Plan <= 0:
		return errors.New("names no agreement")
	case c.Requirement == "" && (c.Task == "" || c.Run == ""):
		return errors.New("names no Requirement or task run")
	case c.Phase == "":
		return errors.New("names no phase")
	case len(c.Witnesses) == 0 && strings.TrimSpace(c.Conclusion) == "":
		return errors.New("names no witness or conclusion")
	case len(c.Argv) == 0 || strings.TrimSpace(c.Argv[0]) == "":
		return errors.New("has no command; the greeting reporter runs only command claims")
	case len(c.Evidence) > 0:
		return errors.New("carries evidence beside its command")
	case slices.ContainsFunc(c.Witnesses, func(w string) bool { return strings.TrimSpace(w) == "" }):
		return errors.New("names an empty witness")
	}
	return nil
}

// deliveryMember is the part of a proof.DeliveryMember this reporter reads.
type deliveryMember struct {
	Change     string `json:"change"`
	Repository string `json:"repository"`
	TargetRef  string `json:"targetRef"`
	Base       string `json:"base"`
	Candidate  string `json:"candidate"`
}

// overlay is orrery.v1.ProofRecord.Overlay as orreryd decodes it.
type overlay struct {
	Path      string `json:"path,omitempty"`
	Operation string `json:"operation,omitempty"`
	Sha256    string `json:"sha256,omitempty"`
	Mode      string `json:"mode,omitempty"`
}

type expected struct {
	Obligation string   `json:"obligation"`
	Member     string   `json:"member"`
	Witness    string   `json:"witness"`
	Packages   []string `json:"packages"`
	Tests      []string `json:"tests"`
}

func (e expected) same(o expected) bool {
	return e.Obligation == o.Obligation && e.Member == o.Member && e.Witness == o.Witness &&
		slices.Equal(e.Tests, o.Tests) && slices.Equal(e.Packages, o.Packages)
}

// input, coverage and manifest are orrery.v1.ProofRecord.Input, Coverage and Manifest as orreryd decodes them.
type input struct {
	Name       string `json:"name,omitempty"`
	Identity   string `json:"identity,omitempty"`
	Sha256     string `json:"sha256,omitempty"`
	State      int32  `json:"state,omitempty"`
	Provenance string `json:"provenance,omitempty"`
}

type coverage struct {
	Kind    string   `json:"kind,omitempty"`
	Basis   string   `json:"basis,omitempty"`
	Members []string `json:"members,omitempty"`
	Gaps    []string `json:"gaps,omitempty"`
}

type manifest struct {
	Recipe            string     `json:"recipe,omitempty"`
	Argv              []string   `json:"argv,omitempty"`
	Directory         string     `json:"directory,omitempty"`
	Tree              string     `json:"tree,omitempty"`
	SelectionBases    []*input   `json:"selection_bases,omitempty"`
	Dependencies      []*input   `json:"dependencies,omitempty"`
	Toolchain         []*input   `json:"toolchain,omitempty"`
	Config            []*input   `json:"config,omitempty"`
	External          []*input   `json:"external,omitempty"`
	Environment       []*input   `json:"environment,omitempty"`
	RequestedOverlays []*overlay `json:"requested_overlays,omitempty"`
	ActualOverlays    []*overlay `json:"actual_overlays,omitempty"`
	Coverage          *coverage  `json:"coverage,omitempty"`
	DeclarationSha256 string     `json:"declaration_sha256,omitempty"`
	Digest            string     `json:"digest,omitempty"`
	Sources           []*input   `json:"sources,omitempty"`
}

// requested is what the reporter reads of the request's manifest.
type requested struct {
	Recipe            string     `json:"recipe"`
	Argv              []string   `json:"argv"`
	Directory         string     `json:"directory"`
	Coverage          *coverage  `json:"coverage"`
	DeclarationSha256 string     `json:"declaration_sha256"`
	Digest            string     `json:"digest"`
	RequestedOverlays []*overlay `json:"requested_overlays"`
}

// output, member and observation are orrery.v1.ProofRecord.Output, Member and Observation as orreryd decodes them.
type output struct {
	Run       string `json:"run,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Name      string `json:"name,omitempty"`
	Sha256    string `json:"sha256,omitempty"`
	Size      *int64 `json:"size,omitempty"`
	MediaType string `json:"media_type,omitempty"`
	Integrity int32  `json:"integrity,omitempty"`
}

type member struct {
	Name    string    `json:"name,omitempty"`
	State   int32     `json:"state,omitempty"`
	Witness string    `json:"witness,omitempty"`
	Outputs []*output `json:"outputs,omitempty"`
	Reason  string    `json:"reason,omitempty"`
}

type observation struct {
	AttemptID  string    `json:"attempt_id,omitempty"`
	ManifestID string    `json:"manifest_id,omitempty"`
	ExitCode   *int32    `json:"exit_code,omitempty"`
	Integrity  int32     `json:"integrity,omitempty"`
	Members    []*member `json:"members,omitempty"`
	Outputs    []*output `json:"outputs,omitempty"`
	Coverage   *coverage `json:"coverage,omitempty"`
}

type request struct {
	Version uint32 `json:"version"`
	Pin     struct {
		Repository string `json:"repository"`
		Effective  struct {
			Recipes []recipe `json:"recipes"`
		} `json:"effective"`
	} `json:"pin"`
	DeclarationSHA256 string            `json:"declarationSha256"`
	Root              string            `json:"root"`
	Artifacts         string            `json:"artifacts"`
	Base              string            `json:"base"`
	Candidate         string            `json:"candidate"`
	Phase             string            `json:"phase"`
	Expected          json.RawMessage   `json:"expected"`
	Claims            []json.RawMessage `json:"claims"`
	Delivery          []json.RawMessage `json:"delivery"`
	LocalChange       string            `json:"localChange"`
	Manifest          json.RawMessage   `json:"manifest"`
	Recheck           []expected        `json:"recheck"`
	AttemptID         string            `json:"attemptId"`

	recipe    recipe
	expected  []expected
	requested requested
	claims    []claim
	delivery  []deliveryMember
}

type result struct {
	Version           uint32          `json:"version"`
	DeclarationSHA256 string          `json:"declarationSha256"`
	Phase             string          `json:"phase"`
	Expected          json.RawMessage `json:"expected"`
	Manifest          json.RawMessage `json:"manifest"`
	Observation       *observation    `json:"observation"`
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := answer(ctx, os.Args[1:], os.Stdin, os.Stdout)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "proofreport:", err)
		os.Exit(1)
	}
}

func answer(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) != 2 || args[0] != "discover" && args[0] != "run" {
		return errors.New("usage: proofreport discover|run RECIPE")
	}
	if os.Getenv(commandEnv) == "" {
		return fmt.Errorf("%s is unset: run under the reviewed command environment, scripts/command-env", commandEnv)
	}
	req, err := readRequest(in)
	if err != nil {
		return err
	}
	if err = req.check(args[0], args[1]); err != nil {
		return err
	}
	res := result{Version: version, DeclarationSHA256: req.DeclarationSHA256, Phase: req.Phase, Expected: req.Expected}
	if args[0] == "discover" {
		var m *manifest
		if m, err = discover(ctx, req, req.expected); err != nil {
			return err
		}
		if res.Manifest, err = json.Marshal(m); err != nil {
			return fmt.Errorf("encode manifest: %w", err)
		}
	} else {
		res.Manifest = req.Manifest
		if res.Observation, err = execute(ctx, req); err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return fmt.Errorf("interrupted: %w", err)
	}
	if err = json.NewEncoder(out).Encode(res); err != nil {
		return fmt.Errorf("write result: %w", err)
	}
	return nil
}

func readRequest(in io.Reader) (*request, error) {
	dec := json.NewDecoder(in)
	req := new(request)
	if err := dec.Decode(req); err != nil {
		return nil, fmt.Errorf("request: %w", err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("request: data after its value")
	}
	if err := json.Unmarshal(req.Expected, &req.expected); err != nil {
		return nil, fmt.Errorf("request expected: %w", err)
	}
	if err := json.Unmarshal(req.Manifest, &req.requested); err != nil {
		return nil, fmt.Errorf("request manifest: %w", err)
	}
	req.claims = make([]claim, len(req.Claims))
	for i, raw := range req.Claims {
		if err := json.Unmarshal(raw, &req.claims[i]); err != nil {
			return nil, fmt.Errorf("request claim %d: %w", i, err)
		}
	}
	req.delivery = make([]deliveryMember, len(req.Delivery))
	for i, raw := range req.Delivery {
		if err := json.Unmarshal(raw, &req.delivery[i]); err != nil {
			return nil, fmt.Errorf("request delivery member %d: %w", i, err)
		}
	}
	return req, nil
}

// check refuses a request this reporter cannot answer faithfully and binds it to the reviewed recipe id.
func (req *request) check(action, id string) error {
	if req.Version != version {
		return fmt.Errorf("exchange version %d, want %d", req.Version, version)
	}
	if !filepath.IsAbs(req.Root) || !filepath.IsAbs(req.Artifacts) || req.Base == "" || req.Candidate == "" ||
		req.Phase == "" {
		return errors.New("the request names no checkout, artifacts directory, base, candidate or phase")
	}
	i := slices.IndexFunc(req.Pin.Effective.Recipes, func(r recipe) bool { return r.ID == id })
	if i < 0 {
		return fmt.Errorf("the reviewed declaration has no recipe %q", id)
	}
	req.recipe = req.Pin.Effective.Recipes[i]
	if req.recipe.claims() != (len(req.claims) > 0) {
		return fmt.Errorf("recipe %s: accepted claims go to a claim recipe, and every claim recipe takes some", id)
	}
	m := req.requested
	if m.Recipe != id || !slices.Equal(m.Argv, req.recipe.Argv) || m.Directory != req.recipe.Directory ||
		m.DeclarationSha256 != req.DeclarationSHA256 || m.Coverage == nil || m.Coverage.Basis != req.Base ||
		m.Coverage.Kind != req.Phase {
		return errors.New("the requested manifest does not name the reviewed recipe, declaration, base and phase")
	}
	if slices.Contains(m.RequestedOverlays, nil) {
		return errors.New("the requested manifest names an empty overlay")
	}
	if len(req.expected) == 0 {
		return errors.New("the request expects no member")
	}
	if req.recipe.claims() && len(req.expected) != 1 {
		return fmt.Errorf("recipe %s reports every claim under one member, and the request expects %d", id,
			len(req.expected))
	}
	for _, item := range slices.Concat(req.expected, req.Recheck) {
		if _, err := req.tests(item); err != nil {
			return err
		}
	}
	for i, c := range req.claims {
		if err := c.valid(); err != nil {
			return fmt.Errorf("accepted claim %d %w", i, err)
		}
	}
	for _, d := range req.delivery {
		if len(req.claims) > 0 && d.Repository != req.Pin.Repository {
			return fmt.Errorf("delivery member %s is in another repository, which a claim's capture here cannot read",
				d.Change)
		}
	}
	if action == "run" && req.AttemptID == "" {
		return errors.New("the run names no attempt")
	}
	return nil
}

// tests returns the Go tests that witness item: its member's selector, then each other test the request approves. A
// claim recipe's member is witnessed by the claims, so it names no Go test.
func (req *request) tests(item expected) ([]string, error) {
	i := slices.IndexFunc(req.recipe.Members, func(m recipeMember) bool { return m.ID == item.Member })
	if i < 0 {
		return nil, fmt.Errorf("recipe %s has no member %q", req.recipe.ID, item.Member)
	}
	if req.recipe.claims() {
		return nil, nil
	}
	tests := []string{req.recipe.Members[i].Selector}
	for _, name := range item.Tests {
		if !slices.Contains(tests, name) {
			tests = append(tests, name)
		}
	}
	for _, name := range tests {
		if !goTestName.MatchString(name) {
			return nil, fmt.Errorf("member %s: %q is not a Go test name", item.Member, name)
		}
	}
	return tests, nil
}

// discover inventories the checkout at req.Root and covers each item's member, in order.
func discover(ctx context.Context, req *request, items []expected) (*manifest, error) {
	root := req.Root
	m := &manifest{
		Recipe:            req.recipe.ID,
		Argv:              req.recipe.Argv,
		Directory:         req.recipe.Directory,
		DeclarationSha256: req.DeclarationSHA256,
		Coverage:          &coverage{Kind: req.Phase, Basis: req.Base},
		RequestedOverlays: req.requested.RequestedOverlays,
	}
	for _, item := range items {
		m.Coverage.Members = append(m.Coverage.Members, item.Member)
	}
	var gaps []string
	commits := map[string]string{}
	for _, rev := range [][2]string{{"base", req.Base}, {"candidate", req.Candidate}, {"HEAD", "HEAD"}} {
		in, err := measured(ctx, root, rev[0], "git", "rev-parse", "--verify", "--end-of-options", rev[1]+"^{commit}")
		if err != nil {
			return nil, err
		}
		commits[rev[0]] = in.Identity
		m.SelectionBases = append(m.SelectionBases, in)
	}
	if commits["HEAD"] != commits["candidate"] {
		gaps = append(gaps, "candidate does not resolve to checkout HEAD")
	}
	tree, err := text(ctx, root, "git", "rev-parse", "--verify", "HEAD^{tree}")
	if err != nil {
		return nil, err
	}
	m.Tree = tree
	if gaps, err = overlays(ctx, root, m, gaps); err != nil {
		return nil, err
	}
	if gaps, err = sources(ctx, req, m, gaps); err != nil {
		return nil, err
	}
	if err = deliverySources(ctx, req, m); err != nil {
		return nil, err
	}
	if err = runtimeInputs(ctx, req, m); err != nil {
		return nil, err
	}
	m.Config = append(m.Config, record("runtime-input-check/v1", "required", "verified before execution"))
	slices.Sort(gaps)
	m.Coverage.Gaps = slices.Compact(gaps)
	m.Digest = digestOf(m)
	return m, nil
}

// paths returns the NUL-separated paths argv prints in dir, sorted and without repeats.
func paths(ctx context.Context, dir string, argv ...string) ([]string, error) {
	listing, err := run(ctx, dir, argv...)
	if err != nil {
		return nil, err
	}
	var names []string
	for name := range strings.SplitSeq(string(listing), "\x00") {
		if name != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// overlays records each path where the checkout differs from its HEAD, staged or not, as an actual overlay, and
// returns gaps with any difference from the requested overlays added. An untracked file is an overlay too.
func overlays(ctx context.Context, root string, m *manifest, gaps []string) ([]string, error) {
	changed, err := paths(ctx, root,
		"git", "diff", "--no-ext-diff", "--no-renames", "--name-only", "-z", "HEAD", "--", ".")
	if err != nil {
		return nil, err
	}
	untracked, err := paths(ctx, root, "git", "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	names := slices.Concat(changed, untracked)
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		info, statErr := os.Lstat(filepath.Join(root, filepath.FromSlash(name)))
		switch {
		case errors.Is(statErr, fs.ErrNotExist):
			m.ActualOverlays = append(m.ActualOverlays, &overlay{Path: name, Operation: "delete"})
			continue
		case statErr != nil:
			return nil, fmt.Errorf("overlay %s: %w", name, statErr)
		case !info.Mode().IsRegular():
			return nil, fmt.Errorf("overlay %s is not a regular file", name)
		}
		data, readErr := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if readErr != nil {
			return nil, fmt.Errorf("overlay %s: %w", name, readErr)
		}
		m.ActualOverlays = append(m.ActualOverlays,
			&overlay{Path: name, Operation: "write", Sha256: hash(data), Mode: info.Mode().String()})
	}
	if !slices.EqualFunc(m.RequestedOverlays, m.ActualOverlays, func(a, b *overlay) bool { return *a == *b }) {
		gaps = append(gaps, "requested overlay differs from checkout")
	}
	return gaps, nil
}

// sources records every tracked or untracked file of the checkout, with go.mod among the dependencies and the Orrery
// configuration among the config, and returns gaps with any difference from the reviewed declaration added. A
// tracked file the checkout deleted is recorded as missing.
func sources(ctx context.Context, req *request, m *manifest, gaps []string) ([]string, error) {
	names, err := paths(ctx, req.Root, "git", "ls-files", "--cached", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	declared := false
	for _, name := range names {
		path := filepath.Join(req.Root, filepath.FromSlash(name))
		info, statErr := os.Lstat(path)
		if errors.Is(statErr, fs.ErrNotExist) {
			m.Sources = append(m.Sources,
				&input{Name: name, Identity: "deleted", State: missing, Provenance: "checkout lstat"})
			continue
		}
		if statErr != nil {
			return nil, fmt.Errorf("source %s: %w", name, statErr)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("source %s is not a regular file", name)
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil, fmt.Errorf("source %s: %w", name, readErr)
		}
		sum := hash(data)
		in := &input{
			Name:       name,
			Identity:   info.Mode().String() + " " + sum,
			Sha256:     sum,
			State:      succeeded,
			Provenance: "checkout bytes",
		}
		m.Sources = append(m.Sources, in)
		switch {
		case name == "go.mod":
			m.Dependencies = append(m.Dependencies, in)
		case strings.HasPrefix(name, ".orrery/"):
			m.Config = append(m.Config, in)
		}
		if name == declarationPath {
			declared = true
			if sum != req.DeclarationSHA256 {
				gaps = append(gaps, "candidate declaration differs from reviewed pin")
			}
		}
	}
	if !declared {
		gaps = append(gaps, "candidate declaration missing")
	}
	index, err := run(ctx, req.Root, "git", "ls-files", "--stage", "-z")
	if err != nil {
		return nil, err
	}
	m.Dependencies = append(m.Dependencies, record("index", hash(index), "git ls-files --stage -z"))
	return gaps, nil
}

// runtimeInputs records the toolchain, the environment and the external inventory: the accepted claims exactly as
// sent, or none.
func runtimeInputs(ctx context.Context, req *request, m *manifest) error {
	root := req.Root
	for _, argv := range [][]string{{"go", "version"}, {"git", "version"}} {
		in, err := measured(ctx, root, argv[0], argv...)
		if err != nil {
			return err
		}
		m.Toolchain = append(m.Toolchain, in)
	}
	settings := []string{
		"go", "env", "-json", "GOOS", "GOARCH", "GOFLAGS", "CGO_ENABLED", "GOVERSION", "GOTOOLCHAIN", "GOWORK",
	}
	effective, err := run(ctx, root, settings...)
	if err != nil {
		return err
	}
	m.Environment = append(
		m.Environment,
		record(commandEnv, os.Getenv(commandEnv), "reviewed command environment"),
		record("effective Go settings", hash(effective), strings.Join(settings, " ")),
	)
	if len(req.Claims) == 0 {
		m.External = append(m.External, record("external inventory", "none", "the recipe reads only its checkout"))
		return nil
	}
	data, err := json.Marshal(req.Claims)
	if err != nil {
		return fmt.Errorf("encode accepted claims: %w", err)
	}
	m.External = append(m.External, record(claimAuthority, hash(data), "caller claims (JSON SHA256)"))
	return nil
}

// deliverySources measures a fulfillment's delivery. The local Change must be the one whose candidate this is, every
// other Change in the same repository contributes a source measured as the checkout holds it, unless it is a later
// release the local Change precedes, and a Change in another repository contributes nothing to this checkout. A Change
// name shares the source namespace with checkout paths and is never read as one. The ordered delivery itself is a
// config input, and it alone binds a later release.
func deliverySources(ctx context.Context, req *request, m *manifest) error {
	if len(req.delivery) == 0 {
		return nil
	}
	at := slices.IndexFunc(req.delivery, func(d deliveryMember) bool { return d.Change == req.LocalChange })
	if at < 0 {
		return fmt.Errorf("the delivery has no local Change %q", req.LocalChange)
	}
	seen := map[string]bool{}
	for _, in := range m.Sources {
		seen[in.Name] = true
	}
	for i, d := range req.delivery {
		if d.Change == "" || seen[d.Change] {
			return fmt.Errorf("delivery member %d: Change %q is empty or repeats a source or another Change",
				i, d.Change)
		}
		seen[d.Change] = true
		switch {
		case i == at:
			if d.Repository != req.Pin.Repository || d.Candidate != req.Candidate {
				return fmt.Errorf("local Change %s is not this repository's candidate %s", d.Change, req.Candidate)
			}
		case d.Repository == req.Pin.Repository:
			in, err := contribution(ctx, req, i, d, req.delivery[at])
			if err != nil {
				return fmt.Errorf("delivery member %s: %w", d.Change, err)
			}
			if in != nil {
				m.Sources = append(m.Sources, in)
			}
		}
	}
	data, err := json.Marshal(req.Delivery)
	if err != nil {
		return fmt.Errorf("encode ordered delivery: %w", err)
	}
	m.Config = append(m.Config, record("ordered delivery", hash(data), "activation delivery vector"))
	return nil
}

// treeEntry is a file of a commit: its Git mode and blob. The zero entry is a file the commit lacks.
type treeEntry struct{ mode, object string }

// treeOf lists every file of commit rev in repo, which must name it by its full id.
func treeOf(ctx context.Context, repo, rev string) (map[string]treeEntry, error) {
	resolved, err := text(ctx, repo, "git", "--no-replace-objects", "rev-parse", "--verify", "--end-of-options",
		rev+"^{commit}")
	if err != nil {
		return nil, err
	}
	if rev == "" || resolved != rev {
		return nil, fmt.Errorf("commit %q is not a full commit id in %s", rev, repo)
	}
	listing, err := run(ctx, repo, "git", "--no-replace-objects", "ls-tree", "-r", "-z", "--full-tree", rev)
	if err != nil {
		return nil, err
	}
	files := map[string]treeEntry{}
	for entry := range strings.SplitSeq(string(listing), "\x00") {
		if entry == "" {
			continue
		}
		meta, name, _ := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if len(fields) != 3 || fields[1] != "blob" || !fs.ValidPath(name) {
			return nil, fmt.Errorf("commit %s holds %q, which is not a file", rev, entry)
		}
		files[name] = treeEntry{mode: fields[0], object: fields[2]}
	}
	return files, nil
}

// delta returns each file of to that differs from from, with the zero entry for a file to lacks.
func delta(from, to map[string]treeEntry) map[string]treeEntry {
	changed := map[string]treeEntry{}
	for name, file := range to {
		if from[name] != file {
			changed[name] = file
		}
	}
	for name := range from {
		if _, kept := to[name]; !kept {
			changed[name] = treeEntry{}
		}
	}
	return changed
}

// descends reports whether Git shows commit later strictly descends from commit earlier in repo. Both are full commit
// ids; any Git failure other than a plain "not an ancestor" is an error.
func descends(ctx context.Context, repo, earlier, later string) (bool, error) {
	if earlier == later {
		return false, nil
	}
	_, err := run(ctx, repo, "git", "--no-replace-objects", "merge-base", "--is-ancestor", earlier, later)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

// contribution measures what Change d, delivery member i, changed from its base: each such path with its Git mode and
// the SHA-256 of its bytes, one line each in path order, which this checkout and its candidate must both hold. When Git
// shows d's candidate strictly descends from this candidate, d is a later release the checkout cannot hold: it must
// share the local target and change something from both its base and this candidate, only by regular files or
// deletions, which Git trees alone show. It then contributes no input; the ordered delivery binds it.
func contribution(
	ctx context.Context,
	req *request,
	i int,
	d deliveryMember,
	release deliveryMember,
) (*input, error) {
	if !filepath.IsAbs(d.Repository) || filepath.Clean(d.Repository) != d.Repository {
		return nil, fmt.Errorf("repository %q is not a clean absolute path", d.Repository)
	}
	files, err := treeOf(ctx, d.Repository, d.Candidate)
	if err != nil {
		return nil, err
	}
	base, err := treeOf(ctx, d.Repository, d.Base)
	if err != nil {
		return nil, err
	}
	receiving, err := treeOf(ctx, d.Repository, req.Candidate)
	if err != nil {
		return nil, err
	}
	// Plan order does not establish ancestry.
	later, err := descends(ctx, d.Repository, req.Candidate, d.Candidate)
	if err != nil {
		return nil, err
	}
	changes := delta(base, files)
	if len(changes) == 0 {
		return nil, errors.New("it changes nothing from its base")
	}
	if later {
		if d.TargetRef == "" || d.TargetRef != release.TargetRef {
			return nil, fmt.Errorf("it targets %q, not %q, which release %s targets", d.TargetRef,
				release.TargetRef, release.Change)
		}
		onward := delta(receiving, files)
		if len(onward) == 0 {
			return nil, fmt.Errorf("it changes nothing from release %s", release.Change)
		}
		for _, changed := range []map[string]treeEntry{changes, onward} {
			for _, name := range slices.Sorted(maps.Keys(changed)) {
				if err = supported(name, changed[name].mode); err != nil {
					return nil, err
				}
			}
		}
		return nil, nil
	}
	sum := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(changes)) {
		file := changes[name]
		if file != receiving[name] {
			return nil, fmt.Errorf("candidate %s does not hold its %s", req.Candidate, name)
		}
		var data []byte
		if file.object != "" {
			data, err = run(ctx, d.Repository, "git", "--no-replace-objects", "cat-file", "blob", file.object)
			if err != nil {
				return nil, err
			}
		}
		if err = held(req.Root, name, file.mode, data); err != nil {
			return nil, err
		}
		fmt.Fprintf(sum, "%q %s %s\n", name, file.mode, hash(data))
	}
	in := record(d.Change, d.Candidate, fmt.Sprintf("delivery[%d] %s Git blobs and checkout bytes", i, d.Repository))
	in.Sha256 = fmt.Sprintf("%x", sum.Sum(nil))
	return in, nil
}

// supported refuses a contribution entry that is neither a deletion, with an empty mode, nor a regular file.
func supported(name, mode string) error {
	if mode != "" && mode != "100644" && mode != "100755" {
		return fmt.Errorf("contribution %s has Git mode %s, which is not a regular file", name, mode)
	}
	return nil
}

// held checks that the checkout at root holds name as a contribution left it: absent for an empty mode, and otherwise
// a regular file with data and an executable bit exactly when the mode is 100755.
func held(root, name, mode string, data []byte) error {
	if err := supported(name, mode); err != nil {
		return err
	}
	path := filepath.Join(root, filepath.FromSlash(name))
	info, err := os.Lstat(path)
	if mode == "" {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("the checkout holds %s, which the contribution deletes", name)
	}
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("the checkout does not hold contribution %s as a regular file: %v", name, err)
	}
	actual, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("contribution %s: %w", name, err)
	}
	if !bytes.Equal(actual, data) || (info.Mode()&0o111 != 0) != (mode == "100755") {
		return fmt.Errorf("the checkout's %s differs from the contribution", name)
	}
	return nil
}

// execute confirms the checkout is the requested snapshot and runs every expected member there.
func execute(ctx context.Context, req *request) (*observation, error) {
	recheck := req.Recheck
	if len(recheck) == 0 {
		recheck = req.expected
	}
	current, err := discover(ctx, req, recheck)
	if err != nil {
		return nil, err
	}
	if current.Digest != req.requested.Digest {
		return nil, fmt.Errorf(
			"the checkout is not the snapshot the request names: manifest %s, measured %s",
			req.requested.Digest, current.Digest,
		)
	}
	for _, item := range req.expected {
		if !slices.ContainsFunc(recheck, item.same) {
			return nil, fmt.Errorf("member %s was not part of the discovery the request names", item.Member)
		}
	}
	obs := &observation{
		AttemptID:  req.AttemptID,
		ManifestID: req.requested.Digest,
		Coverage:   &coverage{Kind: req.Phase, Basis: req.Base, Gaps: slices.Clone(req.requested.Coverage.Gaps)},
	}
	b := &batch{dir: req.Artifacts, attempt: req.AttemptID, obs: obs}
	if req.recipe.claims() {
		if err = b.claims(ctx, req); err != nil {
			return nil, err
		}
		return b.obs, nil
	}
	for _, item := range req.expected {
		if err = b.test(ctx, req, item); err != nil {
			return nil, err
		}
	}
	return b.obs, nil
}

type batch struct {
	dir, attempt string
	obs          *observation
	serial       int
}

// test runs item's Go tests in the recipe's package and adds the member it measured.
func (b *batch) test(ctx context.Context, req *request, item expected) error {
	tests, err := req.tests(item)
	if err != nil {
		return err
	}
	m := &member{Name: item.Member, Witness: item.Witness}
	argv := []string{"go", "test", "-count=1", "-json", "-run", "^(" + strings.Join(tests, "|") + ")$", "."}
	stdout, exit, err := b.command(ctx, req, m, argv, "application/x-ndjson", "")
	if err != nil {
		return err
	}
	m.State, m.Reason = verdict(exit, tests, stdout)
	b.add(m, exit)
	return nil
}

// claims evaluates every accepted claim against its command output. A single batch fixes the
// checkout, environment, overlays and directory. Only byte-identical argv in the same phase without requested files
// share an execution. Distinct receipts of one Task keep independent samples. Each claim retains its own identity, witnesses and reason. The batch exit is the first
// non-zero exit of a capture, and none when a capture did not exit or was refused.
func (b *batch) claims(ctx context.Context, req *request) error {
	item := req.expected[0]
	m := &member{Name: item.Member, Witness: item.Witness}
	exit := new(int32)
	reasons := make([]string, len(req.claims))
	measured := make(map[string][]*capture)
	for i := range req.claims {
		state, reason, code, err := b.claim(ctx, req, m, i, measured)
		if err != nil {
			return err
		}
		m.State, reasons[i] = combine(m.State, state), reason
		switch {
		case code == nil:
			exit = nil
		case exit != nil && *exit == 0:
			exit = code
		}
	}
	m.Reason = strings.Join(reasons, "\n")
	b.add(m, exit)
	return nil
}

type capture struct {
	runs   map[string]string
	report string
	code   *int32
}

// claim runs accepted claim i's capture in the recipe's package, saving the claim and what the capture did to m, and
// returns the claim's state, its reason and the capture's exit. A capture that is not a trusted go test does not run.
func (b *batch) claim(
	ctx context.Context,
	req *request,
	m *member,
	i int,
	measured map[string][]*capture,
) (int32, string, *int32, error) {
	c := req.claims[i]
	if err := b.save(m, "claim", "application/json", req.Claims[i]); err != nil {
		return 0, "", nil, err
	}
	state, detail := int32(unavailable), ""
	var exit *int32
	if problem := untrusted(c.Argv); problem != "" {
		detail = fmt.Sprintf("capture %q refused: %s; this reporter runs only go test of the recipe's package", c.Argv,
			problem)
	} else if len(c.Artifacts) > 0 {
		var err error
		state, detail, exit, err = b.captureFiles(ctx, req, m, i, c)
		if err != nil {
			return 0, "", nil, err
		}
	} else {
		// An argument to exec cannot contain NUL.
		key := c.Phase + "\x00" + strings.Join(c.Argv, "\x00")
		var result *capture
		for _, sample := range measured[key] {
			if run, used := sample.runs[c.Task]; !used || run == c.Run {
				result = sample
				break
			}
		}
		if result == nil {
			stdout, code, err := b.command(ctx, req, m, c.Argv, "text/plain", "")
			if err != nil {
				return 0, "", nil, err
			}
			result = &capture{report: string(stdout), code: code, runs: map[string]string{}}
			measured[key] = append(measured[key], result)
		}
		result.runs[c.Task] = c.Run
		exit = result.code
		state, detail = c.verdict(exit, result.report)
	}
	who := c.Requirement
	if who == "" {
		who = "task " + c.Task + " run " + c.Run
	}
	a := c.Agreement
	reason := fmt.Sprintf("%s v%d plan %d %s %s: %s", a.Contract, a.Version, a.Plan, who, c.Phase, detail)
	return state, reason, exit, nil
}

// Named measurements always get a fresh directory and a distinct execution,
// even beside an ordinary witness with exactly the same command.
func (b *batch) captureFiles(
	ctx context.Context,
	req *request,
	m *member,
	index int,
	c claim,
) (int32, string, *int32, error) {
	rel := fmt.Sprintf("claims/%d", index)
	dir := filepath.Join(b.dir, rel)
	if err := os.MkdirAll(filepath.Join(b.dir, "claims"), 0700); err != nil {
		return 0, "", nil, err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return 0, "", nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, "", nil, err
	}
	defer root.Close()
	stdout, code, err := b.command(ctx, req, m, c.Argv, "text/plain", dir)
	if err != nil {
		return 0, "", nil, err
	}
	state, detail := c.verdict(code, string(stdout))
	for _, path := range c.Artifacts {
		out, err := measureFile(root, path)
		if err != nil {
			if state == succeeded {
				state = missing
			}
			detail += fmt.Sprintf("; missing %s: %v", path, err)
			continue
		}
		out.Run, out.Name = b.attempt, rel+"/"+path
		m.Outputs = append(m.Outputs, out)
		b.obs.Outputs = append(b.obs.Outputs, out)
	}
	return state, detail, code, nil
}

func measureFile(root *os.Root, path string) (*output, error) {
	if !fs.ValidPath(path) {
		return nil, fs.ErrInvalid
	}
	before, err := root.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("stat: %w", err)
	}
	stat, ok := before.Sys().(*syscall.Stat_t)
	if !before.Mode().IsRegular() || !ok || stat.Nlink != 1 {
		return nil, fmt.Errorf("expected a regular file with one link")
	}
	f, err := root.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return nil, fmt.Errorf("file replaced")
	}
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil || size != before.Size() {
		return nil, fmt.Errorf("incomplete output")
	}
	return &output{Kind: "artifact", Size: &size, Sha256: fmt.Sprintf("%x", h.Sum(nil)), Integrity: succeeded}, nil
}

// untrusted explains why argv is not a capture this reporter runs, or returns "" for a plain go test of the recipe's
// package: verbose, uncached and selecting tests by pattern, with no flag that hands go test another program or
// package.
func untrusted(argv []string) string {
	if slices.ContainsFunc(argv, func(a string) bool { return strings.IndexByte(a, 0) >= 0 }) {
		return "invalid argument"
	}
	if len(argv) > 0 && argv[0] == "/usr/bin/env" {
		argv = argv[1:]
	}
	if len(argv) < 2 || argv[0] != "go" || argv[1] != "test" {
		return "it is not go test"
	}
	for i := 2; i < len(argv); i++ {
		switch arg := argv[i]; {
		case arg == "-v" || arg == "-count=1" || arg == "." || strings.HasPrefix(arg, "-run="):
		case arg == "-run" && i+1 < len(argv):
			i++
		default:
			return fmt.Sprintf("go test is given %q", arg)
		}
	}
	return ""
}

// verdict judges a claim by its capture's go test -v report. It succeeded only when the capture exited 0, each named
// witness passed and, outside the red phase, its structured tests each passed exactly once with its literal shown.
func (c claim) verdict(exit *int32, report string) (int32, string) {
	if exit == nil {
		return unavailable, "go test did not exit"
	}
	state := int32(succeeded)
	var problems []string
	problem := func(s int32, text string) {
		if state == succeeded {
			state = s
		}
		problems = append(problems, text)
	}
	if *exit != 0 {
		problem(failed, fmt.Sprintf("go test exited %d", *exit))
	}
	ended := results(report)
	for _, name := range c.Witnesses {
		switch r := ended[name]; {
		case slices.Contains(r, "SKIP"):
			problem(skipped, name+" skipped")
		case slices.Contains(r, "FAIL"):
			problem(failed, name+" failed")
		case !slices.Contains(r, "PASS"):
			problem(missing, name+" did not run")
		}
	}
	if s := c.Structured; s != nil && c.Phase != "red" {
		for _, name := range s.Tests {
			if !slices.Equal(ended[name], []string{"PASS"}) {
				problem(missing, "structured test "+name+" did not pass exactly once")
			}
		}
		if s.Literal != "" && !shows(report, s.Literal) {
			problem(missing, "structured literal "+s.Literal+" not shown")
		}
	}
	if len(problems) > 0 {
		return state, strings.Join(problems, "; ")
	}
	if len(c.Witnesses) == 0 {
		return succeeded, "go test exited 0"
	}
	return succeeded, strings.Join(c.Witnesses, ", ") + " passed"
}

// results maps each Go test a go test -v report ends to its results, in order.
func results(report string) map[string][]string {
	ended := map[string][]string{}
	for line := range strings.Lines(report) {
		if m := goEnd.FindStringSubmatch(line); m != nil {
			ended[m[2]] = append(ended[m[2]], m[1])
		}
	}
	return ended
}

// shows reports whether report prints literal, a name=value pair, as a word of its own.
func shows(report, literal string) bool {
	name, value, ok := strings.Cut(literal, "=")
	return ok && name != "" && value != "" && slices.Contains(strings.Fields(report), literal)
}

func combine(a, b int32) int32 {
	if a == 0 || a == b {
		return b
	}
	return mixed
}

// command runs argv in the recipe's directory of the checkout, saves its stdout as media, its stderr and its command
// record to m, and returns its stdout and exit.
func (b *batch) command(
	ctx context.Context,
	req *request,
	m *member,
	argv []string,
	media, artifacts string,
) ([]byte, *int32, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = filepath.Join(req.Root, filepath.FromSlash(req.recipe.Directory))
	cmd.Env = slices.DeleteFunc(cmd.Environ(), func(e string) bool { return strings.HasPrefix(e, "ORRERY_ARTIFACTS=") })
	if artifacts != "" {
		cmd.Env = append(cmd.Env, "ORRERY_ARTIFACTS="+artifacts)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	call := struct {
		Argv     []string `json:"argv"`
		ExitCode *int32   `json:"exitCode"`
		Error    string   `json:"error,omitempty"`
	}{Argv: argv}
	var exit *exec.ExitError
	switch {
	case runErr == nil:
		call.ExitCode = new(int32)
	case errors.As(runErr, &exit) && exit.ExitCode() >= 0:
		code := int32(exit.ExitCode())
		call.ExitCode = &code
	}
	if runErr != nil {
		call.Error = runErr.Error()
	}
	command, err := json.Marshal(call)
	if err != nil {
		return nil, nil, fmt.Errorf("encode command: %w", err)
	}
	for _, out := range []struct {
		kind, media string
		data        []byte
	}{
		{"stdout", media, stdout.Bytes()},
		{"stderr", "text/plain", stderr.Bytes()},
		{"command", "application/json", command},
	} {
		if err = b.save(m, out.kind, out.media, out.data); err != nil {
			return nil, nil, err
		}
	}
	return stdout.Bytes(), call.ExitCode, nil
}

// verdict judges a member by the test2json stream: it succeeded only when go test exited 0 and every named test
// passed.
func verdict(exit *int32, tests []string, stream []byte) (int32, string) {
	if exit == nil {
		return unavailable, "go test did not exit"
	}
	actions := map[string]string{}
	for line := range bytes.Lines(stream) {
		var event struct{ Action, Test string }
		if json.Unmarshal(line, &event) == nil && slices.Contains(tests, event.Test) &&
			slices.Contains([]string{"pass", "fail", "skip"}, event.Action) {
			actions[event.Test] = event.Action
		}
	}
	var problems []string
	for _, name := range tests {
		switch action := actions[name]; action {
		case "pass":
		case "":
			problems = append(problems, name+" did not run")
		default:
			problems = append(problems, name+" ended "+action)
		}
	}
	if *exit != 0 {
		problems = append(problems, fmt.Sprintf("go test exited %d", *exit))
	}
	if len(problems) > 0 {
		return failed, strings.Join(problems, "; ")
	}
	return succeeded, strings.Join(tests, ", ") + " passed"
}

// save writes one artifact of m to the exchange's outputs directory and cites it from m and the observation.
func (b *batch) save(m *member, kind, media string, data []byte) error {
	b.serial++
	name := fmt.Sprintf("%06d-%s", b.serial, kind)
	if err := os.WriteFile(filepath.Join(b.dir, name), data, 0o600); err != nil {
		return fmt.Errorf("save %s: %w", name, err)
	}
	size := int64(len(data))
	out := &output{
		Run:       b.attempt,
		Kind:      kind,
		Name:      name,
		Sha256:    hash(data),
		Size:      &size,
		MediaType: media,
		Integrity: succeeded,
	}
	m.Outputs = append(m.Outputs, out)
	b.obs.Outputs = append(b.obs.Outputs, out)
	return nil
}

func (b *batch) add(m *member, exit *int32) {
	obs := b.obs
	switch {
	case len(obs.Members) == 0:
		obs.Integrity = m.State
	case obs.Integrity != m.State:
		obs.Integrity = mixed
	}
	if exit != nil && (obs.ExitCode == nil || *obs.ExitCode == 0) {
		obs.ExitCode = exit
	}
	obs.Members = append(obs.Members, m)
	obs.Coverage.Members = append(obs.Coverage.Members, m.Name)
	if m.State != succeeded {
		obs.Coverage.Gaps = append(obs.Coverage.Gaps, m.Name+": "+m.Reason)
	}
}

func hash[T string | []byte](data T) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(data))) }

func record(name, identity, provenance string) *input {
	return &input{Name: name, Identity: identity, Sha256: hash(identity), State: succeeded, Provenance: provenance}
}

// measured records the trimmed output of argv, run in dir, as the input name.
func measured(ctx context.Context, dir, name string, argv ...string) (*input, error) {
	value, err := text(ctx, dir, argv...)
	if err != nil {
		return nil, err
	}
	if value == "" {
		return nil, fmt.Errorf("%s printed nothing", strings.Join(argv, " "))
	}
	return record(name, value, strings.Join(argv, " ")), nil
}

func text(ctx context.Context, dir string, argv ...string) (string, error) {
	out, err := run(ctx, dir, argv...)
	return strings.TrimSpace(string(out)), err
}

func run(ctx context.Context, dir string, argv ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %s", strings.Join(argv, " "), err, bytes.TrimSpace(stderr.Bytes()))
	}
	return out, nil
}

// digestOf is the manifest's digest as orreryd computes it: the SHA-256 of the deterministic protobuf encoding of
// orrery.v1.ProofRecord.Manifest without its digest field. Fields go in field-number order, and proto3 leaves out an
// empty string, a zero enum and an absent message.
func digestOf(m *manifest) string {
	var w wire
	w.text(1, m.Recipe)
	w.texts(2, m.Argv)
	w.text(3, m.Directory)
	w.text(4, m.Tree)
	for i, list := range [][]*input{m.SelectionBases, m.Dependencies, m.Toolchain, m.Config, m.External, m.Environment} {
		for _, in := range list {
			w.message(5+i, in.encode())
		}
	}
	for i, list := range [][]*overlay{m.RequestedOverlays, m.ActualOverlays} {
		for _, o := range list {
			var v wire
			v.text(1, o.Path)
			v.text(2, o.Operation)
			v.text(3, o.Sha256)
			v.text(4, o.Mode)
			w.message(11+i, v)
		}
	}
	if m.Coverage != nil {
		var c wire
		c.text(1, m.Coverage.Kind)
		c.text(2, m.Coverage.Basis)
		c.texts(3, m.Coverage.Members)
		c.texts(4, m.Coverage.Gaps)
		w.message(13, c)
	}
	w.text(14, m.DeclarationSha256)
	for _, in := range m.Sources {
		w.message(16, in.encode())
	}
	return hash([]byte(w))
}

func (in *input) encode() wire {
	var w wire
	w.text(1, in.Name)
	w.text(2, in.Identity)
	w.text(3, in.Sha256)
	if in.State != 0 {
		w.varint(4 << 3)
		w.varint(uint64(in.State))
	}
	w.text(5, in.Provenance)
	return w
}

// wire is a protobuf encoding under construction.
type wire []byte

func (w *wire) varint(v uint64) {
	for v >= 0x80 {
		*w = append(*w, byte(v)|0x80)
		v >>= 7
	}
	*w = append(*w, byte(v))
}

func (w *wire) message(field int, data wire) {
	w.varint(uint64(field)<<3 | 2)
	w.varint(uint64(len(data)))
	*w = append(*w, data...)
}

func (w *wire) text(field int, s string) {
	if s != "" {
		w.message(field, wire(s))
	}
}

func (w *wire) texts(field int, list []string) {
	for _, s := range list {
		w.message(field, wire(s))
	}
}
