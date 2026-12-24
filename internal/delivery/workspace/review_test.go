package workspace_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
)

func TestReviewPackets(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	write(t, f.repo, "gone.xyz", "def removedReader()\n")
	write(t, f.repo, "caller.xyz", "removedReader()\n")
	base := commit(t, f.repo, "earlier")
	if err := os.Remove(filepath.Join(f.repo, "gone.xyz")); err != nil {
		t.Fatal(err)
	}
	pad := strings.Repeat("// padding\n", 175)
	write(t, f.repo, "src/api.go", "func PublicRead(){}\nfunc PublicWrite(){}\n"+pad)
	write(t, f.repo, "tests/api_test.go", "func TestAPI(){PublicRead()}\n")
	write(t, f.repo, "app/run.xx", "PublicRead()\nPublicWrite()\n"+pad)
	head := commit(t, f.repo, "delta")
	write(t, f.repo, "src/api.go", "stale workspace")
	plan, err := workspace.Plan(t.Context(), f.repo, base, head, 1000, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Groups) != 2 || len(plan.Pairs) != 1 || !strings.Contains(plan.Gaps, "lexical") {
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
		if err != nil || !strings.Contains(body, "func PublicRead") || !strings.Contains(body, "PublicWrite()\n") {
			t.Fatal(err, body)
		}
		if strings.Contains(body, "src/api.go [added]") && !strings.Contains(body, "TestAPI") {
			t.Fatal("split test")
		}
		all += body
	}
	for _, want := range []string{"gone.xyz [deleted]", "caller.xyz [unchanged]", "TestAPI"} {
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
	write(t, f.repo, "old.lang", "export function FormerReader(){}\n")
	write(t, f.repo, "consumer.lang", "FormerReader()\n")
	write(t, f.repo, "other.lang", "export function Unrelated(){}\n")
	base := commit(t, f.repo, "interface")
	write(t, f.repo, "old.lang", "export function NewReader(){}\n")
	head := commit(t, f.repo, "replace")
	plan, err := workspace.Plan(t.Context(), f.repo, base, head, 64000, 0)
	if err != nil {
		t.Fatal(err)
	}
	body, err := workspace.Packet(t.Context(), f.repo, plan.Groups[0])
	if err != nil || !strings.Contains(body, "consumer.lang") || strings.Contains(body, "other.lang") ||
		!strings.Contains(plan.Markers, "@@") {
		t.Fatal(body, err)
	}
}

func TestReviewAssemblyOnlyNewScope(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	write(t, f.repo, "early.lib", "export function StableReader(){}\n")
	prior := commit(t, f.repo, "accepted")
	write(t, f.repo, "new.lib", "StableReader()\n")
	head := commit(t, f.repo, "assembly")
	plan, err := workspace.Plan(t.Context(), f.repo, f.base, head, 64000, 20, prior)
	if err != nil {
		t.Fatal(err)
	}
	body, err := workspace.Packet(t.Context(), f.repo, plan.Groups[0])
	if err != nil || !strings.Contains(body, "early.lib [unchanged]") || !strings.Contains(body, "new.lib [added]") {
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
	write(t, f.repo, "real.lib", "FormerReader()\n")
	write(t, f.repo, "api.lib", "func FormerReader(){ append(values, Errorf(message)) }\n")
	base := commit(t, f.repo, "common helpers")
	write(t, f.repo, "api.lib", "func NextReader(){ append(values, Errorf(message)) }\n")
	head := commit(t, f.repo, "rename")
	plan, err := workspace.Plan(t.Context(), f.repo, base, head, 64000, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Groups) != 1 || len(plan.Pairs) != 0 {
		t.Fatalf("small change cost %d groups, %d pairs", len(plan.Groups), len(plan.Pairs))
	}
	body, err := workspace.Packet(t.Context(), f.repo, plan.Groups[0])
	if err != nil || !strings.Contains(body, "real.lib") || strings.Contains(body, "other000.lib") ||
		!strings.Contains(plan.Gaps, "common") {
		t.Fatalf("consumer selection %v %s", err, plan.Gaps)
	}
}
