package grants

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// wardenState is what the broker keeps for the warden of each host: the granted runs on each host at the last settle,
// the hosts whose nothing-runs fact woke the warden and waits for progress, and the timers armed for the
// behind-forecast fact and the named checks. exceptional is the one timer of the exceptional-run watch, nil when none
// is armed. What a waiting request has woken the warden for is kept on the request (see waiter.woken).
type wardenState struct {
	runs        map[string]map[string]bool
	idle        map[string]bool
	forecasts   map[string]*wardenArm
	checks      map[string]*wardenArm
	exceptional *wardenArm
}

// wokenFor keys what a waiting request has woken the warden of a host for: the host, the fact it woke it for, and the
// reason the request waited for then. A fact that is a request's own wakes the warden once for each such key, so the
// request wakes it again only when its own wait changes, whatever starts or ends around it.
type wokenFor struct {
	host   string
	fact   WakeReason
	reason WaitReason
}

// wokeFor reports whether the request has woken the warden of host for fact while it waited for its present reason, and
// the forecast it was behind then, which is zero for any fact but WakeBehindForecast.
func (w *waiter) wokeFor(host string, fact WakeReason) (time.Duration, bool) {
	forecast, ok := w.woken[wokenFor{host: host, fact: fact, reason: w.reason}]
	return forecast, ok
}

// markWoken records that the request woke the warden of host for fact while it waited for its present reason, behind
// forecast when the fact is WakeBehindForecast.
func (w *waiter) markWoken(host string, fact WakeReason, forecast time.Duration) {
	if w.woken == nil {
		w.woken = make(map[wokenFor]time.Duration)
	}
	w.woken[wokenFor{host: host, fact: fact, reason: w.reason}] = forecast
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
		idle:      make(map[string]bool),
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
// of the nothing-runs fact that fired on it. Then the warden of each host is woken for the facts that hold there and
// have not woken it (see wardenHostLocked), and the timer of the behind-forecast fact is kept armed (see
// forecastLocked). It does nothing once the broker is closed or Config.Wake is nil.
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

// wardenHostLocked settles the facts of host at now. It counts progress, and wakes the warden for nothing runs when
// that holds and has not fired since the last progress on host. A request the pools are still preparing members for
// does not make nothing runs hold (see unpreparedLocked). It wakes the warden for each request that has fallen
// behind the forecast, waits for room a reading shows, or is unsized with no reading to judge it by, and has not woken
// it for that: such a fact is a request's own, so it wakes the warden once for the request and again only when the
// request's own wait changes, whatever starts or ends around it (see newlyBehind, roomUnusedLocked and
// noReadingLocked). It wakes the warden for the requests that wait on host's unread state and have not woken it for
// the host's present run of failed samples, and keeps the behind-forecast timer armed.
func (b *Broker) wardenHostLocked(host string, granted []grantRun, now time.Time) {
	b.progressLocked(host, granted)
	view := b.wardenViewLocked(host, granted)
	var reasons []WakeReason
	var why []string
	if stalled := b.unpreparedLocked(view.waits); len(stalled) > 0 && len(view.runs) == 0 && !b.warden.idle[host] {
		b.warden.idle[host] = true
		reasons = append(reasons, WakeNothingRuns)
		why = append(why, fmt.Sprintf("nothing runs on %s: %s waits, and no granted run with a kind holds",
			host, describeRequests(stalled)))
	}
	if behind := newlyBehind(host, view, now); len(behind) > 0 {
		reasons = append(reasons, WakeBehindForecast)
		why = append(why, behindWhy(host, view.forecast, behind, now))
	}
	if unused := b.roomUnusedLocked(host, view); len(unused) > 0 {
		reasons = append(reasons, WakeRoomUnused)
		why = append(why, roomUnusedWhy(host, unused, len(view.runs)))
	}
	if unjudged := b.noReadingLocked(host, view); len(unjudged) > 0 {
		reasons = append(reasons, WakeNoReading)
		why = append(why, fmt.Sprintf("unsized with no reading on %s: %s; each is unsized and no machine it is judged "+
			"on has a reading, so the engine cannot judge it, and it waits until an admit starts it",
			host, describeRequests(unjudged)))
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

// unpreparedLocked excludes requests waiting on preparation that ends in a new settle.
// A first host sample, like pool preparation, can grant the request on its own.
// A failed sample counts as sampled, so a real unread host can still wake the warden.
// A request waits on members while the members it needs are not all admitted, and the broker moves them there itself:
// a status reads an unknown member, a wake wakes an asleep one and an admit admits an awake one, and each command ends
// in a settle that grants the request once its members are admitted. While a command runs for a member of a pool the
// request needs, its wait is that work in progress, which ends on its own, so the request is left out, and nothing
// runs is read again at the settle the command ends in. A request that waits on members with no member command running
// for its pools, such as one whose member was left unavailable, waits for something the pools will not end, and counts.
// A cap includes reservations ahead of the request. A preparing member in
// its own pool will cause another settle even before any grant can start.
// A request the last decision gave no reason, as a broker that reads no host state gives every request, is judged by
// its pools' rules alone, so it is read as one that waits on members.
func (b *Broker) unpreparedLocked(waits []*waiter) []*waiter {
	var unprepared []*waiter
	for _, waiting := range waits {
		if waiting.reason == WaitHostUnread && len(b.unsampledOfLocked(waiting)) > 0 {
			continue
		}
		preparing := waiting.reason == WaitMembers || waiting.reason == WaitCap || waiting.reason == ""
		if preparing && b.preparingLocked(waiting) {
			continue
		}
		unprepared = append(unprepared, waiting)
	}
	return unprepared
}

// preparingLocked reports whether a member command runs for a pool the waiting request needs.
func (b *Broker) preparingLocked(waiting *waiter) bool {
	return slices.ContainsFunc(waiting.req.Needs, func(n Need) bool {
		use, ok := b.pools[n.poolOf()]
		return ok && use.running > 0
	})
}

// unusedRoom is a waiting request that waits for room while the reading of machine, the one its wait was judged on,
// holds it: spare is the room that reading shows.
type unusedRoom struct {
	request *waiter
	machine string
	spare   room
}

// roomUnusedLocked returns the requests of view that wait for room, with the reason WaitMemory, WaitCores, WaitGPU,
// WaitVRAM or WaitSettling, while the reading of the machine that reason was judged on holds them (see
// readingHoldsLocked), and that have not woken the warden of host for it. Admission counts each run at its size from its grant on, and a run may
// use far less than its size, so a machine can stand underused behind requests it would hold: the reading shows that,
// and what to do about it is the warden's to judge. A request wakes the warden once for room unused while it waits for
// one reason, and again only when it waits for another: neither a reading that changes nor a run that starts or ends
// around it wakes the warden for it again. Each request returned is recorded as woken for its reason. There is no count
// of wakes and no timer: the fact is read at each settle.
func (b *Broker) roomUnusedLocked(host string, view wardenView) []unusedRoom {
	var unused []unusedRoom
	for _, waiting := range view.waits {
		if !waitsForRoom(waiting.reason) {
			continue
		}
		if _, woke := waiting.wokeFor(host, WakeRoomUnused); woke {
			continue
		}
		machine, spare, holds := b.readingHoldsLocked(waiting)
		if !holds {
			continue
		}
		waiting.markWoken(host, WakeRoomUnused, 0)
		unused = append(unused, unusedRoom{request: waiting, machine: machine, spare: spare})
	}
	return unused
}

// noReadingLocked returns the requests of view that wait with the reason WaitNoReading while no machine they are judged
// on has a sample, read or failed, and that have not woken the warden of host for it. Such a request is unsized on
// machines the engine has no reading of, so nothing the engine reads will ever admit it: it waits for the warden's
// admit. A request with a machine that is sampled is left out, since a reading of that machine may admit it. Each
// request returned is recorded as woken, so it wakes the warden once.
func (b *Broker) noReadingLocked(host string, view wardenView) []*waiter {
	var unjudged []*waiter
	for _, waiting := range view.waits {
		if waiting.reason != WaitNoReading {
			continue
		}
		if _, woke := waiting.wokeFor(host, WakeNoReading); woke {
			continue
		}
		sampled := slices.ContainsFunc(b.judgedOnLocked(waiting), func(machine string) bool {
			_, ok := b.samples[machine]
			return ok
		})
		if sampled {
			continue
		}
		waiting.markWoken(host, WakeNoReading, 0)
		unjudged = append(unjudged, waiting)
	}
	return unjudged
}

// judgedOnLocked returns the machines the waiting request is judged on: each candidate's when it has routes, else the
// machine its expectation names, else each host its needs name.
func (b *Broker) judgedOnLocked(waiting *waiter) []string {
	return judgedNames(Waiting{
		Needs: waiting.req.Needs, Expected: waiting.expected, Candidates: b.candidatesLocked(waiting.req),
	})
}

// waitsForRoom reports whether reason is a wait for room on a machine: its memory, cores, GPUs or video memory, or its
// settling.
func waitsForRoom(reason WaitReason) bool {
	switch reason {
	case WaitMemory, WaitCores, WaitGPU, WaitVRAM, WaitSettling:
		return true
	case WaitWarden,
		WaitCap,
		WaitMembers,
		WaitHostUnread,
		WaitListing,
		WaitCapacity,
		WaitFreshReading,
		WaitNoReading,
		"":
		return false
	}
	return false
}

// readingHoldsLocked returns the machine the waiting request's reason was judged on (see Wait) when its reading holds
// what the request is expected to cost, with the room that reading shows, and whether it does. That machine alone is
// read: it is the one the reason names, and the one an admit places the request on, so the fact, the wait and what the
// warden can do about it name one machine. Another machine the request may run on, whose reading shows room its count
// withholds, is left out: the reason is not that machine's, and an admit would not place the request there. A
// reading's room is what its sample read with nothing counted against it (see readingRoom), so a machine with no
// sample read holds no request here.
func (b *Broker) readingHoldsLocked(waiting *waiter) (string, room, bool) {
	machine := waiting.reasonOn
	sample, ok := b.samples[machine]
	if machine == "" || !ok || !sample.read {
		return "", room{}, false
	}
	spare := readingRoom(sample.state)
	if spare.lacks(waiting.expected) != "" {
		return "", room{}, false
	}
	return machine, spare, true
}

// roomUnusedWhy is the Why line of the room-unused fact on host: each request of unused, with what it is expected to
// cost and the room the reading of its machine shows, then how many granted runs with a kind hold on host.
func roomUnusedWhy(host string, unused []unusedRoom, runs int) string {
	lines := make([]string, 0, len(unused))
	for _, fact := range unused {
		lines = append(lines, fmt.Sprintf("%s expects %s, and the reading of %s shows %s free",
			describeRequest(fact.request), expectedText(fact.request.expected), fact.machine, fact.spare.text()))
	}
	return fmt.Sprintf("room unused on %s: %s; granted runs with a kind on %s: %d",
		host, strings.Join(lines, "; "), host, runs)
}

// expectedText names what a request is expected to cost for a Why line: its cores, memory, GPUs and video memory when
// it is sized, and that it is unsized otherwise.
func expectedText(expected Expectation) string {
	if !expected.Measured {
		return "no size, since it is unsized"
	}
	return requiredRoom(expected).text()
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
// progress there, and it lifts the wake of the nothing-runs fact that fired on host.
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
	delete(b.warden.idle, host)
}

// forecastLocked keeps the timer of the behind-forecast fact of host armed for the earliest instant a waiting request
// that has yet to wake the warden for it (see waiter.behindUnwoken) passes the forecast, which is the instant just
// after its queue time plus the forecast. It runs after the requests behind at now have woken the warden, so each
// request it reads is yet to pass. It stops the timer when no measured run gives a forecast or no such request waits.
func (b *Broker) forecastLocked(host string, view wardenView, now time.Time) {
	var due time.Time
	if view.forecast > 0 {
		for _, waiting := range view.waits {
			if waiting.behindUnwoken(host, view.forecast) {
				due = soonest(due, waiting.queuedAt.Add(view.forecast+time.Nanosecond))
			}
		}
	}
	if due.IsZero() {
		stopArmLocked(b.warden.forecasts, host)
		return
	}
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
// when neither a host nor a fleet wake is registered. The fleet receives one wake across all matching hosts.
// The ruled judge also revisits holds and observations without waiters.
func (b *Broker) WakeOwnerGuidance(match func(host, repository string) bool, why string) {
	if b.Ruled() {
		b.signalFleet(context.Background(), fleet.Reason{Lane: fleet.Distress, Cause: "owner guidance changed"})
	}
	type repositoryOf struct{ host, repository string }
	b.mu.Lock()
	if b.closed || (b.wake == nil && b.fleetWake.wake == nil) {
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
	b.wakeMatchingFleetLocked(len(matched), why)
	if b.wake == nil {
		return
	}
	for _, host := range hosts {
		if slices.ContainsFunc(waitsOf[host], func(pair repositoryOf) bool { return matched[pair] }) {
			b.wakeLocked(WardenWake{Host: host, At: b.now(), Reasons: []WakeReason{WakeGuidance}, Why: []string{why}})
		}
	}
}

func (b *Broker) wakeMatchingFleetLocked(matches int, why string) {
	if matches > 0 && b.fleetWake.wake != nil {
		var facts fleetFacts
		facts.add(FleetWakeReason(WakeGuidance), why)
		b.wakeFleetLocked(facts)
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
	lookAt := watch.lookAt
	if looked {
		watch.lookAt = time.Time{}
	}
	if marked := b.markPointsLocked(grant, now); !marked && looked {
		b.wakeExceptionalLocked(grant, now, WokenRun{For: WakeForLook, LookAt: lookAt})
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
		b.wakeExceptionalLocked(grant, now, WokenRun{For: WakeForFailure})
		marked = true
	}
	if watch.disaster > 0 && watch.mark != MarkDisaster && !now.Before(run.grantedAt.Add(watch.disaster)) {
		watch.mark = MarkDisaster
		b.wakeExceptionalLocked(grant, now, WokenRun{For: WakeForDisaster})
		marked = true
	}
	return marked
}

// wakeExceptionalLocked wakes the warden for the host of the granted run grant, with WakeExceptional, the line that says
// why, and woken as the one run the wake is for; its grant id is set here. A broker with no Config.Wake wakes no one.
func (b *Broker) wakeExceptionalLocked(grant grantRun, now time.Time, woken WokenRun) {
	if b.wake == nil {
		return
	}
	woken.Grant = grant.id
	why := exceptionalWhy(grant.id, grant.run, b.machineOfLocked(grant.run), now, woken)
	b.wakeLocked(WardenWake{
		Host: b.hostOr(grant.run.req.Host), At: now, Reasons: []WakeReason{WakeExceptional}, Why: []string{why},
		Runs: []WokenRun{woken},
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
		if waiting.reason != WaitWarden && waiting.req.Kind != "" && requestOn(waiting, host) {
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

// newlyBehind returns the waiting requests of view that have waited longer than its forecast at now and have yet to
// wake the warden of host for it (see waiter.behindUnwoken), and records each as woken for the reason it waits for and
// the forecast it is behind. A view with no forecast has none.
func newlyBehind(host string, view wardenView, now time.Time) []*waiter {
	if view.forecast == 0 {
		return nil
	}
	var behind []*waiter
	for _, waiting := range view.waits {
		if now.Sub(waiting.queuedAt) <= view.forecast || !waiting.behindUnwoken(host, view.forecast) {
			continue
		}
		waiting.markWoken(host, WakeBehindForecast, view.forecast)
		behind = append(behind, waiting)
	}
	return behind
}

// behindUnwoken reports whether the request has yet to wake the warden of host for falling behind forecast. A request
// wakes the warden once for falling behind while it waits for one reason, and again only when its own wait changes: it
// waits for another reason, or it falls behind a longer forecast than any it woke the warden for with this reason. The
// runs that start and end around a request that stays behind change nothing for it, and neither does a forecast that
// shortens or returns, so none of them wakes the warden for it again.
func (w *waiter) behindUnwoken(host string, forecast time.Duration) bool {
	woken, ok := w.wokeFor(host, WakeBehindForecast)
	return !ok || forecast > woken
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
