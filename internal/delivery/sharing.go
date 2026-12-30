package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/reuse"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/transport"
	"github.com/joshsymonds/vada/internal/holder"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

const (
	// sharedFile holds what a request asks the result store, and is written before it asks. claimFile holds the answer.
	sharedFile = "shared"
	claimFile  = "claim"

	keepResults  = 24 * time.Hour
	keepReceipts = 30 * 24 * time.Hour
	resultBytes  = 10 << 30
	resultCount  = 10_000

	leaseWait  = 5 * time.Second
	leaseTries = 100

	freshWorkspace = "fresh workspace, one user"
)

// openSharing opens the retained results. Without them every request runs on its own.
func (c *Controller) openSharing(ctx context.Context) {
	dir := filepath.Join(c.root, "results")
	err := holder.PrepareDir(dir)
	if err == nil {
		c.shared, err = c.awaitStore(ctx, dir, sharing{c})
	}
	if err != nil {
		c.shared = nil
		c.log.WarnContext(ctx, "shared results are unavailable; requests run on their own", "error", err)
		return
	}
	if damaged := c.shared.Damaged(); len(damaged) > 0 {
		c.log.WarnContext(ctx, "damaged shared results are not served", "attempts", damaged)
	}
	if err = c.tellStore(ctx); err != nil {
		c.log.WarnContext(ctx, "tell the result store what it missed", "error", err)
	}
	if _, err = c.shared.Sweep(ctx); err != nil {
		c.log.WarnContext(ctx, "sweep shared results", "error", err)
	}
}

// awaitStore opens the result store. A process that was being started when the last controller ended keeps the lease
// until it runs its own program, so a held lease is asked for again. Processes start in real time, whatever the clock.
func (c *Controller) awaitStore(ctx context.Context, dir string, policy reuse.Policy) (*reuse.Store, error) {
	again := time.NewTicker(leaseWait / leaseTries)
	defer again.Stop()
	for tries := 1; ; tries++ {
		s, err := reuse.Open(dir, policy, reuse.Options{
			Now: c.now, Retain: keepResults, History: keepReceipts, MaxBytes: resultBytes, MaxAttempts: resultCount,
		})
		if err == nil || tries == leaseTries || !errors.Is(err, reuse.ErrBusy) {
			return s, err //nolint:wrapcheck // openSharing says what it was for
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for the result store: %w", context.Cause(ctx))
		case <-again.C:
		}
	}
}

func (c *Controller) closeSharing(ctx context.Context) {
	if c.shared == nil {
		return
	}
	if err := c.shared.Close(); err != nil {
		c.log.WarnContext(ctx, "close shared results", "error", err)
	}
}

// sharing answers the result store from the owner's switch and the project's current policy.
type sharing struct{ c *Controller }

func (p sharing) Approve(ctx context.Context, r reuse.Request) (reuse.Grant, error) {
	fleetRoster, _, err := p.c.roster(ctx)
	if err != nil {
		return reuse.Grant{}, err
	}
	// The store replays existing subscriptions before asking for approval.
	// A pre-upgrade question without a subscription must not open a new
	// join or hit under the old key.
	if !fleetRoster.Reuse || r.Inputs.External["profile"] == "" {
		return reuse.Grant{}, nil
	}
	// Keep new claims separate from results recorded under per-command freshness terms.
	return reuse.Grant{
		Approved: true, Boundary: r.Inputs.Repository, Version: "opt-in/1", MaxAge: keepResults,
	}, nil
}

func (p sharing) compatibleLaunch(o *order, a reuse.Access) bool {
	// A subscriber can become responsible for a launch if the original
	// consumer leaves. Match launch constraints before joining. Once the
	// worker has started, reading its result incurs no new launch.
	if id := executionOf(a.Consumer); id != a.Attempt && !exists(p.c.flightDir(a.Attempt), receiptFile) {
		f, readErr := readRecord[flight](p.c.flightDir(a.Attempt), flightFile)
		if readErr != nil || f.Launch == "" {
			other, failure := readRecord[order](p.c.flightDir(id), orderFile)
			if failure != nil || o.Request.NonRepeatable != other.Request.NonRepeatable ||
				o.Request.MaxMicros != other.Request.MaxMicros {
				return false
			}
		}
	}
	return true
}

// Authorize keeps private work with its own Design and rechecks project access on every shared read.
func (p sharing) Authorize(ctx context.Context, a reuse.Access) error {
	if a.Boundary == "" {
		if a.Principal != a.Origin {
			return reuse.ErrDenied
		}
		return nil
	}
	if project, _, _ := strings.Cut(a.Principal, "/"); project != a.Boundary {
		return reuse.ErrDenied
	}
	o, err := readRecord[order](p.c.flightDir(a.Attempt), orderFile)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: the command of this result is not on record", reuse.ErrDenied)
	}
	if err != nil {
		return err
	}
	if o.Request.Project != a.Boundary || !o.Schedule.GetReuse() || !p.compatibleLaunch(o, a) {
		return reuse.ErrDenied
	}
	policy, err := p.c.policyOf(policyKey(o.Request))
	if err != nil {
		return reuse.ErrDenied
	}
	if !p.c.currentProject(o) || !p.c.stillGranted(ctx, o, a.Attempt) ||
		!sameOutputs(o.Outputs, outputsOf(policy, o.Argv)) {
		return fmt.Errorf("%w: the project no longer grants access to this result", reuse.ErrDenied)
	}
	return nil
}

func (c *Controller) stillGranted(ctx context.Context, o *order, id string) bool {
	f, err := readRecord[flight](c.flightDir(id), flightFile)
	if errors.Is(err, os.ErrNotExist) {
		// Queued runs have no host yet. A settled run must still identify its host.
		dir := c.flightDir(id)
		return !exists(dir, receiptFile) && !exists(dir, landedFile)
	}
	if err != nil {
		return false
	}
	p, err := c.approvedProfile(o.Environment)
	return err == nil && p.Source == policyKey(o.Request) &&
		c.projectAllowed(ctx, f.Target.Host, c.placementProject(p.Public)) &&
		c.checkScheduledGrant(f.Target.Host, p) == nil
}

func sameOutputs(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

func outputsOf(policy *v1.SchedulingPolicy, argv []string) []string {
	for _, command := range policy.GetOutputs() {
		if slices.Equal(command.Argv, argv) {
			return command.Paths
		}
	}
	return nil
}

func consumerOf(design string, a *v1.CommandAttempt) string {
	return design + "/" + a.Id + "/" + a.Execution
}

func principalOf(project, design string) string { return project + "/" + design }

func digestOf(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// pinned writes a digest the way the result store names content. An unknown one stays empty.
func pinned(digest string) string {
	if digest == "" {
		return ""
	}
	return "sha256:" + digest
}

func editsOf(edits []transport.Edit) string {
	if len(edits) == 0 {
		return reuse.NoEdits
	}
	return pinned(digestOf(slices.SortedFunc(slices.Values(edits), func(a, b transport.Edit) int {
		return strings.Compare(a.Path, b.Path)
	})))
}

// closureKey names what a dependency closure follows from: the approved activation and the platform it was built for.
func closureKey(e transport.Environment, platform string) string {
	e.Closure, e.Prepare = "", nil
	return digestOf([]any{e, platform})
}

// isolationOf names what a run is guaranteed. A shared one is evidence only for requests that ask for the same.
func isolationOf(r fleet.Request) string {
	capabilities := slices.Clone(r.Capabilities)
	slices.Sort(capabilities)
	text := freshWorkspace + ", host requirements " + digestOf([]any{r.Isolation, capabilities})
	if len(r.Hosts) > 0 {
		text += ", placement " + digestOf(r.Hosts)
	}
	if r.Quiet {
		text += ", quiet host"
	}
	for _, kind := range slices.Sorted(maps.Keys(r.Need.Devices)) {
		text += fmt.Sprintf(", %d of device %q", r.Need.Devices[kind], kind)
	}
	return text + fmt.Sprintf(", %d bytes of storage", r.Need.Storage)
}

// inputsOf lists everything that may change a shared result. What cannot be pinned is named, which keeps the work
// private.
func inputsOf(o *order, closure string) reuse.Inputs {
	in := reuse.Inputs{
		Repository: o.Request.Project, Revision: o.Source.Revision, Tree: o.Source.Tree, Edits: editsOf(o.Source.Edits),
		Directory: ".", Command: o.Argv, Closure: pinned(closure), Platform: o.Request.Platform,
		Bindings: map[string]string{}, External: map[string]string{"environment": pinned(digestOf(o.Activation))},
		Isolation: isolationOf(o.Request), Outputs: []reuse.Output{},
		Limits: reuse.Limits{
			Timeout: o.Request.Limit, MilliCPU: o.Request.Need.MilliCPU, MemoryBytes: o.Request.Need.Memory,
			OutputBytes: outputLimit + capture.MaxText,
		},
	}
	// Orders from before Git project grouping used the source key as the
	// project and omitted the profile digest. Rebuild that same key at
	// completion and again when verifying each subscriber's receipt.
	if !strings.HasPrefix(o.Request.Project, "source-") || o.Request.Project != policyKey(o.Request) {
		in.External["profile"] = pinned(digestOf(o.Environment))
	}
	for _, out := range o.Outputs {
		in.Outputs = append(in.Outputs, reuse.Output{Path: out})
	}
	if o.Source.Comparison != "" {
		in.External["comparison"] = pinned(digestOf(o.Source.Comparison))
	}
	for name, id := range o.Schedule.External {
		in.External[fmt.Sprintf("declared/%d", name)] = id
	}
	if len(o.Request.Trust) > 0 {
		in.Bindings["project"] = o.Environment
	}
	if o.Activation.Activate == hostTools {
		in.Unknown = append(in.Unknown, "the host's own tools")
	}
	return in
}

// claim decides once whether a request runs, joins a live run or receives a finished result. The question is durable
// before the store hears it, so a crash in between leaves a subscription that can be repeated or given up.
func (c *Controller) claim(ctx context.Context, dir, consumer string, o *order) (reuse.Decision, error) {
	saved, err := readRecord[reuse.Decision](dir, claimFile)
	if err == nil {
		return *saved, nil
	}
	// A saved claim may be unreadable even when its file exists. Only
	// the store can reconstruct that decision without risking a second run.
	store := c.results()
	if store == nil {
		return reuse.Decision{}, fmt.Errorf("cannot recover claim while shared results are unavailable: %w", err)
	}
	asked, err := c.question(ctx, dir, consumer, o)
	if err != nil {
		return reuse.Decision{}, err
	}
	d, err := store.Claim(ctx, *asked)
	if errors.Is(err, reuse.ErrCapacity) || errors.Is(err, reuse.ErrDamaged) {
		// The run needs no store, and the ledger knows whether it was started before.
		d, err = reuse.Decision{Kind: reuse.Run, Attempt: o.Request.ID, Reason: "shared results are unavailable"}, nil
	}
	if err != nil {
		return d, fmt.Errorf("claim: %w", err)
	}
	if d.Kind == reuse.Run && d.Key == "" && o.Closure != "" {
		// Nobody else relies on the closure of a private run, so whatever its host has will do.
		o.Closure = ""
		if failure := persist(filepath.Join(dir, orderFile), o); failure != nil {
			return d, failure
		}
	}
	return d, persist(filepath.Join(dir, claimFile), d)
}

// question returns what a request asks the result store. Repeating it must repeat every input, although the policy and
// what is known of the environment may have changed since.
func (c *Controller) question(ctx context.Context, dir, consumer string, o *order) (*reuse.Request, error) {
	asked, err := readRecord[reuse.Request](dir, sharedFile)
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		return asked, err
	}
	r, _, err := c.roster(ctx)
	if err != nil {
		return nil, err
	}
	o.Closure = r.Closures[closureKey(o.Activation, o.Request.Platform)]
	if failure := persist(filepath.Join(dir, orderFile), o); failure != nil {
		return nil, failure
	}
	asked = &reuse.Request{
		Consumer: consumer, Principal: principalOf(o.Request.Project, o.Design), Attempt: o.Request.ID,
		Inputs: inputsOf(o, o.Closure),
	}
	// Opting in declares deterministic work. The store still requires every input to be pinned.
	if o.Schedule.GetReuse() {
		asked.Mode, asked.Class = reuse.Share, reuse.Deterministic
	}
	return asked, persist(filepath.Join(dir, sharedFile), asked)
}

// realizedInputs reconstructs the key from the physical order only when the
// worker corroborates it. The manifest carries display arguments, while the
// equivalence key must still use the full ordered command.
func realizedInputs(o *order, f *flight, r *receipt) reuse.Inputs {
	m, q := r.Manifest, o.Request
	if m == nil || r.Execution != q.ID || m.Revision != o.Source.Revision || m.Tree != o.Source.Tree ||
		m.Environment != o.Environment || m.Platform != q.Platform || m.Directory != "." ||
		!slices.Equal(m.Argv, displayArgs(o.Argv)) || m.TimeoutSeconds != int64(q.Limit/time.Second) ||
		r.Closure != o.Closure || m.Inputs["closure"] != r.Closure {
		return reuse.Inputs{}
	}
	if !sameReservation(q, f.Reservation.Request) {
		return reuse.Inputs{}
	}
	return inputsOf(o, r.Closure)
}

func sameReservation(q, reserved fleet.Request) bool {
	return reserved.ID == q.ID && reserved.Platform == q.Platform && reserved.Limit == q.Limit &&
		reserved.Need.MilliCPU == q.Need.MilliCPU && reserved.Need.Memory == q.Need.Memory && isolationOf(reserved) == isolationOf(q)
}

// shareResult hands a run's verified evidence to the result store before the host may remove anything.
func (c *Controller) shareResult(
	ctx context.Context, dir string, o *order, f *flight, r *receipt,
) error {
	if !exists(dir, sharedFile) {
		return nil
	}
	out := reuse.Result{
		Attempt: o.Request.ID, Launch: 1, Outcome: shareOutcome(f, r),
		Evidence: reuse.Evidence{
			Observation: o.Design + "/" + o.Attempt, Execution: o.Request.ID, Host: f.Target.Host,
			Ended: time.UnixMilli(r.Ended), ExitCode: int(r.Result.ExitCode), Truncated: r.Result.Truncated,
			Redacted: r.Result.Redacted, Limitation: strings.TrimSpace(r.Limit), Text: r.Result.Text,
		},
	}
	if r.Acknowledged > 0 {
		out.Evidence.Started = time.UnixMilli(r.Acknowledged)
	}
	out.Realized = realizedInputs(o, f, r)
	if exists(dir, outputsDir) {
		kept := make([]reuse.Artifact, 0, len(r.Artifacts))
		for _, a := range r.Artifacts {
			kept = append(
				kept,
				reuse.Artifact{Path: a.Path, Digest: pinned(a.Digest), Size: a.Size, Executable: a.Executable},
			)
		}
		out.Artifacts = uploads(dir, kept)
	}
	return c.endShared(ctx, out)
}

func (c *Controller) wakeSharers(consumers []string) {
	for _, consumer := range consumers {
		design, _, _ := strings.Cut(consumer, "/")
		c.wakeDesign(design)
	}
}

func shareOutcome(f *flight, r *receipt) reuse.Outcome {
	switch {
	case r.Replace == replaceNever || f.Reservation.Outcome == fleet.OutcomeStopped:
		return reuse.Stopped
	case r.Result.ExitCode < 0:
		return reuse.Uncertain
	case r.Result.ExitCode == 0 && f.Reservation.Interference == nil:
		return reuse.Passed
	default:
		return reuse.Failed
	}
}

// loseShared ends a shared run that went with its host. Each consumer decides whether to ask again.
func (c *Controller) loseShared(ctx context.Context, r fleet.Reservation) error {
	return c.endShared(ctx, reuse.Result{
		Attempt: r.Request.ID, Launch: 1, Outcome: reuse.Uncertain,
		Evidence: reuse.Evidence{
			Execution: r.Request.ID, Host: r.Host, Started: r.LaunchedAt, Ended: r.ReleasedAt, ExitCode: capture.NoExit,
			Limitation: "The host was lost.",
		},
	})
}

// wakeConsumers shows a run's progress to its own Design and to every other that shares it.
func (c *Controller) wakeConsumers(r fleet.Request) {
	c.wakeDesign(r.Design)
	c.wakeSharers(c.subscribers(r.ID))
}

// learnClosure remembers what an approved environment realized to, so later requests can name it as an input.
func (c *Controller) learnClosure(ctx context.Context, f *flight, o *order, result *receipt) error {
	key, closure := closureKey(o.Activation, o.Request.Platform), result.Closure
	host := f.Target.Host
	r, _, err := c.roster(ctx)
	if err != nil || r.Closures[key] == closure && slices.Contains(r.Realized[host], closure) {
		return err
	}
	err = c.changeRoster(ctx, func(r *roster) error {
		r.Closures[key] = closure
		if !slices.Contains(r.Realized[host], closure) {
			r.Realized[host] = append(r.Realized[host], closure)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// The next request is placed as soon as this one's receipt is there, and should know what the host has.
	if err = c.observeHost(ctx, host); err != nil {
		c.log.WarnContext(ctx, "host could not be observed", "host", host, "error", err)
	}
	return nil
}
