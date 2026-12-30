package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/clock"
	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/rollout"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/holder"
)

const (
	// notStarted is the Limit of a command whose permit ended first. Its host
	// decided that under the command's own lease, so it is certain.
	notStarted = "The permit ended before the command started."
	// The file that says who judges a result, and the two who can.
	decisionFile = "decided"
	recoveryFile = "recovery"
	byController = "controller"
	byHost       = "host"
	byOwner      = "owner"
	// restoreWithin is how soon a restoration has to begin once its host found
	// that it is needed and safe.
	restoreWithin = time.Minute
)

// controllerJudged is set on the host once the controller has taken the judgement
// of a command, even when the host decided first. The decision file keeps the
// first answer, so the owner needs this to see that the controller has judged.
const controllerJudged = "judged-by-controller"

// errLate ends a command whose permit ended while its host prepared it.
var errLate = errors.New("the permit ended")

// judgeOnHost records on the host that the controller judges the result. It is
// the controller's own judgement whoever decided first.
func judgeOnHost(dir string) error {
	if _, err := decided(dir, byController); err != nil {
		return err
	}
	return markOnce(dir, controllerJudged)
}

// late reports whether the permit of a guarded command has ended.
func (j *job) late(clk clock.Clock) bool {
	by := j.Attempt.GetGuard().GetStartBy()
	return by != 0 && clk.Now().UnixMilli() >= by
}

// decided settles, once and for all, who judges the result of a command. It
// returns the first to ask. The link makes the file and its content appear
// together, so neither side can see an undecided one.
func decided(dir, who string) (string, error) {
	path := filepath.Join(dir, decisionFile)
	f, err := os.CreateTemp(dir, ".deciding-*")
	if err != nil {
		return "", fmt.Errorf("decide who judges: %w", err)
	}
	tmp := filepath.Clean(f.Name())
	_, err = f.WriteString(who)
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = os.Link(tmp, path)
	}
	if removeErr := os.Remove(tmp); removeErr != nil {
		return "", fmt.Errorf("decide who judges: %w", errors.Join(err, removeErr))
	}
	if errors.Is(err, os.ErrExist) {
		held, readErr := os.ReadFile(filepath.Clean(path))
		if readErr != nil {
			return "", fmt.Errorf("read who judges: %w", readErr)
		}
		return string(held), nil
	}
	if err != nil {
		return "", fmt.Errorf("decide who judges: %w", err)
	}
	return who, syncDirectory(dir)
}

func loadWorkerReceipt(dir, execution string, r *receipt) bool {
	return readPrivate(filepath.Join(dir, receiptFile), r) == nil && r.Execution == execution &&
		validWorkerReceipt(dir, r)
}

// watched returns the receipt of an ended command, with whatever its host did
// about the result since. While the host acts, there is no answer yet.
func watched(dir, execution string, live bool) (*receipt, error) {
	r := receipt{Result: capture.Result{ExitCode: capture.NoExit}}
	if !loadWorkerReceipt(dir, execution, &r) {
		return lostReceipt("Unverifiable receipt. Inspect original execution."), nil
	}
	who, err := os.ReadFile(filepath.Clean(filepath.Join(dir, decisionFile)))
	if errors.Is(err, os.ErrNotExist) || err == nil && string(who) == byController {
		return &r, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read who judges: %w", err)
	}
	// A prior host verdict may still exist while an owner holds the lease to restore.
	if live {
		return nil, errAwait
	}
	done := new(v1.HostRecovery)
	if readPrivate(filepath.Join(dir, recoveryFile), done) != nil {
		done = &v1.HostRecovery{
			Outcome: string(rollout.Unknown), Detail: "the host ended while it acted. Inspect the resources.",
		}
	}
	if r.Manifest == nil {
		r.Manifest = &v1.InputManifest{}
	}
	r.Manifest.Recovery = done
	return &r, nil
}

// supervise waits for the controller to judge the result of the command. If
// it does not in time, the host does, from this record alone.
func (j *job) supervise(clk clock.Clock, dir string) error {
	guard := j.Attempt.GetGuard()
	if guard.GetRecoverAt() == 0 {
		return nil
	}
	tick := time.NewTicker(refresh)
	defer tick.Stop()
	for clk.Now().Before(time.UnixMilli(guard.RecoverAt)) {
		if exists(dir, decisionFile) {
			return nil
		}
		<-tick.C
	}
	who, err := decided(dir, byHost)
	if err != nil || who != byHost {
		return err
	}
	return j.settle(clk, dir, func(t *rollout.Transition) (rollout.Outcome, string) { return j.recover(clk, dir, t) })
}

func (j *job) settle(clk clock.Clock, dir string, act func(*rollout.Transition) (rollout.Outcome, string)) error {
	t := new(rollout.Transition)
	done := &v1.HostRecovery{Outcome: string(rollout.Unknown)}
	if err := json.Unmarshal(j.Attempt.GetGuard().GetTransition(), t); err != nil || t.Recovery == nil {
		done.Detail = "the recovery plan cannot be read"
	} else {
		outcome, detail := act(t)
		done.Outcome, done.Detail = string(outcome), capture.Summary(detail)
	}
	done.UnixMillis = clk.Now().UnixMilli()
	return persist(filepath.Join(dir, recoveryFile), done)
}

// recover judges the result where nobody else can. It restores only what it saw
// fail, and only under the permit that came with the command. A check without a
// result shows no failure.
func (j *job) recover(clk clock.Clock, dir string, t *rollout.Transition) (rollout.Outcome, string) {
	outcome, why := j.ask(clk, t, t.Recovery.Health)
	if outcome == rollout.Healthy {
		return rollout.Healthy, "the health check passed without the controller"
	}
	why = "health check " + t.Recovery.Health.Name + " " + why
	guard := j.Attempt.Guard
	switch {
	case outcome != rollout.Failed:
		return rollout.Unknown, why + ". Nothing was restored: no failure was seen. Somebody has to intervene."
	case t.Recovery.Restore == nil || !guard.Restore:
		return rollout.Unknown, why + ". Nothing was restored: " + guard.Unattended + ". Somebody has to intervene."
	case guard.RestoreUntil != 0 && clk.Now().UnixMilli() >= guard.RestoreUntil:
		return rollout.Unknown, why + ". Nothing was restored: the permit to restore has ended. Somebody has to intervene."
	}
	outcome, restored := j.restore(clk, dir, t)
	return outcome, why + ". " + restored
}

// restore puts the earlier state back, if the failed one is still there and
// the earlier one still works with what is stored.
func (j *job) restore(clk clock.Clock, dir string, t *rollout.Transition) (rollout.Outcome, string) {
	// What the plan does not take back, such as a published version, stays.
	changes := t.Restoration()
	if found := j.differ(clk, t, changes, func(c rollout.Change) string { return c.Desired }); found != "" {
		return rollout.Unknown, "Nothing was restored: " + found
	}
	if outcome, why := j.ask(clk, t, *t.Recovery.Compatible); outcome != rollout.Healthy {
		return rollout.Unknown, "Nothing was restored: compatibility check " + t.Recovery.Compatible.Name + " " + why
	}
	back := *t
	back.Changes = slices.Clone(changes)
	for n := range back.Changes {
		c := &back.Changes[n]
		c.Expect, c.Desired = c.Desired, c.Expect
	}
	// Leave a durable warning across a crash, even when the original apply was synchronous.
	pending := &v1.HostRecovery{
		Outcome: string(
			rollout.RestorationPending,
		),
		Detail:     "settle the restoration supervisor before relying on resource identities",
		UnixMillis: clk.Now().UnixMilli(),
	}
	if err := persist(filepath.Join(dir, recoveryFile), pending); err != nil {
		return rollout.Unknown, "Nothing was restored: could not record restoration intent: " + err.Error()
	}
	ran := j.again(clk, &back, *t.Recovery.Restore)
	if strings.HasPrefix(ran.Limit, notStarted) {
		return rollout.Unknown, "Nothing was restored: the time to start had passed after the checks. Somebody has to intervene."
	}
	if ran.Result.ExitCode == rollout.Unsettled || ran.Result.ExitCode == capture.NoExit {
		return rollout.RestorationPending, pending.Detail
	}
	if found := j.differ(clk, t, changes, func(c rollout.Change) string { return c.Expect }); found != "" {
		return rollout.Failed, fmt.Sprintf("The restoration exited with %d: %s", ran.Result.ExitCode, found)
	}
	return rollout.NotApplied, "The earlier state was restored. " + j.restored(clk, t)
}

// restored says how the earlier state does. The plan has one health check, which
// looks for the new version. If it runs and finds something else, that is what
// was restored, and no failure.
func (j *job) restored(clk clock.Clock, t *rollout.Transition) string {
	p := t.Recovery.Health
	r := j.again(clk, t, p.Call)
	outcome, why := rollout.Judge(p.Expect, r.Result, r.unseen())
	if outcome == rollout.Failed && r.Result.ExitCode == 0 {
		return "Health check " + p.Name + " exited with 0 and reported: " + capture.Summary(r.Result.Text)
	}
	return "Its health is " + string(outcome) + " " + why
}

// differ reads resources afresh and names the first that is not as wanted.
func (j *job) differ(
	clk clock.Clock,
	t *rollout.Transition,
	changes []rollout.Change,
	want func(rollout.Change) string,
) string {
	for _, c := range changes {
		r := j.again(clk, t, c.Read.Call)
		held, why := c.Read.Identity(r.Result, r.unseen())
		switch {
		case held == "":
			return c.Key() + " could not be read: " + why
		case held != want(c):
			return fmt.Sprintf("%s holds %q, not %q", c.Key(), held, want(c))
		}
	}
	return ""
}

func (j *job) ask(clk clock.Clock, t *rollout.Transition, p rollout.Probe) (rollout.Outcome, string) {
	r := j.again(clk, t, p.Call)
	return rollout.Judge(p.Expect, r.Result, r.unseen())
}

// unseen explains a missing exit.
func (r *receipt) unseen() error {
	if r.Result.ExitCode != capture.NoExit {
		return nil
	}
	return errors.New(r.Limit)
}

// recoveryDir names the checkout of the next command of a recovery. A name that
// an earlier process left behind is skipped, so that a dirty leftover cannot
// block the owner's retry.
func (j *job) recoveryDir() string {
	for {
		j.runs++
		dir := j.Dir + "-recovery-" + strconv.Itoa(j.runs)
		if !exists(filepath.Dir(dir), filepath.Base(dir)) {
			return dir
		}
	}
}

// restoreBy is the last moment at which a restoring write may begin. The plan's
// start window applies when it is longer than a minute, since preparing the
// environment is what that window is for. The owner's permit can end it sooner.
func restoreBy(now time.Time, t *rollout.Transition, until time.Time) time.Time {
	within := restoreWithin
	if t != nil {
		within = max(within, time.Duration(t.StartSeconds)*time.Second)
	}
	by := now.Add(within)
	if !until.IsZero() && until.Before(by) {
		by = until
	}
	return by
}

// again runs one more command of the plan in its own checkout of the approved
// files, with the approved environment of the first.
func (j *job) again(clk clock.Clock, t *rollout.Transition, call rollout.Call) *receipt {
	next := *j
	next.Attempt = proto.CloneOf(j.Attempt)
	next.Dir = j.recoveryDir()
	// These calls have a limit of their own. That of the first command has passed.
	by := restoreBy(clk.Now(), t, moment(j.Attempt.Guard.RestoreUntil))
	// Only a write has to begin in time. A look is of use later too.
	next.Attempt.Guard.StartBy = 0
	if len(call.Binding.Writes) > 0 {
		next.Attempt.Guard.StartBy = millis(by)
	}
	next.Argv = operationArgv(t, j.Attempt.Guard.Operation, "", call, by)
	ctx, cancel := clock.WithTimeout(context.Background(), clk, time.Duration(t.DeadlineSeconds)*time.Second)
	defer cancel()
	r := next.execute(ctx, clk)
	// A checkout that stays behind is no reason to doubt what the command said.
	if err := workspace.Remove(context.WithoutCancel(ctx), j.Repo, next.Dir); err != nil {
		r.Limit += " Its checkout was kept."
	}
	return r
}

// operationArgv gives a command its operation, the incident that its stop would
// be, the state it must enforce and the moment, in Unix seconds, from which it may no longer begin to write. The
// project's own adapter turns these into whatever its tools read.
func operationArgv(t *rollout.Transition, operation, incident string, call rollout.Call, by time.Time) []string {
	type expectation struct {
		Kind    string `json:"kind"`
		ID      string `json:"id"`
		Expect  string `json:"expect"`
		Desired string `json:"desired"`
	}
	changes := make([]expectation, 0, len(t.Changes))
	for _, c := range t.Changes {
		changes = append(changes, expectation{c.Kind, c.ID, c.Expect, c.Desired})
	}
	data, err := json.Marshal(changes)
	if err != nil {
		data = []byte("[]")
	}
	return slices.Concat([]string{
		"env",
		"VADA_OPERATION=" + operation,
		"VADA_INCIDENT=" + incident,
		"VADA_SUBJECT=" + t.Subject,
		"VADA_CHANGES=" + string(data),
		"VADA_START_BY=" + strconv.FormatInt(by.Unix(), 10),
	}, call.Argv())
}

// HostReport is what the host of a guarded command knows without a controller.
type HostReport struct {
	Execution string `json:"execution"`
	Operation string `json:"operation"`
	// Transition is there when the plan has a recovery.
	Transition *rollout.Transition `json:"transition,omitempty"`
	// Ended is false while the command runs or when its end cannot be known.
	Ended    bool   `json:"ended"`
	ExitCode int32  `json:"exitCode"`
	Output   string `json:"output,omitempty"`
	Detail   string `json:"detail,omitempty"`
	// RecoverAt is when the host judges for itself, in Unix milliseconds.
	RecoverAt  int64  `json:"recoverAt,omitempty"`
	Unattended string `json:"unattended,omitempty"`
	// Recovery is what the host or the owner did about the result.
	Recovery *v1.HostRecovery `json:"recovery,omitempty"`
}

// Recover shows, on the host of a guarded command, what is known of it while
// no controller answers. With restore, the owner has the earlier state put
// back now, under the same conditions as an unattended restoration except for
// its permit, which the owner gives by asking.
func Recover(stateDir, execution string, clk clock.Clock, restore bool) (*HostReport, error) {
	dir := ""
	for _, root := range []string{"delivery", filepath.Join("delivery", "incoming", "delivery")} {
		at := filepath.Join(stateDir, root, "commands", execution)
		if execution != "" && filepath.IsLocal(execution) && exists(at, "request") {
			dir = at
		}
	}
	var j job
	if dir == "" || readPrivate(filepath.Join(dir, "request"), &j) != nil || j.Attempt.GetGuard() == nil ||
		j.Attempt.GetExecution() != execution {
		return nil, fmt.Errorf("no guarded command %q on this host", execution)
	}
	plan, err := j.plan()
	if err != nil {
		return nil, err
	}
	guard := j.Attempt.Guard
	out := &HostReport{
		Execution: execution, Operation: guard.Operation, Transition: plan,
		ExitCode: capture.NoExit, RecoverAt: guard.RecoverAt, Unattended: guard.Unattended,
	}
	if !exists(dir, "receipt") {
		if restore {
			return nil, errors.New("the command has not ended")
		}
		out.Detail = "There is no receipt. Inspect the resources before anything else."
		return out, nil
	}
	r, err := j.recoveryReceipt(clk, dir, execution, plan, restore)
	if errors.Is(err, errAwait) {
		out.Detail = "The host is acting on the result now."
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.Ended, out.ExitCode = r.Result.ExitCode != capture.NoExit, r.Result.ExitCode
	out.Output, out.Detail, out.Recovery = r.Result.Text, r.Limit, r.Manifest.GetRecovery()
	return out, nil
}

// Keep the lease through the read. A second reader could otherwise
// take it after restoration and hide the owner's own result.
func (j *job) recoveryReceipt(
	clk clock.Clock, dir, execution string, plan *rollout.Transition, restore bool,
) (*receipt, error) {
	if restore {
		lease, err := restorationLease(clk, dir, plan)
		if err != nil {
			return nil, err
		}
		defer lease.Close()
		if failure := j.restoreUnderLease(clk, dir); failure != nil {
			return nil, failure
		}
		return watched(dir, execution, false)
	}
	lease, err := holder.Lock(filepath.Join(dir, "lock"))
	if errors.Is(err, holder.ErrLocked) {
		return watched(dir, execution, true)
	}
	if err != nil {
		return nil, fmt.Errorf("take the command lease: %w", err)
	}
	defer lease.Close()
	return watched(dir, execution, false)
}

// plan reads the frozen transition. Only one with a recovery travels with its
// command.
func (j *job) plan() (*rollout.Transition, error) {
	data := j.Attempt.Guard.Transition
	if len(data) == 0 {
		return nil, nil //nolint:nilnil // A command without a recovery has no plan on its host.
	}
	t := new(rollout.Transition)
	if err := json.Unmarshal(data, t); err != nil {
		return nil, fmt.Errorf("read the frozen transition: %w", err)
	}
	return t, nil
}

// restorationLease waits for the host to yield judgment to the owner.
func restorationLease(clk clock.Clock, dir string, plan *rollout.Transition) (*os.File, error) {
	if plan == nil || plan.Recovery == nil || plan.Recovery.Restore == nil {
		return nil, errors.New("the plan of this command has no restoration, use the project's own way back")
	}
	who, err := decided(dir, byOwner)
	if err != nil {
		return nil, err
	}
	if who == byController || exists(dir, controllerJudged) {
		return nil, errors.New("the controller has judged this command, decide there")
	}
	patience := 10 * time.Second
	if who == byHost && !exists(dir, recoveryFile) {
		// Its worker holds the lease while it acts. One that died left it.
		patience = 0
	}
	lock, err := takeOver(clk, dir, patience)
	if errors.Is(err, holder.ErrLocked) {
		return nil, errors.New("somebody is acting on this command on the host now")
	}
	return lock, err
}

func (j *job) restoreUnderLease(clk clock.Clock, dir string) error {
	// The controller can take judgment while the owner waits for the lease.
	if exists(dir, controllerJudged) {
		return errors.New("the controller has judged this command, decide there")
	}
	var ended receipt
	if !loadWorkerReceipt(dir, j.Attempt.GetExecution(), &ended) || ended.Result.ExitCode == rollout.Unsettled {
		return errors.New("settle the command's supervisor before restoring through the controller")
	}
	if outcomeOf(&ended).NotStarted {
		return errors.New("cannot restore a command that was not started")
	}
	var last v1.HostRecovery
	if exists(dir, recoveryFile) {
		if err := readPrivate(filepath.Join(dir, recoveryFile), &last); err != nil {
			return fmt.Errorf("read what the host did before: %w", err)
		}
	}
	if last.Outcome == string(rollout.NotApplied) {
		return errors.New("the earlier state was already restored")
	}
	if last.Outcome == string(rollout.RestorationPending) {
		return errors.New("settle the restoration supervisor through the controller")
	}
	// The owner permits this by asking, so an earlier limit does not count.
	j.Attempt.Guard.RestoreUntil = 0
	return j.settle(clk, dir, func(t *rollout.Transition) (rollout.Outcome, string) {
		outcome, detail := j.restore(clk, dir, t)
		return outcome, "At the owner's request. " + detail
	})
}

// takeOver waits until the worker has seen that it no longer judges. The lease
// then tells the controller that somebody acts.
func takeOver(clk clock.Clock, dir string, patience time.Duration) (*os.File, error) {
	tick := time.NewTicker(refresh)
	defer tick.Stop()
	for end := clk.Now().Add(patience); ; <-tick.C {
		lock, err := holder.Lock(filepath.Join(dir, "lock"))
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, holder.ErrLocked) || clk.Now().After(end) {
			return nil, fmt.Errorf("take the command over: %w", err)
		}
	}
}
