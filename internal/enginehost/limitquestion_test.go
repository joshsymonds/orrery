package enginehost

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/accountroute"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// The accounts, directories and instants the limit question tests use are invented. lqNow is the instant the tests read as
// now, in unix seconds, and lqReset is the reset of the limit they set, ten minutes after it. lqHost is the serving host,
// and lqDir the directory its one conversation runs in.
const (
	lqNow   = 1_700_000_000
	lqReset = lqNow + 600
	lqHost  = "example-host"
	lqDir   = "/example/limited"
)

// lqClock is the synthetic clock of the limit question tests. The tests move its instant.
type lqClock struct {
	now time.Time
}

// lqReader answers what the limit questions read from the store, as the test sets it. Its standing answers are the ones
// the watcher stored in written.
type lqReader struct {
	pins     store.PinsSnapshot
	accounts []store.Account
	written  *lqAnswers
}

// PinsSnapshot answers the pins and conversations the test set, whatever host is asked for.
func (r *lqReader) PinsSnapshot(context.Context, string) (store.PinsSnapshot, error) {
	return r.pins, nil
}

// Accounts answers the accounts the test set.
func (r *lqReader) Accounts(context.Context) ([]store.Account, error) {
	return slices.Clone(r.accounts), nil
}

// LimitAnswers answers the standing answers the watcher has stored.
func (r *lqReader) LimitAnswers(context.Context) ([]store.LimitAnswer, error) {
	return slices.Clone(r.written.stored), nil
}

// lqReadings answers the usage limit readings the test sets.
type lqReadings struct {
	rows []ledger.Reading
}

// Readings answers the readings the test set.
func (r *lqReadings) Readings(context.Context) ([]ledger.Reading, error) {
	return slices.Clone(r.rows), nil
}

// lqAnswers records each answer the watcher stores.
type lqAnswers struct {
	stored []store.LimitAnswer
}

// PutLimitAnswer records answer.
func (a *lqAnswers) PutLimitAnswer(_ context.Context, answer store.LimitAnswer) error {
	a.stored = append(a.stored, answer)
	return nil
}

// lqRoute records each notice the watcher raises and each key it withdraws.
type lqRoute struct {
	raised []route.Notice
	seen   []notice.Key
}

// Notify records the notice raised.
func (r *lqRoute) Notify(_ context.Context, n route.Notice) {
	r.raised = append(r.raised, n)
}

// Changed does nothing: a limit question is not ended by a change to a pane.
func (*lqRoute) Changed(notice.Key) {}

// Seen records the key withdrawn.
func (r *lqRoute) Seen(_ context.Context, key notice.Key, _ int64) {
	r.seen = append(r.seen, key)
}

// lqFixture is one limit question test: the store reads, the readings, the answers stored, the notices raised, and the
// watcher over them, on the clock the test moves.
type lqFixture struct {
	clock     *lqClock
	reader    *lqReader
	readings  *lqReadings
	answers   *lqAnswers
	route     *lqRoute
	questions *LimitQuestions
}

// newLQFixture returns a fixture over these invented accounts. lq-limited is a subscription account of the group g-work,
// and holds lqDir, where the host's one conversation runs. lq-work is another account of g-work, lq-other is an account of
// g-other, lq-solo is a subscription account in no group, and lq-billed is a billed account in no group.
func newLQFixture(t *testing.T) *lqFixture {
	t.Helper()
	clock := &lqClock{now: time.Unix(lqNow, 0)}
	answers := &lqAnswers{}
	reader := &lqReader{
		written: answers,
		pins: store.PinsSnapshot{
			Pins:             []accountroute.Pin{{Dir: lqDir, Account: "lq-limited", Created: 1}},
			ConversationDirs: []string{lqDir},
		},
		accounts: []store.Account{
			{ID: "lq-limited", Name: "Limited work", Kind: store.KindSubscription, GroupID: "g-work"},
			{ID: "lq-work", Name: "Work", Kind: store.KindSubscription, GroupID: "g-work"},
			{ID: "lq-other", Name: "Other group", Kind: store.KindSubscription, GroupID: "g-other"},
			{ID: "lq-solo", Name: "No group", Kind: store.KindSubscription},
			{ID: "lq-billed", Name: "Billed", Kind: store.KindBilled},
		},
	}
	readings := &lqReadings{}
	route := &lqRoute{}
	questions := NewLimitQuestions(LimitQuestionsConfig{
		Host:     lqHost,
		Reader:   reader,
		Readings: readings,
		Answers:  answers,
		Route:    route,
		Now:      func() time.Time { return clock.now },
	})

	return &lqFixture{
		clock: clock, reader: reader, readings: readings, answers: answers, route: route, questions: questions,
	}
}

// lqReading returns the 5h reading account holds with status, the reset given (0 for none) and the utilization given.
func lqReading(account, status string, reset int64, utilization float64) ledger.Reading {
	reading := ledger.Reading{
		Account: account, Claim: "5h", Status: status, Utilization: &utilization, Observed: lqNow,
	}
	if reset != 0 {
		reading.Reset = &reset
	}

	return reading
}

// limitGroup sets the readings of the group g-work to a limit: lq-limited is rejected until lqReset, and lq-work is too, so
// the group has no headroom and the question about lq-limited is open.
func (f *lqFixture) limitGroup() {
	f.readings.rows = []ledger.Reading{
		lqReading("lq-limited", "rejected", lqReset, 1),
		lqReading("lq-work", "rejected", lqReset, 1),
	}
}

// lqKey is the notice key of the question about lq-limited's 5h limit at lqReset.
func lqKey() notice.Key {
	return notice.Key{Account: "lq-limited@5h@1700000600"}
}

// TestLimitQuestionRaisedOnceWhenGroupHasNoHeadroom checks that a limited account a conversation runs on, with no other
// account of its group having headroom, raises one notice keyed by the account and its reset, which names the account and
// the claim, and that a later check raises no second notice.
func TestLimitQuestionRaisedOnceWhenGroupHasNoHeadroom(t *testing.T) {
	t.Parallel()

	f := newLQFixture(t)
	f.limitGroup()
	f.questions.check(t.Context())
	f.questions.check(t.Context())

	if len(f.route.raised) != 1 {
		t.Fatalf("raised %d notices, want 1", len(f.route.raised))
	}
	if got := f.route.raised[0].Key; got != lqKey() {
		t.Fatalf("notice key = %+v, want %+v", got, lqKey())
	}
	desk, err := f.route.raised[0].Desk(t.Context())
	if err != nil {
		t.Fatalf("Desk: %v", err)
	}
	if !strings.Contains(desk.Body, "Limited work") || !strings.Contains(desk.Body, "5h") {
		t.Errorf("notice body %q does not name the account and the claim", desk.Body)
	}
	if len(f.route.seen) != 0 {
		t.Errorf("withdrew %d notices, want none", len(f.route.seen))
	}
}

// TestLimitQuestionRaisedForUngroupedAccount checks that an account in no group is asked about too, since failover never
// moves its requests.
func TestLimitQuestionRaisedForUngroupedAccount(t *testing.T) {
	t.Parallel()

	f := newLQFixture(t)
	f.reader.pins.Pins = []accountroute.Pin{{Dir: lqDir, Account: "lq-solo", Created: 1}}
	f.readings.rows = []ledger.Reading{lqReading("lq-solo", "rejected", lqReset, 1)}
	f.questions.check(t.Context())

	want := notice.Key{Account: "lq-solo@5h@1700000600"}
	if len(f.route.raised) != 1 || f.route.raised[0].Key != want {
		t.Fatalf("raised notices %+v, want one keyed %+v", f.route.raised, want)
	}
}

// TestLimitQuestionChoicesOfferAccountsFailoverMayNotTake checks the choices of the question: each billed account and each
// account of another group or of none that has headroom on the claim, marked billed where it is, and then waiting. A
// same-group account, which failover takes, and an account with no reading, which has no headroom, are offered nothing.
func TestLimitQuestionChoicesOfferAccountsFailoverMayNotTake(t *testing.T) {
	t.Parallel()

	f := newLQFixture(t)
	f.limitGroup()
	f.readings.rows = append(f.readings.rows, lqReading("lq-other", "allowed", lqReset, 0.3))
	state, err := f.questions.state(t.Context())
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	questions := accountroute.Questions(state)
	if len(questions) != 1 {
		t.Fatalf("open questions = %d, want 1", len(questions))
	}
	want := []accountroute.Choice{
		{Account: "lq-billed", Name: "Billed", Billed: true},
		{Account: "lq-other", Name: "Other group"},
		{Wait: true},
	}
	if got := questions[0].Choices; !slices.Equal(got, want) {
		t.Fatalf("choices = %+v, want %+v", got, want)
	}
}

// TestLimitQuestionChoicesOfferUngroupedAccountWithHeadroom checks that an account in no group with headroom on the claim is
// offered, since failover never moves a limited account's requests to an account of none.
func TestLimitQuestionChoicesOfferUngroupedAccountWithHeadroom(t *testing.T) {
	t.Parallel()

	f := newLQFixture(t)
	f.limitGroup()
	f.readings.rows = append(f.readings.rows, lqReading("lq-solo", "allowed", lqReset, 0.3))
	state, err := f.questions.state(t.Context())
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	questions := accountroute.Questions(state)
	if len(questions) != 1 {
		t.Fatalf("open questions = %d, want 1", len(questions))
	}
	want := []accountroute.Choice{
		{Account: "lq-billed", Name: "Billed", Billed: true},
		{Account: "lq-solo", Name: "No group"},
		{Wait: true},
	}
	if got := questions[0].Choices; !slices.Equal(got, want) {
		t.Fatalf("choices = %+v, want %+v", got, want)
	}
}

func TestLimitQuestionUnknownResetNotOffered(t *testing.T) {
	t.Parallel()

	f := newLQFixture(t)
	f.limitGroup()
	f.readings.rows = append(f.readings.rows, lqReading("lq-other", "allowed", 0, 0.3))
	f.questions.check(t.Context())
	err := f.questions.Answer(t.Context(), "lq-limited", lqReset, "lq-other")
	t.Logf("unknown reset: lq-other answer=%v, stored=%v, closed=%v", err, f.answers.stored, f.route.seen)
	if !errors.Is(err, accountroute.ErrChoiceNotOffered) || len(f.answers.stored) != 0 || len(f.route.seen) != 0 {
		t.Fatal("an unknown reset must not offer lq-other, store an answer or close the notice")
	}
}

// TestLimitQuestionNotRaisedWhileGroupHasHeadroom checks that no notice is raised while another account of the group has
// headroom on the claim, since failover then takes the requests.
func TestLimitQuestionNotRaisedWhileGroupHasHeadroom(t *testing.T) {
	t.Parallel()

	f := newLQFixture(t)
	f.readings.rows = []ledger.Reading{
		lqReading("lq-limited", "rejected", lqReset, 1),
		lqReading("lq-work", "allowed", lqReset, 0.4),
	}
	f.questions.check(t.Context())

	if len(f.route.raised) != 0 {
		t.Fatalf("raised %d notices while the group has headroom, want none", len(f.route.raised))
	}
}

// TestLimitQuestionNotRaisedWithoutConversation checks that a limited account no conversation of the host runs on raises
// no notice.
func TestLimitQuestionNotRaisedWithoutConversation(t *testing.T) {
	t.Parallel()

	f := newLQFixture(t)
	f.limitGroup()
	f.reader.pins.ConversationDirs = nil
	f.questions.check(t.Context())

	if len(f.route.raised) != 0 {
		t.Fatalf("raised %d notices with no conversation of the host, want none", len(f.route.raised))
	}
}

// TestLimitQuestionWithdrawnWhenLimitLifts checks that the notice is withdrawn once the limit's reset has passed.
func TestLimitQuestionWithdrawnWhenLimitLifts(t *testing.T) {
	t.Parallel()

	f := newLQFixture(t)
	f.limitGroup()
	f.questions.check(t.Context())
	f.clock.now = time.Unix(lqReset, 0)
	f.questions.check(t.Context())

	if !slices.Contains(f.route.seen, lqKey()) {
		t.Fatalf("withdrawn keys = %+v, want %+v", f.route.seen, lqKey())
	}
	if len(f.route.raised) != 1 {
		t.Fatalf("raised %d notices, want the one raised before the limit lifted", len(f.route.raised))
	}
}

// TestLimitQuestionWithdrawnWhenGroupGainsHeadroom checks that the notice is withdrawn once another account of the group
// has headroom on the claim, since failover then takes the requests.
func TestLimitQuestionWithdrawnWhenGroupGainsHeadroom(t *testing.T) {
	t.Parallel()

	f := newLQFixture(t)
	f.limitGroup()
	f.questions.check(t.Context())
	f.readings.rows = []ledger.Reading{
		lqReading("lq-limited", "rejected", lqReset, 1),
		lqReading("lq-work", "allowed", lqReset, 0.2),
	}
	f.questions.check(t.Context())

	if !slices.Contains(f.route.seen, lqKey()) {
		t.Fatalf("withdrawn keys = %+v, want %+v", f.route.seen, lqKey())
	}
}

// TestLimitQuestionAnswerStoresChoiceAndClosesNotice checks that an answer naming an offered account is stored under the
// question's claim and reset, closes the notice, and raises no notice again.
func TestLimitQuestionAnswerStoresChoiceAndClosesNotice(t *testing.T) {
	t.Parallel()

	f := newLQFixture(t)
	f.limitGroup()
	f.readings.rows = append(f.readings.rows, lqReading("lq-other", "allowed", lqReset, 0.3))
	f.questions.check(t.Context())
	if err := f.questions.Answer(t.Context(), "lq-limited", lqReset, "lq-other"); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	f.questions.check(t.Context())

	want := []store.LimitAnswer{{
		Account: "lq-limited", Reset: lqReset, Claim: "5h", Choice: "lq-other", Answered: lqNow,
	}}
	if !slices.Equal(f.answers.stored, want) {
		t.Fatalf("stored answers = %+v, want %+v", f.answers.stored, want)
	}
	if !slices.Contains(f.route.seen, lqKey()) {
		t.Errorf("withdrawn keys = %+v, want %+v", f.route.seen, lqKey())
	}
	if len(f.route.raised) != 1 {
		t.Errorf("raised %d notices, want the one raised before the answer", len(f.route.raised))
	}
}

// TestLimitQuestionAnswerWaitStoresWaitAndRefusesSecondAnswer checks that an answer with no account stores the wait choice,
// and that a second answer to the question, now withdrawn as answered, is refused and stores nothing.
func TestLimitQuestionAnswerWaitStoresWaitAndRefusesSecondAnswer(t *testing.T) {
	t.Parallel()

	f := newLQFixture(t)
	f.limitGroup()
	f.questions.check(t.Context())
	if err := f.questions.Answer(t.Context(), "lq-limited", lqReset, ""); err != nil {
		t.Fatalf("Answer to wait: %v", err)
	}
	err := f.questions.Answer(t.Context(), "lq-limited", lqReset, "lq-billed")

	if len(f.answers.stored) != 1 || f.answers.stored[0].Choice != accountroute.WaitChoice {
		t.Fatalf("stored answers = %+v, want one storing the wait choice", f.answers.stored)
	}
	if !slices.Contains(f.route.seen, lqKey()) {
		t.Errorf("withdrawn keys = %+v, want %+v closed by the wait", f.route.seen, lqKey())
	}
	if !errors.Is(err, accountroute.ErrQuestionWithdrawn) || !strings.Contains(err.Error(), "answered") {
		t.Fatalf("second answer = %v, want a refusal naming the answer", err)
	}
}

// TestLimitQuestionAnswerRefusedWhenWithdrawn checks that an answer to a question whose limit has lifted is refused, naming
// why, and stores nothing.
func TestLimitQuestionAnswerRefusedWhenWithdrawn(t *testing.T) {
	t.Parallel()

	f := newLQFixture(t)
	f.limitGroup()
	f.readings.rows = append(f.readings.rows, lqReading("lq-other", "allowed", lqReset, 0.3))
	f.questions.check(t.Context())
	f.clock.now = time.Unix(lqReset, 0)
	err := f.questions.Answer(t.Context(), "lq-limited", lqReset, "lq-other")

	if !errors.Is(err, accountroute.ErrQuestionWithdrawn) || !strings.Contains(err.Error(), "limit has lifted") {
		t.Fatalf("Answer = %v, want a withdrawn refusal naming the lifted limit", err)
	}
	if len(f.answers.stored) != 0 {
		t.Fatalf("stored answers = %+v after a refusal, want none", f.answers.stored)
	}
}

// TestLimitQuestionAnswerRefusedForChoiceNotOffered checks that an answer naming an account of the limited account's own
// group, which failover takes and the question does not offer, is refused and stores nothing.
func TestLimitQuestionAnswerRefusedForChoiceNotOffered(t *testing.T) {
	t.Parallel()

	f := newLQFixture(t)
	f.limitGroup()
	f.questions.check(t.Context())
	err := f.questions.Answer(t.Context(), "lq-limited", lqReset, "lq-work")

	if !errors.Is(err, accountroute.ErrChoiceNotOffered) {
		t.Fatalf("Answer = %v, want a refusal for a choice the question does not offer", err)
	}
	if len(f.answers.stored) != 0 {
		t.Fatalf("stored answers = %+v after a refusal, want none", f.answers.stored)
	}
}

// TestLimitQuestionAnswerThroughAccountsService checks the Accounts service's AnswerLimit over the engine socket: a choice
// the question does not offer is refused as InvalidArgument, an offered one is stored, and an answer to the question once it
// is answered is refused as FailedPrecondition.
func TestLimitQuestionAnswerThroughAccountsService(t *testing.T) {
	t.Parallel()

	f := newLQFixture(t)
	f.limitGroup()
	f.readings.rows = append(f.readings.rows, lqReading("lq-other", "allowed", lqReset, 0.3))
	f.questions.check(t.Context())
	client := accountTestServe(t, &Accounts{Questions: f.questions})

	_, err := client.AnswerLimit(t.Context(), connect.NewRequest(&v1.AnswerLimitRequest{
		Account: "lq-limited", Reset_: lqReset, Choice: "lq-work",
	}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("AnswerLimit of a choice not offered = %v, want InvalidArgument", err)
	}
	if _, err := client.AnswerLimit(t.Context(), connect.NewRequest(&v1.AnswerLimitRequest{
		Account: "lq-limited", Reset_: lqReset, Choice: "lq-other",
	})); err != nil {
		t.Fatalf("AnswerLimit of an offered choice: %v", err)
	}
	_, err = client.AnswerLimit(t.Context(), connect.NewRequest(&v1.AnswerLimitRequest{
		Account: "lq-limited", Reset_: lqReset, Choice: "lq-other",
	}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("AnswerLimit of an answered question = %v, want FailedPrecondition", err)
	}
	if len(f.answers.stored) != 1 || f.answers.stored[0].Choice != "lq-other" {
		t.Fatalf("stored answers = %+v, want one storing lq-other", f.answers.stored)
	}
}
