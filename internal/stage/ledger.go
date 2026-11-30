package stage

import (
	"context"
	"errors"
	"fmt"
	"slices"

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
// Reason, Boundary and Maker are those of the newest stored disposition. Impact holds a discovery finding's impact or a
// closure concern's text. ClosureWord and ClosureNote are closure's word and note on the item, empty when closure gave
// none.
type ledgerItem struct {
	ID, Contract, Origin          string
	Impact, Evidence, Change      string
	Disposition, Reason, Boundary string
	Maker                         store.StageMaker
	ClosureWord, ClosureNote      string
}

// Dispose stores a disposition of a ledger item of a design, with the maker it came from, and returns the item with
// its new disposition. The design must exist, the item must be an item of its ledger, and the maker must pass
// checkMaker, in that order. Until the ledger freezes, only adopted, rejected (with a reason), deferred (with a
// boundary) and open are taken. Once it freezes, only revised_after_closure and accepted_as_risk are taken, each with a
// reason and only for an item whose disposition is open. Any other disposition is a failed precondition that names the
// rule.
func (s *Service) Dispose(
	ctx context.Context,
	req *connect.Request[v1.DisposeRequest],
) (*connect.Response[v1.DisposeResponse], error) {
	design, itemID, disposition := req.Msg.GetDesign(), req.Msg.GetItem(), req.Msg.GetDisposition()
	reason, boundary := req.Msg.GetReason(), req.Msg.GetBoundary()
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
		Session: session, At: s.cfg.Now(),
	}
	if err = s.cfg.Store.AddDesignDisposition(ctx, stored); err != nil {
		return nil, internalError(fmt.Errorf("store disposition of item %s of design %s: %w", itemID, design, err))
	}
	// A deferred item takes a boundary and no reason, so its words are the boundary.
	words := reason
	if words == "" {
		words = boundary
	}
	err = s.logCall(ctx, design, loggedCall{
		Maker: maker, Session: session, What: "disposed", IDs: []string{itemID}, Words: words,
	})
	if err != nil {
		return nil, err
	}
	item.Disposition, item.Reason, item.Boundary, item.Maker = disposition, reason, boundary, maker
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

// LedgerStore is what a design's ledger is read through: the design's steps, its closure skip, its dispositions and the
// kept returns of its steps. *store.Store satisfies it.
type LedgerStore interface {
	DesignSteps(ctx context.Context, design string) ([]store.DesignStep, error)
	Step(ctx context.Context, id string) (store.StepRow, error)
	ClosureSkip(ctx context.Context, design string) (store.ClosureSkip, error)
	DesignDispositions(ctx context.Context, design string) ([]store.DesignDisposition, error)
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
// step exists or a closure skip is recorded. Each item's disposition is the newest stored disposition of its id, and
// open when none is stored; closure's ledger entry with the item's id gives its closure word and note.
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
			Evidence: finding.Evidence, Change: finding.Change,
		})
	}
	for _, concern := range closure.ret.Concerns {
		items = append(items, ledgerItem{
			ID: concern.ID, Contract: concern.Contract, Origin: originClosure, Impact: concern.Text,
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
	newest := make(map[string]store.DesignDisposition, len(dispositions))
	for _, row := range dispositions {
		newest[row.Item] = row
	}
	for i := range items {
		items[i].Disposition = store.DispositionOpen
		if entry, ok := words[items[i].ID]; ok {
			items[i].ClosureWord, items[i].ClosureNote = entry.Word, entry.Note
		}
		if row, ok := newest[items[i].ID]; ok {
			items[i].Disposition, items[i].Reason = row.Disposition, row.Reason
			items[i].Boundary, items[i].Maker = row.Boundary, row.Maker
		}
	}
	return ledgerRead{items: items, frozen: frozen, discovery: discovery, closure: closure}, nil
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

// stageLedgerItemOf returns the StageLedgerItem of item. Its maker is set once a disposition is stored for it.
func stageLedgerItemOf(item ledgerItem) *v1.StageLedgerItem {
	message := &v1.StageLedgerItem{
		Id: item.ID, Contract: item.Contract, Origin: item.Origin, Impact: item.Impact, Evidence: item.Evidence,
		Change: item.Change, Disposition: item.Disposition, Reason: item.Reason, Boundary: item.Boundary,
		ClosureWord: item.ClosureWord, ClosureNote: item.ClosureNote,
	}
	if item.Maker.Kind != "" {
		message.Maker = &v1.StageMaker{
			Kind: item.Maker.Kind, Quote: item.Maker.Quote, Reason: item.Maker.Reason,
			Delegation: item.Maker.Delegation,
		}
	}
	return message
}
