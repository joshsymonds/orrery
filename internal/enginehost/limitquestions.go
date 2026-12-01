package enginehost

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/accountroute"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// limitQuestionEvery is how long the limit questions wait between checks when nothing wakes them. A limit that lifts, or a
// group that gains headroom, is seen within it, since the readings change without a change to the store.
const limitQuestionEvery = time.Minute

// limitQuestionState is the state of a limit question's notice, on the desk and the phone.
const limitQuestionState = "limited"

// limitQuestionTitle is the desk title and the push project of a limit question's notice.
const limitQuestionTitle = "account limit"

// LimitQuestionReader reads what the limit questions are judged from: the pins, the default account and the conversation
// directories of the host, the stored accounts, and the standing answers. *store.Reader satisfies it.
type LimitQuestionReader interface {
	PinsSnapshot(ctx context.Context, host string) (store.PinsSnapshot, error)
	Accounts(ctx context.Context) ([]store.Account, error)
	LimitAnswers(ctx context.Context) ([]store.LimitAnswer, error)
}

// LimitQuestionReadings reads the usage limit readings the questions judge limits by. *ledger.Reader satisfies it.
type LimitQuestionReadings interface {
	Readings(ctx context.Context) ([]ledger.Reading, error)
}

// LimitAnswerWriter stores the owner's answers to limit questions. *store.Store satisfies it.
type LimitAnswerWriter interface {
	PutLimitAnswer(ctx context.Context, answer store.LimitAnswer) error
}

// LimitQuestionsConfig configures LimitQuestions. Host is the orrery name of the serving host, whose conversations the
// questions are raised for. Reader and Readings say what the questions are judged from, and Answers stores each answer.
// Route receives the notices. Now is the clock, and NewTimer arms the wait before each check. A nil Now is time.Now, a nil
// NewTimer wraps time.NewTimer, and a nil Logger discards.
type LimitQuestionsConfig struct {
	Host     string
	Reader   LimitQuestionReader
	Readings LimitQuestionReadings
	Answers  LimitAnswerWriter
	Route    Router
	Now      func() time.Time
	NewTimer func(time.Duration) (<-chan time.Time, func() bool)
	Logger   *slog.Logger
}

// LimitQuestions raises the owner's question about each limited account that a conversation of the host runs on, when
// failover has no account in its group to take its requests. It notices each open question once, under the key
// <account id>@<claim>@<reset>, and withdraws the notice once the question is no longer open: its limit lifts, its group
// gains headroom, or the owner answers it. A check runs at start and then once each limitQuestionEvery.
type LimitQuestions struct {
	cfg LimitQuestionsConfig
	// mu serializes a check with an answer, so each judges the store as the other has left it, and guards noticed.
	mu sync.Mutex
	// noticed holds the key of each question whose notice is raised and not yet withdrawn.
	noticed map[string]bool
}

// NewLimitQuestions returns a LimitQuestions for cfg, with the defaults cfg leaves nil.
func NewLimitQuestions(cfg LimitQuestionsConfig) *LimitQuestions {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.NewTimer == nil {
		cfg.NewTimer = func(d time.Duration) (<-chan time.Time, func() bool) {
			timer := time.NewTimer(d)
			return timer.C, timer.Stop
		}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &LimitQuestions{cfg: cfg, noticed: make(map[string]bool)}
}

// Run checks at start, then each time its timer fires, until ctx ends.
func (q *LimitQuestions) Run(ctx context.Context) {
	for {
		q.check(ctx)
		fire, stop := q.cfg.NewTimer(limitQuestionEvery)
		select {
		case <-ctx.Done():
			stop()
			return
		case <-fire:
		}
		stop()
	}
}

// check judges the questions now. It raises the notice of each open question not yet noticed, and withdraws the notice of
// each noticed question that is no longer open. A failed read is logged, and changes no notice.
func (q *LimitQuestions) check(ctx context.Context) {
	q.mu.Lock()
	defer q.mu.Unlock()
	state, err := q.state(ctx)
	if err != nil {
		q.cfg.Logger.ErrorContext(ctx, "read limit questions", "error", err)
		return
	}
	open := make(map[string]bool)
	for _, question := range accountroute.Questions(state) {
		key := question.Key()
		open[key] = true
		if !q.noticed[key] {
			q.cfg.Route.Notify(ctx, limitQuestionNotice(question))
			q.noticed[key] = true
		}
	}
	for _, key := range slices.Sorted(maps.Keys(q.noticed)) {
		if !open[key] {
			q.withdraw(ctx, key, state.Now)
		}
	}
}

// Answer carries out the owner's answer to the question about account's limit at reset. choice is an account id, or empty to
// wait. The answer is stored under the question's claim and closes the question's notice. An answer to a question that is not
// open, or that does not offer choice, stores nothing: the error then matches accountroute.ErrQuestionWithdrawn or
// accountroute.ErrChoiceNotOffered, and names why.
func (q *LimitQuestions) Answer(ctx context.Context, account string, reset int64, choice string) error {
	if choice == "" {
		choice = accountroute.WaitChoice
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	state, err := q.state(ctx)
	if err != nil {
		return fmt.Errorf("read limit questions: %w", err)
	}
	question, err := accountroute.CheckAnswer(state, account, reset, choice)
	if err != nil {
		return fmt.Errorf("check limit answer: %w", err)
	}
	if err = q.cfg.Answers.PutLimitAnswer(ctx, store.LimitAnswer{
		Account: account, Reset: reset, Claim: question.Claim, Choice: choice, Answered: state.Now,
	}); err != nil {
		return fmt.Errorf("store limit answer: %w", err)
	}
	if key := question.Key(); q.noticed[key] {
		q.withdraw(ctx, key, state.Now)
	}

	return nil
}

// withdraw ends the notice of the question under key, and forgets it.
func (q *LimitQuestions) withdraw(ctx context.Context, key string, now int64) {
	q.cfg.Route.Seen(ctx, notice.Key{Account: key}, now)
	delete(q.noticed, key)
}

// state reads what the questions are judged from, at the clock's instant. The conversations are those of the host.
func (q *LimitQuestions) state(ctx context.Context) (accountroute.LimitState, error) {
	snap, err := q.cfg.Reader.PinsSnapshot(ctx, q.cfg.Host)
	if err != nil {
		return accountroute.LimitState{}, fmt.Errorf("read pins and conversations: %w", err)
	}
	accounts, err := q.cfg.Reader.Accounts(ctx)
	if err != nil {
		return accountroute.LimitState{}, fmt.Errorf("read accounts: %w", err)
	}
	answers, err := q.cfg.Reader.LimitAnswers(ctx)
	if err != nil {
		return accountroute.LimitState{}, fmt.Errorf("read limit answers: %w", err)
	}
	readings, err := q.cfg.Readings.Readings(ctx)
	if err != nil {
		return accountroute.LimitState{}, fmt.Errorf("read limit readings: %w", err)
	}

	return accountroute.LimitState{
		Members:       store.LimitMembers(accounts),
		Pins:          snap.Pins,
		Default:       snap.Default,
		Conversations: snap.ConversationDirs,
		Readings:      readings,
		Answers:       store.LimitAnswerRoutes(answers),
		Now:           q.cfg.Now().Unix(),
	}, nil
}

// limitQuestionNotice is the notice that asks the owner about question.
func limitQuestionNotice(question accountroute.Question) route.Notice {
	body := limitQuestionBody(question)
	return route.Notice{
		Key:   notice.Key{Account: question.Key()},
		State: limitQuestionState,
		Desk: func(context.Context) (deskstream.Notice, error) {
			return deskstream.Notice{State: limitQuestionState, Title: limitQuestionTitle, Body: body}, nil
		},
		Push: func(context.Context) (push.Notification, error) {
			return push.Notification{
				Project: limitQuestionTitle, State: protocol.State(limitQuestionState), Summary: body,
			}, nil
		},
	}
}

// limitQuestionBody names the account, the claim it is limited on and that claim's reset in RFC 3339 UTC, and says what the
// owner is asked. It names no token.
func limitQuestionBody(question accountroute.Question) string {
	reset := time.Unix(question.Until, 0).UTC().Format(time.RFC3339)
	return fmt.Sprintf(
		"%s is limited on %s until %s, and failover has no account to take its requests. "+
			"Choose the account its requests run on, or wait.",
		question.Name, question.Claim, reset,
	)
}
