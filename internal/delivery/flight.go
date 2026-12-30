package delivery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/transport"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// Each physical run on the fleet has a private directory on the controller, named by its execution. The Design, the
// ledger and the host can each be ahead of the others after a crash, and these records reconcile them.
const (
	// orderFile is what was asked for, with its inputs pinned. It is written before the ledger hears of the run.
	orderFile = "order"
	packFile  = "pack"
	// flightFile is where the run went. It is written before the host is contacted.
	flightFile = "flight"

	cancelFile  = "cancel"
	receiptFile = "receipt"
	outputsDir  = "outputs"
	// outputsPrefix begins the name of a directory whose outputs are still being received.
	outputsPrefix = ".outputs-"

	// outputLimit bounds the declared outputs of one run together.
	outputLimit = 1 << 30
	retryAfter  = 2 * time.Second
	retryAtMost = time.Minute
)

// order is one physical run, independent of the Design that asked for it. Others can wait for it after that request
// is cancelled.
type order struct {
	Actor       string                `json:"actor,omitempty"`
	Agreement   int64                 `json:"agreement,omitempty"`
	StartBy     int64                 `json:"startBy,omitempty"`
	Schedule    *v1.Schedule          `json:"schedule"`
	Origin      string                `json:"origin"`
	Remote      bool                  `json:"remote"`
	Design      string                `json:"design"`
	Attempt     string                `json:"attempt"`
	Repository  string                `json:"repository"`
	Environment string                `json:"environment"`
	Argv        []string              `json:"argv"`
	Source      transport.Source      `json:"source"`
	Outputs     []string              `json:"outputs"`
	Request     fleet.Request         `json:"request"`
	Activation  transport.Environment `json:"activation"`
	// Closure is the dependency closure the host must realize. Only shared work names one.
	Closure string `json:"closure"`
	// Prior counts the starts that the request already answers for, and what they cost.
	Prior     int64 `json:"prior"`
	PriorCost int64 `json:"priorCost"`
	// Unconfirmed names earlier runs whose worker may still acknowledge a start.
	// Their charges are excluded from Prior and PriorCost.
	Unconfirmed []string `json:"unconfirmed,omitempty"`
	// Round counts how often the request was asked for again, whoever answered for the runs.
	Round      int64 `json:"round"`
	Repeatable bool  `json:"repeatable"`
}

type flight struct {
	Reservation fleet.Reservation `json:"reservation"`
	Target      transport.Target  `json:"target"`
	// Bearer is the consumer that answers for the start and its cost. It is settled when the ledger grants the start.
	Bearer string `json:"bearer"`
	// Launch is the worker's own identity for the start. A run without one never began.
	Launch string `json:"launch"`
	// Note says what holds up a run whose host does not answer.
	Note string `json:"note"`

	Receipt *fleet.Receipt `json:"receipt"`
	// Before is how busy the host had been when a quiet run was about to start.
	Before *seenSample `json:"before"`
	// Closed says that the ledger has settled the run, so its cost is final. Cleaned says that its host has confirmed that
	// nothing is left of it. A host that was lost is closed first, and cleaned if it ever answers again.
	Closed  bool `json:"closed"`
	Cleaned bool `json:"cleaned"`
}

func (o *order) consumer() string { return o.Design + "/" + o.Attempt + "/" + o.Request.ID }

func (c *Controller) flightDir(execution string) string {
	return filepath.Join(c.root, "commands", execution)
}

func readRecord[T any](dir, name string) (*T, error) {
	value := new(T)
	if err := readPrivate(filepath.Join(dir, name), value); err != nil {
		return nil, err
	}
	return value, nil
}

type flightDriver struct {
	ticket fleet.Ticket
	poke   chan struct{}
}

// fly starts or resumes the driver of one live reservation, unless it already runs.
func (c *Controller) fly(ctx context.Context, r fleet.Reservation) {
	id := r.Request.ID
	poke := make(chan struct{}, 1)
	driver := flightDriver{ticket: r.Ticket, poke: poke}
	if current, busy := c.flights.LoadOrStore(id, driver); busy {
		// A replacement ticket may be ready on a different host even
		// while the old driver waits for transfer capacity.
		if active, ok := current.(flightDriver); ok && active.ticket != r.Ticket {
			c.nudge(id)
		}
		return
	}
	c.wg.Go(func() {
		defer c.wakeFleet()
		defer c.flights.Delete(id)
		delay := retryAfter
		for {
			err := c.drive(ctx, r, poke)
			if err == nil || ctx.Err() != nil {
				return
			}
			c.log.WarnContext(ctx, "placed run is held up", "execution", id, "host", r.Host, "error", err)
			c.note(ctx, r, err.Error())
			if !c.pause(ctx, poke, delay) {
				return
			}
			delay = min(delay+delay, retryAtMost)

			// Another round may have moved or ended the reservation meanwhile.
			snap, readErr := c.ledger.Active(ctx)
			if readErr != nil {
				continue
			}
			live := liveReservation(snap, id)
			if live == nil {
				return
			}
			r = *live
			c.flights.Store(id, flightDriver{ticket: r.Ticket, poke: poke})
		}
	})
}

func liveReservation(snap fleet.Snapshot, id string) *fleet.Reservation {
	for i, r := range snap.Live {
		if r.Request.ID == id {
			return &snap.Live[i]
		}
	}
	return nil
}

// nudge has a running driver look at its records again.
func (c *Controller) nudge(execution string) {
	if poke, ok := c.flights.Load(execution); ok {
		if driver, valid := poke.(flightDriver); valid {
			select {
			case driver.poke <- struct{}{}:
			default:
			}
		}
	}
}

func (c *Controller) pause(ctx context.Context, poke <-chan struct{}, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-poke:
	case <-c.intervals.After(d):
	}
	return true
}

// note shows a held-up run's reason in its Design without changing its state.
func (c *Controller) note(ctx context.Context, r fleet.Reservation, why string) {
	dir := c.flightDir(r.Request.ID)
	f, err := readRecord[flight](dir, flightFile)
	why = capture.Sanitize(why).Text
	if err != nil || f.Reservation.Ticket != r.Ticket || f.Note == why {
		return
	}
	f.Note = why
	if err = persist(filepath.Join(dir, flightFile), f); err != nil {
		c.log.WarnContext(ctx, "keep the note of a placed run", "execution", r.Request.ID, "error", err)
	}
	c.wakeConsumers(r.Request)
}

// drive takes one reservation from admission to verified cleanup. It can be repeated from any point.
func (c *Controller) drive(ctx context.Context, r fleet.Reservation, poke <-chan struct{}) error {
	dir := c.flightDir(r.Request.ID)
	o, err := readRecord[order](dir, orderFile)
	if err != nil {
		return err
	}
	f, err := readRecord[flight](dir, flightFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var release func()
	if needsPackBeforeGrant(dir, f, r) {
		release, err = beginPackWrite(ctx, r.Host, o.Source.Size, poke)
		if err != nil || release == nil {
			return err
		}
		defer release()
	}
	f, err = c.resumeFlight(ctx, dir, o, f, r)
	if err != nil || f == nil {
		return err
	}
	if f.Reservation.Phase == fleet.Cleaning && exists(dir, receiptFile) {
		return c.vacate(ctx, dir, o, f)
	}
	result, err := c.watchScheduled(ctx, dir, o, f, poke, release)
	if err != nil || result == nil {
		return err
	}
	return c.land(ctx, dir, o, f, result)
}

// Reserve before starting the worker clock. Either record can show a grant
// on retry. Then stageRemote checks the spool first and transferSnapshot
// takes capacity only if the node still needs the pack.
func needsPackBeforeGrant(dir string, f *flight, r fleet.Reservation) bool {
	if r.Phase != fleet.Reserved || f != nil && f.Reservation.Ticket == r.Ticket && !f.Reservation.LaunchedAt.IsZero() {
		return false
	}
	return !exists(dir, "staged") && !dispatched(dir) && !exists(dir, cancelFile)
}

func (c *Controller) resumeFlight(
	ctx context.Context, dir string, o *order, f *flight, r fleet.Reservation,
) (*flight, error) {
	switch {
	case r.Phase == fleet.Reserved:
		return c.launchFlight(ctx, dir, o, f, r)
	case f == nil || f.Reservation.Ticket != r.Ticket:
		return nil, errors.New("the record of where this run went is missing; interrupt the host once its work is gone")
	case f.Reservation.LaunchedAt.IsZero():
		return f, c.begin(dir, f, r)
	}
	return f, nil
}

// launchFlight records the exact job, then asks the ledger for the right to start it. It returns nil when the ledger
// took the reservation back.
func (c *Controller) launchFlight(
	ctx context.Context, dir string, o *order, f *flight, r fleet.Reservation,
) (*flight, error) {
	member, err := c.member(ctx, r.Host)
	if err != nil {
		return nil, err
	}
	contact, cancel := context.WithTimeout(ctx, contactLimit)
	defer cancel()
	id, err := c.sample(contact, r.Host, identityOnly)
	if err != nil {
		return nil, fmt.Errorf("identify %s: %w", r.Host, err)
	}
	if id.Root != member.Target.Root {
		return nil, fmt.Errorf("%w: %s was rebuilt; enroll it again", transport.ErrTarget, r.Host)
	}
	if f == nil || f.Reservation.Ticket != r.Ticket {
		target := member.Target
		target.Boot = id.Boot
		if f, err = c.prepareFlight(contact, dir, o, r, target); f == nil || err != nil {
			return nil, err
		}
	}
	return c.grantFlight(ctx, dir, o, f, id.Boot)
}

// grantFlight chooses a live consumer under the same lock as detach. Persist
// that choice before the grant so recovery never assigns an existing charge
// to whoever happens to be waiting later.
func (c *Controller) grantFlight(ctx context.Context, dir string, o *order, f *flight, boot string) (*flight, error) {
	c.placing.accounts.Lock()
	defer c.placing.accounts.Unlock()
	r := f.Reservation
	bearer, err := c.launchBearer(ctx, o)
	if err != nil {
		return nil, err
	}
	if bearer == "" {
		_, err = c.withdrawRun(ctx, r.Request.ID)
		c.wakeConsumers(r.Request)
		return nil, err
	}
	budget, err := c.bearerBudget(ctx, bearer, r.Request, o.Request.Budget)
	if err != nil {
		return nil, err
	}
	if f.Bearer != bearer {
		// A lost grant reply can leave the driver retrying a stale reservation.
		current, ok, failure := c.ledger.Lookup(ctx, r.Request.ID)
		if failure != nil {
			return nil, fmt.Errorf("read fleet: %w", failure)
		}
		if !ok || current.Ticket != r.Ticket || current.Phase == fleet.Released || current.Phase == fleet.Interrupted {
			return nil, nil //nolint:nilnil // no longer admitted
		}
		if current.Phase != fleet.Reserved {
			return f, c.track(dir, f, current)
		}
		f.Bearer = bearer
		if saveErr := persist(filepath.Join(dir, flightFile), f); saveErr != nil {
			return nil, saveErr
		}
	}
	grant, err := c.ledger.LaunchFor(ctx, r.Ticket, boot, budget)
	if errors.As(err, new(*fleet.IneligibleError)) || errors.Is(err, fleet.ErrFenced) {
		return nil, nil //nolint:nilnil // the ledger queued it again or withdrew it
	}
	if err != nil {
		return nil, fmt.Errorf("launch: %w", err)
	}
	return f, c.track(dir, f, grant.Reservation)
}

func (c *Controller) launchBearer(ctx context.Context, o *order) (string, error) {
	consumers := []string{o.consumer()}
	if exists(c.flightDir(o.Request.ID), sharedFile) {
		consumers = c.subscribers(o.Request.ID)
	}
	for _, consumer := range consumers {
		wanted, err := c.liveDemand(ctx, "", []string{consumer})
		if err != nil {
			return "", err
		}
		if wanted {
			return consumer, nil
		}
	}
	return "", nil
}

// queueRun refreshes only the producer's budget. A subscriber can take
// over at launch, including when the run was requeued under its own budget.
func (c *Controller) bearerBudget(
	ctx context.Context,
	bearer string,
	q fleet.Request,
	producer string,
) (string, error) {
	design, _, _ := strings.Cut(bearer, "/")
	budget := budgetOf(policyKey(q), design)
	if q.Budget == budget && budget == producer && design == q.Design {
		return budget, nil
	}
	policy, err := c.policyOf(policyKey(q))
	if err != nil {
		return "", err
	}
	if err = c.ledger.SetBudget(ctx, budget, policy.GetBudgetMicros()); err != nil {
		return "", fmt.Errorf("refresh bearer budget: %w", err)
	}
	return budget, nil
}

// begin recovers a grant whose flight record still shows the reservation.
func (c *Controller) begin(dir string, f *flight, r fleet.Reservation) error {
	c.placing.accounts.Lock()
	defer c.placing.accounts.Unlock()
	return c.track(dir, f, r)
}

// bears reports whether a request answers for a start. A failed preparation keeps the execution under another ID.
func (f *flight) bears(a *v1.CommandAttempt) bool {
	return strings.HasSuffix(f.Bearer, "/"+a.Execution)
}

// prepareFlight records what is to be sent, and how a quiet host looked just before. contact bounds what it asks the
// host. It returns nil when the order cannot be built and has ended.
func (c *Controller) prepareFlight(
	contact context.Context, dir string, o *order, r fleet.Reservation, target transport.Target,
) (*flight, error) {
	f := &flight{Reservation: r, Target: target, Bearer: o.consumer()}
	if waiting := c.subscribers(r.Request.ID); len(waiting) > 0 {
		f.Bearer = waiting[0]
	}
	if r.Request.Quiet {
		// The ledger judges this look too, and takes the reservation back if the host is no longer quiet.
		if err := c.observeHost(contact, r.Host); err != nil {
			return nil, err
		}
		f.Before = c.lastSample(r.Host)
	}
	return f, persist(filepath.Join(dir, flightFile), f)
}

// track keeps the ledger's latest account with the flight and shows it in every Design that it concerns.
func (c *Controller) track(dir string, f *flight, r fleet.Reservation) error {
	f.Reservation, f.Note = r, ""
	if err := persist(filepath.Join(dir, flightFile), f); err != nil {
		return err
	}
	c.wakeConsumers(r.Request)
	if f.Bearer != "" {
		c.wakeSharers([]string{f.Bearer})
	}
	if exists(dir, sharedFile) && exists(dir, receiptFile) {
		if store := c.results(); store != nil {
			c.wakeSharers(store.WaitingConsumers(r.Request.ID))
		} else {
			c.wakeSharers(c.claimants(r.Request.ID))
		}
	}
	return nil
}

func (c *Controller) member(ctx context.Context, name string) (enrolled, error) {
	r, _, err := c.roster(ctx)
	if err != nil {
		return enrolled{}, err
	}
	h, ok := r.Hosts[name]
	if !ok {
		return enrolled{}, fmt.Errorf("%w: host %s", fleet.ErrUnknown, name)
	}
	return h, nil
}

func (c *Controller) approvedProfile(version string) (*profile, error) {
	p, err := readRecord[profile](filepath.Join(c.root, "profiles"), version)
	if err != nil || p.Public.GetVersion() != version || !p.matchesSource(c.host, true) {
		return nil, errors.New("restore approved binding " + version + " or explicitly rebind")
	}
	return p, nil
}

// activation maps an approved profile to what the host must verify before it runs anything of the source.
func (p *profile) activation() transport.Environment {
	recipe := p.Public.GetRecipe()
	e := transport.Environment{Activate: recipe.GetActivate(), Shell: recipe.GetShell(), Inputs: p.Trusted}
	for _, dep := range recipe.GetDependencies() {
		e.Prepare = append(e.Prepare, transport.Preparation{Argv: dep.Prepare, Outputs: dep.Outputs})
	}
	return e
}

func (c *Controller) writeReceipt(dir string, r *receipt) error {
	if exists(dir, receiptFile) {
		return nil
	}
	return persist(filepath.Join(dir, receiptFile), r)
}

// land settles a run whose worker has ended. The host keeps its records and outputs until everything here is durable.
func (c *Controller) land(ctx context.Context, dir string, o *order, f *flight, out *receipt) error {
	c.placing.Lock()
	c.placing.watch.finish(f.Target.Host, f.Reservation.Ticket.Fence, time.Duration(out.CPU))
	c.placing.Unlock()
	if f.Receipt == nil {
		if err := c.finishAccount(ctx, dir, o, f, out); err != nil {
			return err
		}
	}
	r, err := c.ledger.Finish(ctx, *f.Receipt)
	if errors.Is(err, fleet.ErrFenced) {
		// The owner already declared this run lost, and its request has moved on.
		return nil
	}
	if err != nil {
		return fmt.Errorf("record receipt: %w", err)
	}
	f.Reservation = r
	if failure := c.keepEvidence(ctx, dir, o, f, out); failure != nil {
		return failure
	}
	if failure := c.track(dir, f, r); failure != nil {
		return failure
	}
	return c.vacate(ctx, dir, o, f)
}

func (c *Controller) finishAccount(ctx context.Context, dir string, o *order, f *flight, out *receipt) error {
	f.Receipt = c.account(f, out)
	if exists(dir, "staged") {
		f.Receipt.TransferBytes = o.Source.Size
	}
	if f.Reservation.Request.Quiet {
		// A new boot cannot sample the old run. Record that gap with the
		// receipt before Finish so a retry uses the same evidence.
		err := c.observeHost(ctx, f.Target.Host)
		if errors.Is(err, errPreviousBoot) {
			f.Receipt.FinalSampleLost = true
		} else if err != nil {
			return err
		}
	}
	return persist(filepath.Join(dir, flightFile), f)
}

func (c *Controller) lastSample(host string) *seenSample {
	c.placing.Lock()
	defer c.placing.Unlock()
	if s, ok := c.placing.watch.samples[host]; ok {
		return &s
	}
	return nil
}

// keepEvidence makes the outcome durable here. The receipt comes last, because consumers read it first.
func (c *Controller) keepEvidence(ctx context.Context, dir string, o *order, f *flight, out *receipt) error {
	if exists(dir, receiptFile) {
		return nil
	}
	out.Execution = o.Request.ID
	out.Result.Host = f.Target.Host
	if noise := interference(f.Reservation.Interference); noise != "" {
		out.Limit += " " + noise + "."
	}
	if out.Ended == 0 {
		out.Ended = c.now().UnixMilli()
	}
	if out.Closure != "" {
		if err := c.learnClosure(ctx, f, o, out); err != nil {
			return err
		}
		if o.Closure != "" && out.Closure != o.Closure && out.Prepared == 0 {
			out.Replace = replaceNever
		}
	}
	if err := c.receiveOutputs(ctx, dir, o, f, out); err != nil {
		return err
	}
	if err := c.shareResult(ctx, dir, o, f, out); err != nil {
		return err
	}
	return c.writeReceipt(dir, out)
}

// vacate frees the capacity once the host confirms that nothing of the run is left.
func (c *Controller) vacate(ctx context.Context, dir string, o *order, f *flight) error {
	if err := c.cleanupScheduled(ctx, f, false); err != nil {
		return fmt.Errorf("clean up on %s: %w", f.Target.Host, err)
	}
	f.Cleaned = true
	if err := persist(filepath.Join(dir, flightFile), f); err != nil {
		return err
	}
	r, err := c.ledger.Release(ctx, f.Receipt.Ticket)
	if err != nil {
		return fmt.Errorf("release capacity: %w", err)
	}
	return c.closeFlight(dir, o, f, r)
}

// closeFlight removes what only the run needed and records its final account. A host that has not confirmed its cleanup
// still owes it.
func (c *Controller) closeFlight(dir string, o *order, f *flight, r fleet.Reservation) error {
	if err := dropInputs(dir, o); err != nil {
		return err
	}
	f.Closed = true
	owed := !f.Cleaned && f.Target.Host != ""
	if owed {
		if err := mark(dir, owedFile); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	if err := c.track(dir, f, r); err != nil {
		return err
	}
	if owed {
		c.owe(f)
	}
	return nil
}

// dropInputs removes inputs that were sent. A commit can be packed again. Edits exist nowhere else once the actor's
// workspace moves on.
func dropInputs(dir string, o *order) error {
	if len(o.Source.Edits) > 0 || o.Remote {
		return nil
	}
	return drop(dir, packFile)
}

func drop(dir, name string) error {
	if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove a request's file: %w", err)
	}
	return nil
}

func (c *Controller) account(f *flight, r *receipt) *fleet.Receipt {
	out := &fleet.Receipt{
		Ticket:  f.Reservation.Ticket,
		Boot:    f.Reservation.Boot,
		At:      c.now().UTC(),
		Outcome: fleet.OutcomeUnknown,
	}
	if r.Ended > 0 {
		out.At = time.UnixMilli(r.Ended).UTC()
	}
	if r.Acknowledged > 0 {
		out.CPUTime = time.Duration(r.CPU)
		prepared := r.Prepared
		if prepared == 0 {
			prepared = r.Ended
		}
		out.Setup = time.Duration(max(0, prepared-r.Acknowledged)) * time.Millisecond
		out.Runtime = time.Duration(max(0, r.Ended-prepared)) * time.Millisecond
	}
	switch {
	case exists(c.flightDir(f.Reservation.Request.ID), cancelFile):
		out.Outcome = fleet.OutcomeStopped
	case r.Result.ExitCode == 0:
		out.Outcome = fleet.OutcomeSucceeded
	case r.Result.ExitCode > 0 || r.Missing != "":
		out.Outcome = fleet.OutcomeFailed
	}
	return out
}

func interference(i *fleet.Interference) string {
	switch {
	case i == nil:
		return ""
	case i.Count > 0:
		text := fmt.Sprintf(
			"Other work used up to %.1f CPUs and %d MiB during this quiet run",
			float64(i.Worst.MilliCPU)/milliPerCPU, i.Worst.Memory/mebibyte,
		)
		if i.Detail != "" {
			text += ", most of it " + i.Detail
		}
		return text
	}
	if i.Detail != "" {
		return i.Detail
	}
	return fmt.Sprintf("Nobody observed the host for %s of this quiet run", i.Unobserved.Round(time.Second))
}
