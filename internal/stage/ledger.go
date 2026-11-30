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

// ledgerOf returns the ledger of the design and whether it is frozen, read from the design's steps as readLedger reads
// them.
func (s *Service) ledgerOf(ctx context.Context, design string) ([]ledgerItem, bool, error) {
	steps, err := s.cfg.Store.DesignSteps(ctx, design)
	if err != nil {
		return nil, false, fmt.Errorf("list steps of design %s: %w", design, err)
	}
	return s.readLedger(ctx, design, steps)
}

// readLedger returns the ledger of the design whose steps are steps, and whether the ledger is frozen. The items are
// the findings of the counted discovery return, oldest first, then the concerns of the counted closure return, each
// with origin closure. A pass counts when its step ended with a kept return whose verdict is not BLOCKED, and the
// first such pass of each kind is the one counted, since the budget admits one. The ledger is frozen once a closure
// step exists or a closure skip is recorded. Each item's dispositions are the stored dispositions of its id, oldest
// first, and its disposition is the newest of them, open when none is stored. Each item's question is the newest
// question raised for its id, 0 when none is, and closure's ledger entry with the item's id gives its closure word and
// note.
func (s *Service) readLedger(
	ctx context.Context, design string, steps []store.DesignStep,
) ([]ledgerItem, bool, error) {
	frozen := false
	for _, step := range steps {
		if step.Kind == store.StepClosure {
			frozen = true
		}
	}
	_, err := s.cfg.Store.ClosureSkip(ctx, design)
	if err == nil {
		frozen = true
	} else if !errors.Is(err, store.ErrNoClosureSkip) {
		return nil, false, fmt.Errorf("read closure skip of design %s: %w", design, err)
	}
	discovery, err := s.countedSteelman(ctx, steps, store.StepDiscovery)
	if err != nil {
		return nil, false, err
	}
	closure, err := s.countedSteelman(ctx, steps, store.StepClosure)
	if err != nil {
		return nil, false, err
	}
	items := make([]ledgerItem, 0, len(discovery.Findings)+len(closure.Concerns))
	for _, finding := range discovery.Findings {
		items = append(items, ledgerItem{
			ID: finding.ID, Contract: finding.Contract, Origin: originDiscovery, Impact: finding.Impact,
			Evidence: finding.Evidence, Change: finding.Change, Affects: finding.Affects,
		})
	}
	for _, concern := range closure.Concerns {
		items = append(items, ledgerItem{
			ID: concern.ID, Contract: concern.Contract, Origin: originClosure, Impact: concern.Text,
			Evidence: concern.Evidence, Change: concern.Change, Affects: concern.Affects,
		})
	}
	words := make(map[string]SteelmanLedgerItem, len(closure.Ledger))
	for _, entry := range closure.Ledger {
		words[entry.ID] = entry
	}
	dispositions, err := s.cfg.Store.DesignDispositions(ctx, design)
	if err != nil {
		return nil, false, fmt.Errorf("list dispositions of design %s: %w", design, err)
	}
	questions, err := s.cfg.Store.DesignQuestions(ctx, design)
	if err != nil {
		return nil, false, fmt.Errorf("list questions of design %s: %w", design, err)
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
	return items, frozen, nil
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

// countedSteelman returns the decoded return of the first step of kind among steps that counts: its step ended with a
// kept return whose verdict is not BLOCKED. It returns the zero return, and no error, when no step counts. A kept return
// that does not decode is an error.
func (s *Service) countedSteelman(ctx context.Context, steps []store.DesignStep, kind string) (SteelmanReturn, error) {
	for _, step := range steps {
		if step.Kind != kind {
			continue
		}
		row, err := s.cfg.Store.Step(ctx, step.Step)
		if err != nil {
			return SteelmanReturn{}, fmt.Errorf("read step %s of design %s: %w", step.Step, step.Design, err)
		}
		if row.End == "" || row.Result == "" {
			continue
		}
		ret, err := DecodeSteelman(row.Result)
		if err != nil {
			return SteelmanReturn{}, fmt.Errorf("decode return of %s step %s: %w", kind, step.Step, err)
		}
		if ret.Verdict == blockedVerdict {
			continue
		}
		return ret, nil
	}
	return SteelmanReturn{}, nil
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
