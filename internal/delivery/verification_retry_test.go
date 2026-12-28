package delivery

import (
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func (f *captureFixture) queueVerification(t *testing.T, s *state, id string, seconds int64) *v1.CommandAttempt {
	t.Helper()
	check := &v1.Capture{
		Revision: "first", Argv: []string{"check"},
		Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 1, IncludeBase: true, Seconds: seconds},
	}
	req := &v1.ActRequest{OperationId: id, Action: &v1.ActRequest_Capture{Capture: check}}
	out := new(v1.ActResponse)
	if err := f.observe(t.Context(), s, s.invocation(engineer), req, out); err != nil {
		t.Fatal(err)
	}
	return out.Attempt
}

// Each case loads a fresh copy of the submitted Design. Attempts stay in
// that copy and write their orders under independent execution IDs.
func TestVerificationRetry(t *testing.T) {
	f := submittedChange(t)
	t.Run("concurrent", f.concurrentVerification)
	t.Run("order", f.retryOrder)
	t.Run("timeout", f.retryTimeout)
	t.Run("explicit", f.explicitRetry)
}

func (f *captureFixture) concurrentVerification(t *testing.T) {
	s := f.state(t)
	s.Environment = f.source(t.Context(), s)
	first := f.queueVerification(t, s, "initial", 0)
	next := f.queueVerification(t, s, "parallel", 0)
	// The receipt arrived after submission but before placement. On the
	// worker's clock, the failure could appear to predate the second order.
	first.Host = "worker"
	first.Ended, first.Observation, first.Status.Phase = next.Submitted-1, first.Id, failed
	o, err := readRecord[order](f.spool(next), orderFile)
	if err != nil {
		t.Fatal(err)
	}
	r := &fleet.Reservation{Host: first.Host, LaunchedAt: f.now()}
	if err := f.adopt(t.Context(), s, next, o, r); err != nil {
		t.Fatal(err)
	}
	next.Ended, next.Observation, next.Status.Phase = next.Started, next.Id, passed
	if !verificationFailure(first) || next.Previous != "" {
		t.Fatal("concurrent pass replaced a failure", first, next)
	}
}

func (f *captureFixture) retryOrder(t *testing.T) {
	s := f.state(t)
	s.Environment = f.source(t.Context(), s)
	first := f.queueVerification(t, s, "initial", 0)
	first.Host = "worker"
	first.Ended, first.Observation, first.Status.Phase = first.Submitted+10000, first.Id, failed
	retry := f.queueVerification(t, s, "repeat", 0)
	if retry.Previous != first.Id || retry.Host != "" || retry.Placement.Comparison != s.agreement().Base {
		t.Error("queued repeat lost its predecessor or comparison", retry)
	}
	o, err := readRecord[order](f.spool(retry), orderFile)
	if err != nil || len(o.Request.Hosts) != 0 {
		t.Fatal("independent capture pinned to failed worker", o, err)
	}
	retry.Host = "alternate"
	if sameVerification(first, retry) {
		t.Error("alternate worker discharged failure")
	}
	retry.Host = first.Host
	retry.Ended, retry.Observation, retry.Status.Phase = retry.Submitted, retry.Id, passed
	if !sameVerification(first, retry) || !verificationFailure(first) || retry.Previous != first.Id {
		t.Fatal("lost failed attempt or its matching retry", first, retry)
	}
}

func (f *captureFixture) retryTimeout(t *testing.T) {
	for _, tc := range []struct {
		name            string
		initial, repeat int64
		link            bool
	}{
		{"explicit default", 0, 3600, true},
		{"implicit default", 3600, 0, true},
		{"changed limit", 0, 3601, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := f.state(t)
			s.Environment = f.source(t.Context(), s)
			first := f.queueVerification(t, s, "initial", tc.initial)
			first.Host = "worker"
			first.Ended, first.Observation, first.Status.Phase = first.Submitted, first.Id, failed
			retry := f.queueVerification(t, s, "repeat", tc.repeat)
			wantPrevious := ""
			if tc.link {
				wantPrevious = first.Id
			}
			retry.Host = first.Host
			retry.Ended, retry.Observation, retry.Status.Phase = retry.Submitted, retry.Id, passed
			if retry.Previous != wantPrevious || sameVerification(first, retry) != tc.link {
				t.Errorf("previous %q, want %q", retry.Previous, wantPrevious)
			}
		})
	}
}

func (f *captureFixture) explicitRetry(t *testing.T) {
	s := f.state(t)
	s.Environment = f.source(t.Context(), s)
	e := s.invocation(engineer)
	first := f.queueVerification(t, s, "initial", 0)
	out := new(v1.ActResponse)
	first.Host = "worker"
	first.Ended, first.Observation, first.Status.Phase = first.Submitted, first.Id, failed
	m := &v1.ActRequest{OperationId: "retry", Action: &v1.ActRequest_RetryAttempt{RetryAttempt: first.Id}}
	if err := f.retryAttempt(t.Context(), s, e, m, out); err != nil {
		t.Fatal(err)
	}
	retry := out.Attempt
	if retry.Previous != first.Id || retry.Placement.Comparison != s.agreement().Base {
		t.Fatal(retry)
	}
	w := &v1.Dependency{Recipient: e.Id, Reason: &v1.Signal{Event: captureEvent + retry.Id}}
	if err := s.waitForCapture(w, out); err != nil {
		t.Error(err)
	}
	f.checkRetryOrder(t, first, retry)
	retry.Host = first.Host
	retry.Ended, retry.Observation, retry.Status.Phase = retry.Submitted, retry.Id, passed
	if !sameVerification(first, retry) || !verificationFailure(first) || retry.Previous != first.Id {
		t.Fatal("lost failed attempt or its matching retry", first, retry)
	}
	if err := s.waitForCapture(w, out); err != nil || !w.Satisfied {
		t.Fatal("ended retry did not answer the wait", err)
	}
	checkVerificationMismatches(t, first, retry)
}

// Review owns the verdict. Inspect the actual dispatch constraint on
// explicit retries while the worker has yet to be assigned.
func (f *captureFixture) checkRetryOrder(t *testing.T, first, retry *v1.CommandAttempt) {
	t.Helper()
	o, err := readRecord[order](f.spool(retry), orderFile)
	if err != nil {
		t.Fatal(err)
	}
	if retry.Ended != 0 || !sameVerification(first, retry) || !slices.Equal(o.Request.Hosts, []string{first.Host}) {
		t.Fatal("queued retry lost its host constraint", retry, o.Request.Hosts)
	}
}

func checkVerificationMismatches(t *testing.T, first, retry *v1.CommandAttempt) {
	t.Helper()
	for name, change := range map[string]func(*v1.CommandAttempt){
		"external":        func(a *v1.CommandAttempt) { a.Schedule.External = []string{"changed"} },
		"comparison":      func(a *v1.CommandAttempt) { a.Placement.Comparison = "other" },
		"base":            func(a *v1.CommandAttempt) { a.Schedule.IncludeBase = false },
		"quiet":           func(a *v1.CommandAttempt) { a.Schedule.Quiet = true },
		"resources":       func(a *v1.CommandAttempt) { a.Schedule.Cpus++ },
		"isolation":       func(a *v1.CommandAttempt) { a.Schedule.Isolation = "other" },
		"host":            func(a *v1.CommandAttempt) { a.Host = "other" },
		"revision":        func(a *v1.CommandAttempt) { a.Manifest.Revision = "other" },
		"directory":       func(a *v1.CommandAttempt) { a.Manifest.Directory = "other" },
		"environment":     func(a *v1.CommandAttempt) { a.Manifest.Environment = "other" },
		"arguments":       func(a *v1.CommandAttempt) { a.Manifest.Argv = []string{"other"} },
		"uncertain":       func(a *v1.CommandAttempt) { a.Status.Phase = uncertain },
		"stopped":         func(a *v1.CommandAttempt) { a.Status.Phase = "stopped" },
		"missing receipt": func(a *v1.CommandAttempt) { a.Observation = "" },
	} {
		prior := proto.CloneOf(first)
		change(prior)
		if verificationFailure(prior) && sameVerification(prior, retry) {
			t.Errorf("%s matched a different failure", name)
		}
	}
	for _, arg := range []string{"[redacted]", "long [output omitted] argument"} {
		first.Manifest.Argv, retry.Manifest.Argv = []string{arg}, []string{arg}
		if verificationFailure(first) {
			t.Errorf("%q allowed automatic retry", arg)
		}
	}
}
