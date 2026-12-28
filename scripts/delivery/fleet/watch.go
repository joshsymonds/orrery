package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// States of a watch. It notifies once and never writes to the host it watches.
const (
	watchArmed       = "armed"
	watchDisarmed    = "disarmed"
	watchNotified    = "notified"
	watchTransferred = "transferred"
	watchReconciled  = "reconciled"

	watches = "watches"
)

type watchRequest struct {
	ID string `json:"id"`
	// Incident is the operation's key. The receiver and Orrery's inbox know the alert by it.
	Incident  string `json:"incident"`
	Host      string `json:"host"`
	Operation string `json:"operation"`
	// Deadline is when a missing result becomes an alert, in Unix milliseconds. It is later than the operation's, so
	// that a host that can still answer has settled by then.
	Deadline int64 `json:"deadline"`
}

// message is what the independent receiver gets on standard input. It answers with the same ID and a receipt, and
// delivers one ID once.
type message struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Host      string `json:"host"`
	Operation string `json:"operation"`
	Outcome   string `json:"outcome,omitempty"`
	Text      string `json:"text"`
	// Confirmed is the last state that the host itself reported, and when.
	Confirmed string `json:"confirmed,omitempty"`
	Recovery  string `json:"recovery,omitempty"`
}

type delivery struct {
	ID        string `json:"id"`
	Outcome   string `json:"outcome,omitempty"`
	Attempts  int    `json:"attempts"`
	Delivered bool   `json:"delivered"`
	Receipt   string `json:"receipt,omitempty"`
	At        int64  `json:"at,omitempty"`
	Problem   string `json:"problem,omitempty"`
}

type watchRecord struct {
	verdict

	Request      watchRequest `json:"request"`
	Digest       string       `json:"digest"`
	Test         delivery     `json:"test"`
	Notification *delivery    `json:"notification,omitempty"`
	Confirmed    string       `json:"confirmed,omitempty"`
	// Final is the operation's outcome as reconciliation read it.
	Final string `json:"final,omitempty"`
	// Read is when the watch first read a settled outcome of the host, in Unix milliseconds. The grace starts then.
	Read    int64 `json:"read,omitempty"`
	Running bool  `json:"running"`
	// Sending covers one bounded inbox check and send, through saving its receipt.
	Sending bool `json:"sending"`
	// RetryAt gives the controller another grace period after a rejected send.
	RetryAt int64 `json:"retryAt,omitempty"`
}

func (h *host) watchRecord(id string) (*watchRecord, error) {
	w := new(watchRecord)
	found, err := load(h.record(watches, id), w)
	if err == nil && !found {
		err = refuse("%s has no watch %s", h.name, id)
	}
	return w, err
}

// arm proves the owner's independent route with a test message, then starts the watch.
func (h *host) arm(ctx context.Context, q watchRequest) (any, error) {
	if !identifier.MatchString(q.ID) || !identifier.MatchString(q.Operation) || q.Incident == "" {
		return nil, refuse("a watch needs an ID, an operation and its incident key")
	}
	sum, err := digest(q)
	if err != nil {
		return nil, err
	}
	lock, err := h.exclusive(ctx)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	w := new(watchRecord)
	found, err := load(h.record(watches, q.ID), w)
	if err != nil {
		return nil, err
	}
	if found && w.Digest != sum {
		return nil, refuse("watch %s already stands for another request", q.ID)
	}
	if !found {
		w = &watchRecord{verdict: verdict{Outcome: watchArmed}, Request: q, Digest: sum}
		err = h.prove(ctx, w)
		if err != nil {
			return nil, err
		}
	}
	w.Running, err = claimed(h.lockPath(watches, q.ID))
	if err != nil || w.Running || w.Outcome != watchArmed {
		return w, err
	}
	err = h.launch(ctx, commandWatch, q.ID)
	if err != nil {
		return nil, err
	}
	return h.started(ctx, q.ID)
}

// started waits for a launched watch, so that an operation can rely on it as soon as this command answers.
func (h *host) started(ctx context.Context, id string) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	for {
		w, err := h.watchStatus(id)
		if err != nil || w.Running || w.Outcome != watchArmed {
			return w, err
		}
		err = wait(ctx, h.poll())
		if err != nil {
			return nil, refuse("the watch %s was launched and does not run", id)
		}
	}
}

// prove records a watch once the receiver has confirmed a test message.
func (h *host) prove(ctx context.Context, w *watchRecord) error {
	q := w.Request
	if q.Host == h.name || q.Deadline <= time.Now().UnixMilli() {
		return refuse("a watch needs another host than its own and a deadline in the future")
	}
	w.Test = h.deliver(ctx, message{
		ID: q.Incident + "/test", Kind: "test", Host: q.Host, Operation: q.Operation,
		Text: "Test of the route that reports a failed switch of " + q.Host + ". No action is needed.",
	})
	if !w.Test.Delivered {
		return refuse("the independent receiver did not confirm a test: %s. Offer a supervised switch instead",
			w.Test.Problem)
	}
	return save(h.record(watches, q.ID), w)
}

func (h *host) deliver(ctx context.Context, m message) delivery {
	d := delivery{ID: m.ID, Outcome: m.Outcome, Attempts: 1}
	data, err := json.Marshal(m)
	if err != nil {
		d.Problem = err.Error()
		return d
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	got := do(ctx, call{argv: h.Receiver, stdin: data})
	var back struct {
		ID      string `json:"id"`
		Receipt string `json:"receipt"`
	}
	err = json.Unmarshal([]byte(got.stdout), &back)
	if got.code != 0 || err != nil || back.ID != m.ID || back.Receipt == "" {
		d.Problem = fmt.Sprintf(
			"the receiver exited with %d and no receipt for %s: %s",
			got.code,
			m.ID,
			brief(got.both()),
		)
		return d
	}
	d.Delivered, d.Receipt, d.At = true, back.Receipt, time.Now().UnixMilli()
	return d
}

// watch reads the host until the switch is healthy, fails or is silent at the deadline.
func (h *host) watch(ctx context.Context, id string) (any, error) {
	lock, err := claim(h.lockPath(watches, id))
	if err != nil {
		return nil, err
	}
	if lock == nil {
		return verdict{outcomeRunning, "another process has this watch"}, nil
	}
	defer lock.Close()
	w, err := h.watchRecord(id)
	if err != nil {
		return nil, err
	}
	for w.Outcome == watchArmed {
		if _, err = os.Stat(h.path(watches, id+".disarm")); err == nil {
			w.verdict = verdict{watchTransferred, "somebody took over the recovery"}
		} else {
			if failure := h.advance(ctx, w); failure != nil {
				return nil, failure
			}
		}
		err = save(h.record(watches, id), w)
		if err != nil {
			return nil, err
		}
		if w.Outcome == watchArmed {
			err = wait(ctx, h.poll())
			if err != nil {
				return nil, err
			}
		}
	}
	return w, nil
}

// lookLimit bounds one look at the watched host and one ask of the inbox. A host that never answers must not keep the
// deadline alert from being tried.
func (h *host) lookLimit() time.Duration {
	if h.lookTime > 0 {
		return h.lookTime
	}
	return probeTimeout
}

// grace is how long the watch keeps asking the inbox after a settled outcome before it pages the owner.
func (h *host) grace() time.Duration {
	if h.GraceMillis > 0 {
		return time.Duration(h.GraceMillis) * time.Millisecond
	}
	return defaultGrace
}

// advance takes one look and, if it is time, makes one attempt to tell the owner.
func (h *host) advance(ctx context.Context, w *watchRecord) error {
	w.Sending = false
	q := w.Request
	var outcome, detail string
	verb := "status"
	var got receipt
	err := h.ask(ctx, q.Host, &got, "status", q.Operation)
	switch {
	case err != nil:
		detail = err.Error()
	case got.Operation.ID != q.Operation || got.Operation.Incident != q.Incident:
		detail = got.Reason
	default:
		if got.Joint != "" {
			verb = jointStatus
		} else if got.Outcome != "" && got.Outcome != outcomeUnknown {
			verb = commandRecover
		}
		w.Confirmed = fmt.Sprintf(
			"%s at %s: %s %s",
			q.Host,
			time.Now().UTC().Format(time.RFC3339),
			got.Outcome,
			got.Reason,
		)
		outcome, detail = got.Outcome, got.Reason
		// A controller cancellation alone says nothing about its peer.
		// Keep the original alert deadline until the coordinator confirms both.
		if got.Joint != "" && outcome == outcomeRefused && !h.pairedCancellation(ctx, &got) {
			outcome, detail = outcomeRunning, "paired cancellation unconfirmed"
		}
	}
	// Waiting only applies to an outcome that the host settled. A silent host keeps its deadline.
	waiting := false
	switch outcome {
	case outcomeHealthy, outcomeRefused:
		// A refused switch wrote nothing, and the controller is there to say so.
		w.verdict = verdict{watchDisarmed, "the switch is " + outcome}
		return nil
	case "", outcomeRunning:
		if time.Now().UnixMilli() < q.Deadline {
			return nil
		}
		outcome = outcomeUnknown
	default:
		// The controller that settled this is about to raise the same incident, so the grace is for its inbox.
		now := time.Now().UnixMilli()
		if w.Read == 0 {
			w.Read = now
		}
		waiting = now < w.Read+h.grace().Milliseconds()
	}
	return h.notify(ctx, w, waiting, outcome, detail, verb)
}

func (h *host) pairedCancellation(ctx context.Context, r *receipt) bool {
	ctx, cancel := context.WithTimeout(ctx, h.lookLimit())
	defer cancel()
	return r.Joint == jointCancelled && len(h.JointGuard) > 0 && h.siteGuard(ctx, r.Operation, "joint-cancelled") == nil
}

// The controller has a durable incident before asking for its page. The
// watch host arbitrates that request against the start of each send. The
// lock covers local records only, never the receiver or an inbox lookup.
type inboxRequest struct {
	Incident string `json:"incident"`
}

const pages = "pages"

func (h *host) inboxReceipt(id string, q inboxRequest) (*watchRecord, error) {
	if !identifier.MatchString(id) || q.Incident == "" {
		return nil, refuse("name the watch and its incident")
	}
	lock, err := claim(h.lockPath(pages, id))
	if err != nil {
		return nil, err
	}
	if lock == nil {
		return &watchRecord{verdict: verdict{outcomePending, "a send is starting"}}, nil
	}
	defer lock.Close()
	w, err := h.watchStatus(id)
	if err != nil {
		return nil, err
	}
	if w.Request.Incident != q.Incident {
		return nil, refuse("the incident does not match watch %s", id)
	}
	if w.Outcome != watchArmed || w.Sending && w.Running {
		return w, nil
	}
	// A restarted watcher must see the takeover even if it last saved
	// an armed record. Never overwrite the watch loop's own record.
	if failure := save(h.record(pages, id), q); failure != nil {
		return nil, failure
	}
	w.verdict = verdict{watchTransferred, "the controller owns the page"}
	return w, nil
}

func (h *host) beginSend(w *watchRecord) error {
	id := w.Request.ID
	lock, err := claim(h.lockPath(pages, id))
	if err != nil || lock == nil {
		// A controller checking the receipt can finish first. The next
		// pass will see its durable answer or attempt the send again.
		return err
	}
	defer lock.Close()
	var taken inboxRequest
	found, err := load(h.record(pages, id), &taken)
	if err != nil {
		return err
	}
	if found && taken.Incident == w.Request.Incident {
		w.verdict = verdict{watchTransferred, "the controller owns the page"}
		return nil
	}
	w.Sending = true
	return save(h.record(watches, id), w)
}

func (h *host) notify(ctx context.Context, w *watchRecord, waiting bool, outcome, detail, verb string) error {
	q := w.Request
	// Announce the attempt before the final inbox check. A previous failure
	// must neither mask a send in progress nor suppress the inbox between tries.
	waiting = waiting || time.Now().UnixMilli() < w.RetryAt
	if !waiting {
		if err := h.beginSend(w); err != nil || !w.Sending {
			return err
		}
		defer func() { w.Sending = false }()
	}
	if len(h.Inbox) > 0 && h.inbox(ctx, q.Incident) {
		w.verdict = verdict{watchTransferred, "Orrery's inbox has the incident"}
		return nil
	}
	if waiting {
		return nil
	}
	attempts := 0
	if w.Notification != nil {
		attempts = w.Notification.Attempts
	}
	sent := h.deliver(ctx, h.alert(w, outcome, detail, verb))
	sent.Attempts += attempts
	w.Notification = &sent
	if sent.Delivered {
		w.verdict = verdict{watchNotified, detail}
	} else {
		w.RetryAt = time.Now().Add(h.grace()).UnixMilli()
	}
	return nil
}

// inbox tells whether Orrery's inbox has the incident, within the time that one look may take.
func (h *host) inbox(ctx context.Context, incident string) bool {
	ctx, cancel := context.WithTimeout(ctx, h.lookLimit())
	defer cancel()
	return do(ctx, call{argv: join(h.Inbox, incident)}).code == 0
}

func (h *host) alert(w *watchRecord, outcome, detail, verb string) message {
	q := w.Request
	text := fmt.Sprintf("Orrery's switch on %s is %s. %s", q.Host, outcome, detail)
	if outcome == outcomeUnknown {
		text += " This does not show that a rollback is safe."
	}
	if verb != commandRecover {
		text += " Inspect the operation and consult the joint coordinator before recovery."
	}
	recovery, err := h.remote(q.Host, verb, q.Operation)
	if err != nil {
		recovery = []string{err.Error()}
	}
	return message{
		ID: q.Incident, Kind: "alert", Host: q.Host, Operation: q.Operation, Outcome: outcome,
		Text: text, Confirmed: w.Confirmed, Recovery: strings.Join(recovery, " ") + " < /dev/null",
	}
}

func (h *host) watchStatus(id string) (*watchRecord, error) {
	w, err := h.watchRecord(id)
	if err != nil {
		return nil, err
	}
	return h.watchActivity(w)
}

// A watcher saves the delivery receipt before releasing its lock. If it
// finished between our two reads, the armed snapshot is already obsolete.
func (h *host) watchActivity(w *watchRecord) (*watchRecord, error) {
	id := w.Request.ID
	running, err := claimed(h.lockPath(watches, id))
	if err != nil {
		return nil, err
	}
	if !running && w.Outcome == watchArmed {
		return h.watchRecord(id)
	}
	w.Running = running
	return w, nil
}

// watched requires a controller's switch to have a live watch elsewhere, unless its owner attends it.
func (h *host) watched(ctx context.Context, o operation) error {
	if o.Watch == nil {
		return nil
	}
	if o.Watch.Host == h.name {
		return refuse("the watch runs on the host that it watches")
	}
	var w watchRecord
	if err := h.ask(ctx, o.Watch.Host, &w, "watch-status", o.Watch.ID); err != nil {
		return refuse("the watch %s cannot be read: %s", o.Watch.ID, err)
	}
	q := w.Request
	if w.Outcome != watchArmed || !w.Running || q.Host != h.name || q.Operation != o.ID || q.Incident != o.Incident ||
		q.Deadline <= o.Deadline {
		return refuse(
			"the watch %s on %s is not armed and running for this operation until after its deadline",
			o.Watch.ID,
			o.Watch.Host,
		)
	}
	return nil
}

// disarm hands the incident to somebody who recovers it explicitly.
func (h *host) disarm(id string) (any, error) {
	if _, err := h.watchRecord(id); err != nil {
		return nil, err
	}
	if err := save(h.path(watches, id+".disarm"), verdict{Outcome: watchTransferred}); err != nil {
		return nil, err
	}
	return h.watchStatus(id)
}

// reconcile reads the outcome once the host is back. The inbox records the incident under the same ID, quietly if the
// notification was delivered.
func (h *host) reconcile(ctx context.Context, id string) (any, error) {
	// A finished watch has immutable request and delivery records. Do
	// the remote look without holding up unrelated local commands.
	w, err := h.watchRecord(id)
	if err != nil {
		return nil, err
	}
	if w.Outcome == watchArmed {
		return nil, refuse("watch %s is still armed", id)
	}
	var got receipt
	if err = h.ask(ctx, w.Request.Host, &got, "status", w.Request.Operation); errors.Is(err, errOffline) {
		return verdict{outcomeOffline, err.Error()}, nil
	}
	if err != nil {
		return nil, err
	}
	if got.Operation.ID != w.Request.Operation || got.Operation.Incident != w.Request.Incident ||
		got.Outcome == outcomeRunning {
		return verdict{outcomeRunning, "the operation has no outcome yet"}, nil
	}
	w.verdict, w.Final = verdict{watchReconciled, got.Reason}, got.Outcome
	err = save(h.record(watches, id), w)
	if err != nil {
		return nil, err
	}
	return w, nil
}
