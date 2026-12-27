package guidance_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/delivery/guidance"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

type project struct {
	t   *testing.T
	dir string
}

func newProject(t *testing.T, files map[string]string) project {
	t.Helper()
	p := project{t: t, dir: t.TempDir()}
	p.git("init", "-q", "-b", "main")
	p.commit("main", files)
	return p
}

func (p project) git(args ...string) string {
	p.t.Helper()
	cmd := exec.CommandContext(p.t.Context(), "git", args...)
	cmd.Dir = p.dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Example", "GIT_AUTHOR_EMAIL=author@example.test",
		"GIT_COMMITTER_NAME=Example", "GIT_COMMITTER_EMAIL=author@example.test")
	out, err := cmd.CombinedOutput()
	if err != nil {
		p.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit writes files on a branch, which starts at the current commit when it is new. Empty content removes a file.
func (p project) commit(branch string, files map[string]string) string {
	p.t.Helper()
	if p.git("branch", "--show-current") != branch {
		if exec.CommandContext(p.t.Context(), "git", "-C", p.dir, "rev-parse", "-q", "--verify", branch).Run() == nil {
			p.git("checkout", "-q", branch)
		} else {
			p.git("checkout", "-qb", branch)
		}
	}
	for name, content := range files {
		file := filepath.Join(p.dir, name)
		if content == "" {
			p.git("rm", "-q", name)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			p.t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			p.t.Fatal(err)
		}
	}
	p.git("add", "-A")
	p.git("commit", "-q", "--allow-empty", "-m", "Edit "+branch)
	return p.git("rev-parse", "HEAD")
}

func (p project) choose(r guidance.Request) *v1.ReleaseGuidance {
	p.t.Helper()
	r.Repository = p.dir
	out, err := guidance.Select(p.t.Context(), r)
	if err != nil {
		p.t.Fatal(err)
	}
	return out
}

func document(g *v1.ReleaseGuidance, name string) *v1.GuidanceDocument {
	for _, d := range g.GetDocuments() {
		if d.Path == name {
			return d
		}
	}
	return nil
}

const runbook = "docs/deploy.md"

// Each document takes the version that changed since the common base. The age of a branch decides nothing.
func TestSelectPerDocument(t *testing.T) {
	t.Parallel()
	guide := "Read the [runbook](../docs/deploy.md#rollout).\n"
	for _, c := range []struct {
		name                 string
		base, main, branch   map[string]string
		path, source, reason string
		text                 string
	}{
		{
			name: "stale branch", base: map[string]string{guidance.Guide: guide, runbook: "Push to stage.\n"},
			main:   map[string]string{runbook: "Dispatch stage.\n"},
			branch: map[string]string{"app": "feature\n"},
			path:   runbook, source: guidance.Main, reason: "the integration branch", text: "Dispatch stage.\n",
		},
		{
			name: "guide introduced by the branch", base: map[string]string{"app": "one\n"},
			main:   map[string]string{"other": "two\n"},
			branch: map[string]string{guidance.Guide: "Run deploy.\n"},
			path:   guidance.Guide, source: guidance.Branch, reason: "introduced", text: "Run deploy.\n",
		},
		{
			name:   "newer procedure on the branch",
			base:   map[string]string{guidance.Guide: guide, runbook: "Push to stage.\n"},
			main:   map[string]string{"unrelated": "newer commit\n"},
			branch: map[string]string{runbook: "Use blue and green.\n"},
			path:   runbook, source: guidance.Branch, reason: "the shipped revision", text: "Use blue and green.\n",
		},
		{
			name:   "conflicting edits",
			base:   map[string]string{guidance.Guide: guide, runbook: "Push to stage.\n"},
			main:   map[string]string{runbook: "Dispatch stage.\n"},
			branch: map[string]string{runbook: "Use blue and green.\n"},
			path:   runbook, source: guidance.Undecided, reason: "both revisions changed",
		},
		{
			name:   "same edit on both",
			base:   map[string]string{guidance.Guide: guide, runbook: "Push to stage.\n"},
			main:   map[string]string{runbook: "Dispatch stage.\n"},
			branch: map[string]string{runbook: "Dispatch stage.\n", "app": "feature\n"},
			path:   runbook, source: guidance.Both, reason: "agree", text: "Dispatch stage.\n",
		},
		{
			name:   "removed from main",
			base:   map[string]string{guidance.Guide: guide, runbook: "Push to stage.\n"},
			main:   map[string]string{runbook: ""},
			branch: map[string]string{"app": "feature\n"},
			path:   runbook, source: guidance.Main, reason: "removed",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, c.base)
			base := p.git("rev-parse", "HEAD")
			branch := p.commit("feature", c.branch)
			main := p.commit("main", c.main)
			got := p.choose(guidance.Request{Shipped: branch})
			if got.Integration != "refs/heads/main" || got.Main != main || got.Shipped != branch || got.Base != base {
				t.Fatalf("compared other revisions: %v", got)
			}
			d := document(got, c.path)
			if d.GetSource() != c.source || !strings.Contains(d.GetReason(), c.reason) ||
				d.GetEffective().GetText() != c.text {
				t.Fatalf("got %v, want %s because of %q", d, c.source, c.reason)
			}
			if c.source == guidance.Undecided && (d.Main.Text != "Dispatch stage.\n" ||
				d.Branch.Text != "Use blue and green.\n" || d.Main.Revision != main || d.Branch.Revision != branch) {
				t.Fatalf("a choice needs both versions and where they came from: %v", d)
			}
		})
	}
}

// A decision holds for the two versions it was made about, and is asked for again when either of them changes.
func TestDecisionCoversItsVersions(t *testing.T) {
	t.Parallel()
	p := newProject(t, map[string]string{guidance.Guide: "Push.\n"})
	branch := p.commit("feature", map[string]string{guidance.Guide: "Use blue and green.\n"})
	p.commit("main", map[string]string{guidance.Guide: "Dispatch.\n"})
	r := guidance.Request{Shipped: branch, Decision: &guidance.Decision{
		Path: guidance.Guide, Text: "Dispatch blue, then green.\n", Reason: "The workflow accepts a color",
	}}
	first := p.choose(r)
	d := document(first, guidance.Guide)
	if d.Source != guidance.Reconciled || d.Effective.Text != "Dispatch blue, then green.\n" ||
		d.Reason != "The workflow accepts a color" || d.Main.Text != "Dispatch.\n" {
		t.Fatalf("the choice should keep its reason and both versions: %v", d)
	}
	p.commit("main", map[string]string{"unrelated": "x\n"})
	next := guidance.Request{Shipped: branch, Earlier: []*v1.ReleaseGuidance{first}}
	again := p.choose(next)
	if changed := guidance.Changed(first, again); len(changed) != 0 || again.Main == first.Main {
		t.Fatalf("an unrelated commit changed %v", changed)
	}
	p.commit("main", map[string]string{guidance.Guide: "Dispatch twice.\n"})
	later := p.choose(next)
	if d = document(later, guidance.Guide); d.Source != guidance.Undecided {
		t.Fatalf("an old decision covers a version nobody read: %v", d)
	}
	if changed := guidance.Changed(first, later); !slices.Equal(changed, []string{guidance.Guide}) {
		t.Fatalf("changed %v", changed)
	}
	for _, bad := range []guidance.Decision{
		{Path: guidance.Guide, Use: guidance.Main},
		{Path: guidance.Guide, Reason: "no version"},
		{Path: guidance.Guide, Reason: "both", Use: guidance.Main, Text: "text"},
		{Path: "elsewhere.md", Reason: "not selected", Use: guidance.Main},
	} {
		if _, err := guidance.Select(t.Context(), guidance.Request{
			Repository: p.dir, Shipped: branch, Decision: &bad,
		}); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

// Links bring in what the guide relies on, one step deep. The shipping policy decides and never advises.
func TestLinkedInstructions(t *testing.T) {
	t.Parallel()
	p := newProject(t, map[string]string{
		guidance.Guide: "[run](../docs/deploy.md) [flow](/.github/workflows/deploy.yml) [policy](shipping.json) " +
			"[web](https://example.test/x) [here](#top) [gone](../missing.md) [all](../docs) [out](../../up.md)\n\n" +
			"[ref]: ../docs/recover%20me.md\n",
		runbook:                        "See [more](more.md). token=" + "ghp_" + strings.Repeat("a", 36) + "\n",
		"docs/more.md":                 "More.\n",
		"docs/recover me.md":           "Recover.\n",
		".github/workflows/deploy.yml": "on: push\n",
		".orrery/shipping.json":        "{}\n",
		"RELEASE.md":                   "Announce.\n",
		"docs/logo.png":                "\x89PNG\x00\n",
	})
	got := p.choose(guidance.Request{Include: []string{"RELEASE.md", "docs/logo.png"}})
	names := make([]string, 0, len(got.Documents))
	for _, d := range got.Documents {
		names = append(names, d.Path+" "+d.Source)
	}
	want := []string{
		guidance.Guide + " both", "RELEASE.md both", "docs/logo.png both", runbook + " both",
		".github/workflows/deploy.yml both", "missing.md missing", "docs/recover me.md both",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("selected %q, want %q", names, want)
	}
	if d := document(got, runbook); d.LinkedFrom != guidance.Guide || strings.Contains(d.Effective.Text, "ghp_") {
		t.Errorf("want the source of the link and no credential: %v", d)
	}
	if d := document(got, "docs/logo.png"); d.Effective.Text != "" || d.Effective.Blob == "" {
		t.Errorf("a file that is not text keeps its identity only: %v", d)
	}
	for _, name := range []string{"../up.md", ".orrery/shipping.json", "absent.md"} {
		_, err := guidance.Select(t.Context(), guidance.Request{Repository: p.dir, Include: []string{name}})
		if err == nil {
			t.Errorf("included %s", name)
		}
	}
}

// A linked text is bounded. Its Git identity stays whole, and the cut is said in the text itself.
func TestLinkedTextIsCut(t *testing.T) {
	t.Parallel()
	// Valid UTF-8 of roughly 270 KiB, so that the bound falls inside a multi-byte character as often as not.
	big := strings.Repeat("é changelog line\n", 4<<10)
	big += strings.Repeat("tail\n", 40<<10)
	p := newProject(t, map[string]string{
		guidance.Guide: "[log](../CHANGELOG.md)\n",
		"CHANGELOG.md": big,
	})
	got := p.choose(guidance.Request{})
	d := document(got, "CHANGELOG.md")
	if d == nil {
		t.Fatal("the linked file was not selected")
	}
	if d.Effective.GetBlob() == "" || d.Effective.GetDigest() == "" {
		t.Errorf("a cut text keeps its blob and digest: %v", d.Effective)
	}
	if n := len(d.Effective.GetText()); n > 64<<10 {
		t.Errorf("text is %d bytes, want at most 64 KiB", n)
	}
	if !strings.Contains(d.Effective.GetText(), "cut") ||
		!strings.Contains(d.Effective.GetText(), d.Effective.GetBlob()) {
		t.Errorf("the text does not say it was cut or name its blob")
	}
	if !utf8.ValidString(d.Effective.GetText()) {
		t.Errorf("a cut split a character")
	}
	again := p.choose(guidance.Request{})
	if document(again, "CHANGELOG.md").Effective.GetDigest() != d.Effective.GetDigest() {
		t.Errorf("the same file gives a different digest")
	}
}

// A reconciled text is the Shipper's own; it is refused rather than cut.
func TestReconciledTextIsNotCut(t *testing.T) {
	t.Parallel()
	p := newProject(t, map[string]string{guidance.Guide: "Deploy.\n"})
	_, err := guidance.Select(t.Context(), guidance.Request{
		Repository: p.dir,
		Decision: &guidance.Decision{
			Path: guidance.Guide, Text: strings.Repeat("x", 65<<10), Reason: "too long on purpose",
		},
	})
	if err == nil {
		t.Errorf("an oversize reconciled text was accepted")
	}
}

// The integration branch is what the project publishes to, not what a checkout happens to be on.
func TestIntegrationBranch(t *testing.T) {
	t.Parallel()
	origin := newProject(t, map[string]string{guidance.Guide: "Old.\n"})
	origin.git("branch", "-m", "trunk")
	p := project{t: t, dir: filepath.Join(t.TempDir(), "clone")}
	origin.git("clone", "-q", origin.dir, p.dir)
	origin.commit("trunk", map[string]string{guidance.Guide: "Published.\n"})
	p.git("fetch", "-q")
	p.git("checkout", "-qb", "feature")
	got := p.choose(guidance.Request{Shipped: "HEAD"})
	if got.Integration != "refs/remotes/origin/trunk" ||
		document(got, guidance.Guide).Effective.Text != "Published.\n" {
		t.Fatalf("a stale local branch decided: %v", got)
	}
	p.git("branch", "-f", "trunk", "origin/trunk")
	local := p.commit("trunk", map[string]string{guidance.Guide: "Merged here.\n"})
	if got = p.choose(
		guidance.Request{Shipped: "feature"},
	); got.Integration != "refs/heads/trunk" ||
		got.Main != local {
		t.Fatalf("a local branch that contains the published one is current: %v", got)
	}
	got = p.choose(guidance.Request{Shipped: "feature", Integration: "refs/heads/feature"})
	if got.Main != got.Shipped {
		t.Fatalf("a named branch decides: %v", got)
	}
	none := newProject(t, map[string]string{"app": "x\n"})
	none.git("branch", "-m", "odd")
	if got = none.choose(guidance.Request{}); got.Integration != "" || got.Main == "" || len(got.Documents) != 0 {
		t.Fatalf("a project without a guide is answered with what was compared: %v", got)
	}
}

// A proposal is a patch that somebody else can apply. The repository stays as it was.
func TestProposalIsAPatch(t *testing.T) {
	t.Parallel()
	p := newProject(t, map[string]string{runbook: "Deploy.\n"})
	for _, proposed := range []string{
		"# Delivery\n\nRead the [runbook](../docs/deploy.md) and [gone](../gone.md).",
		"# Delivery\n\nRead the [runbook](../docs/deploy.md).\n",
	} {
		head := p.git("rev-parse", "HEAD")
		got, err := guidance.Propose(t.Context(), p.dir, head, "", proposed)
		if err != nil {
			t.Fatal(err)
		}
		if status := p.git("status", "--porcelain"); status != "" || got.Revision != head {
			t.Fatalf("a proposal wrote %s", status)
		}
		if want := strings.Contains(proposed, "gone"); (len(got.Unresolved) == 1) != want {
			t.Fatalf("unresolved %v", got.Unresolved)
		}
		file := filepath.Join(t.TempDir(), "patch")
		if err = os.WriteFile(file, []byte(got.Patch), 0o600); err != nil {
			t.Fatal(err)
		}
		p.git("apply", "--index", file)
		p.git("commit", "-qm", "Guide")
		if text := p.git("show", "HEAD:"+guidance.Guide); text != strings.TrimSpace(proposed) {
			t.Fatalf("the patch gave %q:\n%s", text, got.Patch)
		}
	}
	// A project can keep its guide elsewhere and track a link to it. The patch changes the file, not the link.
	p.git("mv", guidance.Guide, "docs/delivery.md")
	if err := os.Symlink("../docs/delivery.md", filepath.Join(p.dir, guidance.Guide)); err != nil {
		t.Fatal(err)
	}
	p.git("add", "-A")
	p.git("commit", "-qm", "Move the guide")
	got, err := guidance.Propose(t.Context(), p.dir, "HEAD", "", "# Elsewhere\n")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "patch")
	if err = os.WriteFile(file, []byte(got.Patch), 0o600); err != nil {
		t.Fatal(err)
	}
	p.git("apply", "--index", file)
	if text := p.git("show", ":docs/delivery.md"); got.Path != "docs/delivery.md" || text != "# Elsewhere" {
		t.Fatalf("the patch for %s gave %q:\n%s", got.Path, text, got.Patch)
	}
	if _, err := guidance.Propose(t.Context(), p.dir, "HEAD", "../outside", "text"); err == nil {
		t.Fatal("proposed a file outside the repository")
	}
}
