package stage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The origins of a ledger item: a finding of the counted discovery return, or a concern of the counted closure return.
const (
	originDiscovery = "discovery"
	originClosure   = "closure"
)

// blockedVerdict is the verdict of a steelman return that did not run, which does not count toward a design's budget.
const blockedVerdict = "BLOCKED"

// beforeClosureDispositions returns the dispositions an item takes before the ledger freezes, and
// afterClosureDispositions the ones it takes after.
func beforeClosureDispositions() []string {
	return []string{
		store.DispositionAdopted, store.DispositionRejected, store.DispositionDeferred, store.DispositionOpen,
	}
}

func afterClosureDispositions() []string {
	return []string{store.DispositionRevisedAfterClosure, store.DispositionAcceptedAsRisk}
}

// ledgerItem is one item of a design's ledger. Its disposition is open until a disposition is stored for it, and the
// Reason, Boundary, Maker, Revised and Disposed are those of the newest stored disposition: its revision note and its
// time. Impact holds a discovery finding's impact or a closure concern's text, and Evidence and Change its evidence and
// the smallest change it proposes. Affects are the contract rows the item concerns, and Question is the seq of the
// newest question raised for the item, 0 for none. Dispositions holds every stored disposition of the item, oldest
// first. ClosureWord and ClosureNote are closure's word and note on the item, empty when closure gave none.
type ledgerItem struct {
	ID, Contract, Origin          string
	Impact, Evidence, Change      string
	Affects                       []SteelmanRowRef
	Question                      int64
	Disposition, Reason, Boundary string
	Maker                         store.StageMaker
	Revised                       string
	Disposed                      time.Time
	Dispositions                  []store.DesignDisposition
	ClosureWord, ClosureNote      string
}

// takeDisposition makes row the item's newest disposition: its disposition, reason, boundary, maker, revision note and
// time become the item's, and row is added after the dispositions the item already has.
func (item *ledgerItem) takeDisposition(row store.DesignDisposition) {
	item.Disposition, item.Reason, item.Boundary, item.Maker = row.Disposition, row.Reason, row.Boundary, row.Maker
	item.Revised, item.Disposed = row.Revised, row.At
	item.Dispositions = append(item.Dispositions, row)
}

// Dispose stores a disposition of a ledger item of a design, with the maker it came from, and returns the item with
// its new disposition. The design must exist, the item must be an item of its ledger, and the maker must pass
// checkMaker, in that order. Until the ledger freezes, only adopted, rejected (with a reason), deferred (with a
// boundary) and open are taken. Once it freezes, only revised_after_closure and accepted_as_risk are taken, each with a
// reason and only for an item whose disposition is open. Any other disposition is a failed precondition that names the
// rule. The revised note, the revision made to the drafts for the item, is optional with any disposition and is
// stored as given.
func (s *Service) Dispose(
	ctx context.Context,
	req *connect.Request[v1.DisposeRequest],
) (*connect.Response[v1.DisposeResponse], error) {
	design, itemID, disposition := req.Msg.GetDesign(), req.Msg.GetItem(), req.Msg.GetDisposition()
	reason, boundary, revised := req.Msg.GetReason(), req.Msg.GetBoundary(), req.Msg.GetRevised()
	if _, err := s.readDesign(ctx, design); err != nil {
		return nil, err
	}
	ledger, frozen, err := s.ledgerOf(ctx, design)
	if err != nil {
		return nil, internalError(err)
	}
	item, found := findLedgerItem(ledger, itemID)
	if !found {
		return nil, refuse(connect.CodeNotFound, fmt.Sprintf("item: %s is not an item of design %s", itemID, design))
	}
	maker, session, err := s.checkMaker(ctx, req.Header(), req.Msg.GetMaker())
	if err != nil {
		return nil, err
	}
	err = checkDisposition(item, frozen, disposition, reason, boundary)
	if err != nil {
		return nil, err
	}
	stored := store.DesignDisposition{
		Design: design, Item: itemID, Disposition: disposition, Reason: reason, Boundary: boundary, Maker: maker,
		Session: session, At: s.cfg.Now(), Revised: revised,
	}
	if err = s.cfg.Store.AddDesignDisposition(ctx, stored); err != nil {
		return nil, internalError(fmt.Errorf("store disposition of item %s of design %s: %w", itemID, design, err))
	}
	// The line's words are the disposition, with the reason or else the boundary after it when one is given.
	words := disposition
	detail := reason
	if detail == "" {
		detail = boundary
	}
	if detail != "" {
		words = disposition + ": " + detail
	}
	err = s.logCall(ctx, design, loggedCall{
		Maker: maker, Session: session, What: "disposed", IDs: []string{itemID}, Words: words,
	})
	if err != nil {
		return nil, err
	}
	item.takeDisposition(stored)
	return connect.NewResponse(&v1.DisposeResponse{Item: stageLedgerItemOf(item)}), nil
}

// checkDisposition returns the refusal of disposing item with disposition, given whether the ledger is frozen. Before
// the freeze, a rejected item needs a reason and a deferred item a boundary. After it, the disposition must be one of
// afterClosureDispositions, the item must be open, and the reason is required. A refusal of the rule is a failed
// precondition, and a missing field an invalid argument.
func checkDisposition(item ledgerItem, frozen bool, disposition, reason, boundary string) error {
	if err := requireField("disposition", disposition); err != nil {
		return err
	}
	if frozen {
		if !slices.Contains(afterClosureDispositions(), disposition) {
			return refuse(connect.CodeFailedPrecondition, fmt.Sprintf(
				"disposition: %s is refused after closure; after closure only %s and %s are taken",
				disposition, store.DispositionRevisedAfterClosure, store.DispositionAcceptedAsRisk))
		}
		if item.Disposition != store.DispositionOpen {
			return refuse(connect.CodeFailedPrecondition, fmt.Sprintf(
				"item: %s is %s, and after closure only an open item takes a disposition",
				item.ID, item.Disposition))
		}
		return requireField("reason", reason)
	}
	if !slices.Contains(beforeClosureDispositions(), disposition) {
		return refuse(connect.CodeFailedPrecondition, fmt.Sprintf(
			"disposition: %s is refused before closure; before closure only %s, %s, %s and %s are taken",
			disposition, store.DispositionAdopted, store.DispositionRejected, store.DispositionDeferred,
			store.DispositionOpen))
	}
	switch disposition {
	case store.DispositionRejected:
		return requireField("reason", reason)
	case store.DispositionDeferred:
		return requireField("boundary", boundary)
	}
	return nil
}

// LedgerStore is what a design's ledger is read through: the design's steps, its closure skip, its dispositions, its
// questions and the kept returns of its steps. *store.Store satisfies it.
type LedgerStore interface {
	DesignSteps(ctx context.Context, design string) ([]store.DesignStep, error)
	Step(ctx context.Context, id string) (store.StepRow, error)
	ClosureSkip(ctx context.Context, design string) (store.ClosureSkip, error)
	DesignDispositions(ctx context.Context, design string) ([]store.DesignDisposition, error)
	DesignQuestions(ctx context.Context, design string) ([]store.DesignQuestion, error)
}

// ledgerOf returns the ledger of the design and whether it is frozen, read from the design's steps as readLedger reads
// them.
func (s *Service) ledgerOf(ctx context.Context, design string) ([]ledgerItem, bool, error) {
	steps, err := s.cfg.Store.DesignSteps(ctx, design)
	if err != nil {
		return nil, false, fmt.Errorf("list steps of design %s: %w", design, err)
	}
	return s.readLedger(ctx, design, steps)
}

// readLedger returns the ledger of the design whose steps are steps, and whether the ledger is frozen, as readLedgerOf
// reads it through the Service's store.
func (s *Service) readLedger(
	ctx context.Context, design string, steps []store.DesignStep,
) ([]ledgerItem, bool, error) {
	read, err := readLedgerOf(ctx, s.cfg.Store, design, steps)
	if err != nil {
		return nil, false, err
	}
	return read.items, read.frozen, nil
}

// ledgerRead is a design's ledger as readLedgerOf reads it: its items, whether it is frozen, and the counted discovery
// and closure returns its items come from.
type ledgerRead struct {
	items              []ledgerItem
	frozen             bool
	discovery, closure countedReturn
}

// readLedgerOf reads the ledger of the design whose steps are steps through st, and whether the ledger is frozen. The
// items are the findings of the counted discovery return, oldest first, then the concerns of the counted closure return,
// each with origin closure. A pass counts when its step ended with a kept return whose verdict is not BLOCKED, and the
// first such pass of each kind is the one counted, since the budget admits one. The ledger is frozen once a closure
// step exists or a closure skip is recorded. Each item's dispositions are the stored dispositions of its id, oldest
// first, and its disposition is the newest of them, open when none is stored. Each item's question is the newest
// question raised for its id, 0 when none is, and closure's ledger entry with the item's id gives its closure word and
// note.
func readLedgerOf(ctx context.Context, st LedgerStore, design string, steps []store.DesignStep) (ledgerRead, error) {
	frozen := false
	for _, step := range steps {
		if step.Kind == store.StepClosure {
			frozen = true
		}
	}
	_, err := st.ClosureSkip(ctx, design)
	if err == nil {
		frozen = true
	} else if !errors.Is(err, store.ErrNoClosureSkip) {
		return ledgerRead{}, fmt.Errorf("read closure skip of design %s: %w", design, err)
	}
	discovery, err := countedSteelman(ctx, st, steps, store.StepDiscovery)
	if err != nil {
		return ledgerRead{}, err
	}
	closure, err := countedSteelman(ctx, st, steps, store.StepClosure)
	if err != nil {
		return ledgerRead{}, err
	}
	items := make([]ledgerItem, 0, len(discovery.ret.Findings)+len(closure.ret.Concerns))
	for _, finding := range discovery.ret.Findings {
		items = append(items, ledgerItem{
			ID: finding.ID, Contract: finding.Contract, Origin: originDiscovery, Impact: finding.Impact,
			Evidence: finding.Evidence, Change: finding.Change, Affects: finding.Affects,
		})
	}
	for _, concern := range closure.ret.Concerns {
		items = append(items, ledgerItem{
			ID: concern.ID, Contract: concern.Contract, Origin: originClosure, Impact: concern.Text,
			Evidence: concern.Evidence, Change: concern.Change, Affects: concern.Affects,
		})
	}
	words := make(map[string]SteelmanLedgerItem, len(closure.ret.Ledger))
	for _, entry := range closure.ret.Ledger {
		words[entry.ID] = entry
	}
	dispositions, err := st.DesignDispositions(ctx, design)
	if err != nil {
		return ledgerRead{}, fmt.Errorf("list dispositions of design %s: %w", design, err)
	}
	questions, err := st.DesignQuestions(ctx, design)
	if err != nil {
		return ledgerRead{}, fmt.Errorf("list questions of design %s: %w", design, err)
	}
	dispositionsOf, asked := dispositionsByItem(dispositions), newestQuestionsOf(questions)
	for i := range items {
		items[i].Disposition = store.DispositionOpen
		if entry, ok := words[items[i].ID]; ok {
			items[i].ClosureWord, items[i].ClosureNote = entry.Word, entry.Note
		}
		items[i].Question = asked[items[i].ID]
		for _, row := range dispositionsOf[items[i].ID] {
			items[i].takeDisposition(row)
		}
	}
	return ledgerRead{items: items, frozen: frozen, discovery: discovery, closure: closure}, nil
}

// dispositionsByItem returns the dispositions of each item id, in the order given, which is oldest first.
func dispositionsByItem(dispositions []store.DesignDisposition) map[string][]store.DesignDisposition {
	byItem := make(map[string][]store.DesignDisposition, len(dispositions))
	for _, row := range dispositions {
		byItem[row.Item] = append(byItem[row.Item], row)
	}
	return byItem
}

// newestQuestionsOf returns the seq of the newest question raised for each finding id, the questions being those of a
// design. A question raised for no finding names none.
func newestQuestionsOf(questions []store.DesignQuestion) map[string]int64 {
	newest := make(map[string]int64, len(questions))
	for _, question := range questions {
		if question.Finding != "" && question.Seq > newest[question.Finding] {
			newest[question.Finding] = question.Seq
		}
	}
	return newest
}

// countedReturn is the counted return of one kind on a design: the step that ran it and the return it kept. The zero
// countedReturn is a design whose pass of that kind does not count.
type countedReturn struct {
	step string
	ret  SteelmanReturn
}

// countedSteelman returns the counted return of kind among steps: the return of the first step of kind that counts,
// whose step ended with a kept return whose verdict is not BLOCKED. It returns the zero countedReturn, and no error,
// when no step counts. A kept return that does not decode is an error.
func countedSteelman(
	ctx context.Context, st LedgerStore, steps []store.DesignStep, kind string,
) (countedReturn, error) {
	for _, step := range steps {
		if step.Kind != kind {
			continue
		}
		row, err := st.Step(ctx, step.Step)
		if err != nil {
			return countedReturn{}, fmt.Errorf("read step %s of design %s: %w", step.Step, step.Design, err)
		}
		if row.End == "" || row.Result == "" {
			continue
		}
		ret, err := DecodeSteelman(row.Result)
		if err != nil {
			return countedReturn{}, fmt.Errorf("decode return of %s step %s: %w", kind, step.Step, err)
		}
		if ret.Verdict == blockedVerdict {
			continue
		}
		return countedReturn{step: step.Step, ret: ret}, nil
	}
	return countedReturn{}, nil
}

// CountedReturn is a counted steelman return of a design as its ledger reads it: the step that ran it, its verdict, and
// the id and disposition of each ledger item it holds.
type CountedReturn struct {
	Step, Verdict string
	Items         []ReturnItem
}

// ReturnItem is a ledger item of a counted return and its disposition, which is open until one is stored.
type ReturnItem struct {
	ID, Disposition string
}

// CountedReturns returns the counted steelman returns of the design whose steps are steps, read through st as the
// ledger reads them: the discovery return first, then the closure return, each present only when a pass of its kind
// counts. Each holds the items of its origin.
func CountedReturns(ctx context.Context, st LedgerStore, design string) ([]CountedReturn, error) {
	steps, err := st.DesignSteps(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list steps of design %s: %w", design, err)
	}
	read, err := readLedgerOf(ctx, st, design, steps)
	if err != nil {
		return nil, err
	}
	var returns []CountedReturn
	for _, pass := range []struct {
		origin  string
		counted countedReturn
	}{{originDiscovery, read.discovery}, {originClosure, read.closure}} {
		if pass.counted.step == "" {
			continue
		}
		counted := CountedReturn{Step: pass.counted.step, Verdict: pass.counted.ret.Verdict}
		for _, item := range read.items {
			if item.Origin == pass.origin {
				counted.Items = append(counted.Items, ReturnItem{ID: item.ID, Disposition: item.Disposition})
			}
		}
		returns = append(returns, counted)
	}
	return returns, nil
}

// findLedgerItem returns the item of ledger with the id, and whether there is one.
func findLedgerItem(ledger []ledgerItem, id string) (ledgerItem, bool) {
	for _, item := range ledger {
		if item.ID == id {
			return item, true
		}
	}
	return ledgerItem{}, false
}

// stageLedgerItemOf returns the StageLedgerItem of item: its contract rows, its question, every disposition it was
// given oldest first, and the newest disposition's revision note and time. Its maker is set once a disposition is
// stored for it, and its disposed time is zero while it is open.
func stageLedgerItemOf(item ledgerItem) *v1.StageLedgerItem {
	message := &v1.StageLedgerItem{
		Id: item.ID, Contract: item.Contract, Origin: item.Origin, Impact: item.Impact, Evidence: item.Evidence,
		Change: item.Change, Disposition: item.Disposition, Reason: item.Reason, Boundary: item.Boundary,
		Maker: stageMakerOf(item.Maker), ClosureWord: item.ClosureWord, ClosureNote: item.ClosureNote,
		Affects: steelmanRowRefsOf(item.Affects), Question: item.Question,
		Dispositions: stageDispositionsOf(item.Dispositions), Revised: item.Revised,
	}
	if !item.Disposed.IsZero() {
		message.Disposed = item.Disposed.Unix()
	}
	return message
}

// stageDispositionsOf returns the StageDisposition of each disposition, in the order given, or none for no
// dispositions.
func stageDispositionsOf(dispositions []store.DesignDisposition) []*v1.StageDisposition {
	messages := make([]*v1.StageDisposition, 0, len(dispositions))
	for _, row := range dispositions {
		messages = append(messages, &v1.StageDisposition{
			Disposition: row.Disposition, Reason: row.Reason, Boundary: row.Boundary, Revised: row.Revised,
			Maker: stageMakerOf(row.Maker), At: row.At.Unix(),
		})
	}
	return messages
}

// stageMakerOf returns the StageMaker of maker, or nil for the zero maker, which a record with no maker holds.
func stageMakerOf(maker store.StageMaker) *v1.StageMaker {
	if maker.Kind == "" {
		return nil
	}
	return &v1.StageMaker{
		Kind: maker.Kind, Quote: maker.Quote, Reason: maker.Reason, Delegation: maker.Delegation,
	}
}
