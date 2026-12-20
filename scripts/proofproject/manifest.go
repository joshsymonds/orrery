package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

const (
	flakeLockPath   = "flake.lock"
	flakeConfigPath = "flake.nix"
)

type manifest = v1.ProofRecord_Manifest
type input = v1.ProofRecord_Input
type query func(...string) (string, bool)

func commands(ctx context.Context, execute Execute) query {
	return func(argv ...string) (string, bool) {
		var out bytes.Buffer
		err := execute(ctx, Command{Argv: argv, Stdout: &out})
		return out.String(), err == nil
	}
}

func digest(data string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(data))) }

func record(name, value, from string, ok bool) *input {
	in := &input{Name: name, Provenance: from, State: v1.ProofRecord_OUTCOME_UNAVAILABLE}
	if ok {
		in.State = v1.ProofRecord_OUTCOME_SUCCEEDED
		in.Sha256 = digest(value)
		in.Identity = value
	}
	return in
}

func revision(run query, ref string) (string, bool) {
	value, ok := run("git", "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	value = strings.TrimSpace(value)
	return value, ok && value != "" && !strings.HasPrefix(value, "-")
}

func revisions(run query, req Request, result *manifest) (string, string, bool) {
	base, bok := revision(run, req.Base)
	head, hok := revision(run, "HEAD")
	candidate, cok := revision(run, req.Candidate)
	result.SelectionBases = []*input{
		record("base", base, "git commit "+req.Base, bok),
		record("candidate", candidate, "git commit "+req.Candidate, cok),
		record("HEAD", head, "git rev-parse HEAD", hok),
	}
	if !cok || !hok || candidate != head {
		result.Coverage.Gaps = append(result.Coverage.Gaps, "candidate does not resolve to checkout HEAD")
	}
	if hok {
		tree, ok := run("git", "rev-parse", "--verify", head+"^{tree}")
		if ok {
			result.Tree = strings.TrimSpace(tree)
		}
	}
	if result.Tree == "" {
		result.Coverage.Gaps = append(result.Coverage.Gaps, "checkout tree unavailable")
	}
	if !bok {
		base = ""
	}
	if !hok {
		head = ""
	}
	return base, head, cok && hok && candidate == head && result.Tree != ""
}

func paths(run query, args ...string) (map[string]bool, bool) {
	data, ok := run(args...)
	files := map[string]bool{}
	for file := range strings.SplitSeq(data, "\x00") {
		if file == "" {
			continue
		}
		if !utf8.ValidString(file) || !fs.ValidPath(file) || file == "." {
			ok = false
			continue
		}
		files[file] = true
	}
	return files, ok && (data == "" || strings.HasSuffix(data, "\x00"))
}

func diff(run query, rev string) (map[string]bool, bool) {
	if rev == "" {
		return nil, false
	}
	return paths(run, "git", "diff", "--no-ext-diff", "--no-renames", "--name-only", "-z", rev, "--", ".")
}

type checkout struct {
	changes []string
	owners  map[string]bool
	unknown bool
}

func inventory(run query, req Request, result *manifest) checkout {
	base, head, matched := revisions(run, req, result)
	files, tracked := paths(run, "git", "ls-files", "--cached", "-z")
	others, untracked := paths(run, "git", "ls-files", "--others", "--exclude-standard", "-z")
	changes, compared := diff(run, base)
	overlay, dirty := diff(run, head)
	maps.Copy(files, others)
	maps.Copy(files, changes)
	maps.Copy(files, overlay)
	tree := checkout{owners: map[string]bool{}, unknown: !matched || !tracked || !untracked || !compared || !dirty}
	root, err := os.OpenRoot(req.Root)
	if err != nil {
		tree.unknown = true
		return tree
	}

	for _, file := range slices.Sorted(maps.Keys(files)) {
		if changes[file] || others[file] {
			tree.changes = append(tree.changes, file)
		}
		in, mode := source(root, file)
		tree.observe(in)
		result.Sources = append(result.Sources, in)
		classifySource(result, in)
		if overlay[file] || others[file] {
			result.ActualOverlays = append(result.ActualOverlays, actualOverlay(in, mode))
		}
	}
	if !files[proof.DeclarationPath] {
		result.Coverage.Gaps = append(result.Coverage.Gaps, "candidate declaration missing")
	}
	if err = root.Close(); err != nil {
		tree.unknown = true
	}
	changed := strings.Join(tree.changes, "\x00")
	if len(tree.changes) == 0 {
		changed = noChangedPaths
	}
	result.SelectionBases = append(
		result.SelectionBases,
		record("changed paths", changed, "git diff base + untracked", !tree.unknown),
	)
	return tree
}

// noChangedPaths is the canonical identity of a measured empty set of changed
// paths. It starts with "/", which fs.ValidPath rejects, so no legal path and
// no NUL-separated list of legal paths can equal it. record hashes it like any
// other identity, so Sha256 is the digest of this string, as internal/proof
// requires of every selection basis.
const noChangedPaths = "/no changed paths"

func (tree *checkout) observe(in *input) {
	if in.State == v1.ProofRecord_OUTCOME_UNAVAILABLE {
		tree.unknown = true
	}
	if strings.HasSuffix(in.Name, ".go") && in.State == v1.ProofRecord_OUTCOME_SUCCEEDED {
		tree.owners[path.Dir(in.Name)] = true
	}
}

func actualOverlay(in *input, mode string) *v1.ProofRecord_Overlay {
	op := "write"
	if in.State == v1.ProofRecord_OUTCOME_MISSING {
		op = "delete"
	}
	return &v1.ProofRecord_Overlay{Path: in.Name, Operation: op, Mode: mode, Sha256: in.Sha256}
}

func source(root *os.Root, file string) (*input, string) {
	info, err := root.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return &input{
			Name:       file,
			Identity:   "deleted",
			State:      v1.ProofRecord_OUTCOME_MISSING,
			Provenance: "checkout lstat",
		}, ""
	}
	if err != nil || !info.Mode().IsRegular() {
		return record(file, "", "checkout regular file", false), ""
	}
	data, err := root.ReadFile(file)
	mode := info.Mode().String()
	in := record(file, string(data), "checkout bytes", err == nil)
	if err == nil {
		in.Identity = mode + " " + in.Sha256
	}
	return in, mode
}

func classifySource(result *manifest, in *input) {
	switch in.Name {
	case proof.DeclarationPath:
		if in.Sha256 != result.DeclarationSha256 {
			result.Coverage.Gaps = append(result.Coverage.Gaps, "candidate declaration differs from reviewed pin")
		}
		result.Config = append(result.Config, in)
	case "go.mod", "go.sum", flakeLockPath, "devenv.lock", "proto/buf.lock", "web/package-lock.json":
		result.Dependencies = append(result.Dependencies, in)
	case "android/build.gradle.kts", "android/app/build.gradle.kts", "android/settings.gradle.kts",
		"web/package.json", "web/tsconfig.json", "proto/buf.yaml", "proto/buf.gen.yaml", "proto/buf.gen.android.yaml", "proto/buf.gen.web.yaml", ".orrery/project.toml",
		"justfile",
		".golangci.yml",
		"sqlc.yaml",
		"scripts/in-devenv",
		flakeConfigPath,
		"devenv-base.nix",
		"devenv.nix",
		"devenv.yaml":
		result.Config = append(result.Config, in)
	}
}

func comparator(run query) *input {
	const name = "previous merged release tag other than HEAD"
	const from = "git tag --merged HEAD --sort=-v:refname"
	head, ok := revision(run, "HEAD")
	tags, listed := run("git", "tag", "--list", "--merged", "HEAD", "--sort=-v:refname")
	if ok && listed {
		for tag := range strings.Lines(tags) {
			ref := "refs/tags/" + strings.TrimSuffix(tag, "\n")
			commit, found := revision(run, ref)
			if !found {
				break
			}
			if commit != head {
				return record(name, ref+" "+commit, from, true)
			}
		}
	}
	return record(name, "", from, false)
}

func runtimeInputs(run query, req Request, result *manifest) error {
	keys := strings.Fields(
		"PATH GOFLAGS GOOS GOARCH CGO_ENABLED CGO_CFLAGS CGO_LDFLAGS CC CXX GOEXPERIMENT GODEBUG GOTOOLCHAIN GOWORK ORRERY_BOX_CACHE JAVA_HOME ANDROID_HOME NODE_OPTIONS",
	)
	if result.Recipe == goWhole || result.Recipe == selectedRecipe || result.Recipe == goScans {
		keys = append(keys, "GOMAXPROCS", "ORRERY_TEST_PG_TMPDIR")
	}
	for _, key := range keys {
		value, set := os.LookupEnv(key)
		in := record(key, digest(value), "environment (value hashed)", true)
		if !set {
			in.Identity = "unset"
			in.Sha256 = digest("unset")
		}
		result.Environment = append(result.Environment, in)
	}
	tools := map[string]string{
		protoRecipe:   "buf",
		"generated":   "buf sqlc",
		webName:       "node esbuild tsc",
		"alerts":      "promtool",
		"android":     "nix",
		"go-whole":    "golangci-lint",
		"go-selected": "golangci-lint",
	}
	for _, tool := range strings.Fields("go devenv just " + tools[result.Recipe]) {
		arg := "--version"
		if tool == "go" || tool == "sqlc" {
			arg = "version"
		}
		value, ok := run(tool, arg)
		result.Toolchain = append(
			result.Toolchain,
			record(tool, strings.TrimSpace(value), tool+" "+arg, ok && value != ""),
		)
	}
	effective, found := run(
		"go",
		"env",
		"-json",
		"GOOS",
		"GOARCH",
		"GOFLAGS",
		"CGO_ENABLED",
		"GOVERSION",
		"GOEXPERIMENT",
		"CC",
		"CXX",
	)
	result.Environment = append(
		result.Environment,
		record("effective Go settings", digest(effective), "go env -json", found && effective != ""),
	)
	index, ok := run("git", "ls-files", "--stage", "-z")
	result.Dependencies = append(result.Dependencies, record("index", digest(index), "git ls-files --stage", ok))
	if result.Recipe == protoRecipe {
		result.External = append(result.External, comparator(run))
	}
	if len(req.Claims) > 0 {
		data, err := json.Marshal(req.Claims)
		if err != nil {
			return fmt.Errorf("encode accepted claims: %w", err)
		}
		result.External = append(
			result.External,
			record("accepted claim authority and witnesses", digest(string(data)), "caller claims (JSON SHA256)", true),
		)
	}
	if len(result.External) == 0 {
		result.External = []*input{
			record("external inventory", "none", "reviewed recipe has no external comparator or claims", true),
		}
	}
	return nil
}

// Name the Android selection inventories separately so the receiver can
// verify every required declaration input even for an empty diff.
func (tree *checkout) androidInputs(result *manifest) {
	readers := readerPatterns()[androidName]
	for _, name := range []string{"android/", "proto/", flakeConfigPath, flakeLockPath, "shared test fixtures"} {
		var matches []string
		for _, file := range tree.changes {
			if (name == "shared test fixtures" && readers.MatchString(file) && (strings.HasPrefix(file, "testdata/") || strings.HasPrefix(file, "internal/"))) ||
				file == name ||
				strings.HasSuffix(name, "/") && strings.HasPrefix(file, name) {
				matches = append(matches, file)
			}
		}
		result.SelectionBases = append(
			result.SelectionBases,
			record(
				name,
				digest(strings.Join(matches, "\x00")),
				"Android reader paths in candidate diff",
				!tree.unknown,
			),
		)
	}
}

// Delivery names share the source namespace with checkout paths. Never
// interpret a Change identifier as a filesystem path.
func (req *Request) deliverySources(ctx context.Context, result *manifest, prepare bool) error {
	if len(req.Delivery) == 0 {
		return nil
	}
	seen := map[string]bool{}
	for _, in := range result.Sources {
		seen[in.Name] = true
	}
	local := false
	for i, member := range req.Delivery {
		if member.Change == "" || seen[member.Change] {
			return fmt.Errorf("ambiguous delivery source %q", member.Change)
		}
		seen[member.Change] = true
		if member.Change == req.LocalChange {
			if member.Repository != req.Pin.Repository || member.Candidate != req.Candidate {
				return proof.ErrStale
			}
			local = true
			continue
		}
		if !req.usesPeer(member) {
			continue
		}
		in, err := req.measurePeer(ctx, i, member, prepare)
		if err != nil {
			return fmt.Errorf("delivery source %q: %w", member.Change, err)
		}
		if in != nil {
			result.Sources = append(result.Sources, in)
		}
	}
	if !local {
		return fmt.Errorf("missing local delivery member")
	}
	data, err := json.Marshal(req.Delivery)
	if err != nil {
		return fmt.Errorf("ordered delivery: %w", err)
	}
	result.Config = append(
		result.Config,
		record("ordered delivery", digest(string(data)), "activation delivery vector", true),
	)
	return nil
}

func (req *Request) usesPeer(member proof.DeliveryMember) bool {
	if len(req.Claims) == 0 {
		return member.Repository == req.Pin.Repository
	}
	return req.commandClaims()
}

func (req *Request) commandClaims() bool {
	return len(req.Claims) > 0 && !slices.ContainsFunc(req.Claims, func(c Claim) bool { return len(c.Argv) == 0 })
}

func (req *Request) peerDir(i int) string {
	return filepath.Join(filepath.Dir(req.Artifacts), fmt.Sprintf("delivery-%d", i))
}

const privateExecutable = 0700

type peerFile struct {
	mode, object string
}

// Read objects from this exact authorized checkout. Disable replacement
// refs, inherited repository overrides and parent-directory discovery.
func peerGit(ctx context.Context, repo, stdin string, args ...string) (string, error) {
	if !filepath.IsAbs(repo) || filepath.Clean(repo) != repo {
		return "", proof.ErrUnavailable
	}
	cmd := exec.CommandContext(ctx, "git", "--no-replace-objects", "--git-dir=.git")
	cmd.Dir = repo
	cmd.Args = append(cmd.Args, args...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_NO_LAZY_FETCH=1",
	}
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("unavailable Git input %s: %w", repo, err)
	}
	return string(out), nil
}

func peerTree(ctx context.Context, repo, rev string) (map[string]peerFile, error) {
	got, err := peerGit(ctx, repo, "", "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil || rev == "" || got != rev+"\n" {
		return nil, errors.Join(proof.ErrStale, err)
	}
	listing, err := peerGit(ctx, repo, "", "ls-tree", "-rz", rev)
	if err != nil {
		return nil, err
	}
	files := map[string]peerFile{}
	for entry := range strings.SplitSeq(strings.TrimSuffix(listing, "\x00"), "\x00") {
		if entry == "" {
			continue
		}
		meta, name, _ := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if len(fields) != 3 || !utf8.ValidString(name) || !fs.ValidPath(name) || name == "." ||
			strings.Contains("/"+name+"/", "/.git/") {
			return nil, proof.ErrIntegrity
		}
		files[name] = peerFile{fields[0], fields[2]}
	}
	return files, nil
}

// For a composition, only the peer delta is an input. Verify its final
// entries against both the receiving commit and the bytes under test.
// A later release stacked on the receiving commit is not here yet: it
// reports later with no files, bound by the ordered delivery alone.
func (req *Request) peerFiles(ctx context.Context, member proof.DeliveryMember) (map[string]peerFile, bool, error) {
	files, err := peerTree(ctx, member.Repository, member.Candidate)
	if err != nil || member.Repository != req.Pin.Repository {
		return files, false, err
	}
	base, err := peerTree(ctx, member.Repository, member.Base)
	if err != nil {
		return nil, false, err
	}
	receiving, err := peerTree(ctx, member.Repository, req.Candidate)
	if err != nil {
		return nil, false, err
	}
	delta := treeDelta(base, files)
	later, err := req.stacked(ctx, member)
	if err != nil {
		return nil, false, err
	}
	if later {
		// Both plan bases can predate the first release. A no-op on
		// top of that release cannot contribute the same edits again.
		if validationErr := validateLater(delta, treeDelta(receiving, files)); validationErr != nil {
			return nil, false, validationErr
		}
		return nil, true, nil
	}
	for name, file := range delta {
		if receiving[name] != file {
			return nil, false, fmt.Errorf("substituted contribution %q: %w", name, proof.ErrStale)
		}
	}
	return delta, false, nil
}

func validateLater(deltas ...map[string]peerFile) error {
	for _, changes := range deltas {
		if len(changes) == 0 {
			return fmt.Errorf("empty later contribution: %w", proof.ErrUnavailable)
		}
		for _, file := range changes {
			if file.mode != "" && file.mode != "100644" && file.mode != "100755" {
				return fmt.Errorf("unsupported later contribution: %w", proof.ErrUnavailable)
			}
		}
	}
	return nil
}

// treeDelta returns the entries of to that differ from from, with the zero
// peerFile for each entry to deletes.
func treeDelta(from, to map[string]peerFile) map[string]peerFile {
	delta := map[string]peerFile{}
	for name, file := range to {
		if from[name] != file {
			delta[name] = file
		}
	}
	for name := range from {
		if _, ok := to[name]; !ok {
			delta[name] = peerFile{}
		}
	}
	return delta
}

// stacked reports whether a same-repository member is a later release to
// the local Change's explicit target, descending strictly from the receiving
// commit. peerTree verified both full IDs. Plan order does not establish
// ancestry. Only Git exit 1 means the local commit is not an ancestor.
func (req *Request) stacked(ctx context.Context, member proof.DeliveryMember) (bool, error) {
	if member.Candidate == req.Candidate || member.TargetRef == "" {
		return false, nil
	}
	local := slices.IndexFunc(req.Delivery, func(m proof.DeliveryMember) bool { return m.Change == req.LocalChange })
	if local < 0 || member.TargetRef != req.Delivery[local].TargetRef {
		return false, nil
	}
	_, err := peerGit(ctx, member.Repository, "", "merge-base", "--is-ancestor", req.Candidate, member.Candidate)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

// measurePeer returns no source for a later release. The ordered delivery
// still binds it as an input to both discovery and execution.
func (req *Request) measurePeer(ctx context.Context, i int, member proof.DeliveryMember, prepare bool) (*input, error) {
	files, later, err := req.peerFiles(ctx, member)
	if err != nil || later {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no measurable contribution: %w", proof.ErrUnavailable)
	}
	dir := req.Root
	external := member.Repository != req.Pin.Repository
	if external {
		dir = req.peerDir(i)
	}
	names := slices.Sorted(maps.Keys(files))
	var objects strings.Builder
	for _, name := range names {
		if oid := files[name].object; oid != "" {
			objects.WriteString(oid + "\n")
		}
	}
	blobs, err := peerGit(ctx, member.Repository, objects.String(), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	if external && prepare {
		if err = os.Mkdir(dir, privateExecutable); err != nil {
			return nil, fmt.Errorf("create peer: %w", err)
		}
	}
	measured, err := checkPeer(dir, external && prepare, names, files, blobs)
	if err != nil {
		return nil, err
	}
	in := record(
		member.Change,
		member.Candidate,
		fmt.Sprintf("delivery[%d] %s Git blobs and checkout bytes", i, member.Repository),
		true,
	)
	in.Sha256 = measured
	return in, nil
}

func checkPeer(
	dir string,
	external bool,
	names []string,
	files map[string]peerFile,
	blobs string,
) (sum string, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", fmt.Errorf("peer root: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	hash := sha256.New()
	for _, name := range names {
		file := files[name]
		var data string
		if file.object != "" {
			data, blobs, err = file.consume(blobs)
			if err != nil {
				return "", err
			}
		}
		if err = file.check(root, name, data, external); err != nil {
			return "", fmt.Errorf("peer path %q: %w", name, err)
		}
		fmt.Fprintf(hash, "%q %s %s\n", name, file.mode, digest(data))
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func (file peerFile) consume(blobs string) (string, string, error) {
	header, rest, _ := strings.Cut(blobs, "\n")
	size, ok := strings.CutPrefix(header, file.object+" blob ")
	n, err := strconv.Atoi(size)
	if !ok || err != nil || n < 0 || n >= len(rest) || rest[n] != '\n' {
		return "", "", proof.ErrIntegrity
	}
	return rest[:n], rest[n+1:], nil
}

func (file peerFile) check(root *os.Root, name, data string, external bool) error {
	mode := fs.FileMode(privateFile)
	switch file.mode {
	case "":
		if _, err := root.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return proof.ErrStale
	case "100755":
		mode = privateExecutable
	case "100644":
	default:
		return proof.ErrUnavailable
	}
	if external {
		if err := root.MkdirAll(path.Dir(name), privateExecutable); err != nil {
			return fmt.Errorf("peer directory: %w", err)
		}
		if err := root.WriteFile(name, []byte(data), mode); err != nil {
			return fmt.Errorf("peer file: %w", err)
		}
	}
	in, actual := source(root, name)
	if in.Sha256 != digest(data) || strings.Contains(actual, "x") != (mode == privateExecutable) {
		return proof.ErrStale
	}
	return nil
}
