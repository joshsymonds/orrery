package workspace_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
)

func TestReviewPackets(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	write(t, f.repo, "gone.go", "package root\nfunc removedReader(){}\n")
	write(t, f.repo, "caller.go", "package root\nfunc Client(){removedReader()}\n")
	base := commit(t, f.repo, "earlier")
	if err := os.Remove(filepath.Join(f.repo, "gone.go")); err != nil {
		t.Fatal(err)
	}
	pad := strings.Repeat("// padding\n", 175)
	write(t, f.repo, "src/api.go", "package src\nfunc PublicRead(){\n"+pad+"}\nfunc PublicWrite(){PublicRead()}\n")
	write(t, f.repo, "src/api_test.go", "package src\nfunc TestAPI(){PublicRead();PublicWrite()}\n")
	write(t, f.repo, "src/run.go", "package src\nfunc Run(){PublicRead();PublicWrite()\n"+pad+"}\n")
	head := commit(t, f.repo, "delta")
	write(t, f.repo, "src/api.go", "stale workspace")
	plan, err := workspace.Plan(t.Context(), f.repo, base, head, 1000, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Groups) != 2 || len(plan.Pairs) != 1 || strings.Contains(plan.Gaps, "lexical") {
		t.Fatal(plan)
	}
	pair := plan.Pairs[0]
	if !strings.Contains(pair.References, "PublicRead") || !strings.Contains(pair.References, "PublicWrite") {
		t.Fatal(pair)
	}
	var all string
	for _, g := range plan.Groups {
		if g.SharedTokens > g.PrimaryTokens/5 || g.PrimaryTokens > 1000 {
			t.Fatal(g)
		}
		body, err := workspace.Packet(t.Context(), f.repo, g)
		if err != nil || !strings.Contains(body, "func PublicRead") || !strings.Contains(body, "PublicWrite()") {
			t.Fatal(err, body)
		}
		if slices.ContainsFunc(g.Primary, func(r *v1.SourceRange) bool { return r.Path == "src/api.go" }) &&
			!strings.Contains(body, "TestAPI") {
			t.Fatal("split test")
		}
		all += body
	}
	for _, want := range []string{"gone.go [deleted]", "caller.go [unchanged]", "TestAPI"} {
		if !strings.Contains(all, want) {
			t.Fatal(want)
		}
	}
	if strings.Contains(all, "stale workspace") {
		t.Fatal("read mutable source")
	}
}

func TestReviewChangedContract(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	write(t, f.repo, "old.go", "package root\nfunc FormerReader(){}\n")
	write(t, f.repo, "consumer.go", "package root\nfunc Caller(){FormerReader()}\n")
	write(t, f.repo, "other.go", "package root\nfunc Unrelated(){}\n")
	base := commit(t, f.repo, "interface")
	write(t, f.repo, "old.go", "package root\nfunc NewReader(){}\n")
	head := commit(t, f.repo, "replace")
	plan, err := workspace.Plan(t.Context(), f.repo, base, head, 64000, 20)
	if err != nil {
		t.Fatal(err)
	}
	body, err := workspace.Packet(t.Context(), f.repo, plan.Groups[0])
	if err != nil || !strings.Contains(body, "consumer.go") || strings.Contains(body, "other.go") ||
		!strings.Contains(plan.Markers, "@@") {
		t.Fatal(body, err)
	}
}

func TestReviewAssemblyOnlyNewScope(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	write(t, f.repo, "early.go", "package root\nfunc StableReader(){}\n")
	prior := commit(t, f.repo, "accepted")
	write(t, f.repo, "new.go", "package root\nfunc Use(){StableReader()}\n")
	head := commit(t, f.repo, "assembly")
	plan, err := workspace.Plan(t.Context(), f.repo, f.base, head, 64000, 20, prior)
	if err != nil {
		t.Fatal(err)
	}
	body, err := workspace.Packet(t.Context(), f.repo, plan.Groups[0])
	if err != nil || !strings.Contains(body, "early.go [unchanged]") || !strings.Contains(body, "new.go [added]") {
		t.Fatal(body, err)
	}
}

func TestReviewCommonNames(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for n := range 90 {
		write(
			t,
			f.repo,
			fmt.Sprintf("other%03d.lib", n),
			"append(values, Errorf(message))\n"+strings.Repeat("# filler\n", 2500),
		)
	}
	write(t, f.repo, "real.go", "package root\nfunc Caller(){FormerReader()}\n")
	write(t, f.repo, "api.go", "package root\nfunc FormerReader(){ append(values, Errorf(message)) }\n")
	base := commit(t, f.repo, "common helpers")
	write(t, f.repo, "api.go", "package root\nfunc NextReader(){ append(values, Errorf(message)) }\n")
	head := commit(t, f.repo, "rename")
	plan, err := workspace.Plan(t.Context(), f.repo, base, head, 64000, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Groups) != 1 || len(plan.Pairs) != 0 {
		t.Fatalf("small change cost %d groups, %d pairs", len(plan.Groups), len(plan.Pairs))
	}
	body, err := workspace.Packet(t.Context(), f.repo, plan.Groups[0])
	if err != nil || !strings.Contains(body, "real.go") || strings.Contains(body, "other000.lib") ||
		strings.Contains(plan.Gaps, "lexical") {
		t.Fatalf("consumer selection %v %s", err, plan.Gaps)
	}
}

func TestReviewNoWordOrBasenameEdges(t *testing.T) {
	f := newFixture(t)
	write(t, f.repo, "desktop/main.ts", "// CommonWord ExampleWord\n")
	base := commit(t, f.repo, "existing")
	for _, p := range []string{"first/main.go", "second/main.go"} {
		write(
			t,
			f.repo,
			p,
			"package main\n// CommonWord ExampleWord\nfunc ExampleWord(){}\n"+strings.Repeat("// CommonWord\n", 140),
		)
	}
	head := commit(t, f.repo, "same vocabulary")
	plan, err := workspace.Plan(t.Context(), f.repo, base, head, 1000, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Groups) < 2 || len(plan.Pairs) != 0 {
		t.Fatal("invented cross-package relation", plan.Pairs)
	}
	for _, g := range plan.Groups {
		for _, r := range g.Primary {
			if r.Change == "unchanged" {
				t.Error("irrelevant consumer", r.Path)
			}
		}
	}
}

func TestReviewChangedRegions(t *testing.T) {
	f := newFixture(t)
	write(t, f.repo, "go.mod", "module sample.dev/app\n")
	write(t, f.repo, "api/api.go", "package api\nfunc Read()int{return 1}\nfunc Unrelated(){}\n")
	write(
		t,
		f.repo,
		"client/caller.go",
		"package client\nimport x \"sample.dev/app/api\"\nfunc Caller()int{return x.Read()}\n",
	)
	write(t, f.repo, "guide.md", strings.Repeat("unrelated prose\n", 5000)+"old\n")
	base := commit(t, f.repo, "earlier")
	write(t, f.repo, "api/api.go", "package api\nfunc Read()int{return 2}\nfunc Unrelated(){}\n")
	write(t, f.repo, "guide.md", strings.Repeat("unrelated prose\n", 5000)+"changed\n")
	head := commit(t, f.repo, "small delta")
	plan, err := workspace.Plan(t.Context(), f.repo, base, head, 1000, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Groups) != 1 {
		t.Fatal("included whole guide", len(plan.Groups))
	}
	body, err := workspace.Packet(t.Context(), f.repo, plan.Groups[0])
	if err != nil || !strings.Contains(body, "func Read()") || !strings.Contains(body, "x.Read()") ||
		strings.Contains(body, "Unrelated") ||
		!strings.Contains(body, "changed") {
		t.Fatal(err, body)
	}
}

func TestTypeScriptReview(t *testing.T) {
	f := newFixture(t)
	write(t, f.repo, "api.ts", "export function readItem(){return 1}\n")
	write(t, f.repo, "app.ts", "import {readItem as use} from './api'\nexport function run(){return '🦊'+use()}\n")
	write(t, f.repo, "other.ts", "export function readItem(){return 9}\n")
	base := commit(t, f.repo, "before")
	write(t, f.repo, "api.ts", "export function readItem(){return 2}\n")
	head := commit(t, f.repo, "after")
	plan, err := workspace.Plan(t.Context(), f.repo, base, head, 64000, 20)
	if err != nil {
		t.Fatal(err)
	}
	body, err := workspace.Packet(t.Context(), f.repo, plan.Groups[0])
	if err != nil || strings.Contains(body, "other.ts") {
		t.Fatal(body, err)
	}
	if os.Getenv("ORRERY_REVIEW_TYPESCRIPT") == "" {
		if !strings.Contains(plan.Gaps, "TypeScript") && !strings.Contains(body, "use()") {
			t.Fatal("unreported index loss", plan.Gaps)
		}
	} else if !strings.Contains(body, "use()") {
		t.Fatal(body, plan.Gaps)
	}
}

func TestReviewDeclarationAffinity(t *testing.T) {
	f := newFixture(t)
	base := f.base
	pad := strings.Repeat("// example\n", 80)
	write(t, f.repo, "one.go", "package demo\nfunc A(){\n"+pad+"}\nfunc B(){\n"+pad+"}\n")
	write(t, f.repo, "two.go", "package demo\nfunc C(){A()\n"+pad+"}\nfunc D(){B()\n"+pad+"}\n")
	head := commit(t, f.repo, "two independent call chains")
	plan, err := workspace.Plan(t.Context(), f.repo, base, head, 700, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Groups) != 2 || len(plan.Pairs) != 0 {
		t.Fatal("split independent call chains by file", plan)
	}
}

func TestReviewPacketCombinesAdjacentDeclarations(t *testing.T) {
	f := newFixture(t)
	src := "package demo\nfunc A(){}\nfunc LongerName(){A()}\nfunc B(){}\n"
	write(t, f.repo, "module.go", src)
	head := commit(t, f.repo, "several declarations")
	plan, err := workspace.Plan(t.Context(), f.repo, f.base, head, 1000, 20)
	if err != nil {
		t.Fatal(err)
	}
	g := plan.Groups[0]
	order := slices.Clone(g.Primary)
	body, err := workspace.Packet(t.Context(), f.repo, g)
	if err != nil || strings.Count(body, "module.go") != 1 || !strings.Contains(body, src) ||
		!slices.Equal(g.Primary, order) {
		t.Fatal(err, body)
	}
}

func TestReviewIntegrationHistory(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	write(t, f.repo, "first", "first")
	first := commit(t, f.repo, "first update")
	write(t, f.repo, "second", "second")
	second := commit(t, f.repo, "second update")
	git(t, f.repo, "checkout", "-q", "--detach", f.base)
	write(t, f.repo, "work", "work")
	commit(t, f.repo, "work")
	git(t, f.repo, "merge", "-q", "--no-edit", first)
	git(t, f.repo, "merge", "-q", "--no-edit", second)
	head := git(t, f.repo, "rev-parse", "HEAD")
	base := func() string {
		return workspace.MergedBase(t.Context(), f.repo, "refs/heads/main", f.base, head, nil)
	}
	if got := base(); got != second {
		t.Errorf("successive upstream merges: got %s, want %s", got, second)
	}
	// The same history on an ordinary topic branch is not integration history,
	// even if main later merges it as a contribution.
	git(t, f.repo, "checkout", "-q", "-B", "main", f.base)
	if got := base(); got != f.base {
		t.Errorf("untrusted side branch: got %s", got)
	}
	git(t, f.repo, "merge", "-q", "--no-ff", "--no-edit", second)
	if got := base(); got != f.base {
		t.Errorf("topic also merged into main: got %s", got)
	}
}
