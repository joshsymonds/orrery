package grants

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// wardenState is what the broker keeps for the warden of each host: the granted runs on each host at the last settle,
// the facts that woke the warden and wait for progress, and the timers armed for the behind-forecast fact and the named
// checks. exceptional is the one timer of the exceptional-run watch, nil when none is armed.
type wardenState struct {
	runs        map[string]map[string]bool
	fired       map[string]map[WakeReason]bool
	forecasts   map[string]*wardenArm
	checks      map[string]*wardenArm
	exceptional *wardenArm
}

// wardenArm is one armed timer of the warden. stop ends it, as the stop of the timer it was armed on does. due is when
// a forecast or exceptional timer fires, and after is the delay a named check was asked for.
type wardenArm struct {
	stop  func() bool
	due   time.Time
	after time.Duration
}

// grantRun is a granted run: the id of its grant, and the request it runs for.
type grantRun struct {
	id  string
	run *waiter
}

// wardenView is what the warden's facts read on one host: the requests with a Kind waiting for it in queue order, the
// granted runs with a Kind on it, and the longest measured run time among those runs, zero when none is measured.
type wardenView struct {
	waits    []*waiter
	runs     []*waiter
	forecast time.Duration
}

// newWardenState returns a warden state with nothing fired and nothing armed.
func newWardenState() wardenState {
	return wardenState{
		runs:      make(map[string]map[string]bool),
		fired:     make(map[string]map[WakeReason]bool),
		forecasts: make(map[string]*wardenArm),
		checks:    make(map[string]*wardenArm),
	}
}

// WardenCheck asks for a check of host's board after the given delay: once the delay has passed, the broker wakes the
// warden for host with WakeCheck, whatever progress came since. A later call replaces the check armed for host, and an
// after of zero clears it. Config.Wake is called outside the broker's lock, and a nil Config.Wake makes WardenCheck do
// nothing.
func (b *Broker) WardenCheck(host string, after time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.wake == nil {
		return
	}
	stopArmLocked(b.warden.checks, host)
	if after == 0 {
		return
	}
	arm := &wardenArm{after: after}
	arm.stop = b.afterFunc(after, func() { b.fireCheck(host, arm) })
	b.warden.checks[host] = arm
}

// fireCheck runs when the named check armed for host fires. It clears the check if arm is still host's, then wakes the
// warden for host with WakeCheck. Nothing happens once the broker is closed.
func (b *Broker) fireCheck(host string, arm *wardenArm) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.warden.checks[host] != arm {
		return
	}
	delete(b.warden.checks, host)
	if b.closed {
		return
	}
	view := b.wardenViewLocked(host, b.grantedLocked())
	why := fmt.Sprintf("check on %s: asked for after %v; %d requests with a kind wait, %d runs with a kind hold",
		host, arm.after, len(view.waits), len(view.runs))
	b.wakeLocked(WardenWake{Host: host, At: b.now(), Reasons: []WakeReason{WakeCheck}, Why: []string{why}})
}

// wardenLocked runs after each settle. A change in the granted runs on a host is progress there, which lifts the wake
// of each fact that fired on it. Then the warden of each host is woken for the facts that hold there and have not fired
// since the last progress, and the timer of the behind-forecast fact is kept armed (see forecastLocked). It does
// nothing once the broker is closed or Config.Wake is nil.
func (b *Broker) wardenLocked() {
	if b.wake == nil || b.closed {
		return
	}
	now := b.now()
	granted := b.grantedLocked()
	for _, host := range b.wardenHostsLocked(granted) {
		b.wardenHostLocked(host, granted, now)
	}
}

// wardenHostLocked settles the facts of host at now: it counts progress, wakes the warden for the facts that hold and
// have not fired since the last progress, and for the requests that wait on host's unread state and have not woken it
// for the host's present run of failed samples, and keeps the behind-forecast timer armed.
func (b *Broker) wardenHostLocked(host string, granted []grantRun, now time.Time) {
	b.progressLocked(host, granted)
	view := b.wardenViewLocked(host, granted)
	var reasons []WakeReason
	var why []string
	if len(view.waits) > 0 && len(view.runs) == 0 && !b.warden.fired[host][WakeNothingRuns] {
		reasons = append(reasons, WakeNothingRuns)
		why = append(why, fmt.Sprintf("nothing runs on %s: %s waits, and no granted run with a kind holds",
			host, describeRequests(view.waits)))
	}
	behind := behindOf(view, now)
	if len(behind) > 0 && !b.warden.fired[host][WakeBehindForecast] {
		reasons = append(reasons, WakeBehindForecast)
		why = append(why, behindWhy(host, view.forecast, behind, now))
	}
	for _, reason := range reasons {
		b.markFiredLocked(host, reason)
	}
	if woken := b.unreadWaitsLocked(host, view); len(woken) > 0 {
		reasons = append(reasons, WakeHostUnread)
		why = append(why, unreadWhy(host, b.samples[host], woken, now))
	}
	if len(reasons) > 0 {
		b.wakeLocked(WardenWake{Host: host, At: now, Reasons: reasons, Why: why})
	}
	b.forecastLocked(host, view, now)
}

// unreadWaitsLocked returns the requests of view that wait on host because its state cannot be read, and that have not
// woken the warden for the host's present run of failed samples. Such a request waits with the reason WaitHostUnread,
// and the host's last two samples failed, both taken since the request queued, so a single failed sample wakes no one.
// Each request returned is recorded as woken for that run, so it wakes the warden once for it. A sample that reads ends
// the run, and the request is admitted as Plan judges it; a later run of failures wakes it afresh. There is no count of
// wakes and no limit on the wait: what to do about it is the warden's to judge.
func (b *Broker) unreadWaitsLocked(host string, view wardenView) []*waiter {
	sample, ok := b.samples[host]
	if !ok || sample.read || sample.unreadBefore.IsZero() {
		return nil
	}
	var woken []*waiter
	for _, waiting := range view.waits {
		if waiting.reason != WaitHostUnread || sample.unreadBefore.Before(waiting.queuedAt) ||
			waiting.unreadWoken[host].Equal(sample.unreadSince) {
			continue
		}
		if waiting.unreadWoken == nil {
			waiting.unreadWoken = make(map[string]time.Time)
		}
		waiting.unreadWoken[host] = sample.unreadSince
		woken = append(woken, waiting)
	}
	return woken
}

// unreadWhy is the Why line of the host-unread fact on host at now, from the host's last sample: since when the reads
// of its state have failed and the error the last one failed with, then each request of woken, with what it runs for
// and how long it has waited.
func unreadWhy(host string, sample hostSample, woken []*waiter, now time.Time) string {
	waited := make([]string, 0, len(woken))
	for _, waiting := range woken {
		waited = append(waited, fmt.Sprintf("%s has waited %v", describeRequest(waiting), now.Sub(waiting.queuedAt)))
	}
	return fmt.Sprintf("host unread on %s: reads of its state have failed for %v, since %s, the last with: %s; "+
		"nothing that needs it is admitted until a read succeeds; %s", host, now.Sub(sample.unreadSince),
		sample.unreadSince.UTC().Format(time.RFC3339), sample.unread, strings.Join(waited, "; "))
}

// progressLocked compares the granted runs on host with the runs at the last settle. A run admitted or ended on host is
// progress there, and it lifts the wake of each fact that fired on host.
func (b *Broker) progressLocked(host string, granted []grantRun) {
	ids := make(map[string]bool)
	for _, grant := range granted {
		if requestOn(grant.run, host) {
			ids[grant.id] = true
		}
	}
	if maps.Equal(ids, b.warden.runs[host]) {
		return
	}
	b.warden.runs[host] = ids
	delete(b.warden.fired, host)
}

// markFiredLocked records that reason woke the warden for host, so it does not wake again until progress on host.
func (b *Broker) markFiredLocked(host string, reason WakeReason) {
	if b.warden.fired[host] == nil {
		b.warden.fired[host] = make(map[WakeReason]bool)
	}
	b.warden.fired[host][reason] = true
}

// forecastLocked keeps the timer of the behind-forecast fact of host armed for the earliest instant a waiting request
// passes its forecast, which is the instant just after its queue time plus the forecast. It stops the timer when no
// request waits, no measured run gives a forecast, or the fact has fired since the last progress.
func (b *Broker) forecastLocked(host string, view wardenView, now time.Time) {
	if view.forecast == 0 || len(view.waits) == 0 || b.warden.fired[host][WakeBehindForecast] {
		stopArmLocked(b.warden.forecasts, host)
		return
	}
	earliest := slices.MinFunc(view.waits, func(earlier, later *waiter) int {
		return earlier.queuedAt.Compare(later.queuedAt)
	})
	due := earliest.queuedAt.Add(view.forecast + time.Nanosecond)
	if arm, ok := b.warden.forecasts[host]; ok && arm.due.Equal(due) {
		return
	}
	stopArmLocked(b.warden.forecasts, host)
	arm := &wardenArm{due: due}
	arm.stop = b.afterFunc(due.Sub(now), func() { b.fireForecast(host, arm) })
	b.warden.forecasts[host] = arm
}

// fireForecast runs when the behind-forecast timer armed for host fires. It clears the timer if arm is still host's,
// then checks the facts again, which wakes the warden if the fact holds. Nothing happens once the broker is closed.
func (b *Broker) fireForecast(host string, arm *wardenArm) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.warden.forecasts[host] != arm {
		return
	}
	delete(b.warden.forecasts, host)
	b.wardenLocked()
}

// WakeOwnerGuidance wakes, with WakeGuidance and why, the warden of each host whose board holds a waiting request for
// which match(RepositoryHost, Repository) holds. match is called outside the broker's lock, once for each distinct pair
// of a waiting request, and the wake does not join the fired facts, so every call that matches wakes again. A host with
// only granted runs of the repository, or nothing of it, is not woken. Nothing happens once the broker is closed, or
// when Config.Wake is nil.
func (b *Broker) WakeOwnerGuidance(match func(host, repository string) bool, why string) {
	type repositoryOf struct{ host, repository string }
	b.mu.Lock()
	if b.closed || b.wake == nil {
		b.mu.Unlock()
		return
	}
	hosts := b.wardenHostsLocked(b.grantedLocked())
	waitsOf := make(map[string][]repositoryOf, len(hosts))
	seen := make(map[repositoryOf]bool)
	var pairs []repositoryOf
	for _, host := range hosts {
		for _, wait := range b.waitingOnLocked(host) {
			pair := repositoryOf{host: wait.RepositoryHost, repository: wait.Repository}
			waitsOf[host] = append(waitsOf[host], pair)
			if !seen[pair] {
				seen[pair] = true
				pairs = append(pairs, pair)
			}
		}
	}
	b.mu.Unlock()

	matched := make(map[repositoryOf]bool, len(pairs))
	for _, pair := range pairs {
		if match(pair.host, pair.repository) {
			matched[pair] = true
		}
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	for _, host := range hosts {
		if slices.ContainsFunc(waitsOf[host], func(pair repositoryOf) bool { return matched[pair] }) {
			b.wakeLocked(WardenWake{Host: host, At: b.now(), Reasons: []WakeReason{WakeGuidance}, Why: []string{why}})
		}
	}
}

// wakeLocked delivers w to Config.Wake on a goroutine of its own, which Close waits for, so the call runs outside the
// broker's lock. The caller holds the lock, and the broker is open.
func (b *Broker) wakeLocked(w WardenWake) {
	wake := b.wake
	b.commands.Go(func() { wake(w) })
}

// stopWardenLocked stops each armed warden timer, so none fires after Close.
func (b *Broker) stopWardenLocked() {
	for host := range b.warden.forecasts {
		stopArmLocked(b.warden.forecasts, host)
	}
	for host := range b.warden.checks {
		stopArmLocked(b.warden.checks, host)
	}
	b.stopExceptionalLocked()
}

// stopArmLocked stops the timer armed for host in arms, if one is, and forgets it.
func stopArmLocked(arms map[string]*wardenArm, host string) {
	if arm, ok := arms[host]; ok {
		arm.stop()
		delete(arms, host)
	}
}

// judgeExceptionalLocked judges each granted run at now, then arms the one timer for the earliest instant a run next comes
// due. Each granted run is judged by judgeRunLocked.
func (b *Broker) judgeExceptionalLocked(now time.Time) {
	for _, grant := range b.grantedLocked() {
		b.judgeRunLocked(grant, now)
	}
	b.armExceptionalLocked(b.exceptionalDueLocked(), now)
}

// judgeRunLocked judges the granted run at now. A look LookAgain asked for that has fallen due is taken, and it wakes the
// warden once, unless a mark the run takes wakes it already.
func (b *Broker) judgeRunLocked(grant grantRun, now time.Time) {
	watch := &grant.run.watch
	looked := !watch.lookAt.IsZero() && !now.Before(watch.lookAt)
	if looked {
		watch.lookAt = time.Time{}
	}
	if marked := b.markPointsLocked(grant, now); !marked && looked {
		b.wakeExceptionalLocked(grant, now)
	}
}

// markPointsLocked marks the granted run at now for each point it has passed: MarkFailure for the failure point, if the
// run is unmarked, and MarkDisaster for the disaster point. Each mark wakes the warden once, with the mark then set. It
// reports whether it marked the run.
func (b *Broker) markPointsLocked(grant grantRun, now time.Time) bool {
	run := grant.run
	watch := &run.watch
	marked := false
	if watch.failure > 0 && watch.mark == "" && !now.Before(run.grantedAt.Add(watch.failure)) {
		watch.mark = MarkFailure
		b.wakeExceptionalLocked(grant, now)
		marked = true
	}
	if watch.disaster > 0 && watch.mark != MarkDisaster && !now.Before(run.grantedAt.Add(watch.disaster)) {
		watch.mark = MarkDisaster
		b.wakeExceptionalLocked(grant, now)
		marked = true
	}
	return marked
}

// wakeExceptionalLocked wakes the warden for the host of the granted run grant, with WakeExceptional and the line that says
// why. A broker with no Config.Wake wakes no one.
func (b *Broker) wakeExceptionalLocked(grant grantRun, now time.Time) {
	if b.wake == nil {
		return
	}
	why := exceptionalWhy(grant.id, grant.run, b.machineOfLocked(grant.run), now)
	b.wakeLocked(WardenWake{
		Host: b.hostOr(grant.run.req.Host), At: now, Reasons: []WakeReason{WakeExceptional}, Why: []string{why},
	})
}

// exceptionalDueLocked returns the earliest instant a granted run next comes due: its failure point while it is unmarked,
// its disaster point while it is not marked MarkDisaster, or the look LookAgain asked for. It is zero when none is due.
func (b *Broker) exceptionalDueLocked() time.Time {
	var due time.Time
	for _, grant := range b.grantedLocked() {
		run := grant.run
		watch := &run.watch
		if watch.failure > 0 && watch.mark == "" {
			due = soonest(due, run.grantedAt.Add(watch.failure))
		}
		if watch.disaster > 0 && watch.mark != MarkDisaster {
			due = soonest(due, run.grantedAt.Add(watch.disaster))
		}
		if !watch.lookAt.IsZero() {
			due = soonest(due, watch.lookAt)
		}
	}
	return due
}

// soonest returns the earlier of due and at, where a zero due is no instant.
func soonest(due, at time.Time) time.Time {
	if due.IsZero() || at.Before(due) {
		return at
	}
	return due
}

// armExceptionalLocked arms the one timer of the exceptional-run watch for due, the instant a run next comes due, which is
// after now. A timer already armed for due stays armed, and a zero due stops the armed timer and arms none.
func (b *Broker) armExceptionalLocked(due, now time.Time) {
	if arm := b.warden.exceptional; arm != nil && arm.due.Equal(due) {
		return
	}
	b.stopExceptionalLocked()
	if due.IsZero() {
		return
	}
	arm := &wardenArm{due: due}
	arm.stop = b.afterFunc(due.Sub(now), func() { b.fireExceptional(arm) })
	b.warden.exceptional = arm
}

// stopExceptionalLocked stops the armed timer of the exceptional-run watch, if one is armed.
func (b *Broker) stopExceptionalLocked() {
	if arm := b.warden.exceptional; arm != nil {
		arm.stop()
		b.warden.exceptional = nil
	}
}

// fireExceptional runs when the armed timer of the exceptional-run watch fires. It clears the timer if arm is still the
// broker's, then judges the granted runs at the time it fires. Nothing happens once the broker is closed.
func (b *Broker) fireExceptional(arm *wardenArm) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.warden.exceptional != arm {
		return
	}
	b.warden.exceptional = nil
	if b.closed {
		return
	}
	b.judgeExceptionalLocked(b.now())
}

// grantedLocked returns the granted runs: the attached grants, then the detached ones, each in grant id order.
func (b *Broker) grantedLocked() []grantRun {
	granted := make([]grantRun, 0, len(b.attached)+len(b.detached))
	for _, id := range slices.Sorted(maps.Keys(b.attached)) {
		granted = append(granted, grantRun{id: id, run: b.attached[id]})
	}
	for _, id := range slices.Sorted(maps.Keys(b.detached)) {
		granted = append(granted, grantRun{id: id, run: b.detached[id]})
	}
	return granted
}

// wardenHostsLocked returns the hosts the warden's facts are read on, sorted and each once: the hosts a queued request
// or a granted run is on, and each host that had runs at the last settle, so the end of its last run is progress there.
func (b *Broker) wardenHostsLocked(granted []grantRun) []string {
	hosts := slices.Collect(maps.Keys(b.warden.runs))
	for _, waiting := range b.waiting {
		hosts = append(hosts, hostsOf(waiting.req.Needs)...)
	}
	for _, grant := range granted {
		hosts = append(hosts, hostsOf(grant.run.req.Needs)...)
	}
	slices.Sort(hosts)
	return slices.Compact(hosts)
}

// wardenViewLocked returns what the warden's facts read on host, from the queued requests and the granted runs. Only
// requests with a Kind count.
func (b *Broker) wardenViewLocked(host string, granted []grantRun) wardenView {
	var view wardenView
	for _, waiting := range b.waiting {
		if waiting.req.Kind != "" && requestOn(waiting, host) {
			view.waits = append(view.waits, waiting)
		}
	}
	for _, grant := range granted {
		if grant.run.req.Kind == "" || !requestOn(grant.run, host) {
			continue
		}
		view.runs = append(view.runs, grant.run)
		if grant.run.expected.RunUsec > 0 {
			run := time.Duration(grant.run.expected.RunUsec) * time.Microsecond
			view.forecast = max(view.forecast, run)
		}
	}
	return view
}

// behindOf returns the waiting requests of view that have waited longer than its forecast at now. A view with no
// forecast has none.
func behindOf(view wardenView, now time.Time) []*waiter {
	if view.forecast == 0 {
		return nil
	}
	behind := make([]*waiter, 0, len(view.waits))
	for _, waiting := range view.waits {
		if now.Sub(waiting.queuedAt) > view.forecast {
			behind = append(behind, waiting)
		}
	}
	return behind
}

// behindWhy is the Why line of the behind-forecast fact on host: each request behind the forecast, with how long it has
// waited, and the forecast it is behind.
func behindWhy(host string, forecast time.Duration, behind []*waiter, now time.Time) string {
	waited := make([]string, 0, len(behind))
	for _, queued := range behind {
		waited = append(waited, fmt.Sprintf("%s has waited %v", describeRequest(queued), now.Sub(queued.queuedAt)))
	}
	return fmt.Sprintf("behind forecast on %s: %s, longer than the longest measured run on %s, %v",
		host, strings.Join(waited, "; "), host, forecast)
}

// describeRequests names each request of queued, in order, for a Why line.
func describeRequests(queued []*waiter) string {
	names := make([]string, 0, len(queued))
	for _, waiting := range queued {
		names = append(names, describeRequest(waiting))
	}
	return strings.Join(names, "; ")
}

// describeRequest names a request for a Why line: its id, what it runs for (its project, its kind, and its epic, unit
// and task when it has them), and why it waits.
func describeRequest(queued *waiter) string {
	parts := []string{queued.req.Project, string(queued.req.Kind)}
	if queued.req.Epic != "" {
		parts = append(parts, "epic "+queued.req.Epic)
	}
	if queued.req.Ref != "" {
		parts = append(parts, "unit "+queued.req.Ref)
	}
	if queued.req.Task != "" {
		parts = append(parts, "task "+queued.req.Task)
	}
	if queued.reason != "" {
		parts = append(parts, "waiting on "+string(queued.reason))
	}
	return fmt.Sprintf("request %s (%s)", queued.id, strings.Join(parts, ", "))
}

// requestOn reports whether the request or run w is on host: one of its needs is on host.
func requestOn(w *waiter, host string) bool {
	return slices.Contains(hostsOf(w.req.Needs), host)
}
