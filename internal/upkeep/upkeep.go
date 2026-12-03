package upkeep

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// DraftStore is what a Pass reads and writes the upkeep state through. *store.Store satisfies it.
type DraftStore interface {
	UpkeepAuthorizations(ctx context.Context) ([]store.UpkeepAuthorization, error)
	LiveUpkeepAuthorization(ctx context.Context, repository string) (store.UpkeepAuthorization, bool, error)
	OpenFailureItems(ctx context.Context, repository string) ([]store.FailureItem, error)
	FailureItemOccurrences(ctx context.Context, id int64) (store.FailureItem, []store.FailureOccurrence, error)
	UpkeepLedgerMark(ctx context.Context, repository string) (string, error)
	UpkeepSlot(ctx context.Context, repository string) (bool, string, error)
	LastUpkeepDraft(ctx context.Context, repository string) (store.UpkeepDraft, bool, error)
	RunningUpkeepDrafts(ctx context.Context) ([]store.UpkeepDraft, error)
	StartUpkeepDraft(ctx context.Context, draft store.UpkeepDraft) error
	EndUpkeepDraft(ctx context.Context, step, outcome, why string, at time.Time) error
	SetAsideFailure(ctx context.Context, item int64, step, reason string, at time.Time) error
	SetAsideFailures(ctx context.Context, repository string) ([]store.UpkeepSetAside, error)
	SettleUpkeepEpics(ctx context.Context, at time.Time) ([]store.UpkeepEpic, error)
}

// DraftSteps starts the drafting steps and watches them end. *enginehost.Steps satisfies it.
type DraftSteps interface {
	Start(ctx context.Context, start enginehost.StepStart) (string, error)
	Subscribe(ctx context.Context, ids []string) (*enginehost.StepSubscription, error)
}

// DraftEpics is the enginehost UpkeepEpics seam a Pass makes upkeep epics through. *enginehost.UpkeepEpics satisfies it.
type DraftEpics interface {
	Base(ctx context.Context, repository string) (string, error)
	Check(ctx context.Context, repository string, contract *v1.EpicContract) []string
	Start(ctx context.Context, start enginehost.UpkeepStart) (string, error)
}

// PassConfig configures a Pass. A Tick that is not positive means five seconds, and a nil Now means time.Now. A nil
// Getenv reads the process environment, and a nil Logger discards.
type PassConfig struct {
	Store  DraftStore
	Steps  DraftSteps
	Epics  DraftEpics
	Getenv func(string) string
	Logger *slog.Logger
	Tick   time.Duration
	Now    func() time.Time
}

// Pass is the drafting pass. On each tick it first settles the upkeep epics whose ends it can see, so their items and
// slots are as their epics left them. Then, for each repository with a live upkeep authorization, it starts one drafting
// step when the repository has open items, its upkeep slot is free and no draft has been made at the current ledger
// mark. The step's return that passes its check makes an upkeep epic under the authorization it is read under again, and
// a draft that ends any other way is recorded with why, so nothing starts again until the mark moves. Each item a return
// sets aside is stored with its reason, whether or not the return makes an epic.
type Pass struct {
	store  DraftStore
	steps  DraftSteps
	epics  DraftEpics
	getenv func(string) string
	host   hostexec.Host
	logger *slog.Logger
	tick   time.Duration
	now    func() time.Time

	// watches counts the goroutines that watch a draft's step to its end, and Wait waits for them.
	watches sync.WaitGroup
	// mu guards watching, the steps whose end a watch goroutine is waiting for.
	mu       sync.Mutex
	watching map[string]bool
}

// NewPass returns the drafting pass that cfg configures.
func NewPass(cfg PassConfig) *Pass {
	pass := &Pass{
		store: cfg.Store, steps: cfg.Steps, epics: cfg.Epics, getenv: cfg.Getenv, logger: cfg.Logger,
		tick: cfg.Tick, now: cfg.Now, host: hostexec.NewLocal(), watching: map[string]bool{},
	}
	if pass.tick <= 0 {
		pass.tick = defaultTick
	}
	if pass.now == nil {
		pass.now = time.Now
	}
	if pass.getenv == nil {
		pass.getenv = os.Getenv
	}
	if pass.logger == nil {
		pass.logger = slog.New(slog.DiscardHandler)
	}
	return pass
}

// Run makes a pass at once, then one per tick, until ctx ends. It returns once the drafts it watches have returned, which
// they do when their steps end or ctx ends.
func (p *Pass) Run(ctx context.Context) {
	defer p.Wait()
	ticker := time.NewTicker(p.tick)
	defer ticker.Stop()
	for {
		p.Once(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Wait returns once every watch of a drafting step the pass made has returned: each returns when its step ends and the
// end is recorded, or when ctx ends.
func (p *Pass) Wait() {
	p.watches.Wait()
}

// Once makes one pass: it settles the upkeep epics that have ended, watches the running drafts it does not watch yet, then
// starts at most one drafting step for each repository with a live authorization that the start conditions allow. A
// failure is logged, and the next pass tries it again.
func (p *Pass) Once(ctx context.Context) {
	p.settle(ctx)
	p.adopt(ctx)
	authorizations, err := p.store.UpkeepAuthorizations(ctx)
	if err != nil {
		p.logger.ErrorContext(ctx, "list upkeep authorizations", "err", err)
		return
	}
	for _, authorization := range authorizations {
		if !authorization.Revoked.IsZero() {
			continue
		}
		if err = p.draftFor(ctx, authorization); err != nil {
			p.logger.ErrorContext(ctx, "draft upkeep epic", "repository", authorization.Repository, "err", err)
		}
	}
}

// adopt watches each running draft the pass does not watch: after a restart, the drafts a previous run left, and any
// whose watch failed before.
func (p *Pass) adopt(ctx context.Context) {
	drafts, err := p.store.RunningUpkeepDrafts(ctx)
	if err != nil {
		p.logger.ErrorContext(ctx, "list running upkeep drafts", "err", err)
		return
	}
	for _, draft := range drafts {
		if err = p.watch(ctx, draft); err != nil {
			p.logger.ErrorContext(ctx, "watch upkeep draft", "step", draft.Step, "err", err)
		}
	}
}

// draftFor starts the drafting step over authorization's repository when its start conditions hold, as draftDue reads
// them. A read that fails returns its error before any draft is stored, so the next pass starts it again.
func (p *Pass) draftFor(ctx context.Context, authorization store.UpkeepAuthorization) error {
	repository := authorization.Repository
	open, mark, due, err := p.draftDue(ctx, repository)
	if err != nil || !due {
		return err
	}
	offered, err := markItems(mark)
	if err != nil {
		return err
	}
	base, err := p.epics.Base(ctx, repository)
	if err != nil {
		return fmt.Errorf("base of %s: %w", repository, err)
	}
	items, err := p.draftItems(ctx, open)
	if err != nil {
		return err
	}
	setAside, err := p.store.SetAsideFailures(ctx, repository)
	if err != nil {
		return fmt.Errorf("read set aside failure items of %s: %w", repository, err)
	}
	id := draftID(repository, mark)
	draft := store.UpkeepDraft{
		Step: id, Repository: repository, Authorization: authorization.ID, Mark: mark, Started: p.now(),
	}
	if err = p.store.StartUpkeepDraft(ctx, draft); err != nil {
		return fmt.Errorf("start upkeep draft %s: %w", id, err)
	}
	agent, err := roles.AgentOr(p.getenv, roleUpkeep, rolePlanner)
	if err != nil {
		return p.endDraft(ctx, id, store.UpkeepDraftFailed, "the drafting step did not start: "+err.Error())
	}
	start := enginehost.StepStart{
		ID: id, Agent: agent, Schema: DraftSchema, Workspace: repository, Revision: base, ReadOnly: true,
		Prompt:      draftPrompt(repository, base, items, setAside, projectSection(ctx, p.host, repository, base)),
		Purpose:     fmt.Sprintf("Draft the upkeep epic of %s over %d open failure items.", repository, len(items)),
		ReturnCheck: draftCheck(context.WithoutCancel(ctx), p.epics, repository, offered, setAsideIDs(setAside)),
	}
	if _, err = p.steps.Start(ctx, start); err != nil {
		return p.endDraft(ctx, id, store.UpkeepDraftFailed, "the drafting step did not start: "+err.Error())
	}
	return p.watch(ctx, draft)
}

// draftDue reads the start conditions of a drafting step over repository. It returns the open items and the ledger mark
// they make, and whether a step should start now: the repository has open items, its slot is free, and no draft was made
// at the current mark. A draft's step is identified by the repository and the mark, so one mark has one draft: a draft
// made at this mark ended failed or none, and nothing starts again until the mark moves.
func (p *Pass) draftDue(ctx context.Context, repository string) ([]store.FailureItem, string, bool, error) {
	open, err := p.store.OpenFailureItems(ctx, repository)
	if err != nil {
		return nil, "", false, fmt.Errorf("read open failure items: %w", err)
	}
	if len(open) == 0 {
		return nil, "", false, nil
	}
	held, _, err := p.store.UpkeepSlot(ctx, repository)
	if err != nil {
		return nil, "", false, fmt.Errorf("read upkeep slot: %w", err)
	}
	if held {
		return nil, "", false, nil
	}
	mark, err := p.store.UpkeepLedgerMark(ctx, repository)
	if err != nil {
		return nil, "", false, fmt.Errorf("read ledger mark: %w", err)
	}
	last, ok, err := p.store.LastUpkeepDraft(ctx, repository)
	if err != nil {
		return nil, "", false, fmt.Errorf("read last upkeep draft: %w", err)
	}
	if ok && last.Mark == mark {
		return nil, "", false, nil
	}
	return open, mark, true, nil
}

// draftItems returns each open item with its occurrences, read from the store.
func (p *Pass) draftItems(ctx context.Context, open []store.FailureItem) ([]draftItem, error) {
	items := make([]draftItem, 0, len(open))
	for _, item := range open {
		_, occurrences, err := p.store.FailureItemOccurrences(ctx, item.ID)
		if err != nil {
			return nil, fmt.Errorf("read occurrences of failure item %d: %w", item.ID, err)
		}
		items = append(items, draftItem{item: item, occurrences: occurrences})
	}
	return items, nil
}

// endDraft records the outcome of the draft of step, with why, at the pass's clock.
func (p *Pass) endDraft(ctx context.Context, step, outcome, why string) error {
	if err := p.store.EndUpkeepDraft(ctx, step, outcome, why, p.now()); err != nil {
		return fmt.Errorf("end upkeep draft %s: %w", step, err)
	}
	return nil
}

// watch starts the goroutine that waits for draft's step to end, unless the pass already waits for it. A step with no
// row ended with nothing to show for it, so its draft is recorded failed.
func (p *Pass) watch(ctx context.Context, draft store.UpkeepDraft) error {
	p.mu.Lock()
	if p.watching[draft.Step] {
		p.mu.Unlock()
		return nil
	}
	p.watching[draft.Step] = true
	p.mu.Unlock()
	sub, err := p.steps.Subscribe(ctx, []string{draft.Step})
	if err != nil {
		p.unwatch(draft.Step)
		if errors.Is(err, store.ErrNoStep) {
			return p.endDraft(ctx, draft.Step, store.UpkeepDraftFailed,
				"the drafting step is not stored: "+err.Error())
		}
		return fmt.Errorf("subscribe to upkeep draft %s: %w", draft.Step, err)
	}
	p.watches.Add(1)
	go func() {
		defer p.watches.Done()
		defer p.unwatch(draft.Step)
		defer sub.Close()
		p.await(ctx, draft, sub)
	}()
	return nil
}

// unwatch forgets that the pass watches step.
func (p *Pass) unwatch(step string) {
	p.mu.Lock()
	delete(p.watching, step)
	p.mu.Unlock()
}

// await waits for the end of draft's step on sub, and finishes the draft with it. A hold of the step by a usage limit is
// not an end, so the wait goes on past it. It returns when ctx ends, and the draft stays running for the next pass.
func (p *Pass) await(ctx context.Context, draft store.UpkeepDraft, sub *enginehost.StepSubscription) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.Ready():
			for _, row := range sub.Take() {
				if row.End == "" {
					continue
				}
				p.finish(ctx, draft, row)
				return
			}
		}
	}
}

// finish records the outcome of draft, whose step ended as row says. It runs without ctx's cancellation, since a
// returned contract may already be stored by the time ctx ends. A read that fails leaves the draft running, so the next
// pass watches its step again and finds the end.
func (p *Pass) finish(ctx context.Context, draft store.UpkeepDraft, row store.StepRow) {
	ctx = context.WithoutCancel(ctx)
	outcome, why, err := p.decide(ctx, draft, row)
	if err != nil {
		p.logger.ErrorContext(ctx, "decide upkeep draft", "step", draft.Step, "err", err)
		return
	}
	if err = p.endDraft(ctx, draft.Step, outcome, why); err != nil {
		p.logger.ErrorContext(ctx, "end upkeep draft", "step", draft.Step, "err", err)
	}
}

// decide returns the outcome and the reason of draft, whose step ended as row says. A step that did not end done is
// failed with its end. A done return stores each item it sets aside, with its reason, whether or not it returns a
// contract; a set aside that does not store fails the draft. A done return with no contract is none. A done return with a
// contract makes an upkeep epic under the authorization the repository holds now: none when that one was revoked
// meanwhile, and nothing is stored then. A read that fails is returned as an error, and nothing is decided.
func (p *Pass) decide(ctx context.Context, draft store.UpkeepDraft, row store.StepRow) (string, string, error) {
	ret, contract, failure := readDraftEnd(row)
	if failure != "" {
		return store.UpkeepDraftFailed, failure, nil
	}
	if why := p.storeSetAsides(ctx, draft, ret.SetAside); why != "" {
		return store.UpkeepDraftFailed, why, nil
	}
	if contract == nil {
		return store.UpkeepDraftNone, "the drafting step returned no contract", nil
	}
	live, found, err := p.store.LiveUpkeepAuthorization(ctx, draft.Repository)
	if err != nil {
		return "", "", fmt.Errorf("read live upkeep authorization of %s: %w", draft.Repository, err)
	}
	if !found || live.ID != draft.Authorization {
		why, whyErr := p.revokeWhy(ctx, draft)
		if whyErr != nil {
			return "", "", whyErr
		}
		return store.UpkeepDraftNone, why, nil
	}
	outcome, why := startOutcome(p.epics.Start(ctx, enginehost.UpkeepStart{
		Repository: draft.Repository, Authorization: live.ID, Words: live.Words, Contract: contract, Items: ret.Items,
	}))
	return outcome, why, nil
}

// storeSetAsides stores each item sets aside under draft's step, with its reason, at the pass's clock. It returns why the
// draft fails when one does not store, and "" when each does.
func (p *Pass) storeSetAsides(ctx context.Context, draft store.UpkeepDraft, sets []draftSetAside) string {
	for _, set := range sets {
		if err := p.store.SetAsideFailure(ctx, set.Item, draft.Step, set.Reason, p.now()); err != nil {
			return fmt.Sprintf("the drafting step's set aside of item %d did not store: %v", set.Item, err)
		}
	}
	return ""
}

// readDraftEnd reads a drafting step's row that ended. A step that did not end done fails the draft with its end, and so
// does a done return that does not read; both are returned as failure, which is then the reason. Otherwise the return is
// returned with its contract, nil when it drafts none, and failure is "".
func readDraftEnd(row store.StepRow) (draftReturn, *v1.EpicContract, string) {
	if row.End != endDone {
		return draftReturn{}, nil, stepEndWhy(row)
	}
	ret, err := decodeDraftReturn(json.RawMessage(row.Result))
	if err != nil {
		return draftReturn{}, nil, "the drafting step's return does not read: " + err.Error()
	}
	contract, _, err := decodeContract(ret.Contract)
	if err != nil {
		return draftReturn{}, nil, "the drafting step's contract does not read: " + err.Error()
	}
	return ret, contract, ""
}

// startOutcome returns the outcome and reason of the start of an upkeep epic: started, made with the epic's id, or
// failed with the start's error.
func startOutcome(epic string, err error) (string, string) {
	if err != nil {
		return store.UpkeepDraftFailed, "the upkeep epic did not start: " + err.Error()
	}
	return store.UpkeepDraftStarted, "made upkeep epic " + epic
}

// revokeWhy returns the reason a draft ends none because its authorization was revoked while it drafted: the
// authorization, and the words it was revoked with.
func (p *Pass) revokeWhy(ctx context.Context, draft store.UpkeepDraft) (string, error) {
	authorizations, err := p.store.UpkeepAuthorizations(ctx)
	if err != nil {
		return "", fmt.Errorf("read upkeep authorizations: %w", err)
	}
	why := fmt.Sprintf(
		"upkeep authorization %d of %s was revoked while it drafted", draft.Authorization, draft.Repository,
	)
	i := slices.IndexFunc(authorizations, func(a store.UpkeepAuthorization) bool { return a.ID == draft.Authorization })
	if i >= 0 && !authorizations[i].Revoked.IsZero() {
		why += fmt.Sprintf(" with %q", authorizations[i].RevokeWords)
	}
	return why, nil
}

// stepEndWhy returns the reason a step that did not end done ended: its end, and its reason when it has one.
func stepEndWhy(row store.StepRow) string {
	if row.Reason == "" {
		return row.End
	}
	return row.End + ": " + row.Reason
}
