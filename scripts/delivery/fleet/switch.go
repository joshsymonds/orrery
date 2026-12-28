package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A transition moves through these phases, each saved before the next step.
const (
	phaseAccepted  = "accepted"
	phaseIntent    = "intent"
	phaseActivated = "activated"
	phaseSettled   = "settled"

	operations = "operations"
	systemd    = "activation"
)

type permit struct {
	ID string `json:"id"`
	// Expires is in Unix milliseconds. A write that has not begun by then never begins.
	Expires int64 `json:"expires"`
}

func (p permit) check() error {
	if p.ID == "" {
		return refuse("no permit is given")
	}
	if time.Now().UnixMilli() >= p.Expires {
		return refuse("the permit %s has expired", p.ID)
	}
	return nil
}

type reference struct {
	Host      string `json:"host"`
	Operation string `json:"operation"`
}

type watchReference struct {
	Host string `json:"host"`
	ID   string `json:"id"`
}

// restoration is the decision, made beforehand or during recovery, that one failed system may be replaced by one
// earlier system while the store has a schema that the earlier one can open.
type restoration struct {
	Permit  permit   `json:"permit"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	Storage []string `json:"storage"`
	Seconds int      `json:"seconds"`
}

func (r restoration) check(o operation) error {
	switch {
	case r.From != o.Desired || r.To != o.Previous:
		return refuse("the restoration is for %s to %s, not for this switch", r.From, r.To)
	case len(r.Storage) == 0 || r.Seconds <= 0:
		return refuse("the restoration needs the schemas that the earlier system can open and its time to verify")
	default:
		return r.Permit.check()
	}
}

// operation is one authorized switch of one host. The host can finish and report it from this record alone.
type operation struct {
	ID string `json:"id"`
	// Rollout is what the operations of one Release on different hosts have in common.
	Rollout string `json:"rollout"`
	// Incident is the key that Orrery's inbox and the independent watch share for this destination.
	Incident string   `json:"incident"`
	Host     string   `json:"host"`
	Package  artifact `json:"package"`
	Previous string   `json:"previous"`
	Desired  string   `json:"desired"`
	Diff     string   `json:"diff"`
	// Deadline is in Unix milliseconds. No restart moves it.
	Deadline int64  `json:"deadline"`
	Permit   permit `json:"permit"`
	// After names switches of other hosts that must be healthy, with the same package, at the moment of the write.
	After   []reference     `json:"after,omitempty"`
	Restore *restoration    `json:"restore,omitempty"`
	Watch   *watchReference `json:"watch,omitempty"`
	// Supervised is the owner's decision to attend a controller's switch without a watch.
	Supervised string `json:"supervised,omitempty"`
}

// evidence is what this host's supervisor itself read about a healthy operation in the same rollout.
type evidence struct {
	reference

	Outcome string `json:"outcome"`
	// Settled is when that host reached its outcome, and Seen is when this one read it, in Unix milliseconds.
	Settled int64 `json:"settled"`
	Seen    int64 `json:"seen"`
}

type check struct {
	Name    string `json:"name"`
	Outcome string `json:"outcome"`
	Detail  string `json:"detail,omitempty"`
	// Observed is when a probe saw what its verdict says, in Unix milliseconds.
	Observed int64 `json:"observed,omitempty"`
}

// transition is one change of the system, forward or back, with what established its result.
type transition struct {
	verdict

	Phase    string   `json:"phase"`
	From     string   `json:"from"`
	To       string   `json:"to"`
	Package  string   `json:"package"`
	Permit   permit   `json:"permit"`
	Deadline int64    `json:"deadline"`
	Storage  []string `json:"storage,omitempty"`
	// Decided marks a recovery decision or a permit given beforehand. The live authority may be part of what failed,
	// so the permit stands for itself.
	Decided bool `json:"decided,omitempty"`
	// Partial allows the write to start from a half changed host.
	Partial bool `json:"partial,omitempty"`
	// Published means that the host was observed to have the system. Health is separate.
	Published   bool   `json:"published"`
	PreExisting bool   `json:"preExisting,omitempty"`
	Reconciled  bool   `json:"reconciled,omitempty"`
	Activations int    `json:"activations"`
	Exit        *int   `json:"exit"`
	Output      string `json:"output,omitempty"`
	Health      string `json:"health,omitempty"`
	// After is what other hosts showed when this switch was last authorized. The probes learn it too.
	After []evidence `json:"after,omitempty"`
	// Window counts the decisions that the probes' next answers have to follow. Only a new decision changes it.
	Window int `json:"window"`
	// Asked is the baseline's question, saved before a probe first gets it.
	Asked    *request `json:"asked,omitempty"`
	Baseline []check  `json:"baseline,omitempty"`
	Checks   []check  `json:"checks,omitempty"`
	// Since is when the switch was confirmed or a new look was decided. Earlier evidence does not count.
	Since   int64 `json:"since,omitempty"`
	Settled int64 `json:"settled,omitempty"`
	// Resumed marks a run that a decision let go on. If that run is refused, the outcome it replaced stands again.
	Resumed bool `json:"resumed,omitempty"`
}

func (t *transition) confirm() {
	t.Phase, t.Published, t.Since = phaseActivated, true, time.Now().UnixMilli()
}

func (t *transition) settle(outcome, reason string) {
	t.verdict, t.Phase, t.Settled = verdict{outcome, reason}, phaseSettled, time.Now().UnixMilli()
}

// receipt is the durable record of an operation and its answer to status.
type receipt struct {
	verdict

	Operation       operation   `json:"operation"`
	Joint           string      `json:"joint,omitempty"`
	Digest          string      `json:"digest"`
	PreviousPackage string      `json:"previousPackage"`
	Switch          *transition `json:"switch"`
	Restoration     *transition `json:"restoration,omitempty"`
	// Earlier has every result that a decision replaced, so no later success hides a failure.
	Earlier []*transition `json:"earlier,omitempty"`
	// Refusals has the reasons of resumed runs that were refused. Each left the outcome it found in place.
	Refusals   []string     `json:"refusals,omitempty"`
	Decisions  []decision   `json:"decisions,omitempty"`
	Supervised bool         `json:"supervised"`
	Now        *observation `json:"now,omitempty"`
}

// active is the transition that the host's state follows from.
func (r *receipt) active() *transition {
	if r.Restoration != nil && r.Restoration.Outcome != outcomeRefused {
		return r.Restoration
	}
	return r.Switch
}

// conclude derives the one outcome that a caller acts on. The failed switch stays visible beside a restoration.
func (r *receipt) conclude() {
	t := r.active()
	r.verdict = t.verdict
	switch {
	case t.Phase != phaseSettled:
		r.verdict = verdict{Outcome: outcomeRunning, Reason: t.Phase}
	case t == r.Restoration && t.Outcome == outcomeHealthy:
		r.verdict = verdict{outcomeRestored, r.Switch.Reason}
	case t == r.Restoration:
		r.verdict = verdict{"restoration-" + t.Outcome, t.Reason}
	}
}

// refuseWrite settles a transition that may not write. A refused resume gives back the outcome that the decision
// replaced, so that the failure stays visible and recovery stays open. Its reason is kept.
func (r *receipt) refuseWrite(t *transition, reason string) {
	if t.Resumed && len(r.Earlier) > 0 {
		last := len(r.Earlier) - 1
		r.Refusals = append(r.Refusals, reason)
		*t = *r.Earlier[last]
		r.Earlier = r.Earlier[:last]
		return
	}
	t.settle(outcomeRefused, reason)
}

// retryable tells whether a refused operation that wrote nothing may be accepted again under the same identity. A
// fresh permit, deadline or watch is no different request. Any other change is.
func (r *receipt) retryable(o operation) bool {
	if r.Switch == nil || r.Switch.Outcome != outcomeRefused || r.Switch.Activations != 0 || r.Restoration != nil ||
		len(r.Decisions) > 0 {
		return false
	}
	want, errWant := identity(o)
	have, errHave := identity(r.Operation)
	return errWant == nil && errHave == nil && want == have
}

// nextWindow is the window that a retry of a refused operation asks. The earlier one may have been asked already.
func (r *receipt) nextWindow() int {
	return max(r.Switch.Window, r.active().Window, len(r.Decisions)) + 1
}

// identity is the digest of an operation without the parts that a retry may renew: its permits, its deadline, and the
// incident and watch by which the owner would hear of another stop.
func identity(o operation) (string, error) {
	o.Permit, o.Deadline, o.Incident, o.Watch = permit{}, 0, "", nil
	if o.Restore != nil {
		restore := *o.Restore
		restore.Permit = permit{}
		o.Restore = &restore
	}
	return digest(o)
}

// restore starts a restoration under a permit. An earlier attempt stays on record.
func (r *receipt) restore(d restoration, partial bool) {
	if r.Restoration != nil {
		r.Earlier = append(r.Earlier, r.Restoration)
	}
	r.Restoration = &transition{
		Phase: phaseAccepted, From: d.From, To: d.To, Package: r.PreviousPackage, Permit: d.Permit, Storage: d.Storage,
		Deadline: time.Now().Add(time.Duration(d.Seconds) * time.Second).UnixMilli(), Decided: true, Partial: partial,
	}
}

func (h *host) store(r *receipt) error {
	r.conclude()
	return save(h.record(operations, r.Operation.ID), r)
}

// accept records an operation and starts its supervisor. A repeated request finds the same receipt.
func (h *host) accept(ctx context.Context, o operation) (any, error) {
	if !identifier.MatchString(o.ID) || o.Host != h.name {
		return nil, refuse("operation %q for host %q cannot run on %s", o.ID, o.Host, h.name)
	}
	sum, err := digest(o)
	if err != nil {
		return nil, err
	}
	lock, err := h.exclusive(ctx)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	known := new(receipt)
	found, err := load(h.record(operations, o.ID), known)
	if err != nil {
		return nil, err
	}
	if known.Joint != "" {
		return nil, refuse("joint operation requires the coordinator")
	}
	if checkErr := h.noJoint(); checkErr != nil {
		return nil, checkErr
	}
	if found && known.Digest == sum {
		return h.resume(ctx, known)
	}
	if found && !known.retryable(o) {
		return nil, refuse("operation %s already stands for another request", o.ID)
	}
	prepared, err := h.checkRequest(ctx, o)
	if err != nil {
		return nil, err
	}
	// A retry is a new request for the probes, so its questions go to the next window rather than to window 0 again.
	window := 0
	if found {
		window = known.nextWindow()
	}
	r := &receipt{
		Operation: o, Digest: sum, PreviousPackage: prepared.PreviousPackage,
		Switch: &transition{
			Phase: phaseAccepted, From: o.Previous, To: o.Desired, Package: o.Package.Path, Permit: o.Permit,
			Deadline: o.Deadline, Window: window,
		},
	}
	err = h.store(r)
	if err != nil {
		return nil, err
	}
	return h.resume(ctx, r)
}

// exclusive serializes the short changes that commands make to records.
func (h *host) exclusive(ctx context.Context) (*os.File, error) {
	for {
		lock, err := claim(h.path("commands.lock"))
		if err != nil || lock != nil {
			return lock, err
		}
		err = wait(ctx, h.poll())
		if err != nil {
			return nil, err
		}
	}
}

func wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("wait: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

// checkRequest refuses a request that could never run, before anything is recorded.
func (h *host) checkRequest(ctx context.Context, o operation) (preparation, error) {
	var none preparation
	if o.Rollout == "" || o.Incident == "" || o.Deadline <= time.Now().UnixMilli() {
		return none, refuse("an operation needs a rollout, an incident key and a deadline in the future")
	}
	if err := o.Permit.check(); err != nil {
		return none, err
	}
	// An operation whose systems are the same one cannot write, so nobody has to watch it.
	if h.Controller && o.Previous != o.Desired && o.Watch == nil && o.Supervised == "" {
		return none, refuse(
			"%s runs the controller, so its switch needs an armed watch or has to be supervised by the owner", h.name)
	}
	if o.Restore != nil {
		if err := o.Restore.check(o); err != nil {
			return none, err
		}
	}
	return h.prepared(ctx, o)
}

// prepared finds the preparation that an operation refers to, and keeps its systems for as long as the operation may
// need them.
func (h *host) prepared(ctx context.Context, o operation) (preparation, error) {
	var none preparation
	names, err := filepath.Glob(h.record("prepared", "*"))
	if err != nil {
		return none, fmt.Errorf("find the preparation: %w", err)
	}
	for _, name := range names {
		var p preparation
		if _, err = load(name, &p); err != nil {
			return none, err
		}
		if (p.Outcome == outcomeReady || p.Outcome == outcomeInstalled) && p.Package == o.Package &&
			p.Previous == o.Previous && p.Desired == o.Desired && p.Diff.Digest == o.Diff {
			return p, h.pin(ctx, o)
		}
	}
	return none, refuse("%s was not prepared for this package, system and diff", h.name)
}

// pin keeps both systems from the garbage collector until unpin.
func (h *host) pin(ctx context.Context, o operation) error {
	for name, system := range map[string]string{"previous": o.Previous, "desired": o.Desired} {
		if _, err := h.realize(ctx, "operation-"+o.ID+"-"+name, system); err != nil {
			return err
		}
	}
	return nil
}

// unpin lets the garbage collector have a settled operation's systems. The caller knows when nobody needs them.
func (h *host) unpin(id string) (any, error) {
	r, err := h.receipt(id)
	if err != nil {
		return nil, err
	}
	if r.Outcome != outcomeHealthy && r.Outcome != outcomeRestored && r.Outcome != outcomeRefused {
		return nil, refuse("operation %s is %s, so both systems may still be needed", id, r.Outcome)
	}
	for _, name := range []string{"previous", "desired"} {
		if err = os.Remove(h.path("roots", "operation-"+id+"-"+name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("unpin: %w", err)
		}
	}
	return verdict{Outcome: "unpinned"}, nil
}

func (h *host) receipt(id string) (*receipt, error) {
	r := new(receipt)
	found, err := load(h.record(operations, id), r)
	if err == nil && !found {
		err = refuse("%s has no operation %s", h.name, id)
	}
	if err == nil && (r.Switch == nil || r.Operation.ID != id) {
		err = fmt.Errorf("the record of operation %s is damaged", id)
	}
	return r, err
}

// status reads the receipt and the host as it is now.
func (h *host) status(ctx context.Context, id string) (any, error) {
	r, err := h.receipt(id)
	if err != nil {
		return nil, err
	}
	return h.describe(ctx, r)
}

func (h *host) describe(ctx context.Context, r *receipt) (any, error) {
	var err error
	if r.Supervised, err = claimed(h.lockPath(operations, r.Operation.ID)); err != nil {
		return nil, err
	}
	now, err := h.observe(ctx)
	if err != nil {
		return nil, err
	}
	expected := r.active().Package
	if r.Joint == jointReturned || r.Joint == jointReverted {
		expected = r.PreviousPackage
	}
	now.Healthy = now.runs(expected)
	r.Now = &now
	return r, nil
}

// resume starts a supervisor for an operation that has none. A settled one is only read.
func (h *host) resume(ctx context.Context, r *receipt) (any, error) {
	busy, err := claimed(h.lockPath(operations, r.Operation.ID))
	if err != nil {
		return nil, err
	}
	if r.Outcome == outcomeRunning && !busy {
		err = h.launch(ctx, commandSupervise, r.Operation.ID)
		if err != nil {
			return nil, err
		}
	}
	return h.describe(ctx, r)
}

// supervise carries an operation to its outcome from the host's own record. It needs no other service of Orrery.
func (h *host) supervise(ctx context.Context, id string) (any, error) {
	lock, err := claim(h.lockPath(operations, id))
	if err != nil {
		return nil, err
	}
	if lock == nil {
		return verdict{outcomeRunning, "another supervisor has this operation"}, nil
	}
	defer lock.Close()
	r, err := h.receipt(id)
	if err != nil {
		return nil, err
	}
	if r.Joint != "" {
		return nil, refuse("joint operation requires the coordinator")
	}
	if r.active().Phase == phaseSettled {
		return r, nil
	}
	activating, err := h.claimHost(ctx, r.active())
	if err != nil {
		return nil, err
	}
	if activating != nil {
		defer activating.Close()
	}
	// The host stays claimed until the last outcome is saved, so a queued operation never sees half of this one.
	for t := r.active(); t.Phase != phaseSettled; t = r.active() {
		err = h.carry(ctx, r, t, activating)
		if err != nil {
			return nil, err
		}
		// Only this host's own evidence of a failure uses the permit. Missing evidence, which is all that a partition
		// can cause, never does. Once somebody decides about the operation, they also decide about going back.
		if o := r.Operation; r.Restoration == nil && o.Restore != nil && t.Health == outcomeFailed &&
			len(r.Decisions) == 0 {
			r.restore(*o.Restore, false)
		}
		err = h.store(r)
		if err != nil {
			return nil, err
		}
	}
	return r, nil
}

// carry takes one transition to its end. Without the lock of the host it can only say why.
func (h *host) carry(ctx context.Context, r *receipt, t *transition, lock *os.File) error {
	if lock == nil {
		if t.Phase != phaseAccepted {
			t.settle(outcomeUncertain, "another activation of this host had not ended at the deadline")
			return nil
		}
		r.refuseWrite(t, "another activation of this host had not ended at the deadline")
		return nil
	}
	if t.Phase == phaseIntent {
		err := h.settleWrite(ctx, t)
		if err == nil {
			// The next supervisor has to ask the probes for the same evidence.
			err = h.store(r)
		}
		if err != nil {
			return err
		}
	}
	if t.Phase == phaseAccepted {
		err := h.write(ctx, r, t, lock)
		var no refusal
		if errors.As(err, &no) {
			r.refuseWrite(t, no.reason)
			return nil
		}
		if err != nil {
			return err
		}
	}
	if t.Phase == phaseActivated {
		return h.verify(ctx, r, t)
	}
	return nil
}

// claimHost waits for the lock that every activation of this host holds, including one whose supervisor was killed
// while its activation went on.
func (h *host) claimHost(ctx context.Context, t *transition) (*os.File, error) {
	for {
		lock, err := claim(h.lockPath(systemd, h.name))
		if err != nil || lock != nil || time.Now().UnixMilli() >= t.Deadline {
			return lock, err
		}
		err = wait(ctx, h.poll())
		if err != nil {
			return nil, err
		}
	}
}

// settleWrite decides what a write did whose result was lost. The lock shows that the writer has ended.
func (h *host) settleWrite(ctx context.Context, t *transition) error {
	now, err := h.observe(ctx)
	if err != nil {
		return err
	}
	switch {
	case now.at(t.To):
		t.confirm()
		t.Reconciled = true
	case now.at(t.From):
		// The profile changes first, so nothing was written.
		t.Phase = phaseAccepted
	default:
		t.settle(
			outcomeUncertain,
			fmt.Sprintf("the switch was interrupted: the profile is %s and the running system is %s",
				now.Profile, now.System),
		)
	}
	return nil
}

func (h *host) write(ctx context.Context, r *receipt, t *transition, lock *os.File) error {
	if err := h.authorize(ctx, r, t); err != nil {
		return err
	}
	if err := h.baseline(ctx, r, t); err != nil {
		return err
	}
	present, err := h.expected(ctx, t)
	if err != nil {
		return err
	}
	if present && !t.Partial {
		t.confirm()
		t.PreExisting = true
		return h.store(r)
	}
	t.Phase = phaseIntent
	err = h.store(r)
	if err != nil {
		return err
	}
	// Permission and the host's state are read again with only the write left to do.
	err = h.authorize(ctx, r, t)
	if err != nil {
		return err
	}
	if _, err = h.expected(ctx, t); err != nil {
		return err
	}
	// The start limit, the permit and the holds are read last, directly before the write begins.
	if refused := h.startable(t); refused != nil {
		return refused
	}
	t.Activations++
	err = h.store(r)
	if err != nil {
		return err
	}
	return h.activate(ctx, r, t, lock)
}

// startable refuses a write that may no longer begin: its start limit has passed, its permit has expired or a hold
// has landed.
func (h *host) startable(t *transition) error {
	if time.Now().UnixMilli() >= t.Deadline {
		return refuse("the deadline passed before the write")
	}
	if err := errors.Join(t.Permit.check(), h.held()); err != nil {
		return refuse("%s", err)
	}
	return nil
}

// expected refuses a host that is neither where the switch starts nor, for a decided recovery, between both systems.
func (h *host) expected(ctx context.Context, t *transition) (present bool, err error) {
	now, err := h.observe(ctx)
	if err != nil {
		return false, err
	}
	known := []string{t.From, t.To}
	partial := t.Partial && slices.Contains(known, now.Profile) && slices.Contains(known, now.System)
	if !now.at(t.From) && !now.at(t.To) && !partial {
		return false, refuse("%s has the profile %s and runs %s, not %s", h.name, now.Profile, now.System, t.From)
	}
	return now.at(t.To), nil
}

func (h *host) switchSystem(ctx context.Context, t *transition, lock *os.File) {
	// Nothing cancels an activation halfway. It holds the lock itself, so it is noticed if this process dies.
	ctx = context.WithoutCancel(ctx)
	files := []*os.File{lock}
	done := do(ctx, call{argv: join(h.SetProfile, "-p", h.Profile, "--set", t.To), files: files})
	if done.code == 0 {
		done = do(ctx, call{argv: []string{activation(t.To), "switch"}, files: files})
	}
	t.Exit, t.Output = &done.code, brief(done.both())
}

func (h *host) activate(ctx context.Context, r *receipt, t *transition, lock *os.File) error {
	ctx = context.WithoutCancel(ctx)
	h.switchSystem(ctx, t, lock)
	now, err := h.observe(ctx)
	if err != nil {
		return err
	}
	switch {
	case now.at(t.To):
		t.confirm()
	case now.at(t.From):
		t.settle(outcomeFailed, fmt.Sprintf("the activation exited with %d and changed nothing", *t.Exit))
	default:
		t.settle(
			outcomeUncertain,
			fmt.Sprintf("the activation exited with %d: the profile is %s and the running system is %s",
				*t.Exit, now.Profile, now.System),
		)
	}
	return h.store(r)
}

// authorize decides freshly whether a transition may write now.
func (h *host) authorize(ctx context.Context, r *receipt, t *transition) error {
	if time.Now().UnixMilli() >= t.Deadline {
		return refuse("the deadline passed before the write")
	}
	if err := errors.Join(t.Permit.check(), h.held()); err != nil {
		return refuse("%s", err)
	}
	if err := h.settledOthers(r.Operation.ID); err != nil {
		return err
	}
	if _, err := os.Stat(activation(t.To)); err != nil {
		return refuse("the system %s is not on this host: %s", t.To, err)
	}
	if t == r.Restoration {
		return h.compatible(ctx, t)
	}
	if t.Decided {
		return nil
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(t.Deadline))
	defer cancel()
	if err := h.permitted(ctx, r); err != nil {
		return err
	}
	t.After = nil
	for _, after := range r.Operation.After {
		seen, err := h.promoted(ctx, after, r.Operation)
		if err != nil {
			return err
		}
		t.After = append(t.After, seen)
	}
	return h.watched(ctx, r.Operation)
}

// settledOthers keeps one outstanding write per host across Releases, including one that a restart left behind.
func (h *host) settledOthers(id string) error {
	return h.checkOthers(id, false)
}

func (h *host) noJoint() error { return h.checkOthers("", false) }

func (h *host) checkOthers(id string, reserving bool) error {
	names, err := filepath.Glob(h.record(operations, "*"))
	if err != nil {
		return fmt.Errorf("find other operations: %w", err)
	}
	for _, name := range names {
		other := new(receipt)
		if _, err = load(name, other); err != nil {
			return err
		}
		if other.Operation.ID == id {
			continue
		}
		if other.Joint != "" && other.Joint != jointFinished && other.Joint != jointReturned &&
			other.Joint != jointCancelled {
			return refuse("joint operation %s still owns this host", other.Operation.ID)
		}
		if id == "" {
			continue
		}
		t := other.active()
		if reserving && t.Phase != phaseSettled {
			return refuse("operation %s has not settled", other.Operation.ID)
		}
		if t.Outcome == outcomeUncertain || t.Phase == phaseIntent || t.Phase == phaseActivated {
			return refuse("the operation %s on %s is not settled. Recover it first", other.Operation.ID, h.name)
		}
	}
	return nil
}

func (h *host) permitted(ctx context.Context, r *receipt) error {
	if len(h.Authority) == 0 {
		return refuse("host %s has no authority command, so nothing can permit a switch", h.name)
	}
	// The answer has to cover exactly this operation, so the authority gets all of it.
	data, err := json.Marshal(r.Operation)
	if err != nil {
		return fmt.Errorf("encode the operation: %w", err)
	}
	got := do(ctx, call{argv: h.Authority, stdin: data})
	if got.code != 0 {
		return refuse("the authority answered with exit %d: %s", got.code, brief(got.both()))
	}
	return nil
}

func (h *host) compatible(ctx context.Context, t *transition) error {
	schema, err := words(ctx, h.Storage)
	if err != nil {
		return refuse("the store's schema is unknown: %s", err)
	}
	if !slices.Contains(t.Storage, schema) {
		return refuse("the store has %s, and the earlier system opens %s", schema, strings.Join(t.Storage, ", "))
	}
	return nil
}

// promoted reads another host's receipt and its processes as they are now.
func (h *host) promoted(ctx context.Context, after reference, o operation) (evidence, error) {
	var none evidence
	var got receipt
	if err := h.ask(ctx, after.Host, &got, "status", after.Operation); err != nil {
		return none, refuse("the operation %s has no evidence: %s", after.Operation, err)
	}
	switch {
	case got.Outcome != outcomeHealthy:
		return none, refuse("the operation %s on %s is %s: %s", after.Operation, after.Host, got.Outcome, got.Reason)
	case got.Operation.Rollout != o.Rollout:
		return none, refuse("the operation %s on %s belongs to the rollout %s, not %s", after.Operation, after.Host,
			got.Operation.Rollout, o.Rollout)
	case got.Operation.Package != o.Package:
		return none, refuse(
			"the operation %s on %s was for %s",
			after.Operation,
			after.Host,
			got.Operation.Package.Path,
		)
	case got.Now == nil || !got.Now.Healthy || !got.Now.at(got.Operation.Desired):
		return none, refuse("%s no longer runs what the operation %s established", after.Host, after.Operation)
	default:
		return evidence{after, got.Outcome, got.active().Settled, time.Now().UnixMilli()}, nil
	}
}
