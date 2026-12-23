package enginehost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/testreport"
)

// ProofCheck is the host-approved invocation for exactly the selected members.
// Prefix contains the reviewed reporter invocation. Apply materializes and verifies
// the resolver's overlays on the selected host before admission.
type ProofCheck struct {
	exchange                   *projectExchange
	RunID                      string
	Runner                     string
	AfterRelease               bool
	Limit                      int64
	Arrived                    time.Time
	Files, Prefix, Environment []string
	Members                    []proof.Member
	Witnesses                  map[string]string
	Report                     testreport.Declaration
	Apply                      func(context.Context, hostexec.Host, string, []*v1.ProofRecord_Overlay) ([]*v1.ProofRecord_Overlay, error)
}

// ProofPlacement is the private restart checkpoint. Keep the initial identity
// across broker reoffers and the current fence for grant reclamation.
type ProofPlacement struct {
	command     []string
	Broker      *brokerPlacement         `json:"broker,omitempty"`
	ExchangeDir string                   `json:"exchangeDir,omitempty"`
	Row         store.Capture            `json:"-"`
	Initial     *v1.ProofRecord_Attempt  `json:"initial"`
	Current     *v1.ProofRecord_Attempt  `json:"current"`
	Fence       fleet.AttemptFence       `json:"fence"`
	Holder      string                   `json:"holder"`
	Directory   string                   `json:"directory"`
	Origin      string                   `json:"origin"`
	Runner      string                   `json:"runner"`
	Adapter     string                   `json:"adapter"`
	Environment string                   `json:"environment"`
	Launch      string                   `json:"launch"`
	Requested   *v1.ProofRecord_Manifest `json:"requested"`
	Actual      *v1.ProofRecord_Manifest `json:"actual"`
	// Cleaned records that the holder and checkout of a retained attempt are gone. It is set only after a successful Clean.
	Cleaned bool `json:"cleaned,omitempty"`
}

// Persist only the broker's public placement fields. Capacity permits stay private.
type brokerPlacement struct {
	Grant   string          `json:"grant"`
	Members []brokerMember  `json:"members"`
	Placed  brokerCandidate `json:"placed"`
}

type brokerMember struct {
	Host string `json:"host"`
	Pool string `json:"pool"`
	Name string `json:"name"`
}

type brokerCandidate struct {
	Machine  string `json:"machine"`
	Runner   string `json:"runner"`
	Address  string `json:"address"`
	Class    string `json:"class"`
	Instance string `json:"instance"`
}

func brokerCheckpoint(held grants.Grant) *brokerPlacement {
	placed := held.Placed
	checkpoint := &brokerPlacement{Grant: held.ID, Members: make([]brokerMember, len(held.Members)),
		Placed: brokerCandidate{placed.Machine, placed.Runner, placed.Address, placed.Class, placed.Instance}}
	for i, member := range held.Members {
		checkpoint.Members[i] = brokerMember(member)
	}
	return checkpoint
}

func (b brokerPlacement) candidate() grants.Candidate {
	return grants.Candidate{
		Machine:  b.Placed.Machine,
		Runner:   b.Placed.Runner,
		Address:  b.Placed.Address,
		Class:    b.Placed.Class,
		Instance: b.Placed.Instance,
	}
}

func (p ProofPlacement) grantID() string {
	if p.Broker != nil {
		return p.Broker.Grant
	}
	return p.Fence.GrantID
}

func (b brokerPlacement) valid(origin string) bool {
	if origin == "" || b.Grant == "" || len(b.Members) == 0 ||
		(b.Placed.Machine != "" && b.Placed.Machine != origin) || b.Placed.Runner != "" {
		return false
	}
	for _, m := range b.Members {
		if m.Host != origin || m.Pool == "" || m.Name == "" {
			return false
		}
	}
	return true
}

func (p ProofPlacement) authorized() bool {
	attempt := p.Current
	if attempt == nil || attempt.Host == "" || p.Launch == "" || p.Environment == "" || p.Holder == "" {
		return false
	}
	if p.Broker != nil {
		return p.Broker.valid(p.Origin) && attempt.Host == p.Origin && proto.Equal(attempt, p.Initial) &&
			p.Fence == (fleet.AttemptFence{}) && attempt.WardenRequest == "" && attempt.WardenWork == "" && attempt.WardenAttempt == ""
	}
	return p.ruledAuthority()
}
func (p ProofPlacement) ruledAuthority() bool {
	a := p.Current
	return completeFence(p.Fence) && p.Fence.GrantID != "" && a.WardenRequest != "" &&
		a.WardenRequest == p.Fence.RequestID && a.WardenAttempt == p.Fence.AttemptID && a.Host == p.Fence.Machine.MachineId && a.WardenWork == a.Capture
}

// SupportsProofRuns checks the capture host uses the selected admission authority.
func (c *Captures) SupportsProofRuns(pools PoolCommands) bool {
	return c != nil && proofPools(pools) && c.captures.pools == pools
}

func proofPools(pools PoolCommands) bool {
	if FleetRuled(pools) {
		return ingressOf(pools) != nil
	}
	b, ok := pools.(*grants.Broker)
	return ok && b != nil
}

// ProofCheckStore resolves only live, authorized work from its immutable source.
// BindProofCheck compares generation and previous placement before every start.
type ProofCheckStore interface {
	proof.OwnershipStore
	ProofCheck(context.Context, proof.RunAuthority, proof.RunWork) (ProofCheck, ProofPlacement, error)
	BindProofCheck(context.Context, proof.Fence, ProofPlacement, ProofPlacement) error
	// KeepProofCapture binds the retained files and measurements to the exact
	// capture and evidence run, checking the current placement before writing.
	KeepProofCapture(context.Context, proof.Fence, ProofPlacement, store.EvidenceCapture) error
	// SavedPlacement returns the checkpoint of a fence once its capture and run are verified. It never resolves the
	// recipe, so cleanup reruns no discovery.
	SavedPlacement(context.Context, proof.Fence) (ProofPlacement, error)
	// MarkCleaned replaces the checkpoint prev with next, which records a finished cleanup. It fails unless prev is
	// still the checkpoint.
	MarkCleaned(context.Context, proof.Fence, ProofPlacement, ProofPlacement) error
}

// ProofPhysical runs independent reservations through the capture host's Warden.
type ProofPhysical struct {
	Captures *Captures
	Store    ProofCheckStore
	mu       sync.Mutex
	active   map[string]*physicalCheck
	cleaning map[proof.Fence]chan struct{}
}

var _ proof.PhysicalExecutor = (*ProofPhysical)(nil)

type physicalCheck struct {
	store       ProofCheckStore
	spec        ProofCheck
	saved       ProofPlacement
	work        proof.RunWork
	capture     evidenceCapture
	root, dir   string
	epic        store.ChangeRow
	ready       chan *v1.ProofRecord_Attempt
	done        chan struct{}
	result      gateResult
	kept        store.EvidenceCapture
	err         error
	exchangeDir string
	prepared    bool
	observing   bool
	// launched is the attempt Launch returned on this executor, set under ProofPhysical.mu. It is nil while the launch
	// waits for admission and for a check that Observe resolved to re-adopt a holder.
	launched *v1.ProofRecord_Attempt
}

func proofCaptureID(auth proof.RunAuthority, work proof.RunWork) string {
	// Leave room for the evidence holder's Unix socket. Preserve all 128
	// identity bits and reattach already filed attempts under their original ID.
	digest := signalIdentity(auth.Isolation, work.WorkID, fmt.Sprint(work.Generation))[:32]
	if prior := work.Attempt.GetCapture(); prior == "proof-"+digest {
		return prior
	}
	return "p" + digest
}

// Compare the caller's immutable source with the live ownership generation.
// Owners and retained observations may change while an admission is held.
func (p *ProofPhysical) live(ctx context.Context, auth proof.RunAuthority, work proof.RunWork) error {
	live, err := p.Store.RecoverableRun(ctx, auth, work.Fence)
	if err != nil {
		return fmt.Errorf("recover ownership: %w", err)
	}
	if live.Fence != work.Fence || !sameSource(live.Source, work.Source) ||
		live.Attempt != nil && !proto.Equal(live.Attempt, work.Attempt) {
		return proof.ErrStale
	}
	return nil
}

// sameSource compares the request, execution and resolved inputs of two member sets exactly.
func sameSource(a, b proof.MemberSet) bool {
	return a.RequestID == b.RequestID && proto.Equal(a.Execution, b.Execution) &&
		proto.Equal(a.Inputs.Receiver, b.Inputs.Receiver) && proto.Equal(a.Inputs.Requested, b.Inputs.Requested) &&
		proto.Equal(a.Inputs.Actual, b.Inputs.Actual) && slices.Equal(a.Inputs.Unknowns, b.Inputs.Unknowns)
}

func validateProofSource(ctx context.Context, auth proof.RunAuthority, work proof.RunWork) error {
	src := work.Source
	scope := src.Inputs.Receiver.GetScope()
	if auth.Isolation == "" || auth.Access.Authorizer == nil || scope == nil {
		return proof.ErrForbidden
	}
	if err := auth.Access.Authorizer.AuthorizeProof(ctx, auth.Access.Principal, scope, nil); err != nil {
		return fmt.Errorf("authorize proof: %w", err)
	}
	if work.WorkID == "" || work.Generation < 1 || src.RequestID == "" || src.Execution.GetManifestId() == "" ||
		src.Inputs.Requested == nil || len(src.Inputs.Actual.GetArgv()) == 0 || scope.Candidate == "" {
		return proof.ErrInvalid
	}
	return nil
}

func (p *ProofPhysical) resolve(
	ctx context.Context,
	auth proof.RunAuthority,
	work proof.RunWork,
	local *physicalCheck,
) (*physicalCheck, error) {
	if err := validateProofSource(ctx, auth, work); err != nil {
		return nil, err
	}
	if p.Store == nil || p.Captures == nil || !proofPools(p.Captures.captures.pools) {
		return nil, proof.ErrUnavailable
	}
	if err := p.live(ctx, auth, work); err != nil {
		return nil, err
	}
	spec, saved, err := p.loadCheck(ctx, auth, work, local)
	if err != nil {
		return nil, fmt.Errorf("load check: %w", err)
	}
	if !saved.matchesSource(work) ||
		(saved.Initial != nil && (saved.Broker != nil) == FleetRuled(p.Captures.captures.pools)) {
		return nil, proof.ErrStale
	}
	check := &physicalCheck{
		store:       p.Store,
		spec:        spec,
		exchangeDir: saved.ExchangeDir,
		saved:       saved,
		work:        work,
		ready:       make(chan *v1.ProofRecord_Attempt, 1),
		done:        make(chan struct{}),
	}
	// The placement checkpoint can precede the attempt record on restart.
	if saved.Initial != nil {
		work.Attempt = saved.Initial
	}
	if setupErr := check.setup(ctx, p.Captures, proofCaptureID(auth, work)); setupErr != nil {
		return nil, setupErr
	}
	return check, nil
}

func (check *physicalCheck) setup(ctx context.Context, host *Captures, id string) error {
	src := check.work.Source.Inputs
	scope := src.Receiver.Scope
	spec := check.spec
	if spec.RunID == "" || spec.Limit <= 0 || spec.Limit > math.MaxInt64/int64(time.Second) || spec.Arrived.IsZero() {
		return proof.ErrInvalid
	}
	field, err := recordHost(spec.AfterRelease, host.controller)
	if err != nil {
		return err
	}
	epic, name, machine, err := host.captureOn(ctx, scope.Change, field)
	if err != nil {
		return err
	}
	if epic.Repository != scope.Repository || (spec.exchange != nil && name != spec.exchange.req.Pin.Host) {
		return proof.ErrForbidden
	}
	check.epic = epic
	files, err := spec.outputs(check.work.Source.Execution.Members)
	if err != nil {
		return err
	}
	row := &store.Capture{
		ID:         id,
		Epic:       scope.Change,
		Repository: scope.Repository,
		Commit:     scope.Candidate,
		Host:       field,
		Runner:     spec.Runner,
		Argv:       src.Actual.Argv,
		Files:      files,
		Briefs:     []string{spec.RunID},
		Limit:      spec.Limit,
		Created:    spec.Arrived,
		Holder:     check.saved.Holder,
		Grant:      check.saved.grantID(),
	}
	if row.Runner == "" {
		row.Runner = localRunnerName
	}
	if check.saved.Initial != nil && !check.matches(row, name) {
		return proof.ErrStale
	}
	check.capture = host.captures.onHost(name, machine).forEpic(row.Epic)
	check.capture.row = row
	return check.workspace(id)
}

func (check *physicalCheck) workspace(id string) error {
	// A controller restart changes systemd's invocation, PID and journal
	// stream. Keep those inherited values out of the child itself so the
	// full launch digest still fences reattachment. Explicit check inputs
	// below take precedence, even for these names.
	check.capture.environ = slices.DeleteFunc(slices.Clone(check.capture.environ), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return key == "INVOCATION_ID" || key == "SYSTEMD_EXEC_PID" || key == "JOURNAL_STREAM"
	})
	for _, entry := range check.spec.Environment {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			return proof.ErrInvalid
		}
		check.capture.environ = withEnv(check.capture.environ, key, value)
	}
	check.root = filepath.Join(check.capture.worktrees, id)
	dir := filepath.Clean(check.work.Source.Inputs.Actual.Directory)
	if !filepath.IsLocal(dir) || strings.Split(dir, "/")[0] == ".git" {
		return proof.ErrInvalid
	}
	check.dir = filepath.Join(check.root, dir)
	if check.saved.Initial != nil && check.saved.Directory != check.dir {
		return proof.ErrStale
	}
	return nil
}

func (spec ProofCheck) outputs(selected []string) ([]string, error) {
	files := slices.Clone(spec.Files)
	for _, member := range spec.Members {
		if slices.Contains(selected, member.ID) {
			for _, path := range member.Artifacts {
				if !slices.Contains(files, path) {
					files = append(files, path)
				}
			}
		}
	}
	if path := spec.Report.Path; path != "" && !slices.Contains(files, path) {
		files = append(files, path)
	}
	for _, file := range files {
		if !filepath.IsLocal(file) || filepath.Clean(file) != file || file == "." ||
			strings.Split(file, "/")[0] == ".git" {
			return nil, proof.ErrInvalid
		}
	}
	return files, nil
}

func (check *physicalCheck) matches(row *store.Capture, origin string) bool {
	src := check.saved
	return src.Initial.Run == check.spec.RunID && src.Current.GetRun() == check.spec.RunID &&
		src.Initial.Generation == check.work.Generation &&
		src.Initial.Capture == row.ID && src.Current.GetCapture() == row.ID &&
		src.authorized() && src.Current.Generation == check.work.Generation &&
		src.Current.AttemptId == row.ID && src.Current.ManifestId == check.work.Source.Execution.ManifestId &&
		origin == src.Origin &&
		row.Runner == src.Runner
}

func (check *physicalCheck) accepts(reclaim string, attempt fleet.AttemptFence) bool {
	return check == nil || reclaim == "" || sameFence(check.saved.Fence, attempt)
}

func (check *physicalCheck) reoffer(ctx context.Context, prev fleet.AttemptFence) error {
	if check == nil {
		return nil
	}
	if check.saved.Initial != nil && !sameFence(check.saved.Fence, prev) {
		return fleet.ErrStaleRuling
	}
	return check.prepare(ctx)
}

func (check *physicalCheck) prepare(ctx context.Context) error {
	capture := check.capture
	row := capture.row
	if err := capture.turns.addWorktree(ctx, capture.host, row.Repository, row.Commit, check.root); err != nil {
		return err
	}
	check.prepared = true
	if err := captureReset(ctx, capture.host, check.root, row.Commit, nil); err != nil {
		return err
	}
	if _, err := stepGit(ctx, capture.host, check.root, "clean", "-fdx"); err != nil {
		return err
	}
	return check.apply(ctx)
}

func (check *physicalCheck) apply(ctx context.Context) error {
	capture := check.capture
	row := capture.row
	overlays := check.work.Source.Inputs.Actual.ActualOverlays
	if len(overlays) > 0 {
		if check.spec.Apply == nil {
			return proof.ErrUnavailable
		}
		actual, err := check.spec.Apply(
			ctx,
			capture.host,
			check.root,
			proto.CloneOf(check.work.Source.Inputs.Actual).ActualOverlays,
		)
		if err != nil {
			return err
		}
		if !slices.EqualFunc(
			actual,
			overlays,
			func(got, want *v1.ProofRecord_Overlay) bool { return proto.Equal(got, want) },
		) {
			return proof.ErrIntegrity
		}
	}
	resolved, err := capture.host.EvalSymlinks(ctx, check.dir)
	if err != nil {
		return fmt.Errorf("resolve directory: %w", err)
	}
	if resolved != check.dir {
		return proof.ErrForbidden
	}
	for _, file := range row.Files {
		if _, statErr := capture.host.Lstat(ctx, filepath.Join(check.dir, file)); !errors.Is(statErr, fs.ErrNotExist) {
			return fmt.Errorf("%w: output path not empty: %s", proof.ErrIntegrity, file)
		}
	}
	return nil
}

func (check *physicalCheck) bind(
	ctx context.Context,
	held grants.Grant,
	reservation *grants.Reservation,
	plan gatePlan,
	run gateRun,
	env []string,
) error {
	var fence fleet.AttemptFence
	var broker *brokerPlacement
	var adapter, machine, workID string
	if reservation == nil {
		// Ordinary broker grants carry sizing provenance too. Only the configured
		// authority and a reservation distinguish a ruled placement.
		if FleetRuled(check.capture.pools) || held.Fleet != nil {
			return fleet.ErrRulingsUnavailable
		}
		machine = check.capture.hostName
		broker = brokerCheckpoint(held)
		if !broker.valid(machine) || (check.saved.Initial != nil && check.saved.grantID() != held.ID) {
			return proof.ErrStale
		}
	} else {
		fence = reservation.Use.Attempt
		if held.Fleet != reservation || !matchesUse(reservation.Use, fence.RequestID, held.ID) {
			return fleet.ErrStaleRuling
		}
		machine, adapter, workID = fence.Machine.MachineId, reservation.Route.Runner, check.capture.row.ID
	}
	row := check.capture.row
	src := check.work.Source
	attempt := &v1.ProofRecord_Attempt{
		AttemptId:     row.ID,
		Generation:    check.work.Generation,
		ManifestId:    src.Execution.ManifestId,
		WardenRequest: fence.RequestID,
		WardenAttempt: fence.AttemptID,
		WardenWork:    workID,
		Run:           check.spec.RunID,
		Capture:       row.ID,
		Consumers:     src.Execution.Consumers,
		Host:          machine,
	}
	next := ProofPlacement{
		Row:         *row,
		command:     run.Argv,
		ExchangeDir: check.exchangeDir,
		Initial:     check.saved.Initial,
		Current:     attempt,
		Fence:       fence,
		Holder:      plan.dir,
		Directory:   check.dir,
		Origin:      check.capture.hostName,
		Runner:      row.Runner,
		Adapter:     adapter,
		Broker:      broker,
		Environment: signalIdentity(env...),
		Launch: signalIdentity(
			plan.program,
			signalIdentity(run.Argv[1:]...),
		),
		Requested: src.Inputs.Requested,
		Actual:    src.Inputs.Actual,
	}
	if next.Initial == nil {
		next.Initial = attempt
	}
	if err := check.store.BindProofCheck(ctx, check.work.Fence, check.saved, next); err != nil {
		return fmt.Errorf("checkpoint placement: %w", err)
	}
	if check.saved.Initial == nil {
		check.ready <- proto.CloneOf(attempt)
	}
	check.saved = next
	return nil
}

func (check *physicalCheck) run(ctx context.Context) (gateResult, error) {
	capture := check.capture
	row := capture.row
	prefix, ok, err := runnerPrefix(ctx, capture.host, check.epic, row.Runner)
	if err != nil {
		return gateResult{}, err
	}
	if !ok {
		return gateResult{}, ErrFleetRoute
	}

	if row.Grant == "" {
		if prepareErr := check.prepare(ctx); prepareErr != nil {
			return gateResult{}, prepareErr
		}
	}
	if check.spec.exchange != nil {
		if len(prefix) > 0 {
			return gateResult{}, proof.ErrForbidden
		}
		if prefixErr := check.projectPrefix(ctx); prefixErr != nil {
			return gateResult{}, prefixErr
		}
	}
	item := captureItem(*row, slices.Concat(check.spec.Prefix, prefix))
	req, err := capture.captureRequest(ctx, row.Repository, check.root, row.ID, item)
	if err != nil {
		return gateResult{}, err
	}
	gate := capture.captureRunGate(row.Repository, row.Commit, check.dir, row.ID, item, nil)
	gate.work.proof = check
	if row.Grant != "" {
		return readoptGrantedGate(ctx, capture.pools, req, gate, row.Grant)
	}
	return runGrantedGate(ctx, capture.pools, req, gate)
}

// Launch waits for Warden admission. The caller keeps ctx alive through Observe.
func (p *ProofPhysical) Launch(
	ctx context.Context,
	auth proof.RunAuthority,
	work proof.RunWork,
) (*v1.ProofRecord_Attempt, error) {
	check, err := p.resolve(ctx, auth, work, nil)
	if err != nil {
		return nil, err
	}
	if check.saved.Initial != nil {
		return proto.CloneOf(check.saved.Initial), nil
	}
	id := check.capture.row.ID
	p.mu.Lock()
	if p.active == nil {
		p.active = make(map[string]*physicalCheck)
	}
	if p.active[id] != nil {
		p.mu.Unlock()
		return nil, proof.ErrConflict
	}
	p.active[id] = check
	p.mu.Unlock()
	go func() {
		check.result, check.err = check.run(ctx)
		close(check.ready)
		close(check.done)
	}()
	attempt := <-check.ready
	if attempt == nil {
		defer p.forget(id)
		if check.prepared && !errors.Is(check.err, errGateDetach) {
			return nil, errors.Join(check.err, check.remove(ctx))
		}
		return nil, check.err
	}
	p.mu.Lock()
	check.launched = proto.CloneOf(attempt)
	p.mu.Unlock()
	return attempt, nil
}

// proofCleanup is what one reservation leaves on its capture host: the holder and the checkout. It is found from the
// checkpoint, so cleanup needs no launched check.
type proofCleanup struct {
	host        hostexec.Host
	turns       *captureTurns
	repo        string
	root        string
	exchangeDir string
	holder      string
}

// run clears the holder, then removes the checkout and exchange. A holder that is still present keeps its checkout, so
// removal waits for a clear that succeeded. Both operations follow the caller's cancellation and each gives the host
// up to fleetctl.OfflineAfter to answer. The retained checkpoint lets a later owner finish an interrupted removal.
func (c proofCleanup) run(ctx context.Context) error {
	if err := gateClearWithin(ctx, c.host, c.holder, fleetctl.OfflineAfter); err != nil {
		return err
	}
	return c.remove(ctx, fleetctl.OfflineAfter)
}

func (c proofCleanup) remove(ctx context.Context, bound time.Duration) error {
	clean, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	if err := c.turns.worktrees.Acquire(clean, 1); err != nil {
		return fmt.Errorf("waiting to remove proof checkout: %w", err)
	}
	defer c.turns.worktrees.Release(1)
	err := removeStepWorktree(clean, c.host, c.repo, c.root)
	if c.exchangeDir != "" {
		err = errors.Join(err, removeExchange(clean, c.host, c.repo, c.exchangeDir))
	}
	return err
}

// A failed launch may have no retained checkpoint to resume. Keep the
// existing short cleanup window even when the launch itself was cancelled.
func (check *physicalCheck) remove(ctx context.Context) error {
	capture := check.capture
	return proofCleanup{
		host:        capture.host,
		turns:       capture.turns,
		repo:        capture.row.Repository,
		root:        check.root,
		exchangeDir: check.exchangeDir,
	}.remove(context.WithoutCancel(ctx), clearTimeout)
}

func (p *ProofPhysical) forget(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.active, id)
}

// Observe waits for the attempt this executor launched, or reclaims a stored holder when there is no local launch.
func (p *ProofPhysical) Observe(
	ctx context.Context,
	auth proof.RunAuthority,
	work proof.RunWork,
	emit func(*proof.Record) error,
) (*v1.ProofRecord_Executed, error) {
	if work.Attempt == nil || emit == nil {
		return nil, proof.ErrInvalid
	}
	id := proofCaptureID(auth, work)
	local := p.launched(id)
	fresh, err := p.resolve(ctx, auth, work, local)
	if err != nil {
		return nil, err
	}
	check, err := p.claim(id, local, fresh)
	if err != nil {
		return nil, err
	}
	defer func() {
		if ctx.Err() != nil && check != fresh {
			p.mu.Lock()
			check.observing = false
			p.mu.Unlock()
		} else {
			p.forget(id)
		}
	}()
	if check == fresh {
		check.result, check.err = check.run(ctx)
	} else {
		select {
		case <-check.done:
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for proof: %w", ctx.Err())
		}
	}
	return p.finish(ctx, auth, work, check, emit)
}

// launched returns the check whose Launch on this executor returned an attempt for capture id, and nil when there is
// none: after a restart, while the launch waits for admission, or for a check that Observe resolved itself.
func (p *ProofPhysical) launched(id string) *physicalCheck {
	p.mu.Lock()
	defer p.mu.Unlock()
	if check := p.active[id]; check != nil && check.launched != nil {
		return check
	}
	return nil
}

// claim marks the check of capture id as observed. It is local when one was launched here, a check already active
// under id, or else fresh. A local check that another observation released meanwhile, and a check that is already
// being observed, are refused.
func (p *ProofPhysical) claim(id string, local, fresh *physicalCheck) (*physicalCheck, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	check := p.active[id]
	switch {
	case local != nil && check != local:
		return nil, proof.ErrConflict
	case check == nil:
		check = fresh
		if p.active == nil {
			p.active = make(map[string]*physicalCheck)
		}
		p.active[id] = check
	}
	if check.observing {
		return nil, proof.ErrConflict
	}
	check.observing = true
	return check, nil
}

// loadCheck reuses only the recipe of the exact attempt launched here. The project reporter
// rechecks host inputs and applicability checks current claims. Always reload the checkpoint
// and let resolve validate placement, host and workspace as for a reclaimed holder.
func (p *ProofPhysical) loadCheck(
	ctx context.Context,
	auth proof.RunAuthority,
	work proof.RunWork,
	local *physicalCheck,
) (ProofCheck, ProofPlacement, error) {
	if local == nil {
		spec, saved, err := p.Store.ProofCheck(ctx, auth, work)
		if err != nil {
			return ProofCheck{}, ProofPlacement{}, fmt.Errorf("resolve proof recipe: %w", err)
		}
		return spec, saved, nil
	}
	if local.work.Fence != work.Fence || !proto.Equal(local.launched, work.Attempt) ||
		!sameSource(local.work.Source, work.Source) || local.work.WardenRequest != work.WardenRequest {
		return ProofCheck{}, ProofPlacement{}, proof.ErrStale
	}
	saved, err := p.Store.SavedPlacement(ctx, work.Fence)
	if err != nil {
		return ProofCheck{}, ProofPlacement{}, fmt.Errorf("reload placement: %w", err)
	}
	return local.spec, saved, nil
}

func (p *ProofPhysical) finish(
	ctx context.Context,
	auth proof.RunAuthority,
	work proof.RunWork,
	check *physicalCheck,
	emit func(*proof.Record) error,
) (*v1.ProofRecord_Executed, error) {
	if check.err != nil {
		return nil, check.err
	}
	if check.result.capacityHandoff != "" {
		return nil, fmt.Errorf("%w: %s", errGateLost, check.result.capacityHandoff)
	}
	if checkErr := p.live(ctx, auth, work); checkErr != nil {
		return nil, checkErr
	}
	record, err := check.observation(ctx)
	if err != nil {
		return nil, err
	}
	if keepErr := check.store.KeepProofCapture(ctx, work.Fence, check.saved, check.kept); keepErr != nil {
		return nil, fmt.Errorf("retain proof capture: %w", keepErr)
	}
	if checkErr := emit(record); checkErr != nil {
		return nil, checkErr
	}
	// Cleanup belongs to Clean. The observation is retained already, so the driver delivers it whatever Clean does.
	return &v1.ProofRecord_Executed{Attempt: check.saved.Initial, ObservationIds: []string{record.Id}}, nil
}

// ProofCleanupError is a physical cleanup of a retained attempt that failed, such as a holder that did not clear in time.
// The attempt stays open for a later resume to clean again, and nothing else about the run was decided.
type ProofCleanupError struct{ Err error }

func (e ProofCleanupError) Error() string { return e.Err.Error() }

func (e ProofCleanupError) Unwrap() error { return e.Err }

// claimCleanup serializes startup recovery and the last receiver's detach
// for the same generation. A waiter rechecks ownership and placement after
// the previous call, including when that call failed before committing.
func (p *ProofPhysical) claimCleanup(ctx context.Context, fence proof.Fence) (func(), error) {
	for {
		p.mu.Lock()
		done := p.cleaning[fence]
		if done == nil {
			if p.cleaning == nil {
				p.cleaning = make(map[proof.Fence]chan struct{})
			}
			done = make(chan struct{})
			p.cleaning[fence] = done
			p.mu.Unlock()
			return func() {
				p.mu.Lock()
				delete(p.cleaning, fence)
				close(done)
				p.mu.Unlock()
			}, nil
		}
		p.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for proof cleanup: %w", ctx.Err())
		}
	}
}

// Clean finishes the cleanup of an attempt whose observation is retained. It reads the checkpoint and the capture host
// without resolving the recipe, so it reruns no discovery, and it never launches or observes the command. An attempt
// whose launch or observation is still running is refused. A finished cleanup is recorded, and a repeat returns at once.
func (p *ProofPhysical) Clean(ctx context.Context, auth proof.RunAuthority, work proof.RunWork) error {
	if err := validateProofSource(ctx, auth, work); err != nil {
		return err
	}
	if p.Store == nil || p.Captures == nil || !proofPools(p.Captures.captures.pools) {
		return proof.ErrUnavailable
	}
	release, err := p.claimCleanup(ctx, work.Fence)
	if err != nil {
		return err
	}
	defer release()
	return p.cleanClaimed(ctx, auth, work)
}

func (p *ProofPhysical) cleanClaimed(ctx context.Context, auth proof.RunAuthority, work proof.RunWork) error {
	if err := p.live(ctx, auth, work); err != nil {
		return err
	}
	saved, err := p.Store.SavedPlacement(ctx, work.Fence)
	if err != nil {
		return fmt.Errorf("load placement: %w", err)
	}
	if saved.Initial == nil || !saved.matchesSource(work) ||
		(saved.Broker != nil) == FleetRuled(p.Captures.captures.pools) {
		return proof.ErrStale
	}
	if saved.Cleaned {
		return nil
	}
	if idleErr := p.idle(saved.Current.GetCapture()); idleErr != nil {
		return idleErr
	}
	cleanup, err := p.cleanupOf(ctx, auth, work, saved)
	if err != nil {
		return err
	}
	if cleanErr := cleanup.run(ctx); cleanErr != nil {
		return ProofCleanupError{Err: cleanErr}
	}
	done := saved
	done.Cleaned = true
	if err = p.Store.MarkCleaned(ctx, work.Fence, saved, done); err != nil {
		return fmt.Errorf("record cleanup: %w", err)
	}
	return nil
}

// idle refuses an attempt that this executor is still launching or observing. A finished launch or observation is
// idle, and so is one that was never observed.
func (p *ProofPhysical) idle(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	check := p.active[id]
	if check == nil {
		return nil
	}
	select {
	case <-check.done:
		if !check.observing {
			return nil
		}
	default:
	}
	return proof.ErrConflict
}

// cleanupOf finds the capture host and checkout root of a verified checkpoint. The root is the one resolve gives the
// attempt, and the host is the one the checkpoint names as its origin.
func (p *ProofPhysical) cleanupOf(
	ctx context.Context,
	auth proof.RunAuthority,
	work proof.RunWork,
	saved ProofPlacement,
) (proofCleanup, error) {
	scope := work.Source.Inputs.Receiver.GetScope()
	epic, name, machine, err := p.Captures.captureOn(ctx, scope.Change, saved.Origin)
	if err != nil {
		return proofCleanup{}, err
	}
	if epic.Repository != scope.Repository || name != saved.Origin {
		return proofCleanup{}, proof.ErrStale
	}
	attempt := work
	attempt.Attempt = saved.Initial
	capture := p.Captures.captures.onHost(name, machine).forEpic(scope.Change)
	return proofCleanup{
		host:        machine,
		turns:       capture.turns,
		repo:        scope.Repository,
		root:        filepath.Join(capture.worktrees, proofCaptureID(auth, attempt)),
		exchangeDir: saved.ExchangeDir,
		holder:      saved.Holder,
	}, nil
}

const (
	proofLogKind      = "log"
	proofArtifactKind = "artifact"
	proofIntact       = v1.ProofRecord_OUTCOME_SUCCEEDED
	proofMissing      = v1.ProofRecord_OUTCOME_MISSING
	proofMixed        = v1.ProofRecord_OUTCOME_MIXED
	proofUnknown      = v1.ProofRecord_OUTCOME_UNKNOWN
)

func (check *physicalCheck) observation(ctx context.Context) (*proof.Record, error) {
	attempt := check.saved.Current
	result := check.result
	if result.grant != "" && result.grant != check.saved.grantID() {
		return nil, proof.ErrStale
	}
	basis, actor := attempt.WardenAttempt, "warden"
	if check.saved.Broker != nil {
		basis, actor = attempt.AttemptId, "broker"
	}
	src := check.work.Source
	obs := &v1.ProofRecord_Observation{
		AttemptId:  attempt.AttemptId,
		ManifestId: attempt.ManifestId,
		Integrity:  proofIntact,
		Coverage:   &v1.ProofRecord_Coverage{Kind: "reported", Basis: basis},
	}
	check.kept = store.EvidenceCapture{
		Exit:     result.Exit,
		TimedOut: result.TimedOut,
		Cost:     result.Cost,
		At:       (gateLedger{now: check.capture.now}).clock(),
	}
	check.measure(obs)
	if err := check.collectReports(ctx, obs); err != nil {
		return nil, err
	}
	data, err := proto.Marshal(obs)
	if err != nil {
		return nil, fmt.Errorf("marshal observation: %w", err)
	}
	obs.Digest = fmt.Sprintf("%x", sha256.Sum256(data))
	state := v1.ProofRecord_OUTCOME_FAILED
	if result.Exit == 0 && !result.TimedOut && (check.spec.exchange == nil || obs.Integrity == proofIntact) {
		state = proofIntact
	}
	reason := fmt.Sprintf(
		"grant %s attempt %s host %s runner %s adapter %s launch %s environment %s",
		check.saved.grantID(),
		basis,
		attempt.Host,
		check.saved.Runner,
		check.saved.Adapter,
		check.saved.Launch,
		check.saved.Environment,
	)
	if result.costUnread != "" {
		// Why the cost went unread is a diagnostic. It is no gap or uncertainty, so the proof stays as certain as
		// its inputs.
		reason += " cost unread: " + result.costUnread
	}
	// Cost is optional. Its absent CPU field means unmeasured, even for a
	// conclusive observation. Only evidence gaps can make the result uncertain.
	return &proof.Record{
		Id:            "observation-" + signalIdentity(attempt.Run, basis, obs.Digest),
		Version:       proof.Version,
		RequestId:     src.RequestID,
		Scope:         src.Inputs.Receiver.Scope,
		Actor:         actor,
		State:         state,
		Reason:        reason,
		Uncertainties: slices.Concat(src.Inputs.Unknowns, obs.Coverage.Gaps),
		Payload:       &v1.ProofRecord_Observation_{Observation: obs},
	}, nil
}

func (check *physicalCheck) collectReports(ctx context.Context, obs *v1.ProofRecord_Observation) error {
	if err := check.logs(obs); err != nil {
		return err
	}
	if err := check.artifacts(ctx, obs); err != nil {
		return err
	}
	if check.spec.exchange != nil && check.result.Exit == 0 && !check.result.TimedOut {
		if err := check.projectObservation(ctx, obs); err != nil {
			return err
		}
	}
	check.verifyMembers(obs)
	if len(obs.Coverage.Gaps) > 0 || obs.Truncated {
		obs.Integrity = proofMixed
	}
	return nil
}

func (check *physicalCheck) logs(obs *v1.ProofRecord_Observation) error {
	result := check.result
	for _, log := range []struct {
		name, tail string
		total      int64
	}{{proofLogKind, result.Stdout, result.StdoutBytes}, {commandStderr, result.Stderr, result.StderrBytes}} {
		hash, size, err := check.capture.keepLog(log.tail)
		if err != nil {
			return err
		}
		state := proofIntact
		if log.total > size || size >= int64(check.capture.tail()) {
			obs.Truncated = true
			state = proofMixed
		}
		if log.name == commandStderr {
			check.kept.StderrHash, check.kept.StderrBytes = hash, size
		} else {
			check.kept.LogHash, check.kept.LogBytes = hash, size
		}
		if hash != "" {
			obs.Outputs = append(
				obs.Outputs,
				&v1.ProofRecord_Output{
					Run:       check.saved.Current.Run,
					Kind:      log.name,
					Sha256:    hash,
					Size:      &size,
					Integrity: state,
				},
			)
		}
	}
	return nil
}

func (check *physicalCheck) artifacts(ctx context.Context, obs *v1.ProofRecord_Observation) error {
	capture := check.capture
	root, err := capture.host.EvalSymlinks(ctx, check.dir)
	if err != nil {
		return fmt.Errorf("resolve directory: %w", err)
	}
	if root != check.dir {
		return proof.ErrForbidden
	}
	for _, path := range capture.row.Files {
		out := &v1.ProofRecord_Output{
			Run:       check.saved.Current.Run,
			Kind:      proofArtifactKind,
			Name:      path,
			Integrity: proofMissing,
		}
		artifact, keepErr := capture.keepArtifact(ctx, check.dir, root, path)
		switch {
		case keepErr != nil:
			artifact = store.EvidenceArtifact{Path: path, State: artifactMissing}
			out.Integrity = v1.ProofRecord_OUTCOME_UNAVAILABLE
		case artifact.State == artifactOverCap:
			obs.Truncated = true
			out.Integrity = proofMixed
			out.Size = &artifact.Size
		case artifact.State == artifactKept:
			obs.Outputs = append(obs.Outputs, out)
			out.Size = &artifact.Size
			out.Sha256 = artifact.Hash
			out.Integrity = proofIntact
			if path == check.spec.Report.Path {
				if check.spec.Report.Format == testreport.FormatJUnit {
					out.MediaType = "application/xml"
				} else {
					out.MediaType = "application/x-ndjson"
				}
				if checkErr := check.report(obs, out, artifact.Blob); checkErr != nil {
					return checkErr
				}
			}
		}
		check.kept.Artifacts = append(check.kept.Artifacts, artifact)
		if out.Integrity != proofIntact {
			obs.Coverage.Gaps = append(obs.Coverage.Gaps, path+": "+out.Integrity.String())
		}
	}
	return nil
}

func (check *physicalCheck) report(obs *v1.ProofRecord_Observation, out *v1.ProofRecord_Output, blob string) error {
	data, err := check.capture.blobs.read(blob)
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != out.Sha256 {
		out.Integrity = v1.ProofRecord_OUTCOME_FAILED
		return nil
	}
	format := check.spec.Report.Format
	tests, parseErr := testreport.Read(format, data)
	if parseErr != nil {
		out.Integrity = v1.ProofRecord_OUTCOME_FAILED
		obs.Coverage.Gaps = append(obs.Coverage.Gaps, "malformed "+format+" report")
	}
	if format == testreport.FormatGoTestJSON {
		for line := range bytes.Lines(data) {
			if len(bytes.TrimSpace(line)) > 0 && !json.Valid(line) {
				out.Integrity = proofMixed
			}
		}
	}
	for _, test := range tests {
		selector := test.Name
		if test.Package != "" {
			selector = test.Package + "/" + selector
		}
		name := check.memberName(selector)
		if test.Name == "" || name == "" {
			out.Integrity = proofMixed
			obs.Coverage.Gaps = append(obs.Coverage.Gaps, "unresolved report member: "+selector)
			continue
		}
		state := proofUnknown
		switch test.Outcome {
		case "pass":
			state = proofIntact
		case "fail":
			state = v1.ProofRecord_OUTCOME_FAILED
		case "skip":
			state = v1.ProofRecord_OUTCOME_SKIPPED
		}
		obs.Members = append(
			obs.Members,
			&v1.ProofRecord_Member{
				Name:    name,
				Witness: check.spec.Witnesses[name],
				Reason:  "reported " + selector,
				State:   state,
				Outputs: []*v1.ProofRecord_Output{out},
			},
		)
		obs.Coverage.Members = append(obs.Coverage.Members, name)
	}
	return nil
}

func (check *physicalCheck) verifyMembers(obs *v1.ProofRecord_Observation) {
	wanted := check.work.Source.Execution.Members
	seen := make(map[string]int)
	for _, member := range obs.Members {
		seen[member.Name]++
	}
	for _, member := range obs.Members {
		if !slices.Contains(wanted, member.Name) {
			obs.Coverage.Gaps = append(obs.Coverage.Gaps, "unexpected: "+member.Name)
		}
		if seen[member.Name] > 1 {
			member.State = v1.ProofRecord_OUTCOME_CONTRADICTORY
			member.Reason = "repeated member"
		}
		if member.State == v1.ProofRecord_OUTCOME_SKIPPED || seen[member.Name] > 1 {
			obs.Coverage.Gaps = append(obs.Coverage.Gaps, member.Name+": "+member.State.String())
		}
	}
	for _, name := range wanted {
		if seen[name] == 0 {
			member := &v1.ProofRecord_Member{Name: name, State: proofMissing, Reason: "no terminal report entry"}
			obs.Members = append(obs.Members, member)
			obs.Coverage.Gaps = append(obs.Coverage.Gaps, "missing: "+name)
		}
	}
	check.linkArtifacts(obs)
}

func (check *physicalCheck) linkArtifacts(obs *v1.ProofRecord_Observation) {
	for _, member := range obs.Members {
		for _, def := range check.spec.Members {
			if def.ID != member.Name {
				continue
			}
			for _, out := range obs.Outputs {
				if out.Kind == proofArtifactKind && out.Name != check.spec.Report.Path &&
					slices.Contains(def.Artifacts, out.Name) {
					member.Outputs = append(member.Outputs, out)
				}
			}
		}
	}
}

func (check *physicalCheck) measure(obs *v1.ProofRecord_Observation) {
	result := check.result
	obs.TimedOut = proto.Bool(result.TimedOut)
	if result.Exit >= -1 && result.Exit <= math.MaxInt32 {
		obs.ExitCode = proto.Int32(int32(result.Exit))
	}
	if result.Cost != nil {
		obs.Cost = &v1.ProofRecord_Cost{CpuMicros: &result.Cost.CPUUsec, MeasuredBy: "holder"}
	}
	if result.execution != nil {
		// The capture keeps the CPU time of an execution only with its memory peak (applyExecution), and an
		// observation claims no CPU time its capture lacks.
		var cpu *int64
		if result.Cost != nil {
			cpu = proto.Int64(result.Cost.CPUUsec)
		}
		obs.Cost = &v1.ProofRecord_Cost{
			CpuMicros:     cpu,
			ElapsedMicros: result.execution.WallUsec,
			MeasuredBy:    "fleet",
		}
	}
	if result.TimedOut || result.Exit == store.EnvironmentExit || result.Exit < 0 {
		obs.Coverage.Gaps = append(obs.Coverage.Gaps, "interrupted: "+result.Reason)
	}
}

func (p ProofPlacement) matchesSource(work proof.RunWork) bool {
	if p.Initial == nil {
		return work.Attempt == nil && p.Current == nil && p.grantID() == ""
	}
	return (work.Attempt == nil || proto.Equal(p.Initial, work.Attempt)) &&
		proto.Equal(p.Actual, work.Source.Inputs.Actual) &&
		proto.Equal(p.Requested, work.Source.Inputs.Requested)
}

// A test named like an ID but different from its declared selector does not
// establish that member. Ambiguous selectors are unresolved too.
func (check *physicalCheck) memberName(selector string) string {
	name := ""
	collision := false
	for _, member := range check.spec.Members {
		if member.ID == selector && member.Selector != "" {
			collision = true
		}
		if member.Selector == selector {
			if name != "" {
				return ""
			}
			name = member.ID
		}
	}
	if name == "" && !collision {
		return selector
	}
	return name
}
