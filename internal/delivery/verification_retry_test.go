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

func TestVerificationRetryConcurrent(t *testing.T) {
	f := submittedChange(t)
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
	if _, gap := s.verificationStatus(s.candidate("first")); gap != first.Id || next.Previous != "" {
		t.Fatalf("concurrent pass linked to %q, gap %q", next.Previous, gap)
	}
}

func TestVerificationRetryOrder(t *testing.T) {
	f := submittedChange(t)
	s := f.state(t)
	s.Environment = f.source(t.Context(), s)
	k := s.candidate("first")
	first := f.queueVerification(t, s, "initial", 0)
	first.Host = "worker"
	first.Ended, first.Observation, first.Status.Phase = first.Submitted+10000, first.Id, failed
	retry := f.queueVerification(t, s, "repeat", 0)
	if retry.Previous != first.Id || retry.Host != "" || retry.Placement.Comparison != s.agreement().Base {
		t.Error("queued repeat lost its predecessor or comparison", retry)
	}
	if ids, gap := s.verificationStatus(k); gap != "" || !slices.Equal(ids, []string{retry.Id}) {
		t.Errorf("queued repeat should keep Review open, running %v gap %q", ids, gap)
	}
	retry.Host = first.Host
	retry.Ended, retry.Observation, retry.Status.Phase = retry.Submitted, retry.Id, passed
	if _, gap := s.verificationStatus(k); gap != "" {
		t.Errorf("worker clock changed retry outcome: %s", gap)
	}
}

func TestVerificationRetryTimeout(t *testing.T) {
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
			f := submittedChange(t)
			s := f.state(t)
			s.Environment = f.source(t.Context(), s)
			first := f.queueVerification(t, s, "initial", tc.initial)
			first.Host = "worker"
			first.Ended, first.Observation, first.Status.Phase = first.Submitted, first.Id, failed
			retry := f.queueVerification(t, s, "repeat", tc.repeat)
			wantPrevious, wantGap := "", first.Id
			if tc.link {
				wantPrevious, wantGap = first.Id, ""
			}
			retry.Host = first.Host
			retry.Ended, retry.Observation, retry.Status.Phase = retry.Submitted, retry.Id, passed
			if _, gap := s.verificationStatus(s.candidate("first")); retry.Previous != wantPrevious || gap != wantGap {
				t.Errorf("previous %q, gap %q, want %q, %q", retry.Previous, gap, wantPrevious, wantGap)
			}
		})
	}
}

func TestVerificationExplicitRetry(t *testing.T) {
	f := submittedChange(t)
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
	k := s.candidate("first")
	if ids, gap := s.verificationStatus(k); gap != "" || !slices.Equal(ids, []string{retry.Id}) {
		t.Errorf("pending retry: running %v gap %q", ids, gap)
	}
	retry.Host = first.Host
	retry.Ended, retry.Observation, retry.Status.Phase = retry.Submitted, retry.Id, passed
	if _, gap := s.verificationStatus(k); gap != "" {
		t.Fatal("matching retry did not pass", gap)
	}
	if err := s.waitForCapture(w, out); err != nil || !w.Satisfied {
		t.Fatal("ended retry did not answer the wait", err)
	}
	checkVerificationMismatches(t, s, k, first, retry)
}

func checkVerificationMismatches(t *testing.T, s *state, k *v1.Candidate, first, retry *v1.CommandAttempt) {
	t.Helper()
	for name, change := range map[string]func(*v1.CommandAttempt){
		"external":        func(a *v1.CommandAttempt) { a.Schedule.External = []string{"changed"} },
		"comparison":      func(a *v1.CommandAttempt) { a.Placement.Comparison = "other" },
		"base":            func(a *v1.CommandAttempt) { a.Schedule.IncludeBase = false },
		"quiet":           func(a *v1.CommandAttempt) { a.Schedule.Quiet = true },
		"resources":       func(a *v1.CommandAttempt) { a.Schedule.Cpus++ },
		"isolation":       func(a *v1.CommandAttempt) { a.Schedule.Isolation = "other" },
		"host":            func(a *v1.CommandAttempt) { a.Host = "other" },
		"manifest":        func(a *v1.CommandAttempt) { a.Manifest.Identity = "other" },
		"uncertain":       func(a *v1.CommandAttempt) { a.Status.Phase = uncertain },
		"stopped":         func(a *v1.CommandAttempt) { a.Status.Phase = "stopped" },
		"missing receipt": func(a *v1.CommandAttempt) { a.Observation = "" },
	} {
		prior := proto.CloneOf(first)
		change(prior)
		s.Attempts[0] = prior
		if _, gap := s.verificationStatus(k); gap != first.Id {
			t.Errorf("%s cleared failure, gap %q", name, gap)
		}
	}
	s.Attempts[0] = first
	for _, arg := range []string{"[redacted]", "long [output omitted] argument"} {
		first.Manifest.Argv, retry.Manifest.Argv = []string{arg}, []string{arg}
		if _, gap := s.verificationStatus(k); gap != first.Id {
			t.Errorf("%q cleared failure", arg)
		}
	}
}
