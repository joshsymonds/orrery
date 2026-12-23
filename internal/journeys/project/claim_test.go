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

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/proof"
)

// orreryd runs every accepted claim of a stage through the reviewed claims recipe. Its one member, obligation and
// witness are all accepted-claim, and the claims themselves are a required external input of its manifest.
const (
	claimsRecipe   = "claims"
	acceptedClaim  = "accepted-claim"
	claimAuthority = "accepted claim authority and witnesses"
	// testFile holds the project's Go tests.
	testFile = "greeting_test.go"
	// solutionTest is the Go test the writer's solution adds to testFile. Restored onto the base, it fails there.
	solutionTest = "TestGreetingIsHello"
)

const solutionTestSource = `
func TestGreetingIsHello(t *testing.T) {
	if got := greeting(); got != "hello" {
		t.Fatalf("greeting() = %q, want hello", got)
	}
}
`

func sha256Hex[T string | []byte](data T) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
}

// claimsDeclared returns the reviewed claims recipe and its obligation, failing unless they have the shape orreryd's
// claim batches take: one required claim discovery in proofproject/v1, one accepted-claim member and witness, the claim
// authority among the required external inputs, and the accepted claim phase.
func (c config) claimsDeclared(t *testing.T) (proof.Recipe, proof.Obligation) {
	t.Helper()
	i := slices.IndexFunc(c.pin.Effective.Recipes, func(r proof.Recipe) bool { return r.ID == claimsRecipe })
	if i < 0 {
		t.Fatalf("the declaration has no %s recipe", claimsRecipe)
	}
	recipe := c.pin.Effective.Recipes[i]
	if len(recipe.Discovery) != 1 || recipe.Discovery[0].Kind != "claim" ||
		recipe.Discovery[0].Format != "proofproject/v1" || !recipe.Discovery[0].Required {
		t.Fatalf("recipe %s discovery %+v is not one required claim discovery in proofproject/v1", recipe.ID,
			recipe.Discovery)
	}
	if len(recipe.Members) != 1 || recipe.Members[0].ID != acceptedClaim ||
		recipe.Members[0].Selector != acceptedClaim {
		t.Fatalf("recipe %s members %+v, want only %s", recipe.ID, recipe.Members, acceptedClaim)
	}
	if !slices.ContainsFunc(recipe.Inputs, func(in proof.Input) bool {
		return in.Kind == "external" && in.Name == claimAuthority && in.Required
	}) {
		t.Fatalf("recipe %s does not require the external input %q", recipe.ID, claimAuthority)
	}
	requireScript(t, c.files, recipe.Argv)
	requireScript(t, c.files, recipe.Discovery[0].Argv)
	var found []proof.Obligation
	for _, o := range c.pin.Effective.Obligations {
		if o.Recipe == claimsRecipe {
			found = append(found, o)
		}
	}
	witness := proof.Witness{ID: acceptedClaim, Member: acceptedClaim, Assertion: acceptedClaim}
	if len(found) != 1 || found[0].ID != acceptedClaim || !found[0].Scope.Required ||
		!slices.Equal(found[0].Witnesses, []proof.Witness{witness}) {
		t.Fatalf("obligations of recipe %s: %+v, want one required %s", claimsRecipe, found, acceptedClaim)
	}
	if !slices.Equal(found[0].Scope.Phases, []string{"claim"}) {
		t.Fatalf("obligation %s must cover exactly the accepted claim, got %q", acceptedClaim, found[0].Scope.Phases)
	}
	return recipe, found[0]
}

// claim is an accepted claim as orreryd's taskClaim and SolutionClaims build it: the writer's capture runs the named
// Go tests verbosely in the project's package, and each named test is a structured witness.
func claim(tests ...string) proof.RecipeClaim {
	const phase = "claim"
	const conclusion = "greeting() returns hello"
	return proof.RecipeClaim{
		Agreement:   &v1.ProofRecord_Agreement{Contract: "journey-greeting", Version: 1, Plan: 1},
		Requirement: "R1",
		Task:        "T1",
		Run:         "journey-evidence-run",
		Phase:       phase,
		Conclusion:  conclusion,
		Argv:        []string{"go", "test", "-v", "-count=1", "-run", "^(" + strings.Join(tests, "|") + ")$", "."},
		Structured: &proof.ClaimExpectation{
			ItemDigest: sha256Hex("journey evidence item"),
			Conclusion: conclusion,
			Assertion:  strings.Join(tests, ", ") + " passes",
			Tests:      tests,
		},
		Basis:     proof.Defect,
		Witnesses: tests,
	}
}

// claimRequest is the discovery request orreryd sends the claims recipe for candidate in phase: the reviewed recipe,
// every witness of its obligations in that phase, the claims and any overlay orreryd applies first.
func (p proofWorld) claimRequest(
	t *testing.T,
	candidate string,
	claims []proof.RecipeClaim,
	overlay []*v1.ProofRecord_Overlay,
) proof.RecipeRequest {
	t.Helper()
	const phase = "claim"
	recipe, _ := p.c.claimsDeclared(t)
	manifest := &v1.ProofRecord_Manifest{
		DeclarationSha256: p.c.pin.SHA256,
		Recipe:            recipe.ID,
		Directory:         recipe.Directory,
		Argv:              recipe.Argv,
		Coverage:          &v1.ProofRecord_Coverage{Basis: p.base, Kind: phase},
		RequestedOverlays: overlay,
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
			expected = append(expected, proof.RecipeExpected{Obligation: o.ID, Member: wit.Member, Witness: wit.ID})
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
		Claims:            claims,
		Manifest:          manifest,
	}
}

// exchangeAt runs one recipe command as world.exchange does. A non-nil apply first changes the candidate worktree, as
// orreryd applies a requested overlay before it writes the request.
func (p proofWorld) exchangeAt(
	t *testing.T,
	req proof.RecipeRequest,
	env, argv []string,
	apply func(*testing.T, string),
) (string, error) {
	t.Helper()
	if apply == nil {
		return p.exchange(t, p.repo, req, env, argv)
	}
	dir := t.TempDir()
	p.must(t, p.repo, "git", "worktree", "add", "-q", "--detach", filepath.Join(dir, "reviewed"), req.Pin.Base)
	p.must(t, p.repo, "git", "worktree", "add", "-q", "--detach", filepath.Join(dir, "candidate"), req.Candidate)
	apply(t, filepath.Join(dir, "candidate"))
	req.Root = filepath.Join(dir, "candidate")
	req.Artifacts = filepath.Join(dir, "outputs")
	if err := os.Mkdir(req.Artifacts, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "request"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	prefix := []string{"/bin/sh", "-ec", `cd "$1/reviewed"; shift; exec "$@" <../request >../result`, "recipe", dir}
	_, err = p.run(t, dir, slices.Concat(prefix, env, argv)...)
	return dir, err
}

func sameOverlays(a, b []*v1.ProofRecord_Overlay) bool {
	return slices.EqualFunc(a, b, func(x, y *v1.ProofRecord_Overlay) bool { return proto.Equal(x, y) })
}

// choose runs recipe's discovery, checks the result as orreryd's selection does and seals it. It returns the exchange
// directory and the execution request orreryd builds, whose manifest is the sealed one; the caller judges its gaps.
func (p proofWorld) choose(
	t *testing.T,
	recipe proof.Recipe,
	req proof.RecipeRequest,
	env []string,
	apply func(*testing.T, string),
) (string, proof.RecipeRequest) {
	t.Helper()
	dir, err := p.exchangeAt(t, req, env, recipe.Discovery[0].Argv, apply)
	if err != nil {
		t.Fatal(err)
	}
	res := readResult(t, dir)
	m := res.Manifest
	if res.Version != proof.Version || res.Phase != req.Phase || res.DeclarationSHA256 != req.DeclarationSHA256 ||
		m == nil || res.Observation != nil {
		t.Fatalf("discovery answered %+v for phase %s", res, req.Phase)
	}
	tree := p.must(t, p.repo, "git", "rev-parse", req.Candidate+"^{tree}")
	if m.Tree != tree || m.GetCoverage().GetBasis() != req.Base || m.Coverage.Kind != req.Phase ||
		m.Recipe != recipe.ID || !slices.Equal(m.Argv, recipe.Argv) || m.Directory != recipe.Directory ||
		m.DeclarationSha256 != req.DeclarationSHA256 ||
		!sameOverlays(m.RequestedOverlays, req.Manifest.RequestedOverlays) {
		t.Fatalf("manifest %v does not answer the request for %s at %s", m, recipe.ID, req.Candidate)
	}
	if len(m.Coverage.Members) != len(res.Expected) {
		t.Fatalf("manifest covers %q for %d expectations", m.Coverage.Members, len(res.Expected))
	}
	for i, item := range res.Expected {
		requested := slices.ContainsFunc(req.Expected, func(e proof.RecipeExpected) bool {
			return e.Member == item.Member && e.Obligation == item.Obligation && e.Witness == item.Witness
		})
		if m.Coverage.Members[i] != item.Member || !requested {
			t.Fatalf("selection %d %+v is not a requested expectation", i, item)
		}
	}
	if err = proof.SealRecipe(m); err != nil {
		t.Fatalf("manifest digest: %v", err)
	}
	run := req
	run.Recheck = req.Expected
	run.Expected = res.Expected
	run.Manifest = m
	run.AttemptID = attempt
	return dir, run
}

// observe runs recipe for run and checks its report as orreryd's validateResult and verifyReport do.
func (p proofWorld) observe(
	t *testing.T,
	recipe proof.Recipe,
	run proof.RecipeRequest,
	env []string,
	apply func(*testing.T, string),
) (*v1.ProofRecord_Observation, string) {
	t.Helper()
	dir, err := p.exchangeAt(t, run, env, recipe.Argv, apply)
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
	outputs := map[string]*v1.ProofRecord_Output{}
	for _, out := range obs.Outputs {
		if out.GetRun() != run.AttemptID || !fs.ValidPath(out.Name) || out.Name == "result" || out.Name == "." ||
			outputs[out.Name] != nil {
			t.Fatalf("output %+v is not a distinct artifact of this attempt", out)
		}
		outputs[out.Name] = out
		data, readErr := os.ReadFile(filepath.Join(dir, "outputs", filepath.FromSlash(out.Name)))
		if readErr != nil || out.Sha256 != sha256Hex(data) {
			t.Errorf("output %s is not the artifact it names: %v", out.Name, readErr)
		}
	}
	for _, m := range obs.Members {
		if m.GetName() == "" {
			t.Fatalf("observation reports an unnamed member: %+v", m)
		}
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
	return obs, dir
}

// claimCommand is a claim member's command record as orreryd's readCommand decodes it.
type claimCommand struct {
	Argv []string `json:"argv"`
	Exit *int32   `json:"exitCode"`
}

// claimReports reads each stdout and command record m cites, in order.
func claimReports(t *testing.T, dir string, m *v1.ProofRecord_Member) ([]string, []claimCommand) {
	t.Helper()
	var reports []string
	var commands []claimCommand
	for _, out := range m.Outputs {
		stdout, command := strings.HasSuffix(out.Name, "-stdout"), strings.HasSuffix(out.Name, "-command")
		if !stdout && !command {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, "outputs", filepath.FromSlash(out.Name)))
		if err != nil {
			t.Fatal(err)
		}
		if stdout {
			reports = append(reports, string(data))
			continue
		}
		var c claimCommand
		if err = json.Unmarshal(data, &c); err != nil || c.Exit == nil {
			t.Fatalf("command record %s %q has no exit: %v", out.Name, data, err)
		}
		commands = append(commands, c)
	}
	return reports, commands
}

// claimReport is the one report and command record of a member orreryd reads as a witness run.
func claimReport(t *testing.T, dir string, m *v1.ProofRecord_Member) (string, claimCommand) {
	t.Helper()
	reports, commands := claimReports(t, dir, m)
	if len(reports) != 1 || len(commands) != 1 {
		t.Fatalf("member %s cites %d reports and %d commands, want one each", m.Name, len(reports), len(commands))
	}
	return reports[0], commands[0]
}

// claimWorld is a proofWorld with the writer's solution branched from the base: the fix, and solutionTest added to
// testFile.
type claimWorld struct {
	proofWorld
	solution string
}

func newClaimWorld(t *testing.T) claimWorld {
	t.Helper()
	p := newProofWorld(t)
	p.must(t, p.repo, "git", "checkout", "-q", "-b", "solution", p.base)
	writeFiles(t, p.repo, map[string]string{
		"greeting.go": project.Fixed,
		testFile:      project.Files()[testFile] + solutionTestSource,
	})
	solution := p.commit(t, p.repo, "writer solution")
	p.must(t, p.repo, "git", "checkout", "-q", "main")
	return claimWorld{proofWorld: p, solution: solution}
}

// witnessOverlay is the overlay orreryd's WitnessOverlay measures for the solution's test file at the base, with the
// function that applies it to a candidate worktree by orreryd's ApplyWitness.
func (p claimWorld) witnessOverlay(t *testing.T) ([]*v1.ProofRecord_Overlay, func(*testing.T, string)) {
	t.Helper()
	host := &hostexec.Local{Environ: p.env}
	overlay, err := enginehost.WitnessOverlay(
		t.Context(), hostexec.Map{proofHost: host}, *p.c.pin, p.base, p.solution, []string{testFile},
	)
	if err != nil || len(overlay) != 1 {
		t.Fatalf("witness overlay %v: %v", overlay, err)
	}
	var recipes enginehost.ProjectRecipes
	recipes.ApplyWitness(proof.ActivationSpec{Solution: p.solution, Overlay: overlay})
	return overlay, func(t *testing.T, root string) {
		t.Helper()
		applied, applyErr := recipes.Apply(t.Context(), host, root, overlay)
		if applyErr != nil || !sameOverlays(applied, overlay) {
			t.Fatalf("apply overlay %v: %v", applied, applyErr)
		}
	}
}

func TestClaimsDiscoveryMeasuresTheAcceptedClaims(t *testing.T) {
	t.Parallel()
	p := newClaimWorld(t)
	recipe, obligation := p.c.claimsDeclared(t)
	claims := []proof.RecipeClaim{claim(namedTest)}
	prior := p.effects(t)
	dir, run := p.choose(t, recipe, p.claimRequest(t, p.fixed, claims, nil), p.c.env, nil)
	p.launched(t, prior, recipe.Discovery[0].Argv, dir)
	m := run.Manifest
	if len(m.Coverage.Gaps) != 0 {
		t.Errorf("discovery left unmeasured inputs: %q", m.Coverage.Gaps)
	}
	if !slices.Equal(m.Coverage.Members, []string{acceptedClaim}) || len(run.Expected) != 1 ||
		run.Expected[0].Obligation != obligation.ID {
		t.Errorf("discovery selected %q for %+v, want %s alone", m.Coverage.Members, run.Expected, acceptedClaim)
	}
	// The claim authority and witnesses are measured exactly as sent, and they are the only external input.
	data, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.External) != 1 || m.External[0].Name != claimAuthority || m.External[0].Identity != sha256Hex(data) ||
		m.External[0].State != v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Errorf("external inputs %v, want only %q measuring the claims sent", m.External, claimAuthority)
	}
}

func TestClaimsProveTheNamedTestAfterTheFix(t *testing.T) {
	t.Parallel()
	p := newClaimWorld(t)
	recipe, _ := p.c.claimsDeclared(t)
	c := claim(namedTest)
	c.Argv = append([]string{"/usr/bin/env"}, c.Argv...)
	_, run := p.choose(t, recipe, p.claimRequest(t, p.fixed, []proof.RecipeClaim{c}, nil), p.c.env, nil)
	prior := p.effects(t)
	obs, dir := p.observe(t, recipe, run, p.c.env, nil)
	p.launched(t, prior, recipe.Argv, dir)
	m := member(obs, acceptedClaim)
	if m == nil || m.State != v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Fatalf("member %s reported %+v, want success", acceptedClaim, m)
	}
	report, command := claimReport(t, dir, m)
	if !slices.Equal(command.Argv, c.Argv) || *command.Exit != 0 {
		t.Errorf("command record %+v, want the claim's capture %q exiting 0", command, c.Argv)
	}
	if !c.Structured.SolutionReport(report) || !strings.Contains(report, "--- PASS: "+namedTest) {
		t.Errorf("report does not establish %s passing:\n%s", namedTest, report)
	}
	if obs.Integrity != v1.ProofRecord_OUTCOME_SUCCEEDED || obs.ExitCode == nil || obs.GetExitCode() != 0 ||
		len(obs.Coverage.Gaps) != 0 || !slices.Equal(obs.Coverage.Members, []string{acceptedClaim}) {
		t.Errorf("observation integrity %v exit %v gaps %q members %q",
			obs.Integrity, obs.ExitCode, obs.Coverage.Gaps, obs.Coverage.Members)
	}
}

// Restore the solution test onto the base and require the claim to measure the defect.
func TestClaimsMeasureTheDefectUnderTheWitnessOverlay(t *testing.T) {
	t.Parallel()
	p := newClaimWorld(t)
	recipe, _ := p.c.claimsDeclared(t)
	overlay, apply := p.witnessOverlay(t)
	c := claim(solutionTest)
	_, run := p.choose(t, recipe, p.claimRequest(t, p.base, []proof.RecipeClaim{c}, overlay), p.c.env, apply)
	if m := run.Manifest; !sameOverlays(m.ActualOverlays, overlay) || len(m.Coverage.Gaps) != 0 {
		t.Fatalf("discovery measured overlays %v with gaps %q, want exactly %v", m.ActualOverlays, m.Coverage.Gaps,
			overlay)
	}
	obs, dir := p.observe(t, recipe, run, p.c.env, apply)
	m := member(obs, acceptedClaim)
	if m == nil || m.State != v1.ProofRecord_OUTCOME_FAILED {
		t.Fatalf("member %s reported %+v, want a measured failure", acceptedClaim, m)
	}
	report, command := claimReport(t, dir, m)
	if !slices.Equal(command.Argv, c.Argv) || *command.Exit == 0 ||
		!strings.Contains(report, "--- FAIL: "+solutionTest) {
		t.Errorf("command %+v reported:\n%s\nwant the capture failing %s", command, report, solutionTest)
	}
	// A failing command must leave a complete, attributed measurement.
	if obs.Integrity != v1.ProofRecord_OUTCOME_FAILED || obs.ExitCode == nil || obs.GetExitCode() == 0 ||
		obs.Truncated || len(obs.Members) != 1 ||
		!slices.Equal(obs.Coverage.Gaps, []string{m.Name + ": " + m.Reason}) {
		t.Errorf("observation integrity %v exit %v members %d gaps %q is not a measured failure",
			obs.Integrity, obs.ExitCode, len(obs.Members), obs.Coverage.Gaps)
	}
}

// A requested overlay the checkout does not hold leaves the selection unmeasured.
func TestClaimsDiscoveryReportsAnUnappliedOverlay(t *testing.T) {
	t.Parallel()
	p := newClaimWorld(t)
	recipe, _ := p.c.claimsDeclared(t)
	overlay, _ := p.witnessOverlay(t)
	req := p.claimRequest(t, p.base, []proof.RecipeClaim{claim(solutionTest)}, overlay)
	_, run := p.choose(t, recipe, req, p.c.env, nil)
	if m := run.Manifest; len(m.ActualOverlays) != 0 || len(m.Coverage.Gaps) == 0 {
		t.Errorf("discovery measured overlays %v with gaps %q on an unchanged checkout", m.ActualOverlays,
			m.Coverage.Gaps)
	}
}

// A green package does not stand in for the claim's named witness.
func TestClaimsRejectAnAbsentNamedTest(t *testing.T) {
	t.Parallel()
	p := newClaimWorld(t)
	recipe, _ := p.c.claimsDeclared(t)
	req := p.claimRequest(t, p.renamed, []proof.RecipeClaim{claim(namedTest)}, nil)
	_, run := p.choose(t, recipe, req, p.c.env, nil)
	obs, _ := p.observe(t, recipe, run, p.c.env, nil)
	if m := member(obs, acceptedClaim); m == nil || m.State == v1.ProofRecord_OUTCOME_SUCCEEDED ||
		obs.Integrity == v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Errorf("member %+v with integrity %v credits %s, which the candidate lacks", m, obs.Integrity, namedTest)
	}
}

// The reporter starts a claim's capture only when it is a plain go test of the project's package, so a capture can
// neither run a project script nor hand go test another program to run.
func TestClaimsRunOnlyTrustedCommands(t *testing.T) {
	t.Parallel()
	p := newClaimWorld(t)
	recipe, _ := p.c.claimsDeclared(t)
	for _, argv := range [][]string{
		{"scripts/check"},
		{"bash", "-c", "scripts/check"},
		{"go", "test", "-v", "-count=1", "-exec", "scripts/check", "-run", "^" + namedTest + "$", "."},
	} {
		c := claim(namedTest)
		c.Argv = argv
		prior := p.effects(t)
		_, run := p.choose(t, recipe, p.claimRequest(t, p.fixed, []proof.RecipeClaim{c}, nil), p.c.env, nil)
		obs, _ := p.observe(t, recipe, run, p.c.env, nil)
		if m := member(obs, acceptedClaim); m == nil || m.State == v1.ProofRecord_OUTCOME_SUCCEEDED ||
			strings.TrimSpace(m.Reason) == "" {
			t.Errorf("capture %q: member %+v, want an explained refusal", argv, m)
		}
		for _, e := range p.since(t, prior) {
			if path.Base(e.argv[0]) == "check" {
				t.Errorf("capture %q started %q", argv, e.argv)
			}
		}
	}
}

// Each Requirement a task establishes is its own claim, and every claim reports under the one reviewed member.
func TestClaimsAggregateUnderOneMember(t *testing.T) {
	t.Parallel()
	p := newClaimWorld(t)
	recipe, _ := p.c.claimsDeclared(t)
	first, second := claim(namedTest), claim(namedTest)
	second.Requirement = "R2"
	second.Argv = append([]string{"/usr/bin/env"}, second.Argv...)
	req := p.claimRequest(t, p.fixed, []proof.RecipeClaim{first, second}, nil)
	_, run := p.choose(t, recipe, req, p.c.env, nil)
	obs, dir := p.observe(t, recipe, run, p.c.env, nil)
	if len(obs.Members) != 1 || !slices.Equal(obs.Coverage.Members, []string{acceptedClaim}) {
		t.Fatalf("observation members %d covering %q, want %s alone", len(obs.Members), obs.Coverage.Members,
			acceptedClaim)
	}
	m := obs.Members[0]
	if m.Name != acceptedClaim || m.Witness != acceptedClaim || m.State != v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Errorf("member %+v, want %s succeeding", m, acceptedClaim)
	}
	reports, commands := claimReports(t, dir, m)
	if len(reports) != 2 || len(commands) != 2 {
		t.Fatalf("member cites %d reports and %d commands, want one of each per claim", len(reports), len(commands))
	}
	for i, c := range []proof.RecipeClaim{first, second} {
		if !slices.Equal(commands[i].Argv, c.Argv) || *commands[i].Exit != 0 ||
			!strings.Contains(m.Reason, c.Requirement) {
			t.Errorf("claim %s: command %+v, reason %q", c.Requirement, commands[i], m.Reason)
		}
	}
}

// The reporter refuses a claim exchange it cannot answer faithfully, before running anything.
func TestClaimsRefuseRequestsTheyCannotAnswer(t *testing.T) {
	t.Parallel()
	p := newClaimWorld(t)
	recipe, _ := p.c.claimsDeclared(t)
	greeting, _, _ := p.c.named(t)
	elsewhere, elsewhereHead := p.checkout(t, map[string]string{notesFile: "Elsewhere.\n"})
	request := func(change func(*proof.RecipeClaim)) proof.RecipeRequest {
		c := claim(namedTest)
		change(&c)
		return p.claimRequest(t, p.fixed, []proof.RecipeClaim{c}, nil)
	}
	onGreeting := p.request(t, p.fixed)
	onGreeting.Claims = []proof.RecipeClaim{claim(namedTest)}
	without := request(func(*proof.RecipeClaim) {})
	without.Claims = nil
	external := request(func(*proof.RecipeClaim) {})
	external.LocalChange = "journey-change-a"
	external.Delivery = []proof.DeliveryMember{
		{Change: "journey-change-a", Repository: p.repo, TargetRef: mainRef, Base: p.base, Candidate: p.fixed},
		{Change: "journey-change-c", Repository: elsewhere, TargetRef: mainRef, Base: elsewhereHead,
			Candidate: elsewhereHead},
	}
	for _, c := range []struct {
		name string
		req  proof.RecipeRequest
		argv []string
	}{
		{"claims on the greeting recipe", onGreeting, greeting.Discovery[0].Argv},
		{"the claims recipe without claims", without, recipe.Discovery[0].Argv},
		{"a claim without its agreement", request(func(c *proof.RecipeClaim) { c.Agreement = nil }), nil},
		{"a claim without its phase", request(func(c *proof.RecipeClaim) { c.Phase = "" }), nil},
		{"a claim without requirement or task run", request(func(c *proof.RecipeClaim) {
			c.Requirement, c.Task, c.Run = "", "", ""
		}), nil},
		{"a claim without witness or conclusion", request(func(c *proof.RecipeClaim) {
			c.Witnesses, c.Conclusion = nil, ""
		}), nil},
		{"a claim without a command", request(func(c *proof.RecipeClaim) { c.Argv = nil }), nil},
		{"a command claim beside an external delivery member", external, nil},
	} {
		argv := c.argv
		if argv == nil {
			argv = recipe.Discovery[0].Argv
		}
		if _, err := p.exchange(t, p.repo, c.req, p.c.env, argv); !exited(err) {
			t.Errorf("%s: want a non-zero exit, got %v", c.name, err)
		}
	}
}

// Integration can ask for one capture as both a task proof and a Requirement.
func TestClaimsShareOnlyTheCommandWithinOneBatch(t *testing.T) {
	t.Parallel()
	p := newClaimWorld(t)
	recipe, _ := p.c.claimsDeclared(t)
	first, second := claim(namedTest), claim(namedTest)
	second.Requirement = "R2"
	second.Witnesses = []string{"TestAbsent"}
	req := p.claimRequest(t, p.fixed, []proof.RecipeClaim{first, second}, nil)
	_, run := p.choose(t, recipe, req, p.c.env, nil)
	obs, dir := p.observe(t, recipe, run, p.c.env, nil)
	m := member(obs, acceptedClaim)
	if m == nil || m.State == v1.ProofRecord_OUTCOME_SUCCEEDED || !strings.Contains(m.Reason, "R1") ||
		!strings.Contains(m.Reason, "R2") ||
		!strings.Contains(m.Reason, "TestAbsent") {
		t.Fatalf("claim judgments not independent: %+v", m)
	}
	reports, commands := claimReports(t, dir, m)
	if len(reports) != 1 || len(commands) != 1 || !slices.Equal(commands[0].Argv, first.Argv) {
		t.Fatalf("identical capture produced %d reports and %d commands, want one", len(reports), len(commands))
	}
}

func TestClaimsCaptureFiles(t *testing.T) {
	t.Parallel()
	p := newProofWorld(t)
	recipe, _ := p.c.claimsDeclared(t)
	writeFiles(t, p.repo, map[string]string{"capture_test.go": `package main
import ("os"; "testing")
func TestCard(t *testing.T) {
	root := os.Getenv("ORRERY_ARTIFACTS")
	if root == "" { return }
	if err := os.WriteFile(root+"/card.txt", []byte(greeting()), 0600); err != nil { t.Fatal(err) }
	if err := os.Symlink("card.txt", root+"/alias"); err != nil { t.Fatal(err) }
}
`})
	candidate := p.commit(t, p.repo, "add capture")
	c := claim("TestCard")
	c.Artifacts = []string{"card.txt"}
	_, run := p.choose(
		t,
		recipe,
		p.claimRequest(t, candidate, []proof.RecipeClaim{claim("TestCard"), c}, nil),
		p.c.env,
		nil,
	)
	obs, dir := p.observe(t, recipe, run, p.c.env, nil)
	got, err := os.ReadFile(filepath.Join(dir, "outputs", "claims", "1", "card.txt"))
	if err != nil || len(got) == 0 || obs.Integrity != v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Fatalf("capture %q: %v, %v", got, err, obs)
	}
	c.Artifacts = []string{"alias", "absent"}
	_, changed := p.choose(
		t,
		recipe,
		p.claimRequest(t, candidate, []proof.RecipeClaim{claim("TestCard"), c}, nil),
		p.c.env,
		nil,
	)
	if changed.Manifest.Digest == run.Manifest.Digest {
		t.Fatal("changed outputs reused old identity")
	}
	bad, _ := p.observe(t, recipe, changed, p.c.env, nil)
	if bad.Integrity == v1.ProofRecord_OUTCOME_SUCCEEDED || len(bad.Coverage.Gaps) == 0 {
		t.Fatal("credited absent output", bad)
	}
}

func TestClaimsKeepIndependentSamples(t *testing.T) {
	t.Parallel()
	p := newClaimWorld(t)
	recipe, _ := p.c.claimsDeclared(t)
	first, second := claim(namedTest), claim(namedTest)
	second.Run = "separate-sample"
	second.Requirement = "R2"
	req := p.claimRequest(t, p.fixed, []proof.RecipeClaim{first, second, second}, nil)
	_, run := p.choose(t, recipe, req, p.c.env, nil)
	obs, dir := p.observe(t, recipe, run, p.c.env, nil)
	reports, commands := claimReports(t, dir, member(obs, acceptedClaim))
	if len(reports) != 2 || len(commands) != 2 {
		t.Fatalf("two samples produced %d reports and %d commands, want two", len(reports), len(commands))
	}
}
