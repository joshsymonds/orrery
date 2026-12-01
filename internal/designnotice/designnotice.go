// Package designnotice raises the design notices of the owner's calls: a question the owner has not answered, a steelman
// return that needs the owner's decision, a proposed contract, an epic that shipped, and a held epic that cannot start.
// A pass reads the store on each tick and routes each notice once, under its design key, through the router. It ends a
// notice whose cause is gone.
package designnotice

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/stage"
	"github.com/joshsymonds/orrery/internal/store"
)

// SourceKind is the source kind of a design notice. Its data is the designNotice JSON that the pass stored with it.
const SourceKind = "design"

// The kinds of design notice. Each is the kind its stored data names.
const (
	kindQuestion = "question"
	kindSteelman = "steelman"
	kindContract = "contract"
	kindReleased = "released"
	kindHeld     = "held"
)

// blockQuestion is the block a question's notice opens on, named as the desk names it.
const blockQuestion = "question"

// defaultTick is how often a Pass runs when its Config names no positive Tick.
const defaultTick = 5 * time.Second

// Store is what a Pass reads the designs, questions, held epics and stored notices through, and the design notices it
// has told. *store.Store satisfies it. A Store that also reads a design's ledger, as *store.Store does, has its steelman
// notices raised too; one that does not raises none.
type Store interface {
	Designs(ctx context.Context) ([]store.DesignRecord, error)
	HeldEpics(ctx context.Context) ([]store.HeldEpic, error)
	DesignQuestions(ctx context.Context, design string) ([]store.DesignQuestion, error)
	Notices(ctx context.Context) ([]store.NoticeRow, error)
	DesignNoticesTold(ctx context.Context) ([]store.DesignNoticeKey, error)
	MarkDesignNoticeTold(ctx context.Context, key store.DesignNoticeKey, at time.Time) error
	DesignQuestionMessage(ctx context.Context, design string, seq int64) (int64, error)
	DesignContractMessage(ctx context.Context, design, contract string) (int64, error)
}

// Router routes notices to the owner. *route.Router satisfies it.
type Router interface {
	Notify(ctx context.Context, n route.Notice)
	Changed(key notice.Key)
	Seen(ctx context.Context, key notice.Key, seen int64)
}

// Config configures a Pass. A Tick that is not positive means five seconds, and a nil Now means time.Now. A nil Logger
// discards.
type Config struct {
	Store  Store
	Router Router
	Tick   time.Duration
	Now    func() time.Time
	Logger *slog.Logger
}

// Pass raises the design notices whose causes hold and ends the ones whose causes are gone. ledgers reads the steelman
// returns of designs, and is nil when the Store does not read a design's ledger.
type Pass struct {
	store   Store
	ledgers stage.LedgerStore
	router  Router
	tick    time.Duration
	now     func() time.Time
	logger  *slog.Logger
}

// designNotice is a design notice as it is stored: its kind, and what the desk shows of it. It is the Source data of the
// notice, which RestoreNotice rebuilds the notice from after a restart.
type designNotice struct {
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Block    string `json:"block,omitempty"`
	BlockRef string `json:"blockRef,omitempty"`
	Message  int64  `json:"message,omitempty"`
}

// candidate is a design notice whose cause holds now. key is the key it routes under, and told the key its told mark is
// written under. seq is the seq of a question, and 0 for any other kind. notice is what it says, before its message is
// known.
type candidate struct {
	key    store.DesignNoticeKey
	told   store.DesignNoticeKey
	seq    int64
	notice designNotice
}

// id is the identity of the candidate's notice in the router: its key and its kind. A held epic and the release of the
// same epic share a key, so the kind tells their notices apart.
func (c candidate) id() partID {
	return partID{key: c.key, kind: c.notice.Kind}
}

// partID is the identity of a design notice: the key it routes under and its kind.
type partID struct {
	key  store.DesignNoticeKey
	kind string
}

// owner is the contract of a design that an epic belongs to, with the design's id.
type owner struct {
	design   string
	contract store.DesignContract
}

// NewPass returns a Pass for cfg.
func NewPass(cfg Config) *Pass {
	pass := &Pass{store: cfg.Store, router: cfg.Router, tick: cfg.Tick, now: cfg.Now, logger: cfg.Logger}
	if ledgers, ok := cfg.Store.(stage.LedgerStore); ok {
		pass.ledgers = ledgers
	}
	if pass.tick <= 0 {
		pass.tick = defaultTick
	}
	if pass.now == nil {
		pass.now = time.Now
	}
	if pass.logger == nil {
		pass.logger = slog.New(slog.DiscardHandler)
	}
	return pass
}

// Run makes a pass at once, then one per tick, until ctx ends.
func (p *Pass) Run(ctx context.Context) {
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

// Once makes one pass. It reads what it needs first, and when a read fails it ends nothing and raises nothing, since
// it cannot tell which causes hold. Then it ends each stored notice whose cause is gone, and raises each notice whose
// cause holds and that is not told yet.
func (p *Pass) Once(ctx context.Context) {
	candidates, err := p.candidatesOf(ctx)
	if err != nil {
		p.logger.ErrorContext(ctx, "list design notices", "err", err)
		return
	}
	rows, err := p.store.Notices(ctx)
	if err != nil {
		p.logger.ErrorContext(ctx, "read notices", "err", err)
		return
	}
	told, err := p.store.DesignNoticesTold(ctx)
	if err != nil {
		p.logger.ErrorContext(ctx, "list told design notices", "err", err)
		return
	}
	now := p.now()
	pending := p.pendingOf(ctx, rows)
	p.endGone(ctx, candidates, pending, now)
	p.raiseAll(ctx, candidates, pending, told, now)
}

// candidatesOf returns the design notices whose causes hold now: each proposed contract, each epic that shipped, each
// unanswered question, each steelman return that needs the owner's decision, and each held epic with an open held
// question of a design. A held epic in no design has none.
func (p *Pass) candidatesOf(ctx context.Context) ([]candidate, error) {
	records, err := p.store.Designs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list designs: %w", err)
	}
	held, err := p.store.HeldEpics(ctx)
	if err != nil {
		return nil, fmt.Errorf("list held epics: %w", err)
	}
	owners := make(map[string]owner)
	var candidates []candidate
	for _, record := range records {
		for _, contract := range record.Contracts {
			if contract.Epic != "" {
				owners[contract.Epic] = owner{design: record.ID, contract: contract}
			}
			candidates = append(candidates, contractCandidates(record, contract)...)
		}
		questions, questionsErr := p.store.DesignQuestions(ctx, record.ID)
		if questionsErr != nil {
			return nil, fmt.Errorf("list questions of design %s: %w", record.ID, questionsErr)
		}
		candidates = append(candidates, questionCandidates(record, questions)...)
		steelman, steelmanErr := p.steelmanCandidates(ctx, record)
		if steelmanErr != nil {
			return nil, steelmanErr
		}
		candidates = append(candidates, steelman...)
	}
	for _, epic := range held {
		if own, ok := owners[epic.ID]; ok && heldOpen(epic) {
			candidates = append(candidates, heldCandidate(own, epic))
		}
	}
	return candidates, nil
}

// contractCandidates returns the design notices of contract of record: one for the contract when it is proposed, and one
// for its epic when the epic shipped. A shipped epic's notice is quiet.
func contractCandidates(record store.DesignRecord, contract store.DesignContract) []candidate {
	var candidates []candidate
	if contract.State == store.ContractProposed {
		key := store.DesignNoticeKey{Design: record.ID, DesignContract: contract.ID}
		candidates = append(candidates, candidate{key: key, told: key, notice: designNotice{
			Kind: kindContract, Title: contract.Title, Body: "proposed, waiting for you to accept or set it aside",
		}})
	}
	if contract.Epic != "" && store.ShippedEpicPhase(contract.EpicPhase) {
		key := store.DesignNoticeKey{Design: record.ID, DesignEpic: contract.Epic}
		candidates = append(candidates, candidate{key: key, told: key, notice: designNotice{
			Kind: kindReleased, Title: contract.Title, Body: "epic " + contract.EpicPhase,
		}})
	}
	return candidates
}

// questionCandidates returns the design notices of the unanswered questions among questions of record, each titled with
// the design and the question.
func questionCandidates(record store.DesignRecord, questions []store.DesignQuestion) []candidate {
	candidates := make([]candidate, 0, len(questions))
	for _, question := range questions {
		if !question.Answered.IsZero() {
			continue
		}
		ref := fmt.Sprintf("Q%d", question.Seq)
		key := store.DesignNoticeKey{Design: record.ID, DesignQuestion: ref}
		candidates = append(candidates, candidate{key: key, told: key, seq: question.Seq, notice: designNotice{
			Kind: kindQuestion, Title: record.Title + " · " + ref, Body: question.Text,
			Block: blockQuestion, BlockRef: ref,
		}})
	}
	return candidates
}

// heldCandidate returns the design notice of epic, held in own's design, which cannot start while its held question is
// open. Its told mark names that question, so a notice of the epic's release, which shares its key, is still raised.
func heldCandidate(own owner, epic store.HeldEpic) candidate {
	ref := fmt.Sprintf("Q%d", epic.Question.Seq)
	return candidate{
		key:  store.DesignNoticeKey{Design: own.design, DesignEpic: epic.ID},
		told: store.DesignNoticeKey{Design: own.design, DesignEpic: epic.ID, DesignQuestion: ref},
		notice: designNotice{
			Kind: kindHeld, Title: own.contract.Title + " cannot start", Body: "held question " + ref + " is open",
		},
	}
}

// heldOpen reports whether epic has a held question that is still open.
func heldOpen(epic store.HeldEpic) bool {
	return epic.Question.Seq != 0 && epic.Question.State == store.QuestionOpen
}

// pendingOf returns the identities of the design notices stored in rows, in row order. A row whose data does not decode
// is logged and skipped, as the Router does not restore it either.
func (p *Pass) pendingOf(ctx context.Context, rows []store.NoticeRow) []partID {
	ids := make([]partID, 0, len(rows))
	for _, row := range rows {
		if row.SourceKind != SourceKind {
			continue
		}
		var stored designNotice
		if err := json.Unmarshal(row.Source, &stored); err != nil {
			p.logger.ErrorContext(ctx, "read design notice row", "row", row.ID, "err", err)
			continue
		}
		ids = append(ids, partID{key: keyOfRow(row), kind: stored.Kind})
	}
	return ids
}

// endGone ends each stored design notice whose cause is gone, whether it was raised in this process or restored after a
// restart. A released notice has no cause that goes: only the owner's seeing it ends it.
func (p *Pass) endGone(ctx context.Context, candidates []candidate, pending []partID, now time.Time) {
	live := make(map[partID]bool, len(candidates))
	for _, item := range candidates {
		live[item.id()] = true
	}
	for _, id := range pending {
		if id.kind == kindReleased || live[id] {
			continue
		}
		key := noticeKeyOf(id.key)
		p.router.Changed(key)
		p.router.Seen(ctx, key, now.Unix())
	}
}

// raiseAll raises each candidate whose notice is neither told nor pending. A candidate whose notice is pending but not
// told gets its told mark now, since its notice was routed before the mark could be written.
func (p *Pass) raiseAll(
	ctx context.Context,
	candidates []candidate,
	pending []partID,
	told []store.DesignNoticeKey,
	now time.Time,
) {
	toldSet := make(map[store.DesignNoticeKey]bool, len(told))
	for _, key := range told {
		toldSet[key] = true
	}
	pendingSet := make(map[partID]bool, len(pending))
	for _, id := range pending {
		pendingSet[id] = true
	}
	for _, item := range candidates {
		if toldSet[item.told] {
			continue
		}
		if pendingSet[item.id()] {
			p.markTold(ctx, item.told, now)
			continue
		}
		p.raise(ctx, item, now)
	}
}

// raise routes the notice of item under its key, with the message its design's working conversation holds for it, and
// then marks it told. A notice that fails to marshal is logged and not routed, so the next pass tries it again.
func (p *Pass) raise(ctx context.Context, item candidate, now time.Time) {
	content := item.notice
	content.Message = p.messageOf(ctx, item)
	data, err := json.Marshal(content)
	if err != nil {
		p.logger.ErrorContext(ctx, "marshal design notice", "key", item.key, "err", err)
		return
	}
	p.router.Notify(ctx, route.Notice{
		Key:    noticeKeyOf(item.key),
		State:  stateOf(content.Kind),
		Source: route.Source{Kind: SourceKind, Data: data},
		Desk:   deskOf(content),
		Push:   pushOf(content),
	})
	p.markTold(ctx, item.told, now)
}

// messageOf returns the seq of the event that asks item's question or writes item's contract, or 0 for a kind with no
// such event, and for a message that cannot be read. An unreadable message is logged, and the notice still routes, so
// the owner hears of the call without the link to its message.
func (p *Pass) messageOf(ctx context.Context, item candidate) int64 {
	var message int64
	var err error
	switch item.notice.Kind {
	case kindQuestion:
		message, err = p.store.DesignQuestionMessage(ctx, item.key.Design, item.seq)
	case kindContract:
		message, err = p.store.DesignContractMessage(ctx, item.key.Design, item.key.DesignContract)
	default:
		return 0
	}
	if err != nil {
		p.logger.ErrorContext(ctx, "read design notice message", "key", item.key, "err", err)
		return 0
	}
	return message
}

// markTold records that the notice keyed by key was told at now. A failed write is logged, and the next pass marks the
// notice again while it is still pending.
func (p *Pass) markTold(ctx context.Context, key store.DesignNoticeKey, now time.Time) {
	if err := p.store.MarkDesignNoticeTold(ctx, key, now); err != nil {
		p.logger.ErrorContext(ctx, "mark design notice told", "key", key, "err", err)
	}
}

// RestoreNotice rebuilds the design notice a stored row holds, from its Source data. It is the route.Rebuild for
// SourceKind, and its desk notice is the one the pass routed with the same content. The row keeps the notice's key, so
// the notice this returns has none.
func RestoreNotice(_ context.Context, data []byte, _ int64) (route.Notice, error) {
	var stored designNotice
	if err := json.Unmarshal(data, &stored); err != nil {
		return route.Notice{}, fmt.Errorf("%s notice: %w", SourceKind, err)
	}
	return route.Notice{State: stateOf(stored.Kind), Desk: deskOf(stored), Push: pushOf(stored)}, nil
}

// pushOf returns the push of content: its title and body, the block it opens on and its state, as an epic notice's push
// gives them. A released notice's push is silent. The notice layer sets the design fields from the notice's key when it
// sends the push, as it does for an epic's, so the push names the design and its part.
func pushOf(content designNotice) func(context.Context) (push.Notification, error) {
	return func(context.Context) (push.Notification, error) {
		return push.Notification{
			Project: content.Title, State: protocol.State(stateOf(content.Kind)), Summary: content.Body,
			Block: content.Block, BlockRef: content.BlockRef, Silent: content.Kind == kindReleased,
		}, nil
	}
}

// deskOf returns the desk notice of content, which is what the desk shows and the Router builds when it routes.
func deskOf(content designNotice) func(context.Context) (deskstream.Notice, error) {
	return func(context.Context) (deskstream.Notice, error) {
		return deskstream.Notice{
			State: stateOf(content.Kind), Title: content.Title, Body: content.Body, Quiet: content.Kind == kindReleased,
			Block: content.Block, BlockRef: content.BlockRef, Message: content.Message,
		}, nil
	}
}

// stateOf is the state of a notice of kind: a shipped epic is done, and every other kind is waiting for the owner.
func stateOf(kind string) string {
	if kind == kindReleased {
		return string(protocol.StateDone)
	}
	return string(protocol.StateWaiting)
}

// keyOfRow returns the design key of a stored notice row.
func keyOfRow(row store.NoticeRow) store.DesignNoticeKey {
	return store.DesignNoticeKey{
		Design: row.Design, DesignEpic: row.DesignEpic, DesignContract: row.DesignContract,
		DesignQuestion: row.DesignQuestion, DesignStep: row.DesignStep,
	}
}

// noticeKeyOf returns the notice key a design key routes under.
func noticeKeyOf(key store.DesignNoticeKey) notice.Key {
	return notice.Key{
		Design: key.Design, DesignEpic: key.DesignEpic, DesignContract: key.DesignContract,
		DesignQuestion: key.DesignQuestion, DesignStep: key.DesignStep,
	}
}
