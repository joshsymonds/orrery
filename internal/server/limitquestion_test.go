package server

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/accountroute"
	"github.com/joshsymonds/orrery/internal/enginehost"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/llmroutes"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The accounts, directories and instants the limit question tests use are invented. limitTestNow is the instant the tests
// read as now, in unix seconds, and limitTestReset the reset of the limit they set, ten minutes after it. limitTestHost is
// the serving host, whose one conversation runs in limitTestDir, which work-1 holds by a pin.
const (
	limitTestNow   = 1_700_000_000
	limitTestReset = limitTestNow + 600
	limitTestHost  = "example-host"
	limitTestDir   = "/example/work-1"
)

// limitTestClock is the synthetic clock of the limit question tests. Now reads its fixed instant, and no wait it begins
// ever fires.
type limitTestClock struct {
	now time.Time
}

// Now answers the instant the clock holds.
func (c limitTestClock) Now() time.Time {
	return c.now
}

// After returns a channel that never receives.
func (limitTestClock) After(time.Duration) <-chan time.Time {
	return make(chan time.Time)
}

// limitTestRouter is the notice route the engine's watcher raises its notices through. The serve tests judge answers and
// read questions, and raise no notice they look at, so the route keeps nothing.
type limitTestRouter struct{}

// Notify keeps nothing.
func (limitTestRouter) Notify(context.Context, route.Notice) {}

// Changed keeps nothing.
func (limitTestRouter) Changed(notice.Key) {}

// Seen keeps nothing.
func (limitTestRouter) Seen(context.Context, notice.Key, int64) {}

// limitTestMeteredSeat is the metered inject seat the billed account of the limit question tests names.
const limitTestMeteredSeat = "seat-limit-metered"

// limitTestRegistry returns the route registry the limit question tests store: a forward seat, the context that sends
// through it, and the metered inject seat the billed account names. Every seat is invented.
func limitTestRegistry() llmroutes.Registry {
	return llmroutes.Registry{
		DefaultContext: "ctx-limit",
		Seats: []llmroutes.Seat{
			{ID: "seat-limit-forward", AuthMode: llmroutes.AuthForward, Upstream: llmroutes.AnthropicUpstream},
			{
				ID: limitTestMeteredSeat, AuthMode: llmroutes.AuthInject, Upstream: "https://models.example.test",
				Model: "example-model", Billing: "metered", APIKeyEnvFile: "EXAMPLE_API_KEY",
			},
		},
		Contexts: []llmroutes.Context{{ID: "ctx-limit", DefaultSeat: "seat-limit-forward"}},
	}
}

// limitTestSetup is one limit question test's serve: the store the accounts and pins are written to, the ledger the
// readings are written to, and the Accounts client of the serve over both, with the engine's Accounts service behind it.
type limitTestSetup struct {
	t        *testing.T
	ctx      context.Context
	path     string
	ledger   *ledger.Ledger
	accounts orreryv1connect.AccountsClient
}

// newLimitTestSetup returns a limitTestSetup over a store with the accounts below, a ledger beside it, and an engine
// Accounts service that judges questions at limitTestNow. work-1 and work-2 are subscription accounts of the group g-work,
// other is a subscription account of g-other, and billed is a billed account. work-1 holds limitTestDir, where the host's
// one conversation runs.
func newLimitTestSetup(t *testing.T) limitTestSetup {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close store: %v", err)
		}
	})

	if err := st.ReplaceRoutes(ctx, limitTestRegistry()); err != nil {
		t.Fatalf("ReplaceRoutes: %v", err)
	}
	for _, id := range []string{"work-1", "work-2", "other"} {
		if _, err := st.AddAccount(ctx, store.NewAccount{
			ID: id, Name: id, Provider: "anthropic", Token: "example-token-" + id, Created: 1,
		}); err != nil {
			t.Fatalf("AddAccount %s: %v", id, err)
		}
	}
	if _, err := st.AddAccount(ctx, store.NewAccount{
		ID: "billed", Name: "billed", Provider: "anthropic", Seat: limitTestMeteredSeat, Created: 1,
	}); err != nil {
		t.Fatalf("AddAccount billed: %v", err)
	}
	for _, group := range []store.NewAccountGroup{
		{ID: "g-work", Name: "Work", Colour: "green"},
		{ID: "g-other", Name: "Other", Colour: "blue"},
	} {
		if _, err := st.AddAccountGroup(ctx, group); err != nil {
			t.Fatalf("AddAccountGroup %s: %v", group.ID, err)
		}
	}
	for account, group := range map[string]string{"work-1": "g-work", "work-2": "g-work", "other": "g-other"} {
		if _, err := st.SetAccountGroup(ctx, account, group); err != nil {
			t.Fatalf("SetAccountGroup %s: %v", account, err)
		}
	}
	if _, err := st.PutPin(ctx, accountroute.Pin{Dir: limitTestDir, Account: "work-1", Created: 1}, ""); err != nil {
		t.Fatalf("PutPin: %v", err)
	}
	conversation := store.EngineAdd{
		ID:    "example-session-work-1",
		Dir:   limitTestDir,
		State: "waiting",
		Host:  limitTestHost,
	}
	if err := st.ApplyEngine(ctx, []store.EngineOp{conversation}, time.Unix(limitTestNow, 0)); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}

	led, err := ledger.Open(ctx, ledger.Path(path))
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := led.Close(); err != nil {
			t.Errorf("Close ledger: %v", err)
		}
	})

	engine := limitTestEngine(t, st, path)
	clock := limitTestClock{now: time.Unix(limitTestNow, 0)}
	mux := http.NewServeMux()
	accountsPath, accountsService := newAccountsHandler(
		store.NewReader(path), limitTestHost, ledger.NewReader(ledger.Path(path)), engine, 0, rpcretry.Clock(clock),
	)
	mux.Handle(accountsPath, accountsService)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	return limitTestSetup{
		t:        t,
		ctx:      ctx,
		path:     path,
		ledger:   led,
		accounts: orreryv1connect.NewAccountsClient(srv.Client(), srv.URL),
	}
}

// limitTestEngine serves the engine's Accounts service over st and path on a loopback listener, with the questions the
// watcher judges at limitTestNow, and returns the client that calls it. The server stops at cleanup.
func limitTestEngine(t *testing.T, st *store.Store, path string) enginev1connect.AccountsClient {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	questions := enginehost.NewLimitQuestions(enginehost.LimitQuestionsConfig{
		Host:     limitTestHost,
		Reader:   store.NewReader(path),
		Readings: ledger.NewReader(ledger.Path(path)),
		Answers:  st,
		Route:    limitTestRouter{},
		Now:      func() time.Time { return time.Unix(limitTestNow, 0) },
	})
	accounts := &enginehost.Accounts{
		Store:     st,
		Now:       func() time.Time { return time.Unix(limitTestNow, 0) },
		Questions: questions,
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- enginehost.ServeWith(ctx, ln, enginehost.ServeConfig{Accounts: accounts}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ServeWith: %v", err)
		}
	})

	return enginev1connect.NewAccountsClient(http.DefaultClient, "http://"+ln.Addr().String())
}

// recordLimitReading writes a request of account that ran at limitTestNow less a hundred seconds, and reports its 5h claim
// with status, utilization and the reset given.
func (s limitTestSetup) recordLimitReading(account, status string, utilization float64, reset int64) {
	s.t.Helper()
	id, err := s.ledger.Start(s.ctx, ledger.Start{
		Account: account, Seat: "example-seat", Context: "main", RequestedModel: "example-model",
		Directory: limitTestDir, ResolvedAccount: account, StartedAt: limitTestNow - 100,
	})
	if err != nil {
		s.t.Fatalf("ledger Start: %v", err)
	}
	claim := ledger.Claim{Name: "5h", Status: status, Utilization: new(utilization), Reset: new(reset)}
	if err := s.ledger.Finish(s.ctx, id, ledger.Finish{
		CompletedAt: limitTestNow - 100, ResolvedModel: "example-model", Claims: []ledger.Claim{claim},
	}); err != nil {
		s.t.Fatalf("ledger Finish: %v", err)
	}
}

// limitWork1 writes the readings of a limit on work-1 at limitTestReset, with work-2 limited too, so the group has no
// headroom, and other with headroom on the claim.
func (s limitTestSetup) limitWork1() {
	s.recordLimitReading("work-1", "rejected", 1, limitTestReset)
	s.recordLimitReading("work-2", "rejected", 1, limitTestReset)
	s.recordLimitReading("other", "allowed", 0.3, limitTestReset)
}

// TestLimitQuestionListsOpenQuestionWithChoicesThroughServe checks that LimitQuestions answers the open question about
// work-1's limit, with the billed account marked billed, the other account of another group that has headroom, and then
// waiting, and that work-2, the other account of work-1's own group, is offered nothing.
func TestLimitQuestionListsOpenQuestionWithChoicesThroughServe(t *testing.T) {
	t.Parallel()

	s := newLimitTestSetup(t)
	s.limitWork1()
	listed, err := s.accounts.LimitQuestions(s.ctx, connect.NewRequest(&orreryv1.AccountsLimitQuestionsRequest{}))
	if err != nil {
		t.Fatalf("LimitQuestions: %v", err)
	}
	want := &orreryv1.LimitQuestion{
		Account: "work-1", Claim: "5h", Reset_: limitTestReset,
		Choices: []*orreryv1.LimitChoice{
			{Id: "billed", Account: "billed", Billed: true},
			{Id: "other", Account: "other"},
			{Wait: true},
		},
	}
	questions := listed.Msg.GetQuestions()
	if len(questions) != 1 || !proto.Equal(questions[0], want) {
		t.Fatalf("LimitQuestions = %v, want one question %v", questions, want)
	}
}

// TestLimitQuestionAnswerStoredAndWithdrawnThroughServe checks that AnswerLimit forwards an offered choice to the engine,
// which stores it, and that the question is then no longer listed.
func TestLimitQuestionAnswerStoredAndWithdrawnThroughServe(t *testing.T) {
	t.Parallel()

	s := newLimitTestSetup(t)
	s.limitWork1()
	if _, err := s.accounts.AnswerLimit(s.ctx, connect.NewRequest(&orreryv1.AccountsAnswerLimitRequest{
		Account: "work-1", Reset_: limitTestReset, Choice: "other",
	})); err != nil {
		t.Fatalf("AnswerLimit: %v", err)
	}

	listed, err := s.accounts.LimitQuestions(s.ctx, connect.NewRequest(&orreryv1.AccountsLimitQuestionsRequest{}))
	if err != nil {
		t.Fatalf("LimitQuestions: %v", err)
	}
	if len(listed.Msg.GetQuestions()) != 0 {
		t.Fatalf("LimitQuestions after the answer = %v, want none", listed.Msg.GetQuestions())
	}
	answers, err := store.NewReader(s.path).LimitAnswers(s.ctx)
	if err != nil {
		t.Fatalf("LimitAnswers: %v", err)
	}
	if len(answers) != 1 || answers[0].Account != "work-1" || answers[0].Reset != limitTestReset ||
		answers[0].Claim != "5h" || answers[0].Choice != "other" {
		t.Fatalf("stored answers = %+v, want the answer of other to work-1's 5h limit", answers)
	}
}

// TestLimitQuestionWaitStoredAndClosedThroughServe checks that AnswerLimit with no choice stores the wait choice for
// work-1's limit, and that the question is then no longer listed.
func TestLimitQuestionWaitStoredAndClosedThroughServe(t *testing.T) {
	t.Parallel()

	s := newLimitTestSetup(t)
	s.limitWork1()
	if _, err := s.accounts.AnswerLimit(s.ctx, connect.NewRequest(&orreryv1.AccountsAnswerLimitRequest{
		Account: "work-1", Reset_: limitTestReset,
	})); err != nil {
		t.Fatalf("AnswerLimit to wait: %v", err)
	}

	listed, err := s.accounts.LimitQuestions(s.ctx, connect.NewRequest(&orreryv1.AccountsLimitQuestionsRequest{}))
	if err != nil {
		t.Fatalf("LimitQuestions: %v", err)
	}
	if len(listed.Msg.GetQuestions()) != 0 {
		t.Fatalf("LimitQuestions after the wait = %v, want none", listed.Msg.GetQuestions())
	}
	answers, err := store.NewReader(s.path).LimitAnswers(s.ctx)
	if err != nil {
		t.Fatalf("LimitAnswers: %v", err)
	}
	if len(answers) != 1 || answers[0].Choice != accountroute.WaitChoice {
		t.Fatalf("stored answers = %+v, want one storing the wait choice", answers)
	}
}

// TestLimitQuestionAnswerRefusedWhenWithdrawnThroughServe checks that an answer to a limit that is not open, here one at
// another reset, is refused as FailedPrecondition, naming why, and stores nothing.
func TestLimitQuestionAnswerRefusedWhenWithdrawnThroughServe(t *testing.T) {
	t.Parallel()

	s := newLimitTestSetup(t)
	s.limitWork1()
	_, err := s.accounts.AnswerLimit(s.ctx, connect.NewRequest(&orreryv1.AccountsAnswerLimitRequest{
		Account: "work-1", Reset_: limitTestReset + 60, Choice: "other",
	}))

	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "limit has lifted") {
		t.Fatalf("AnswerLimit to a withdrawn question = %v, want FailedPrecondition naming the lifted limit", err)
	}
	answers, err := store.NewReader(s.path).LimitAnswers(s.ctx)
	if err != nil {
		t.Fatalf("LimitAnswers: %v", err)
	}
	if len(answers) != 0 {
		t.Fatalf("stored answers = %+v after a refusal, want none", answers)
	}
}
