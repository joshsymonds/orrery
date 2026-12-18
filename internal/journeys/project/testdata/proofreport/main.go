// Command proofreport is the greeting project's proof reporter. It answers one proofproject/v1 exchange, with the
// request on stdin and the result on stdout. "discover RECIPE" inventories the candidate checkout and selects every
// expected member. "run RECIPE" rediscovers to confirm the checkout is the snapshot the request names, then runs each
// selected member's Go tests there and reports what they did. A member's selector names its Go test in the recipe's
// package, and the tests the request approves for the member run beside it.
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
)

// The orrery.v1.ProofRecord.Outcome values this reporter writes.
const (
	unavailable = 2
	succeeded   = 4
	failed      = 5
	mixed       = 6
)

var goTestName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type recipeMember struct {
	ID       string `json:"id"`
	Selector string `json:"selector"`
}

type recipe struct {
	ID        string         `json:"id"`
	Argv      []string       `json:"argv"`
	Directory string         `json:"directory"`
	Members   []recipeMember `json:"members"`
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

// input, coverage and manifest are orrery.v1.ProofRecord.Input, Coverage and Manifest as orreryd decodes them, less
// the overlays, which this reporter never applies.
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
	Recipe            string    `json:"recipe,omitempty"`
	Argv              []string  `json:"argv,omitempty"`
	Directory         string    `json:"directory,omitempty"`
	Tree              string    `json:"tree,omitempty"`
	SelectionBases    []*input  `json:"selection_bases,omitempty"`
	Dependencies      []*input  `json:"dependencies,omitempty"`
	Toolchain         []*input  `json:"toolchain,omitempty"`
	Config            []*input  `json:"config,omitempty"`
	External          []*input  `json:"external,omitempty"`
	Environment       []*input  `json:"environment,omitempty"`
	Coverage          *coverage `json:"coverage,omitempty"`
	DeclarationSha256 string    `json:"declaration_sha256,omitempty"`
	Digest            string    `json:"digest,omitempty"`
	Sources           []*input  `json:"sources,omitempty"`
}

// requested is what the reporter reads of the request's manifest.
type requested struct {
	Recipe            string            `json:"recipe"`
	Argv              []string          `json:"argv"`
	Directory         string            `json:"directory"`
	Coverage          *coverage         `json:"coverage"`
	DeclarationSha256 string            `json:"declaration_sha256"`
	Digest            string            `json:"digest"`
	RequestedOverlays []json.RawMessage `json:"requested_overlays"`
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
		Effective struct {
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
	Manifest          json.RawMessage   `json:"manifest"`
	Recheck           []expected        `json:"recheck"`
	AttemptID         string            `json:"attemptId"`

	recipe    recipe
	expected  []expected
	requested requested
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
	return req, nil
}

// check refuses a request this reporter cannot answer faithfully and binds it to the reviewed recipe id.
func (req *request) check(action, id string) error {
	if req.Version != version {
		return fmt.Errorf("exchange version %d, want %d", req.Version, version)
	}
	if len(req.Claims) > 0 || len(req.Delivery) > 0 {
		return errors.New("the greeting recipe takes no claims or delivery members")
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
	m := req.requested
	if m.Recipe != id || !slices.Equal(m.Argv, req.recipe.Argv) || m.Directory != req.recipe.Directory ||
		m.DeclarationSha256 != req.DeclarationSHA256 || m.Coverage == nil || m.Coverage.Basis != req.Base ||
		m.Coverage.Kind != req.Phase {
		return errors.New("the requested manifest does not name the reviewed recipe, declaration, base and phase")
	}
	if len(m.RequestedOverlays) > 0 {
		return errors.New("the greeting recipe applies no overlays")
	}
	if len(req.expected) == 0 {
		return errors.New("the request expects no member")
	}
	for _, item := range slices.Concat(req.expected, req.Recheck) {
		if _, err := req.tests(item); err != nil {
			return err
		}
	}
	if action == "run" && req.AttemptID == "" {
		return errors.New("the run names no attempt")
	}
	return nil
}

// tests returns the Go tests that witness item: its member's selector, then each other test the request approves.
func (req *request) tests(item expected) ([]string, error) {
	i := slices.IndexFunc(req.recipe.Members, func(m recipeMember) bool { return m.ID == item.Member })
	if i < 0 {
		return nil, fmt.Errorf("recipe %s has no member %q", req.recipe.ID, item.Member)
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
	status, err := text(ctx, root, "git", "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	if status != "" {
		gaps = append(gaps, "checkout differs from its HEAD")
	}
	if gaps, err = sources(ctx, req, m, gaps); err != nil {
		return nil, err
	}
	if err = runtimeInputs(ctx, root, m); err != nil {
		return nil, err
	}
	slices.Sort(gaps)
	m.Coverage.Gaps = slices.Compact(gaps)
	m.Digest = digestOf(m)
	return m, nil
}

// sources records every tracked file of the checkout, with go.mod among the dependencies and the Orrery
// configuration among the config, and returns gaps with any difference from the reviewed declaration added.
func sources(ctx context.Context, req *request, m *manifest, gaps []string) ([]string, error) {
	listing, err := run(ctx, req.Root, "git", "ls-files", "--cached", "-z")
	if err != nil {
		return nil, err
	}
	declared := false
	for _, name := range strings.Split(strings.TrimSuffix(string(listing), "\x00"), "\x00") {
		if name == "" {
			continue
		}
		path := filepath.Join(req.Root, filepath.FromSlash(name))
		info, statErr := os.Lstat(path)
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

// runtimeInputs records the toolchain, the environment and the empty external inventory.
func runtimeInputs(ctx context.Context, root string, m *manifest) error {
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
	m.External = append(m.External, record("external inventory", "none", "the greeting recipe reads only its checkout"))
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
		Coverage:   &coverage{Kind: req.Phase, Basis: req.Base},
	}
	b := &batch{dir: req.Artifacts, attempt: req.AttemptID, obs: obs}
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
	argv := []string{"go", "test", "-count=1", "-json", "-run", "^(" + strings.Join(tests, "|") + ")$", "."}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = filepath.Join(req.Root, filepath.FromSlash(req.recipe.Directory))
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
		return fmt.Errorf("encode command: %w", err)
	}
	m := &member{Name: item.Member, Witness: item.Witness}
	for _, out := range []struct {
		kind, media string
		data        []byte
	}{
		{"stdout", "application/x-ndjson", stdout.Bytes()},
		{"stderr", "text/plain", stderr.Bytes()},
		{"command", "application/json", command},
	} {
		if err = b.save(m, out.kind, out.media, out.data); err != nil {
			return err
		}
	}
	m.State, m.Reason = verdict(call.ExitCode, tests, stdout.Bytes())
	b.add(m, call.ExitCode)
	return nil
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
