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
// checks.
type wardenState struct {
	runs      map[string]map[string]bool
	fired     map[string]map[WakeReason]bool
	forecasts map[string]*wardenArm
	checks    map[string]*wardenArm
}

// wardenArm is one armed timer of the warden. stop ends it, as the stop of the timer it was armed on does. due is when
// a forecast timer fires, and after is the delay a named check was asked for.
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
// have not fired since the last progress, and keeps the behind-forecast timer armed.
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
	if len(reasons) > 0 {
		b.wakeLocked(WardenWake{Host: host, At: now, Reasons: reasons, Why: why})
	}
	b.forecastLocked(host, view, now)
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
}

// stopArmLocked stops the timer armed for host in arms, if one is, and forgets it.
func stopArmLocked(arms map[string]*wardenArm, host string) {
	if arm, ok := arms[host]; ok {
		arm.stop()
		delete(arms, host)
	}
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

// describeRequest names a request for a Why line: its id, what it runs for, and why it waits.
func describeRequest(queued *waiter) string {
	parts := []string{queued.req.Project, string(queued.req.Kind)}
	if queued.req.Epic != "" {
		parts = append(parts, "epic "+queued.req.Epic)
	}
	if queued.req.Ref != "" {
		parts = append(parts, "unit "+queued.req.Ref)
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
