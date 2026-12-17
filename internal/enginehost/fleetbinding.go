package enginehost

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// FleetOrigin is private installation policy for one authenticated host and
// repository. Neither the presence of a Git ref nor a project runner installs
// anything. Required maps exact workloads to mandatory profiles; Reports maps
// profiles to their declared, tree-relative gate reports.
type FleetOrigin struct {
	Publish FleetPublisher
	// Host is the connection authenticated with Authority by the service.
	Host                       hostexec.Host
	Authority                  fleet.Authority
	CommonDir, InstalledCommit string
	RequiredSource             fleetv1.FleetSource
	Required                   func([]string) string
	// Authorize checks the exact command and independently deployed declaration.
	Authorize func(*fleetv1.FleetRequest) error
	Reports   map[string]string
	// ReviewedOutputs maps each profile of the verified installed release that declares reviewed roles to its approved
	// private outputs. It is nil for an unverified project, and a profile absent from it has no reviewed mapping.
	ReviewedOutputs map[string][]fleettransport.ReviewedOutput
	// Privileged identifies independently approved non-controller deployment
	// acts by the complete verified release step, never by executable name.
	Privileged                   func(store.EpicReleaseStep) bool
	Runner, Capabilities, Policy *fleetv1.FleetComponent
}

// FleetOrigins is called again on each binding and before use. Resolve the
// host through private inventory, never by matching a project-supplied label.
type FleetOrigins func(ctx context.Context, host, repository string) (FleetOrigin, error)

type workAuthority struct {
	FleetInstallation
	origins FleetOrigins
	source  fleettransport.BindingBuilder
	// reviewed is read on each use. Nil, or a closure that returns incomplete ports, refuses reviewed work.
	reviewed func() ReviewedPorts
}

// FleetWorkFactory supplies FleetFactories.Work without opening a second
// broker, taking a discovery snapshot at startup, or caching authority.
// Its work has no reviewed ports, so reviewed occurrences are refused.
func FleetWorkFactory(
	origins FleetOrigins,
	source ...fleettransport.BindingBuilder,
) func(context.Context, FleetInstallation, FleetSite) (FleetWorkAuthority, error) {
	return FleetWorkFactoryReviewed(nil, origins, source...)
}

// FleetWorkFactoryReviewed is FleetWorkFactory with the reviewed proof ports of composition. Pass the same closure that
// supplies FleetAdapters.Reviewed. A nil closure supplies zero ports.
func FleetWorkFactoryReviewed(
	reviewed func() ReviewedPorts,
	origins FleetOrigins,
	source ...fleettransport.BindingBuilder,
) func(context.Context, FleetInstallation, FleetSite) (FleetWorkAuthority, error) {
	return func(_ context.Context, install FleetInstallation, _ FleetSite) (FleetWorkAuthority, error) {
		if origins == nil || install.Store == nil || install.Hosts == nil {
			return nil, ErrFleetRoute
		}
		work := &workAuthority{FleetInstallation: install, origins: origins, reviewed: reviewed}
		if len(source) != 0 {
			if len(source) != 1 || source[0] == nil {
				return nil, ErrFleetRoute
			}
			work.source = source[0]
		}
		return work, nil
	}
}

// reviewedPorts returns the composition's ports, or zero ports when none were supplied.
func (w *workAuthority) reviewedPorts() ReviewedPorts {
	if w.reviewed == nil {
		return ReviewedPorts{}
	}
	return w.reviewed()
}

func (w *workAuthority) origin(ctx context.Context, name, repo string) (FleetOrigin, hostexec.Host, error) {
	if !filepath.IsAbs(repo) || name == "" || w.origins == nil {
		return FleetOrigin{}, nil, ErrFleetRoute
	}
	origin, err := w.origins(ctx, name, repo)
	if err != nil || !origin.identifies(name) {
		return FleetOrigin{}, nil, ErrFleetRoute
	}
	host := origin.Host
	if host == nil && w.source == nil {
		host, err = w.Hosts.Host(name)
	}
	if _, local := host.(*hostexec.Local); err != nil || missingFleetPort(host) || local && name != w.Controller {
		return FleetOrigin{}, nil, ErrFleetRoute
	}
	return origin, host, nil
}

func (origin FleetOrigin) identifies(name string) bool {
	authority := origin.Authority
	return authority.Name == name && authority.Machine.GetMachineId() != "" &&
		authority.Machine.GetIncarnation() != "" && authority.BootID != "" &&
		authority.Mapping != "" && filepath.IsAbs(origin.CommonDir)
}

func (origin FleetOrigin) inputs(repo, code string, checkout fleet.Checkout) FleetInputs {
	checkout.BootID, checkout.Mapping = origin.Authority.BootID, origin.Authority.Mapping
	return FleetInputs{
		Origin:       proto.CloneOf(origin.Authority.Machine),
		Runner:       proto.CloneOf(origin.Runner),
		Policy:       proto.CloneOf(origin.Policy),
		Capabilities: proto.CloneOf(origin.Capabilities),
		Checkout:     checkout,
		Selection: fleet.Selection{
			Repository:      repo,
			CommonDir:       origin.CommonDir,
			CodeCommit:      code,
			InstalledCommit: origin.InstalledCommit,
			RequiredSource:  origin.RequiredSource,
		},
	}
}

func (origin FleetOrigin) matches(binding fleet.Binding) bool {
	sel := binding.Selection
	return binding.Checkout.BootID == origin.Authority.BootID && binding.Checkout.Mapping == origin.Authority.Mapping &&
		origin.Authority.OriginPC &&
		proto.Equal(binding.Origin, origin.Authority.Machine) &&
		proto.Equal(binding.Runner, origin.Runner) &&
		proto.Equal(binding.Policy, origin.Policy) &&
		proto.Equal(binding.Capabilities, origin.Capabilities) &&
		sel.CommonDir == origin.CommonDir &&
		sel.InstalledCommit == origin.InstalledCommit &&
		sel.RequiredSource == origin.RequiredSource
}

func (w *workAuthority) sourceBuilder() fleettransport.BindingBuilder {
	if w.source != nil {
		return w.source
	}
	return func(ctx context.Context, binding fleet.Binding) (fleettransport.Builder, error) {
		origin, host, err := w.origin(ctx, binding.Checkout.Host, binding.Selection.Repository)
		if err != nil {
			return nil, err
		}
		if !origin.matches(binding) {
			return nil, fleet.ErrStaleRuling
		}
		return fleettransport.NewBuilder(fleettransport.SourceConfig{
			Binder: w, Snapshots: fleet.OnOrigin(host),
		}), nil
	}
}

// Binding always uses immutable objects on the same origin, including on a
// controller where a checkout with an identical pathname also exists.
func (w *workAuthority) Bind(ctx context.Context, binding fleet.Binding) (*fleetv1.FleetRequest, error) {
	sel, checkout := binding.Selection, binding.Checkout
	origin, host, err := w.origin(ctx, checkout.Host, sel.Repository)
	if err != nil {
		return nil, err
	}
	if !origin.matches(binding) {
		return nil, fleet.ErrStaleRuling
	}
	if origin.Required != nil {
		if required := origin.Required(binding.Argv); required != "" {
			sel.RequiredProfile = required
		}
	}
	binding.Selection = sel
	request, profile, err := (fleet.LocalBinder{Resolver: fleet.OnOrigin(host)}).BindProfile(ctx, binding)
	if err != nil {
		return nil, fmt.Errorf("resolve request pins: %w", err)
	}
	if origin.Authorize != nil {
		if checkErr := origin.Authorize(request); checkErr != nil {
			return nil, checkErr
		}
	}
	var fresh FleetMaterial
	if readErr := readWorkspace(ctx, host, checkout, sel, profile, &fresh); readErr != nil {
		return nil, readErr
	}
	if !slices.Equal(fresh.Delta, sel.Edits) ||
		checkout.Material != "" && checkout.Material != materialHash(fresh.Source) {
		return nil, fleet.ErrStaleRuling
	}
	return w.originalRequest(ctx, request)
}

func (w *workAuthority) originalRequest(
	ctx context.Context,
	request *fleetv1.FleetRequest,
) (*fleetv1.FleetRequest, error) {
	prior, readErr := w.Store.ReadFleetHistory(ctx, request.RequestId)
	if readErr == nil && !proto.Equal(prior.Request, request) {
		return nil, fleet.ErrStaleRuling
	}
	if readErr != nil && !errors.Is(readErr, sql.ErrNoRows) {
		return nil, fmt.Errorf("verify original fleet request: %w", readErr)
	}
	return request, nil
}

func (w *workAuthority) Revalidate(ctx context.Context, b fleet.Binding, previous *fleetv1.FleetRequest) error {
	fresh, err := w.Bind(ctx, b)
	if err != nil {
		return err
	}
	if !proto.Equal(fresh, previous) {
		return fleet.ErrStaleRuling
	}
	return nil
}

// Resolve gets occurrence identity and authority from the durable rows first.
// Only the broker decides placement. A stored grant is never a new request.
func (w *workAuthority) Resolve(ctx context.Context, inv FleetInvocation) (FleetProvenance, error) {
	var out FleetProvenance
	if !inv.hasWork() {
		return out, ErrFleetRoute
	}
	// An explicitly reviewed occurrence is a capture only, and it is refused before any row is read unless the composition's
	// ports are complete. Nothing here treats an empty step or a broker row as authority.
	if w.refusesReviewed(inv) {
		return out, ErrReviewedAuthority
	}
	if inv.Host == "" {
		inv.Host = w.Controller
	}
	if err := w.occurrence(ctx, inv, &out); err != nil {
		return FleetProvenance{}, err
	}
	origin, host, err := w.origin(ctx, inv.Host, inv.Repository)
	if err != nil {
		return FleetProvenance{}, err
	}
	checkout := fleet.Checkout{Host: inv.Host, Directory: inv.Workspace, StepBase: inv.Material.StepBase}
	in := origin.inputs(inv.Repository, inv.Revision, checkout)
	if origin.deployment(inv.Release, out.Verified.Release) {
		out.Privileged = true
	}
	if out.Privileged {
		if checkErr := readWorkspace(
			ctx,
			host,
			checkout,
			in.Selection,
			fleet.Profile{},
			&out.Verified,
		); checkErr != nil {
			return FleetProvenance{}, checkErr
		}
		return out, nil
	}
	if !origin.Authority.OriginPC {
		return FleetProvenance{}, ErrFleetRoute
	}
	if restoreErr := w.restore(ctx, &in, &out, inv); restoreErr != nil {
		return FleetProvenance{}, restoreErr
	}
	if codeErr := resolveCodeCommit(ctx, host, inv, &in); codeErr != nil {
		return FleetProvenance{}, codeErr
	}
	if materialErr := resolveMaterial(ctx, host, origin, &in, &out, inv); materialErr != nil {
		return FleetProvenance{}, materialErr
	}
	if inv.reviewed != nil {
		// Open reopens the producer before any use, then the candidate compares what it observes of this occurrence.
		sel, authErr := w.authorizeReviewed(ctx, inv, in, out.Arrived)
		if authErr != nil {
			return FleetProvenance{}, authErr
		}
		out.reviewed = sel
	}
	out.Inputs = in
	out.bindPublisher(origin, inv)
	return out, nil
}

// resolveCodeCommit names the workspace's HEAD as the code commit when the selection does not name one already.
func resolveCodeCommit(ctx context.Context, host hostexec.Host, inv FleetInvocation, in *FleetInputs) error {
	if in.Selection.CodeCommit != "" {
		return nil
	}
	commit, err := fleetRevision(ctx, host, inv.Workspace, "HEAD")
	if err != nil {
		return err
	}
	in.Selection.CodeCommit = commit
	return nil
}

// refusesReviewed reports whether inv is a reviewed occurrence that may not resolve: only a capture may be reviewed, and
// only when the composition's reviewed ports are complete.
func (w *workAuthority) refusesReviewed(inv FleetInvocation) bool {
	return inv.reviewed != nil && (inv.Kind != grants.KindCapture || !w.reviewedPorts().complete())
}

func (out *FleetProvenance) bindPublisher(origin FleetOrigin, inv FleetInvocation) {
	if origin.Publish != nil {
		in := out.Inputs
		inv.Arrived = out.Arrived
		reviewed := out.reviewed

		out.Publish = func(call context.Context, binding *fleet.Binding, request *fleetv1.FleetRequest) error {
			// Keep the revalidation selectors private. Never persist workspace
			// material, and never treat a prior grant as an occurrence selector.
			if binding == nil || request.GetRequestId() != in.RequestID || binding.RequestID != in.RequestID ||
				binding.Checkout != in.Checkout ||
				binding.Selection.Repository != inv.Repository ||
				!slices.Equal(binding.Argv, inv.Argv) ||
				!slices.Equal(binding.Files, inv.Material.Files) {
				return fleet.ErrStaleRuling
			}
			// A reviewed occurrence publishes exactly its selector. Ordinary work keeps its original encoding.
			var original []byte
			var encodeErr error
			if reviewed != nil {
				original, encodeErr = json.Marshal(*reviewed)
			} else {
				original, encodeErr = json.Marshal(originalSelectors(inv))
			}
			if encodeErr != nil {
				return fmt.Errorf("encode original occurrence: %w", encodeErr)
			}
			// Binding the profile sizes the request again with its floors. Use
			// that exact provenance for first admission as well as readoption.
			binding.Provenance = proto.CloneOf(request.Provenance)
			return origin.Publish(call, *binding, request, original)
		}
	}
}

func (w *workAuthority) restore(
	ctx context.Context,
	in *FleetInputs,
	out *FleetProvenance,
	inv FleetInvocation,
) error {
	key := in.key(inv.workKind(), inv.ID)
	saved, err := w.Store.ReadFleetWork(ctx, key)
	if errors.Is(err, sql.ErrNoRows) && inv.GrantID == "" {
		in.RequestID = inv.requestID()
		return w.estimates(ctx, in, out.Arrived, inv)
	}
	if err != nil {
		return fmt.Errorf("read work pins: %w", err)
	}
	if !proto.Equal(key, saved.Keys[0]) {
		return fleet.ErrStaleRuling
	}
	if inv.GrantID != "" {
		history, readErr := w.Store.ReadFleetHistory(ctx, saved.RequestId)
		if readErr != nil {
			return fmt.Errorf("read work owner: %w", readErr)
		}
		owner, _ := store.FleetOwner(history)
		if owner.GrantID != inv.GrantID {
			return fleet.ErrStaleRuling
		}
	}
	commit := saved.Pins.CodeRevision.Commit
	if inv.Revision != "" && inv.Revision != commit {
		return fleet.ErrStaleRuling
	}
	in.RequestID = saved.RequestId
	in.Selection.CodeCommit = commit
	out.Arrived = saved.Arrived.AsTime()
	in.Submitted, in.Provenance, in.Prior = saved.Submitted, saved.Provenance, saved.Prior
	return nil
}

func (inv FleetInvocation) workKind() fleetv1.FleetWorkKind {
	switch {
	case inv.Kind == grants.KindCommand:
		return fleetv1.FleetWorkKind_FLEET_WORK_KIND_COMMAND
	case inv.Kind == grants.KindCapture && inv.Step != "":
		return fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE
	case inv.Kind == grants.KindCapture:
		return fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN
	case inv.Reproduces != "":
		return fleetv1.FleetWorkKind_FLEET_WORK_KIND_REPRODUCTION
	default:
		return fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE
	}
}

func (w *workAuthority) estimates(ctx context.Context, in *FleetInputs, arrived time.Time, inv FleetInvocation) error {
	id := inv.ID
	switch inv.Kind {
	case grants.KindCommand:
		id = "c" + id
	case grants.KindStepGate:
		id = "step:" + id
	case grants.KindNodeCheck:
		id = "check:" + id
	case grants.KindCapture:
		id = captureEventPrefix + id
	}
	signal, err := w.Store.SignalRequest(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		signal = signalSubmission(
			inv.Step,
			string(inv.Kind),
			inv.Repository,
			signalIdentity(inv.Host, inv.Workspace),
			inv.Argv,
			arrived,
			inv.Submitted,
		)
		if sizeErr := sizeSubmission(ctx, w.Store, signal); sizeErr != nil {
			return sizeErr
		}
	} else if err != nil {
		return fmt.Errorf("read occurrence estimates: %w", err)
	}
	if signal.Provenance.GetWorkload() != signalIdentity(inv.Argv...) ||
		(inv.Submitted != nil && !proto.Equal(inv.Submitted, signal.Submitted)) {
		return fleet.ErrStaleRuling
	}
	in.Submitted, in.Provenance, in.Prior = signal.Submitted, signal.Provenance, signal.Prior
	return nil
}

func resolveMaterial(
	ctx context.Context,
	host hostexec.Host,
	origin FleetOrigin,
	in *FleetInputs,
	out *FleetProvenance,
	inv FleetInvocation,
) error {
	sel := &in.Selection
	if origin.Required != nil {
		sel.RequiredProfile = origin.Required(inv.Argv)
	}
	resolved, err := fleet.OnOrigin(host).Resolve(ctx, *sel)
	if err != nil {
		return fmt.Errorf("read pinned declaration: %w", err)
	}
	profile, err := matchingProfile(resolved.Manifest, sel, inv.Argv)
	if err != nil {
		return err
	}
	mat := &out.Verified
	mat.Files = slices.Clone(inv.Material.Files)
	mat.StepBase = in.Checkout.StepBase
	mat.Source.BaseCommit, err = comparison(ctx, host, inv.Workspace, mat.StepBase, *sel)
	if err != nil {
		return err
	}
	in.Checkout.Comparison = mat.Source.BaseCommit
	if readErr := readWorkspace(ctx, host, in.Checkout, *sel, profile, mat); readErr != nil {
		return readErr
	}
	sel.Edits = mat.Delta
	in.Checkout.Material = materialHash(mat.Source)
	if sel.RequiredProfile == "" {
		if sel.RequiredSource != 0 && sel.RequiredSource != fleetv1.FleetSource_FLEET_SOURCE_LEGACY_ORIGIN_ONLY {
			return ErrFleetRoute
		}
		return nil
	}
	if len(profile.Routes) == 0 {
		return ErrFleetRoute
	}
	for _, route := range profile.Routes {
		out.Routes = append(out.Routes, grants.Route{Runner: route.Name, Classes: []string{route.Class}})
	}
	mat.Report = origin.Reports[sel.RequiredProfile]
	if mat.Report != "" && !slices.Contains(profile.Outputs.Paths, mat.Report) {
		return ErrFleetRoute
	}
	return nil
}

// The Git digest covers edits' contents and deletion flags. Also check
// modes and independently supplied portable files, without retaining bytes.
func materialHash(source fleettransport.SourceInputs) string {
	hash := sha256.New()
	for _, group := range [][]fleettransport.FileData{source.Edits, source.Portable} {
		fmt.Fprintf(hash, "%d:", len(group))
		for _, file := range group {
			fmt.Fprintf(hash, "%q:%o:%x;", file.Path, file.Mode, sha256.Sum256(file.Data))
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func matchingProfile(manifest *fleet.Declaration, sel *fleet.Selection, argv []string) (fleet.Profile, error) {
	if manifest != nil {
		for name, profile := range manifest.Profiles {
			if !slices.Equal(profile.Argv, argv) {
				continue
			}
			if sel.RequiredProfile != "" && sel.RequiredProfile != name {
				return fleet.Profile{}, ErrFleetRoute
			}
			sel.RequiredProfile = name
			return profile, nil
		}
	}
	if sel.RequiredProfile != "" {
		return fleet.Profile{}, ErrFleetRoute
	}
	return fleet.Profile{}, nil
}

func fleetGit(ctx context.Context, host hostexec.Host, dir string, args ...string) (string, error) {
	prefix := []string{"--no-lazy-fetch", gitNoReplaceObjects, "--literal-pathspecs", "-c", "core.fsmonitor=false"}
	data, err := host.Git(
		ctx,
		hostexec.GitCall{
			Dir:  dir,
			Args: append(prefix, args...),
			Env: []string{
				"GIT_CONFIG_GLOBAL=/dev/null",
				"GIT_CONFIG_NOSYSTEM=1",
				"GIT_OPTIONAL_LOCKS=0",
				"GIT_ALLOW_PROTOCOL=",
				"GIT_GRAFT_FILE=/dev/null",
			},
		},
	)
	if err != nil {
		return "", fmt.Errorf("inspect origin: %w", err)
	}
	return strings.TrimSuffix(string(data), "\n"), nil
}

func fleetRevision(ctx context.Context, host hostexec.Host, dir, ref string) (string, error) {
	return fleetGit(ctx, host, dir, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
}

func comparison(ctx context.Context, host hostexec.Host, dir, base string, sel fleet.Selection) (string, error) {
	explicit := base != ""
	if !explicit {
		const ref = "refs/remotes/origin/main"
		oid, err := fleetGit(ctx, host, dir, "for-each-ref", "--format=%(objectname)", ref)
		if err != nil || oid == "" {
			return "", err
		}
		base = oid
	}
	resolved, err := fleetRevision(ctx, host, dir, base)
	if err != nil || resolved != base || base == sel.InstalledCommit {
		return "", fleet.ErrStaleRuling
	}
	merged, err := fleetGit(ctx, host, dir, "merge-base", sel.CodeCommit, base)
	if err != nil || merged == sel.InstalledCommit || explicit && merged != base {
		return "", fleet.ErrStaleRuling
	}
	return merged, nil
}

func verifyCheckout(ctx context.Context, host hostexec.Host, checkout fleet.Checkout, sel fleet.Selection) error {
	if checkout.PID != 0 {
		cwd, start, err := shellProcess(ctx, host, checkout.PID)
		if err != nil || cwd != checkout.Directory || start != checkout.Start {
			return fleet.ErrStaleRuling
		}
	}
	root, err := fleetGit(ctx, host, checkout.Directory, "rev-parse", "--show-toplevel")
	if checkout.PID == 0 && checkout.Directory != root && root != sel.Repository {
		return fleet.ErrStaleRuling
	}
	if err != nil || fleet.OnOrigin(host).CheckWorktree(ctx, root, sel.CommonDir) != nil {
		return fleet.ErrStaleRuling
	}
	rev, err := fleetRevision(ctx, host, checkout.Directory, "HEAD")
	if err != nil || rev != sel.CodeCommit {
		return fleet.ErrStaleRuling
	}
	if checkout.Comparison == "" {
		return nil
	}
	_, err = comparison(ctx, host, checkout.Directory, checkout.Comparison, sel)
	return err
}

// Compare the actual managed checkout, not a patch supplied by a tool. A
// rename is a deletion and a write. Never follow links to fetch explicit data.
func readWorkspace(
	ctx context.Context,
	host hostexec.Host,
	checkout fleet.Checkout,
	sel fleet.Selection,
	profile fleet.Profile,
	mat *FleetMaterial,
) error {
	if err := verifyCheckout(ctx, host, checkout, sel); err != nil {
		return err
	}
	root, err := fleetGit(ctx, host, checkout.Directory, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	changes, err := fleetGit(
		ctx,
		host,
		root,
		"diff",
		"--no-ext-diff",
		"--no-textconv",
		"--name-only",
		"--no-renames",
		"-z",
		sel.CodeCommit,
		"--",
	)
	if err != nil {
		return err
	}
	extra, err := fleetGit(ctx, host, root, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return err
	}
	names := strings.Split(changes+extra, "\x00")
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		if name == "" {
			continue
		}
		rel, relErr := filepath.Rel(profile.Tree, name)
		if relErr != nil || !slices.Contains(profile.Edits, rel) {
			return fleet.ErrStaleRuling
		}
		file, readErr := originFile(ctx, host, root, name, rel)
		edit := fleet.Edit{Path: rel}
		switch {
		case errors.Is(readErr, fs.ErrNotExist):
			edit.Deleted = true
		case readErr != nil:
			return readErr
		default:
			edit.SHA256 = fmt.Sprintf("%x", sha256.Sum256(file.Data))
			mat.Source.Edits = append(mat.Source.Edits, file)
		}
		mat.Delta = append(mat.Delta, edit)
	}
	for _, name := range profile.Inputs.Portable {
		file, readErr := originFile(ctx, host, root, filepath.Join(profile.Tree, name), name)
		if readErr != nil {
			return readErr
		}
		mat.Source.Portable = append(mat.Source.Portable, file)
	}
	return nil
}

func originFile(ctx context.Context, host hostexec.Host, root, name, rel string) (fleettransport.FileData, error) {
	var file fleettransport.FileData
	info, err := host.Lstat(ctx, filepath.Join(root, name))
	if err != nil {
		return file, fmt.Errorf("inspect explicit file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return file, fleet.ErrStaleRuling
	}
	file.Path, file.Mode = rel, 0o100644
	if info.Mode()&0o111 != 0 {
		file.Mode = 0o100755
	}
	file.Data, err = host.ReadRooted(ctx, root, name)
	if err != nil {
		return file, fmt.Errorf("read explicit file: %w", err)
	}
	return file, nil
}

func shellProcess(ctx context.Context, host hostexec.Host, pid int) (string, int64, error) {
	cwd, start, err := hostexec.ProcessDirectory(ctx, host, pid)
	if err != nil {
		return "", 0, ErrFleetRoute
	}
	return cwd, start, nil
}

func (w *workAuthority) host(name string) string {
	if name == "" {
		return w.Controller
	}
	return name
}

func (w *workAuthority) occurrence(ctx context.Context, inv FleetInvocation, out *FleetProvenance) error {
	out.Arrived = inv.Arrived
	if inv.Kind != grants.KindNodeCheck && (inv.Release != nil || inv.Reproduces != "" || inv.Material.Release != nil) {
		return ErrFleetRoute
	}
	switch inv.Kind {
	case grants.KindCommand:
		return w.command(ctx, inv, out)
	case grants.KindStepGate:
		return w.stepGate(ctx, inv)
	case grants.KindCapture:
		return w.capture(ctx, inv, out)
	case grants.KindNodeCheck:
		return w.check(ctx, inv, out)
	default:
		return ErrFleetRoute
	}
}

func (w *workAuthority) command(ctx context.Context, inv FleetInvocation, out *FleetProvenance) error {
	id, err := strconv.ParseInt(inv.ID, 10, 64)
	if err != nil {
		return fleet.ErrStaleRuling
	}
	row, err := w.Store.CommandRunByID(ctx, id)
	if err != nil || row.Caller == "" || row.Caller != inv.Step || row.State == store.CommandEnded ||
		row.Grant != inv.GrantID ||
		w.host(row.Host) != inv.Host ||
		row.Dir != inv.Workspace ||
		row.Repository != inv.Repository ||
		row.Limit != inv.Limit ||
		!slices.Equal(row.Run, inv.Launch) ||
		!slices.Equal(row.Argv, inv.Argv) ||
		!w.commandCallerMatches(ctx, row.Caller, inv.Host) {
		return fleet.ErrStaleRuling
	}
	out.Arrived = row.Created
	return nil
}

// Match CommandRuns.callerHost: older step rows inherit their epic's host.
func (w *workAuthority) commandCallerMatches(ctx context.Context, step, host string) bool {
	caller, err := w.Store.Step(ctx, step)
	if err != nil {
		return false
	}
	name, err := recordName(ctx, w.Store, caller.Epic, caller.Host)
	return err == nil && w.host(name) == host
}

func (w *workAuthority) stepGate(ctx context.Context, inv FleetInvocation) error {
	row, err := w.Store.Step(ctx, inv.Step)
	if err != nil {
		return fleet.ErrStaleRuling
	}
	if !sameGateRound(inv, row) {
		return fleet.ErrStaleRuling
	}
	dir := row.Worktree
	if dir == "" {
		dir = row.Workspace
	}
	if row.Epic != inv.Epic ||
		row.Task != inv.Task ||
		row.Workspace != inv.Repository ||
		dir != inv.Workspace ||
		w.host(row.Host) != inv.Host ||
		row.Revision != inv.Material.StepBase ||
		row.GateName != inv.Gate || row.GateLimit != inv.Limit ||
		!slices.Equal(row.Gate, inv.Argv) ||
		!slices.Equal(inv.Argv, inv.Launch) ||
		!row.Ended.IsZero() {
		return fleet.ErrStaleRuling
	}
	return nil
}

func (w *workAuthority) capture(ctx context.Context, inv FleetInvocation, out *FleetProvenance) error {
	epic, err := w.Store.Epic(ctx, inv.Epic)
	physical := inv.Step == "" && inv.reviewed != nil && inv.proofRequest != ""
	// A wrapped reviewed proof launches exactly its trusted envelope; every other capture launches exactly its argv. The one
	// exception is a reserved proof verified before placement, which is metadata only and is never launched.
	launched := reviewedCaptureLaunched(inv) || reviewedMetadataVerified(inv)
	if err != nil || epic.Repository != inv.Repository || !launched {
		return fleet.ErrStaleRuling
	}
	if inv.Step == "" {
		if physical {
			return w.physical(ctx, inv, out, epic.Host)
		}
		return w.direct(ctx, inv, out, epic.Host)
	}
	return w.associated(ctx, inv, out, epic.Host)
}

// physical admits a reviewed physical proof whose capture row is not stored yet. A stored evidence run is verified exactly as
// a direct capture is. Without one, the row exists only in memory until placement is checkpointed, so the store cannot
// confirm it. The occurrence then rests on the reopened reservation alone: Resolve compares every observed field with it
// before any placement, so an unreserved or substituted row is refused there, not here.
func (w *workAuthority) physical(ctx context.Context, inv FleetInvocation, out *FleetProvenance, name string) error {
	_, readErr := w.Store.EvidenceRun(ctx, inv.ID)
	switch {
	case readErr == nil:
		return w.direct(ctx, inv, out, name)
	case !errors.Is(readErr, store.ErrNoEvidenceRun):
		return fleet.ErrStaleRuling
	}
	if inv.Arrived.IsZero() || inv.Host == "" {
		return fleet.ErrStaleRuling
	}
	out.Arrived = inv.Arrived
	return nil
}

func (w *workAuthority) direct(ctx context.Context, inv FleetInvocation, out *FleetProvenance, name string) error {
	run, readErr := w.Store.EvidenceRun(ctx, inv.ID)
	if readErr != nil || run.Epic != inv.Epic || run.Capture != "" || run.Revision != inv.Revision ||
		!run.Ended.IsZero() || time.Duration(run.Spec.Limit)*time.Second != inv.Limit ||
		!slices.Equal(run.Spec.Capture, inv.Argv) ||
		!slices.Equal(run.Spec.Artifacts, inv.Material.Files) {
		return fleet.ErrStaleRuling
	}
	if run.Spec.AfterRelease {
		name = w.Controller
	}
	out.Arrived = run.Created
	if w.host(name) != inv.Host {
		return fleet.ErrStaleRuling
	}
	return nil
}

func (w *workAuthority) associated(ctx context.Context, inv FleetInvocation, out *FleetProvenance, name string) error {
	row, readErr := w.Store.Capture(ctx, inv.ID)
	if readErr != nil || row.Step != inv.Step || row.Repository != inv.Repository || row.Epic != inv.Epic ||
		row.Grant != inv.GrantID ||
		row.Commit != inv.Revision || time.Duration(row.Limit)*time.Second != inv.Limit ||
		!row.Ended.IsZero() ||
		!slices.Equal(row.Argv, inv.Argv) ||
		!slices.Equal(row.Files, inv.Material.Files) ||
		!slices.Equal(row.Briefs, inv.Briefs) {
		return fleet.ErrStaleRuling
	}
	if row.Host != "" {
		name = row.Host
	}
	out.Arrived = row.Created
	if w.host(name) != inv.Host {
		return fleet.ErrStaleRuling
	}
	return nil
}

func (w *workAuthority) check(ctx context.Context, inv FleetInvocation, out *FleetProvenance) error {
	row, err := w.Store.NodeCheck(ctx, inv.ID)
	if err != nil || row.State != store.NodeRunning || row.Epic != inv.Epic || row.Step != inv.Step ||
		row.Gate != inv.Gate ||
		row.Grant != inv.GrantID ||
		row.Revision != inv.Revision ||
		time.Duration(row.Limit)*time.Second != inv.Limit {
		return fleet.ErrStaleRuling
	}
	out.Arrived = row.Created
	if row.Step != "" {
		return w.sessionCheck(ctx, inv, row)
	}
	return w.workflow(ctx, inv, row, out)
}

func (w *workAuthority) sessionCheck(ctx context.Context, inv FleetInvocation, row store.NodeCheck) error {
	step, readErr := w.Store.Step(ctx, row.Step)
	if readErr != nil || step.Workspace != inv.Repository || w.host(step.Host) != inv.Host || row.OnController ||
		inv.Release != nil ||
		inv.Reproduces != "" ||
		!slices.Equal(row.Argv, inv.Argv) ||
		inv.sandbox == nil || inv.sandbox.Worktree != inv.Workspace || inv.sandbox.Command != testRunCommand(row.Argv) || !slices.Equal(inv.Launch, testRunSandboxArgv(*inv.sandbox)) {
		return fleet.ErrStaleRuling
	}
	return nil
}

func (w *workAuthority) workflow(
	ctx context.Context,
	inv FleetInvocation,
	row store.NodeCheck,
	out *FleetProvenance,
) error {
	flow, err := w.Store.EpicFlow(ctx, row.Epic)
	if err != nil || flow.Epic.Repository != inv.Repository || !slices.Equal(row.Argv, inv.Launch) {
		return fleet.ErrStaleRuling
	}
	name := flow.Epic.Host
	if row.OnController {
		name = w.Controller
	}
	if w.host(name) != inv.Host {
		return fleet.ErrStaleRuling
	}
	return verifyNodeWork(flow, inv, row, out)
}

func verifyNodeWork(flow store.EpicFlow, inv FleetInvocation, row store.NodeCheck, out *FleetProvenance) error {
	work := managedWork{check: &row}
	if row.Path != "" && row.Gate == "" {
		work.identifyNode(flow)
	}
	if work.invalid || (work.original == nil) != (inv.Reproduces == "") ||
		(work.original != nil && work.original.ID != inv.Reproduces) {
		return fleet.ErrStaleRuling
	}
	if work.release != nil {
		return work.verifyRelease(flow, inv, out)
	}
	if inv.Release != nil || row.OnController || inv.Material.Release != nil || !slices.Equal(row.Argv, inv.Argv) {
		return ErrFleetRoute
	}
	return nil
}

func sameGateRound(inv FleetInvocation, row store.StepRow) bool {
	round, err := strconv.Atoi(strings.TrimPrefix(inv.ID, row.ID+":"))
	return err == nil && round > 0 && inv.ID == fmt.Sprintf("%s:%d", row.ID, round) && row.GateGrant == inv.GrantID &&
		(inv.GrantID == "" || round == row.GateRound)
}

func (inv FleetInvocation) hasWork() bool {
	return inv.ID != "" && len(inv.Argv) != 0 && len(inv.Launch) != 0 && filepath.IsAbs(inv.Workspace)
}

func (origin FleetOrigin) deployment(step *store.EpicReleaseStep, proof *store.ReleaseProof) bool {
	return proof != nil && step != nil && origin.Privileged != nil && origin.Privileged(*step)
}

// FleetOccurrenceSource reopens the authorized workspace on the same origin
// that resolved the declaration. Never take file bytes from an approval.
func FleetOccurrenceSource(
	ctx context.Context,
	host hostexec.Host,
	binding fleet.Binding,
	profile fleet.Profile,
) (fleettransport.SourceInputs, error) {
	var fresh FleetMaterial
	if err := readWorkspace(ctx, host, binding.Checkout, binding.Selection, profile, &fresh); err != nil {
		return fleettransport.SourceInputs{}, err
	}
	if !slices.Equal(fresh.Delta, binding.Selection.Edits) ||
		(binding.Checkout.Material != "" || len(fresh.Source.Edits)+len(fresh.Source.Portable) > 0) &&
			binding.Checkout.Material != materialHash(fresh.Source) {
		return fleettransport.SourceInputs{}, fleet.ErrStaleRuling
	}
	base, err := comparison(ctx, host, binding.Checkout.Directory, binding.Checkout.StepBase, binding.Selection)
	if err != nil || base != binding.Checkout.Comparison {
		return fleettransport.SourceInputs{}, fleet.ErrStaleRuling
	}
	fresh.Source.BaseCommit = base
	return fresh.Source, nil
}

// FleetPublisher receives only an occurrence resolved against its durable
// producer and a binding checked by the same ingress.
type FleetPublisher func(context.Context, fleet.Binding, *fleetv1.FleetRequest, []byte) error

// Only the selectors needed by occurrence are durable. A prior grant,
// source bytes and other invocation inputs never enter this record.
type originalInvocation struct {
	Kind       grants.Kind      `json:"kind"`
	ID         string           `json:"id"`
	Repository string           `json:"repository"`
	Workspace  string           `json:"workspace"`
	Revision   string           `json:"revision"`
	Host       string           `json:"host"`
	Epic       string           `json:"epic"`
	Task       string           `json:"task"`
	Step       string           `json:"step"`
	Gate       string           `json:"gate"`
	Reproduces string           `json:"reproduces"`
	Argv       []string         `json:"argv"`
	Launch     []string         `json:"launch"`
	Briefs     []string         `json:"briefs"`
	Arrived    time.Time        `json:"arrived"`
	Limit      time.Duration    `json:"limit"`
	StepBase   string           `json:"stepBase"`
	Files      []string         `json:"files"`
	Release    *originalStep    `json:"release"`
	Proof      *originalProof   `json:"proof"`
	Sandbox    *originalSandbox `json:"sandbox"`
}
type originalStep struct {
	Step   string             `json:"step"`
	Target string             `json:"target"`
	Undo   string             `json:"undo"`
	Kind   string             `json:"kind"`
	Params releasestep.Params `json:"params"`
	Source string             `json:"source"`
}
type originalProof struct {
	Position int64     `json:"position"`
	Step     string    `json:"step"`
	Target   string    `json:"target"`
	Undo     string    `json:"undo"`
	State    string    `json:"state"`
	Evidence string    `json:"evidence"`
	Reason   string    `json:"reason"`
	Attempt  int64     `json:"attempt"`
	At       time.Time `json:"at"`
}
type originalSandbox struct {
	SystemdRun string   `json:"systemdRun"`
	Unit       string   `json:"unit"`
	Worktree   string   `json:"worktree"`
	GitDir     string   `json:"gitDir"`
	CommonDir  string   `json:"commonDir"`
	StateDir   string   `json:"stateDir"`
	Home       string   `json:"home"`
	Cache      string   `json:"cache"`
	ReadOnly   []string `json:"readOnly"`
	Seeds      []string `json:"seeds"`
	Environ    []string `json:"environ"`
	Limit      int64    `json:"limit"`
	MemoryMax  string   `json:"memoryMax"`
	TasksMax   int64    `json:"tasksMax"`
	Command    string   `json:"command"`
}

func originalSelectors(inv FleetInvocation) originalInvocation {
	return originalInvocation{
		Kind:       inv.Kind,
		ID:         inv.ID,
		Repository: inv.Repository,
		Workspace:  inv.Workspace,
		Revision:   inv.Revision,
		Host:       inv.Host,
		Epic:       inv.Epic,
		Task:       inv.Task,
		Step:       inv.Step,
		Gate:       inv.Gate,
		Reproduces: inv.Reproduces,
		Argv:       inv.Argv,
		Launch:     inv.Launch,
		Briefs:     inv.Briefs,
		Arrived:    inv.Arrived,
		Limit:      inv.Limit,
		StepBase:   inv.Material.StepBase,
		Files:      inv.Material.Files,
		Release: (*originalStep)(
			inv.Release,
		),
		Proof:   (*originalProof)(inv.Material.Release),
		Sandbox: (*originalSandbox)(inv.sandbox),
	}
}
func (saved originalInvocation) invocation() FleetInvocation {
	return FleetInvocation{
		Kind:       saved.Kind,
		ID:         saved.ID,
		Repository: saved.Repository,
		Workspace:  saved.Workspace,
		Revision:   saved.Revision,
		Host:       saved.Host,
		Epic:       saved.Epic,
		Task:       saved.Task,
		Step:       saved.Step,
		Gate:       saved.Gate,
		Reproduces: saved.Reproduces,
		Argv:       saved.Argv,
		Launch:     saved.Launch,
		Briefs:     saved.Briefs,
		Arrived:    saved.Arrived,
		Limit:      saved.Limit,
		Material: FleetMaterial{
			StepBase: saved.StepBase,
			Files:    saved.Files,
			Release:  (*store.ReleaseProof)(saved.Proof),
		},
		Release: (*store.EpicReleaseStep)(saved.Release),
		sandbox: (*testRunSandbox)(saved.Sandbox),
	}
}

// VerifyFleetOriginal reopens the producer independently of the broker row.
// During grant handoff the producer can still be pending, or own the exact
// current grant. A different grant is never adopted. Without reviewed ports a
// reviewed original is refused.
func VerifyFleetOriginal(ctx context.Context, install FleetInstallation, data []byte, history fleet.History) error {
	return VerifyFleetOriginalReviewed(ctx, install, nil, ReviewedPorts{}, data, history)
}

// verifyFleetOriginal is the ordinary original's verification, which reads no reviewed authority.
func verifyFleetOriginal(ctx context.Context, install FleetInstallation, data []byte, history fleet.History) error {
	var original originalInvocation
	req := history.Request
	if json.Unmarshal(data, &original) != nil || len(req.GetKeys()) == 0 || install.Store == nil {
		return fleet.ErrStaleRuling
	}
	inv := original.invocation()
	key := req.Keys[0]
	if inv.ID != key.GetWorkId() || inv.Repository != key.GetRepository() ||
		inv.workKind() != key.GetKind() || !slices.Equal(inv.Argv, req.Argv) {
		return fleet.ErrStaleRuling
	}
	authority := workAuthority{FleetInstallation: install}
	var source FleetProvenance
	if err := authority.occurrence(ctx, inv, &source); err != nil {
		owner, _ := store.FleetOwner(history)
		if owner.GrantID == "" {
			return err
		}
		inv.GrantID = owner.GrantID
		if checkErr := authority.occurrence(ctx, inv, &source); checkErr != nil {
			return checkErr
		}
	}
	if !source.Arrived.Equal(req.Arrived.AsTime()) {
		return fleet.ErrStaleRuling
	}
	return nil
}

// FleetProjectFile reads the project at the already resolved full Git revision.
// A missing file is distinct from a failed object read.
func FleetProjectFile(ctx context.Context, host hostexec.Host, repo, commit string) ([]byte, error) {
	const file = ".orrery/project.toml"
	entry, err := fleetGit(ctx, host, repo, "ls-tree", commit, "--", file)
	if err != nil || entry == "" {
		return nil, err
	}
	if !strings.HasPrefix(entry, "100644 blob ") && !strings.HasPrefix(entry, "100755 blob ") {
		return nil, fleet.ErrStaleRuling
	}
	data, err := fleetGit(ctx, host, repo, "cat-file", "blob", commit+":"+file)
	return []byte(data), err
}

// reviewedProducerChange joins a reviewed original to the change of its reserved work. The selector names the work and its
// generation, and the live reservation the ledger holds for them names the change and repository the capture runs under. A
// reservation that no longer names that work, or whose change is not the binding's repository, is refused. The selector's
// approved argv is returned only when it is the binding's own argv, so the occurrence and the attributed change agree.
func reviewedProducerChange(
	ctx context.Context,
	install FleetInstallation,
	data []byte,
	b fleet.Binding,
) (string, []string, error) {
	var sel ReviewedSelector
	if err := json.Unmarshal(data, &sel); err != nil || !sel.Identity.complete() || install.Store == nil {
		return "", nil, fleet.ErrStaleRuling
	}
	physical := &ProofPhysical{Store: &proofChecks{ProofRunStore: &store.ProofRunStore{Ledger: install.Store}}}
	held, err := reviewedStageOf(ctx, install.Store, physical, sel.Identity)
	if err != nil {
		return "", nil, fleet.ErrStaleRuling
	}
	scope := held.work.Source.Inputs.Receiver.GetScope()
	if held.work.WardenRequest != sel.Identity.Request || scope.GetChange() == "" ||
		scope.GetRepository() != b.Selection.Repository || !slices.Equal(sel.Launch.Argv, b.Argv) {
		return "", nil, fleet.ErrStaleRuling
	}
	epic, err := install.Store.Epic(ctx, scope.GetChange())
	if err != nil || epic.Repository != b.Selection.Repository {
		return "", nil, fleet.ErrStaleRuling
	}
	return scope.GetChange(), sel.Launch.Argv, nil
}

// FleetProducerChange joins the protected invocation to its actual checkout
// and caller. VerifyFleetOriginal separately reopens the current producer.
// For a reviewed original it also returns the argv its reservation approved,
// which is the reviewed subcommand's argv and not an evidence vector. An
// ordinary original returns a nil argv.
func FleetProducerChange(
	ctx context.Context,
	install FleetInstallation,
	data []byte,
	b fleet.Binding,
) (string, []string, error) {
	if isReviewedOriginal(data) {
		return reviewedProducerChange(ctx, install, data, b)
	}
	var saved originalInvocation
	if json.Unmarshal(data, &saved) != nil || saved.Repository != b.Selection.Repository ||
		saved.Host != b.Checkout.Host || saved.Workspace != b.Checkout.Directory ||
		saved.StepBase != b.Checkout.StepBase || !slices.Equal(saved.Files, b.Files) ||
		saved.Revision != "" && saved.Revision != b.Selection.CodeCommit {
		return "", nil, fleet.ErrStaleRuling
	}
	if saved.Kind == grants.KindCommand {
		caller, err := install.Store.Step(ctx, saved.Step)
		if err != nil {
			return "", nil, fmt.Errorf("verify native caller: %w", err)
		}
		return caller.Epic, nil, nil
	}
	return saved.Epic, nil, nil
}
