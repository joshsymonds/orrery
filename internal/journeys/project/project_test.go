package project_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	projectFile = ".orrery/project.toml"
	checkGate   = "check"
	namedTest   = "TestGreeting"
	// renamedTest replaces namedTest in a candidate whose package stays green without the named witness.
	renamedTest = "TestSalutation"
	proofHost   = "journey-host"
	attempt     = "journey-attempt"
)

func TestFilesAreAControlledTinyProject(t *testing.T) {
	t.Parallel()
	files := project.Files()
	for _, name := range []string{
		"go.mod", "main.go", "greeting.go", "greeting_test.go",
		projectFile, proof.DeclarationPath, proof.StagePolicyPath, ".orrery/workflows/epic.yaml",
	} {
		if _, ok := files[name]; !ok {
			t.Errorf("Files has no %s", name)
		}
	}
	home := os.Getenv("HOME")
	for name, content := range files {
		if !fs.ValidPath(name) || name == "." || strings.ContainsRune(name, '\\') ||
			slices.Contains(strings.Split(name, "/"), ".git") {
			t.Errorf("uncontrolled path %q", name)
		}
		for _, foreign := range []string{"github.com/joshsymonds/orrery", "nix-config", home} {
			if len(foreign) > 1 && strings.Contains(content, foreign) {
				t.Errorf("%s refers to %q outside the fixture", name, foreign)
			}
		}
	}
	mod := strings.Split(files["go.mod"], "\n")
	if !slices.Contains(mod, "module journey.local/greeting") {
		t.Errorf("go.mod does not declare module journey.local/greeting:\n%s", files["go.mod"])
	}
	for _, line := range mod {
		if strings.HasPrefix(strings.TrimSpace(line), "require") {
			t.Errorf("go.mod requires a module, which an offline world cannot fetch: %q", line)
		}
	}
	if !strings.Contains(files["greeting_test.go"], "func "+namedTest+"(t *testing.T)") {
		t.Errorf("greeting_test.go does not declare %s", namedTest)
	}
	if project.Fixed == files["greeting.go"] {
		t.Error("Fixed leaves greeting.go unchanged")
	}
	files["greeting.go"] = project.Fixed
	if project.Files()["greeting.go"] == project.Fixed {
		t.Error("Files shares its map between callers")
	}
}

// The seeded defect fails the named test until the writer replaces greeting.go with Fixed, and nothing else.
func TestNamedTestFailsUntilGreetingIsFixed(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	files := project.Files()
	before, _ := w.checkout(t, files)
	files["greeting.go"] = project.Fixed
	after, _ := w.checkout(t, files)
	if action, err := w.namedTest(t, before); action != "fail" || !exited(err) {
		t.Errorf("before the fix %s ended %q: %v", namedTest, action, err)
	}
	if action, err := w.namedTest(t, after); action != "pass" || err != nil {
		t.Errorf("after the fix %s ended %q: %v", namedTest, action, err)
	}
}

// namedTest runs only the named test with go test -json and returns the action that ended it.
func (w *world) namedTest(t *testing.T, dir string) (string, error) {
	t.Helper()
	out, err := w.run(t, dir, "go", "test", "-count=1", "-json", "-run", "^"+namedTest+"$", ".")
	action := ""
	for line := range strings.Lines(out) {
		var event struct{ Action, Test string }
		if json.Unmarshal([]byte(line), &event) == nil && event.Test == namedTest &&
			slices.Contains([]string{"pass", "fail", "skip"}, event.Action) {
			action = event.Action
		}
	}
	return action, err
}

func TestProgramPrintsTheGreeting(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	files := project.Files()
	before, _ := w.checkout(t, files)
	files["greeting.go"] = project.Fixed
	after, _ := w.checkout(t, files)
	for dir, want := range map[string]string{before: "before\n", after: "hello\n"} {
		if out, err := w.run(t, dir, "go", "run", "."); err != nil || out != want {
			t.Errorf("go run . printed %q, want %q: %v", out, want, err)
		}
	}
}

// The check gate is a real gate: it fails on the seeded defect, passes once fixed, and records each run.
func TestCheckGateFailsUntilGreetingIsFixed(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	files := project.Files()
	gate := projectGate(t, files)
	before, _ := w.checkout(t, files)
	files["greeting.go"] = project.Fixed
	after, _ := w.checkout(t, files)
	for _, c := range []struct {
		dir  string
		pass bool
	}{{before, false}, {after, true}} {
		prior := w.effects(t)
		if c.pass {
			w.must(t, c.dir, gate.Argv...)
		} else {
			w.refused(t, c.dir, gate.Argv...)
		}
		ran := invoked(w.since(t, prior), gate.Argv)
		if len(ran) != 1 || !sameDir(t, ran[0].dir, c.dir) || ran[0].env["HOME"] != w.home {
			t.Errorf(
				"gate %q in %s recorded %+v, want one invocation there with the world's HOME",
				gate.Argv,
				c.dir,
				ran,
			)
		}
	}
}

func projectGate(t *testing.T, files map[string]string) gates.Gate {
	t.Helper()
	all, err := gates.ParseProject(projectFile, []byte(files[projectFile]))
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(all, func(g gates.Gate) bool { return g.Name == checkGate })
	if i < 0 {
		t.Fatalf("%s defines no %q gate", projectFile, checkGate)
	}
	return all[i]
}

// config is the tiny project's configuration as Orrery's production readers return it at one commit.
type config struct {
	files  map[string]string
	gates  []gates.Gate
	gate   gates.Gate
	env    []string
	steps  []store.EpicReleaseStep
	then   string
	pin    *proof.Pin
	policy proof.StagePolicy
}

func (w *world) config(t *testing.T, repo, commit string) config {
	t.Helper()
	ctx := t.Context()
	c := config{files: project.Files()}
	var err error
	if c.gates, err = gates.ParseProject(projectFile, []byte(c.files[projectFile])); err != nil {
		t.Fatal(err)
	}
	c.gate = projectGate(t, c.files)
	// enginehost reads [release.commands] env without exporting it. ProjectReleaseSteps below parses and refuses a
	// malformed env through that same reader, so this decode only extracts the words it accepted.
	var doc struct {
		Release struct {
			Commands struct {
				Env []string `toml:"env"`
			} `toml:"commands"`
		} `toml:"release"`
	}
	if _, err = toml.Decode(c.files[projectFile], &doc); err != nil {
		t.Fatal(err)
	}
	c.env = doc.Release.Commands.Env
	var found bool
	host := &hostexec.Local{Environ: w.env}
	if c.steps, c.then, found, err = enginehost.ProjectReleaseSteps(ctx, host, repo, commit); err != nil || !found {
		t.Fatalf("release steps found=%v: %v", found, err)
	}
	reader := blobs{w: w}
	c.pin, err = proof.Resolve(ctx, reader, proof.ResolveRequest{
		Repository: repo, Host: proofHost, Base: commit, Authority: "journey owner",
	})
	if err != nil || c.pin == nil {
		t.Fatalf("proof declaration %v: %v", c.pin, err)
	}
	object, data, found, err := reader.ReadProofBlob(ctx, repo, proofHost, commit, proof.StagePolicyPath)
	if err != nil || !found {
		t.Fatalf("stage policy found=%v: %v", found, err)
	}
	stages, err := proof.PinStages(c.pin, object, data)
	if err != nil {
		t.Fatal(err)
	}
	if c.policy, err = stages.Policy(c.pin); err != nil {
		t.Fatalf("stage policy: %v", err)
	}
	return c
}

// requireScript requires argv to start with a relative path to a fixture script, never a bare name looked up on PATH.
func requireScript(t *testing.T, files map[string]string, argv []string) {
	t.Helper()
	if len(argv) == 0 || !strings.Contains(argv[0], "/") || path.IsAbs(argv[0]) {
		t.Errorf("argv %q does not start with a relative path", argv)
		return
	}
	if !strings.HasPrefix(files[path.Clean(argv[0])], "#!") {
		t.Errorf("argv %q does not start with a fixture script", argv)
	}
}

// named returns the recipe, obligation and witness that prove the named Go test: the only witness whose member's
// selector names it.
func (c config) named(t *testing.T) (proof.Recipe, proof.Obligation, proof.Witness) {
	t.Helper()
	type hit struct {
		recipe     proof.Recipe
		obligation proof.Obligation
		witness    proof.Witness
	}
	var hits []hit
	for _, o := range c.pin.Effective.Obligations {
		i := slices.IndexFunc(c.pin.Effective.Recipes, func(r proof.Recipe) bool { return r.ID == o.Recipe })
		for _, wit := range o.Witnesses {
			for _, m := range c.pin.Effective.Recipes[i].Members {
				if m.ID == wit.Member && strings.Contains(m.Selector, namedTest) {
					hits = append(hits, hit{c.pin.Effective.Recipes[i], o, wit})
				}
			}
		}
	}
	if len(hits) != 1 {
		t.Fatalf("%d witnesses name %s, want one", len(hits), namedTest)
	}
	if len(hits[0].recipe.Discovery) != 1 {
		t.Fatalf(
			"recipe %s has %d discoveries; orreryd runs exactly one",
			hits[0].recipe.ID,
			len(hits[0].recipe.Discovery),
		)
	}
	return hits[0].recipe, hits[0].obligation, hits[0].witness
}

// publication returns the release's one explicit publication: its only command step.
func (c config) publication(t *testing.T) store.EpicReleaseStep {
	t.Helper()
	var commands []store.EpicReleaseStep
	for _, s := range c.steps {
		if s.Kind == releasestep.KindCommand {
			commands = append(commands, s)
		}
	}
	if len(commands) != 1 {
		t.Fatalf("%d command release steps, want one publication", len(commands))
	}
	return commands[0]
}

func TestProjectConfigReadsWithProductionReaders(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	repo, head := w.checkout(t, project.Files())
	c := w.config(t, repo, head)

	// The check gate's limit identifies it: no engine default and no other limit in the project shares it.
	limit := c.gate.Limit
	if limit <= 0 || limit == releasestep.DefaultCommandLimit {
		t.Errorf("gate %q limit %v is not distinctive", checkGate, limit)
	}
	for _, g := range c.gates {
		if g.Name != checkGate && g.Limit == limit {
			t.Errorf("gate %q shares the check gate's limit %v", g.Name, limit)
		}
	}
	for _, s := range c.steps {
		if time.Duration(s.Params.Limit)*time.Second == limit {
			t.Errorf("release step %q shares the check gate's limit %v", s.Step, limit)
		}
	}
	requireScript(t, c.files, c.gate.Argv)

	// The pinned command environment is a fixture script, as orreryd requires its first word to be a path.
	if len(c.env) == 0 {
		t.Error("project file pins no [release.commands] env")
	}
	requireScript(t, c.files, c.env)

	// The release pushes main and publishes once by the project's own command, all to a private origin.
	pushes := 0
	for _, s := range c.steps {
		switch s.Kind {
		case releasestep.KindPushMain:
			pushes++
			if s.Params.Branch != "main" {
				t.Errorf("push-main step pushes %q, want main", s.Params.Branch)
			}
		case releasestep.KindCommand:
		default:
			t.Errorf(
				"release step %q has kind %q; the fixture releases only by push-main and its command",
				s.Step,
				s.Kind,
			)
		}
	}
	if pushes != 1 {
		t.Errorf("%d push-main steps, want one", pushes)
	}
	pub := c.publication(t)
	for _, argv := range [][]string{pub.Params.Run, pub.Params.Check} {
		if len(argv) <= len(c.env) || !slices.Equal(argv[:len(c.env)], c.env) {
			t.Error("release action must explicitly invoke the reviewed environment")
		}
		requireScript(t, c.files, argv)
		if !slices.ContainsFunc(argv, func(s string) bool { return strings.Contains(s, releasestep.CandidateSlot) }) {
			t.Errorf("publication argv %q does not name the candidate", argv)
		}
	}
	if strings.TrimSpace(c.then) == "" {
		t.Error("release states no then for the judge")
	}

	// The named Go test is proved by the project's own recipe in the Go proof format, at release and fulfillment.
	recipe, obligation, _ := c.named(t)
	if d := recipe.Discovery[0]; d.Kind != "go" || d.Format != "proofproject/v1" || !d.Required {
		t.Errorf("discovery %+v is not a required go discovery in proofproject/v1", d)
	}
	requireScript(t, c.files, recipe.Argv)
	requireScript(t, c.files, recipe.Discovery[0].Argv)
	if !obligation.Scope.Required {
		t.Errorf("obligation %s is not required", obligation.ID)
	}
	if !c.gate.Always || len(c.policy.Bindings) != 2 {
		t.Errorf("want a mandatory check and exactly two proof stages, got %+v and %+v", c.gate, c.policy.Bindings)
	}
	for _, stage := range []string{"release", "fulfillment"} {
		if !slices.ContainsFunc(c.policy.Bindings, func(b proof.StageBinding) bool {
			return b.Stage == stage && b.Gate == "" && b.Scope.Required && slices.Contains(b.Scope.Phases, "claim") &&
				slices.ContainsFunc(
					b.Scope.Phases,
					func(p string) bool { return slices.Contains(obligation.Scope.Phases, p) },
				)
		}) {
			t.Errorf("%s must prove both the accepted claim and %s", stage, obligation.ID)
		}
	}
}

// The publication command is not a no-op: its check fails until its run changes the private origin, and holds only
// for the published candidate.
func TestPublicationChangesThePrivateOrigin(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	repo, candidate := w.checkout(t, project.Files())
	c := w.config(t, repo, candidate)
	pub := c.publication(t)
	origin := filepath.Join(t.TempDir(), "origin.git")
	w.must(t, repo, "git", "init", "-q", "--bare", "-b", "main", origin)
	w.must(t, repo, "git", "remote", "add", "origin", origin)
	w.must(t, repo, "git", "push", "-q", "origin", "main")
	slot := func(argv []string, commit string) []string {
		out := make([]string, len(argv))
		for i, s := range argv {
			out[i] = strings.ReplaceAll(s, releasestep.CandidateSlot, commit)
		}
		return out
	}
	run, check := slot(pub.Params.Run, candidate), slot(pub.Params.Check, candidate)
	prior := w.effects(t)
	refs := w.refs(t, origin)

	w.refused(t, repo, check...)
	w.must(t, repo, run...)
	w.must(t, repo, check...)

	published := false
	for name, target := range w.refs(t, origin) {
		if !slices.Equal(refs[name], target) && slices.Contains(target, candidate) {
			published = true
		}
	}
	if !published {
		t.Errorf("publication left no new or moved ref at %s in the origin", candidate)
	}
	next := w.commit(t, repo, "unpublished")
	w.must(t, repo, "git", "push", "-q", "origin", "main")
	w.refused(t, repo, slot(pub.Params.Check, next)...)

	fresh := w.since(t, prior)
	if n := len(invoked(fresh, run)); n != 1 {
		t.Errorf("publication ran %d times, want once", n)
	}
	if n := len(invoked(fresh, check)); n != 2 {
		t.Errorf("publication check for the candidate ran %d times, want twice", n)
	}
}

// refs returns each ref of a repository with the object it names and, for a tag, the object it peels to.
func (w *world) refs(t *testing.T, repo string) map[string][]string {
	t.Helper()
	out := w.must(t, repo, "git", "for-each-ref", "--format=%(refname) %(objectname) %(*objectname)")
	refs := map[string][]string{}
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		refs[fields[0]] = fields[1:]
	}
	return refs
}

// proofWorld is a repository whose base holds the seeded defect, followed by the writer's fix and then a commit that
// renames the named test so its package stays green without the named witness.
type proofWorld struct {
	*world
	c                          config
	repo, base, fixed, renamed string
	trees                      map[string]string
}

func newProofWorld(t *testing.T) proofWorld {
	t.Helper()
	w := newWorld(t)
	repo, base := w.checkout(t, project.Files())
	p := proofWorld{world: w, c: w.config(t, repo, base), repo: repo, base: base, trees: make(map[string]string)}
	writeFiles(t, repo, map[string]string{"greeting.go": project.Fixed})
	p.fixed = w.commit(t, repo, "writer fix")
	renamed := strings.ReplaceAll(project.Files()["greeting_test.go"], namedTest, renamedTest)
	writeFiles(t, repo, map[string]string{"greeting_test.go": renamed})
	p.renamed = w.commit(t, repo, "named witness renamed")
	return p
}

// request is the discovery request orreryd sends for candidate: every witness of the named recipe in the named
// obligation's first phase, with the named test approved for the named witness.
func (p proofWorld) request(t *testing.T, candidate string) proof.RecipeRequest {
	t.Helper()
	recipe, obligation, witness := p.c.named(t)
	phase := obligation.Scope.Phases[0]
	manifest := &v1.ProofRecord_Manifest{
		DeclarationSha256: p.c.pin.SHA256,
		Recipe:            recipe.ID,
		Directory:         recipe.Directory,
		Argv:              recipe.Argv,
		Coverage:          &v1.ProofRecord_Coverage{Basis: p.base, Kind: phase},
	}
	digest, err := proof.ManifestDigest(manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Digest = digest
	var expected []proof.RecipeExpected
	for _, o := range p.c.pin.Effective.Obligations {
		if o.Recipe != recipe.ID || !slices.Contains(o.Scope.Phases, phase) {
			continue
		}
		for _, wit := range o.Witnesses {
			item := proof.RecipeExpected{Obligation: o.ID, Member: wit.Member, Witness: wit.ID}
			if o.ID == obligation.ID && wit.ID == witness.ID {
				item.Tests = []string{namedTest}
			}
			expected = append(expected, item)
		}
	}
	return proof.RecipeRequest{
		Version:           proof.Version,
		Pin:               *p.c.pin,
		DeclarationSHA256: p.c.pin.SHA256,
		Base:              p.base,
		Candidate:         candidate,
		Phase:             phase,
		Expected:          expected,
		Manifest:          manifest,
	}
}

// discover runs the discovery with env, checks its result as orreryd checks a selection, and returns the exchange
// directory and the execution request orreryd would build from it.
func (p proofWorld) discover(t *testing.T, req proof.RecipeRequest, env []string) (string, proof.RecipeRequest) {
	t.Helper()
	recipe, obligation, witness := p.c.named(t)
	dir, err := p.exchange(t, p.repo, req, env, recipe.Discovery[0].Argv)
	if err != nil {
		t.Fatal(err)
	}
	res := readResult(t, dir)
	if res.Version != proof.Version || res.Phase != req.Phase || res.DeclarationSHA256 != req.DeclarationSHA256 ||
		res.Manifest == nil || res.Observation != nil {
		t.Fatalf("discovery answered %+v for phase %s", res, req.Phase)
	}
	m := res.Manifest
	tree := p.must(t, p.repo, "git", "rev-parse", req.Candidate+"^{tree}")
	p.trees[req.Candidate] = tree
	if m.Tree != tree || m.GetCoverage().GetBasis() != req.Base || m.Coverage.Kind != req.Phase {
		t.Errorf("manifest tree %s basis %s kind %s, want %s %s %s",
			m.Tree, m.GetCoverage().GetBasis(), m.GetCoverage().GetKind(), tree, req.Base, req.Phase)
	}
	if m.Recipe != recipe.ID || !slices.Equal(m.Argv, recipe.Argv) || m.Directory != recipe.Directory ||
		m.DeclarationSha256 != req.DeclarationSHA256 {
		t.Errorf("manifest command %s %q in %q does not match the reviewed recipe", m.Recipe, m.Argv, m.Directory)
	}
	if len(m.Coverage.Members) != len(res.Expected) {
		t.Fatalf("manifest covers %q for %d expectations", m.Coverage.Members, len(res.Expected))
	}
	for i, item := range res.Expected {
		if m.Coverage.Members[i] != item.Member {
			t.Errorf("coverage member %d is %s, expectation names %s", i, m.Coverage.Members[i], item.Member)
		}
	}
	// v0.86.407: the approved Go test name survives discovery.
	if !slices.ContainsFunc(res.Expected, func(e proof.RecipeExpected) bool {
		return e.Member == witness.Member && e.Obligation == obligation.ID && e.Witness == witness.ID &&
			slices.Contains(e.Tests, namedTest)
	}) {
		t.Errorf("discovery lost %s from witness %s: %+v", namedTest, witness.ID, res.Expected)
	}
	if err = proof.SealRecipe(m); err != nil {
		t.Fatalf("manifest digest: %v", err)
	}
	if len(m.Coverage.Gaps) != 0 {
		t.Errorf("discovery left unmeasured inputs: %q", m.Coverage.Gaps)
	}
	run := req
	run.Recheck = req.Expected
	run.Expected = res.Expected
	run.Manifest = m
	run.AttemptID = attempt
	return dir, run
}

// execute runs the recipe with env and checks its report as orreryd checks an observation before keeping it.
func (p proofWorld) execute(t *testing.T, run proof.RecipeRequest, env []string) (*v1.ProofRecord_Observation, string) {
	t.Helper()
	obs, dir, _ := p.executeOutputs(t, run, env)
	return obs, dir
}

func (p proofWorld) executeOutputs(
	t *testing.T,
	run proof.RecipeRequest,
	env []string,
) (*v1.ProofRecord_Observation, string, map[string][]byte) {
	t.Helper()
	recipe, _, _ := p.c.named(t)
	dir, err := p.exchange(t, p.repo, run, env, recipe.Argv)
	if err != nil {
		t.Fatal(err)
	}
	res := readResult(t, dir)
	obs := res.Observation
	if res.Version != proof.Version || res.Phase != run.Phase || res.DeclarationSHA256 != run.DeclarationSHA256 ||
		!proto.Equal(res.Manifest, run.Manifest) || !reflect.DeepEqual(res.Expected, run.Expected) || obs == nil {
		t.Fatalf("execution did not echo its request: %+v", res)
	}
	if obs.AttemptId != run.AttemptID || obs.ManifestId != run.Manifest.Digest ||
		obs.GetCoverage().GetKind() != run.Phase || obs.Coverage.Basis != run.Base {
		t.Errorf("observation attempt %s manifest %s coverage %v belongs to another request",
			obs.AttemptId, obs.ManifestId, obs.GetCoverage())
	}
	dataByName := map[string][]byte{}
	outputs := map[string]*v1.ProofRecord_Output{}
	for _, out := range obs.Outputs {
		if out.GetRun() != run.AttemptID || !fs.ValidPath(out.Name) || out.Name == "result" || out.Name == "." ||
			outputs[out.Name] != nil {
			t.Errorf("output %+v is not a distinct artifact of this attempt", out)
			continue
		}
		outputs[out.Name] = out
		data, readErr := os.ReadFile(filepath.Join(dir, "outputs", filepath.FromSlash(out.Name)))
		dataByName[out.Name] = data
		if readErr != nil || out.Sha256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
			t.Errorf("output %s is not the artifact it names: %v", out.Name, readErr)
		}
	}
	for _, m := range obs.Members {
		for _, item := range run.Expected {
			if m.Name == item.Member && m.Witness != item.Witness {
				t.Errorf("member %s reports witness %q, want %q", m.Name, m.Witness, item.Witness)
			}
		}
		for _, out := range m.Outputs {
			if !proto.Equal(outputs[out.GetName()], out) {
				t.Errorf("member %s cites output %s the report does not hold", m.Name, out.GetName())
			}
		}
	}
	return obs, dir, dataByName
}

func member(obs *v1.ProofRecord_Observation, name string) *v1.ProofRecord_Member {
	for _, m := range obs.Members {
		if m.Name == name {
			return m
		}
	}
	return nil
}

// launched checks one exchange's effects: the pinned command environment and then argv each ran once in the reviewed
// worktree with the world's HOME, and argv received a variable the command environment added.
func (p proofWorld) launched(t *testing.T, prior map[string]effect, argv []string, dir string) {
	t.Helper()
	fresh := p.since(t, prior)
	outer, inner := invoked(fresh, slices.Concat(p.c.env, argv)), invoked(fresh, argv)
	if len(outer) != 1 || len(inner) != 1 {
		t.Fatalf("%q ran %d times and %q %d times, want once each", p.c.env, len(outer), argv, len(inner))
	}
	for _, e := range []effect{outer[0], inner[0]} {
		if !sameDir(t, e.dir, filepath.Join(dir, "reviewed")) || e.env["HOME"] != p.home {
			t.Errorf("%q ran in %s with HOME %q, want the reviewed worktree and the world's HOME",
				e.argv, e.dir, e.env["HOME"])
		}
	}
	if outer[0].env["GREETING_COMMAND_ENV"] != "" || inner[0].env["GREETING_COMMAND_ENV"] != "reviewed" {
		t.Error("missing pinned command environment")
	}
}

func TestProofRecipeMeasuresTheDefect(t *testing.T) {
	t.Parallel()
	p := newProofWorld(t)
	_, _, witness := p.c.named(t)
	_, run := p.discover(t, p.request(t, p.base), p.c.env)
	obs := p.handoff(t, run, delivery.Refuted)
	if m := member(obs, witness.Member); m == nil || m.State != v1.ProofRecord_OUTCOME_FAILED || len(m.Outputs) == 0 {
		t.Errorf("before the fix member %s reported %+v, want a failure with its evidence", witness.Member, m)
	}
}

func TestProofRecipeProvesTheFixUnderThePinnedEnvironment(t *testing.T) {
	t.Parallel()
	p := newProofWorld(t)
	recipe, _, witness := p.c.named(t)
	prior := p.effects(t)
	dir, run := p.discover(t, p.request(t, p.fixed), p.c.env)
	p.launched(t, prior, recipe.Discovery[0].Argv, dir)
	obs := p.handoff(t, run, delivery.Supported)
	m := member(obs, witness.Member)
	if m == nil || m.State != v1.ProofRecord_OUTCOME_SUCCEEDED || len(m.Outputs) == 0 {
		t.Errorf("after the fix member %s reported %+v, want success with its evidence", witness.Member, m)
	}
	if obs.Integrity != v1.ProofRecord_OUTCOME_SUCCEEDED || obs.GetExitCode() != 0 || len(obs.Coverage.Gaps) != 0 ||
		!slices.Contains(obs.Coverage.Members, witness.Member) {
		t.Errorf("observation integrity %v exit %d gaps %q members %q",
			obs.Integrity, obs.GetExitCode(), obs.Coverage.Gaps, obs.Coverage.Members)
	}
}

// A green package does not stand in for the named witness.
func TestProofRecipeRejectsAnAbsentNamedTest(t *testing.T) {
	t.Parallel()
	p := newProofWorld(t)
	_, _, witness := p.c.named(t)
	_, run := p.discover(t, p.request(t, p.renamed), p.c.env)
	obs := p.handoff(t, run, delivery.Missing)
	if m := member(obs, witness.Member); m != nil && m.State == v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Errorf("member %s succeeded without %s", witness.Member, namedTest)
	}
}

// v0.86.435: without the reviewed command environment neither discovery nor execution answers.
func TestProofRecipeRefusesWithoutThePinnedEnvironment(t *testing.T) {
	t.Parallel()
	p := newProofWorld(t)
	recipe, _, _ := p.c.named(t)
	req := p.request(t, p.fixed)
	if _, err := p.exchange(t, p.repo, req, nil, recipe.Discovery[0].Argv); !exited(err) {
		t.Errorf("discovery without the pinned environment: want a non-zero exit, got %v", err)
	}
	_, run := p.discover(t, req, p.c.env)
	if _, err := p.exchange(t, p.repo, run, nil, recipe.Argv); !exited(err) {
		t.Errorf("execution without the pinned environment: want a non-zero exit, got %v", err)
	}
}

// Only the two decisions about the delivered result commission recipes.
// Baseline and candidate checks belong to the engineering assignment.
func TestProjectBindsEachEvidenceReceiver(t *testing.T) {
	t.Parallel()
	c := newProofWorld(t).c
	_, claim := c.claimsDeclared(t)
	_, named, _ := c.named(t)
	for _, binding := range c.policy.Bindings {
		if !slices.Contains([]string{"release", "fulfillment"}, binding.Stage) || !binding.Scope.Required ||
			binding.Gate != "" {
			t.Errorf("unexpected proof receiver %+v", binding)
		}
		for _, o := range []proof.Obligation{claim, named} {
			if !slices.ContainsFunc(
				o.Scope.Phases,
				func(phase string) bool { return slices.Contains(binding.Scope.Phases, phase) },
			) {
				t.Errorf("missing %s binding at %s", o.ID, binding.Stage)
			}
		}
	}
}
