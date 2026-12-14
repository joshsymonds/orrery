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
	"path"
	"slices"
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
	result.SelectionBases = append(
		result.SelectionBases,
		record("changed paths", strings.Join(tree.changes, "\x00"), "git diff base + untracked", !tree.unknown),
	)
	return tree
}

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
	for _, key := range strings.Fields("PATH GOFLAGS GOOS GOARCH CGO_ENABLED CGO_CFLAGS CGO_LDFLAGS CC CXX GOEXPERIMENT GODEBUG GOTOOLCHAIN GOWORK ORRERY_BOX_CACHE JAVA_HOME ANDROID_HOME NODE_OPTIONS") {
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
