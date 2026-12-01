package gateway_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/accountroute"
	"github.com/joshsymonds/orrery/internal/gateway"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

// limitQuestionReset is the reset of the limit the limit question tests set on work-1: ten minutes after failoverNow.
const limitQuestionReset = failoverNow + 600

// newLimitQuestionFixture returns a failover fixture whose route registry is failoverSnapshot with the standing answers
// given. Its readings are rows, read at Load, and its clock stands at failoverNow.
func newLimitQuestionFixture(t *testing.T, answers []store.LimitAnswer, rows ...ledger.Reading) *failoverFixture {
	t.Helper()

	snapshot := failoverSnapshot()
	snapshot.LimitAnswers = answers
	upstream := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	readings := &failoverReadings{}
	readings.set(rows...)
	clock := &failoverClock{reloadClock: newReloadClock(), at: time.Unix(failoverNow, 0)}
	recorder := &recordingLedger{}
	gw, err := gateway.New(gateway.Config{
		Routes:            fakeRoutes{snapshot: snapshot},
		Ledger:            recorder,
		Readings:          readings,
		Clock:             clock,
		Interval:          reloadInterval,
		AnthropicUpstream: upstream.url(),
		Logger:            discardLogger(),
	})
	if err != nil {
		t.Fatalf("New() = %v", err)
	}
	if err := gw.Load(t.Context()); err != nil {
		t.Fatalf("Load() = %v", err)
	}

	return &failoverFixture{
		t:        t,
		gw:       gw,
		readings: readings,
		clock:    clock,
		upstream: upstream,
		ledger:   recorder,
	}
}

// TestLimitQuestionAnswerRunsLimitedDirectoryOnChosenAccount checks that a standing answer to work-1's limit at its reset
// runs the requests of work-1's directory on the answer's choice, with the reason the answer records, even though failover
// would have moved them to work-2.
func TestLimitQuestionAnswerRunsLimitedDirectoryOnChosenAccount(t *testing.T) {
	t.Parallel()

	answer := store.LimitAnswer{
		Account: "work-1", Reset: limitQuestionReset, Claim: "5h", Choice: "other", Answered: failoverNow,
	}
	f := newLimitQuestionFixture(t, []store.LimitAnswer{answer},
		failoverLimit("work-1", "5h", 600),
		failoverHeadroom("work-2", "5h", 0.6),
	)

	if got := f.serve(failoverSessionW1, ""); got != bearer("other") {
		t.Fatalf("upstream Authorization = %q; want the token of other, the answer's choice", got)
	}
	f.requireRow("other", "work-1", fmt.Sprintf("answer 5h until %d", limitQuestionReset))
}

// TestLimitQuestionWaitKeepsLimitedDirectoryOnItsAccount checks that a standing answer that waits keeps work-1's requests
// on work-1 while its limit holds, though failover would move them to work-2, and records no reason.
func TestLimitQuestionWaitKeepsLimitedDirectoryOnItsAccount(t *testing.T) {
	t.Parallel()

	f := newLimitQuestionFixture(t,
		[]store.LimitAnswer{
			{
				Account:  "work-1",
				Reset:    limitQuestionReset,
				Claim:    "5h",
				Choice:   accountroute.WaitChoice,
				Answered: failoverNow,
			},
		},
		failoverLimit("work-1", "5h", 600),
		failoverHeadroom("work-2", "5h", 0.6),
	)

	if got := f.serve(failoverSessionW1, ""); got != bearer("work-1") {
		t.Fatalf("upstream Authorization = %q; want the token of work-1, which waits", got)
	}
	f.requireRow("work-1", "work-1", "")
}

// TestLimitQuestionAnswerEndsWhenLimitLifts checks that a standing answer serves work-1's directory on the answer's choice
// only while the limit holds: once the limit's reset has passed, the requests go back to work-1 and record no reason.
func TestLimitQuestionAnswerEndsWhenLimitLifts(t *testing.T) {
	t.Parallel()

	f := newLimitQuestionFixture(t,
		[]store.LimitAnswer{{
			Account: "work-1", Reset: limitQuestionReset, Claim: "5h", Choice: "other", Answered: failoverNow,
		}},
		failoverLimit("work-1", "5h", 600),
		failoverHeadroom("work-2", "5h", 0.6),
	)
	f.clock.at = time.Unix(limitQuestionReset, 0)

	if got := f.serve(failoverSessionW1, ""); got != bearer("work-1") {
		t.Fatalf("upstream Authorization = %q; want the token of work-1 once its limit has lifted", got)
	}
	f.requireRow("work-1", "work-1", "")
}

// TestLimitQuestionAnswerForAnotherResetDoesNotApply checks that an answer to a limit at another reset does not cover the
// limit work-1 is under now, so failover moves the requests as it would without any answer.
func TestLimitQuestionAnswerForAnotherResetDoesNotApply(t *testing.T) {
	t.Parallel()

	f := newLimitQuestionFixture(t,
		[]store.LimitAnswer{{
			Account: "work-1", Reset: limitQuestionReset + 300, Claim: "5h", Choice: "other", Answered: failoverNow,
		}},
		failoverLimit("work-1", "5h", 600),
		failoverHeadroom("work-2", "5h", 0.6),
		failoverHeadroom("work-3", "5h", 0.9),
	)

	if got := f.serve(failoverSessionW1, ""); got != bearer("work-2") {
		t.Fatalf("upstream Authorization = %q; want the token of work-2, failover's choice", got)
	}
	f.requireRow("work-2", "work-1", fmt.Sprintf("failover 5h until %d", limitQuestionReset))
}
