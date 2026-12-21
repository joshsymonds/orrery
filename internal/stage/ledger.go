package stage

import (
	"context"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The origins of a ledger item: a finding of a counted discovery pass, or a concern of a counted closure pass.
const (
	originDiscovery = "discovery"
	originClosure   = "closure"
)

// blockedVerdict is the verdict of a steelman return that did not run, which does not count toward a design's budget.
const blockedVerdict = "BLOCKED"

// beforeClosureDispositions returns the dispositions an item takes before a closure judges it, and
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
// first. ClosureWord and ClosureNote are closure's word and note on the item, empty when closure gave none. Frozen is
// true once a closure has shown the item, as closureStep.follows and shownTo decide, so a closure has judged it.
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
	Frozen                        bool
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
// checkMaker, in that order. Until an item freezes, only adopted, rejected (with a reason), deferred (with a boundary)
// and open are taken. Once it freezes, only revised_after_closure and accepted_as_risk are taken, each with a
// reason and only for an item whose disposition is open. Any other disposition is a failed precondition that names
// the rule. The revised note, the revision made to the drafts for the item, is optional with any disposition and is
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
	ledger, err := s.ledgerOf(ctx, design)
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
	err = checkDisposition(item, disposition, reason, boundary)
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

// checkDisposition returns the refusal of disposing item with disposition. A frozen item, one a closure has judged,
// takes only afterClosureDispositions: it must be open, and the reason is required. Any other item takes
// beforeClosureDispositions: a rejected item needs a reason and a deferred item a boundary. A refusal of the rule is a
// failed precondition, and a missing field an invalid argument.
func checkDisposition(item ledgerItem, disposition, reason, boundary string) error {
	if err := requireField("disposition", disposition); err != nil {
		return err
	}
	if item.Frozen {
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

// LedgerStore is what a design's ledger is read through: the design's record, its steps, the reads of its steps, its
// dispositions, its questions and the kept returns of its steps. *store.Store satisfies it.
type LedgerStore interface {
	Design(ctx context.Context, id string) (store.DesignRecord, error)
	DesignSteps(ctx context.Context, design string) ([]store.DesignStep, error)
	StepReadsOf(ctx context.Context, step string) ([]store.StepRead, error)
	Step(ctx context.Context, id string) (store.StepRow, error)
	DesignDispositions(ctx context.Context, design string) ([]store.DesignDisposition, error)
	DesignQuestions(ctx context.Context, design string) ([]store.DesignQuestion, error)
}

// ledgerOf returns the ledger of the design, read from the design's steps as readLedger reads them.
func (s *Service) ledgerOf(ctx context.Context, design string) ([]ledgerItem, error) {
	steps, err := s.cfg.Store.DesignSteps(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list steps of design %s: %w", design, err)
	}
	items, _, err := s.readLedger(ctx, design, steps)
	return items, err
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

// ledgerRead is a design's ledger as readLedgerOf reads it: its items, whether it is frozen, and the counted passes its
// items come from, in step order.
type ledgerRead struct {
	items  []ledgerItem
	frozen bool
	passes []countedPass
}

// countedPass is a counted steelman pass of a design: the step that ran it, its kind, its ordinal among the counted
// passes of its kind, counted from 1, its position among the design's steps, and when it ended. contract is the
// contract or draft the pass is on, "" for a whole-design pass. ret is its kept return and items the ledger items it
// holds.
type countedPass struct {
	step, kind     string
	ordinal, index int
	ended          time.Time
	contract       string
	ret            SteelmanReturn
	items          []ledgerItem
}

// closureStep is a closure step of a design as the ledger reads it: its step, its position among the design's steps,
// when it was created, and the contract it is on, "" for a whole-design closure.
type closureStep struct {
	step     string
	index    int
	created  time.Time
	contract string
}

// readLedgerOf reads the ledger of the design whose steps are steps through st, and whether the ledger is frozen. A
// pass counts when its step ended with a kept return whose verdict is not BLOCKED. Counted passes are numbered within
// their kind in the order they ended, ties by step order, and listed in that order. A counted discovery pass holds its
// findings and a counted closure pass its concerns, each item with origin the pass's kind. The first counted pass of
// each kind keeps the bare ids of its items, and the n-th, for n of 2 or more, puts kind-n. before them, so ids are
// unique across passes. An item of a pass on a contract whose contract string is not the id of a contract or draft of
// the design names the pass's contract. A closure step shows the items of the passes that come before it in step order
// and ended no later than it was created, on the contract it is on, and an item is frozen once a closure shows it. The
// ledger is frozen once a closure step exists and every item is frozen. A counted closure's ledger entries give words
// on the items it showed, and the newest such closure in return order wins an id. Each item's dispositions are the
// stored dispositions of its id, oldest first, and its disposition is the newest of them, open when none is stored.
// Each item's question is the newest question raised for its id, 0 when none is.
func readLedgerOf(ctx context.Context, st LedgerStore, design string, steps []store.DesignStep) (ledgerRead, error) {
	record, err := st.Design(ctx, design)
	if err != nil {
		return ledgerRead{}, fmt.Errorf("read design %s: %w", design, err)
	}
	ids := contractIDsOf(record)
	passes, err := countedSteelmanPasses(ctx, st, steps, ids)
	if err != nil {
		return ledgerRead{}, err
	}
	closures := closureStepsOf(steps, ids)
	words := judgePasses(passes, closures)
	dispositions, err := st.DesignDispositions(ctx, design)
	if err != nil {
		return ledgerRead{}, fmt.Errorf("list dispositions of design %s: %w", design, err)
	}
	questions, err := st.DesignQuestions(ctx, design)
	if err != nil {
		return ledgerRead{}, fmt.Errorf("list questions of design %s: %w", design, err)
	}
	items := ledgerItemsOf(passes, words, dispositionsByItem(dispositions), newestQuestionsOf(questions))
	frozen := len(closures) > 0 && everyFrozen(items)
	return ledgerRead{items: items, frozen: frozen, passes: passes}, nil
}

// contractIDsOf returns the ids of the contracts and drafts of record: the ids a pass's subject and an item's contract
// string name a contract by.
func contractIDsOf(record store.DesignRecord) map[string]bool {
	ids := make(map[string]bool, len(record.Contracts)+len(record.Drafts))
	for _, contract := range record.Contracts {
		ids[contract.ID] = true
	}
	for _, draft := range record.Drafts {
		ids[draft.ID] = true
	}
	return ids
}

// passContract returns the contract a discovery or closure step is on: its subject when the subject is the id of a
// contract or draft of the design, and "" for a whole-design pass. A design of one contract whose id is that contract's
// id is in ids, so its passes, whose subject is the design's id, are on that contract.
func passContract(step store.DesignStep, ids map[string]bool) string {
	if ids[step.Subject] {
		return step.Subject
	}
	return ""
}

// closureStepsOf returns the closure steps among steps, in step order, each with the contract it is on.
func closureStepsOf(steps []store.DesignStep, ids map[string]bool) []closureStep {
	var closures []closureStep
	for i, step := range steps {
		if step.Kind == store.StepClosure {
			closures = append(closures, closureStep{
				step: step.Step, index: i, created: step.Created, contract: passContract(step, ids),
			})
		}
	}
	return closures
}

// follows reports whether closure may show the items of pass: the pass comes before closure in step order and ended no
// later than closure was created.
func (closure closureStep) follows(pass countedPass) bool {
	return pass.index < closure.index && !pass.ended.After(closure.created)
}

// shownTo reports whether a closure on contract shows item, as itemsShownTo filters: every item of a whole-design
// closure, "" as contract, and otherwise the items that name contract, as itemNamesContract judges them.
func shownTo(item ledgerItem, contract string) bool {
	return contract == "" || itemNamesContract(item, contract)
}

// itemsShownTo returns the items, of those given, that a closure on contract shows: all of them for a whole-design
// closure, "" as contract, and otherwise the items that name contract. It is the contract filter of what a closure's
// frozen ledger shows.
func itemsShownTo(items []ledgerItem, contract string) []ledgerItem {
	var shown []ledgerItem
	for _, item := range items {
		if shownTo(item, contract) {
			shown = append(shown, item)
		}
	}
	return shown
}

// freezeShownBy freezes the items closure shows, those of the passes it follows that its contract admits, and returns
// the ids of the items it showed.
func freezeShownBy(passes []countedPass, closure closureStep) map[string]bool {
	shown := make(map[string]bool)
	for i := range passes {
		pass := &passes[i]
		if !closure.follows(*pass) {
			continue
		}
		for j := range pass.items {
			item := &pass.items[j]
			if !shownTo(*item, closure.contract) {
				continue
			}
			item.Frozen = true
			shown[item.ID] = true
		}
	}
	return shown
}

// judgePasses sets the items of each counted pass, and returns the closure words that attach to them. Each closure
// step freezes the items it shows, which are those of the passes closure follows that its contract admits, and a
// counted closure's ledger entry attaches to an id only when that closure showed an item of the id. When several
// counted closures give a word on one id, the one that returned last, which passes lists last, keeps its word.
func judgePasses(passes []countedPass, closures []closureStep) map[string]SteelmanLedgerItem {
	shownIDs := make(map[string]map[string]bool, len(closures))
	for _, closure := range closures {
		shownIDs[closure.step] = freezeShownBy(passes, closure)
	}
	words := make(map[string]SteelmanLedgerItem)
	for i := range passes {
		pass := &passes[i]
		if pass.kind != store.StepClosure {
			continue
		}
		for _, entry := range pass.ret.Ledger {
			if shownIDs[pass.step][entry.ID] {
				words[entry.ID] = entry
			}
		}
	}
	return words
}

// ledgerItemsOf returns the items of the passes in step order, each read with its closure word, its newest question
// and its stored dispositions: its disposition is the newest of them, open when none is stored. Each item is also set
// in its pass, so a pass's items carry their dispositions.
func ledgerItemsOf(
	passes []countedPass,
	words map[string]SteelmanLedgerItem,
	dispositionsOf map[string][]store.DesignDisposition,
	asked map[string]int64,
) []ledgerItem {
	var items []ledgerItem
	for i := range passes {
		for j := range passes[i].items {
			item := &passes[i].items[j]
			item.Disposition = store.DispositionOpen
			if entry, ok := words[item.ID]; ok {
				item.ClosureWord, item.ClosureNote = entry.Word, entry.Note
			}
			item.Question = asked[item.ID]
			for _, row := range dispositionsOf[item.ID] {
				item.takeDisposition(row)
			}
			items = append(items, *item)
		}
	}
	return items
}

// everyFrozen reports whether every item of items is frozen, which is true of none.
func everyFrozen(items []ledgerItem) bool {
	for _, item := range items {
		if !item.Frozen {
			return false
		}
	}
	return true
}

// itemsOf returns the ledger items of the pass: its findings when it is a discovery pass, its concerns when it is a
// closure pass, each with its id under the pass's prefix and no disposition yet. An item's contract is named by
// itemContractOf, judged against the ids of the design's contracts and drafts.
func (pass countedPass) itemsOf(ids map[string]bool) []ledgerItem {
	prefix := passIDPrefix(pass.kind, pass.ordinal)
	var items []ledgerItem
	switch pass.kind {
	case store.StepDiscovery:
		for _, finding := range pass.ret.Findings {
			items = append(items, ledgerItem{
				ID: prefix + finding.ID, Contract: pass.itemContractOf(finding.Contract, ids), Origin: originDiscovery,
				Impact: finding.Impact, Evidence: finding.Evidence, Change: finding.Change, Affects: finding.Affects,
			})
		}
	case store.StepClosure:
		for _, concern := range pass.ret.Concerns {
			items = append(items, ledgerItem{
				ID: prefix + concern.ID, Contract: pass.itemContractOf(concern.Contract, ids), Origin: originClosure,
				Impact: concern.Text, Evidence: concern.Evidence, Change: concern.Change, Affects: concern.Affects,
			})
		}
	}
	return items
}

// itemContractOf returns the contract an item of the pass names, given its contract string named: the string itself,
// unless the pass is on a contract and the string is not the id of a contract or draft of the design, in which case
// the item names the pass's contract. A whole-design pass keeps the string.
func (pass countedPass) itemContractOf(named string, ids map[string]bool) string {
	if pass.contract != "" && !ids[named] {
		return pass.contract
	}
	return named
}

// firstOrdinal is the ordinal of the first counted pass of each kind, whose items keep their bare ids.
const firstOrdinal = 1

// passIDPrefix returns the prefix the ids of a counted pass's items carry: none for the first counted pass of its kind,
// and kind-n. for the n-th of two or more, so closure-2.C1 is the concern C1 of the second counted closure pass.
func passIDPrefix(kind string, ordinal int) string {
	if ordinal <= firstOrdinal {
		return ""
	}
	return fmt.Sprintf("%s-%d.", kind, ordinal)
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

// countedSteelmanPasses returns the counted steelman passes among steps: each discovery or closure step whose step ended
// with a kept return whose verdict is not BLOCKED. They are in the order their steps ended, ties by step order, and
// each has its ordinal among the counted passes of its kind in that order. A kept return that does not decode is an
// error.
func countedSteelmanPasses(
	ctx context.Context, st LedgerStore, steps []store.DesignStep, ids map[string]bool,
) ([]countedPass, error) {
	var passes []countedPass
	for i, step := range steps {
		if step.Kind != store.StepDiscovery && step.Kind != store.StepClosure {
			continue
		}
		row, err := st.Step(ctx, step.Step)
		if err != nil {
			return nil, fmt.Errorf("read step %s of design %s: %w", step.Step, step.Design, err)
		}
		row.Result = row.DesignResult()
		if row.End == "" || row.Result == "" {
			continue
		}
		ret, err := DecodeSteelman(row.Result)
		if err != nil {
			return nil, fmt.Errorf("decode return of %s step %s: %w", step.Kind, step.Step, err)
		}
		if ret.Verdict == blockedVerdict {
			continue
		}
		passes = append(passes, countedPass{
			step: step.Step, kind: step.Kind, index: i, ended: row.Ended, contract: passContract(step, ids), ret: ret,
		})
	}
	slices.SortFunc(passes, func(a, b countedPass) int {
		if c := a.ended.Compare(b.ended); c != 0 {
			return c
		}
		return a.index - b.index
	})
	ordinals := make(map[string]int)
	for i := range passes {
		pass := &passes[i]
		ordinals[pass.kind]++
		pass.ordinal = ordinals[pass.kind]
		pass.items = pass.itemsOf(ids)
	}
	return passes, nil
}

// contractPasses is what a design's steps show of the steelman passes on one contract or draft: whether a discovery or
// closure step whose recorded reads name it is still running, and the ids of the counted discovery and closure steps
// whose reads name it, in step order.
type contractPasses struct {
	running            bool
	discovery, closure []string
}

// contractPassesOf returns what the steps of a design show of the steelman passes whose recorded reads name contract, a
// contract or draft of the design, read through st. A whole-design pass names every contract its packet read, and a
// pass on one contract names only that contract. A pass counts as passOf counts it.
func contractPassesOf(
	ctx context.Context, st LedgerStore, steps []store.DesignStep, contract string,
) (contractPasses, error) {
	var found contractPasses
	for _, step := range steps {
		if step.Kind != store.StepDiscovery && step.Kind != store.StepClosure {
			continue
		}
		reads, err := st.StepReadsOf(ctx, step.Step)
		if err != nil {
			return contractPasses{}, fmt.Errorf("read reads of step %s: %w", step.Step, err)
		}
		if !readsName(reads, contract) {
			continue
		}
		row, err := st.Step(ctx, step.Step)
		if err != nil {
			return contractPasses{}, fmt.Errorf("read step %s of design %s: %w", step.Step, step.Design, err)
		}
		_, counted, err := passOf(row)
		if err != nil {
			return contractPasses{}, fmt.Errorf("decode return of %s step %s: %w", step.Kind, step.Step, err)
		}
		if row.End == "" {
			found.running = true
		}
		if !counted {
			continue
		}
		if step.Kind == store.StepDiscovery {
			found.discovery = append(found.discovery, step.Step)
		} else {
			found.closure = append(found.closure, step.Step)
		}
	}
	return found, nil
}

// readsName reports whether one of reads is a read of contract.
func readsName(reads []store.StepRead, contract string) bool {
	for _, read := range reads {
		if read.Contract == contract {
			return true
		}
	}
	return false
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
// ledger reads them: one for each counted pass, in step order, each holding the items of its own pass.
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
	for _, pass := range read.passes {
		counted := CountedReturn{Step: pass.step, Verdict: pass.ret.Verdict}
		for _, item := range pass.items {
			counted.Items = append(counted.Items, ReturnItem{ID: item.ID, Disposition: item.Disposition})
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
// given oldest first, the newest disposition's revision note and time, and whether a closure has judged it. Its maker
// is set once a disposition is stored for it, and its disposed time is zero while it is open.
func stageLedgerItemOf(item ledgerItem) *v1.StageLedgerItem {
	message := &v1.StageLedgerItem{
		Id: item.ID, Contract: item.Contract, Origin: item.Origin, Impact: item.Impact, Evidence: item.Evidence,
		Change: item.Change, Disposition: item.Disposition, Reason: item.Reason, Boundary: item.Boundary,
		Maker: stageMakerOf(item.Maker), ClosureWord: item.ClosureWord, ClosureNote: item.ClosureNote,
		Affects: steelmanRowRefsOf(item.Affects), Question: item.Question,
		Dispositions: stageDispositionsOf(item.Dispositions), Revised: item.Revised, Frozen: item.Frozen,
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
