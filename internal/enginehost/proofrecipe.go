package enginehost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	exchangeDirMode  = 0700
	exchangeFileMode = 0600
)

// ProjectRecipes is constructed by trusted preparation for a receiving stage.
type ProjectRecipes struct {
	Logger       *slog.Logger
	inventory    discoveryResults
	launching    bool
	Discovery    *RecipeDiscovery
	Hosts        hostexec.Hosts
	Stage        proof.StageKey
	Pin          proof.Pin
	Expected     []proof.RecipeExpected
	Claims       []proof.RecipeClaim
	Apply        func(context.Context, hostexec.Host, string, []*v1.ProofRecord_Overlay) ([]*v1.ProofRecord_Overlay, error)
	Limit        int64
	Arrived      time.Time
	AfterRelease bool
}

var _ proof.StageDiscovery = &ProjectRecipes{}
var _ proof.RecipeMaterializer = &ProjectRecipes{}
var _ proof.InputResolver = &ProjectRecipes{}

type projectExchange struct {
	project ProjectRecipes
	req     proof.RecipeRequest
	recipe  proof.Recipe
	// emptySelection is set when the measured manifest is a reporter's empty
	// changed-paths basis. Its wire form carries one synthetic gap, which the
	// verified report echoes and the observation must not count.
	emptySelection bool
}

const (
	// changedPathsInput names the reporter's selection row for the checkout diff.
	changedPathsInput = "changed paths"
	// changedPathsProvenance is the only provenance the reporter records for that row.
	changedPathsProvenance = "git diff base + untracked"
	// syntheticSelectionGap is the exact gap SealRecipe gives that row when it has no identity.
	syntheticSelectionGap = "selection_bases: changed paths"
	// emptyChangedPaths is the reporter's marker for a measured empty diff. It is the
	// identity of the engine's view, which hashes it like every other identity.
	emptyChangedPaths = "/no changed paths"
)

// legacyEmptySHA256 is the digest of the empty string, which a legacy reporter wrote for an empty diff.
func legacyEmptySHA256() string {
	return fmt.Sprintf("%x", sha256.Sum256(nil))
}

func (project *ProjectRecipes) exchange(in proof.InputRequest) (projectExchange, error) {
	var exchange projectExchange
	scope := in.Receiver.GetScope()
	manifest := in.Requested
	base := project.Stage.Activation.SelectionBase(scope)
	if project.Hosts == nil || scope.GetRepository() != project.Pin.Repository ||
		scope.GetCandidate() == "" ||
		scope.Base == "" ||
		base == "" || manifest.GetCoverage().GetBasis() != base ||
		manifest.GetDeclarationSha256() != project.Pin.SHA256 {
		return exchange, proof.ErrForbidden
	}
	if err := project.Pin.Validate(); err != nil {
		return exchange, fmt.Errorf("review: %w", err)
	}
	for _, recipe := range project.Pin.Effective.Recipes {
		if recipe.ID != manifest.Recipe {
			continue
		}
		if !matchesReviewedRecipe(recipe, manifest) {
			return exchange, proof.ErrIntegrity
		}
		req := proof.RecipeRequest{
			Version:           proof.Version,
			Pin:               project.Pin,
			DeclarationSHA256: project.Pin.SHA256,
			Base:              base,
			Candidate:         scope.Candidate,
			Phase:             manifest.Coverage.Kind,
			Manifest:          manifest,
			Claims:            project.Claims,
		}
		if err := project.bindDelivery(&req, scope); err != nil {
			return exchange, err
		}
		req.Expected = project.expectations(recipe.ID, req.Phase)
		if len(req.Expected) == 0 {
			return exchange, proof.ErrInvalid
		}
		return projectExchange{project: *project, req: req, recipe: recipe}, nil
	}
	return exchange, proof.ErrInvalid
}

func matchesReviewedRecipe(recipe proof.Recipe, manifest *v1.ProofRecord_Manifest) bool {
	return slices.Equal(recipe.Argv, manifest.Argv) && recipe.Directory == manifest.Directory &&
		len(recipe.Discovery) == 1
}

// Resolve and Check also enter through exchange, including applicability
// rechecks that do not call DiscoverStage.
func (project *ProjectRecipes) bindDelivery(req *proof.RecipeRequest, scope *v1.ProofRecord_Scope) error {
	if project.Stage.Stage != fulfillmentStage {
		return nil
	}
	var stage proof.ActivationSpec
	if err := json.Unmarshal([]byte(project.Stage.Activation.Identity()), &stage); err != nil {
		return fmt.Errorf("delivery activation: %w", err)
	}
	if stage.Change != scope.Change || stage.Repository != scope.Repository || stage.Candidate != scope.Candidate ||
		stage.Host != project.Pin.Host || stage.DeclarationDigest != project.Pin.SHA256 {
		return proof.ErrStale
	}
	if len(stage.Delivery) > 0 {
		req.Delivery = stage.Delivery
		req.LocalChange = stage.Change
	}
	return nil
}

// DiscoverStage resolves the configured receiving stage only.
func (project *ProjectRecipes) DiscoverStage(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	if key.Key() == "" || key != project.Stage {
		return proof.ResolvedInputs{}, proof.ErrStale
	}
	var stage proof.ActivationSpec
	if err := json.Unmarshal([]byte(key.Activation.Identity()), &stage); err != nil {
		return proof.ResolvedInputs{}, fmt.Errorf("stage identity: %w", err)
	}
	scope := in.Receiver.GetScope()
	if stage.Candidate != scope.GetCandidate() || stage.Change != scope.GetChange() ||
		stage.Repository != scope.GetRepository() ||
		stage.Host != project.Pin.Host ||
		stage.DeclarationDigest != project.Pin.SHA256 {
		return proof.ResolvedInputs{}, proof.ErrStale
	}
	return project.Resolve(ctx, auth, in)
}

// Materialize rechecks selection before returning the reviewed recipe.
func (project *ProjectRecipes) Materialize(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	id string,
	in proof.ResolvedInputs,
) (proof.Recipe, error) {
	actual, err := project.DiscoverStage(probeFor(ctx, "materialize"), auth, key, in.InputRequest)
	if err != nil {
		return proof.Recipe{}, err
	}
	if !proto.Equal(actual.Actual, in.Actual) || id != actual.Actual.Recipe {
		return proof.Recipe{}, proof.ErrStale
	}
	exchange, err := project.exchange(in.InputRequest)
	return exchange.recipe, err
}

// Resolve authorizes every receiver. Only a matching probe within the same
// inventory or its immediate reservation can supply a completed measurement.
func (project *ProjectRecipes) Resolve(
	ctx context.Context,
	auth proof.RunAuthority,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	resolved, _, err := project.discover(ctx, auth, in)
	return resolved, err
}

func (project *ProjectRecipes) discover(
	ctx context.Context,
	auth proof.RunAuthority,
	in proof.InputRequest,
) (proof.ResolvedInputs, projectExchange, error) {
	var exchange projectExchange
	// The ledger persists both requested and observed manifests. Keep a
	// caller's unsigned discovery template immutable and seal a private copy.
	digest, digestErr := proof.ManifestDigest(in.Requested)
	if digestErr != nil {
		return proof.ResolvedInputs{}, exchange, fmt.Errorf("requested inputs: %w", digestErr)
	}
	if in.Requested.Digest != "" && in.Requested.Digest != digest {
		return proof.ResolvedInputs{}, exchange, proof.ErrIntegrity
	}
	in.Requested = proto.CloneOf(in.Requested)
	in.Requested.Digest = digest
	inspect := proof.InspectInputs(
		func(ctx context.Context, _ proof.RunAuthority, in proof.InputRequest) (*v1.ProofRecord_Manifest, error) {
			prepared, err := project.exchange(in)
			if err != nil {
				return nil, err
			}
			exchange = prepared
			return exchange.inspect(ctx, in.Receiver.GetObligation())
		},
	)
	resolved, err := inspect.Resolve(ctx, auth, in)
	if err != nil {
		return resolved, exchange, fmt.Errorf("resolve recipe: %w", err)
	}
	return resolved, exchange, nil
}

// discoveryResults lives only during one serial inventory build. InspectInputs
// still validates and stamps every receiver. Execution always measures afresh.
type discoveryResults map[[32]byte]discoveredRecipe

type reservationInventoryKey struct{}

// Concurrent reservations may read the finished pass. They still load the
// live project, bind claims and authorize the receiver before looking here.
func (inv *RecipeInventory) reservationContext(ctx context.Context, auth proof.RunAuthority) context.Context {
	if inv == nil || inv.first == nil || inv.first.Stage != auth.Access.Stage ||
		auth.Fresh || auth.Independent || auth.FreshnessID != "" {
		return ctx
	}
	return context.WithValue(ctx, reservationInventoryKey{}, inv.first.inventory)
}

func (exchange *projectExchange) inspect(ctx context.Context, receiver string) (*v1.ProofRecord_Manifest, error) {
	cache := exchange.project.inventory
	reserved, readOnly := ctx.Value(reservationInventoryKey{}).(discoveryResults)
	if readOnly {
		cache = reserved
	}
	if cache == nil && exchange.project.Discovery != nil && len(exchange.req.Manifest.RequestedOverlays) == 0 &&
		len(exchange.req.Claims) == 0 {
		key, err := json.Marshal([]any{exchange.project.Stage.Key(), exchange.req})
		if err != nil {
			return nil, fmt.Errorf("encode discovery: %w", err)
		}
		// The first caller may leave while another still needs the probe.
		private := *exchange
		return exchange.project.Discovery.resolve(ctx, string(key), receiver, private.measure)
	}
	if cache == nil || len(exchange.req.Manifest.RequestedOverlays) > 0 {
		return exchange.measure(ctx)
	}
	return exchange.fromInventory(ctx, cache, readOnly)
}

func (exchange *projectExchange) fromInventory(
	ctx context.Context,
	cache discoveryResults,
	readOnly bool,
) (*v1.ProofRecord_Manifest, error) {
	data, err := json.Marshal(exchange.req)
	if err != nil {
		return nil, fmt.Errorf("inventory recipe: %w", err)
	}
	digest := sha256.Sum256(data)
	if stored, ok := cache[digest]; ok {
		if !exchange.project.launching {
			return proto.CloneOf(stored.actual), nil
		}
		if stored.atRuntime {
			return exchange.restoreLaunch(ctx, stored)
		}
	}
	actual, err := exchange.measure(ctx)
	if err == nil && !readOnly && !exchange.project.launching {
		cache[digest] = exchange.snapshot(actual)
	}
	return actual, err
}

func (exchange *projectExchange) verifiedHost(ctx context.Context) (hostexec.Host, error) {
	host, err := exchange.project.reviewedHost(ctx)
	if err != nil {
		return nil, err
	}
	return host, exchange.verifyCommits(ctx, host)
}

func (exchange *projectExchange) measure(ctx context.Context) (manifest *v1.ProofRecord_Manifest, err error) {
	project := exchange.project
	if project.Logger != nil {
		defer exchange.traceProbe(ctx, time.Now(), exchange.req.Manifest.GetDigest(), &manifest, &err)
	}
	host, err := exchange.verifiedHost(ctx)
	if err != nil {
		return nil, err
	}
	dir, err := host.MkdirTemp(ctx, "", "proof-discover-")
	if err != nil {
		return nil, fmt.Errorf("discovery: %w", err)
	}
	root := filepath.Join(dir, "candidate")
	var candidate string
	defer func() {
		err = errors.Join(err, removeDiscovery(ctx, host, project.Pin.Repository, dir, candidate))
	}()
	if setupErr := addStepWorktree(ctx, host, project.Pin.Repository, root, exchange.req.Candidate); setupErr != nil {
		return nil, setupErr
	}
	candidate = root
	var applied []*v1.ProofRecord_Overlay
	if overlays := exchange.req.Manifest.RequestedOverlays; len(overlays) > 0 {
		if project.Apply == nil {
			return nil, proof.ErrUnavailable
		}
		if applied, err = project.Apply(
			ctx,
			host,
			root,
			proto.CloneOf(exchange.req.Manifest).RequestedOverlays,
		); err != nil {
			return nil, fmt.Errorf("overlay: %w", err)
		}
	}
	prefix, err := exchange.prepare(ctx, host, root, dir)
	if err != nil {
		return nil, err
	}
	if _, err = host.Command(
		ctx,
		hostexec.CommandCall{Dir: dir, Argv: slices.Concat(prefix, exchange.recipe.Discovery[0].Argv)},
	); err != nil {
		return nil, fmt.Errorf("discovery command: %w", err)
	}
	result, err := exchange.read(ctx, host, dir)
	if err != nil {
		return nil, err
	}
	tree, err := stepGit(
		ctx,
		host,
		project.Pin.Repository,
		"--no-replace-objects",
		"rev-parse",
		exchange.req.Candidate+"^{tree}",
	)
	if err != nil {
		return nil, err
	}
	if !slices.EqualFunc(applied, result.Manifest.ActualOverlays, func(a, b *v1.ProofRecord_Overlay) bool {
		return proto.Equal(a, b)
	}) || len(applied) != len(exchange.req.Manifest.RequestedOverlays) {
		return nil, proof.ErrIntegrity
	}
	actual, selectErr := exchange.selection(result, tree)
	if selectErr != nil {
		return nil, selectErr
	}
	// The request keeps the reporter's sealed wire form, which the runtime
	// recheck compares exactly. Only the engine's own view may differ.
	exchange.req.Recheck = exchange.req.Expected
	exchange.req.Expected = result.Expected
	exchange.req.Manifest = result.Manifest
	return actual, nil
}

func (exchange *projectExchange) prepare(ctx context.Context, host hostexec.Host, root, dir string) ([]string, error) {
	if err := addStepWorktree(
		ctx,
		host,
		exchange.req.Pin.Repository,
		filepath.Join(dir, "reviewed"),
		exchange.req.Pin.Base,
	); err != nil {
		return nil, err
	}
	exchange.req.Root = root
	exchange.req.Artifacts = filepath.Join(dir, "outputs")
	if err := host.MkdirAll(ctx, exchange.req.Artifacts, exchangeDirMode); err != nil {
		return nil, fmt.Errorf("outputs: %w", err)
	}
	data, err := json.Marshal(exchange.req)
	if err != nil {
		return nil, fmt.Errorf("request: %w", err)
	}
	if err = host.WriteFile(ctx, filepath.Join(dir, "request"), data, exchangeFileMode); err != nil {
		return nil, fmt.Errorf("request: %w", err)
	}
	return exchange.reporterPrefix(ctx, host, dir)
}

// Use the reviewed project's command environment for discovery and execution,
// including reattachment. Candidate edits cannot change the reporter launcher.
func (exchange *projectExchange) reporterPrefix(ctx context.Context, host hostexec.Host, dir string) ([]string, error) {
	pin := exchange.req.Pin
	env, err := projectEnvAt(ctx, host, pin.Repository, pin.Base)
	if err != nil {
		return nil, fmt.Errorf("read reviewed command environment: %w", err)
	}
	if len(env) > 0 && !commandIsPath(env[0]) {
		return nil, fmt.Errorf("%w: reviewed command environment must start with a path", ErrCommandRefused)
	}
	return slices.Concat(recipePrefix(dir), env), nil
}

func recipePrefix(dir string) []string {
	return []string{
		testRunShellPath,
		recipeShellFlags,
		`cd "$1/reviewed"; shift; exec "$@" <../request >../result`,
		"recipe",
		dir,
	}
}

func (exchange *projectExchange) read(ctx context.Context, host hostexec.Host, dir string) (proof.RecipeResult, error) {
	var result proof.RecipeResult
	data, err := host.ReadRooted(ctx, dir, "result")
	if err != nil {
		return result, fmt.Errorf("result: %w", err)
	}
	return exchange.decode(bytes.NewReader(data))
}

func (exchange *projectExchange) decode(reader io.Reader) (proof.RecipeResult, error) {
	var result proof.RecipeResult
	dec := json.NewDecoder(reader)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&result); err != nil {
		return result, fmt.Errorf("recipe response: %w", err)
	}
	if !errors.Is(dec.Decode(new(any)), io.EOF) || result.Version != proof.Version ||
		result.Phase != exchange.req.Phase ||
		result.DeclarationSHA256 != exchange.req.DeclarationSHA256 ||
		result.Manifest == nil {
		return result, proof.ErrIntegrity
	}
	return result, nil
}

// selection seals the reporter's manifest in place, as the wire form that the
// request and the runtime recheck carry. It returns the manifest the engine
// records and compares, which differs only for an unambiguous empty selection.
func (exchange *projectExchange) selection(result proof.RecipeResult, tree string) (*v1.ProofRecord_Manifest, error) {
	manifest := result.Manifest
	if result.Observation != nil || manifest.GetTree() != tree || tree == "" ||
		manifest.GetCoverage().GetBasis() != exchange.req.Base ||
		manifest.Coverage.Kind != exchange.req.Phase ||
		len(manifest.Coverage.Members) != len(result.Expected) ||
		!slices.EqualFunc(
			manifest.RequestedOverlays,
			exchange.req.Manifest.RequestedOverlays,
			func(a, b *v1.ProofRecord_Overlay) bool { return proto.Equal(a, b) },
		) {
		return nil, proof.ErrIntegrity
	}
	if err := exchange.verifyClaimIdentity(manifest); err != nil {
		return nil, err
	}
	if err := exchange.verifySelection(result); err != nil {
		return nil, err
	}
	// SealRecipe folds the reporter's own gaps into the sealed set, so whether
	// the reporter reported any must be read before it runs.
	reported := len(manifest.GetCoverage().GetGaps()) == 0
	if err := proof.SealRecipe(manifest); err != nil {
		return nil, fmt.Errorf("seal recipe: %w", err)
	}
	exchange.emptySelection = false
	if canonical, ok := exchange.canonicalSelection(manifest, reported); ok {
		exchange.emptySelection = true
		return canonical, nil
	}
	return manifest, nil
}

// canonicalSelection gives the engine's view of a sealed wire manifest whose
// only gap is the synthetic empty changed-paths row. The wire manifest is left
// untouched. Any other gap, state or shape keeps the wire manifest as is.
func (exchange *projectExchange) canonicalSelection(
	wire *v1.ProofRecord_Manifest,
	reported bool,
) (*v1.ProofRecord_Manifest, bool) {
	if !reported || exchange.req.Base == "" || exchange.req.Base != exchange.req.Candidate ||
		len(wire.RequestedOverlays) > 0 || len(wire.ActualOverlays) > 0 ||
		!slices.Equal(wire.GetCoverage().GetGaps(), []string{syntheticSelectionGap}) {
		return nil, false
	}
	canonical := proto.CloneOf(wire)
	row, ok := emptyChangedPathsRow(canonical)
	if !ok {
		return nil, false
	}
	row.Identity = emptyChangedPaths
	// internal/proof accepts a selection basis only when Sha256 is the digest of its identity.
	row.Sha256 = fmt.Sprintf("%x", sha256.Sum256([]byte(emptyChangedPaths)))
	// InputGaps reports every non-succeeded row in every inventory, including
	// unknown or contradictory observations, so this checks the whole view.
	canonical.Coverage.Gaps = nil
	if len(proof.InputGaps(canonical)) != 0 {
		return nil, false
	}
	digest, err := proof.ManifestDigest(canonical)
	if err != nil {
		return nil, false
	}
	canonical.Digest = digest
	return canonical, true
}

// emptyChangedPathsRow returns the manifest's one changed-paths row when it is
// the legacy reporter's measured empty diff: SUCCEEDED, no identity, the exact
// provenance, and the digest of nothing.
func emptyChangedPathsRow(m *v1.ProofRecord_Manifest) (*v1.ProofRecord_Input, bool) {
	var rows []*v1.ProofRecord_Input
	for _, in := range m.SelectionBases {
		if in.GetName() == changedPathsInput {
			rows = append(rows, in)
		}
	}
	if len(rows) != 1 {
		return nil, false
	}
	row := rows[0]
	if row.State != v1.ProofRecord_OUTCOME_SUCCEEDED || row.Identity != "" ||
		row.Provenance != changedPathsProvenance || row.Sha256 != legacyEmptySHA256() {
		return nil, false
	}
	return row, true
}

// reportedGaps keeps every gap in a verified report. Only for an empty
// selection does it drop the one synthetic gap that the wire manifest echoes.
func (exchange *projectExchange) reportedGaps(gaps []string) []string {
	if !exchange.emptySelection {
		return gaps
	}
	i := slices.Index(gaps, syntheticSelectionGap)
	if i < 0 {
		return gaps
	}
	return slices.Delete(slices.Clone(gaps), i, i+1)
}

// errExpectedMemberMissing marks a reserved member that the reviewed project has no expectation for.
var errExpectedMemberMissing = errors.New("expected member missing")

// missingExpectedMember is the refusal of a selected member that the reviewed project does not expect. It wraps
// ErrInvalid, so every caller that matches the general refusal still does.
func missingExpectedMember(member string) error {
	return fmt.Errorf("%w: %s: %w", errExpectedMemberMissing, member, proof.ErrInvalid)
}

// Check is the ProofRecipe passed to NewProofCoordinator alongside project as resolver.
func (project *ProjectRecipes) Check(
	ctx context.Context,
	auth proof.RunAuthority,
	work proof.RunWork,
) (ProofCheck, error) {
	src := work.Source
	// Hand the reviewed selection to its actual runtime check only on the
	// original drive. All cold entries obtain a fresh private wire response.
	launch := *project
	launch.inventory, launch.Discovery = nil, nil
	probe := probeFor(ctx, "launch")
	if saved, ok := ctx.Value(launchKey{}).(reservedInventory); ok && saved.matches(auth, work.Fence) {
		launch.launching = true
		launch.inventory = saved.inventory
	}
	actual, exchange, err := launch.discover(probe, auth, src.Inputs.InputRequest)
	if err != nil {
		return ProofCheck{}, err
	}
	if !proto.Equal(actual.Actual, src.Inputs.Actual) || !slices.Equal(actual.Unknowns, src.Inputs.Unknowns) {
		return ProofCheck{}, proof.ErrStale
	}
	selected := src.Execution.GetMembers()
	exchange.req.Expected = slices.DeleteFunc(
		exchange.req.Expected,
		func(item proof.RecipeExpected) bool { return !slices.Contains(selected, item.Member) },
	)
	if len(selected) == 0 {
		return ProofCheck{}, proof.ErrInvalid
	}
	// Rediscovery has matched the reserved inputs exactly, so a selected member without an expectation is a
	// measured fact about the reviewed project, not a stale request.
	for _, member := range selected {
		if !slices.ContainsFunc(
			exchange.req.Expected,
			func(item proof.RecipeExpected) bool { return item.Member == member },
		) {
			return ProofCheck{}, missingExpectedMember(member)
		}
	}
	if len(exchange.req.Expected) != len(selected) {
		return ProofCheck{}, proof.ErrInvalid
	}
	exchange.req.AttemptID = proofCaptureID(auth, work)
	return ProofCheck{
		RunID:        work.WardenRequest,
		Limit:        project.Limit,
		Arrived:      project.Arrived,
		Apply:        project.Apply,
		AfterRelease: project.AfterRelease,
		exchange:     &exchange,
	}, nil
}

func (check *physicalCheck) projectPrefix(ctx context.Context) error {
	host := check.capture.host
	exchange := check.spec.exchange
	if check.exchangeDir != "" {
		// Reattach to the original occurrence without overwriting its files.
		exchange.req.Root = check.root
		exchange.req.Artifacts = filepath.Join(check.exchangeDir, "outputs")
		prefix, err := exchange.reporterPrefix(ctx, host, check.exchangeDir)
		check.spec.Prefix = prefix
		return err
	}
	dir, err := host.MkdirTemp(ctx, "", "proof-run-")
	if err != nil {
		return fmt.Errorf("private exchange: %w", err)
	}
	check.exchangeDir = dir
	check.spec.Prefix, err = exchange.prepare(ctx, host, check.root, dir)
	return err
}

func (check *physicalCheck) projectObservation(ctx context.Context, obs *v1.ProofRecord_Observation) error {
	exchange := check.spec.exchange
	var report *v1.ProofRecord_Observation
	var independent bool
	artifact, err := check.capture.keepProjectFile(ctx, check.exchangeDir, "result", nil, func(reader io.Reader) error {
		result, decodeErr := exchange.decode(reader)
		if decodeErr != nil {
			return decodeErr
		}
		report = result.Observation
		independent = result.MemberResults
		return exchange.validateResult(result, obs.AttemptId)
	})
	if err != nil {
		return err
	}
	if keepErr := check.keepProjectOutputs(ctx, report, obs, artifact); keepErr != nil {
		return keepErr
	}
	exchange.bindMembers(report, obs, check.saved.Current.Run)
	if independent && len(exchange.req.Claims) == 0 && isolatedMembers(report, obs) {
		// The original mixed report is retained byte for byte. The outer
		// observation describes transport integrity, not assertion success.
		obs.Coverage.Kind = proof.MemberReport
		return nil
	}
	// A failed pre-fix command is a measured negative observation. Retain
	// its exact state and linked inner exit separately from transport integrity.
	if exchange.measuredFailure(report) {
		return nil
	}
	obs.Coverage.Gaps = append(obs.Coverage.Gaps, exchange.reportedGaps(report.Coverage.Gaps)...)
	obs.Integrity = report.Integrity
	// ExitCode belongs to the Warden process. The inner status stays in the report.
	if report.GetExitCode() != 0 {
		obs.Coverage.Gaps = append(obs.Coverage.Gaps, fmt.Sprintf("recipe exit %d", report.GetExitCode()))
	}
	obs.Truncated = obs.Truncated || report.Truncated
	return nil
}

func (exchange *projectExchange) acceptedEvidence(out *v1.ProofRecord_Output) bool {
	for _, claim := range exchange.req.Claims {
		for _, ref := range claim.Evidence {
			if proto.Equal(ref, out) {
				return true
			}
		}
	}
	return false
}

func (project *ProjectRecipes) expectations(recipe, phase string) []proof.RecipeExpected {
	var expected []proof.RecipeExpected
	for _, obligation := range project.Pin.Effective.Obligations {
		if obligation.Recipe != recipe || !slices.Contains(obligation.Scope.Phases, phase) {
			continue
		}
		for _, witness := range obligation.Witnesses {
			item := proof.RecipeExpected{Member: witness.Member, Obligation: obligation.ID, Witness: witness.ID}
			for _, approved := range project.Expected {
				if approved.Member == item.Member && approved.Obligation == item.Obligation &&
					approved.Witness == item.Witness {
					item.Tests = append(item.Tests, approved.Tests...)
					item.Packages = append(item.Packages, approved.Packages...)
				}
			}
			expected = append(expected, item)
		}
	}
	return expected
}

func (exchange *projectExchange) verifyReport(report *v1.ProofRecord_Observation) error {
	refs := make(map[string]*v1.ProofRecord_Output)
	for _, out := range report.Outputs {
		if out.GetRun() != exchange.req.AttemptID || !fs.ValidPath(out.Name) || out.Name == "result" ||
			out.Name == "." ||
			refs[out.Name] != nil {
			return proof.ErrIntegrity
		}
		refs[out.Name] = out
	}
	if err := exchange.verifyMembers(report.Members, refs); err != nil {
		return err
	}
	return exchange.verifyClaimOutputs(report, refs)
}

func (exchange *projectExchange) verifyMembers(
	members []*v1.ProofRecord_Member,
	refs map[string]*v1.ProofRecord_Output,
) error {
	for _, member := range members {
		if member.GetName() == "" {
			return proof.ErrIntegrity
		}
		for _, item := range exchange.req.Expected {
			if member.Name == item.Member && item.Witness != member.Witness {
				return proof.ErrIntegrity
			}
		}
		for _, out := range member.Outputs {
			if out == nil || (!proto.Equal(refs[out.Name], out) && !exchange.acceptedEvidence(out)) {
				return proof.ErrIntegrity
			}
		}
	}
	return nil
}

func (check *physicalCheck) keepProjectOutputs(
	ctx context.Context,
	report, obs *v1.ProofRecord_Observation,
	artifact store.EvidenceArtifact,
) error {
	if err := check.retainOutputs(ctx, check.spec.exchange.req.Artifacts, report.Outputs, obs); err != nil {
		return err
	}
	// The ledger accepts only selected members. Preserve the complete report
	// with supplemental tests and prerequisite results in the same capture.
	check.kept.Artifacts = append(check.kept.Artifacts, artifact)
	obs.Outputs = append(
		obs.Outputs,
		&v1.ProofRecord_Output{
			Run:       check.saved.Current.Run,
			Name:      artifact.Path,
			Kind:      proofArtifactKind,
			Size:      &artifact.Size,
			Sha256:    artifact.Hash,
			Integrity: proofIntact,
			MediaType: "application/json",
		},
	)
	return nil
}

func (exchange *projectExchange) bindMembers(report, obs *v1.ProofRecord_Observation, run string) {
	retained := map[string]*v1.ProofRecord_Output{}
	for _, out := range report.Outputs {
		if out.Sha256 == "" {
			continue
		}
		out.Run = run
		out.Kind = proofArtifactKind
		retained[out.Name] = out
		obs.Outputs = append(obs.Outputs, out)
	}
	seen := map[string]*v1.ProofRecord_Member{}
	for _, member := range report.Members {
		if !slices.ContainsFunc(
			exchange.req.Expected,
			func(want proof.RecipeExpected) bool { return want.Member == member.Name },
		) {
			continue
		}
		if prev := seen[member.Name]; prev != nil {
			prev.State = v1.ProofRecord_OUTCOME_CONTRADICTORY
			prev.Reason = "repeated project member"
			obs.Coverage.Gaps = append(obs.Coverage.Gaps, prev.Reason+": "+member.Name)
			continue
		}
		seen[member.Name] = member
		refs := member.Outputs
		member.Outputs = nil
		for _, out := range refs {
			if kept := retained[out.Name]; out.Run == exchange.req.AttemptID && kept != nil {
				member.Outputs = append(member.Outputs, kept)
			}
		}
		obs.Members = append(obs.Members, member)
		if slices.Contains(report.Coverage.Members, member.Name) {
			obs.Coverage.Members = append(obs.Coverage.Members, member.Name)
		}
	}
}

func matchesExpectation(item, want proof.RecipeExpected) bool {
	if item.Member != want.Member || item.Obligation != want.Obligation || item.Witness != want.Witness {
		return false
	}
	for _, name := range want.Tests {
		if !slices.Contains(item.Tests, name) {
			return false
		}
	}
	return true
}

// Give cleanup a chance after cancellation, even during shutdown.
// A disconnected fleet member may never answer.
func removeDiscovery(ctx context.Context, host hostexec.Host, repo, dir, candidate string) error {
	clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), clearTimeout)
	defer cancel()
	var err error
	if candidate != "" {
		err = removeStepWorktree(clean, host, repo, candidate)
	}
	return errors.Join(err, removeExchange(clean, host, repo, dir))
}

func removeExchange(ctx context.Context, host hostexec.Host, repo, dir string) error {
	return errors.Join(removeStepWorktree(ctx, host, repo, filepath.Join(dir, "reviewed")), host.RemoveAll(ctx, dir))
}

func (project *ProjectRecipes) reviewedHost(ctx context.Context) (hostexec.Host, error) {
	pin := project.Pin
	object, data, found, err := (proofReader{project.Hosts}).ReadProofBlob(
		ctx,
		pin.Repository,
		pin.Host,
		pin.Base,
		proof.DeclarationPath,
	)
	if err != nil {
		return nil, err
	}
	if !found || object != pin.GitObject || !bytes.Equal(data, pin.Original) {
		return nil, proof.ErrIntegrity
	}
	return resolveHost(project.Hosts, pin.Host)
}

func (exchange *projectExchange) verifyCommits(ctx context.Context, host hostexec.Host) error {
	project := exchange.project
	for _, rev := range []string{exchange.req.Base, exchange.req.Candidate, project.Pin.Base} {
		got, resolveErr := stepGitResolve(ctx, host, project.Pin.Repository, rev)
		if resolveErr != nil || got != rev {
			return errors.Join(proof.ErrStale, resolveErr)
		}
	}
	return nil
}

func (exchange *projectExchange) verifySelection(result proof.RecipeResult) error {
	manifest := result.Manifest
	seen := map[string]bool{}
	for i, item := range result.Expected {
		if seen[item.Member] || manifest.Coverage.Members[i] != item.Member ||
			!slices.ContainsFunc(exchange.req.Expected, func(work proof.RecipeExpected) bool {
				return matchesExpectation(item, work)
			}) {
			return proof.ErrIntegrity
		}
		seen[item.Member] = true
	}
	return exchange.verifyExclusions(manifest, seen)
}
func (exchange *projectExchange) verifyExclusions(manifest *v1.ProofRecord_Manifest, seen map[string]bool) error {
	for _, item := range exchange.req.Expected {
		excluded := false
		for _, basis := range manifest.SelectionBases {
			if basis.GetName() != item.Member {
				continue
			}
			if excluded || seen[item.Member] || basis.State != v1.ProofRecord_OUTCOME_NOT_APPLICABLE ||
				basis.Provenance == "" ||
				basis.Identity != "" ||
				basis.Sha256 != "" {
				return proof.ErrIntegrity
			}
			excluded = true
		}
		if !seen[item.Member] && (!excluded || len(item.Tests) > 0 || len(exchange.req.Claims) > 0) {
			return proof.ErrIntegrity
		}
	}
	return nil
}

// WitnessOverlay measures the authorized test blobs before selection. The
// dispatcher independently inventories the resulting detached checkout.
func WitnessOverlay(
	ctx context.Context,
	hosts hostexec.Hosts,
	pin proof.Pin,
	base, solution string,
	tests []string,
) ([]*v1.ProofRecord_Overlay, error) {
	host, err := resolveHost(hosts, pin.Host)
	if err != nil {
		return nil, err
	}
	var overlay []*v1.ProofRecord_Overlay
	changed := false
	for _, path := range slices.Sorted(slices.Values(tests)) {
		if !fs.ValidPath(path) || path == "." || strings.Contains("/"+path+"/", "/.git/") {
			return nil, proof.ErrForbidden
		}
		reader := proofReader{hosts}
		object, data, found, readErr := reader.ReadProofBlob(ctx, pin.Repository, pin.Host, solution, path)
		if readErr != nil {
			return nil, readErr
		}
		if !found {
			return nil, proof.ErrUnavailable
		}
		old, _, _, readErr := reader.ReadProofBlob(ctx, pin.Repository, pin.Host, base, path)
		if readErr != nil {
			return nil, readErr
		}
		if object == old {
			continue
		}
		entry, readErr := stepGit(
			ctx,
			host,
			pin.Repository,
			"--no-replace-objects",
			"--literal-pathspecs",
			"ls-tree",
			solution,
			"--",
			path,
		)
		if readErr != nil {
			return nil, readErr
		}
		mode := "-rw-r--r--"
		if strings.HasPrefix(entry, gitModeExecutable+" ") {
			mode = "-rwxr-xr-x"
		}
		overlay = append(
			overlay,
			&v1.ProofRecord_Overlay{
				Path:      path,
				Operation: "write",
				Mode:      mode,
				Sha256:    fmt.Sprintf("%x", sha256.Sum256(data)),
			},
		)
		changed = true
	}
	if len(tests) > 0 && !changed {
		return nil, proof.ErrUnavailable
	}
	return overlay, nil
}

// ApplyWitness restores only the frozen test paths into disposable work.
func (project *ProjectRecipes) ApplyWitness(spec proof.ActivationSpec) {
	project.Apply = func(ctx context.Context, host hostexec.Host, root string, requested []*v1.ProofRecord_Overlay) ([]*v1.ProofRecord_Overlay, error) {
		if spec.Solution == "" || len(requested) == 0 ||
			!slices.EqualFunc(
				spec.Overlay,
				requested,
				func(a, b *v1.ProofRecord_Overlay) bool { return proto.Equal(a, b) },
			) {
			return nil, proof.ErrForbidden
		}
		args := []string{
			"--no-replace-objects",
			"--literal-pathspecs",
			"restore",
			"--staged",
			"--worktree",
			"--source=" + spec.Solution,
			"--",
		}
		for _, file := range requested {
			args = append(args, file.Path)
		}
		if _, err := stepGit(ctx, host, root, args...); err != nil {
			return nil, err
		}
		for _, file := range requested {
			data, err := host.ReadRooted(ctx, root, file.Path)
			if err != nil {
				return nil, fmt.Errorf("read injected test: %w", err)
			}
			if fmt.Sprintf("%x", sha256.Sum256(data)) != file.Sha256 {
				return nil, proof.ErrIntegrity
			}
		}
		return requested, nil
	}
}

const recipeShellFlags = "-ec"

func (exchange *projectExchange) measuredFailure(report *v1.ProofRecord_Observation) bool {
	return len(exchange.req.Claims) == 1 && exchange.req.Claims[0].Task != "" && exchange.req.Phase == "red" &&
		report.ExitCode != nil && *report.ExitCode != 0 && !report.Truncated && len(report.Members) == 1 &&
		report.Members[0].State == v1.ProofRecord_OUTCOME_FAILED && report.Integrity == v1.ProofRecord_OUTCOME_FAILED &&
		len(
			report.Coverage.Gaps,
		) == 1 && report.Coverage.Gaps[0] == report.Members[0].Name+": "+report.Members[0].Reason
}

// RecipeInventory shares identical measurements within
// a single binding. Prepare still checks the pin and binds each claim.
type RecipeInventory struct {
	Prepare func(context.Context, proof.RunAuthority, proof.StageKey, proof.InputRequest) (ProjectRecipes, error)
	first   *ProjectRecipes
}

// DiscoverStage validates the receiver before looking up a shared measurement.
func (inv *RecipeInventory) DiscoverStage(
	ctx context.Context,
	a proof.RunAuthority,
	key proof.StageKey,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	project, err := inv.Prepare(ctx, a, key, in)
	if err != nil {
		return proof.ResolvedInputs{}, err
	}
	if inv.first == nil {
		project.inventory = make(discoveryResults)
		inv.first = &project
	} else {
		prev := inv.first
		if !sameInventory(prev.Stage, key) || prev.Pin.SHA256 != project.Pin.SHA256 ||
			prev.Pin.Host != project.Pin.Host {
			return proof.ResolvedInputs{}, proof.ErrStale
		}
		project.inventory = prev.inventory
	}
	return project.DiscoverStage(ctx, a, key, in)
}

// Only the Requirement may differ between two fulfillment receivers.
// The recipe cache still keys on the complete request, including claims.
func sameInventory(first, next proof.StageKey) bool {
	if first == next {
		return true
	}
	if first.Stage != fulfillmentStage || next.Stage != first.Stage || first.Gate != next.Gate {
		return false
	}
	var b proof.ActivationSpec
	if json.Unmarshal([]byte(next.Activation.Identity()), &b) != nil {
		return false
	}
	sibling, ok := first.ForRequirement(b.Requirement)
	return ok && sibling == next
}

// Only exact member gaps in a reviewed report may be isolated. A missing,
// truncated or ambiguous common input must still block every dependent.
func isolatedMembers(report, obs *v1.ProofRecord_Observation) bool {
	if report.Integrity != proofMixed || report.Truncated || report.GetTimedOut() || report.GetExitCode() != 1 ||
		obs.Truncated || len(obs.Coverage.Gaps) > 0 || len(obs.Members) == 0 {
		return false
	}
	var gaps []string
	for _, member := range obs.Members {
		covered := slices.Contains(obs.Coverage.Members, member.Name)
		if !validMember(member, covered) {
			return false
		}
		if member.State != proofIntact {
			gaps = append(gaps, member.Name+": "+member.Reason)
		}
	}
	return len(gaps) > 0 && slices.Equal(gaps, report.Coverage.Gaps) &&
		!slices.ContainsFunc(
			obs.Outputs,
			func(o *v1.ProofRecord_Output) bool { return o.GetIntegrity() != proofIntact },
		)
}

func (exchange *projectExchange) validateResult(result proof.RecipeResult, id string) error {
	report := result.Observation
	if !proto.Equal(result.Manifest, exchange.req.Manifest) ||
		!reflect.DeepEqual(result.Expected, exchange.req.Expected) ||
		report.GetAttemptId() != id ||
		report.GetManifestId() != exchange.req.Manifest.Digest ||
		report.GetCoverage().GetKind() != exchange.req.Phase ||
		report.Coverage.Basis != exchange.req.Base {
		return proof.ErrIntegrity
	}
	return exchange.verifyReport(report)
}

func validMember(member *v1.ProofRecord_Member, covered bool) bool {
	switch member.State {
	case proofIntact, v1.ProofRecord_OUTCOME_FAILED:
		if !covered || member.Witness == "" || len(member.Outputs) == 0 {
			return false
		}
	case proofMissing:
		if covered {
			return false
		}
	default:
		return false
	}
	return true
}
