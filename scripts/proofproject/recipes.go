package main

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/redact"
)

func auxiliary(ctx context.Context, req Request, recipe proof.Recipe, execute Execute) (Result, error) {
	root, err := os.OpenRoot(req.Root)
	if err != nil {
		return Result{}, fmt.Errorf("recipe root: %w", err)
	}
	artifacts, err := os.OpenRoot(req.Artifacts)
	if err != nil {
		return Result{}, errors.Join(fmt.Errorf("recipe artifacts: %w", err), root.Close())
	}
	obs := &v1.ProofRecord_Observation{
		AttemptId:  req.AttemptID,
		ManifestId: req.Manifest.Digest,
		Coverage: &v1.ProofRecord_Coverage{
			Kind:  req.Phase,
			Basis: req.Base,
			Gaps:  slices.Clone(req.Manifest.GetCoverage().GetGaps()),
		},
	}
	runner := &batch{req: req, artifacts: artifacts, root: root, exec: execute, obs: obs, steps: make(map[string]*step)}
	if recipe.ID == "claims" {
		for i, c := range req.Claims {
			runner.claim(ctx, i, c)
		}
	} else {
		for _, e := range req.Expected {
			current := runner.perform(ctx, e.Member)
			current.Witness = e.Witness
			runner.add(current)
		}
	}
	if err = errors.Join(runner.err, root.Close(), artifacts.Close()); err != nil {
		return Result{}, fmt.Errorf("recipe artifacts: %w", err)
	}
	return Result{Manifest: req.Manifest, Expected: req.Expected, Observation: obs}, nil
}

const (
	typecheck       = "web-typecheck"
	androidName     = "android"
	lintTask        = "lintDebug"
	jvmTask         = "test"
	webGenerate     = "web-generate"
	androidGenerate = "android-generate"
	stories         = "web-stories"
	bundle          = "web-bundle"
	schema          = "internal/store/schema.sql"
	fresh           = "fresh-schema"
	androidJava     = "android/app/src/main/java"
	webGen          = "web/src/gen"
	goGen           = "internal/gen"
	sqlGen          = "internal/store/sqlcgen"
)

func (runner *batch) perform(ctx context.Context, name string) *step {
	if done := runner.steps[name]; done != nil {
		return done
	}
	current := runner.start(name, name)
	runner.steps[name] = current
	prerequisite := map[string]string{
		"schema-diff": fresh, "go-diff": "go-generate", "android-diff": androidGenerate, "android-untracked": androidGenerate,
		"web-diff": webGenerate, "web-untracked": webGenerate, typecheck: stories, bundle: stories, "web-tests": bundle,
	}[name]
	if prerequisite != "" {
		prev := runner.perform(ctx, prerequisite)
		current.Outputs = append(current.Outputs, prev.Outputs...)
		if prev.State != observed {
			current.stop(skipped, prerequisite+": "+prev.Reason)
			return current
		}
	}
	if ctx.Err() != nil {
		current.stop(unavailableState, ctx.Err().Error())
		runner.noExit = true
		runner.obs.ExitCode = nil
		return current
	}
	current.execute(ctx)
	return current
}

func (s *step) execute(ctx context.Context) {
	switch s.Name {
	case "reap-test-tmux":
		s.run(ctx, "go", "run", "./internal/tmuxtest/cmd/tmuxreap")
	case "reap-test-holders":
		s.run(ctx, "go", "run", "./internal/holdertest/cmd/holderreap")
	case "pin-check":
		s.run(ctx, "scripts/check-nix-pin.sh")
	case "doc-cites":
		s.run(ctx, "scripts/check-doc-cites.sh")
	case "postgres-test":
		s.run(ctx, "python3", "-B", "-m", "unittest", "discover", "-s", "internal/store/postgres", "-p", "*_test.py")
	case "alert-check":
		s.run(ctx, "promtool", "test", "rules", "observability/orrery-rules.test.yml")
	case "web-proof-test", "gate-remote-test",
		"lint-test",
		"role-parity-test",
		"box-cache-test",
		"lint-cache-test",
		"test-deadline-test",
		"test-budget-test",
		"lint-moved-checkout-test":
		s.run(ctx, "scripts/"+s.Name+".sh")
	case checkChangedTest:
		s.run(ctx, "bash", "scripts/check-changed-test.sh")
	case "gate-tail-test":
		s.run(ctx, "scripts/verify/gate-tail-test.sh")
	case "proto-lint":
		s.buf(ctx, "lint")
	case "proto-breaking":
		s.breaking(ctx)
	case "assembleDebug", lintTask, "android-jvm-test":
		s.android(ctx)
	case stories, bundle, "web-tests", typecheck, "web-page":
		s.web(ctx)
	default:
		s.generated(ctx)
	}
}

func (s *step) buf(ctx context.Context, args ...string) bool {
	return s.run(ctx, append([]string{"bash", "-c", `cd proto && exec buf "$@"`, "buf"}, args...)...)
}

func (s *step) breaking(ctx context.Context) {
	if !s.run(ctx, "git", "rev-parse", "HEAD") {
		return
	}
	head := strings.TrimSpace(s.stdout)
	if head == "" {
		s.stop(missing, "missing HEAD revision")
		return
	}
	if !s.run(ctx, "git", "tag", "--list", "--merged", "HEAD", "--sort=-v:refname") {
		return
	}
	for _, tag := range strings.Fields(s.stdout) {
		if !s.run(ctx, "git", "rev-list", "-n", "1", "refs/tags/"+tag) {
			return
		}
		ref := strings.TrimSpace(s.stdout)
		if ref == "" {
			s.stop(missing, "missing revision for "+tag)
			return
		}
		if ref == head {
			continue
		}
		dir, err := os.MkdirTemp(s.req.Artifacts, "breaking-")
		if err != nil {
			s.stop(unavailableState, err.Error())
			return
		}
		archive := filepath.Join(dir, "base.tar")
		if s.run(ctx, "git", "archive", "--output="+archive, ref, "proto") &&
			s.run(ctx, "tar", "-xf", archive, "-C", dir) {
			s.buf(ctx, "breaking", "--against", filepath.Join(dir, "proto"))
		}
		s.Reason += fmt.Sprintf(" against %s (%s), HEAD %s", tag, ref, head)
		return
	}
	s.stop(missing, "fetch a merged tag other than HEAD "+head)
}

func (s *step) generated(ctx context.Context) {
	switch s.Name {
	case sqlcDiff:
		s.run(ctx, "sqlc", "diff")
	case "sqlc-generate":
		if s.clean(sqlGen) && s.run(ctx, "sqlc", "generate") {
			s.files(sqlGen, ".go")
		}
	case fresh:
		s.freshSchema(ctx)
	case "go-generate":
		if s.clean(goGen) && s.buf(ctx, "generate") {
			s.files(goGen, ".pb.go")
			s.files(goGen, ".connect.go")
		}
	case androidGenerate, webGenerate:
		client, _, _ := strings.Cut(s.Name, "-")
		dir, suffix := webGen, ".ts"
		if client == androidName {
			dir, suffix = androidJava+"/io/github/joshsymonds/orrery/gen", ".java"
		}
		if s.remove(dir) && s.buf(ctx, "generate", "--template", "buf.gen."+client+".yaml", "--path", "orrery/v1") {
			s.files(dir, suffix)
			if client == androidName {
				s.files(dir, ".kt")
			}
		}
	case "go-diff", "schema-diff", "android-diff", "web-diff", "android-untracked", "web-untracked":
		s.compare(ctx)
	default:
		s.stop(unavailableState, "unsupported member")
	}
}

func (s *step) compare(ctx context.Context) {
	client, kind, _ := strings.Cut(s.Name, "-")
	dir := map[string]string{androidName: androidJava, webName: webGen, "go": goGen, "schema": schema}[client]
	if kind == "untracked" {
		if s.run(ctx, "git", "ls-files", "--others", "--exclude-standard", "--", dir) && s.stdout != "" {
			s.stop(failed, "untracked generated files in "+dir)
		}
		return
	}
	if client == "go" || client == "schema" {
		if !s.run(ctx, "git", "ls-files", "--stage", "--", dir) {
			return
		}
		if s.stdout == "" {
			s.stop(missing, "no index entries for "+dir)
			return
		}
		s.run(ctx, "git", "diff", "--exit-code", "--", dir)
		s.Reason += " against index"
		return
	}
	if !s.run(ctx, "git", "rev-parse", "HEAD") {
		return
	}
	head := strings.TrimSpace(s.stdout)
	if head == "" {
		s.stop(missing, "missing HEAD revision")
		return
	}
	s.run(ctx, "git", "diff", "--exit-code", "HEAD", "--", dir)
	s.Reason += " against HEAD " + head
}

func (s *step) freshSchema(ctx context.Context) {
	// The store embeds this file, so leave an empty placeholder for compilation.
	if err := s.root.WriteFile(schema, nil, privateFile); err != nil {
		s.stop(unavailableState, err.Error())
		return
	}
	const name = "TestStoreFreshSchemaMatchesMigrations"
	if s.invoke(
		ctx,
		[]string{"ORRERY_WRITE_FRESH_SCHEMA=1"},
		"go",
		goTestCmd,
		"-v",
		"-count=1",
		"-run",
		"^"+name+"$",
		"./internal/store/",
	) {
		if state := commandWitness(s.stdout, name, false); state != observed {
			s.stop(state, "fresh schema test "+state.String())
			return
		}
		s.file(schema)
	}
}

func (s *step) remove(path string) bool {
	if err := s.root.RemoveAll(path); err != nil {
		s.stop(unavailableState, err.Error())
		return false
	}
	return true
}

func (s *step) clean(dir string) bool {
	return s.walk(dir, func(path string) error {
		if strings.HasSuffix(path, ".go") && filepath.Base(path) != "doc.go" {
			if err := s.root.Remove(path); err != nil {
				return fmt.Errorf("clear %s: %w", path, err)
			}
		}
		return nil
	})
}

func (s *step) walk(dir string, visit func(string) error) bool {
	err := fs.WalkDir(s.root.FS(), dir, func(path string, d fs.DirEntry, err error) error {
		if path == dir && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		return visit(path)
	})
	if err != nil {
		s.stop(unavailableState, err.Error())
		return false
	}
	return true
}

func (s *step) files(dir, suffix string) {
	found := false
	if s.walk(dir, func(path string) error {
		if strings.HasSuffix(path, suffix) && filepath.Base(path) != "doc.go" {
			found = true
			s.file(path)
		}
		return nil
	}) && !found {
		s.stop(missing, "no "+suffix+" outputs under "+dir)
	}
}

func (s *step) file(path string) []byte {
	data, err := s.root.ReadFile(path)
	if err != nil || len(data) == 0 {
		s.stop(missing, fmt.Sprintf("missing or empty %s (%v)", path, err))
		return nil
	}
	s.save("generated", "application/octet-stream", data)
	s.record("path", path)
	return data
}

func (s *step) web(ctx context.Context) {
	switch s.Name {
	case stories:
		paths := []string{"web/src/catalog/registry.gen.ts", "web/src/catalog/components.gen.ts"}
		for _, path := range paths {
			if !s.remove(path) {
				return
			}
		}
		if s.run(ctx, "scripts/gen-stories.sh") {
			for _, path := range paths {
				s.file(path)
			}
		}
	case typecheck:
		s.run(ctx, "tsc", "--noEmit", "-p", webName)
	case "web-page":
		const page = "web/build/page"
		if s.remove(page) && s.run(ctx, "scripts/build-web.sh", page) {
			for _, name := range []string{"index.html", "main.js", "style.css", "build.txt"} {
				s.file(page + "/" + name)
			}
		}
	default:
		s.webTests(ctx)
	}
}

func (s *step) webTests(ctx context.Context) {
	var sources, outputs []string
	if !s.walk("web/src", func(path string) error {
		if strings.HasSuffix(path, ".test.ts") || strings.HasSuffix(path, ".test.tsx") {
			sources = append(sources, path)
			outputs = append(
				outputs,
				"web/build/"+strings.TrimSuffix(strings.TrimPrefix(path, "web/src/"), filepath.Ext(path))+".mjs",
			)
		}
		return nil
	}) {
		return
	}
	if len(sources) == 0 {
		s.stop(missing, "no tests under web/src")
		return
	}
	if s.Name == bundle {
		for _, path := range outputs {
			if !s.remove(path) {
				return
			}
		}
		args := append([]string{"esbuild"}, sources...)
		if s.run(
			ctx,
			append(
				args,
				"--bundle",
				"--platform=node",
				"--format=esm",
				"--outbase=web/src",
				"--outdir=web/build",
				"--out-extension:.js=.mjs",
				"--log-level=warning",
			)...) {
			for _, path := range outputs {
				s.file(path)
			}
		}
		return
	}
	if s.run(ctx, append([]string{"node", "--test", "--test-timeout=120000", "--test-reporter=tap"}, outputs...)...) {
		s.tap(sources)
	}
}

func (s *step) required() []string {
	for _, e := range s.req.Expected {
		if e.Member == s.Name {
			return e.Tests
		}
	}
	return nil
}

func (s *step) tap(sources []string) {
	names := map[string]bool{}
	var passed int
	for line := range strings.SplitSeq(s.stdout, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# skipped ") && line != "# skipped 0" {
			s.stop(skipped, line)
			return
		}
		if strings.HasPrefix(line, "# pass ") {
			if _, err := fmt.Sscanf(line, "# pass %d", &passed); err != nil {
				s.stop(missing, "invalid TAP summary")
				return
			}
		}
		if !strings.HasPrefix(line, "ok ") {
			continue
		}
		_, name, ok := strings.Cut(line, " - ")
		if !ok {
			continue
		}
		if strings.Contains(name, "# SKIP") || strings.Contains(name, "# TODO") {
			s.stop(skipped, name)
			return
		}
		names[name] = true
	}
	if passed <= 0 || len(names) == 0 {
		s.stop(missing, "no passing Node tests")
		return
	}
	s.requireTests(names, sources)
}

func (s *step) requireTests(names map[string]bool, sources []string) {
	for _, test := range s.required() {
		if !names[test] && !slices.Contains(sources, test) {
			s.stop(missing, "absent required test "+test)
			return
		}
	}
}

func (s *step) android(ctx context.Context) {
	const build = "android/app/build/"
	task := s.Name
	path := build + "outputs/apk/debug"
	if task == lintTask {
		path = build + "reports/lint-results-debug.xml"
	}
	if task == "android-jvm-test" {
		task = jvmTask
		path = build + "test-results"
	}
	if !s.remove(path) {
		return
	}
	args := []string{"nix", "develop", ".#android", "-c", "gradle", "-p", androidName, task}
	if cache := os.Getenv("ORRERY_BOX_CACHE"); cache != "" {
		args = append([]string{"scripts/box-cache.sh", androidName, cache}, args...)
	}
	if !s.run(ctx, args...) {
		if task == jvmTask && s.State == failed {
			s.Reason = gradleFailure(s.stdout, s.Reason)
		}
		return
	}
	switch task {
	case jvmTask:
		s.jvm(path)
	case lintTask:
		s.file(path)
	default:
		s.files(path, ".apk")
	}
}

// Gradle prints failed test names on stdout and the total on stderr.
// Preserve a witness in the member preview even if the log exceeds the
// reader budget. The process exit remains authoritative.
func gradleFailure(stdout, reason string) string {
	for line := range strings.SplitSeq(stdout, "\n") {
		line = strings.TrimSpace(line)
		if !strings.Contains(line, " > ") || !strings.HasSuffix(line, " FAILED") {
			continue
		}
		_, rest, _ := strings.Cut(stdout, line)
		next, _, _ := strings.Cut(strings.TrimSpace(rest), "\n")
		if _, site, ok := strings.Cut(next, " at "); ok {
			line += " at " + site
		}
		return fmt.Sprintf("%.180s (%s)", redact.Text(line), reason)
	}
	return reason
}

type testReport struct {
	Cases []struct {
		Name    string    `xml:"name,attr"`
		Class   string    `xml:"classname,attr"`
		Skip    *struct{} `xml:"skipped"`
		Failure *struct{} `xml:"failure"`
		Error   *struct{} `xml:"error"`
	} `xml:"testcase"`
}

func (s *step) jvm(dir string) {
	names := map[string]bool{}
	s.walk(dir, func(path string) error {
		if !strings.HasSuffix(path, ".xml") {
			return nil
		}
		var report testReport
		if err := xml.Unmarshal(s.file(path), &report); err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		for _, test := range report.Cases {
			if test.Name == "" {
				s.stop(missing, "unnamed JVM test")
				continue
			}
			if test.Skip != nil {
				s.stop(skipped, "skipped "+test.Name)
			}
			if test.Error != nil || test.Failure != nil {
				s.stop(failed, "failed "+test.Name)
			}
			names[test.Name] = true
			names[test.Class+"."+test.Name] = true
		}
		return nil
	})
	if s.State != observed {
		return
	}
	if len(names) == 0 {
		s.stop(missing, "no JVM tests reported")
	}
	s.requireTests(names, nil)
}
