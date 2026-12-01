package stage

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// bodyListKinds are the letters of the rows that are elements of a list the body holds, in the order their lists are read.
const bodyListKinds = "FRPANLS"

// becameRow is a row as the contract's row writes left it: the seq of the write that stored it, the research or reproduce
// step that write names, and the value it stored.
type becameRow struct {
	seq         int64
	step, value string
}

// becameState is the rows of one contract as its row writes left them. Keyed holds the rows an id names: the F, R, P and D
// rows, and each section by its name. Lists holds the A, N, L and S rows of each list in the order the body holds them,
// so that a positional row's id is its position.
type becameState struct {
	keyed map[string]becameRow
	lists map[byte][]becameRow
}

// heldRow is a row a contract body holds: the value the body encodes it as, and its text.
type heldRow struct {
	value, text string
}

// listedRow is a row a step became: the seq of the write that stored it, the step, the row's id and its text.
type listedRow struct {
	seq       int64
	step, row string
	text      string
}

// becameByStep returns the contract rows each research and reproduce step of design became, keyed by the step's id. A row
// belongs to the step its newest contract_row write names, and is listed only while the body its contract holds now
// still holds it as that write left it; see listedRows. The contracts are the design's contracts, in position order,
// and then its drafts, and the rows of each contract are in the order they were written. A design no record holds has
// none.
func (s *Service) becameByStep(
	ctx context.Context,
	design string,
	steps []store.DesignStep,
) (map[string][]*v1.StageStepBecame, error) {
	became := make(map[string][]*v1.StageStepBecame)
	wanted := make(map[string]bool)
	for _, step := range steps {
		if step.Kind == store.StepResearch || step.Kind == store.StepReproduce {
			wanted[step.Step] = true
		}
	}
	if len(wanted) == 0 {
		return became, nil
	}
	record, err := s.cfg.Store.Design(ctx, design)
	if errors.Is(err, store.ErrNoDesign) {
		return became, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read design %s: %w", design, err)
	}
	for _, contract := range designContractIDs(record) {
		listed, listErr := s.contractBecame(ctx, contract)
		if listErr != nil {
			return nil, listErr
		}
		for _, row := range listed {
			if !wanted[row.step] {
				continue
			}
			became[row.step] = append(became[row.step], &v1.StageStepBecame{
				Contract: contract, Row: row.row, Text: row.text,
			})
		}
	}
	return became, nil
}

// designContractIDs returns the ids of the contracts record holds: its contracts in position order, then its drafts.
func designContractIDs(record store.DesignRecord) []string {
	ids := make([]string, 0, len(record.Contracts)+len(record.Drafts))
	for _, contract := range record.Contracts {
		ids = append(ids, contract.ID)
	}
	for _, draft := range record.Drafts {
		ids = append(ids, draft.ID)
	}
	return ids
}

// contractBecame returns the rows of contract that its row writes name a step for and its body still holds, as listedRows
// returns them.
func (s *Service) contractBecame(ctx context.Context, contract string) ([]listedRow, error) {
	writes, err := s.cfg.Store.ContractRowWrites(ctx, contract)
	if err != nil {
		return nil, fmt.Errorf("read row writes of contract %s: %w", contract, err)
	}
	if len(writes) == 0 {
		return nil, nil
	}
	body, err := s.currentBody(ctx, contract)
	if err != nil {
		return nil, err
	}
	return listedRows(writes, body)
}

// currentBody returns the body contract holds now: its draft, else its working copy, else its newest version. A contract
// that holds none of them has an empty body.
func (s *Service) currentBody(ctx context.Context, contract string) (store.ContractBody, error) {
	draft, err := s.cfg.Store.ContractDraft(ctx, contract)
	if err == nil {
		return store.ContractBody{Body: draft.Body, Decisions: draft.Decisions}, nil
	}
	if !errors.Is(err, store.ErrNoDraft) {
		return store.ContractBody{}, fmt.Errorf("read draft %s: %w", contract, err)
	}
	working, err := s.cfg.Store.ContractWorkingCopy(ctx, contract)
	if err == nil {
		return store.ContractBody{Body: working.Body, Decisions: working.Decisions}, nil
	}
	if !errors.Is(err, store.ErrNoWorking) {
		return store.ContractBody{}, fmt.Errorf("read working copy of %s: %w", contract, err)
	}
	record, err := s.cfg.Store.Contract(ctx, contract)
	if errors.Is(err, store.ErrNoContract) {
		return store.ContractBody{}, nil
	}
	if err != nil {
		return store.ContractBody{}, fmt.Errorf("read contract %s: %w", contract, err)
	}
	newest, ok := newestVersion(record.Versions)
	if !ok {
		return store.ContractBody{}, nil
	}
	return store.ContractBody{Body: newest.Body, Decisions: newest.Decisions}, nil
}

// listedRows returns the rows of one contract that its writes name a research or reproduce step for and that body still
// holds with the value the write stored, oldest first by seq. A row the body holds at another value, or does not hold,
// is not listed, and neither is a row whose newest write names no step.
func listedRows(writes []store.ContractRowWrite, body store.ContractBody) ([]listedRow, error) {
	held, err := heldRows(body)
	if err != nil {
		return nil, err
	}
	state := replayBecame(writes)
	var listed []listedRow
	consider := func(id string, row becameRow) {
		if row.step == "" {
			return
		}
		current, ok := held[id]
		if !ok || !sameValue(row.value, current.value) {
			return
		}
		listed = append(listed, listedRow{seq: row.seq, step: row.step, row: id, text: current.text})
	}
	for id, row := range state.keyed {
		consider(id, row)
	}
	for kind, list := range state.lists {
		for index, row := range list {
			consider(rowID(kind, index), row)
		}
	}
	slices.SortFunc(listed, func(a, b listedRow) int { return cmp.Compare(a.seq, b.seq) })
	return listed, nil
}

// replayBecame replays the row writes of one contract, oldest first, as the body applied them, and returns the rows they
// leave. A strike is replayed with the removals it made, as strikeRows gives them.
func replayBecame(writes []store.ContractRowWrite) becameState {
	state := becameState{keyed: make(map[string]becameRow), lists: make(map[byte][]becameRow)}
	for len(writes) > 0 {
		switch writes[0].Action {
		case store.RowActionStrike:
			rows, used := strikeRows(writes)
			for _, row := range rows {
				state.apply(store.ContractRowWrite{Row: row, Action: store.RowActionRemove})
			}
			writes = writes[used:]
		case store.RowActionWrite, store.RowActionRemove:
			state.apply(writes[0])
			writes = writes[1:]
		default:
			// A keep is not a contract_row write: it leaves the row, its step and its value as they are.
			writes = writes[1:]
		}
	}
	return state
}

// strikeRows returns the rows the strike at the head of writes removes, in the order the body removes them, and how many
// writes the strike takes. The strike removes its addition and each row a remove write names it in depends for: the
// store writes those removals right after the strike, over the same version. The body removes the highest numbered row
// of a list first, so each removal's number still names the row it removed, and the replay does the same.
func strikeRows(writes []store.ContractRowWrite) ([]string, int) {
	struck := writes[0].Row
	rows := []string{struck}
	used := 1
	for used < len(writes) && writes[used].Action == store.RowActionRemove && writes[used].Depends == struck {
		rows = append(rows, writes[used].Row)
		used++
	}
	slices.SortStableFunc(rows, compareRemoval)
	return rows, used
}

// apply applies one write of a row, or a removal of one, to the state as the body applies it. A positional row is a
// position in its list, and a removal takes the position out, moving the later rows down one place. Any other row is
// keyed by its id.
func (s *becameState) apply(write store.ContractRowWrite) {
	kind, number, numbered := parseRow(write.Row)
	removal := write.Action == store.RowActionRemove
	if numbered && strings.IndexByte(positionalKinds, kind) >= 0 {
		row := becameRow{seq: write.Seq, step: write.Step, value: write.Value}
		s.lists[kind] = applyPositional(s.lists[kind], number-1, row, removal)
		return
	}
	if removal {
		delete(s.keyed, write.Row)
		return
	}
	s.keyed[write.Row] = becameRow{seq: write.Seq, step: write.Step, value: write.Value}
}

// applyPositional returns list with the row at index set to row, or with row appended when index is past its end. A
// removal takes the row at index out of list instead, and returns list as it is when index is past its end.
func applyPositional(list []becameRow, index int, row becameRow, removal bool) []becameRow {
	switch {
	case removal:
		if index < len(list) {
			return slices.Delete(list, index, index+1)
		}
		return list
	case index < len(list):
		list[index] = row
		return list
	default:
		return append(list, row)
	}
}

// heldRows returns the rows body holds, by id: each element of the F, R, P, A, N, L and S lists, where a positional row is
// named by its position, each decision by its id, and each top-level section of the contract by its JSON name. Each holds
// the value the body encodes it as, which a write stores, and its text.
func heldRows(body store.ContractBody) (map[string]heldRow, error) {
	contract, err := decodeBody(body.Body)
	if err != nil {
		return nil, err
	}
	held := make(map[string]heldRow)
	for position := range len(bodyListKinds) {
		err = heldListRows(held, contract, bodyListKinds[position])
		if err != nil {
			return nil, err
		}
	}
	for _, decision := range body.Decisions {
		encoded, encodeErr := protojson.Marshal(decisionMessageOf(decision))
		if encodeErr != nil {
			return nil, fmt.Errorf("encode decision %s: %w", decision.ID, encodeErr)
		}
		held[decision.ID] = heldRow{value: string(encoded), text: decision.Question}
	}
	err = heldSections(held, contract)
	if err != nil {
		return nil, err
	}
	return held, nil
}

// heldListRows adds each element of the list of kind to held: an F, R or P element by its own id, and any other element
// by its position.
func heldListRows(held map[string]heldRow, contract *v1.EpicContract, kind byte) error {
	message := contract.ProtoReflect()
	field := message.Descriptor().Fields().ByJSONName(rowListName(kind))
	list := message.Get(field).List()
	keyed := kind == 'F' || kind == 'R' || kind == 'P'
	for index := range list.Len() {
		element := list.Get(index)
		value, err := listElementValue(field, element)
		if err != nil {
			return err
		}
		id := rowID(kind, index)
		if keyed {
			id = messageID(element.Message())
		}
		held[id] = heldRow{value: value, text: listElementText(kind, element)}
	}
	return nil
}

// heldSections adds each top-level section of contract to held by its JSON name, with the section's value as protobuf JSON
// encodes it.
func heldSections(held map[string]heldRow, contract *v1.EpicContract) error {
	encoded, err := protojson.Marshal(contract)
	if err != nil {
		return fmt.Errorf("encode body: %w", err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(encoded, &fields); err != nil {
		return fmt.Errorf("decode body sections: %w", err)
	}
	for name, raw := range fields {
		held[name] = heldRow{value: string(raw), text: sectionText(raw)}
	}
	return nil
}

// listElementText returns the text of an element of the list of kind: the text of an F, R or P element, the what of an A,
// the alternative of an L, the step of an S, and an N element itself.
func listElementText(kind byte, element protoreflect.Value) string {
	if kind == 'N' {
		return element.String()
	}
	message := element.Message()
	return message.Get(message.Descriptor().Fields().ByJSONName(rowTextField(kind))).String()
}

// rowTextField returns the JSON name of the field a list element of kind carries its text in.
func rowTextField(kind byte) string {
	switch kind {
	case 'A':
		return "what"
	case 'L':
		return "alternative"
	case 'S':
		return "step"
	default:
		return "text"
	}
}

// sectionText returns the text of a section: its string when the section is a string, and its JSON otherwise.
func sectionText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	return string(raw)
}

// sameValue reports whether the JSON values a and b are the same value, whatever their spacing and key order. A value
// that is not JSON is the same as none.
func sameValue(a, b string) bool {
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// decisionMessageOf returns the ContractDecision message of decision, as the row write that stored it encoded it.
func decisionMessageOf(decision store.ContractDecision) *v1.ContractDecision {
	return &v1.ContractDecision{
		Id: decision.ID, Question: decision.Question, Options: decision.Options,
		Recommendation: decision.Recommendation, Reason: decision.Reason, Row: decision.Row, Answer: decision.Answer,
	}
}

// rowID returns the id of the positional row of kind at index: its letter and its number, counted from 1.
func rowID(kind byte, index int) string {
	return fmt.Sprintf("%c%d", kind, index+1)
}
